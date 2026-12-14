package main

import "testing"

func TestParseLoopbackURL(t *testing.T) {
	for _, raw := range []string{
		"http://127.0.0.1:5173",
		"http://localhost:5173/",
		"https://[::1]:5173/",
	} {
		if _, err := parseLoopbackURL(raw); err != nil {
			t.Errorf("parseLoopbackURL(%q): %v", raw, err)
		}
	}
	for _, raw := range []string{
		"",
		"file:///tmp/index.html",
		"http://example.com/",
		"http://127.0.0.1@evil.example/",
	} {
		if raw == "" {
			continue
		}
		if _, err := parseLoopbackURL(raw); err == nil {
			t.Errorf("parseLoopbackURL(%q) accepted a non-loopback or malformed URL", raw)
		}
	}
}

func TestParseLoopbackURLAllowsEmpty(t *testing.T) {
	u, err := parseLoopbackURL("  ")
	if err != nil || u != nil {
		t.Fatalf("parseLoopbackURL(empty) = %v, %v; want nil, nil", u, err)
	}
}

func TestValidateLoopbackAddr(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:17082", "localhost:0", "[::1]:17082", ""} {
		if err := validateLoopbackAddr(addr); err != nil {
			t.Errorf("validateLoopbackAddr(%q): %v", addr, err)
		}
	}
	for _, addr := range []string{"0.0.0.0:17082", "192.168.1.2:17082", "127.0.0.1", ":17082"} {
		if err := validateLoopbackAddr(addr); err == nil {
			t.Errorf("validateLoopbackAddr(%q) accepted a non-loopback address", addr)
		}
	}
}
