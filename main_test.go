package main

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestParsePrinter(t *testing.T) {
	good := map[string]string{
		"192.168.1.50":                          "ipp://192.168.1.50:631/ipp/print",
		" rollo-0f-14-21.local ":                "ipp://rollo-0f-14-21.local:631/ipp/print",
		"192.168.1.50:8631":                     "ipp://192.168.1.50:8631/ipp/print",
		"http://192.168.1.50/":                  "ipp://192.168.1.50:631/ipp/print",
		"ipps://printer.local:631/ipp/print":    "ipps://printer.local:631/ipp/print",
		"ipp://192.168.1.50/printers/Rollo":     "ipp://192.168.1.50:631/printers/Rollo",
		"IPP://192.168.1.50:631/ipp/print/abcd": "ipp://192.168.1.50:631/ipp/print/abcd",
	}
	for in, want := range good {
		p, err := parsePrinter(in)
		if err != nil || p.uri() != want {
			t.Errorf("%q: got %q, %v; want %q", in, p.uri(), err, want)
		}
	}
	for _, in := range []string{"", "ftp://192.168.1.50", "192.168.1.50:0", "192.168.1.50:99999", "bad host", "a@b", "192.168.1.50/ipp/pr int", "-x.local"} {
		if _, err := parsePrinter(in); err == nil {
			t.Errorf("%q should be refused", in)
		}
	}
}

// A stand-in printer: checks what Label Press sends and answers like a real one.
func fakePrinter(t *testing.T, formats []string, got *[]byte) printerAddr {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Header.Get("Content-Type") != "application/ipp" || r.URL.Path != "/ipp/print" {
			t.Errorf("bad request: %s %s", r.Header.Get("Content-Type"), r.URL.Path)
		}
		*got = body
		m := &ippMsg{}
		m.Write([]byte{2, 0, 0, 0, 0, 0, 0, 1, ippGroupOperation})
		m.attr(ippTagCharset, "attributes-charset", "utf-8")
		if body[3] == ippGetPrinterAttrs {
			m.WriteByte(0x04) // printer attributes
			m.attr(0x41, "printer-make-and-model", "Test Label Printer")
			m.attr(ippTagMimeType, "document-format-supported", formats...)
			// A collection the reader has to step over without losing its place.
			m.mediaSize(4, 6)
			m.raw(ippTagResolution, "printer-resolution-default", []byte{0, 0, 0, 203, 0, 0, 0, 203, 3})
		} else {
			m.WriteByte(ippGroupJob)
			m.integer("job-id", 42)
		}
		m.WriteByte(ippEnd)
		w.Write(m.Bytes())
	}))
	t.Cleanup(srv.Close)
	p, err := parsePrinter(strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDescribePrinter(t *testing.T) {
	var got []byte
	rep, err := describePrinter(fakePrinter(t, []string{"image/urf", "application/pdf"}, &got))
	if err != nil || rep.Name != "Test Label Printer" || rep.DPI != 203 {
		t.Fatalf("got %+v, %v", rep, err)
	}
	if _, err := describePrinter(fakePrinter(t, []string{"image/urf"}, &got)); err == nil || !strings.Contains(err.Error(), "print dialog") {
		t.Fatalf("a printer without PDF should be refused, got %v", err)
	}
}

func TestPrintPDF(t *testing.T) {
	var got []byte
	p := fakePrinter(t, nil, &got)
	pdf := []byte("%PDF-1.4 the document")
	job, err := printPDF(p, "labels-1", 4, 6, pdf)
	if err != nil || job != 42 {
		t.Fatalf("job %d, %v", job, err)
	}
	if got[3] != ippPrintJob || !bytes.HasSuffix(got, append([]byte{ippEnd}, pdf...)) {
		t.Fatal("the PDF should follow the end of the attributes")
	}
	status, attrs, err := ippDecode(got[:len(got)-len(pdf)])
	if err != nil || status != ippPrintJob || attrs.text("document-format") != "application/pdf" || attrs.text("printer-uri") != p.uri() {
		t.Fatalf("request did not read back: %v %v", attrs, err)
	}
	// 4 in = 10160 and 6 in = 15240 hundredths of a millimeter.
	if !bytes.Contains(got, []byte{0, 11, 'x', '-', 'd', 'i', 'm', 'e', 'n', 's', 'i', 'o', 'n', ippTagInteger, 0, 0, 0, 4, 0, 0, 0x27, 0xb0}) ||
		!bytes.Contains(got, []byte{ippTagInteger, 0, 0, 0, 4, 0, 0, 0x3b, 0x88}) {
		t.Fatal("label size missing from the request")
	}
}

// A printer that is still on its last job turns the next one away as busy. Label Press should
// keep offering it until the printer takes it, and give up with a plain message if it never does.
func TestPrintPDFWaitsForABusyPrinter(t *testing.T) {
	oldWait, oldLimit := busyWait, busyLimit
	t.Cleanup(func() { busyWait, busyLimit = oldWait, oldLimit })
	busyWait, busyLimit = time.Millisecond, 2*time.Second

	asked, busyFor := 0, 2
	pdf := []byte("%PDF-1.4 the document")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !bytes.HasSuffix(body, pdf) {
			t.Errorf("attempt %d did not carry the whole PDF", asked+1)
		}
		asked++
		m := &ippMsg{}
		if asked <= busyFor {
			m.Write([]byte{2, 0, byte(ippStatusBusy >> 8), byte(ippStatusBusy & 0xff), 0, 0, 0, 1, ippGroupOperation})
			m.attr(ippTagCharset, "attributes-charset", "utf-8")
		} else {
			m.Write([]byte{2, 0, 0, 0, 0, 0, 0, 1, ippGroupOperation})
			m.attr(ippTagCharset, "attributes-charset", "utf-8")
			m.WriteByte(ippGroupJob)
			m.integer("job-id", 7)
		}
		m.WriteByte(ippEnd)
		w.Write(m.Bytes())
	}))
	defer srv.Close()
	p, err := parsePrinter(strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	if job, err := printPDF(p, "labels-2", 4, 3, pdf); err != nil || job != 7 || asked != 3 {
		t.Fatalf("job %d after %d tries, %v; want job 7 on the third try", job, asked, err)
	}

	// A printer that never frees up: stop after the limit and say so.
	asked, busyFor, busyLimit = 0, 1<<30, 20*time.Millisecond
	if _, err := printPDF(p, "labels-3", 4, 3, pdf); err == nil || !strings.Contains(err.Error(), "still busy") || asked < 2 {
		t.Fatalf("want a still-busy message after several tries, got %v after %d", err, asked)
	}
}

func TestReceiptJob(t *testing.T) {
	// 16 dots wide, 500 rows: three commands of 240, 240 and 20 rows.
	bits := bytes.Repeat([]byte{0xf0, 0x0f}, 500)
	job := receiptJob(16, 500, bits)
	if !bytes.HasPrefix(job, []byte{0x1b, '@', 0x1d, 'v', '0', 0, 2, 0, 240, 0, 0xf0, 0x0f}) {
		t.Fatalf("bad start: % x", job[:12])
	}
	if got := bytes.Count(job, []byte{0x1d, 'v', '0', 0, 2, 0}); got != 3 {
		t.Fatalf("want 3 commands, got %d", got)
	}
	if !bytes.Contains(job, []byte{0x1d, 'v', '0', 0, 2, 0, 20, 0}) || !bytes.HasSuffix(job, []byte{0x1b, 'd', 3, 0x1d, 'V', 66, 0}) {
		t.Fatal("last band or the cut is missing")
	}
	if len(job) != 2+3*8+len(bits)+7 {
		t.Fatalf("unexpected length %d", len(job))
	}
}

func TestReceiptPrinter(t *testing.T) {
	for _, in := range []string{"", "bad host", "192.168.1.60:0", "ipp://192.168.1.60"} {
		if _, err := parseReceiptPrinter(in); err == nil {
			t.Errorf("%q should be refused", in)
		}
	}
	if hp, err := parseReceiptPrinter(" 192.168.1.60 "); err != nil || hp != "192.168.1.60:9100" {
		t.Fatalf("got %q, %v", hp, err)
	}
	// A stand-in printer: answers a status request, and keeps whatever else it is sent.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got := make(chan []byte, 2)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			first := make([]byte, 3)
			io.ReadFull(c, first)
			if bytes.Equal(first, []byte{0x10, 0x04, 0x01}) {
				c.Write([]byte{0x16})
				c.Close()
				continue
			}
			rest, _ := io.ReadAll(c)
			c.Close()
			got <- append(first, rest...)
		}
	}()
	addr := ln.Addr().String()
	if known, err := checkReceipt(addr, addr); err != nil || !known {
		t.Fatalf("check: %v %v", known, err)
	}
	job := receiptJob(8, 2, []byte{0xff, 0x00})
	if err := sendReceipt(addr, addr, job); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(<-got, job) {
		t.Fatal("the printer did not receive the job as sent")
	}
	ln.Close()
	if _, err := checkReceipt(addr, addr); err == nil {
		t.Fatal("a printer that is off should be reported")
	}
}

func TestGuardHosts(t *testing.T) {
	defer func(old []string) { extraHosts = old }(extraHosts)
	req := func(method, host, origin string) *http.Request {
		r := httptest.NewRequest(method, "http://"+host+"/api/status", nil)
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		return r
	}
	extraHosts = nil
	if guard(req("GET", "127.0.0.1:"+port, "")) != nil {
		t.Error("127.0.0.1 was refused")
	}
	if guard(req("GET", "pi.local:"+port, "")) == nil {
		t.Error("a name nobody listed was let in")
	}
	extraHosts = []string{"pi.local"}
	if guard(req("GET", "pi.local:"+port, "")) != nil {
		t.Error("a listed name was refused")
	}
	if guard(req("POST", "pi.local:"+port, "http://pi.local:"+port)) != nil {
		t.Error("a write from the listed name's own page was refused")
	}
	if guard(req("POST", "pi.local:"+port, "http://elsewhere.example")) == nil {
		t.Error("a write from another site was let in")
	}
	if guard(req("GET", "other.local:"+port, "")) == nil {
		t.Error("a different name was let in")
	}
	if guard(req("GET", "pi.local", "")) == nil {
		t.Error("a name with no port was let in while the app is not on port 80")
	}

	// On port 80 a browser sends the name with no port.
	defer func(old string) { port = old }(port)
	port = "80"
	if guard(req("GET", "pi.local", "")) != nil {
		t.Error("on port 80, a listed name with no port was refused")
	}
	if guard(req("POST", "pi.local", "http://pi.local")) != nil {
		t.Error("on port 80, a write from the listed name's own page was refused")
	}
	if guard(req("GET", "127.0.0.1", "")) != nil {
		t.Error("on port 80, 127.0.0.1 with no port was refused")
	}
	if guard(req("GET", "other.local", "")) == nil {
		t.Error("on port 80, a different name was let in")
	}
}
