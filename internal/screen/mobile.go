//go:build android || ios

package screen

import (
	"context"
	"encoding/json"
	"errors"

	"portrait/internal/overlay"
)

// Mobile clients retain the wire protocol for viewing remote desktops.
func Available() bool { return false }

func Handler(_ func() bool) overlay.ServiceHandler {
	return func(context.Context, json.RawMessage) (overlay.ServiceSession, error) {
		return nil, errors.New("screen: local capture is unavailable on mobile")
	}
}
