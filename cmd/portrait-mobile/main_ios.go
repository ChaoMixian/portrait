package main

/*
#cgo CFLAGS: -fobjc-arc
#cgo LDFLAGS: -framework NetworkExtension
#include <stdlib.h>
char *portrait_data_dir(void);
void portrait_connect(void);
char *portrait_vpn_error(void);
*/
import "C"
import "unsafe"

//export WailsIOSMain
func WailsIOSMain() { main() }
func dataDir() string {
	dir := C.portrait_data_dir()
	if dir == nil {
		return ""
	}
	defer C.free(unsafe.Pointer(dir))
	return C.GoString(dir)
}
func connectVPN() { C.portrait_connect() }
func vpnError() string {
	value := C.portrait_vpn_error()
	defer C.free(unsafe.Pointer(value))
	return C.GoString(value)
}
