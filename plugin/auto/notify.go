package auto

import (
	"slices"
	"sync"

	"github.com/coredns/caddy"
)

// startupNotifies holds the NOTIFYs for the zones loaded while an instance starts. They are sent
// from the instance startup event, once the servers are listening and secondaries can query us.
type startupNotifies struct {
	mu  sync.Mutex
	fns []func()
}

type startupNotifiesKey struct{}

func startupNotifiesForController(c *caddy.Controller) *startupNotifies {
	if s, ok := c.Get(startupNotifiesKey{}).(*startupNotifies); ok {
		return s
	}
	s := &startupNotifies{}
	c.Set(startupNotifiesKey{}, s)
	return s
}

func (s *startupNotifies) add(fn func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fns = append(s.fns, fn)
}

func (s *startupNotifies) take() []func() {
	s.mu.Lock()
	defer s.mu.Unlock()
	fns := s.fns
	s.fns = nil
	return fns
}

var eventHookMu sync.Mutex

// Caddy removes all event hooks before a SIGUSR1 restart, so register the hook on every setup
// while avoiding duplicate registration.
func registerEventHook() {
	eventHookMu.Lock()
	defer eventHookMu.Unlock()

	if slices.Contains(caddy.ListPlugins()["event_hooks"], "auto") {
		return
	}
	caddy.RegisterEventHook("auto", hook)
}

func hook(event caddy.EventName, info any) error {
	if event != caddy.InstanceStartupEvent {
		return nil
	}
	instance, ok := info.(*caddy.Instance)
	if !ok {
		return nil
	}
	instance.StorageMu.RLock()
	s, _ := instance.Storage[startupNotifiesKey{}].(*startupNotifies)
	instance.StorageMu.RUnlock()
	if s == nil {
		return nil
	}
	for _, fn := range s.take() {
		go fn()
	}
	return nil
}
