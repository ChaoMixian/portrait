//go:build android || ios

// Package mobileffi is the C boundary shared by VpnService and PacketTunnelProvider.
package mobileffi

/*
#include <stdlib.h>
#include <stdint.h>
*/
import "C"

import (
	"errors"
	"sync"
	"unsafe"

	"portrait/internal/mobile"
)

var engine mobile.Runtime
var flows struct {
	sync.Mutex
	id   uint64
	flow *mobile.PacketFlow
}

//export PortraitStart
func PortraitStart(dir *C.char) { engine.Start(C.GoString(dir)) }

//export PortraitStop
func PortraitStop() {
	engine.Stop()
	flows.Lock()
	if flows.flow != nil {
		_ = flows.flow.Close()
		flows.flow = nil
	}
	flows.Unlock()
}

//export PortraitRequest
func PortraitRequest() *C.char { return C.CString(engine.RequestJSON()) }

//export PortraitError
func PortraitError() *C.char { return C.CString(engine.Error()) }

//export PortraitFree
func PortraitFree(p unsafe.Pointer) { C.free(p) }

//export PortraitReject
func PortraitReject(id C.uint64_t, message *C.char) {
	engine.Attach(uint64(id), nil, errors.New(C.GoString(message)))
}

//export PortraitAttachFlow
func PortraitAttachFlow(id C.uint64_t) C.int {
	flow := mobile.NewPacketFlow()
	if !engine.Attach(uint64(id), flow, nil) {
		return 0
	}
	flows.Lock()
	if flows.flow != nil {
		_ = flows.flow.Close()
	}
	flows.id, flows.flow = uint64(id), flow
	flows.Unlock()
	return 1
}
func findFlow(id uint64) *mobile.PacketFlow {
	flows.Lock()
	defer flows.Unlock()
	if flows.id != id {
		return nil
	}
	return flows.flow
}

//export PortraitReadPacket
func PortraitReadPacket(id C.uint64_t, data unsafe.Pointer, size C.int) C.int {
	flow := findFlow(uint64(id))
	if flow == nil || data == nil || size <= 0 || size > 65535 {
		return -1
	}
	n, err := flow.Output(unsafe.Slice((*byte)(data), int(size)))
	if err != nil {
		return -1
	}
	return C.int(n)
}

//export PortraitWritePacket
func PortraitWritePacket(id C.uint64_t, data unsafe.Pointer, size C.int) C.int {
	flow := findFlow(uint64(id))
	if flow == nil || data == nil || size <= 0 || size > 65535 {
		return -1
	}
	n, err := flow.Input(unsafe.Slice((*byte)(data), int(size)))
	if err != nil {
		return -1
	}
	return C.int(n)
}

//export PortraitFlowActive
func PortraitFlowActive(id C.uint64_t) C.int {
	flow := findFlow(uint64(id))
	if flow != nil && !flow.Closed() {
		return 1
	}
	return 0
}
