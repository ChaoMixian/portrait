//go:build !android && !ios

package screen

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"sync"
	"time"

	pclip "github.com/planckdotgg/planck/pkg/clipboard"
)

const maxClipboardText = 1 << 20

var remoteClipboardOrigin = [16]byte{0x50, 0x4f, 0x52, 0x54, 0x52, 0x41, 0x49, 0x54,
	0x57, 0x45, 0x42, 0x43, 0x4c, 0x49, 0x50, 0x01}

type clipboardStream struct {
	cancel context.CancelFunc
	board  pclip.Board
	guard  *pclip.Guard
	once   sync.Once
}

func startClipboard(parent context.Context, send func(byte, []byte) error) (*clipboardStream, error) {
	board, err := pclip.Open()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	c := &clipboardStream{cancel: cancel, board: board, guard: pclip.NewGuard()}
	go func() {
		_ = board.Watch(ctx, func(item pclip.Item) {
			if item.Format != pclip.Text || len(item.Data) == 0 || len(item.Data) > maxClipboardText {
				return
			}
			_, sendIt := c.guard.Outgoing(item.Data)
			if !sendIt {
				return
			}
			payload, err := json.Marshal(ClipboardText{Text: string(item.Data)})
			if err != nil {
				return
			}
			_ = send(FrameClipboard, payload)
		})
	}()
	return c, nil
}

func (c *clipboardStream) Apply(payload []byte) error {
	if c == nil {
		return nil
	}
	var item ClipboardText
	if err := json.Unmarshal(payload, &item); err != nil {
		return err
	}
	data := []byte(item.Text)
	if len(data) == 0 {
		return nil
	}
	if len(data) > maxClipboardText {
		return errors.New("screen: clipboard text is too large")
	}
	hash := sha256.Sum256(data)
	if !c.guard.Incoming(remoteClipboardOrigin, hash) {
		return nil
	}
	return c.board.Write(pclip.Item{Format: pclip.Text, Data: data, Size: len(data)})
}

func (c *clipboardStream) Close() {
	if c == nil {
		return
	}
	c.once.Do(func() {
		c.cancel()
		done := make(chan struct{})
		go func() {
			_ = c.board.Close()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	})
}
