package file

import (
	"github.com/coredns/coredns/plugin/file/tree"
	"github.com/coredns/coredns/plugin/transfer"

	"github.com/miekg/dns"
)

// Transfer implements the transfer.Transfer interface.
func (f File) Transfer(zone string, serial uint32) (<-chan []dns.RR, error) {
	matched, z, ok := f.lookupZone(zone)
	if !ok || matched != zone || z == nil {
		return nil, transfer.ErrNotAuthoritative
	}
	return z.Transfer(serial)
}

// TransferIXFR implements the transfer.IXFRTransferer interface.
func (f File) TransferIXFR(zone string, serial uint32) (<-chan []dns.RR, error) {
	matched, z, ok := f.lookupZone(zone)
	if !ok || matched != zone || z == nil {
		return nil, transfer.ErrNotAuthoritative
	}
	return z.TransferIXFR(serial)
}

// TransferIXFR transfers a zone for an IXFR request with serial in the returned channel.
// A client serial equal to or greater than the zone's serial returns a single SOA record;
// an older serial falls back to a full zone transfer. Expired zones return transfer.ErrNotAuthoritative.
func (z *Zone) TransferIXFR(serial uint32) (<-chan []dns.RR, error) {
	return z.transfer(serial, true)
}

// Transfer transfers a zone with serial in the returned channel and implements IXFR fallback, by just
// sending a single SOA record. Expired zones return transfer.ErrNotAuthoritative.
func (z *Zone) Transfer(serial uint32) (<-chan []dns.RR, error) {
	return z.transfer(serial, false)
}

func (z *Zone) transfer(serial uint32, ixfr bool) (<-chan []dns.RR, error) {
	z.RLock()
	if z.Expired {
		z.RUnlock()
		return nil, transfer.ErrNotAuthoritative
	}
	ap, t := z.Apex, z.Tree
	z.RUnlock()
	apex, err := ap.records()
	if err != nil {
		return nil, err
	}

	ch := make(chan []dns.RR)
	go func() {
		if (ixfr && serial >= ap.SOA.Serial) || (!ixfr && serial != 0 && ap.SOA.Serial == serial) { // ixfr fallback, only send SOA
			ch <- []dns.RR{ap.SOA}

			close(ch)
			return
		}

		ch <- apex
		t.Walk(func(e *tree.Elem, _ map[uint16][]dns.RR) error { ch <- e.All(); return nil })
		ch <- []dns.RR{ap.SOA}

		close(ch)
	}()

	return ch, nil
}
