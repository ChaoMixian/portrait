package overlay

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
)

func (e *Engine) handleProxyConn(conn net.Conn, spec listenerSpec) {
	reader := bufio.NewReader(conn)
	first, err := reader.Peek(1)
	if err != nil {
		return
	}
	buffered := &bufferedConn{Conn: conn, reader: reader}
	if first[0] == 0x05 {
		e.handleSOCKS5(buffered, spec)
		return
	}
	e.handleHTTPProxy(buffered, spec)
}

func (e *Engine) handleSOCKS5(conn *bufferedConn, spec listenerSpec) {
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
	target, err := e.dialTarget(spec, destination)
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
	e.relayCounted(conn, target, spec.connID)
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

func (e *Engine) handleHTTPProxy(conn *bufferedConn, spec listenerSpec) {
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
	destination := net.JoinHostPort(host, strconv.Itoa(port))
	if request.Method == "CONNECT" {
		target, err := e.dialTarget(spec, destination)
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
		e.relayCounted(conn, target, spec.connID)
		return
	}

	if request.URL == nil || request.URL.Scheme == "" || request.URL.Host == "" {
		_ = writeHTTPError(conn, http.StatusBadRequest)
		return
	}
	target, err := e.dialTarget(spec, destination)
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
	counter := e.counterFor(spec.connID)
	if err := request.Write(&countingWriter{Writer: target, counter: &counter.up}); err != nil {
		_ = writeHTTPError(conn, http.StatusBadGateway)
		return
	}
	e.relayCounted(conn, target, spec.connID)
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
