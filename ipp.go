package main

// A small IPP client: enough to ask a network printer what it is and to send
// it a PDF at an exact label size. IPP is the protocol AirPrint printers speak.

import (
	"bytes"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	ippPrintJob          = 0x0002
	ippGetPrinterAttrs   = 0x000b
	ippTagInteger        = 0x21
	ippTagEnum           = 0x23
	ippTagResolution     = 0x32
	ippTagBegCollection  = 0x34
	ippTagEndCollection  = 0x37
	ippTagName           = 0x42
	ippTagKeyword        = 0x44
	ippTagURI            = 0x45
	ippTagCharset        = 0x47
	ippTagLanguage       = 0x48
	ippTagMimeType       = 0x49
	ippTagMemberName     = 0x4a
	ippGroupOperation    = 0x01
	ippGroupJob          = 0x02
	ippEnd               = 0x03
	ippStatusFormat      = 0x040a
	ippStatusNotAccept   = 0x0506
	ippStatusBusy        = 0x0507
	hundredthsOfMmPerIn  = 2540
	defaultPrinterPort   = "631"
	defaultPrinterPath   = "/ipp/print"
	printerRequestedUser = "Label Press"
)

var (
	printerHostRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)
	printerPathRe = regexp.MustCompile(`^/[A-Za-z0-9/._~-]{0,200}$`)
	// Printers sign their own certificates, so an ipps:// address cannot be
	// checked against the public authorities. No proxy: printers are on the local network.
	printerClient = &http.Client{Timeout: 120 * time.Second, Transport: &http.Transport{
		TLSClientConfig:       &tls.Config{InsecureSkipVerify: true},
		DialContext:           (&net.Dialer{Timeout: 6 * time.Second}).DialContext,
		ResponseHeaderTimeout: 90 * time.Second,
	}}
)

type printerAddr struct {
	secure bool
	host   string // host:port
	path   string
	typed  string // what the person typed, for messages
}

func (p printerAddr) uri() string {
	if p.secure {
		return "ipps://" + p.host + p.path
	}
	return "ipp://" + p.host + p.path
}

func (p printerAddr) url() string {
	if p.secure {
		return "https://" + p.host + p.path
	}
	return "http://" + p.host + p.path
}

// Accepts "192.168.1.50", "printer.local", "192.168.1.50:631" or a full ipp:// address.
func parsePrinter(s string) (printerAddr, error) {
	p := printerAddr{path: defaultPrinterPath, typed: strings.TrimSpace(s)}
	s = p.typed
	if s == "" {
		return p, fail(400, "Type the printer's address first.")
	}
	bad := fail(400, "That printer address does not look right. Use the printer's number on your network, for example 192.168.1.50.")
	if i := strings.Index(s, "://"); i >= 0 {
		switch strings.ToLower(s[:i]) {
		case "ipps", "https":
			p.secure = true
		case "ipp", "http":
		default:
			return p, bad
		}
		s = s[i+3:]
	}
	if i := strings.Index(s, "/"); i >= 0 {
		if len(s[i:]) > 1 {
			p.path = s[i:]
		}
		s = s[:i]
	}
	host, port := s, defaultPrinterPort
	if h, pt, err := net.SplitHostPort(s); err == nil {
		host, port = h, pt
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return p, bad
	}
	if net.ParseIP(host) == nil && !printerHostRe.MatchString(host) {
		return p, bad
	}
	if !printerPathRe.MatchString(p.path) {
		return p, bad
	}
	p.host = net.JoinHostPort(host, port)
	return p, nil
}

// ---------- encoding ----------

type ippMsg struct{ bytes.Buffer }

func (m *ippMsg) raw(tag byte, name string, value []byte) {
	m.WriteByte(tag)
	binary.Write(m, binary.BigEndian, uint16(len(name)))
	m.WriteString(name)
	binary.Write(m, binary.BigEndian, uint16(len(value)))
	m.Write(value)
}

// One attribute; extra values follow with an empty name, as IPP wants.
func (m *ippMsg) attr(tag byte, name string, values ...string) {
	for i, v := range values {
		if i > 0 {
			name = ""
		}
		m.raw(tag, name, []byte(v))
	}
}

func (m *ippMsg) integer(name string, v int) {
	b := make([]byte, 4)
	binary.BigEndian.PutUint32(b, uint32(v))
	m.raw(ippTagInteger, name, b)
}

// The label size, in the hundredths of a millimeter IPP uses.
func (m *ippMsg) mediaSize(wIn, hIn float64) {
	m.raw(ippTagBegCollection, "media-col", nil)
	m.raw(ippTagMemberName, "", []byte("media-size"))
	m.raw(ippTagBegCollection, "", nil)
	m.raw(ippTagMemberName, "", []byte("x-dimension"))
	m.integer("", int(math.Round(wIn*hundredthsOfMmPerIn)))
	m.raw(ippTagMemberName, "", []byte("y-dimension"))
	m.integer("", int(math.Round(hIn*hundredthsOfMmPerIn)))
	m.raw(ippTagEndCollection, "", nil)
	m.raw(ippTagEndCollection, "", nil)
}

func newIPP(op uint16, p printerAddr) *ippMsg {
	m := &ippMsg{}
	m.Write([]byte{2, 0, byte(op >> 8), byte(op), 0, 0, 0, 1, ippGroupOperation})
	m.attr(ippTagCharset, "attributes-charset", "utf-8")
	m.attr(ippTagLanguage, "attributes-natural-language", "en")
	m.attr(ippTagURI, "printer-uri", p.uri())
	m.attr(ippTagName, "requesting-user-name", printerRequestedUser)
	return m
}

// ---------- decoding ----------

type ippValue struct {
	tag byte
	raw []byte
}

type ippAttrs map[string][]ippValue

func (a ippAttrs) strings(name string) []string {
	out := []string{}
	for _, v := range a[name] {
		out = append(out, string(v.raw))
	}
	return out
}

func (a ippAttrs) text(name string) string {
	if v := a[name]; len(v) > 0 {
		return string(v[0].raw)
	}
	return ""
}

func (a ippAttrs) number(name string) (int, bool) {
	if v := a[name]; len(v) > 0 && len(v[0].raw) == 4 && (v[0].tag == ippTagInteger || v[0].tag == ippTagEnum) {
		return int(int32(binary.BigEndian.Uint32(v[0].raw))), true
	}
	return 0, false
}

// Dots per inch from a resolution attribute, or 0.
func (a ippAttrs) dpi(name string) int {
	v := a[name]
	if len(v) == 0 || v[0].tag != ippTagResolution || len(v[0].raw) != 9 {
		return 0
	}
	n := float64(binary.BigEndian.Uint32(v[0].raw[:4]))
	if v[0].raw[8] == 4 { // dots per centimeter
		n *= 2.54
	}
	return int(math.Round(n))
}

// Reads the status and the top-level attributes of a reply. Values inside
// collections are skipped; nothing here needs them.
func ippDecode(b []byte) (uint16, ippAttrs, error) {
	if len(b) < 9 {
		return 0, nil, errors.New("short reply")
	}
	status, attrs := binary.BigEndian.Uint16(b[2:4]), ippAttrs{}
	name, depth := "", 0
	for i := 8; i < len(b); {
		tag := b[i]
		i++
		if tag == ippEnd {
			break
		}
		if tag < 0x10 { // start of a new group
			name, depth = "", 0
			continue
		}
		if i+2 > len(b) {
			return status, attrs, errors.New("cut off")
		}
		nl := int(binary.BigEndian.Uint16(b[i:]))
		i += 2
		if i+nl+2 > len(b) {
			return status, attrs, errors.New("cut off")
		}
		n := string(b[i : i+nl])
		i += nl
		vl := int(binary.BigEndian.Uint16(b[i:]))
		i += 2
		if i+vl > len(b) {
			return status, attrs, errors.New("cut off")
		}
		val := b[i : i+vl]
		i += vl
		switch {
		case tag == ippTagBegCollection:
			depth++
			continue
		case tag == ippTagEndCollection:
			if depth > 0 {
				depth--
			}
			continue
		case depth > 0:
			continue
		}
		if n != "" {
			name = n
		}
		if name != "" {
			attrs[name] = append(attrs[name], ippValue{tag, val})
		}
	}
	return status, attrs, nil
}

// ---------- talking to the printer ----------

func ippSend(p printerAddr, body io.Reader) (uint16, ippAttrs, error) {
	req, err := http.NewRequest("POST", p.url(), body)
	if err != nil {
		return 0, nil, fail(400, "That printer address does not look right.")
	}
	req.Header.Set("Content-Type", "application/ipp")
	resp, err := printerClient.Do(req)
	if err != nil {
		var dns *net.DNSError
		if errors.As(err, &dns) {
			return 0, nil, &problem{status: 502, code: "unreachable", msg: fmt.Sprintf("Could not find a printer named %s. Use the printer's number on your network instead, for example 192.168.1.50.", p.typed)}
		}
		return 0, nil, &problem{status: 502, code: "unreachable", msg: fmt.Sprintf("No printer answered at %s. Check that the printer is on, that it is on the same network as this computer, and that the address is right.", p.typed)}
	}
	defer resp.Body.Close()
	reply, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != 200 {
		return 0, nil, fail(502, "Something answered at %s, but not a printer Label Press can send labels to (%d).", p.typed, resp.StatusCode)
	}
	status, attrs, err := ippDecode(reply)
	if err != nil {
		return 0, nil, fail(502, "Something answered at %s, but not a printer Label Press can send labels to.", p.typed)
	}
	return status, attrs, nil
}

func ippRefusal(status uint16, attrs ippAttrs) string {
	switch status {
	case ippStatusFormat:
		return "it does not take PDFs"
	case ippStatusNotAccept:
		return "it is not accepting jobs right now"
	case ippStatusBusy:
		return "it is busy. Try again in a moment"
	}
	if msg := attrs.text("status-message"); msg != "" {
		return msg
	}
	return "error " + strconv.FormatUint(uint64(status), 16)
}

type printerReport struct {
	Name string `json:"name"`
	DPI  int    `json:"dpi"`
}

// Asks the printer what it is and whether it can take a PDF.
func describePrinter(p printerAddr) (printerReport, error) {
	m := newIPP(ippGetPrinterAttrs, p)
	m.attr(ippTagKeyword, "requested-attributes", "printer-make-and-model", "printer-name", "document-format-supported", "printer-resolution-default")
	m.WriteByte(ippEnd)
	status, attrs, err := ippSend(p, m)
	if err != nil {
		return printerReport{}, err
	}
	if status >= 0x0400 {
		return printerReport{}, fail(502, "The printer at %s would not describe itself: %s.", p.typed, ippRefusal(status, attrs))
	}
	name := attrs.text("printer-make-and-model")
	if name == "" {
		name = attrs.text("printer-name")
	}
	if name == "" {
		name = "the printer at " + p.typed
	}
	pdf := false
	for _, f := range attrs.strings("document-format-supported") {
		pdf = pdf || f == "application/pdf"
	}
	if !pdf {
		return printerReport{}, fail(502, "%s cannot take labels straight from Label Press. Choose \"This computer's print dialog\" instead.", name)
	}
	return printerReport{Name: name, DPI: attrs.dpi("printer-resolution-default")}, nil
}

// A label printer takes one job at a time: a second job sent while the first is still printing
// is turned away as busy. So a busy printer is asked again every busyWait, for up to busyLimit.
var busyWait, busyLimit = 2 * time.Second, 3 * time.Minute

// Sends one PDF whose pages are all wIn × hIn inches, waiting its turn if the printer is busy.
// Returns the printer's job number.
func printPDF(p printerAddr, jobName string, wIn, hIn float64, pdf []byte) (int, error) {
	m := newIPP(ippPrintJob, p)
	m.attr(ippTagName, "job-name", jobName)
	m.attr(ippTagMimeType, "document-format", "application/pdf")
	m.WriteByte(ippGroupJob)
	m.mediaSize(wIn, hIn)
	m.WriteByte(ippEnd)
	head := m.Bytes()
	var status uint16
	var attrs ippAttrs
	for start := time.Now(); ; time.Sleep(busyWait) {
		var err error
		status, attrs, err = ippSend(p, io.MultiReader(bytes.NewReader(head), bytes.NewReader(pdf)))
		if err != nil {
			return 0, err
		}
		if status != ippStatusBusy || time.Since(start) >= busyLimit {
			break
		}
	}
	if status == ippStatusBusy {
		return 0, fail(502, "The printer is still busy with an earlier job. Check that it is not paused or out of labels, then print again.")
	}
	if status >= 0x0400 {
		return 0, fail(502, "The printer refused the labels: %s.", ippRefusal(status, attrs))
	}
	job, _ := attrs.number("job-id")
	return job, nil
}
