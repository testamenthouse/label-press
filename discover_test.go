package main

import (
	"encoding/binary"
	"net"
	"reflect"
	"testing"
)

// Builds one mDNS answer the way a printer would send it, for the tests.
type answer struct{ b []byte }

func newAnswer() *answer { return &answer{b: []byte{0, 0, 0x84, 0, 0, 0, 0, 0, 0, 0, 0, 0}} }

func (a *answer) name(n dnsName) {
	for _, l := range n {
		a.b = append(a.b, byte(len(l)))
		a.b = append(a.b, l...)
	}
	a.b = append(a.b, 0)
}

func (a *answer) record(owner dnsName, typ uint16, data func()) {
	a.name(owner)
	a.b = append(a.b, byte(typ>>8), byte(typ), 0x80, 1, 0, 0, 0, 120, 0, 0)
	size := len(a.b)
	data()
	binary.BigEndian.PutUint16(a.b[size-2:], uint16(len(a.b)-size))
	binary.BigEndian.PutUint16(a.b[6:], binary.BigEndian.Uint16(a.b[6:])+1)
}

func (a *answer) ptr(service, printer dnsName) { a.record(service, dnsPTR, func() { a.name(printer) }) }
func (a *answer) srv(printer dnsName, port int, host dnsName) {
	a.record(printer, dnsSRV, func() { a.b = append(a.b, 0, 0, 0, 0, byte(port>>8), byte(port)); a.name(host) })
}
func (a *answer) txt(printer dnsName, pairs ...string) {
	a.record(printer, dnsTXT, func() {
		for _, p := range pairs {
			a.b = append(a.b, byte(len(p)))
			a.b = append(a.b, p...)
		}
	})
}
func (a *answer) a(host dnsName, ip string) {
	a.record(host, dnsA, func() { a.b = append(a.b, net.ParseIP(ip).To4()...) })
}

var (
	ippService     = dnsName{"_ipp", "_tcp", "local"}
	ippsService    = dnsName{"_ipps", "_tcp", "local"}
	receiptService = dnsName{"_pdl-datastream", "_tcp", "local"}
)

func printerNamed(name string, service dnsName) dnsName { return append(dnsName{name}, service...) }

func TestFindPrintersFromAnswers(t *testing.T) {
	h := newHeard()

	// A label printer that says everything in one answer.
	label := printerNamed("Rollo X1040 (Roastery)", ippService)
	a := newAnswer()
	a.ptr(ippService, label)
	a.srv(label, 631, dnsName{"rollo", "local"})
	a.txt(label, "txtvers=1", "rp=ipp/print", "ty=Rollo X1040", "pdl=application/pdf")
	a.a(dnsName{"rollo", "local"}, "192.0.2.10")
	h.add(dnsRecords(a.b))

	// An office printer that offers PDFs and the receipt port: listed once, as a PDF printer.
	office, officeRaw := printerNamed("Office Jet 4.5", ippService), printerNamed("Office Jet 4.5", receiptService)
	a = newAnswer()
	a.ptr(receiptService, officeRaw)
	a.srv(officeRaw, 9100, dnsName{"office", "local"})
	a.ptr(ippService, office)
	a.srv(office, 631, dnsName{"office", "local"})
	a.txt(office, "rp=ipp/print")
	a.a(dnsName{"office", "local"}, "192.0.2.11")
	h.add(dnsRecords(a.b))

	// A receipt printer, whose details arrive in three separate answers.
	receipt := printerNamed("TM-T88VI", receiptService)
	a = newAnswer()
	a.ptr(receiptService, receipt)
	h.add(dnsRecords(a.b))
	if printers, hosts := h.missing(); len(printers) != 1 || printers[0].key() != receipt.key() || len(hosts) != 0 {
		t.Fatalf("after the name alone, still to ask for: %v %v", printers, hosts)
	}
	a = newAnswer()
	a.srv(receipt, 9100, dnsName{"epson", "local"})
	h.add(dnsRecords(a.b))
	if printers, hosts := h.missing(); len(printers) != 0 || len(hosts) != 1 || hosts[0].key() != (dnsName{"epson", "local"}).key() {
		t.Fatalf("after the place, still to ask for: %v %v", printers, hosts)
	}
	a = newAnswer()
	a.a(dnsName{"EPSON", "local"}, "192.0.2.12")
	h.add(dnsRecords(a.b))
	if printers, hosts := h.missing(); len(printers)+len(hosts) != 0 {
		t.Fatalf("with everything heard, still to ask for: %v %v", printers, hosts)
	}

	// A printer on its own port and path, one that only speaks the secure kind, and one on an odd receipt port.
	odd, secure, strange := printerNamed("Back Room", ippService), printerNamed("Vault", ippsService), printerNamed("Odd Port", receiptService)
	a = newAnswer()
	a.ptr(ippService, odd)
	a.srv(odd, 8631, dnsName{"back", "local"})
	a.txt(odd, "rp=printers/back_room")
	a.a(dnsName{"back", "local"}, "192.0.2.13")
	a.ptr(ippsService, secure)
	a.srv(secure, 443, dnsName{"vault", "local"})
	a.txt(secure, "rp=ipp/print")
	a.a(dnsName{"vault", "local"}, "192.0.2.14")
	a.ptr(receiptService, strange)
	a.srv(strange, 9101, dnsName{"strange", "local"})
	a.a(dnsName{"strange", "local"}, "192.0.2.15")
	h.add(dnsRecords(a.b))

	// Something that is not a printer, and a printer nobody gave an address for.
	a = newAnswer()
	a.ptr(dnsName{"_airplay", "_tcp", "local"}, dnsName{"Living Room", "_airplay", "_tcp", "local"})
	a.srv(dnsName{"Living Room", "_airplay", "_tcp", "local"}, 7000, dnsName{"tv", "local"})
	a.a(dnsName{"tv", "local"}, "192.0.2.20")
	a.ptr(ippService, printerNamed("Ghost", ippService))
	a.srv(printerNamed("Ghost", ippService), 631, dnsName{"ghost", "local"})
	h.add(dnsRecords(a.b))

	want := []foundPrinter{
		{"Back Room", "ipp://192.0.2.13:8631/printers/back_room", "ipp"},
		{"Office Jet 4.5", "192.0.2.11", "ipp"},
		{"Rollo X1040 (Roastery)", "192.0.2.10", "ipp"},
		{"TM-T88VI", "192.0.2.12", "receipt"},
		{"Vault", "ipps://192.0.2.14:443/ipp/print", "ipp"},
	}
	if got := h.printers(); !reflect.DeepEqual(got, want) {
		t.Errorf("found\n %+v\nwant\n %+v", got, want)
	}
	// Every address found is one the rest of the app accepts.
	for _, f := range h.printers() {
		if _, err := parsePrinter(f.Address); err != nil {
			t.Errorf("%s: the app would refuse its address %q: %v", f.Name, f.Address, err)
		}
	}
}

func TestDNSNamesThatPointBack(t *testing.T) {
	// The printer's name is written once and pointed back to, as real answers do.
	a := newAnswer()
	a.name(ippService) // owner of the PTR, at offset 12
	a.b = append(a.b, 0, dnsPTR, 0, 1, 0, 0, 0, 120, 0, 0)
	start := len(a.b)
	a.b = append(a.b, 5)
	a.b = append(a.b, "Rollo"...)
	a.b = append(a.b, 0xC0, 12) // the rest is "_ipp._tcp.local", back at offset 12
	binary.BigEndian.PutUint16(a.b[start-2:], uint16(len(a.b)-start))
	binary.BigEndian.PutUint16(a.b[6:], 1)
	recs := dnsRecords(a.b)
	if len(recs) != 1 || recs[0].target.key() != printerNamed("Rollo", ippService).key() {
		t.Fatalf("read %+v", recs)
	}

	// Answers that are cut short, point at themselves, or are questions give nothing and do not hang.
	loop := append(append([]byte{}, newAnswer().b...), 0xC0, 12, 0, dnsPTR, 0, 1, 0, 0, 0, 0, 0, 2, 0xC0, 12)
	binary.BigEndian.PutUint16(loop[6:], 1)
	for name, msg := range map[string][]byte{"short": a.b[:len(a.b)-4], "loop": loop, "empty": nil, "question": dnsQuestion([]dnsName{ippService}, dnsPTR)} {
		if recs := dnsRecords(msg); len(recs) != 0 {
			t.Errorf("%s: read %+v", name, recs)
		}
	}
}

func TestDNSQuestion(t *testing.T) {
	q := dnsQuestion([]dnsName{ippService, receiptService}, dnsPTR)
	if q[2]&0x80 != 0 || binary.BigEndian.Uint16(q[4:]) != 2 {
		t.Fatalf("not a question for two names: % x", q[:12])
	}
	name, next, ok := dnsReadName(q, 12)
	if !ok || name.key() != ippService.key() || binary.BigEndian.Uint16(q[next:]) != dnsPTR || binary.BigEndian.Uint16(q[next+2:]) != 1 {
		t.Errorf("first question reads as %v", name)
	}
}
