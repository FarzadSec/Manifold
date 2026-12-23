//go:build !linux

package wgquick

import "errors"

func listenForKnocks(func(knock)) error {
	return errors.New("wireguard: handshakes can only be watched on Linux")
}
