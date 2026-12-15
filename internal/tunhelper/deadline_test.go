package tunhelper

import (
	"bytes"
	"io"
	"net"
	"testing"
	"time"
)

func TestWriteWithDeadlineClearsDeadline(t *testing.T) {
	writer, reader := net.Pipe()
	defer writer.Close()
	defer reader.Close()

	readDone := make(chan error, 1)
	go func() {
		got := make([]byte, 8)
		if _, err := io.ReadFull(reader, got[:4]); err != nil {
			readDone <- err
			return
		}
		if _, err := io.ReadFull(reader, got[4:]); err != nil {
			readDone <- err
			return
		}
		if !bytes.Equal(got, []byte("one\ntwo\n")) {
			readDone <- io.ErrUnexpectedEOF
			return
		}
		readDone <- nil
	}()

	if err := writeWithDeadline(writer, []byte("one\n"), 100*time.Millisecond); err != nil {
		t.Fatalf("first write: %v", err)
	}
	time.Sleep(150 * time.Millisecond)
	if err := writeWithDeadline(writer, []byte("two\n"), time.Second); err != nil {
		t.Fatalf("second write after deadline elapsed: %v", err)
	}
	if err := <-readDone; err != nil {
		t.Fatalf("read: %v", err)
	}
}
