package overlay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"time"
)

// NetworkService marks a request for a named node service (terminal, files,
// ...) instead of a TCP/UDP address. The request Address is the service name.
const NetworkService = "svc"

// ServiceSession serves an accepted service stream until it returns.
type ServiceSession func(stream net.Conn)

// ServiceHandler validates a service request and returns the session that
// serves it. Returning an error rejects the request before any data flows.
type ServiceHandler func(ctx context.Context, args json.RawMessage) (ServiceSession, error)

type originKey struct{}

// ServiceOrigin reports the node that opened the service request served with ctx.
func ServiceOrigin(ctx context.Context) string {
	origin, _ := ctx.Value(originKey{}).(string)
	return origin
}

// RegisterService exposes a named service to every node of the mesh.
func (e *Engine) RegisterService(name string, handler ServiceHandler) {
	e.servicesMu.Lock()
	defer e.servicesMu.Unlock()
	if e.services == nil {
		e.services = make(map[string]ServiceHandler)
	}
	e.services[name] = handler
}

func (e *Engine) service(name string) (ServiceHandler, bool) {
	e.servicesMu.RLock()
	defer e.servicesMu.RUnlock()
	handler, ok := e.services[name]
	return handler, ok
}

func (e *Engine) handleServiceFinal(stream net.Conn, req requestHeader) {
	handler, ok := e.service(req.Address)
	if !ok {
		_ = writeError(stream, fmt.Errorf("overlay: service %q is not available on this node", req.Address))
		return
	}
	session, err := handler(context.WithValue(e.ctx, originKey{}, req.Origin), req.Args)
	if err != nil {
		_ = writeError(stream, err)
		return
	}
	if err := writeOK(stream); err != nil {
		return
	}
	session(stream)
}

// DialService opens a stream to a named service on nodeID, routing through
// relays when there is no direct path. Dialing the local node serves the
// request in-process.
func (e *Engine) DialService(ctx context.Context, nodeID, name string, args any) (net.Conn, error) {
	if e.isClosed() {
		return nil, errors.New("overlay: engine is closed")
	}
	if nodeID == "" || name == "" {
		return nil, errors.New("overlay: service target is required")
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	if nodeID == e.selfNodeID() {
		handler, ok := e.service(name)
		if !ok {
			return nil, fmt.Errorf("overlay: service %q is not available on this node", name)
		}
		session, err := handler(context.WithValue(e.ctx, originKey{}, e.selfNodeID()), raw)
		if err != nil {
			return nil, err
		}
		local, remote := net.Pipe()
		if !e.spawn(func() {
			defer remote.Close()
			session(remote)
		}) {
			_ = local.Close()
			_ = remote.Close()
			return nil, errors.New("overlay: engine is closed")
		}
		return local, nil
	}
	ctx, cancel := withDefaultTimeout(ctx, 15*time.Second)
	defer cancel()
	path := e.cleanPath(nil, nodeID)
	if _, ok := e.node(nodeID); !ok && !e.isConnected(nodeID) {
		return nil, fmt.Errorf("overlay: unknown target node %s", nodeID)
	}
	return e.sendPath(ctx, path, 0, requestHeader{Network: NetworkService, Address: name, Args: raw, Origin: e.selfNodeID()})
}
