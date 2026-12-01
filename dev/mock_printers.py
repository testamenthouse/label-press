#!/usr/bin/env python3
"""Stand-in printers that announce themselves, for testing Find printers without real ones.

They answer the same questions real printers answer (mDNS, 224.0.0.251:5353), but only on
this computer's own loopback network, so nothing reaches the real network and no real
printer is asked anything. Their addresses are in 192.0.2.0/24, which is reserved for
examples and belongs to nobody.

    python3 dev/mock_printers.py &
    LABEL_PRESS_TEST_MDNS=lo0 LABEL_PRESS_DATA=/tmp/lpdata go run .     (lo0 on a Mac)

What Find printers should then list:
    Stand-in Back Room         ipp://192.0.2.13:8631/printers/back   (its own port and path)
    Stand-in Label Printer     192.0.2.10
    Stand-in Office Printer    192.0.2.11   (offers PDFs and the receipt port: listed once, as a PDF printer)
    Stand-in Receipt Printer   192.0.2.12   (answers in three steps: name, then place, then address)

Pass another address of this computer as the first argument to use that network instead of 127.0.0.1.
"""
import socket
import struct
import sys

GROUP, PORT = "224.0.0.251", 5353
A, PTR, TXT, SRV = 1, 12, 16, 33
IPP, RAW = ("_ipp", "_tcp", "local"), ("_pdl-datastream", "_tcp", "local")

# name, service, port, host, address, what it says about itself, answers everything at once
PRINTERS = [
    ("Stand-in Label Printer", IPP, 631, "standin-label", "192.0.2.10", ["rp=ipp/print", "ty=Stand-in Label"], True),
    ("Stand-in Office Printer", IPP, 631, "standin-office", "192.0.2.11", ["rp=ipp/print"], True),
    ("Stand-in Office Printer", RAW, 9100, "standin-office", "192.0.2.11", [], True),
    ("Stand-in Receipt Printer", RAW, 9100, "standin-receipt", "192.0.2.12", [], False),
    ("Stand-in Back Room", IPP, 8631, "standin-back", "192.0.2.13", ["rp=printers/back"], True),
]


def name(labels):
    return b"".join(bytes([len(l.encode())]) + l.encode() for l in labels) + b"\0"


def record(owner, kind, data):
    return name(owner) + struct.pack(">HHIH", kind, 0x8001, 10, len(data)) + data


def read_name(msg, off):
    labels, jumped, end = [], False, off
    for _ in range(32):
        n = msg[off]
        if n == 0:
            return tuple(l.lower() for l in labels), (end if jumped else off + 1)
        if n & 0xC0 == 0xC0:
            if not jumped:
                end = off + 2
            off, jumped = ((n & 0x3F) << 8) | msg[off + 1], True
            continue
        labels.append(msg[off + 1:off + 1 + n].decode("utf-8", "replace"))
        off += 1 + n
    raise ValueError("name loops")


def questions(msg):
    if len(msg) < 12 or msg[2] & 0x80:
        return []
    out, off = [], 12
    for _ in range(struct.unpack(">H", msg[4:6])[0]):
        labels, off = read_name(msg, off)
        out.append((labels, struct.unpack(">H", msg[off:off + 2])[0]))
        off += 4
    return out


def answers(asked):
    out = []
    for title, service, port, host, address, says, at_once in PRINTERS:
        printer, hostname = (title,) + service, (host, "local")
        low = lambda labels: tuple(l.lower() for l in labels)
        srv = record(printer, SRV, struct.pack(">HHH", 0, 0, port) + name(hostname))
        txt = record(printer, TXT, b"".join(bytes([len(s)]) + s.encode() for s in says) or b"\0")
        adr = record(hostname, A, socket.inet_aton(address))
        for labels, kind in asked:
            if labels == low(service) and kind == PTR:
                out.append(record(service, PTR, name(printer)))
                if at_once:
                    out += [srv, txt, adr]
            elif labels == low(printer) and kind == SRV:
                out.append(srv)
            elif labels == low(printer) and kind == TXT:
                out.append(txt)
            elif labels == low(hostname) and kind == A:
                out.append(adr)
    return out


def main():
    here = sys.argv[1] if len(sys.argv) > 1 else "127.0.0.1"
    s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM, socket.IPPROTO_UDP)
    s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    if hasattr(socket, "SO_REUSEPORT"):
        s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEPORT, 1)
    s.bind(("", PORT))
    s.setsockopt(socket.IPPROTO_IP, socket.IP_ADD_MEMBERSHIP, socket.inet_aton(GROUP) + socket.inet_aton(here))
    s.setsockopt(socket.IPPROTO_IP, socket.IP_MULTICAST_IF, socket.inet_aton(here))
    s.setsockopt(socket.IPPROTO_IP, socket.IP_MULTICAST_LOOP, 1)
    s.setsockopt(socket.IPPROTO_IP, socket.IP_MULTICAST_TTL, 1)
    print("Stand-in printers are answering on", here, flush=True)
    while True:
        msg, _ = s.recvfrom(9000)
        try:
            asked = questions(msg)
        except (ValueError, IndexError, struct.error):
            continue
        found = answers(asked)
        if found:
            print("asked:", ", ".join(".".join(l) + "/" + str(k) for l, k in asked), "-> answered", len(found), flush=True)
            s.sendto(struct.pack(">HHHHHH", 0, 0x8400, 0, len(found), 0, 0) + b"".join(found), (GROUP, PORT))


if __name__ == "__main__":
    main()
