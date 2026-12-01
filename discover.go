// Finds printers that announce themselves on the network, so nobody has to
// look up an address. Printers that work with AirPrint, and most receipt
// printers, say who and where they are over mDNS (Bonjour); this asks once on
// each network the computer is on and collects what answers.
package main

import (
	"encoding/binary"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	mdnsAddress = "224.0.0.251:5353"
	// How long to listen for answers, and how often to ask again for the details still missing.
	findTime  = 3 * time.Second
	findAgain = 700 * time.Millisecond

	dnsA, dnsPTR, dnsTXT, dnsSRV = 1, 12, 16, 33
)

// What a printer announces itself as, and what Label Press calls that.
var printerServices = []struct {
	name dnsName
	kind string
}{
	{dnsName{"_ipp", "_tcp", "local"}, "ipp"},
	{dnsName{"_ipps", "_tcp", "local"}, "ipps"},
	{dnsName{"_pdl-datastream", "_tcp", "local"}, "receipt"},
}

type foundPrinter struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	Kind    string `json:"kind"`
}

// A DNS name as its labels. A printer's own name is one label and may hold dots and spaces.
type dnsName []string

func (n dnsName) key() string { return strings.ToLower(strings.Join(n, "\x00")) }

type dnsRecord struct {
	name   dnsName
	typ    uint16
	target dnsName // PTR and SRV
	port   int     // SRV
	txt    map[string]string
	ip     net.IP // A
}

// ---------- DNS messages ----------

func dnsQuestion(names []dnsName, types ...uint16) []byte {
	b := make([]byte, 12)
	n := 0
	for _, name := range names {
		for _, t := range types {
			for _, l := range name {
				if len(l) == 0 || len(l) > 63 {
					continue
				}
				b = append(b, byte(len(l)))
				b = append(b, l...)
			}
			b = append(b, 0, byte(t>>8), byte(t), 0, 1)
			n++
		}
	}
	binary.BigEndian.PutUint16(b[4:], uint16(n))
	return b
}

// Reads the name at off, following the pointers DNS uses to avoid repeating itself.
func dnsReadName(msg []byte, off int) (name dnsName, next int, ok bool) {
	next = -1
	for hops := 0; hops < 32; hops++ {
		if off >= len(msg) {
			return nil, 0, false
		}
		n := int(msg[off])
		switch {
		case n == 0:
			if next < 0 {
				next = off + 1
			}
			return name, next, true
		case n&0xC0 == 0xC0:
			if off+1 >= len(msg) {
				return nil, 0, false
			}
			if next < 0 {
				next = off + 2
			}
			off = (n&0x3F)<<8 | int(msg[off+1])
		case n&0xC0 != 0 || off+1+n > len(msg):
			return nil, 0, false
		default:
			name = append(name, string(msg[off+1:off+1+n]))
			off += 1 + n
		}
	}
	return nil, 0, false
}

// The records in one answer. Anything that is not an answer, or is cut short, gives what could be read.
func dnsRecords(msg []byte) []dnsRecord {
	if len(msg) < 12 || msg[2]&0x80 == 0 {
		return nil
	}
	questions := int(binary.BigEndian.Uint16(msg[4:]))
	count := int(binary.BigEndian.Uint16(msg[6:])) + int(binary.BigEndian.Uint16(msg[8:])) + int(binary.BigEndian.Uint16(msg[10:]))
	off := 12
	for i := 0; i < questions; i++ {
		_, next, ok := dnsReadName(msg, off)
		if !ok {
			return nil
		}
		off = next + 4
	}
	var out []dnsRecord
	for i := 0; i < count; i++ {
		name, next, ok := dnsReadName(msg, off)
		if !ok || next+10 > len(msg) {
			break
		}
		r := dnsRecord{name: name, typ: binary.BigEndian.Uint16(msg[next:])}
		size := int(binary.BigEndian.Uint16(msg[next+8:]))
		data := next + 10
		if data+size > len(msg) {
			break
		}
		off = data + size
		switch r.typ {
		case dnsPTR:
			if r.target, _, ok = dnsReadName(msg, data); !ok {
				continue
			}
		case dnsSRV:
			if size < 7 {
				continue
			}
			r.port = int(binary.BigEndian.Uint16(msg[data+4:]))
			if r.target, _, ok = dnsReadName(msg, data+6); !ok {
				continue
			}
		case dnsTXT:
			r.txt = map[string]string{}
			for p := data; p < data+size; {
				n := int(msg[p])
				if p+1+n > data+size {
					break
				}
				k, v, _ := strings.Cut(string(msg[p+1:p+1+n]), "=")
				if k = strings.ToLower(k); k != "" {
					if _, seen := r.txt[k]; !seen {
						r.txt[k] = v
					}
				}
				p += 1 + n
			}
		case dnsA:
			if size != 4 {
				continue
			}
			r.ip = net.IP(append([]byte{}, msg[data:data+4]...))
		default:
			continue
		}
		out = append(out, r)
	}
	return out
}

// ---------- what was heard ----------

// Everything learned so far from the answers.
type heard struct {
	sync.Mutex
	kind map[string]string            // printer -> what it announced itself as (several, per kind)
	name map[string]dnsName           // printer -> its name
	srv  map[string]dnsRecord         // printer -> where it is
	txt  map[string]map[string]string // printer -> what it says about itself
	ip   map[string]net.IP            // host -> address
}

func newHeard() *heard {
	return &heard{kind: map[string]string{}, name: map[string]dnsName{}, srv: map[string]dnsRecord{}, txt: map[string]map[string]string{}, ip: map[string]net.IP{}}
}

func (h *heard) add(records []dnsRecord) {
	h.Lock()
	defer h.Unlock()
	for _, r := range records {
		switch r.typ {
		case dnsPTR:
			for _, s := range printerServices {
				if r.name.key() == s.name.key() && len(r.target) == len(s.name)+1 {
					h.kind[r.target.key()] = s.kind
					h.name[r.target.key()] = r.target
				}
			}
		case dnsSRV:
			h.srv[r.name.key()] = r
		case dnsTXT:
			h.txt[r.name.key()] = r.txt
		case dnsA:
			if _, seen := h.ip[r.name.key()]; !seen {
				h.ip[r.name.key()] = r.ip
			}
		}
	}
}

// What still has to be asked for: where a known printer is, and the address of a known host.
func (h *heard) missing() (printers, hosts []dnsName) {
	h.Lock()
	defer h.Unlock()
	for k, name := range h.name {
		srv, ok := h.srv[k]
		if !ok {
			printers = append(printers, name)
		} else if _, ok := h.ip[srv.target.key()]; !ok {
			hosts = append(hosts, srv.target)
		}
	}
	return
}

// The printers that can be added: each one once, at its address.
func (h *heard) printers() []foundPrinter {
	h.Lock()
	defer h.Unlock()
	type at struct {
		foundPrinter
		rank int
	}
	rank := map[string]int{"ipp": 0, "ipps": 1, "receipt": 2}
	best := map[string]at{}
	for k, name := range h.name {
		srv, ok := h.srv[k]
		if !ok {
			continue
		}
		ip := h.ip[srv.target.key()]
		if ip == nil || len(name) == 0 {
			continue
		}
		kind, address := h.kind[k], ip.String()
		switch kind {
		case "receipt":
			// Label Press only speaks to receipt printers on their usual port.
			if strconv.Itoa(srv.port) != receiptPort {
				continue
			}
		default:
			full := kind + "://" + net.JoinHostPort(address, strconv.Itoa(srv.port)) + "/" + strings.TrimPrefix(h.txt[k]["rp"], "/")
			if p, err := parsePrinter(full); err != nil {
				if kind == "ipps" {
					continue
				}
			} else if kind == "ipps" || p.host != net.JoinHostPort(address, defaultPrinterPort) || p.path != defaultPrinterPath {
				address = full
			}
		}
		f := at{foundPrinter{Name: name[0], Address: address, Kind: strings.TrimSuffix(kind, "s")}, rank[kind]}
		// A printer that takes PDFs is listed that way even if it also offers the receipt port:
		// an office printer must never be sent receipt data.
		if cur, ok := best[ip.String()]; !ok || f.rank < cur.rank {
			best[ip.String()] = f
		}
	}
	out := []foundPrinter{}
	for _, f := range best {
		out = append(out, f.foundPrinter)
	}
	sort.Slice(out, func(i, j int) bool {
		if a, b := strings.ToLower(out[i].Name), strings.ToLower(out[j].Name); a != b {
			return a < b
		}
		return out[i].Address < out[j].Address
	})
	return out
}

// ---------- asking the network ----------

// The networks to ask on: every one that is up, except the computer talking to itself.
// LABEL_PRESS_TEST_MDNS names one network to use instead, for testing with stand-in printers.
func findInterfaces() []net.Interface {
	all, _ := net.Interfaces()
	only := os.Getenv("LABEL_PRESS_TEST_MDNS")
	var out []net.Interface
	for _, ifi := range all {
		if only != "" {
			if ifi.Name == only {
				out = append(out, ifi)
			}
			continue
		}
		if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagMulticast == 0 || ifi.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := ifi.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil {
				out = append(out, ifi)
				break
			}
		}
	}
	return out
}

var finding sync.Mutex

// Asks every network for its printers and listens for wait. One search at a time.
func findPrinters(wait time.Duration) ([]foundPrinter, error) {
	finding.Lock()
	defer finding.Unlock()
	group, _ := net.ResolveUDPAddr("udp4", mdnsAddress)
	h := newHeard()
	var conns []*net.UDPConn
	var readers sync.WaitGroup
	for _, ifi := range findInterfaces() {
		ifi := ifi
		c, err := net.ListenMulticastUDP("udp4", &ifi, group)
		if err != nil {
			continue
		}
		hearOwnQuestions(c)
		conns = append(conns, c)
		readers.Add(1)
		go func() {
			defer readers.Done()
			buf := make([]byte, 9000)
			for {
				n, _, err := c.ReadFromUDP(buf)
				if err != nil {
					return
				}
				h.add(dnsRecords(buf[:n]))
			}
		}()
	}
	if len(conns) == 0 {
		return nil, fail(502, "Label Press could not look for printers on this network. Type the printer's address instead.")
	}
	ask := func(q []byte) {
		for _, c := range conns {
			c.WriteToUDP(q, group)
		}
	}
	services := []dnsName{}
	for _, s := range printerServices {
		services = append(services, s.name)
	}
	ask(dnsQuestion(services, dnsPTR))
	for end, round := time.Now().Add(wait), 0; time.Now().Before(end); round++ {
		time.Sleep(min(findAgain, time.Until(end)))
		// Asked a second time, because a printer that has just announced itself may stay quiet the first time.
		if round == 0 {
			ask(dnsQuestion(services, dnsPTR))
		}
		// Most printers send everything with their first answer; some have to be asked for the rest.
		printers, hosts := h.missing()
		if len(printers) > 0 {
			ask(dnsQuestion(printers, dnsSRV, dnsTXT))
		}
		if len(hosts) > 0 {
			ask(dnsQuestion(hosts, dnsA))
		}
	}
	for _, c := range conns {
		c.Close()
	}
	readers.Wait()
	return h.printers(), nil
}
