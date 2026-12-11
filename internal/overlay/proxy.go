package overlay

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"portrait/internal/topology"
)

func (e *Engine) handleProxyConn(conn net.Conn, sourcePortID string) {
	reader := bufio.NewReader(conn)
	first, err := reader.Peek(1)
	if err != nil {
		return
	}
	buffered := &bufferedConn{Conn: conn, reader: reader}
	if first[0] == 0x05 {
		e.handleSOCKS5(buffered, sourcePortID)
		return
	}
	e.handleHTTPProxy(buffered, sourcePortID)
}

func (e *Engine) handleSOCKS5(conn *bufferedConn, sourcePortID string) {
	var greeting [2]byte
	if _, err := io.ReadFull(conn.reader, greeting[:]); err != nil || greeting[0] != 0x05 {
		return
	}
	methods := make([]byte, int(greeting[1]))
	if _, err := io.ReadFull(conn.reader, methods); err != nil {
		return
	}
	supportsNoAuth := false
	for _, method := range methods {
		if method == 0x00 {
			supportsNoAuth = true
			break
		}
	}
	if !supportsNoAuth {
		_, _ = conn.Write([]byte{0x05, 0xff})
		return
	}
	if _, err := conn.Write([]byte{0x05, 0x00}); err != nil {
		return
	}

	var request [4]byte
	if _, err := io.ReadFull(conn.reader, request[:]); err != nil {
		return
	}
	if request[0] != 0x05 || request[1] != 0x01 {
		_ = writeSOCKSReply(conn, 0x07)
		return
	}
	host, err := readSOCKSAddress(conn.reader, request[3])
	if err != nil {
		_ = writeSOCKSReply(conn, 0x08)
		return
	}
	var portBytes [2]byte
	if _, err := io.ReadFull(conn.reader, portBytes[:]); err != nil {
		return
	}
	port := int(binary.BigEndian.Uint16(portBytes[:]))
	destination := net.JoinHostPort(host, strconv.Itoa(port))
	wire, ok := e.selectProxyWire(sourcePortID, host, port)
	if !ok {
		_ = writeSOCKSReply(conn, 0x02)
		return
	}
	target, err := e.proxyDialContext(wire, destination)
	if err != nil {
		_ = writeSOCKSReply(conn, 0x05)
		return
	}
	if !e.trackConn(target) {
		_ = target.Close()
		return
	}
	defer e.untrackConn(target)
	defer target.Close()
	if err := writeSOCKSReply(conn, 0x00); err != nil {
		return
	}
	e.relayCounted(conn, target, wire.ID)
}

func readSOCKSAddress(r io.Reader, atyp byte) (string, error) {
	switch atyp {
	case 0x01:
		var raw [4]byte
		if _, err := io.ReadFull(r, raw[:]); err != nil {
			return "", err
		}
		return net.IP(raw[:]).String(), nil
	case 0x03:
		var size [1]byte
		if _, err := io.ReadFull(r, size[:]); err != nil {
			return "", err
		}
		name := make([]byte, int(size[0]))
		if _, err := io.ReadFull(r, name); err != nil {
			return "", err
		}
		return string(name), nil
	case 0x04:
		var raw [16]byte
		if _, err := io.ReadFull(r, raw[:]); err != nil {
			return "", err
		}
		return net.IP(raw[:]).String(), nil
	default:
		return "", fmt.Errorf("overlay: unsupported SOCKS address type %d", atyp)
	}
}

func writeSOCKSReply(w io.Writer, code byte) error {
	reply := []byte{0x05, code, 0x00, 0x01, 0, 0, 0, 0, 0, 0}
	return writeFull(w, reply)
}

func (e *Engine) handleHTTPProxy(conn *bufferedConn, sourcePortID string) {
	request, err := http.ReadRequest(conn.reader)
	if err != nil {
		return
	}
	defer request.Body.Close()

	host, port, err := httpDestination(request)
	if err != nil {
		_ = writeHTTPError(conn, http.StatusBadRequest)
		return
	}
	wire, ok := e.selectProxyWire(sourcePortID, host, port)
	if !ok {
		_ = writeHTTPError(conn, http.StatusForbidden)
		return
	}

	destination := net.JoinHostPort(host, strconv.Itoa(port))
	if request.Method == "CONNECT" {
		target, err := e.proxyDialContext(wire, destination)
		if err != nil {
			_ = writeHTTPError(conn, http.StatusBadGateway)
			return
		}
		if !e.trackConn(target) {
			_ = target.Close()
			return
		}
		defer e.untrackConn(target)
		defer target.Close()
		if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
			return
		}
		e.relayCounted(conn, target, wire.ID)
		return
	}

	if request.URL == nil || request.URL.Scheme == "" || request.URL.Host == "" {
		_ = writeHTTPError(conn, http.StatusBadRequest)
		return
	}
	target, err := e.proxyDialContext(wire, destination)
	if err != nil {
		_ = writeHTTPError(conn, http.StatusBadGateway)
		return
	}
	if !e.trackConn(target) {
		_ = target.Close()
		return
	}
	defer e.untrackConn(target)
	defer target.Close()

	request.RequestURI = ""
	request.Header.Del("Proxy-Connection")
	request.Header.Del("Proxy-Authorization")
	request.Close = true
	request.Header.Set("Connection", "close")
	counter := e.counterFor(wire.ID)
	if err := request.Write(&countingWriter{Writer: target, counter: &counter.up}); err != nil {
		_ = writeHTTPError(conn, http.StatusBadGateway)
		return
	}
	e.relayCounted(conn, target, wire.ID)
}

func httpDestination(request *http.Request) (string, int, error) {
	if request.URL == nil {
		return "", 0, errors.New("overlay: missing request URL")
	}
	host := request.URL.Hostname()
	portText := request.URL.Port()
	if host == "" {
		host = request.Host
		if parsedHost, parsedPort, err := net.SplitHostPort(host); err == nil {
			host = parsedHost
			if portText == "" {
				portText = parsedPort
			}
		}
	}
	if host == "" {
		return "", 0, errors.New("overlay: missing destination host")
	}
	if portText == "" {
		if request.Method == "CONNECT" {
			portText = "443"
		} else if strings.EqualFold(request.URL.Scheme, "https") {
			portText = "443"
		} else {
			portText = "80"
		}
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return "", 0, errors.New("overlay: invalid destination port")
	}
	return host, port, nil
}

func writeHTTPError(w io.Writer, status int) error {
	text := http.StatusText(status)
	_, err := fmt.Fprintf(w, "HTTP/1.1 %d %s\r\nContent-Length: 0\r\nConnection: close\r\n\r\n", status, text)
	return err
}

func (e *Engine) selectProxyWire(sourcePortID, host string, port int) (topology.Wire, bool) {
	wires := e.proxyWires(sourcePortID)
	for _, wire := range wires {
		if wire.Rule == nil || wire.Rule.Default || !wire.Rule.HasMatchers() {
			continue
		}
		if ruleMatches(wire.Rule, host, port) {
			return wire, true
		}
	}
	for _, wire := range wires {
		if wire.Rule == nil || wire.Rule.Default || !wire.Rule.HasMatchers() {
			return wire, true
		}
	}
	return topology.Wire{}, false
}

func ruleMatches(rule *topology.RuleMatch, host string, port int) bool {
	if rule == nil || !rule.HasMatchers() {
		return false
	}
	if len(rule.Domains) > 0 || len(rule.IPs) > 0 {
		if !domainMatches(rule.Domains, host) && !ipMatches(rule.IPs, host) {
			return false
		}
	}
	if strings.TrimSpace(rule.Ports) != "" && !portMatches(rule.Ports, port) {
		return false
	}
	return true
}

func domainMatches(domains []string, host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, domain := range domains {
		domain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
		domain = strings.TrimPrefix(domain, "*.")
		domain = strings.TrimPrefix(domain, ".")
		if domain == "" {
			continue
		}
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return true
		}
	}
	return false
}

func ipMatches(cidrs []string, host string) bool {
	ip := net.ParseIP(strings.TrimSpace(host))
	if ip == nil {
		return false
	}
	for _, raw := range cidrs {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if candidate := net.ParseIP(raw); candidate != nil {
			if candidate.Equal(ip) {
				return true
			}
			continue
		}
		_, network, err := net.ParseCIDR(raw)
		if err == nil && network.Contains(ip) {
			return true
		}
	}
	return false
}

func portMatches(raw string, port int) bool {
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if strings.Contains(part, "-") {
			loText, hiText, ok := strings.Cut(part, "-")
			if !ok {
				continue
			}
			lo, errLo := strconv.Atoi(strings.TrimSpace(loText))
			hi, errHi := strconv.Atoi(strings.TrimSpace(hiText))
			if errLo == nil && errHi == nil && port >= lo && port <= hi {
				return true
			}
			continue
		}
		value, err := strconv.Atoi(part)
		if err == nil && value == port {
			return true
		}
	}
	return false
}

type bufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

type countingWriter struct {
	io.Writer
	counter *atomic.Int64
}

func (w *countingWriter) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	if n > 0 {
		w.counter.Add(int64(n))
	}
	return n, err
}

func (c *bufferedConn) Read(p []byte) (int, error) {
	return c.reader.Read(p)
}

func (c *bufferedConn) CloseWrite() error {
	if conn, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return conn.CloseWrite()
	}
	return nil
}

func (e *Engine) proxyDialContext(wire topology.Wire, address string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(e.ctx, 15*time.Second)
	defer cancel()
	target, ok := e.wireTarget(wire)
	if !ok {
		return nil, fmt.Errorf("overlay: wire %s target port not found", wire.ID)
	}
	switch target.Kind {
	case topology.PortDirectExit:
		return e.dialNode(ctx, wire.TargetNodeID, wire.ViaNodeIDs, "tcp", address, wire.ID)
	case topology.PortLocalService:
		return e.dialNode(ctx, wire.TargetNodeID, wire.ViaNodeIDs, "tcp", target.TargetAddr, wire.ID)
	default:
		return nil, fmt.Errorf("overlay: wire %s has invalid target kind", wire.ID)
	}
}
