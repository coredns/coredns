// Package cidr contains functions that deal with classless reverse zones in the DNS.
package cidr

import (
	"net"
	"slices"
	"strings"

	"github.com/miekg/dns"
)

// Split returns a slice of non-overlapping subnets that in union equal the subnet n,
// and where each subnet falls on a reverse name segment boundary.
// for ipv4 this is any multiple of 8 bits (/8, /16, /24 or /32)
// for ipv6 this is any multiple of 4 bits
func Split(n *net.IPNet) []string {
	boundary := 8
	nstr := n.String()
	if strings.Contains(nstr, ":") {
		boundary = 4
	}
	ones, _ := n.Mask.Size()
	if ones%boundary == 0 {
		return []string{n.String()}
	}

	mask := (ones + boundary - 1) / boundary * boundary
	networks := nets(n, mask)
	cidrs := make([]string, len(networks))
	for i := range networks {
		cidrs[i] = networks[i].String()
	}
	return cidrs
}

// nets returns the subnets with prefix length newPrefixLen that together make up network.
// Split rounds newPrefixLen up to its reverse-zone boundary, so the bits that vary lie in one byte.
func nets(network *net.IPNet, newPrefixLen int) []*net.IPNet {
	prefixLen, bits := network.Mask.Size()
	mask := net.CIDRMask(newPrefixLen, bits)
	idx, shift := (newPrefixLen-1)/8, (8-newPrefixLen%8)%8
	// Clear host bits and match the IP length to the mask, in case network isn't from net.ParseCIDR.
	base := network.IP.Mask(network.Mask)
	nets := make([]*net.IPNet, 1<<(newPrefixLen-prefixLen))
	for i := range nets {
		ip := slices.Clone(base)
		ip[idx] |= byte(i) << shift
		nets[i] = &net.IPNet{IP: ip, Mask: mask}
	}
	return nets
}

// Reverse return the reverse zones that are authoritative for each net in ns.
func Reverse(nets []string) []string {
	rev := make([]string, len(nets))
	for i := range nets {
		ip, n, _ := net.ParseCIDR(nets[i])
		r, err1 := dns.ReverseAddr(ip.String())
		if err1 != nil {
			continue
		}
		ones, bits := n.Mask.Size()
		// get the size, in bits, of each portion of hostname defined in the reverse address. (8 for IPv4, 4 for IPv6)
		sizeDigit := 8
		if len(n.IP) == net.IPv6len {
			sizeDigit = 4
		}
		// Get the first lower octet boundary to see what encompassing zone we should be authoritative for.
		mod := (bits - ones) % sizeDigit
		nearest := (bits - ones) + mod
		offset := 0
		var end bool
		for range nearest / sizeDigit {
			offset, end = dns.NextLabel(r, offset)
			if end {
				break
			}
		}
		rev[i] = r[offset:]
	}
	return rev
}
