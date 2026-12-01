//go:build unix

package main

import (
	"net"
	"syscall"
)

// Lets a search also be heard by this computer itself, so a printer shared by
// the computer Label Press runs on is found too. Go switches this off by default.
func hearOwnQuestions(c *net.UDPConn) {
	raw, err := c.SyscallConn()
	if err != nil {
		return
	}
	raw.Control(func(fd uintptr) {
		syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IP, syscall.IP_MULTICAST_LOOP, 1)
	})
}
