package transport

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"portrait/internal/topology"
)

// Frame numbers (starting at 1) and cumulative acknowledgements belong to
// the application stream, never to an individual carrier. Only the opener
// may advance the generation. Resumes never enqueue another AcceptStream.
const (
	flowChunk   = 16 << 10
	flowWindow  = 2 << 20
	flowFrames  = 512
	frameHeader = 18 // sequence, cumulative ACK, length or FIN
	frameFIN    = 0xfffe
	frameClose  = 0xffff
	flowGrace   = 15 * time.Second
	// Leave space for the v2 header and the 12-byte Yamux header in a
	// single 16 KiB TLS record. Accept the original 16 KiB payload on read.
	tcpPayload = (16 << 10) - frameHeader - 12
)

type flowKey struct {
	peer string
	id   [16]byte
}

// The send queue owns one reference. Each in-flight write holds another,
// including a late writer on an old carrier after migration. This lets a
// lane write the original framed bytes without copying under the flow lock.
type frameBuffer struct {
	refs atomic.Int32
	wire []byte
}

var bulkFrames = sync.Pool{New: func() any { return &frameBuffer{wire: make([]byte, frameHeader+flowChunk)} }}
var smallFrames = sync.Pool{New: func() any { return &frameBuffer{wire: make([]byte, frameHeader+256)} }}

type flowFrame struct {
	storage *frameBuffer
	data    []byte
	size    uint16
	lane    *flowLane
}

func newFrame(size uint16) flowFrame {
	f := flowFrame{size: size}
	if size == 0 || size > flowChunk {
		return f
	}
	n := int(size) + frameHeader
	var buf *frameBuffer
	switch {
	case size <= 256:
		buf = smallFrames.Get().(*frameBuffer)
	case size >= flowChunk/2:
		buf = bulkFrames.Get().(*frameBuffer)
	default:
		buf = &frameBuffer{wire: make([]byte, n)}
	}
	buf.refs.Store(1)
	buf.wire = buf.wire[:n]
	f.storage = buf
	f.data = buf.wire[frameHeader:]
	return f
}

func (frame flowFrame) release() {
	buf := frame.storage
	if buf == nil || buf.refs.Add(-1) != 0 {
		return
	}
	switch cap(buf.wire) {
	case frameHeader + flowChunk:
		bulkFrames.Put(buf)
	case frameHeader + 256:
		smallFrames.Put(buf)
	}
}

type flowLane struct {
	net.Conn
	pending      int
	lastProgress time.Time
}

// flow is a full-duplex net.Conn. Neither a blocked application read nor a
// stalled carrier write holds mu during network I/O. The two bounded windows
// keep unacknowledged bytes available until the remote application reads them.
type flow struct {
	key               flowKey
	opener, pinned    bool
	mu                sync.Mutex
	changed           *sync.Cond
	session           *peerSession
	generation        uint64
	lanes             []*flowLane
	switching         bool
	detached, closing time.Time
	lastMove          time.Time
	local, remote     net.Addr
	err               error

	// sent[0] is frame acked+1. An unassigned frame can be sent on any lane.
	writeMu          sync.Mutex
	sent             []flowFrame
	sendQueue        []flowFrame
	cursor           int // first possible unscheduled frame, relative to sent[0]
	outstanding      int
	acked            uint64
	buffered         uint64
	writeFIN, closed bool
	writeDeadline    time.Time

	received              map[uint64]flowFrame
	consumed, reported    uint64
	ackTimer              *time.Timer
	ackDue                bool
	ackArmed              bool
	readFIN, remoteClosed bool
	readDeadline          time.Time

	// Pending auxiliary TCP handshakes share the session's socket budget.
	auxPending int
	nextAux    time.Time
}

func (f *flow) LocalAddr() net.Addr                { f.mu.Lock(); defer f.mu.Unlock(); return f.local }
func (f *flow) RemoteAddr() net.Addr               { f.mu.Lock(); defer f.mu.Unlock(); return f.remote }
func (f *flow) SetDeadline(t time.Time) error      { return f.setDeadline(t, true, true) }
func (f *flow) SetReadDeadline(t time.Time) error  { return f.setDeadline(t, true, false) }
func (f *flow) SetWriteDeadline(t time.Time) error { return f.setDeadline(t, false, true) }

func (f *flow) setDeadline(t time.Time, read, write bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if read {
		f.readDeadline = t
	}
	if write {
		f.writeDeadline = t
	}
	f.changed.Broadcast()
	return nil
}

func (f *flow) wait(deadline time.Time) error {
	if !deadline.IsZero() {
		delay := time.Until(deadline)
		if delay <= 0 {
			return os.ErrDeadlineExceeded
		}
		timer := time.AfterFunc(delay, func() { f.mu.Lock(); f.changed.Broadcast(); f.mu.Unlock() })
		defer timer.Stop()
	}
	f.changed.Wait()
	return nil
}

// Consume FIN only after all preceding bytes, including a partially read
// frame, have been delivered. A full close also terminates the reverse side.
func (f *flow) consumeFIN() {
	for {
		frame, ok := f.received[f.consumed+1]
		if !ok || frame.size < frameFIN {
			return
		}
		f.consumed++
		delete(f.received, f.consumed)
		f.readFIN = true
		if frame.size == frameClose {
			f.remoteClosed = true
		}
	}
}

// readFrame transfers ownership to the caller. A short application read
// keeps the remainder in the receive window until it is fully consumed.
func (f *flow) readFrame(limit int) (flowFrame, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for {
		if f.closed {
			return flowFrame{}, net.ErrClosed
		}
		if f.readFIN {
			return flowFrame{}, io.EOF
		}
		if f.err != nil {
			return flowFrame{}, f.err
		}
		if !f.readDeadline.IsZero() && !time.Now().Before(f.readDeadline) {
			return flowFrame{}, os.ErrDeadlineExceeded
		}
		seq := f.consumed + 1
		if frame, ok := f.received[seq]; ok {
			if len(frame.data) > limit {
				rest := frame
				rest.data = rest.data[limit:]
				f.received[seq] = rest
				frame.data = frame.data[:limit]
				frame.storage.refs.Add(1)
			} else {
				delete(f.received, seq)
				f.consumed = seq
				f.consumeFIN()
				f.scheduleAck()
			}
			return frame, nil
		}
		if err := f.wait(f.readDeadline); err != nil {
			return flowFrame{}, err
		}
	}
}

func (f *flow) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	frame, err := f.readFrame(len(b))
	if err != nil {
		return 0, err
	}
	n := copy(b, frame.data)
	frame.release()
	return n, nil
}

// WriteTo lets overlay relays forward complete frames directly. Partial
// frames still need repacking because their payload starts at an offset.
func (f *flow) WriteTo(dst io.Writer) (int64, error) {
	var total int64
	for {
		frame, err := f.readFrame(flowChunk)
		if err == io.EOF {
			return total, nil
		}
		if err != nil {
			return total, err
		}
		var n int
		if next, ok := dst.(*flow); ok && len(frame.data) == int(frame.size) {
			n, err = next.write(frame.data, &frame)
		} else {
			n, err = dst.Write(frame.data)
		}
		frame.release()
		total += int64(n)
		if err != nil {
			return total, err
		}
		if n != len(frame.data) {
			return total, io.ErrShortWrite
		}
	}
}

// Allow an immediate reply to carry the cumulative ACK. Flush on a small
// batch, FIN, or a short timer, including one-way traffic and idle tails.
func (f *flow) scheduleAck() {
	if f.consumed == f.reported {
		return
	}
	if f.readFIN || f.consumed-f.reported >= 4 || len(f.lanes) > 1 {
		f.ackDue = true
		f.changed.Broadcast()
		return
	}
	if f.ackArmed || f.ackDue {
		return
	}
	f.ackArmed = true
	if f.ackTimer == nil {
		f.ackTimer = time.AfterFunc(time.Millisecond, func() {
			f.mu.Lock()
			f.ackArmed = false
			if f.consumed > f.reported && f.err == nil {
				f.ackDue = true
				f.changed.Broadcast()
			}
			f.mu.Unlock()
		})
	} else {
		f.ackTimer.Reset(time.Millisecond)
	}
}

func (f *flow) enqueue(frame flowFrame) {
	if len(f.sent) == cap(f.sent) {
		if cap(f.sendQueue) == 0 || 2*len(f.sent) > cap(f.sendQueue) {
			f.sendQueue = make([]flowFrame, 0, max(8, 2*len(f.sent)))
		}
		queue := f.sendQueue[:len(f.sent)]
		copy(queue, f.sent)
		clear(f.sendQueue[:cap(f.sendQueue)][len(queue):])
		f.sent = queue
	}
	f.sent = append(f.sent, frame)
}

func (f *flow) Write(b []byte) (int, error) { return f.write(b, nil) }

func (f *flow) write(b []byte, owned *flowFrame) (int, error) {
	f.writeMu.Lock()
	defer f.writeMu.Unlock()
	f.mu.Lock()
	defer f.mu.Unlock()
	total := 0
	for len(b) > 0 {
		if f.writeFIN || f.remoteClosed {
			return total, net.ErrClosed
		}
		if f.err != nil {
			return total, f.err
		}
		if !f.writeDeadline.IsZero() && !time.Now().Before(f.writeDeadline) {
			return total, os.ErrDeadlineExceeded
		}
		n := min(flowChunk, len(b), flowWindow-f.outstanding)
		if f.session.protocol == topology.MeshTCP && owned == nil {
			n = min(n, tcpPayload)
		}
		if n == 0 || len(f.sent) >= flowFrames {
			if err := f.wait(f.writeDeadline); err != nil {
				return total, err
			}
			continue
		}
		var frame flowFrame
		if owned != nil && n == int(owned.size) {
			frame = *owned
			owned.storage = nil
		} else {
			frame = newFrame(uint16(n))
			copy(frame.data, b[:n])
		}
		f.enqueue(frame)
		f.outstanding += n
		total += n
		b = b[n:]
		f.changed.Broadcast()
	}
	return total, nil
}

func (f *flow) CloseWrite() error { return f.closeWrite(false) }
func (f *flow) Close() error      { return f.closeWrite(true) }

func (f *flow) closeWrite(full bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed || (!full && f.writeFIN) {
		return nil
	}
	f.writeFIN = true
	kind := uint16(frameFIN)
	if full {
		f.closed = true
		f.closing = time.Now()
		kind = frameClose
		// The application has abandoned the receive side. Consume its pending
		// frames so a simultaneous close can still acknowledge both FINs.
		f.discardRead()
	}
	if f.err == nil && !f.remoteClosed {
		f.enqueue(flowFrame{size: kind})
	}
	f.changed.Broadcast()
	return nil
}

func (f *flow) discardRead() {
	for {
		f.consumeFIN()
		if _, ok := f.received[f.consumed+1]; !ok {
			return
		}
		f.consumed++
		f.received[f.consumed].release()
		delete(f.received, f.consumed)
	}
}

// During a handoff, distinguish data already buffered by the receiver
// from data consumed by its application. The former needs no retransmission
// but still occupies the sender window, preserving backpressure.
func (f *flow) contiguous() uint64 {
	seq := f.consumed
	for {
		if _, ok := f.received[seq+1]; !ok {
			return seq
		}
		seq++
	}
}

func (f *flow) resumeOffsets(consumed, buffered uint64) bool {
	if buffered < consumed || buffered > f.acked+uint64(len(f.sent)) || !f.acknowledge(consumed) {
		return false
	}
	f.buffered = buffered
	return true
}

// Acknowledgements can arrive out of order across TCP lanes. A stale ACK
// is harmless. Never free bytes outside the advertised send window.
func (f *flow) acknowledge(ack uint64) bool {
	if ack <= f.acked {
		return true
	}
	if ack-f.acked > uint64(len(f.sent)) {
		return false
	}
	if f.closed {
		f.closing = time.Now()
	}
	f.cursor = max(0, f.cursor-int(ack-f.acked))
	for f.acked < ack {
		frame := f.sent[0]
		if frame.lane != nil {
			frame.lane.pending -= len(frame.data)
			frame.lane.lastProgress = time.Now()
		}
		frame.release()
		f.outstanding -= len(frame.data)
		f.sent[0] = flowFrame{}
		f.sent = f.sent[1:]
		if len(f.sent) == 0 {
			f.sent = f.sendQueue[:0]
		}
		f.acked++
	}
	return true
}

var errFlowProtocol = errors.New("transport: invalid flow frame")

func (f *flow) receive(lane *flowLane, seq, ack uint64, frame flowFrame) error {
	defer func() { frame.release() }()
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.hasLane(lane) {
		return net.ErrClosed
	}
	lane.lastProgress = time.Now()
	f.session.lastTraffic.Store(lane.lastProgress.UnixNano())
	if !f.acknowledge(ack) {
		return errFlowProtocol
	}
	if seq > f.consumed {
		if seq-f.consumed > flowFrames+2 {
			return errFlowProtocol
		}
		if _, exists := f.received[seq]; !exists {
			f.received[seq] = frame
			frame.storage = nil
			f.consumeFIN()
			if f.closed {
				f.discardRead()
			}
			if f.readFIN || f.closed {
				f.scheduleAck()
			}
		}
	}
	f.changed.Broadcast()
	return nil
}

func (f *flow) readLane(lane *flowLane) error {
	var hdr [frameHeader]byte
	for {
		if _, err := io.ReadFull(lane, hdr[:]); err != nil {
			return err
		}
		seq := binary.BigEndian.Uint64(hdr[:8])
		ack := binary.BigEndian.Uint64(hdr[8:16])
		size := binary.BigEndian.Uint16(hdr[16:])
		if (seq == 0) != (size == 0) || (size > flowChunk && size < frameFIN) {
			return errFlowProtocol
		}
		frame := newFrame(size)
		if len(frame.data) > 0 {
			if _, err := io.ReadFull(lane, frame.data); err != nil {
				frame.release()
				return err
			}
		}
		if err := f.receive(lane, seq, ack, frame); err != nil {
			return err
		}
	}
}

func (f *flow) nextFrame(lane *flowLane) (seq, ack uint64, frame flowFrame, done bool) {
	// The primary mux also carries control traffic and interactive streams.
	// When striping, put the larger backlog on dedicated TCP connections.
	limit := 2 * flowChunk
	if _, dedicated := lane.Conn.(*auxConn); dedicated {
		limit = 6 * flowChunk
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for f.hasLane(lane) {
		ack = f.consumed
		if f.remoteClosed || (f.closed && len(f.sent) == 0) {
			return 0, ack, flowFrame{}, true
		}
		if len(f.lanes) == 1 || lane.pending < limit {
			for f.cursor < len(f.sent) {
				i := f.cursor
				f.cursor++
				seq = f.acked + uint64(i) + 1
				if f.sent[i].lane != nil || seq <= f.buffered {
					continue
				}
				f.sent[i].lane = lane
				frame = f.sent[i]
				if lane.pending == 0 {
					lane.lastProgress = time.Now()
				}
				lane.pending += len(frame.data)
				f.reported = ack
				f.ackDue = false
				if frame.storage != nil {
					// A previous lane can still be returning from Write. Never mutate
					// its header when resending the same frame on a different lane.
					if frame.storage.refs.Load() > 1 {
						replay := newFrame(frame.size)
						copy(replay.data, frame.data)
						frame = replay
					} else {
						frame.storage.refs.Add(1)
					}
				}
				return seq, ack, frame, false
			}
		}
		if f.ackDue && ack > f.reported {
			f.reported = ack
			f.ackDue = false
			return 0, ack, flowFrame{}, false
		}
		f.changed.Wait()
	}
	return 0, 0, flowFrame{}, true
}

func (f *flow) writeLane(lane *flowLane) error {
	var header [frameHeader]byte
	for {
		seq, ack, frame, done := f.nextFrame(lane)
		if done && ack == 0 {
			return nil
		}
		buf := header[:]
		if frame.storage != nil {
			buf = frame.storage.wire
		}
		binary.BigEndian.PutUint64(buf, seq)
		binary.BigEndian.PutUint64(buf[8:], ack)
		binary.BigEndian.PutUint16(buf[16:], frame.size)
		_, err := lane.Write(buf)
		frame.release()
		if err != nil || done {
			return err
		}
	}
}
