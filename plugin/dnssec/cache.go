package dnssec

import (
	"hash/maphash"
	"time"

	"github.com/coredns/coredns/plugin/pkg/cache"

	"github.com/miekg/dns"
)

// seed keys the signature cache hash with a per-process random value.
var seed = maphash.MakeSeed()

// hash serializes the RRset and returns a signature cache key.
func hash(rrs []dns.RR) uint64 {
	var h maphash.Hash
	h.SetSeed(seed)
	// we need to hash the entire RRset to pick the correct sig, if the rrset
	// changes for whatever reason we should resign.
	// We could use wirefmt, or the string format, both create garbage when creating
	// the hash key. And of course is a uint64 big enough?
	for _, rr := range rrs {
		h.WriteString(rr.String())
	}
	return h.Sum64()
}

func periodicClean(c *cache.Cache[[]dns.RR], stop <-chan struct{}) {
	tick := time.NewTicker(8 * time.Hour)
	defer tick.Stop()
	for {
		select {
		case <-tick.C:
			// we sign for 8 days, check if a signature in the cache reached 75% of that (i.e. 6), if found delete
			// the signature
			is75 := time.Now().UTC().Add(twoDays)
			c.Walk(func(items map[uint64][]dns.RR, key uint64) bool {
				for _, rr := range items[key] {
					if !rr.(*dns.RRSIG).ValidityPeriod(is75) {
						delete(items, key)
					}
				}
				return true
			})

		case <-stop:
			return
		}
	}
}
