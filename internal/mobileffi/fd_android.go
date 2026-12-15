package mobileffi

/*
#include <stdint.h>
*/
import "C"
import (
	"os"

	"golang.org/x/sys/unix"
)

//export PortraitAttachFD
func PortraitAttachFD(id C.uint64_t, fd C.int) C.int {
	if fd < 0 {
		return 0
	}
	if err := unix.SetNonblock(int(fd), true); err != nil {
		_ = unix.Close(int(fd))
		engine.Attach(uint64(id), nil, err)
		return 0
	}
	file := os.NewFile(uintptr(fd), "portrait-vpn")
	if !engine.Attach(uint64(id), file, nil) {
		return 0
	}
	return 1
}

//export PortraitRetryTUN
func PortraitRetryTUN() { go engine.RetryTUN() }

func LastError() string { return engine.Error() }
