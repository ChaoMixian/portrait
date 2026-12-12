//go:build windows

package term

import "errors"

func start(Request) (*session, error) {
	return nil, errors.New("remote terminal is not supported on Windows yet")
}
