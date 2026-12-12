package webui

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	pcrypto "portrait/internal/crypto"
	"portrait/internal/files"
	"portrait/internal/screen"
	"portrait/internal/term"
	"portrait/internal/topology"
	webassets "portrait/web"
)

const (
	sessionCookieName = "portrait_session"
	sessionTTL        = 7 * 24 * time.Hour
	maxRequestBody    = 1 << 20
)

// ErrInvalidPassword is returned by a Controller when the supplied password is
// wrong (login) or when the current password does not match (password change).
var ErrInvalidPassword = errors.New("invalid password")

// Controller is the clean boundary between the HTTP/WebSocket transport and
// the application orchestrator. It must not expose transport or mesh types.
type Controller interface {
	VerifySession(token string) bool
	NodeInfo() (nodeID, nodeName, networkName string)
	SelfID() string
	Snapshot() topology.Snapshot

	Login(password string) (token string, err error)
	ChangePassword(currentPassword, newPassword string) (token string, err error)
	RenameNetwork(name string) (string, error)
	UpdateExcludedRanges(ranges []string) ([]string, error)
	UpdateMeshCIDR(cidr string) (string, error)
	JoinNetwork(token string) (alreadyMember bool, err error)
	TUNState() topology.TUNState
	SetTUNEnabled(enabled bool) (topology.TUNState, error)

	PutNode(node topology.Node) (topology.Node, error)
	PutNodePositions(positions map[string]topology.NodePosition) ([]topology.Node, error)
	DeleteNode(id string) error
	PutPort(port topology.Port) (topology.Port, error)
	DeletePort(id string) error
	PutWire(wire topology.Wire) (topology.Wire, error)
	DeleteWire(id string) error

	InviteToken(advertise string) (token string, seeds []string, err error)
	RefreshMesh() error
	OpenTerminal(ctx context.Context, nodeID string, req term.Request) (net.Conn, error)
	OpenFiles(ctx context.Context, nodeID string, req files.Request) (net.Conn, error)
	OpenScreen(ctx context.Context, nodeID string, req screen.Request) (net.Conn, error)
}

type wsClient struct {
	conn      *websocket.Conn
	send      chan []byte
	done      chan struct{}
	closeOnce sync.Once
	writeMu   sync.Mutex
}

func (c *wsClient) stop() {
	c.closeOnce.Do(func() {
		close(c.done)
		_ = c.conn.Close()
	})
}

func (c *wsClient) enqueue(data []byte) bool {
	select {
	case <-c.done:
		return false
	default:
	}
	select {
	case c.send <- data:
		return true
	default:
		c.stop()
		return false
	}
}

func (c *wsClient) writeLoop() {
	ping := time.NewTicker(30 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-c.done:
			return
		case data := <-c.send:
			c.writeMu.Lock()
			_ = c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			err := c.conn.WriteMessage(websocket.TextMessage, data)
			c.writeMu.Unlock()
			if err != nil {
				c.stop()
				return
			}
		case <-ping.C:
			c.writeMu.Lock()
			_ = c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			err := c.conn.WriteMessage(websocket.PingMessage, nil)
			c.writeMu.Unlock()
			if err != nil {
				c.stop()
				return
			}
		}
	}
}

// Server is the mandatory-auth WebUI HTTP/WebSocket server.
type Server struct {
	ctrl     Controller
	static   fs.FS
	handler  http.Handler
	upgrader websocket.Upgrader

	mu      sync.Mutex
	clients map[*wsClient]struct{}

	listener   net.Listener
	httpServer *http.Server
	mux        *http.ServeMux
	local      *http.Server
}

// New constructs a server. Routing and middleware are fully assembled before
// Start is called, so Handler can also be used with httptest.
func New(ctrl Controller) (*Server, error) {
	static, err := webassets.DistFS()
	if err != nil {
		return nil, err
	}
	s := &Server{
		ctrl:     ctrl,
		static:   static,
		clients:  make(map[*wsClient]struct{}),
		upgrader: websocket.Upgrader{HandshakeTimeout: 10 * time.Second, CheckOrigin: func(*http.Request) bool { return true }},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/auth/status", s.handleAuthStatus)
	mux.HandleFunc("POST /api/auth/login", s.handleLogin)
	mux.HandleFunc("POST /api/auth/logout", s.handleLogout)
	mux.HandleFunc("POST /api/auth/password", s.handleChangePassword)
	mux.HandleFunc("PUT /api/network", s.handleRenameNetwork)
	mux.HandleFunc("PUT /api/network/excluded-ranges", s.handleUpdateExcludedRanges)
	mux.HandleFunc("PUT /api/network/mesh-cidr", s.handleUpdateMeshCIDR)
	mux.HandleFunc("POST /api/network/join", s.handleJoinNetwork)
	mux.HandleFunc("GET /api/tun", s.handleGetTUN)
	mux.HandleFunc("PUT /api/tun", s.handleSetTUN)
	mux.HandleFunc("GET /api/topology", s.handleTopology)
	mux.HandleFunc("PUT /api/nodes/positions", s.handleUpdateNodePositions)
	mux.HandleFunc("PUT /api/nodes/{id}", s.handleUpdateNode)
	mux.HandleFunc("DELETE /api/nodes/{id}", s.handleDeleteNode)
	mux.HandleFunc("POST /api/ports", s.handleCreatePort)
	mux.HandleFunc("PUT /api/ports/{id}", s.handleUpdatePort)
	mux.HandleFunc("DELETE /api/ports/{id}", s.handleDeletePort)
	mux.HandleFunc("POST /api/wires", s.handleCreateWire)
	mux.HandleFunc("PUT /api/wires/{id}", s.handleUpdateWire)
	mux.HandleFunc("DELETE /api/wires/{id}", s.handleDeleteWire)
	mux.HandleFunc("GET /api/network/token", s.handleNetworkToken)
	mux.HandleFunc("POST /api/mesh/refresh", s.handleRefreshMesh)
	mux.HandleFunc("GET /ws/events", s.handleWSEvents)
	mux.HandleFunc("GET /ws/term", s.handleWSTerm)
	mux.HandleFunc("GET /ws/screen", s.handleWSScreen)
	mux.HandleFunc("GET /api/nodes/{id}/files", s.handleFilesList)
	mux.HandleFunc("GET /api/nodes/{id}/files/download", s.handleFilesDownload)
	mux.HandleFunc("POST /api/nodes/{id}/files/upload", s.handleFilesUpload)
	mux.HandleFunc("POST /api/nodes/{id}/files/op", s.handleFilesOp)
	mux.HandleFunc("/", s.handleStatic)

	s.mux = mux
	s.handler = s.authMiddleware(mux)
	return s, nil
}

// Handler returns the fully wrapped HTTP handler.
func (s *Server) Handler() http.Handler { return s.handler }

// Start listens on addr and serves until ctx is cancelled or Close is called.
func (s *Server) Start(ctx context.Context, addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	s.listener = ln
	s.httpServer = &http.Server{
		Handler:           s.handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.httpServer.Shutdown(shutdownCtx)
	}()
	go func() {
		_ = s.httpServer.Serve(ln)
	}()
	return nil
}

// ListenAddr reports the actual bound address (useful with ":0").
func (s *Server) ListenAddr() string {
	if s.listener == nil {
		return ""
	}
	return s.listener.Addr().String()
}

// Close stops the HTTP server and all WebSocket clients.
func (s *Server) Close(ctx context.Context) error {
	s.mu.Lock()
	clients := make([]*wsClient, 0, len(s.clients))
	for c := range s.clients {
		clients = append(clients, c)
	}
	s.clients = make(map[*wsClient]struct{})
	s.mu.Unlock()
	for _, c := range clients {
		c.stop()
	}
	if s.local != nil {
		_ = s.local.Shutdown(ctx)
	}
	if s.httpServer == nil {
		return nil
	}
	err := s.httpServer.Shutdown(ctx)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func (s *Server) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		isAPI := strings.HasPrefix(p, "/api/")
		isWS := strings.HasPrefix(p, "/ws/")
		if !isAPI && !isWS {
			next.ServeHTTP(w, r)
			return
		}
		if r.Method == http.MethodGet && p == "/api/auth/status" {
			next.ServeHTTP(w, r)
			return
		}
		if r.Method == http.MethodPost && p == "/api/auth/login" {
			next.ServeHTTP(w, r)
			return
		}
		token := requestToken(r)
		if token != "" && s.ctrl.VerifySession(token) {
			next.ServeHTTP(w, r)
			return
		}
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	})
}

func requestToken(r *http.Request) string {
	if c, err := r.Cookie(sessionCookieName); err == nil && strings.TrimSpace(c.Value) != "" {
		return c.Value
	}
	if token := bearerToken(r); token != "" {
		return token
	}
	if strings.HasPrefix(r.URL.Path, "/ws/") {
		return strings.TrimSpace(r.URL.Query().Get("token"))
	}
	return ""
}

func bearerToken(r *http.Request) string {
	header := strings.TrimSpace(r.Header.Get("Authorization"))
	if header == "" {
		return ""
	}
	parts := strings.SplitN(header, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return ""
	}
	return strings.TrimSpace(parts[1])
}

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	nodeID, nodeName, networkName := s.ctrl.NodeInfo()
	authenticated := isLocalRequest(r) || s.ctrl.VerifySession(requestToken(r))
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": authenticated,
		"nodeId":        nodeID,
		"nodeName":      nodeName,
		"networkName":   networkName,
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request"})
		return
	}
	token, err := s.ctrl.Login(req.Password)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid password"})
		return
	}
	setSessionCookie(w, token)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "token": token})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
		Expires:  time.Unix(1, 0),
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request"})
		return
	}
	if strings.TrimSpace(req.NewPassword) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "new password required"})
		return
	}
	token, err := s.ctrl.ChangePassword(req.CurrentPassword, req.NewPassword)
	if err != nil {
		if errors.Is(err, ErrInvalidPassword) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid password"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	setSessionCookie(w, token)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "token": token})
}

func (s *Server) handleRenameNetwork(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request"})
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len([]rune(name)) > 64 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "network name must be 1-64 characters"})
		return
	}
	updated, err := s.ctrl.RenameNetwork(name)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"networkName": updated})
}

func (s *Server) handleUpdateExcludedRanges(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Ranges []string `json:"ranges"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request"})
		return
	}
	if _, err := topology.NormalizeCIDRs(req.Ranges); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	updated, err := s.ctrl.UpdateExcludedRanges(req.Ranges)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"excludedRanges": updated})
}

func (s *Server) handleUpdateMeshCIDR(w http.ResponseWriter, r *http.Request) {
	var req struct {
		MeshCIDR string `json:"meshCidr"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request"})
		return
	}
	if _, err := topology.NormalizeMeshCIDR(req.MeshCIDR); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	updated, err := s.ctrl.UpdateMeshCIDR(req.MeshCIDR)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"meshCidr": updated})
}

func (s *Server) handleJoinNetwork(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token string `json:"token"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request"})
		return
	}
	token := pcrypto.ExtractInviteToken(req.Token)
	if _, _, err := pcrypto.DecodeInviteToken(token); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	alreadyMember, err := s.ctrl.JoinNetwork(token)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "alreadyMember": alreadyMember})
}

func (s *Server) handleGetTUN(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.ctrl.TUNState())
}

func (s *Server) handleSetTUN(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request"})
		return
	}
	state, err := s.ctrl.SetTUNEnabled(req.Enabled)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, state)
}

func (s *Server) handleTopology(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, sanitizeSnapshot(s.ctrl.Snapshot()))
}

func (s *Server) handleUpdateNode(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	snap := s.ctrl.Snapshot()
	var existing *topology.Node
	for i := range snap.Nodes {
		if snap.Nodes[i].ID == id {
			node := snap.Nodes[i]
			existing = &node
			break
		}
	}
	if existing == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "node not found"})
		return
	}
	var patch struct {
		Name           *string   `json:"name"`
		PosX           *float64  `json:"posX"`
		PosY           *float64  `json:"posY"`
		AdvertiseAddrs *[]string `json:"advertiseAddrs"`
		IsNAT          *bool     `json:"isNat"`
		ShellDisabled  *bool     `json:"shellDisabled"`
	}
	if err := decodeJSON(w, r, &patch); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request"})
		return
	}
	if patch.Name != nil {
		existing.Name = *patch.Name
	}
	if patch.PosX != nil {
		existing.PosX = *patch.PosX
	}
	if patch.PosY != nil {
		existing.PosY = *patch.PosY
	}
	if patch.AdvertiseAddrs != nil {
		existing.AdvertiseAddrs = *patch.AdvertiseAddrs
	}
	if patch.IsNAT != nil {
		existing.IsNAT = *patch.IsNAT
	}
	if patch.ShellDisabled != nil {
		existing.ShellDisabled = *patch.ShellDisabled
	}
	updated, err := s.ctrl.PutNode(*existing)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleUpdateNodePositions(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Positions map[string]topology.NodePosition `json:"positions"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request"})
		return
	}
	if len(req.Positions) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "positions are required"})
		return
	}
	nodes, err := s.ctrl.PutNodePositions(req.Positions)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"nodes": nodes})
}

func (s *Server) handleDeleteNode(w http.ResponseWriter, r *http.Request) {
	if err := s.ctrl.DeleteNode(r.PathValue("id")); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleCreatePort(w http.ResponseWriter, r *http.Request) {
	var port topology.Port
	if err := decodeJSON(w, r, &port); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request"})
		return
	}
	if port.ID == "" {
		port.ID = "port-" + randomHex(4)
	}
	if port.Deck == "" {
		port.Deck = port.Kind.DefaultDeck()
	}
	if !port.Kind.IsValid() {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid port kind"})
		return
	}
	if !nodeExists(s.ctrl.Snapshot(), port.NodeID) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "node not found"})
		return
	}
	created, err := s.ctrl.PutPort(port)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (s *Server) handleUpdatePort(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	snap := s.ctrl.Snapshot()
	var existing *topology.Port
	for i := range snap.Ports {
		if snap.Ports[i].ID == id {
			port := snap.Ports[i]
			existing = &port
			break
		}
	}
	if existing == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "port not found"})
		return
	}
	var patch struct {
		NodeID     *string            `json:"nodeId"`
		Deck       *topology.DeckType `json:"deck"`
		Kind       *topology.PortKind `json:"kind"`
		Name       *string            `json:"name"`
		Protocol   *string            `json:"protocol"`
		ListenAddr *string            `json:"listenAddr"`
		TargetAddr *string            `json:"targetAddr"`
		Managed    *bool              `json:"managed"`
	}
	if err := decodeJSON(w, r, &patch); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request"})
		return
	}
	if patch.NodeID != nil {
		existing.NodeID = *patch.NodeID
	}
	if patch.Kind != nil {
		existing.Kind = *patch.Kind
	}
	if patch.Deck != nil {
		existing.Deck = *patch.Deck
	}
	if patch.Name != nil {
		existing.Name = *patch.Name
	}
	if patch.Protocol != nil {
		existing.Protocol = *patch.Protocol
	}
	if patch.ListenAddr != nil {
		existing.ListenAddr = *patch.ListenAddr
	}
	if patch.TargetAddr != nil {
		existing.TargetAddr = *patch.TargetAddr
	}
	if patch.Managed != nil {
		existing.Managed = *patch.Managed
	}
	if existing.Deck == "" {
		existing.Deck = existing.Kind.DefaultDeck()
	}
	if !existing.Kind.IsValid() {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid port kind"})
		return
	}
	if !nodeExists(snap, existing.NodeID) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "node not found"})
		return
	}
	updated, err := s.ctrl.PutPort(*existing)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleDeletePort(w http.ResponseWriter, r *http.Request) {
	if err := s.ctrl.DeletePort(r.PathValue("id")); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleCreateWire(w http.ResponseWriter, r *http.Request) {
	var wire topology.Wire
	if err := decodeJSON(w, r, &wire); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request"})
		return
	}
	if wire.ID == "" {
		wire.ID = "wire-" + randomHex(4)
	}
	if wire.Priority == 0 {
		wire.Priority = 100
	}
	normalized, err := normalizeWire(s.ctrl.Snapshot(), wire)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	created, err := s.ctrl.PutWire(normalized)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (s *Server) handleUpdateWire(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	snap := s.ctrl.Snapshot()
	var existing *topology.Wire
	for i := range snap.Wires {
		if snap.Wires[i].ID == id {
			wire := snap.Wires[i]
			existing = &wire
			break
		}
	}
	if existing == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "wire not found"})
		return
	}
	var patch struct {
		Name         *string             `json:"name"`
		SourceNodeID *string             `json:"sourceNodeId"`
		SourcePortID *string             `json:"sourcePortId"`
		TargetNodeID *string             `json:"targetNodeId"`
		TargetPortID *string             `json:"targetPortId"`
		ViaNodeIDs   *[]string           `json:"viaNodeIds"`
		Enabled      *bool               `json:"enabled"`
		Priority     *int                `json:"priority"`
		Rule         *topology.RuleMatch `json:"rule"`
	}
	if err := decodeJSON(w, r, &patch); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request"})
		return
	}
	if patch.Name != nil {
		existing.Name = *patch.Name
	}
	if patch.SourceNodeID != nil {
		existing.SourceNodeID = *patch.SourceNodeID
	}
	if patch.SourcePortID != nil {
		existing.SourcePortID = *patch.SourcePortID
	}
	if patch.TargetNodeID != nil {
		existing.TargetNodeID = *patch.TargetNodeID
	}
	if patch.TargetPortID != nil {
		existing.TargetPortID = *patch.TargetPortID
	}
	if patch.ViaNodeIDs != nil {
		existing.ViaNodeIDs = *patch.ViaNodeIDs
	}
	if patch.Enabled != nil {
		existing.Enabled = *patch.Enabled
	}
	if patch.Priority != nil {
		existing.Priority = *patch.Priority
	}
	if patch.Rule != nil {
		existing.Rule = patch.Rule
	}
	normalized, err := normalizeWire(snap, *existing)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	updated, err := s.ctrl.PutWire(normalized)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleDeleteWire(w http.ResponseWriter, r *http.Request) {
	if err := s.ctrl.DeleteWire(r.PathValue("id")); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleNetworkToken(w http.ResponseWriter, r *http.Request) {
	token, seeds, err := s.ctrl.InviteToken(strings.TrimSpace(r.URL.Query().Get("advertise")))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if seeds == nil {
		seeds = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"token":       token,
		"joinCommand": "portrait join " + token,
		"seeds":       seeds,
	})
}

func (s *Server) handleRefreshMesh(w http.ResponseWriter, r *http.Request) {
	if err := s.ctrl.RefreshMesh(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleWSEvents(w http.ResponseWriter, r *http.Request) {
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	client := &wsClient{
		conn: conn,
		send: make(chan []byte, 64),
		done: make(chan struct{}),
	}
	s.mu.Lock()
	s.clients[client] = struct{}{}
	s.mu.Unlock()
	go client.writeLoop()

	initial, err := json.Marshal(map[string]any{
		"type":     "snapshot",
		"snapshot": sanitizeSnapshot(s.ctrl.Snapshot()),
	})
	if err == nil {
		client.enqueue(initial)
	}

	conn.SetReadLimit(maxRequestBody)
	_ = conn.SetReadDeadline(time.Now().Add(60 * time.Second))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(60 * time.Second))
	})
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			break
		}
	}
	s.removeClient(client)
}

func (s *Server) removeClient(client *wsClient) {
	s.mu.Lock()
	delete(s.clients, client)
	s.mu.Unlock()
	client.stop()
}

func (s *Server) broadcast(payload []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for client := range s.clients {
		if !client.enqueue(payload) {
			delete(s.clients, client)
		}
	}
}

// NotifyTopology pushes a fresh sanitized snapshot to all WebSocket clients.
func (s *Server) NotifyTopology() {
	payload, err := json.Marshal(map[string]any{
		"type":     "topology",
		"snapshot": sanitizeSnapshot(s.ctrl.Snapshot()),
	})
	if err != nil {
		return
	}
	s.broadcast(payload)
}

// NotifyTelemetry pushes the current telemetry map to all WebSocket clients.
func (s *Server) NotifyTelemetry() {
	snap := s.ctrl.Snapshot()
	telemetry := snap.Telemetry
	if telemetry == nil {
		telemetry = map[string]topology.NodeTelemetry{}
	}
	payload, err := json.Marshal(map[string]any{
		"type":      "telemetry",
		"telemetry": telemetry,
		"mesh":      snap.Mesh,
	})
	if err != nil {
		return
	}
	s.broadcast(payload)
}

func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/ws/") {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if name == "" || name == "." || strings.HasSuffix(name, "/") {
		name += "index.html"
	}
	data, err := fs.ReadFile(s.static, name)
	if err != nil {
		name = "index.html"
		data, err = fs.ReadFile(s.static, name)
		if err != nil {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, "Portrait web UI is not built into this binary. Run `make build` (or `make web-build` before `go build`).\n")
			return
		}
	}
	contentType := mime.TypeByExtension(path.Ext(name))
	if name == "index.html" {
		contentType = "text/html; charset=utf-8"
		w.Header().Set("Cache-Control", "no-cache")
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", contentType)
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = w.Write(data)
}

func sanitizeSnapshot(snap topology.Snapshot) topology.Snapshot {
	snap.Config.PasswordHash = ""
	return snap
}

func nodeExists(snap topology.Snapshot, nodeID string) bool {
	if nodeID == "" {
		return false
	}
	for _, node := range snap.Nodes {
		if node.ID == nodeID {
			return true
		}
	}
	return false
}

func normalizeWire(snap topology.Snapshot, wire topology.Wire) (topology.Wire, error) {
	var src, dst *topology.Port
	for i := range snap.Ports {
		port := snap.Ports[i]
		switch port.ID {
		case wire.SourcePortID:
			src = &port
		case wire.TargetPortID:
			dst = &port
		}
	}
	if src == nil {
		return wire, errors.New("source port not found")
	}
	if dst == nil {
		return wire, errors.New("target port not found")
	}
	if !src.Kind.CanBeSource() {
		return wire, errors.New("source port kind cannot be a source")
	}
	if !dst.Kind.CanBeTarget() {
		return wire, errors.New("target port kind cannot be a target")
	}
	if dst.Kind == topology.PortDirectExit && src.Kind != topology.PortLocalProxy {
		return wire, errors.New("direct exit targets require a local proxy source")
	}
	wire.SourceNodeID = src.NodeID
	wire.TargetNodeID = dst.NodeID
	return wire, nil
}

func setSessionCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(sessionTTL / time.Second),
	})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody))
	return dec.Decode(dst)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func randomHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return strings.Repeat("0", n*2)
	}
	return hex.EncodeToString(buf)
}
