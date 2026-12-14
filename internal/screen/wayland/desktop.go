//go:build linux

package wayland

import (
	"encoding/binary"
	"errors"
	"math"
	"sort"
	"sync"
	"time"
)

// Toplevel is a snapshot of one window of the compositor.
type Toplevel struct {
	ID        string
	Title     string
	AppID     string
	Activated bool
	Minimized bool
	// X, Y, Width and Height place the window on the desktop in physical
	// pixels; all zero when the compositor does not report geometry.
	X, Y, Width, Height int
}

// Caps reports which optional features the compositor offers.
type Caps struct {
	List     bool
	Geometry bool
	Activate bool
	Capture  bool
}

type output struct {
	id           uint32
	name         uint32
	modeW, modeH int
	transform    int32
	scale        int32
	lx, ly       int32
	lw, lh       int32
	xdg          uint32
}

// ratio converts the output's logical coordinates to its physical pixels.
func (o *output) ratio() float64 {
	w := o.modeW
	if o.transform%2 == 1 {
		w = o.modeH
	}
	if o.lw > 0 && w > 0 {
		return float64(w) / float64(o.lw)
	}
	if o.scale > 0 {
		return float64(o.scale)
	}
	return 1
}

type rect struct{ x, y, w, h int32 }

type toplevel struct {
	ext       uint32
	cosmic    uint32
	id        string
	title     string
	appID     string
	activated bool
	minimized bool
	geometry  map[uint32]rect
	ready     bool
	described bool
	pending   struct{ title, appID, id *string }
}

// Desktop tracks the toplevels of one compositor connection.
type Desktop struct {
	conn     *Conn
	registry uint32

	mu        sync.Mutex
	outputs   map[uint32]*output
	toplevels map[uint32]*toplevel
	byID      map[string]*toplevel

	seat          uint32
	extList       uint32
	cosmicInfo    uint32
	cosmicInfoVer uint32
	cosmicMgr     uint32
	xdgOutputMgr  uint32
	shm           uint32
	shmFormats    map[uint32]bool
	toplevelSrc   uint32
	copyCapture   uint32

	// started defers binding the toplevel protocols until outputs are
	// bound, so the compositor can report geometry relative to them.
	started  bool
	deferred []global
}

type global struct {
	name    uint32
	iface   string
	version uint32
}

// Open connects to the compositor and waits for the initial toplevel list.
func Open() (*Desktop, error) {
	conn, err := Dial()
	if err != nil {
		return nil, err
	}
	d := &Desktop{
		conn:       conn,
		outputs:    map[uint32]*output{},
		toplevels:  map[uint32]*toplevel{},
		byID:       map[string]*toplevel{},
		shmFormats: map[uint32]bool{},
	}
	if d.registry, err = conn.GetRegistry(d.onRegistry); err != nil {
		conn.Close()
		return nil, err
	}
	// Globals and outputs first, then the toplevel list, then the
	// per-toplevel extension objects created in response.
	for i := range 4 {
		if err := conn.Sync(); err != nil {
			conn.Close()
			return nil, err
		}
		if i == 1 {
			d.mu.Lock()
			d.started = true
			for _, g := range d.deferred {
				d.bindLocked(g)
			}
			d.deferred = nil
			d.mu.Unlock()
		}
	}
	d.mu.Lock()
	hasList := d.extList != 0
	d.mu.Unlock()
	d.awaitDescribed(500 * time.Millisecond)
	if !hasList {
		conn.Close()
		return nil, errors.New("wayland: compositor does not offer ext_foreign_toplevel_list_v1")
	}
	return d, nil
}

// awaitDescribed waits for the compositor's first extension state of every
// toplevel: COSMIC sends it from its next refresh, after the roundtrip.
func (d *Desktop) awaitDescribed(limit time.Duration) {
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		d.mu.Lock()
		pending := false
		if d.cosmicInfo != 0 {
			for _, t := range d.toplevels {
				if t.cosmic != 0 && !t.described {
					pending = true
					break
				}
			}
		}
		d.mu.Unlock()
		if !pending {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Done is closed when the compositor connection ends.
func (d *Desktop) Done() <-chan struct{} { return d.conn.Done() }

// Close disconnects.
func (d *Desktop) Close() error { return d.conn.Close() }

// Caps reports the optional protocols in use.
func (d *Desktop) Caps() Caps {
	d.mu.Lock()
	defer d.mu.Unlock()
	return Caps{
		List:     d.extList != 0,
		Geometry: d.cosmicInfo != 0 && d.cosmicInfoVer >= 2,
		Activate: d.cosmicMgr != 0 && d.cosmicInfo != 0 && d.seat != 0,
		Capture:  d.toplevelSrc != 0 && d.copyCapture != 0 && d.shm != 0,
	}
}

// Toplevels returns the current windows, most recently mapped last.
func (d *Desktop) Toplevels() []Toplevel {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]Toplevel, 0, len(d.toplevels))
	keys := make([]uint32, 0, len(d.toplevels))
	for k, t := range d.toplevels {
		if t.ready && t.id != "" {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	for _, k := range keys {
		out = append(out, d.snapshotLocked(d.toplevels[k]))
	}
	return out
}

// Lookup returns one window by identifier.
func (d *Desktop) Lookup(id string) (Toplevel, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	t := d.byID[id]
	if t == nil {
		return Toplevel{}, false
	}
	return d.snapshotLocked(t), true
}

func (d *Desktop) snapshotLocked(t *toplevel) Toplevel {
	s := Toplevel{ID: t.id, Title: t.title, AppID: t.appID, Activated: t.activated, Minimized: t.minimized}
	var best *output
	var bestRect rect
	var bestArea int64 = -1
	for oid, r := range t.geometry {
		o := d.outputs[oid]
		if o == nil {
			continue
		}
		area := visibleArea(r, o)
		if area > bestArea {
			best, bestRect, bestArea = o, r, area
		}
	}
	if best != nil {
		k := best.ratio()
		s.X = int(math.Round(float64(best.lx+bestRect.x) * k))
		s.Y = int(math.Round(float64(best.ly+bestRect.y) * k))
		s.Width = int(math.Round(float64(bestRect.w) * k))
		s.Height = int(math.Round(float64(bestRect.h) * k))
	}
	return s
}

func visibleArea(r rect, o *output) int64 {
	if o.lw <= 0 || o.lh <= 0 {
		return int64(r.w) * int64(r.h)
	}
	x0, y0 := max(r.x, 0), max(r.y, 0)
	x1, y1 := min(r.x+r.w, o.lw), min(r.y+r.h, o.lh)
	if x1 <= x0 || y1 <= y0 {
		return 0
	}
	return int64(x1-x0) * int64(y1-y0)
}

// ErrNotFocused means the compositor did not focus the window: the session
// is locked or another surface holds the input.
var ErrNotFocused = errors.New("wayland: window did not take focus")

// Activate raises and focuses a window and waits, up to timeout, until the
// compositor reports it active, so input that follows lands on it. It is a
// no-op for the window that is already active.
func (d *Desktop) Activate(id string, timeout time.Duration) error {
	d.mu.Lock()
	t := d.byID[id]
	mgr, seat := d.cosmicMgr, d.seat
	var handle uint32
	active := false
	if t != nil {
		handle, active = t.cosmic, t.activated
	}
	d.mu.Unlock()
	if t == nil {
		return errors.New("wayland: window not found")
	}
	if active {
		return nil
	}
	if mgr == 0 || seat == 0 || handle == 0 {
		return errors.New("wayland: compositor cannot activate windows")
	}
	if err := d.conn.Request(mgr, 2, handle, seat); err != nil {
		return err
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		time.Sleep(8 * time.Millisecond)
		d.mu.Lock()
		active = t.activated
		d.mu.Unlock()
		if active {
			// Let the compositor restack before the pointer event arrives.
			time.Sleep(16 * time.Millisecond)
			return nil
		}
	}
	return ErrNotFocused
}

func (d *Desktop) onRegistry(opcode uint16, ev *Event) {
	if opcode != 0 {
		if opcode == 1 {
			d.onGlobalRemove(ev.Uint())
		}
		return
	}
	g := global{name: ev.Uint(), iface: ev.String(), version: ev.Uint()}
	d.mu.Lock()
	defer d.mu.Unlock()
	switch g.iface {
	case "ext_foreign_toplevel_list_v1", "zcosmic_toplevel_info_v1":
		if !d.started {
			d.deferred = append(d.deferred, g)
			return
		}
	}
	d.bindLocked(g)
}

func (d *Desktop) bindLocked(g global) {
	name, iface, version := g.name, g.iface, g.version
	bind := func(want uint32, h Handler) uint32 {
		id, err := d.conn.Bind(d.registry, name, iface, min(version, want), h)
		if err != nil {
			return 0
		}
		return id
	}
	switch iface {
	case "wl_output":
		o := &output{name: name}
		o.id = bind(4, func(op uint16, e *Event) { d.onOutput(o, op, e) })
		d.outputs[o.id] = o
		if d.xdgOutputMgr != 0 {
			d.getXdgOutputLocked(o)
		}
	case "zxdg_output_manager_v1":
		d.xdgOutputMgr = bind(3, nil)
		for _, o := range d.outputs {
			d.getXdgOutputLocked(o)
		}
	case "wl_seat":
		if d.seat == 0 {
			d.seat = bind(1, nil)
		}
	case "wl_shm":
		d.shm = bind(1, func(op uint16, e *Event) {
			if op == 0 {
				f := e.Uint()
				d.mu.Lock()
				d.shmFormats[f] = true
				d.mu.Unlock()
			}
		})
	case "ext_foreign_toplevel_list_v1":
		d.extList = bind(1, d.onExtList)
	case "zcosmic_toplevel_info_v1":
		if version >= 2 {
			d.cosmicInfoVer = min(version, 3)
			d.cosmicInfo = bind(3, nil)
			for _, t := range d.toplevels {
				d.getCosmicLocked(t)
			}
		}
	case "zcosmic_toplevel_manager_v1":
		d.cosmicMgr = bind(1, nil)
	case "ext_foreign_toplevel_image_capture_source_manager_v1":
		d.toplevelSrc = bind(1, nil)
	case "ext_image_copy_capture_manager_v1":
		d.copyCapture = bind(1, nil)
	}
}

func (d *Desktop) onGlobalRemove(name uint32) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for id, o := range d.outputs {
		if o.name == name {
			delete(d.outputs, id)
			_ = d.conn.Request(id, 0)
			d.conn.Forget(id)
		}
	}
}

func (d *Desktop) getXdgOutputLocked(o *output) {
	if o.xdg != 0 {
		return
	}
	o.xdg = d.conn.NewObject(func(op uint16, e *Event) {
		d.mu.Lock()
		defer d.mu.Unlock()
		switch op {
		case 0:
			o.lx, o.ly = e.Int(), e.Int()
		case 1:
			o.lw, o.lh = e.Int(), e.Int()
		}
	})
	_ = d.conn.Request(d.xdgOutputMgr, 1, o.xdg, o.id)
}

func (d *Desktop) onOutput(o *output, opcode uint16, ev *Event) {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch opcode {
	case 0:
		for range 5 {
			ev.Int()
		}
		_, _ = ev.String(), ev.String()
		o.transform = ev.Int()
	case 1:
		flags, w, h := ev.Uint(), ev.Int(), ev.Int()
		if flags&1 != 0 {
			o.modeW, o.modeH = int(w), int(h)
		}
	case 3:
		o.scale = ev.Int()
	}
}

func (d *Desktop) onExtList(opcode uint16, ev *Event) {
	if opcode != 0 {
		return
	}
	ext := ev.Uint()
	t := &toplevel{ext: ext, geometry: map[uint32]rect{}}
	d.conn.SetHandler(ext, func(op uint16, e *Event) { d.onExtHandle(t, op, e) })
	d.mu.Lock()
	d.toplevels[ext] = t
	d.getCosmicLocked(t)
	d.mu.Unlock()
}

func (d *Desktop) getCosmicLocked(t *toplevel) {
	if d.cosmicInfo == 0 || t.cosmic != 0 {
		return
	}
	t.cosmic = d.conn.NewObject(func(op uint16, e *Event) { d.onCosmicHandle(t, op, e) })
	_ = d.conn.Request(d.cosmicInfo, 1, t.cosmic, t.ext)
}

func (d *Desktop) onExtHandle(t *toplevel, opcode uint16, ev *Event) {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch opcode {
	case 0:
		delete(d.toplevels, t.ext)
		if d.byID[t.id] == t {
			delete(d.byID, t.id)
		}
		if t.cosmic != 0 {
			_ = d.conn.Request(t.cosmic, 0)
			d.conn.Forget(t.cosmic)
		}
		_ = d.conn.Request(t.ext, 1)
		d.conn.Forget(t.ext)
	case 1:
		if p := t.pending.title; p != nil {
			t.title = *p
		}
		if p := t.pending.appID; p != nil {
			t.appID = *p
		}
		if p := t.pending.id; p != nil && t.id == "" {
			t.id = *p
			d.byID[t.id] = t
		}
		t.pending.title, t.pending.appID, t.pending.id = nil, nil, nil
		t.ready = true
	case 2:
		s := ev.String()
		t.pending.title = &s
	case 3:
		s := ev.String()
		t.pending.appID = &s
	case 4:
		s := ev.String()
		t.pending.id = &s
	}
}

func (d *Desktop) onCosmicHandle(t *toplevel, opcode uint16, ev *Event) {
	d.mu.Lock()
	defer d.mu.Unlock()
	t.described = true
	switch opcode {
	case 5:
		delete(t.geometry, ev.Uint())
	case 8:
		states := ev.Array()
		t.activated, t.minimized = false, false
		for i := 0; i+4 <= len(states); i += 4 {
			switch binary.LittleEndian.Uint32(states[i:]) {
			case 1:
				t.minimized = true
			case 2:
				t.activated = true
			}
		}
	case 9:
		out := ev.Uint()
		t.geometry[out] = rect{ev.Int(), ev.Int(), ev.Int(), ev.Int()}
	}
}
