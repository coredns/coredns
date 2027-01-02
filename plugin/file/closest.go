package file

import (
	"github.com/coredns/coredns/plugin/file/tree"

	"github.com/miekg/dns"
)

// ClosestEncloser returns the closest encloser for qname. If that is an empty non-terminal, the
// returned element has no RRs.
func (z *Zone) ClosestEncloser(qname string) (*tree.Elem, bool) {
	_, zoneTree := z.snapshot()
	if zoneTree == nil {
		return nil, false
	}

	offset, end := dns.NextLabel(qname, 0)
	for !end {
		elem, _ := zoneTree.Search(qname)
		if elem != nil {
			return elem, true
		}
		if hasDescendant(zoneTree, qname) {
			return tree.NewEmptyElem(qname), true
		}
		qname = qname[offset:]

		offset, end = dns.NextLabel(qname, 0)
	}

	return zoneTree.Search(z.origin)
}
