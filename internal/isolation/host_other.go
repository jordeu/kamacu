//go:build !linux

package isolation

import (
	"errors"
	"net"
	"os"
)

var errUnsupported = errors.New("the SmolVM pilot requires Linux x86-64")

func openSource(*os.File, string) (*os.File, error)    { return nil, errUnsupported }
func connectionStamp(os.FileInfo) string               { return "" }
func checkPrivateDir(string) error                     { return errUnsupported }
func privateDir(string) error                          { return errUnsupported }
func checkKVM() error                                  { return errUnsupported }
func peerPID(*net.UnixConn) (int, error)               { return 0, errUnsupported }
func pinMonitor(int, string, string) (*os.File, error) { return nil, errUnsupported }
func monitorAlive(*os.File) bool                       { return false }
func applyFile(string, *reviewed) error                { return errUnsupported }
