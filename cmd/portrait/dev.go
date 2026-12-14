package main

import (
	"fmt"
	"net"
	"net/url"
	"strings"
)

// parseLoopbackURL validates the optional page URL used by the dev shell.
// Loading a non-loopback page would hand the desktop bridge cookie to another
// origin, so only this machine's addresses are accepted.
func parseLoopbackURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid --ui-url: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("invalid --ui-url %q: scheme must be http or https", raw)
	}
	if u.Host == "" || u.User != nil {
		return nil, fmt.Errorf("invalid --ui-url %q: host is required and userinfo is not allowed", raw)
	}
	if !isLoopbackHost(u.Hostname()) {
		return nil, fmt.Errorf("invalid --ui-url %q: host must be loopback", raw)
	}
	return u, nil
}

func validateLoopbackAddr(addr string) error {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return nil
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid --bridge-addr %q: %w", addr, err)
	}
	if !isLoopbackHost(host) {
		return fmt.Errorf("invalid --bridge-addr %q: host must be loopback", addr)
	}
	return nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
