package file

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"github.com/coredns/coredns/plugin"
	"github.com/coredns/coredns/plugin/file/tree"
	"github.com/coredns/coredns/request"

	"github.com/miekg/dns"
)

// Upstreamer is used to resolve CNAME or other external targets during the
// resolution process.
type Upstreamer interface {
	Lookup(ctx context.Context, state request.Request, name string, typ uint16) (*dns.Msg, error)
}

// Zone is a structure that contains all data related to a DNS zone.
type Zone struct {
	origin     string
	origLen    int
	file       string
	file_mtime time.Time
	*tree.Tree
	Apex
	Expired bool

	sync.RWMutex

	StartupOnce  sync.Once
	TransferFrom []string

	ReloadInterval time.Duration
	ReloadByMtime  bool
	reloadShutdown chan bool

	Upstream Upstreamer // Upstream for looking up external names during the resolution process.
}

// Apex contains the apex records of a zone: SOA, NS and their potential signatures.
type Apex struct {
	SOA    *dns.SOA
	NS     []dns.RR
	SIGSOA []dns.RR
	SIGNS  []dns.RR
}

// NewZone returns a new zone.
func NewZone(name, file string) *Zone {
	return &Zone{
		origin:         plugin.Name(name).Normalize(),
		origLen:        dns.CountLabel(dns.Fqdn(name)),
		file:           filepath.Clean(file),
		Tree:           &tree.Tree{},
		reloadShutdown: make(chan bool),
	}
}

// Copy copies a zone.
func (z *Zone) Copy() *Zone {
	z1 := NewZone(z.origin, z.file)
	z1.TransferFrom = z.TransferFrom

	z.RLock()
	z1.Expired = z.Expired
	z1.Apex = z.Apex
	z.RUnlock()

	return z1
}

// CopyWithoutApex copies zone z without the Apex records.
func (z *Zone) CopyWithoutApex() *Zone {
	z1 := NewZone(z.origin, z.file)
	z1.TransferFrom = z.TransferFrom

	z.RLock()
	z1.Expired = z.Expired
	z.RUnlock()

	return z1
}

// normalizeTarget normalizes name that appears in RDATA without altering its protocol meaning.
func normalizeTarget(n string, fold bool) string {
	if fold {
		return plugin.Name(n).NormalizeEscapeAndFold()
	}
	return plugin.Name(n).NormalizeEscape()
}

// Insert inserts r into z.
//
// Escapes in RDATA names are normalized. Case is preserved except for NS, SOA, CNAME and MX resource records.
func (z *Zone) Insert(r dns.RR) error {
	h := r.Header()
	// Zone text keeps escapes and case as written (see escape_test.go), while names decoded from
	// wire have canonical escapes. Normalized owners are served consistently and compress against
	// each other.
	h.Name = plugin.Name(h.Name).Normalize()

	// In general folding of names in RDATA should follow zone admin choice.
	// Known special cases are explicitly documented.
	switch h.Rrtype {
	case dns.TypeNS:
		// Fold for backward compatibility.
		r.(*dns.NS).Ns = normalizeTarget(r.(*dns.NS).Ns, true)

		if h.Name == z.origin {
			z.NS = append(z.NS, r)
			return nil
		}
	case dns.TypeSOA:
		// Fold for backward compatibility.
		r.(*dns.SOA).Ns = normalizeTarget(r.(*dns.SOA).Ns, true)
		r.(*dns.SOA).Mbox = normalizeTarget(r.(*dns.SOA).Mbox, true)

		z.SOA = r.(*dns.SOA)
		return nil
	case dns.TypeSRV:
		// No folding: SRV target does not participate in compression.
		r.(*dns.SRV).Target = normalizeTarget(r.(*dns.SRV).Target, false)
	case dns.TypeCNAME:
		// Fold for backward compatibility.
		r.(*dns.CNAME).Target = normalizeTarget(r.(*dns.CNAME).Target, true)
	case dns.TypePTR:
		// No folding: DNS Service Discovery displays leftmost label to the user.
		r.(*dns.PTR).Ptr = normalizeTarget(r.(*dns.PTR).Ptr, false)
	case dns.TypeMX:
		// Fold for backward compatibility.
		r.(*dns.MX).Mx = normalizeTarget(r.(*dns.MX).Mx, true)
	case dns.TypeDNAME:
		// No folding: target is spliced into synthesized CNAMEs as written.
		r.(*dns.DNAME).Target = normalizeTarget(r.(*dns.DNAME).Target, false)
	case dns.TypeRRSIG:
		x := r.(*dns.RRSIG)
		switch x.TypeCovered {
		case dns.TypeSOA:
			z.SIGSOA = append(z.SIGSOA, x)
			return nil
		case dns.TypeNS:
			if h.Name == z.origin {
				z.SIGNS = append(z.SIGNS, x)
				return nil
			}
		}
	case dns.TypeNSEC3, dns.TypeNSEC3PARAM:
		return fmt.Errorf("NSEC3 zone is not supported, dropping RR: %s for zone: %s", h.Name, z.origin)
	case dns.TypeSVCB:
		// No folding: Folding target breaks pre-signed zones.
		r.(*dns.SVCB).Target = normalizeTarget(r.(*dns.SVCB).Target, false)
	case dns.TypeHTTPS:
		// No folding: Folding target breaks pre-signed zones.
		r.(*dns.HTTPS).Target = normalizeTarget(r.(*dns.HTTPS).Target, false)
	}

	z.Tree.Insert(r)
	return nil
}

// File retrieves the file path in a safe way.
func (z *Zone) File() string {
	z.RLock()
	defer z.RUnlock()
	return z.file
}

// SetFile updates the file path in a safe way.
func (z *Zone) SetFile(path string) {
	z.Lock()
	z.file = path
	z.Unlock()
}

// snapshot returns the apex and tree under a single read lock so callers see
// a consistent zone generation even if TransferIn or Reload swaps them.
func (z *Zone) snapshot() (Apex, *tree.Tree) {
	z.RLock()
	defer z.RUnlock()
	return z.Apex, z.Tree
}

// setData atomically replaces the zone's apex and tree and clears the expired
// flag. It is the write-side counterpart to snapshot.
func (z *Zone) setData(ap Apex, t *tree.Tree) {
	z.Lock()
	z.Apex = ap
	z.Tree = t
	z.Expired = false
	z.Unlock()
}

// records returns the apex records in zone-file order (SOA, RRSIG(SOA), NS,
// RRSIG(NS)), or an error if no SOA is set.
func (a Apex) records() ([]dns.RR, error) {
	if a.SOA == nil {
		return nil, fmt.Errorf("no SOA")
	}
	rrs := make([]dns.RR, 0, 1+len(a.SIGSOA)+len(a.NS)+len(a.SIGNS))
	rrs = append(rrs, a.SOA)
	rrs = append(rrs, a.SIGSOA...)
	rrs = append(rrs, a.NS...)
	rrs = append(rrs, a.SIGNS...)
	return rrs, nil
}

// ApexIfDefined returns the apex nodes from z. The SOA record is the first record, if it does not exist, an error is returned.
func (z *Zone) ApexIfDefined() ([]dns.RR, error) {
	ap, _ := z.snapshot()
	return ap.records()
}

// NameFromRight returns the labels from the right, staring with the
// origin and then i labels extra. When we are overshooting the name
// the returned boolean is set to true.
func (z *Zone) nameFromRight(qname string, i int) (string, bool) {
	if i <= 0 {
		return z.origin, false
	}

	n := len(qname)
	for j := 1; j <= z.origLen; j++ {
		m, shot := dns.PrevLabel(qname[:n], 1)
		if shot {
			return qname, shot
		}
		n = m
	}

	for j := 1; j <= i; j++ {
		m, shot := dns.PrevLabel(qname[:n], 1)
		if shot {
			return qname, shot
		}
		n = m
	}
	return qname[n:], false
}

func (z *Zone) getSOA() *dns.SOA {
	z.RLock()
	defer z.RUnlock()
	return z.SOA
}
