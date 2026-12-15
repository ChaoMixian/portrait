//go:build (!darwin && !linux && !windows) || android || ios

package tunhelper

import "context"

func DefaultSocketPath() string                               { return "" }
func InstalledBinaryPath() string                             { return "" }
func Supported() bool                                         { return false }
func CanInstallGUI() bool                                     { return false }
func Running() bool                                           { return false }
func StatusInfo() Status                                      { return Status{Supported: false} }
func Open(context.Context, OpenRequest) (*Session, error)     { return nil, ErrUnsupported }
func ServeDefault(context.Context, string, int, string) error { return ErrUnsupported }
func InstallGUI(string, string) error                         { return ErrUnsupported }
func UninstallGUI() error                                     { return ErrUnsupported }
func InstallDirect(string, string, string) error              { return ErrUnsupported }
func UninstallDirect() error                                  { return ErrUnsupported }
func Start() error                                            { return ErrUnsupported }
func StartDirect() error                                      { return ErrUnsupported }
func StartGUI() error                                         { return ErrUnsupported }
