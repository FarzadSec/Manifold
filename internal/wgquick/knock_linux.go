//go:build linux

package wgquick

import (
	"encoding/binary"
	"errors"
	"unsafe"

	"golang.org/x/net/bpf"
	"golang.org/x/sys/unix"
)

// Every handshake initiation in UDP, at any port: 148 bytes of payload that start 01 00 00 00.
var (
	initiationsIPv4 = []bpf.Instruction{
		bpf.LoadAbsolute{Off: 9, Size: 1},
		bpf.JumpIf{Cond: bpf.JumpNotEqual, Val: 17, SkipTrue: 8},
		bpf.LoadAbsolute{Off: 6, Size: 2},
		bpf.JumpIf{Cond: bpf.JumpBitsSet, Val: 0x1fff, SkipTrue: 6},
		bpf.LoadMemShift{Off: 0},
		bpf.LoadIndirect{Off: 4, Size: 2},
		bpf.JumpIf{Cond: bpf.JumpNotEqual, Val: 8 + initiationSize, SkipTrue: 3},
		bpf.LoadIndirect{Off: 8, Size: 4},
		bpf.JumpIf{Cond: bpf.JumpNotEqual, Val: 0x01000000, SkipTrue: 1},
		bpf.RetConstant{Val: 256},
		bpf.RetConstant{Val: 0},
	}
	initiationsIPv6 = []bpf.Instruction{
		bpf.LoadAbsolute{Off: 6, Size: 1},
		bpf.JumpIf{Cond: bpf.JumpNotEqual, Val: 17, SkipTrue: 5},
		bpf.LoadAbsolute{Off: 44, Size: 2},
		bpf.JumpIf{Cond: bpf.JumpNotEqual, Val: 8 + initiationSize, SkipTrue: 3},
		bpf.LoadAbsolute{Off: 48, Size: 4},
		bpf.JumpIf{Cond: bpf.JumpNotEqual, Val: 0x01000000, SkipTrue: 1},
		bpf.RetConstant{Val: 256},
		bpf.RetConstant{Val: 0},
	}
)

// networkOrder is htons.
func networkOrder(v uint16) uint16 {
	return binary.NativeEndian.Uint16(binary.BigEndian.AppendUint16(nil, v))
}

// listenForKnocks calls seen for every handshake initiation that reaches this host, until a
// socket fails. The sockets see a packet before the filter does, also one that is dropped.
func listenForKnocks(seen func(knock)) error {
	var opened []int
	for _, f := range []struct {
		protocol uint16
		program  []bpf.Instruction
	}{{unix.ETH_P_IP, initiationsIPv4}, {unix.ETH_P_IPV6, initiationsIPv6}} {
		fd, err := openTap(f.protocol, f.program)
		if err != nil {
			for _, fd := range opened {
				_ = unix.Close(fd)
			}
			return err
		}
		opened = append(opened, fd)
	}
	for _, fd := range opened {
		go func() {
			defer unix.Close(fd)
			packet := make([]byte, 512)
			for {
				n, _, err := unix.Recvfrom(fd, packet, 0)
				if errors.Is(err, unix.EINTR) || errors.Is(err, unix.ENETDOWN) {
					continue
				}
				if err != nil {
					return
				}
				if k, ok := parseKnock(packet[:n]); ok {
					seen(k)
				}
			}
		}()
	}
	return nil
}

// openTap opens a socket that gets the network header onwards of incoming packets the program picks.
func openTap(protocol uint16, program []bpf.Instruction) (int, error) {
	raw, err := bpf.Assemble(program)
	if err != nil {
		return -1, err
	}
	filter := make([]unix.SockFilter, len(raw))
	for i, r := range raw {
		filter[i] = unix.SockFilter{Code: r.Op, Jt: r.Jt, Jf: r.Jf, K: r.K}
	}
	// Protocol 0 receives nothing, so no packet gets in ahead of the filter.
	fd, err := unix.Socket(unix.AF_PACKET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	prog := unix.SockFprog{Len: uint16(len(filter)), Filter: (*unix.SockFilter)(unsafe.Pointer(&filter[0]))}
	if err := unix.SetsockoptSockFprog(fd, unix.SOL_SOCKET, unix.SO_ATTACH_FILTER, &prog); err != nil {
		_ = unix.Close(fd)
		return -1, err
	}
	if err := unix.Bind(fd, &unix.SockaddrLinklayer{Protocol: networkOrder(protocol)}); err != nil {
		_ = unix.Close(fd)
		return -1, err
	}
	return fd, nil
}
