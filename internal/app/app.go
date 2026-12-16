package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"portrait/internal/buildinfo"
	pcrypto "portrait/internal/crypto"
	"portrait/internal/files"
	"portrait/internal/meshtun"
	"portrait/internal/overlay"
	"portrait/internal/plugin"
	"portrait/internal/screen"
	"portrait/internal/store"
	"portrait/internal/term"
	"portrait/internal/topology"
	"portrait/internal/transport"
	"portrait/internal/tunhelper"
	"portrait/internal/webui"
)

const (
	DefaultUIAddr   = "127.0.0.1:17070"
	DefaultMeshAddr = "0.0.0.0:17071"
	DefaultMeshPort = 17071
	DefaultNetwork  = "Portrait Network"
)

// Options configures a Portrait node.
type Options struct {
	// EmbeddedUI serves the API only through an authenticated in-process host.
	EmbeddedUI  bool
	DataDir     string
	NodeName    string
	UIAddr      string
	MeshAddr    string
	Advertise   []string
	IsNAT       bool
	SetNAT      bool
	UIPassword  string
	JoinToken   string
	NetworkName string
	MeshCIDR    string
	DisableTUN  bool
	TUNName     string
	// OpenTUN attaches the native VPN packet channel on mobile.
	OpenTUN meshtun.OpenFunc
	// DisableShell stops this node from accepting remote terminal sessions.
	DisableShell bool
}

// StartInfo contains values the CLI needs to present after startup.
type StartInfo struct {
	NodeID          string
	NodeName        string
	NetworkName     string
	NetworkCreated  bool
	NetworkJoined   bool
	UIAddr          string
	MeshAddr        string
	MeshIP          string
	TUNDevice       string
	TUNError        string
	InitialPassword string
	InviteToken     string
	Seeds           []string
}

// App orchestrates the store, CRDT, transport, overlay, plugins, TUN, and WebUI.
type App struct {
	plugins    atomic.Pointer[plugin.Manager]
	opts       Options
	store      *store.Store
	identity   *pcrypto.NodeIdentity
	networkKey []byte
	crdt       *topology.CRDT

	transport      *transport.Service
	meshListenAddr string
	localSeeds     []string
	overlay        *overlay.Engine
	tunMu          sync.Mutex
	tunEnabled     bool
	tun            *meshtun.Device
	tunErr         string
	tunTriedPrefix netip.Prefix
	tunTriedSelf   netip.Addr
	helperUpdate   atomic.Bool

	shellMu      sync.Mutex
	shells       map[*topology.ShellSession]net.Conn
	web          atomic.Pointer[webui.Server]
	uiListenAddr string

	listenMu      sync.RWMutex
	listenTarget  topology.ListenerSettings
	listenRuntime topology.ListenerSettings
	listenApplyMu sync.Mutex

	ctx       context.Context
	cancel    context.CancelFunc
	wg        sync.WaitGroup
	reconcile chan struct{}
	stateMu   sync.RWMutex
	engineMu  sync.Mutex
	layoutMu  sync.Mutex
	configMu  sync.Mutex
	localMu   sync.Mutex
	closeOnce sync.Once
	closeErr  error

	natMu   sync.Mutex
	lastNAT *transport.NATInfo
}

// Start opens or bootstraps a Portrait node and starts all of its services.
func Start(ctx context.Context, opts Options) (*App, *StartInfo, error) {
	opts = withDataDirDefault(opts)
	requestedMeshCIDR := ""
	if strings.TrimSpace(opts.MeshCIDR) != "" {
		var err error
		requestedMeshCIDR, err = topology.NormalizeMeshCIDR(opts.MeshCIDR)
		if err != nil {
			return nil, nil, err
		}
	}

	dataStore, err := store.Open(opts.DataDir)
	if err != nil {
		return nil, nil, err
	}
	app := &App{
		opts:      opts,
		store:     dataStore,
		reconcile: make(chan struct{}, 1),
	}
	fail := func(err error) (*App, *StartInfo, error) {
		_ = app.Close()
		return nil, nil, err
	}

	local, loadErr := dataStore.LoadLocalState()
	initialized := loadErr == nil
	if loadErr != nil && !errors.Is(loadErr, store.ErrNotInitialized) {
		return fail(loadErr)
	}
	if local == nil {
		local = &store.LocalState{}
	}

	joinToken := strings.TrimSpace(opts.JoinToken)
	joining := joinToken != ""
	joinRequested := joining
	oldNodeID := ""
	var joinKey []byte
	var joinSeeds []string
	if joining {
		key, seeds, decodeErr := pcrypto.DecodeInviteToken(opts.JoinToken)
		if decodeErr != nil {
			return fail(fmt.Errorf("decode invite token: %w", decodeErr))
		}
		joinKey = key
		joinSeeds = seeds
		if initialized && local.Identity.NodeID != "" && bytes.Equal(local.NetworkKey, key) {
			// Reusing the same join command must not mint a new node identity.
			joining = false
			local.Seeds = mergeSeeds(local.Seeds, seeds)
		} else if initialized {
			oldNodeID = local.Identity.NodeID
		}
	}
	var identity *pcrypto.NodeIdentity
	var networkKey []byte
	switch {
	case joining:
		id, idErr := pcrypto.GenerateNodeIdentity()
		if idErr != nil {
			return fail(fmt.Errorf("generate node identity: %w", idErr))
		}
		identity = id
		networkKey = joinKey
		local.Identity = *id
		local.NetworkKey = joinKey
		local.Seeds = mergeSeeds(joinSeeds)
		local.Joined = true
	case initialized:
		if local.Identity.NodeID == "" || len(local.NetworkKey) != pcrypto.NetworkKeySize {
			return fail(store.ErrNotInitialized)
		}
		identity = &local.Identity
		networkKey = append([]byte(nil), local.NetworkKey...)
	default:
		id, idErr := pcrypto.GenerateNodeIdentity()
		if idErr != nil {
			return fail(fmt.Errorf("generate node identity: %w", idErr))
		}
		key, keyErr := pcrypto.GenerateNetworkKey()
		if keyErr != nil {
			return fail(fmt.Errorf("generate network key: %w", keyErr))
		}
		identity = id
		networkKey = key
		local.Identity = *id
		local.NetworkKey = key
	}

	mergeLocalOverrides(local, opts)

	crdt := topology.NewCRDT(identity)
	storedEntries, err := dataStore.LoadEntries()
	if err != nil {
		return fail(fmt.Errorf("load crdt entries: %w", err))
	}
	if len(storedEntries) > 0 {
		if err := crdt.LoadEntries(storedEntries); err != nil {
			return fail(fmt.Errorf("load crdt: %w", err))
		}
	}

	app.identity = identity
	app.networkKey = networkKey
	app.crdt = crdt

	initialPassword := ""
	var bootstrapEntries []topology.CRDTEntry
	if oldNodeID != "" && oldNodeID != identity.NodeID {
		if _, ok := crdt.GetNode(oldNodeID); ok {
			bootstrapEntries = append(bootstrapEntries, crdt.DeleteNode(oldNodeID)...)
		}
	}
	if !joining {
		cfg := crdt.GetConfig()
		member := local.Joined || len(local.Seeds) > 0
		switch {
		case cfg.PasswordHash == "" && member:
			// Config has not replicated yet; wait for the network's copy
			// instead of minting a password that would override it.
		case cfg.PasswordHash == "":
			password := strings.TrimSpace(opts.UIPassword)
			if password == "" {
				password, err = pcrypto.GeneratePassword(14)
				if err != nil {
					return fail(fmt.Errorf("generate password: %w", err))
				}
				initialPassword = password
			}
			hash, hashErr := pcrypto.HashPassword(password)
			if hashErr != nil {
				return fail(fmt.Errorf("hash password: %w", hashErr))
			}
			networkName := strings.TrimSpace(opts.NetworkName)
			if networkName == "" {
				networkName = strings.TrimSpace(cfg.NetworkName)
			}
			if networkName == "" {
				networkName = DefaultNetwork
			}
			cfg = topology.NetworkConfig{
				NetworkName:  networkName,
				PasswordHash: hash,
				MeshCIDR:     requestedMeshCIDR,
				UpdatedAt:    time.Now().Unix(),
			}
			entry, putErr := crdt.PutConfig(cfg)
			if putErr != nil {
				return fail(fmt.Errorf("put network config: %w", putErr))
			}
			bootstrapEntries = append(bootstrapEntries, entry)
		default:
			cfgChanged := false
			if strings.TrimSpace(opts.UIPassword) != "" {
				password := strings.TrimSpace(opts.UIPassword)
				if !pcrypto.VerifyPassword(password, cfg.PasswordHash) {
					hash, hashErr := pcrypto.HashPassword(password)
					if hashErr != nil {
						return fail(fmt.Errorf("hash password: %w", hashErr))
					}
					cfg.PasswordHash = hash
					cfgChanged = true
				}
			}
			if requestedMeshCIDR != "" && cfg.EffectiveMeshCIDR() != requestedMeshCIDR {
				cfg.MeshCIDR = requestedMeshCIDR
				cfgChanged = true
			}
			if cfgChanged {
				cfg.UpdatedAt = time.Now().Unix()
				entry, putErr := crdt.PutConfig(cfg)
				if putErr != nil {
					return fail(fmt.Errorf("put network config: %w", putErr))
				}
				bootstrapEntries = append(bootstrapEntries, entry)
			}
		}
	}

	nodeName := strings.TrimSpace(opts.NodeName)
	if nodeName == "" {
		nodeName = strings.TrimSpace(local.NodeName)
	}
	if nodeName == "" {
		if hostname, hostErr := os.Hostname(); hostErr == nil {
			nodeName = hostname
		}
	}
	if nodeName == "" {
		nodeName = "node-" + shortID(identity.NodeID)
	}
	local.NodeName = nodeName

	if UIListenerDisabled(local.UIAddr) {
		local.UIAddr = UIListenOff
	} else if local.UIAddr == "" {
		local.UIAddr = DefaultUIAddr
	}
	if local.MeshAddr == "" {
		local.MeshAddr = DefaultMeshAddr
	}
	app.localSeeds = append([]string(nil), local.Seeds...)
	if opts.DisableTUN {
		app.tunEnabled = false
	} else if local.TUNEnabled != nil {
		app.tunEnabled = *local.TUNEnabled
	} else {
		app.tunEnabled = true
	}

	app.ctx, app.cancel = context.WithCancel(ctx)
	initialCfg := crdt.GetConfig()
	_, _ = transport.SetExcludedRanges(initialCfg.EffectiveExcludedRanges())
	_, _ = transport.SetMeshCIDR(initialCfg.EffectiveMeshCIDR())
	meshPrefix := netip.MustParsePrefix(initialCfg.EffectiveMeshCIDR())

	transportSvc, err := transport.New(transport.Options{
		Identity:         identity,
		NetworkKey:       networkKey,
		ListenAddr:       local.MeshAddr,
		Seeds:            local.Seeds,
		CRDT:             crdt,
		Store:            dataStore,
		OnTopologyChange: app.onMeshTopology,
		OnTelemetry:      app.onMeshTelemetry,
		OnNATInfo:        app.onMeshNATInfo,
	})
	if err != nil {
		return fail(fmt.Errorf("create transport service: %w", err))
	}
	app.transport = transportSvc
	if err := transportSvc.Start(app.ctx); err != nil {
		return fail(fmt.Errorf("start transport service: %w", err))
	}
	meshListenAddr := transportSvc.ListenAddr()
	app.localMu.Lock()
	app.meshListenAddr = meshListenAddr
	app.localMu.Unlock()
	meshPort := AddrPort(meshListenAddr, AddrPort(local.MeshAddr, DefaultMeshPort))

	autoAddrs := MeshAutoAddrs(meshListenAddr, meshPort)
	advertiseAddrs := make([]string, 0, len(local.Advertise))
	seenAdvertise := make(map[string]struct{})
	for _, addr := range local.Advertise {
		ensured := EnsurePort(addr, meshPort)
		if ensured == "" {
			continue
		}
		if _, ok := seenAdvertise[ensured]; ok {
			continue
		}
		seenAdvertise[ensured] = struct{}{}
		advertiseAddrs = append(advertiseAddrs, ensured)
	}
	local.Advertise = advertiseAddrs

	node, nodeExists := crdt.GetNode(identity.NodeID)
	if !nodeExists {
		node = topology.Node{ID: identity.NodeID}
		node.PosX, node.PosY = initialNodePosition(crdt.Snapshot(nil))
	}
	node.Name = nodeName
	node.Version = buildinfo.Version
	node.Build = buildinfo.Build
	node.Commit = buildinfo.Commit
	node.BuildTime = buildinfo.BuildTime
	node.PublicKey = identity.PublicKey
	node.MeshIP = meshtun.AddrForNodeInPrefix(identity.NodeID, meshPrefix).String()
	node.AdvertiseAddrs = advertiseAddrs
	node.AutoAddrs = autoAddrs
	node.IsNAT = local.IsNAT
	nodeEntry, err := crdt.PutNode(node)
	if err != nil {
		return fail(fmt.Errorf("put local node: %w", err))
	}
	bootstrapEntries = append(bootstrapEntries, nodeEntry)

	if err := dataStore.PutEntries(bootstrapEntries); err != nil {
		return fail(fmt.Errorf("persist bootstrap entries: %w", err))
	}
	if len(bootstrapEntries) > 0 {
		transportSvc.BroadcastEntries(bootstrapEntries)
	}
	if err := dataStore.SaveLocalState(*local); err != nil {
		return fail(fmt.Errorf("save local state: %w", err))
	}
	app.applyPendingNAT()
	app.repairNodeLayout()

	seeds := app.inviteSeeds("")
	inviteToken, err := pcrypto.EncodeInviteToken(networkKey, seeds)
	if err != nil {
		return fail(fmt.Errorf("encode invite token: %w", err))
	}

	app.overlay = overlay.New(overlay.Options{
		SelfNodeID: identity.NodeID,
		Transport:  app.transport,
	})
	app.registerOverlayServices(app.overlay)
	if err := app.startPlugins(); err != nil {
		return fail(err)
	}
	if helper := meshtun.HelperStatus(); helper.Installed && !helper.Running {
		if exe, err := os.Executable(); err == nil {
			if match, err := tunhelper.InstalledPayloadMatches(exe); err == nil && !match {
				app.helperUpdate.Store(true)
			}
		}
	}
	if app.tunEnabled && !app.helperUpdate.Load() {
		if err := meshtun.EnsureHelperRunning(); errors.Is(err, tunhelper.ErrNeedsUpdate) {
			app.helperUpdate.Store(true)
		}
	}
	app.runReconcile()

	webServer, err := webui.New(app)
	if err != nil {
		return fail(fmt.Errorf("create webui server: %w", err))
	}
	if !opts.EmbeddedUI && !UIListenerDisabled(local.UIAddr) {
		if err := webServer.Start(app.ctx, local.UIAddr); err != nil {
			return fail(fmt.Errorf("start webui server: %w", err))
		}
	}
	app.web.Store(webServer)
	app.uiListenAddr = webServer.ListenAddr()
	if !opts.EmbeddedUI {
		if err := webServer.ServeLocal(app.ctx, SocketPath(opts.DataDir)); err != nil {
			// The CLI is a convenience; the node keeps running without it.
			fmt.Fprintf(os.Stderr, "warning: local control socket unavailable: %v\n", err)
		}
	}
	app.wg.Add(2)
	go app.reconcileLoop()
	go app.telemetryLoop()

	cfg := crdt.GetConfig()
	tunDev, tunErr := app.tunStatus()
	uiConfigured := local.UIAddr
	if opts.EmbeddedUI {
		uiConfigured = UIListenOff
	}
	listeners := topology.ListenerSettings{
		UIAddr:         uiConfigured,
		MeshAddr:       local.MeshAddr,
		Advertise:      append([]string(nil), local.Advertise...),
		UIActiveAddr:   app.uiListenAddr,
		MeshActiveAddr: app.meshListenAddr,
	}
	app.listenMu.Lock()
	app.listenTarget = listeners
	app.listenRuntime = listeners
	app.listenMu.Unlock()
	info := &StartInfo{
		NodeID:          identity.NodeID,
		NodeName:        nodeName,
		NetworkName:     cfg.NetworkName,
		NetworkCreated:  !initialized && !joinRequested,
		NetworkJoined:   joinRequested && joining,
		UIAddr:          app.uiListenAddr,
		MeshAddr:        app.meshListenAddr,
		MeshIP:          node.MeshIP,
		TUNDevice:       tunDev,
		TUNError:        tunErr,
		InitialPassword: initialPassword,
		InviteToken:     inviteToken,
		Seeds:           seeds,
	}
	return app, info, nil
}

// PingNode probes a peer over the mesh overlay to verify end-to-end reachability.
func (a *App) PingNode(ctx context.Context, nodeID string) error {
	if a.overlay == nil {
		return errors.New("overlay not ready")
	}
	stream, err := a.overlay.DialService(ctx, nodeID, "ping", nil)
	if err != nil {
		return err
	}
	_ = stream.Close()
	return nil
}

func (a *App) tunStatus() (deviceName, errText string) {
	a.tunMu.Lock()
	defer a.tunMu.Unlock()
	if a.tun != nil && a.tun.Alive() {
		deviceName = a.tun.Name()
	}
	return deviceName, a.tunErr
}

func (a *App) reconcileTUN(prefix netip.Prefix, meshIP string) {
	addr, err := netip.ParseAddr(meshIP)
	if err != nil {
		a.tunMu.Lock()
		a.tunErr = err.Error()
		a.tunMu.Unlock()
		return
	}
	prefix = prefix.Masked()

	a.tunMu.Lock()
	defer a.tunMu.Unlock()

	if !a.tunEnabled {
		if a.tun != nil {
			_ = a.tun.Close()
			a.tun = nil
		}
		a.tunErr = ""
		a.tunTriedPrefix = netip.Prefix{}
		a.tunTriedSelf = netip.Addr{}
		return
	}

	if a.tun != nil && a.tun.Alive() && a.tun.Prefix() == prefix && a.tun.SelfAddr() == addr {
		return
	}
	if a.tun != nil && !a.tun.Alive() {
		if err := a.tun.Err(); err != nil {
			a.tunErr = err.Error()
		}
		_ = a.tun.Close()
		a.tun = nil
		a.tunTriedPrefix = netip.Prefix{}
		a.tunTriedSelf = netip.Addr{}
	}
	// If TUN previously failed due to missing privileges, automatically retry
	// once the privileged TUN helper service becomes available.
	if a.tun == nil && a.tunErr != "" && a.tunTriedPrefix == prefix && a.tunTriedSelf == addr &&
		!(meshtun.IsPrivilegeErrorMessage(a.tunErr) && meshtun.HasPrivilege()) {
		return
	}
	if a.tun != nil {
		_ = a.tun.Close()
		a.tun = nil
	}
	a.tunTriedPrefix = prefix
	a.tunTriedSelf = addr
	device, err := meshtun.Start(meshtun.Options{
		Open:     a.opts.OpenTUN,
		Name:     a.opts.TUNName,
		Prefix:   prefix,
		SelfAddr: addr,
		Dialer:   a.overlay,
		Pinger:   a,
		Resolve:  a.resolveMeshIP,
	})
	if err != nil {
		a.tunErr = err.Error()
		return
	}
	a.tunErr = ""
	a.tun = device
}

// refreshTUN repairs a TUN device whose packet stream has stopped without
// waiting for the next topology change.
func (a *App) refreshTUN() {
	id, crdt, _, _ := a.netState()
	if id == nil || crdt == nil {
		return
	}
	prefix, err := netip.ParsePrefix(crdt.GetConfig().EffectiveMeshCIDR())
	if err != nil {
		return
	}
	a.reconcileTUN(prefix, meshtun.AddrForNodeInPrefix(id.NodeID, prefix).String())
}

func (a *App) netState() (*pcrypto.NodeIdentity, *topology.CRDT, *transport.Service, *overlay.Engine) {
	a.stateMu.RLock()
	id, crdt, tr, ov := a.identity, a.crdt, a.transport, a.overlay
	a.stateMu.RUnlock()
	return id, crdt, tr, ov
}

// TUNState reports the local machine's TUN toggle, live device status, and
// platform-specific privilege guidance when elevation is needed.
func (a *App) TUNState() topology.TUNState {
	id, crdt, _, _ := a.netState()
	cfg := crdt.GetConfig()
	meshCIDR := cfg.EffectiveMeshCIDR()
	meshIP := ""
	if id != nil {
		if localNode, ok := crdt.GetNode(id.NodeID); ok {
			meshIP = localNode.MeshIP
		}
	}

	a.tunMu.Lock()
	enabled := a.tunEnabled
	var deviceName string
	if a.tun != nil {
		if a.tun.Alive() {
			deviceName = a.tun.Name()
		} else if a.tunErr == "" {
			if err := a.tun.Err(); err != nil {
				a.tunErr = err.Error()
			}
		}
	}
	errText := a.tunErr
	a.tunMu.Unlock()

	helper := meshtun.HelperStatus()
	hasPriv := meshtun.HasDirectPrivilege() || helper.Running
	if a.opts.OpenTUN != nil {
		hasPriv = true // Native VPN consent is managed by the platform host.
	}
	needsPriv := (enabled && deviceName == "" && !hasPriv) || (!hasPriv && meshtun.IsPrivilegeErrorMessage(errText))
	runningAsRoot := meshtun.RunningAsRoot()
	if helper.Running && helper.Version == buildinfo.Fingerprint() {
		a.helperUpdate.Store(false)
	}
	helperNeedsUpdate := helper.Installed &&
		(a.helperUpdate.Load() || (helper.Running && helper.Version != buildinfo.Fingerprint()))
	state := topology.TUNState{
		Enabled:           enabled,
		Active:            deviceName != "",
		Device:            deviceName,
		MeshIP:            meshIP,
		MeshCIDR:          meshCIDR,
		Error:             errText,
		NeedsPrivilege:    needsPriv,
		HasPrivilege:      hasPriv,
		HelperSupported:   helper.Supported,
		HelperInstalled:   helper.Installed,
		HelperRunning:     helper.Running,
		HelperVersion:     helper.Version,
		HelperNeedsUpdate: helperNeedsUpdate,
		RunningAsRoot:     runningAsRoot,
		Platform:          runtime.GOOS,
	}
	if needsPriv || !hasPriv || (runningAsRoot && runtime.GOOS == "darwin") {
		hint, cmd := meshtun.ElevationGuide("", a.opts.DataDir)
		if helper.Installed && !helper.Running && !a.helperUpdate.Load() {
			hint, cmd = meshtun.StartGuide("")
		}
		state.ElevationHint = hint
		state.ElevationCmd = cmd
	}
	if helper.Supported && helper.Installed {
		state.HelperUninstallCmd = meshtun.UninstallGuide("")
	}
	return state
}

// SetTUNEnabled toggles the local machine's TUN interface at runtime and
// persists the preference in local state.
func (a *App) SetTUNEnabled(enabled bool) (topology.TUNState, error) {
	a.localMu.Lock()
	local, err := a.store.LoadLocalState()
	if err == nil && local != nil {
		val := enabled
		local.TUNEnabled = &val
		err = a.store.SaveLocalState(*local)
	}
	a.localMu.Unlock()
	if err != nil {
		return a.TUNState(), err
	}

	a.tunMu.Lock()
	a.tunEnabled = enabled
	a.tunTriedPrefix = netip.Prefix{}
	a.tunTriedSelf = netip.Addr{}
	if !enabled {
		if a.tun != nil {
			_ = a.tun.Close()
			a.tun = nil
		}
		a.tunErr = ""
	}
	a.tunMu.Unlock()

	if enabled {
		if err := meshtun.EnsureHelperRunning(); errors.Is(err, tunhelper.ErrNeedsUpdate) {
			a.helperUpdate.Store(true)
		} else if err == nil {
			a.helperUpdate.Store(false)
		}
		id, crdt, _, _ := a.netState()
		cfg := crdt.GetConfig()
		if prefix, pErr := netip.ParsePrefix(cfg.EffectiveMeshCIDR()); pErr == nil && id != nil {
			wantIP := meshtun.AddrForNodeInPrefix(id.NodeID, prefix).String()
			a.reconcileTUN(prefix, wantIP)
		}
	}
	a.collectTelemetry()
	if web := a.web.Load(); web != nil {
		web.NotifyTelemetry()
	}
	return a.TUNState(), nil
}

func (a *App) resolveMeshIP(addr netip.Addr) (string, bool) {
	target := addr.String()
	snap := a.crdt.Snapshot(nil)
	for _, node := range snap.Nodes {
		if node.MeshIP == target {
			return node.ID, true
		}
	}
	prefix, err := netip.ParsePrefix(snap.Config.EffectiveMeshCIDR())
	if err != nil {
		return "", false
	}
	for _, node := range snap.Nodes {
		if meshtun.AddrForNodeInPrefix(node.ID, prefix) == addr {
			return node.ID, true
		}
	}
	return "", false
}

func withDataDirDefault(opts Options) Options {
	if strings.TrimSpace(opts.DataDir) == "" {
		if home, err := os.UserHomeDir(); err == nil {
			opts.DataDir = filepath.Join(home, ".portrait")
		} else {
			opts.DataDir = ".portrait"
		}
	}
	return opts
}

func mergeLocalOverrides(local *store.LocalState, opts Options) {
	if local.NATSource == "" && local.IsNAT {
		// Older data directories only stored the boolean. Preserve an
		// explicitly configured NAT node instead of silently re-detecting it.
		local.NATSource = "manual"
	}
	if strings.TrimSpace(opts.UIAddr) != "" {
		local.UIAddr = strings.TrimSpace(opts.UIAddr)
	}
	if strings.TrimSpace(opts.MeshAddr) != "" {
		local.MeshAddr = strings.TrimSpace(opts.MeshAddr)
	}
	if strings.TrimSpace(opts.NodeName) != "" {
		local.NodeName = strings.TrimSpace(opts.NodeName)
	}
	if opts.Advertise != nil {
		local.Advertise = append([]string(nil), opts.Advertise...)
	}
	if opts.SetNAT || opts.IsNAT {
		local.IsNAT = opts.IsNAT
		local.NATSource = "manual"
	}
}

func mergeSeeds(seedLists ...[]string) []string {
	seen := make(map[string]struct{})
	out := make([]string, 0)
	for _, seeds := range seedLists {
		for _, seed := range seeds {
			seed = strings.TrimSpace(seed)
			if seed == "" {
				continue
			}
			if _, ok := seen[seed]; ok {
				continue
			}
			seen[seed] = struct{}{}
			out = append(out, seed)
		}
	}
	return out
}

func collectPeerSeeds(crdt *topology.CRDT, skipNodeID string) []string {
	seen := make(map[string]struct{})
	out := make([]string, 0)
	for _, peer := range crdt.Snapshot(nil).Nodes {
		if peer.ID == skipNodeID || peer.IsNAT {
			continue
		}
		for _, addr := range peer.MeshDialAddrs() {
			if _, ok := seen[addr]; ok {
				continue
			}
			seen[addr] = struct{}{}
			out = append(out, addr)
		}
	}
	return out
}

func initialNodePosition(snap topology.Snapshot) (float64, float64) {
	const (
		columns  = 3
		startX   = 140.0
		startY   = 120.0
		spacingX = 260.0
		spacingY = 220.0
	)
	count := len(snap.Nodes)
	return startX + float64(count%columns)*spacingX, startY + float64(count/columns)*spacingY
}

func (a *App) onMeshTopology() {
	if a.repairNodeLayout() {
		return
	}
	a.notifyTopology()
}

// repairNodeLayout resolves the common join-time collision where every node
// starts at the same default position before gossip reveals the other nodes.
// The repair is deterministic across peers so the CRDT converges instead of
// letting nodes fight over coordinates.
func (a *App) repairNodeLayout() bool {
	if a.crdt == nil {
		return false
	}
	a.layoutMu.Lock()
	defer a.layoutMu.Unlock()
	snap := a.crdt.Snapshot(nil)
	if len(snap.Nodes) < 2 {
		return false
	}
	nodes := append([]topology.Node(nil), snap.Nodes...)
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].ID < nodes[j].ID })

	placed := make([][2]float64, 0, len(nodes))
	entries := make([]topology.CRDTEntry, 0)
	for _, node := range nodes {
		x, y := node.PosX, node.PosY
		if collides(placed, x, y) {
			x, y = nearestFreeSlot(placed, x, y)
			node.PosX, node.PosY = x, y
			if entry, err := a.crdt.PutNode(node); err == nil {
				entries = append(entries, entry)
			}
		}
		placed = append(placed, [2]float64{x, y})
	}
	if len(entries) == 0 {
		return false
	}
	_ = a.commit(entries...)
	a.notifyTopology()
	return true
}

// Machine cards are about 240x140 on the canvas; keep a small gap between them.
const (
	layoutCellX = 270.0
	layoutCellY = 170.0
)

func collides(placed [][2]float64, x, y float64) bool {
	for _, p := range placed {
		if math.Abs(p[0]-x) < layoutCellX && math.Abs(p[1]-y) < layoutCellY {
			return true
		}
	}
	return false
}

// nearestFreeSlot searches rings of card-sized cells around (x, y) and returns
// the closest position that does not overlap a placed card. The search order is
// fixed so every peer computes the same answer.
func nearestFreeSlot(placed [][2]float64, x, y float64) (float64, float64) {
	for ring := 1; ring < 64; ring++ {
		bestX, bestY, bestD := 0.0, 0.0, math.Inf(1)
		for dy := -ring; dy <= ring; dy++ {
			for dx := -ring; dx <= ring; dx++ {
				if max(abs(dx), abs(dy)) != ring {
					continue
				}
				cx, cy := x+float64(dx)*layoutCellX, y+float64(dy)*layoutCellY
				if collides(placed, cx, cy) {
					continue
				}
				if d := math.Hypot(cx-x, cy-y); d < bestD {
					bestX, bestY, bestD = cx, cy, d
				}
			}
		}
		if !math.IsInf(bestD, 1) {
			return bestX, bestY
		}
	}
	return x, y + layoutCellY*float64(len(placed))
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func (a *App) onMeshNATInfo(info transport.NATInfo) {
	copyInfo := info
	a.natMu.Lock()
	a.lastNAT = &copyInfo
	a.natMu.Unlock()
	a.applyNATInfo(info)
}

func (a *App) applyPendingNAT() {
	a.natMu.Lock()
	info := a.lastNAT
	a.natMu.Unlock()
	if info != nil {
		a.applyNATInfo(*info)
	}
}

func (a *App) applyNATInfo(info transport.NATInfo) {
	if a.crdt == nil || a.store == nil || a.identity == nil {
		return
	}
	if info.Type == topology.MeshNATUnknown || info.Type == "" {
		return
	}
	a.localMu.Lock()
	defer a.localMu.Unlock()
	meshAddr := a.meshActiveAddr()
	if meshAddr == "" {
		return
	}
	local, err := a.store.LoadLocalState()
	if err != nil || local.NATSource == "manual" {
		return
	}
	node, ok := a.crdt.GetNode(a.identity.NodeID)
	if !ok {
		return
	}
	if len(local.Advertise) > 0 || len(node.AdvertiseAddrs) > 0 {
		// An explicit public address is a stronger signal than a reflexive
		// mapping, which is also what a 1:1 NAT looks like.
		return
	}
	meshPort := a.meshPort()
	isNAT := info.BehindNAT
	autoAddrs := MeshAutoAddrs(meshAddr, meshPort)
	if node.IsNAT == isNAT && equalStrings(node.AutoAddrs, autoAddrs) {
		if local.IsNAT != isNAT || local.NATSource != "auto" {
			local.IsNAT = isNAT
			local.NATSource = "auto"
			_ = a.store.SaveLocalState(*local)
		}
		return
	}
	node.IsNAT = isNAT
	node.AutoAddrs = autoAddrs
	entry, err := a.crdt.PutNode(node)
	if err != nil {
		return
	}
	if err := a.store.PutEntries([]topology.CRDTEntry{entry}); err != nil {
		return
	}
	local.IsNAT = isNAT
	local.NATSource = "auto"
	_ = a.store.SaveLocalState(*local)
	if a.transport != nil {
		a.transport.BroadcastEntries([]topology.CRDTEntry{entry})
	}
	a.notifyTopology()
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (a *App) onMeshTelemetry() {
	if web := a.web.Load(); web != nil {
		web.NotifyTelemetry()
	}
}

func (a *App) notifyTopology() {
	if web := a.web.Load(); web != nil {
		web.NotifyTopology()
	}
	a.triggerReconcile()
}

func (a *App) triggerReconcile() {
	select {
	case a.reconcile <- struct{}{}:
	default:
	}
}

func (a *App) reconcileLoop() {
	defer a.wg.Done()
	var timer *time.Timer
	for {
		select {
		case <-a.ctx.Done():
			if timer != nil {
				timer.Stop()
			}
			return
		case <-a.reconcile:
			if timer == nil {
				timer = time.NewTimer(120 * time.Millisecond)
			} else {
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(120 * time.Millisecond)
			}
		case <-timerChannel(timer):
			a.runReconcile()
			timer = nil
		}
	}
}

func timerChannel(timer *time.Timer) <-chan time.Time {
	if timer == nil {
		return nil
	}
	return timer.C
}

func (a *App) telemetryLoop() {
	defer a.wg.Done()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-ticker.C:
			a.refreshTUN()
			a.collectTelemetry()
		}
	}
}

func (a *App) collectTelemetry() {
	_, _, tr, ov := a.netState()
	if tr == nil || ov == nil {
		return
	}
	running, lastErr := ov.Status()
	tunDev, tunErr := a.tunStatus()
	status := transport.DataplaneStatus{
		Running:         running,
		Error:           lastErr,
		ConnectionStats: ov.CollectConnectionStats(),
		TUNDevice:       tunDev,
		TUNError:        tunErr,
		Services:        a.localServices(),

		ShellLocked:   a.opts.DisableShell,
		ShellSessions: a.shellSessions(),
	}
	tr.UpdateLocalTelemetry(status)
}

func (a *App) runReconcile() {
	id, crdt, _, ov := a.netState()
	if ov == nil || crdt == nil || id == nil {
		return
	}
	a.applyNetworkSettings()
	a.enforceShellPolicy()
	a.engineMu.Lock()
	_, _, _, currentOv := a.netState()
	if currentOv != nil {
		_ = currentOv.Apply(a.Snapshot())
	}
	a.engineMu.Unlock()
	a.collectTelemetry()
}

// applyNetworkSettings pushes replicated network settings into the transport
// and updates local mesh addressing and TUN when they change.
func (a *App) applyNetworkSettings() {
	id, crdt, tr, _ := a.netState()
	if id == nil || crdt == nil {
		return
	}
	cfg := crdt.GetConfig()
	excludedChanged, _ := transport.SetExcludedRanges(cfg.EffectiveExcludedRanges())
	effectiveCIDR := cfg.EffectiveMeshCIDR()
	cidrChanged, _ := transport.SetMeshCIDR(effectiveCIDR)
	if (excludedChanged || cidrChanged) && tr != nil {
		tr.RefreshNetwork(a.ctx)
	}
	prefix, err := netip.ParsePrefix(effectiveCIDR)
	if err != nil {
		return
	}
	wantIP := meshtun.AddrForNodeInPrefix(id.NodeID, prefix).String()
	if localNode, ok := crdt.GetNode(id.NodeID); ok && localNode.MeshIP != wantIP {
		localNode.MeshIP = wantIP
		if entry, putErr := crdt.PutNode(localNode); putErr == nil {
			_ = a.commit(entry)
			if web := a.web.Load(); web != nil {
				web.NotifyTopology()
			}
		}
	}
	a.reconcileTUN(prefix, wantIP)
}

// Close shuts down the WebUI, TUN, overlay, unified transport, and store.
func (a *App) Close() error {
	a.closeOnce.Do(func() {
		a.listenApplyMu.Lock()
		defer a.listenApplyMu.Unlock()
		if a.cancel != nil {
			a.cancel()
		}
		if m := a.plugins.Load(); m != nil {
			m.Close()
		}
		if web := a.web.Load(); web != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			if err := web.Close(ctx); err != nil {
				a.closeErr = err
			}
			cancel()
		}
		a.tunMu.Lock()
		tunDev := a.tun
		a.tun = nil
		a.tunMu.Unlock()
		if tunDev != nil {
			if err := tunDev.Close(); err != nil && a.closeErr == nil {
				a.closeErr = err
			}
		}
		_, _, tr, ov := a.netState()
		if ov != nil {
			a.engineMu.Lock()
			if err := ov.Close(); err != nil && a.closeErr == nil {
				a.closeErr = err
			}
			a.engineMu.Unlock()
		}
		if tr != nil {
			if err := tr.Close(); err != nil && a.closeErr == nil {
				a.closeErr = err
			}
		}
		a.wg.Wait()
		if a.store != nil {
			if err := a.store.Close(); err != nil && a.closeErr == nil {
				a.closeErr = err
			}
		}
	})
	return a.closeErr
}

// SocketPath is the local control socket of the node using dataDir.
func SocketPath(dataDir string) string {
	return filepath.Join(dataDir, "portrait.sock")
}

// UIListenAddr reports the actual bound WebUI address.
func (a *App) UIListenAddr() string {
	a.listenMu.RLock()
	addr := a.listenRuntime.UIActiveAddr
	a.listenMu.RUnlock()
	if addr != "" {
		return addr
	}
	return a.uiListenAddr
}

// MeshListenAddr reports the actual bound mesh address.
func (a *App) MeshListenAddr() string { return a.meshActiveAddr() }

func (a *App) localServices() []string {
	if !a.shellAllowed() {
		return []string{plugin.ServiceName}
	}
	services := []string{plugin.ServiceName, term.ServiceName, files.ServiceName}
	if screen.Available() {
		services = append(services, screen.ServiceName)
	}
	return services
}

// shellAllowed reports whether this node accepts remote terminals: `--no-shell`
// wins, otherwise the replicated per-node setting decides.
func (a *App) shellAllowed() bool {
	if runtime.GOOS == "android" || runtime.GOOS == "ios" || a.opts.DisableShell || a.crdt == nil || a.identity == nil {
		return false
	}
	node, ok := a.crdt.GetNode(a.identity.NodeID)
	return !ok || !node.ShellDisabled
}

// trackShell records a live terminal session until the returned func runs.
func (a *App) trackShell(from string, stream net.Conn) func() {
	session := &topology.ShellSession{FromNodeID: from, StartedUnix: time.Now().Unix()}
	a.shellMu.Lock()
	if a.shells == nil {
		a.shells = make(map[*topology.ShellSession]net.Conn)
	}
	a.shells[session] = stream
	a.shellMu.Unlock()
	a.collectTelemetry()
	return func() {
		a.shellMu.Lock()
		delete(a.shells, session)
		a.shellMu.Unlock()
		a.collectTelemetry()
	}
}

// enforceShellPolicy ends live terminals once the node stops allowing them.
func (a *App) enforceShellPolicy() {
	if a.shellAllowed() {
		return
	}
	a.shellMu.Lock()
	streams := make([]net.Conn, 0, len(a.shells))
	for _, stream := range a.shells {
		streams = append(streams, stream)
	}
	a.shellMu.Unlock()
	for _, stream := range streams {
		_ = stream.Close()
	}
}

func (a *App) shellSessions() []topology.ShellSession {
	a.shellMu.Lock()
	defer a.shellMu.Unlock()
	out := make([]topology.ShellSession, 0, len(a.shells))
	for session := range a.shells {
		out = append(out, *session)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedUnix < out[j].StartedUnix })
	return out
}

// OpenTerminal starts a shell (or a single command) on nodeID over the mesh.
func (a *App) OpenTerminal(ctx context.Context, nodeID string, req term.Request) (net.Conn, error) {
	if a.overlay == nil {
		return nil, errors.New("overlay is not running")
	}
	return a.overlay.DialService(ctx, nodeID, term.ServiceName, req)
}

// OpenFiles starts a file operation on nodeID over the mesh.
func (a *App) OpenFiles(ctx context.Context, nodeID string, req files.Request) (net.Conn, error) {
	_, _, _, ov := a.netState()
	if ov == nil {
		return nil, errors.New("overlay is not running")
	}
	return ov.DialService(ctx, nodeID, files.ServiceName, req)
}

// OpenScreen opens a remote desktop stream on nodeID over the mesh.
func (a *App) OpenScreen(ctx context.Context, nodeID string, req screen.Request) (net.Conn, error) {
	_, _, _, ov := a.netState()
	if ov == nil {
		return nil, errors.New("overlay is not running")
	}
	return ov.DialService(ctx, nodeID, screen.ServiceName, req)
}

// RefreshMesh re-detects the public endpoint and NAT behavior.
func (a *App) RefreshMesh() error {
	if a.transport == nil {
		return errors.New("transport is not running")
	}
	a.transport.RefreshNetwork(a.ctx)
	return nil
}

// VerifySession validates a WebUI session token against the current password.
func (a *App) VerifySession(token string) bool {
	hash := a.crdt.GetConfig().PasswordHash
	if token == "" || hash == "" {
		return false
	}
	return pcrypto.VerifySessionToken(a.networkKey, hash, token)
}

// NodeInfo returns the local node identity and network display name.
func (a *App) NodeInfo() (string, string, string) {
	id, crdt, _, _ := a.netState()
	if id == nil || crdt == nil {
		return "", "", ""
	}
	node, _ := crdt.GetNode(id.NodeID)
	return id.NodeID, node.Name, crdt.GetConfig().NetworkName
}

// SelfID returns the local node ID.
func (a *App) SelfID() string {
	id, _, _, _ := a.netState()
	if id == nil {
		return ""
	}
	return id.NodeID
}

// Snapshot returns the current CRDT state plus mesh telemetry.
func (a *App) Snapshot() topology.Snapshot {
	id, crdt, tr, _ := a.netState()
	var telemetry map[string]topology.NodeTelemetry
	if tr != nil {
		telemetry = tr.TelemetrySnapshot()
	}
	snap := crdt.Snapshot(telemetry)
	if id != nil {
		snap.SelfID = id.NodeID
	}
	if tr != nil {
		snap.Mesh = tr.StatusSnapshot()
	}
	listeners := a.listenerSettings()
	snap.Listeners = &listeners
	return snap
}

func (a *App) listenerSettings() topology.ListenerSettings {
	a.listenMu.RLock()
	out := a.listenTarget
	runtime := a.listenRuntime
	a.listenMu.RUnlock()
	out.Advertise = append([]string(nil), out.Advertise...)
	out.UIActiveAddr = runtime.UIActiveAddr
	out.MeshActiveAddr = runtime.MeshActiveAddr
	out.RestartRequired = out.UIAddr != runtime.UIAddr ||
		out.MeshAddr != runtime.MeshAddr ||
		!slices.Equal(out.Advertise, runtime.Advertise)
	return out
}

func (a *App) meshActiveAddr() string {
	a.listenMu.RLock()
	addr := a.listenRuntime.MeshActiveAddr
	a.listenMu.RUnlock()
	if addr != "" {
		return addr
	}
	return a.meshListenAddr
}

func (a *App) meshPort() int {
	a.listenMu.RLock()
	configured := a.listenTarget.MeshAddr
	active := a.listenRuntime.MeshActiveAddr
	a.listenMu.RUnlock()
	if configured == "" {
		configured = a.opts.MeshAddr
	}
	if active == "" {
		active = a.meshListenAddr
	}
	return AddrPort(active, AddrPort(configured, DefaultMeshPort))
}

// Login verifies a password and issues a fresh session token.
func (a *App) Login(password string) (string, error) {
	hash := a.crdt.GetConfig().PasswordHash
	if hash == "" || !pcrypto.VerifyPassword(password, hash) {
		return "", webui.ErrInvalidPassword
	}
	return pcrypto.IssueSessionToken(a.networkKey, hash, 7*24*time.Hour)
}

// ChangePassword verifies the current password, persists a new hash, and
// issues a token signed against the new hash so old sessions are invalidated.
func (a *App) ChangePassword(currentPassword, newPassword string) (string, error) {
	a.configMu.Lock()
	defer a.configMu.Unlock()

	cfg := a.crdt.GetConfig()
	if cfg.PasswordHash == "" || !pcrypto.VerifyPassword(currentPassword, cfg.PasswordHash) {
		return "", webui.ErrInvalidPassword
	}
	hash, err := pcrypto.HashPassword(newPassword)
	if err != nil {
		return "", err
	}
	cfg.PasswordHash = hash
	cfg.UpdatedAt = time.Now().Unix()
	entry, err := a.crdt.PutConfig(cfg)
	if err != nil {
		return "", err
	}
	if err := a.commit(entry); err != nil {
		return "", err
	}
	a.notifyTopology()
	return pcrypto.IssueSessionToken(a.networkKey, hash, 7*24*time.Hour)
}

// RenameNetwork updates the replicated network display name. The password hash
// is preserved so every node and existing WebUI session stays valid.
func (a *App) RenameNetwork(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 64 {
		return "", errors.New("network name must be 1-64 characters")
	}

	a.configMu.Lock()
	defer a.configMu.Unlock()

	cfg := a.crdt.GetConfig()
	if cfg.NetworkName == name {
		return name, nil
	}
	cfg.NetworkName = name
	cfg.UpdatedAt = time.Now().Unix()
	entry, err := a.crdt.PutConfig(cfg)
	if err != nil {
		return "", err
	}
	if err := a.commit(entry); err != nil {
		return "", err
	}
	a.notifyTopology()
	return name, nil
}

// UpdateExcludedRanges replaces the replicated ranges excluded from path
// discovery on every node.
func (a *App) UpdateExcludedRanges(ranges []string) ([]string, error) {
	normalized, err := topology.NormalizeCIDRs(ranges)
	if err != nil {
		return nil, err
	}

	a.configMu.Lock()
	defer a.configMu.Unlock()

	cfg := a.crdt.GetConfig()
	if cfg.ExcludedRanges != nil && slices.Equal(*cfg.ExcludedRanges, normalized) {
		return normalized, nil
	}
	cfg.ExcludedRanges = &normalized
	cfg.UpdatedAt = time.Now().Unix()
	entry, err := a.crdt.PutConfig(cfg)
	if err != nil {
		return nil, err
	}
	if err := a.commit(entry); err != nil {
		return nil, err
	}
	a.notifyTopology()
	return normalized, nil
}

// UpdateMeshCIDR replaces the replicated IPv4 mesh CIDR used for node mesh IPs
// and TUN interfaces across the network.
func (a *App) UpdateMeshCIDR(cidr string) (string, error) {
	normalized, err := topology.NormalizeMeshCIDR(cidr)
	if err != nil {
		return "", err
	}

	a.configMu.Lock()
	defer a.configMu.Unlock()

	cfg := a.crdt.GetConfig()
	if cfg.EffectiveMeshCIDR() == normalized && (cfg.MeshCIDR == normalized || (cfg.MeshCIDR == "" && normalized == topology.DefaultMeshCIDR)) {
		return normalized, nil
	}
	cfg.MeshCIDR = normalized
	cfg.UpdatedAt = time.Now().Unix()
	entry, err := a.crdt.PutConfig(cfg)
	if err != nil {
		return "", err
	}
	if err := a.commit(entry); err != nil {
		return "", err
	}
	a.notifyTopology()
	return normalized, nil
}

// UpdateListeners stores and applies new local listener addresses. WebUI and
// Mesh listeners are rebound in place; if live apply fails the saved settings
// remain and RestartRequired is reported.
func (a *App) UpdateListeners(uiAddr, meshAddr string, advertise []string) (topology.ListenerSettings, error) {
	a.listenApplyMu.Lock()
	defer a.listenApplyMu.Unlock()

	uiAddr, err := NormalizeUIListenAddr(uiAddr)
	if err != nil {
		return topology.ListenerSettings{}, err
	}
	meshAddr, err = NormalizeListenAddr(meshAddr)
	if err != nil {
		return topology.ListenerSettings{}, err
	}
	advertise, err = NormalizeAdvertise(advertise, meshAddr)
	if err != nil {
		return topology.ListenerSettings{}, err
	}
	if err := a.preflightListenerAvailability(uiAddr, meshAddr); err != nil {
		return topology.ListenerSettings{}, err
	}

	a.localMu.Lock()
	local, err := a.store.LoadLocalState()
	if err != nil {
		a.localMu.Unlock()
		return topology.ListenerSettings{}, err
	}
	local.UIAddr = uiAddr
	local.MeshAddr = meshAddr
	local.Advertise = append([]string(nil), advertise...)
	err = a.store.SaveLocalState(*local)
	a.localMu.Unlock()
	if err != nil {
		return topology.ListenerSettings{}, err
	}

	a.listenMu.Lock()
	a.listenTarget = topology.ListenerSettings{
		UIAddr:    uiAddr,
		MeshAddr:  meshAddr,
		Advertise: append([]string(nil), advertise...),
	}
	a.listenMu.Unlock()

	var applyErr error
	if err := a.applyMeshListeners(meshAddr, advertise, local.IsNAT); err != nil {
		applyErr = err
	} else if err := a.applyUIListener(uiAddr); err != nil {
		applyErr = err
	}
	a.notifyTopology()
	settings := a.listenerSettings()
	if applyErr != nil {
		return settings, fmt.Errorf("listener settings saved, but live apply failed: %w", applyErr)
	}
	return settings, nil
}

func (a *App) applyUIListener(uiAddr string) error {
	a.listenMu.RLock()
	current := a.listenRuntime.UIAddr
	a.listenMu.RUnlock()
	if uiAddr == current {
		return nil
	}
	web := a.web.Load()
	if web == nil {
		return errors.New("webui server is not running")
	}

	if UIListenerDisabled(uiAddr) {
		web.StopTCP()
		a.listenMu.Lock()
		a.listenRuntime.UIAddr = UIListenOff
		a.listenRuntime.UIActiveAddr = ""
		a.uiListenAddr = ""
		a.listenMu.Unlock()
		return nil
	}

	actual, err := web.Rebind(a.ctx, uiAddr)
	if err != nil {
		return fmt.Errorf("rebind WebUI on %s: %w", uiAddr, err)
	}
	a.listenMu.Lock()
	a.listenRuntime.UIAddr = uiAddr
	a.listenRuntime.UIActiveAddr = actual
	a.uiListenAddr = actual
	a.listenMu.Unlock()
	return nil
}

func (a *App) applyMeshListeners(meshAddr string, advertise []string, isNAT bool) error {
	a.listenMu.RLock()
	runtime := a.listenRuntime
	a.listenMu.RUnlock()
	meshChanged := meshAddr != runtime.MeshAddr
	advertiseChanged := !slices.Equal(advertise, runtime.Advertise)
	if !meshChanged && !advertiseChanged {
		return nil
	}

	meshActive := runtime.MeshActiveAddr
	if meshChanged {
		actual, err := a.rebindMesh(meshAddr)
		if err != nil {
			return err
		}
		meshActive = actual
	}
	if err := a.applyMeshAdvertise(meshActive, advertise, isNAT); err != nil {
		return err
	}
	a.listenMu.Lock()
	a.listenRuntime.MeshAddr = meshAddr
	a.listenRuntime.MeshActiveAddr = meshActive
	a.listenRuntime.Advertise = append([]string(nil), advertise...)
	a.listenMu.Unlock()
	return nil
}

func (a *App) applyMeshAdvertise(meshActive string, advertise []string, isNAT bool) error {
	id, crdt, _, _ := a.netState()
	if id == nil || crdt == nil {
		return errors.New("mesh is not running")
	}
	node, ok := crdt.GetNode(id.NodeID)
	if !ok {
		return errors.New("local node is missing")
	}
	meshPort := AddrPort(meshActive, DefaultMeshPort)
	node.AdvertiseAddrs = append([]string(nil), advertise...)
	node.AutoAddrs = MeshAutoAddrs(meshActive, meshPort)
	node.IsNAT = isNAT
	entry, err := crdt.PutNode(node)
	if err != nil {
		return err
	}
	return a.commit(entry)
}

func (a *App) rebindMesh(listenAddr string) (string, error) {
	a.stateMu.RLock()
	id := a.identity
	crdt := a.crdt
	networkKey := append([]byte(nil), a.networkKey...)
	oldTransport := a.transport
	oldOverlay := a.overlay
	a.stateMu.RUnlock()
	if id == nil || crdt == nil {
		return "", errors.New("mesh is not running")
	}

	a.localMu.Lock()
	seeds := append([]string(nil), a.localSeeds...)
	a.localMu.Unlock()
	newTransport, newOverlay, err := a.newMeshTransport(id, crdt, networkKey, seeds, listenAddr)
	if err != nil {
		return "", err
	}

	oldActive := a.meshActiveAddr()
	oldPort := AddrPort(oldActive, 0)
	newPort := AddrPort(listenAddr, 0)
	samePort := newPort != 0 && newPort == oldPort

	if !samePort {
		if err := newTransport.Start(a.ctx); err != nil {
			_ = newOverlay.Close()
			_ = newTransport.Close()
			return "", fmt.Errorf("start mesh on %s: %w", listenAddr, err)
		}
		if oldTUN := a.detachTUNForRebind(); oldTUN != nil {
			_ = oldTUN.Close()
		}
		a.swapMesh(newTransport, newOverlay)
		if oldOverlay != nil {
			_ = oldOverlay.Close()
		}
		if oldTransport != nil {
			_ = oldTransport.Close()
		}
	} else {
		if oldTUN := a.detachTUNForRebind(); oldTUN != nil {
			_ = oldTUN.Close()
		}
		if oldOverlay != nil {
			_ = oldOverlay.Close()
		}
		if oldTransport != nil {
			_ = oldTransport.Close()
		}
		a.swapMesh(newTransport, newOverlay)
		if err := newTransport.Start(a.ctx); err != nil {
			_ = newOverlay.Close()
			_ = newTransport.Close()
			restoredTransport, restoredOverlay, restoreErr := a.restoreMeshTransport(id, crdt, networkKey, seeds, oldActive)
			if restoreErr != nil {
				return "", fmt.Errorf("start mesh on %s: %w (rollback failed: %v)", listenAddr, err, restoreErr)
			}
			a.swapMesh(restoredTransport, restoredOverlay)
			a.runReconcile()
			return "", fmt.Errorf("start mesh on %s: %w", listenAddr, err)
		}
	}
	actual := newTransport.ListenAddr()
	a.stateMu.Lock()
	a.meshListenAddr = actual
	a.stateMu.Unlock()
	a.listenMu.Lock()
	a.listenRuntime.MeshActiveAddr = actual
	a.listenMu.Unlock()
	a.runReconcile()
	return actual, nil
}

func (a *App) newMeshTransport(id *pcrypto.NodeIdentity, crdt *topology.CRDT, networkKey []byte, seeds []string, listenAddr string) (*transport.Service, *overlay.Engine, error) {
	tr, err := transport.New(transport.Options{
		Identity:         id,
		NetworkKey:       networkKey,
		ListenAddr:       listenAddr,
		Seeds:            seeds,
		CRDT:             crdt,
		Store:            a.store,
		OnTopologyChange: a.onMeshTopology,
		OnTelemetry:      a.onMeshTelemetry,
		OnNATInfo:        a.onMeshNATInfo,
	})
	if err != nil {
		return nil, nil, err
	}
	ov := overlay.New(overlay.Options{
		SelfNodeID: id.NodeID,
		Transport:  tr,
	})
	a.registerOverlayServices(ov)
	return tr, ov, nil
}

func (a *App) swapMesh(tr *transport.Service, ov *overlay.Engine) {
	a.engineMu.Lock()
	a.stateMu.Lock()
	a.transport = tr
	a.overlay = ov
	a.stateMu.Unlock()
	a.engineMu.Unlock()
}

func (a *App) restoreMeshTransport(id *pcrypto.NodeIdentity, crdt *topology.CRDT, networkKey []byte, seeds []string, listenAddr string) (*transport.Service, *overlay.Engine, error) {
	tr, ov, err := a.newMeshTransport(id, crdt, networkKey, seeds, listenAddr)
	if err != nil {
		return nil, nil, err
	}
	if err := tr.Start(a.ctx); err != nil {
		_ = ov.Close()
		_ = tr.Close()
		return nil, nil, err
	}
	return tr, ov, nil
}

func (a *App) detachTUNForRebind() *meshtun.Device {
	a.tunMu.Lock()
	old := a.tun
	a.tun = nil
	a.tunErr = ""
	a.tunTriedPrefix = netip.Prefix{}
	a.tunTriedSelf = netip.Addr{}
	a.tunMu.Unlock()
	return old
}

func (a *App) preflightListenerAvailability(uiAddr, meshAddr string) error {
	a.listenMu.RLock()
	activeUI := a.listenRuntime.UIActiveAddr
	activeMesh := a.listenRuntime.MeshActiveAddr
	a.listenMu.RUnlock()
	if !UIListenerDisabled(uiAddr) && shouldProbeListenPort(uiAddr, activeUI) {
		ln, err := net.Listen("tcp", uiAddr)
		if err != nil {
			return fmt.Errorf("WebUI address %s is unavailable: %w", uiAddr, err)
		}
		defer ln.Close()
	}
	if shouldProbeListenPort(meshAddr, activeMesh) {
		addr, err := net.ResolveUDPAddr("udp", meshAddr)
		if err != nil {
			return fmt.Errorf("mesh address %s is invalid: %w", meshAddr, err)
		}
		conn, tcp, err := transport.ListenMesh(addr)
		if err != nil {
			return fmt.Errorf("mesh address %s is unavailable: %w", meshAddr, err)
		}
		_ = conn.Close()
		_ = tcp.Close()
	}
	return nil
}

func shouldProbeListenPort(want, active string) bool {
	wantPort := AddrPort(want, 0)
	if wantPort == 0 {
		return true
	}
	return wantPort != AddrPort(active, 0)
}

// PutNode persists, broadcasts, and applies a node update.
func (a *App) PutNode(node topology.Node) (topology.Node, error) {
	a.layoutMu.Lock()
	defer a.layoutMu.Unlock()
	entry, err := a.crdt.PutNode(node)
	if err != nil {
		return topology.Node{}, err
	}
	entries := []topology.CRDTEntry{entry}
	if node.ID == a.identity.NodeID {
		a.localMu.Lock()
		if local, lErr := a.store.LoadLocalState(); lErr == nil {
			if local.IsNAT != node.IsNAT {
				local.NATSource = "manual"
			}
			local.NodeName = node.Name
			local.IsNAT = node.IsNAT
			local.Advertise = append([]string(nil), node.AdvertiseAddrs...)
			_ = a.store.SaveLocalState(*local)
		}
		a.localMu.Unlock()
	}
	if err := a.commit(entries...); err != nil {
		return topology.Node{}, err
	}
	a.notifyTopology()
	if stored, ok := a.crdt.GetNode(node.ID); ok {
		return stored, nil
	}
	return node, nil
}

// PutNodePositions applies a layout change as one atomic commit so every
// client observes the same coordinates and the UI never sees a half-applied
// arrangement.
func (a *App) PutNodePositions(positions map[string]topology.NodePosition) ([]topology.Node, error) {
	a.layoutMu.Lock()
	defer a.layoutMu.Unlock()

	ids := make([]string, 0, len(positions))
	for id := range positions {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	entries := make([]topology.CRDTEntry, 0, len(ids))
	updated := make([]topology.Node, 0, len(ids))
	for _, id := range ids {
		node, ok := a.crdt.GetNode(id)
		if !ok {
			continue
		}
		pos := positions[id]
		if node.PosX == pos.X && node.PosY == pos.Y {
			updated = append(updated, node)
			continue
		}
		node.PosX = pos.X
		node.PosY = pos.Y
		entry, err := a.crdt.PutNode(node)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
		updated = append(updated, node)
	}
	if len(entries) > 0 {
		if err := a.commit(entries...); err != nil {
			return nil, err
		}
		a.notifyTopology()
	}
	return updated, nil
}

// DeleteNode removes a node and every connection that uses it.
func (a *App) DeleteNode(id string) error {
	entries := a.crdt.DeleteNode(id)
	if err := a.commit(entries...); err != nil {
		return err
	}
	a.notifyTopology()
	return nil
}

// PutConnection persists, broadcasts, and applies a connection.
func (a *App) PutConnection(conn topology.Connection) (topology.Connection, error) {
	entry, err := a.crdt.PutConnection(conn)
	if err != nil {
		return topology.Connection{}, err
	}
	if err := a.commit(entry); err != nil {
		return topology.Connection{}, err
	}
	a.notifyTopology()
	return conn, nil
}

// DeleteConnection removes a connection.
func (a *App) DeleteConnection(id string) error {
	if err := a.commit(a.crdt.DeleteConnection(id)); err != nil {
		return err
	}
	a.notifyTopology()
	return nil
}

// InviteToken builds a join token for this network, optionally overriding the
// advertised mesh address.
func (a *App) InviteToken(advertise string) (string, []string, error) {
	seeds := a.inviteSeeds(advertise)
	token, err := pcrypto.EncodeInviteToken(a.networkKey, seeds)
	return token, seeds, err
}

// inviteSeeds chooses addresses that another machine can dial. Reachable peer
// seeds take precedence over a newly joining NAT node's local interface scan;
// the latter is often private, IPv6-only, or not yet NAT-classified.
func (a *App) inviteSeeds(advertise string) []string {
	meshAddr := a.meshActiveAddr()
	meshPort := a.meshPort()
	if strings.TrimSpace(advertise) != "" {
		return filterDialableSeeds([]string{EnsurePort(advertise, meshPort)})
	}

	seeds := make([]string, 0)
	if a.crdt != nil && a.identity != nil {
		if node, ok := a.crdt.GetNode(a.identity.NodeID); ok {
			seeds = append(seeds, node.AdvertiseAddrs...)
		}
		if len(seeds) == 0 {
			seeds = append(seeds, collectPeerSeeds(a.crdt, a.identity.NodeID)...)
		}
	}
	if len(seeds) == 0 {
		seeds = append(seeds, a.localSeeds...)
	}
	if len(seeds) == 0 && a.crdt != nil && a.identity != nil {
		if node, ok := a.crdt.GetNode(a.identity.NodeID); ok && !node.IsNAT {
			seeds = append(seeds, MeshAutoAddrs(meshAddr, meshPort)...)
			if host, _, err := net.SplitHostPort(meshAddr); err == nil && host != "" {
				seeds = append(seeds, EnsurePort(meshAddr, meshPort))
			}
		}
	}
	return filterDialableSeeds(mergeSeeds(seeds))
}

func filterDialableSeeds(seeds []string) []string {
	out := make([]string, 0, len(seeds))
	for _, seed := range mergeSeeds(seeds) {
		host, port, err := net.SplitHostPort(seed)
		if err != nil || strings.TrimSpace(host) == "" || strings.TrimSpace(port) == "" {
			continue
		}
		if host == "0.0.0.0" || host == "::" || host == "[::]" {
			continue
		}
		out = append(out, seed)
	}
	return out
}

func (a *App) commit(entries ...topology.CRDTEntry) error {
	if len(entries) == 0 {
		return nil
	}
	if err := a.store.PutEntries(entries); err != nil {
		return err
	}
	if a.transport != nil {
		a.transport.BroadcastEntries(entries)
	}
	return nil
}

func shortID(id string) string {
	if len(id) <= 6 {
		return id
	}
	return id[:6]
}

// ResetPassword changes the network password offline (the node must be
// stopped) by rewriting the CRDT config entry in the data directory.
func ResetPassword(dataDir, newPassword string) error {
	if strings.TrimSpace(newPassword) == "" {
		return errors.New("new password cannot be empty")
	}
	dataStore, err := store.Open(dataDir)
	if err != nil {
		return err
	}
	defer dataStore.Close()

	local, err := dataStore.LoadLocalState()
	if err != nil {
		return err
	}
	identity := local.Identity
	crdt := topology.NewCRDT(&identity)
	entries, err := dataStore.LoadEntries()
	if err != nil {
		return err
	}
	if err := crdt.LoadEntries(entries); err != nil {
		return err
	}
	hash, err := pcrypto.HashPassword(newPassword)
	if err != nil {
		return err
	}
	cfg := crdt.GetConfig()
	cfg.PasswordHash = hash
	cfg.UpdatedAt = time.Now().Unix()
	if cfg.NetworkName == "" {
		cfg.NetworkName = DefaultNetwork
	}
	entry, err := crdt.PutConfig(cfg)
	if err != nil {
		return err
	}
	return dataStore.PutEntries([]topology.CRDTEntry{entry})
}

// BuildInviteToken builds a join token for a stopped data directory.
func BuildInviteToken(dataDir, advertise string) (string, []string, error) {
	dataStore, err := store.Open(dataDir)
	if err != nil {
		return "", nil, err
	}
	defer dataStore.Close()

	local, err := dataStore.LoadLocalState()
	if err != nil {
		return "", nil, err
	}
	meshPort := AddrPort(local.MeshAddr, DefaultMeshPort)
	seeds := make([]string, 0)
	if strings.TrimSpace(advertise) != "" {
		seeds = append(seeds, EnsurePort(advertise, meshPort))
	} else {
		for _, addr := range local.Advertise {
			if ensured := EnsurePort(addr, meshPort); ensured != "" {
				seeds = append(seeds, ensured)
			}
		}
		if len(seeds) == 0 && !local.IsNAT {
			seeds = append(seeds, MeshAutoAddrs(local.MeshAddr, meshPort)...)
		}
		if len(seeds) == 0 {
			seeds = append(seeds, local.Seeds...)
		}
	}
	seeds = filterDialableSeeds(seeds)
	token, err := pcrypto.EncodeInviteToken(local.NetworkKey, seeds)
	if err != nil {
		return "", nil, err
	}
	if len(seeds) == 0 {
		seeds = []string{}
	}
	return token, seeds, nil
}

// PrintInviteToken is kept as an alias for callers that use the CLI helper
// naming from the original design.
func PrintInviteToken(dataDir, advertise string) (string, []string, error) {
	return BuildInviteToken(dataDir, advertise)
}

var _ webui.Controller = (*App)(nil)

// registerOverlayServices wires the mesh services this node advertises.
func (a *App) registerOverlayServices(eng *overlay.Engine) {
	eng.RegisterService(plugin.ServiceName, func(ctx context.Context, args json.RawMessage) (overlay.ServiceSession, error) {
		m := a.plugins.Load()
		if m == nil {
			return nil, errors.New("plugins unavailable")
		}
		handler, err := m.Serve(ctx, args)
		return overlay.ServiceSession(handler), err
	})
	eng.RegisterService("ping", func(ctx context.Context, args json.RawMessage) (overlay.ServiceSession, error) {
		return func(stream net.Conn) {
			_ = stream.Close()
		}, nil
	})
	if a.opts.DisableShell {
		return
	}
	shell := term.Handler(a.shellAllowed)
	eng.RegisterService(term.ServiceName, func(ctx context.Context, args json.RawMessage) (overlay.ServiceSession, error) {
		session, err := shell(ctx, args)
		if err != nil {
			return nil, err
		}
		from := overlay.ServiceOrigin(ctx)
		return func(stream net.Conn) {
			done := a.trackShell(from, stream)
			defer done()
			session(stream)
		}, nil
	})
	serveFiles := files.Handler(a.shellAllowed)
	eng.RegisterService(files.ServiceName, func(ctx context.Context, args json.RawMessage) (overlay.ServiceSession, error) {
		session, err := serveFiles(ctx, args)
		if err != nil {
			return nil, err
		}
		return session, nil
	})
	serveScreen := screen.Handler(a.shellAllowed)
	eng.RegisterService(screen.ServiceName, func(ctx context.Context, args json.RawMessage) (overlay.ServiceSession, error) {
		session, err := serveScreen(ctx, args)
		if err != nil {
			return nil, err
		}
		return session, nil
	})
}

// JoinNetwork joins an existing mesh network at runtime using either a raw
// invite token or a pasted "portrait join <token>" command. When already a
// member of the same network, it merges any new seed endpoints and returns
// alreadyMember=true.
func (a *App) JoinNetwork(rawToken string) (alreadyMember bool, err error) {
	a.listenApplyMu.Lock()
	defer a.listenApplyMu.Unlock()

	token := pcrypto.ExtractInviteToken(rawToken)
	key, seeds, err := pcrypto.DecodeInviteToken(token)
	if err != nil {
		return false, err
	}

	a.configMu.Lock()
	defer a.configMu.Unlock()

	if bytes.Equal(a.networkKey, key) {
		a.localMu.Lock()
		local, loadErr := a.store.LoadLocalState()
		if loadErr == nil && local != nil {
			local.Seeds = mergeSeeds(local.Seeds, seeds)
			a.localSeeds = append([]string(nil), local.Seeds...)
			_ = a.store.SaveLocalState(*local)
		}
		a.localMu.Unlock()
		if a.transport != nil && len(seeds) > 0 {
			a.transport.AddSeeds(seeds)
			a.transport.RefreshNetwork(a.ctx)
		}
		return true, nil
	}

	newID, err := pcrypto.GenerateNodeIdentity()
	if err != nil {
		return false, fmt.Errorf("generate node identity: %w", err)
	}

	a.localMu.Lock()
	local, err := a.store.LoadLocalState()
	a.localMu.Unlock()
	if err != nil {
		return false, err
	}

	if m := a.plugins.Load(); m != nil {
		m.Pause()
		defer m.Resume()
	}

	// Shut down the previous network dataplane cleanly while keeping the HTTP
	// server and local control socket alive for connected WebUI/desktop clients.
	a.tunMu.Lock()
	oldTUN := a.tun
	a.tun = nil
	a.tunErr = ""
	a.tunTriedPrefix = netip.Prefix{}
	a.tunTriedSelf = netip.Addr{}
	a.tunMu.Unlock()
	if oldTUN != nil {
		_ = oldTUN.Close()
	}

	a.engineMu.Lock()
	oldOverlay := a.overlay
	a.engineMu.Unlock()
	a.stateMu.Lock()
	oldTransport := a.transport
	a.overlay = nil
	a.transport = nil
	a.stateMu.Unlock()
	if oldOverlay != nil {
		_ = oldOverlay.Close()
	}
	if oldTransport != nil {
		_ = oldTransport.Close()
	}

	if err := a.store.ClearEntries(); err != nil {
		return false, fmt.Errorf("clear previous network state: %w", err)
	}

	local.Identity = *newID
	local.NetworkKey = append([]byte(nil), key...)
	local.Seeds = mergeSeeds(seeds)
	local.Joined = true
	a.localMu.Lock()
	a.localSeeds = append([]string(nil), local.Seeds...)
	saveErr := a.store.SaveLocalState(*local)
	a.localMu.Unlock()
	if saveErr != nil {
		return false, fmt.Errorf("save local state: %w", saveErr)
	}

	newCRDT := topology.NewCRDT(newID)
	_, _ = transport.SetExcludedRanges(topology.DefaultExcludedRanges)
	_, _ = transport.SetMeshCIDR(topology.DefaultMeshCIDR)
	meshPrefix := netip.MustParsePrefix(topology.DefaultMeshCIDR)

	listenAddr := local.MeshAddr
	if listenAddr == "" {
		listenAddr = DefaultMeshAddr
	}
	netKeyCopy := append([]byte(nil), key...)
	newTransport, err := transport.New(transport.Options{
		Identity:         newID,
		NetworkKey:       netKeyCopy,
		ListenAddr:       listenAddr,
		Seeds:            local.Seeds,
		CRDT:             newCRDT,
		Store:            a.store,
		OnTopologyChange: a.onMeshTopology,
		OnTelemetry:      a.onMeshTelemetry,
		OnNATInfo:        a.onMeshNATInfo,
	})
	if err != nil {
		return false, fmt.Errorf("create transport: %w", err)
	}
	newOverlay := overlay.New(overlay.Options{
		SelfNodeID: newID.NodeID,
		Transport:  newTransport,
	})
	a.registerOverlayServices(newOverlay)

	a.stateMu.Lock()
	a.identity = newID
	a.networkKey = netKeyCopy
	a.crdt = newCRDT
	a.transport = newTransport
	a.overlay = newOverlay
	a.stateMu.Unlock()

	if err := newTransport.Start(a.ctx); err != nil {
		_ = newTransport.Close()
		return false, fmt.Errorf("start transport: %w", err)
	}
	listenActual := newTransport.ListenAddr()
	a.stateMu.Lock()
	a.meshListenAddr = listenActual
	a.stateMu.Unlock()
	a.listenMu.Lock()
	a.listenRuntime.MeshAddr = listenAddr
	a.listenRuntime.MeshActiveAddr = listenActual
	a.listenRuntime.Advertise = append([]string(nil), local.Advertise...)
	a.listenMu.Unlock()

	meshPort := AddrPort(listenActual, DefaultMeshPort)
	autoAddrs := MeshAutoAddrs(listenActual, meshPort)
	node := topology.Node{
		ID:             newID.NodeID,
		Name:           local.NodeName,
		Version:        buildinfo.Version,
		Build:          buildinfo.Build,
		Commit:         buildinfo.Commit,
		BuildTime:      buildinfo.BuildTime,
		PublicKey:      newID.PublicKey,
		MeshIP:         meshtun.AddrForNodeInPrefix(newID.NodeID, meshPrefix).String(),
		AdvertiseAddrs: append([]string(nil), local.Advertise...),
		AutoAddrs:      autoAddrs,
		IsNAT:          local.IsNAT,
	}
	node.PosX, node.PosY = initialNodePosition(newCRDT.Snapshot(nil))
	nodeEntry, err := newCRDT.PutNode(node)
	if err != nil {
		return false, err
	}
	bootstrap := []topology.CRDTEntry{nodeEntry}
	if err := a.store.PutEntries(bootstrap); err != nil {
		return false, err
	}
	newTransport.BroadcastEntries(bootstrap)

	a.runReconcile()
	a.notifyTopology()
	return false, nil
}

// OwnerHandler is for authenticated in-process shells only; it bypasses login.
func (a *App) OwnerHandler() http.Handler { return a.web.Load().OwnerHandler() }
