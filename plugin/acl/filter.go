package acl

import (
	"cmp"
	"encoding/binary"
	"net"
	"net/netip"
	"slices"
)

// ipFilter is a set of networks. An IPv4 network only matches IPv4 addresses
// (an IPv4-mapped IPv6 address counts as IPv4) and an IPv6 network only IPv6
// addresses.
//
// Each family keeps its networks as address ranges, sorted and merged where
// they overlap, so a lookup is one binary search however many networks there
// are and whatever their prefix lengths. IPv4 ranges are uint32s, which
// compare faster than netip.Addr.
type ipFilter struct {
	v4 []addrRange[uint32]
	v6 []addrRange[netip.Addr]
}

type addrRange[T any] struct {
	first, last T
}

func newIPFilter() *ipFilter { return &ipFilter{} }

// newDefaultFilter returns a filter that matches every address.
func newDefaultFilter() *ipFilter {
	f := newIPFilter()
	f.insert(netip.MustParsePrefix("0.0.0.0/0"))
	f.insert(netip.MustParsePrefix("::/0"))
	return f
}

// insertNet adds n as net.ParseCIDR returns it: 4-byte IPv4 networks are IPv4,
// all other networks, including IPv4-mapped ones, are IPv6.
func (f *ipFilter) insertNet(n *net.IPNet) {
	addr, _ := netip.AddrFromSlice(n.IP)
	ones, _ := n.Mask.Size()
	f.insert(netip.PrefixFrom(addr, ones))
}

func (f *ipFilter) insert(p netip.Prefix) {
	p = p.Masked()
	first, last := p.Addr(), lastAddr(p)
	if first.Is4() {
		f.v4 = insertRange(f.v4, addrRange[uint32]{v4Uint(first), v4Uint(last)}, cmp.Compare[uint32])
	} else {
		f.v6 = insertRange(f.v6, addrRange[netip.Addr]{first, last}, netip.Addr.Compare)
	}
}

// lastAddr returns the highest address in p.
func lastAddr(p netip.Prefix) netip.Addr {
	b := p.Addr().AsSlice()
	for i := p.Bits(); i < len(b)*8; i++ {
		b[i/8] |= 1 << (7 - i%8)
	}
	last, _ := netip.AddrFromSlice(b)
	return last
}

func v4Uint(a netip.Addr) uint32 {
	b := a.As4()
	return binary.BigEndian.Uint32(b[:])
}

// insertRange adds r to the sorted, non-overlapping ranges rs and merges any
// ranges that now overlap. It only runs at setup, so it simply re-sorts.
func insertRange[T any](rs []addrRange[T], r addrRange[T], compare func(a, b T) int) []addrRange[T] {
	rs = append(rs, r)
	slices.SortFunc(rs, func(a, b addrRange[T]) int { return compare(a.first, b.first) })
	merged := rs[:1]
	for _, r := range rs[1:] {
		last := &merged[len(merged)-1]
		if compare(r.first, last.last) <= 0 {
			if compare(r.last, last.last) > 0 {
				last.last = r.last
			}
			continue
		}
		merged = append(merged, r)
	}
	return merged
}

// contains reports whether ip is in one of the filter's networks.
func (f *ipFilter) contains(ip netip.Addr) bool {
	ip = ip.Unmap()
	if ip.Is4() {
		return inRanges(f.v4, v4Uint(ip), cmp.Compare[uint32])
	}
	return inRanges(f.v6, ip, netip.Addr.Compare)
}

// inRanges reports whether a is in one of the sorted, non-overlapping ranges rs.
func inRanges[T any](rs []addrRange[T], a T, compare func(a, b T) int) bool {
	// The first range that starts after a; a can only be in the one before it.
	i, _ := slices.BinarySearchFunc(rs, a, func(r addrRange[T], a T) int {
		return cmp.Or(compare(r.first, a), -1)
	})
	return i > 0 && compare(a, rs[i-1].last) <= 0
}
