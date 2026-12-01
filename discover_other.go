//go:build !unix

package main

import "net"

func hearOwnQuestions(c *net.UDPConn) {}
