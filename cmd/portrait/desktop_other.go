//go:build !windows

package main

func openDesktopDetached() (bool, error) {
	return false, nil
}
