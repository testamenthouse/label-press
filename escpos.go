package main

// Sends a picture to a receipt printer in ESC/POS, the language Epson TM
// printers and most other receipt printers speak, over a plain network connection.

import (
	"errors"
	"net"
	"strconv"
	"strings"
	"time"
)

const (
	receiptPort     = "9100"
	receiptBandRows = 240   // rows of dots per command, so no single command is large
	receiptMaxDots  = 1024  // widest paper accepted, in dots
	receiptMaxRows  = 16000 // longest slip accepted, in dots (about 6.5 ft at 203 dpi)
)

// Accepts "192.168.1.60" or "192.168.1.60:9100". Returns host:port.
func parseReceiptPrinter(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", fail(400, "Type the printer's address first.")
	}
	bad := fail(400, "That printer address does not look right. Use the printer's number on your network, for example 192.168.1.60.")
	host, port := s, receiptPort
	if h, p, err := net.SplitHostPort(s); err == nil {
		host, port = h, p
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return "", bad
	}
	if net.ParseIP(host) == nil && !printerHostRe.MatchString(host) {
		return "", bad
	}
	return net.JoinHostPort(host, port), nil
}

// The address to try for a receipt printer, from what the person typed for any
// printer: the port for PDFs is not the one a receipt printer listens on.
func receiptAddress(typed string) string {
	if h, p, err := net.SplitHostPort(typed); err == nil && p == defaultPrinterPort {
		return h
	}
	return typed
}

// Builds the print job: bits holds the picture one bit per dot (1 = black),
// each row padded to whole bytes, top row first.
func receiptJob(widthDots, rows int, bits []byte) []byte {
	rowBytes := widthDots / 8
	out := []byte{0x1b, '@'} // start clean
	for y := 0; y < rows; y += receiptBandRows {
		n := min(receiptBandRows, rows-y)
		out = append(out, 0x1d, 'v', '0', 0, byte(rowBytes), byte(rowBytes>>8), byte(n), byte(n>>8))
		out = append(out, bits[y*rowBytes:(y+n)*rowBytes]...)
	}
	out = append(out, 0x1b, 'd', 3)     // feed past the cutter
	out = append(out, 0x1d, 'V', 66, 0) // cut
	return out
}

func dialReceipt(hostport, typed string) (net.Conn, error) {
	conn, err := net.DialTimeout("tcp", hostport, 6*time.Second)
	if err != nil {
		var dns *net.DNSError
		if errors.As(err, &dns) {
			return nil, fail(502, "Could not find a printer named %s. Use the printer's number on your network instead, for example 192.168.1.60.", typed)
		}
		return nil, fail(502, "No printer answered at %s. Check that the printer is on, that it is on the same network as this computer, and that the address is right.", typed)
	}
	return conn, nil
}

func sendReceipt(hostport, typed string, job []byte) error {
	conn, err := dialReceipt(hostport, typed)
	if err != nil {
		return err
	}
	defer conn.Close()
	conn.SetWriteDeadline(time.Now().Add(60 * time.Second))
	if _, err := conn.Write(job); err != nil {
		return fail(502, "The connection to the printer at %s dropped partway through. Check the slip that came out and try again.", typed)
	}
	return nil
}

// Asks for the printer's status, which prints nothing. Reports whether what
// answered replied the way a receipt printer does.
func checkReceipt(hostport, typed string) (bool, error) {
	conn, err := dialReceipt(hostport, typed)
	if err != nil {
		return false, err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := conn.Write([]byte{0x10, 0x04, 0x01}); err != nil {
		return false, nil
	}
	b := make([]byte, 1)
	if n, _ := conn.Read(b); n == 1 && b[0]&0x93 == 0x12 { // the fixed bits of an ESC/POS status byte
		return true, nil
	}
	return false, nil
}
