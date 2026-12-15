//go:build !android && !ios

package screen

import (
	"context"
	"encoding/binary"
	"sync"
	"sync/atomic"
	"time"

	paudio "github.com/planckdotgg/planck/pkg/audio"
)

// audioStream carries the host's desktop audio as 20 ms Opus packets. Each
// FrameAudio payload is an 8-byte little-endian timestamp in microseconds
// followed by one Opus packet.
type audioStream struct {
	cancel context.CancelFunc
	cap    paudio.Capturer
	done   chan struct{}
	once   sync.Once
	ready  atomic.Bool
}

func startScreenAudio(parent context.Context, send func(byte, []byte) error) (*audioStream, error) {
	ctx, cancel := context.WithCancel(parent)
	capturer, err := paudio.NewCapturer(paudio.CaptureOptions{})
	if err != nil {
		cancel()
		return nil, err
	}
	enc, err := paudio.NewEncoder(paudio.EncoderConfig{
		FrameDuration: 20 * time.Millisecond,
		Bitrate:       128000,
		Channels:      paudio.Channels,
	})
	if err != nil {
		cancel()
		_ = capturer.Close()
		return nil, err
	}

	frames := make(chan []int16, 8)
	a := &audioStream{cancel: cancel, cap: capturer, done: make(chan struct{})}
	onPCM := func(pcm []int16, _ int64) {
		if len(pcm) == 0 {
			return
		}
		copied := append([]int16(nil), pcm...)
		select {
		case frames <- copied:
		default:
		}
	}
	go func() {
		if err := capturer.Start(ctx, onPCM); err != nil {
			cancel()
			return
		}
		a.ready.Store(true)
		<-ctx.Done()
	}()

	go func() {
		defer close(a.done)
		frameSamples := enc.FrameSamples() * paudio.Channels
		pending := make([]int16, 0, frameSamples*2)
		packet := make([]byte, paudio.MaxPacketSize)
		var seq uint64
		for {
			select {
			case <-ctx.Done():
				return
			case pcm := <-frames:
				pending = append(pending, pcm...)
				for len(pending) >= frameSamples {
					n, err := enc.Encode(pending[:frameSamples], packet)
					if err == nil && n > 0 {
						payload := make([]byte, 8+n)
						binary.LittleEndian.PutUint64(payload, seq*20000)
						copy(payload[8:], packet[:n])
						if err := send(FrameAudio, payload); err != nil {
							cancel()
							return
						}
						seq++
					}
					pending = append(pending[:0], pending[frameSamples:]...)
				}
			}
		}
	}()
	return a, nil
}

func (a *audioStream) Ready() bool { return a != nil && a.ready.Load() }

func (a *audioStream) Close() {
	if a == nil {
		return
	}
	a.once.Do(func() {
		a.cancel()
		<-a.done
		closed := make(chan struct{})
		go func() {
			_ = a.cap.Close()
			close(closed)
		}()
		select {
		case <-closed:
		case <-time.After(2 * time.Second):
		}
	})
}
