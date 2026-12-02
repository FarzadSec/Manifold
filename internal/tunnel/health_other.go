//go:build !linux

package tunnel

import "syscall"

func freeBind(string, string, syscall.RawConn) error { return nil }
