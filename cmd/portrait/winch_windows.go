//go:build windows

package main

import (
	"time"

	"golang.org/x/term"
)

// Windows consoles have no SIGWINCH; poll the size instead.
func watchResize(fd int, onResize func(cols, rows int)) func() {
	done := make(chan struct{})
	go func() {
		lastW, lastH, _ := term.GetSize(fd)
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				if w, h, err := term.GetSize(fd); err == nil && (w != lastW || h != lastH) {
					lastW, lastH = w, h
					onResize(w, h)
				}
			case <-done:
				return
			}
		}
	}()
	return func() { close(done) }
}
