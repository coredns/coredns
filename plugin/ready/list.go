package ready

import (
	"slices"
	"sort"
	"strings"
	"sync"
)

// list is a structure that holds the plugins that signals readiness for this server block.
type list struct {
	sync.RWMutex
	rs map[instance]check
}

// instance identifies a plugin in a server block.
type instance struct {
	name  string
	block int
}

// check is the readiness check of an instance, with the ready settings of its
// server block.
type check struct {
	// r is set to nil once the plugin is ready and needs no further monitoring.
	r    Readiness
	port string // port of the endpoint that reports it
	// continuously keeps the check after the plugin has been ready.
	continuously bool
}

// Reset resets l
func (l *list) Reset() {
	l.Lock()
	defer l.Unlock()
	l.rs = nil
}

// Append adds the check of instance i to l, replacing what was there for it before.
func (l *list) Append(i instance, c check) {
	l.Lock()
	defer l.Unlock()

	if l.rs == nil {
		l.rs = make(map[instance]check)
	}
	l.rs[i] = c
}

// Ready return true when all plugins reported at port are ready, if the returned value is
// false the string contains a comma separated list of plugins that are not ready.
func (l *list) Ready(port string) (bool, string) {
	l.Lock()
	defer l.Unlock()
	ok := true
	s := []string{}
	for i, c := range l.rs {
		if c.r == nil || c.port != port {
			continue
		}
		if c.r.Ready() {
			if !c.continuously {
				c.r = nil
				l.rs[i] = c
			}
			continue
		}
		ok = false
		s = append(s, i.name)
	}
	if ok {
		return true, ""
	}
	sort.Strings(s)
	return false, strings.Join(slices.Compact(s), ",")
}
