package azure

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/coredns/coredns/plugin"
	"github.com/coredns/coredns/plugin/file"
	"github.com/coredns/coredns/plugin/pkg/fall"
	"github.com/coredns/coredns/plugin/pkg/upstream"
	"github.com/coredns/coredns/request"

	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/dns/armdns"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/privatedns/armprivatedns/v2"
	"github.com/miekg/dns"
)

type zoneClients struct {
	public  *armdns.RecordSetsClient
	private *armprivatedns.RecordSetsClient
}

type zone struct {
	clients *zoneClients
	id      string
	z       *file.Zone
	zone    string
	private bool
}

type zones map[string][]*zone

// Azure is the core struct of the azure plugin.
type Azure struct {
	zoneNames []string
	upstream  *upstream.Upstream
	refresh   time.Duration
	zMu       sync.RWMutex
	zones     zones
	updates   sync.WaitGroup

	Next plugin.Handler
	Fall fall.F
}

// New initializes the configured DNS zones without contacting Azure.
// refresh sets how often the zones are refreshed from Azure DNS.
func New(_ctx context.Context, publicClient *armdns.RecordSetsClient, privateClient *armprivatedns.RecordSetsClient, keys map[string][]string, accessMap map[string]string, refresh time.Duration) (*Azure, error) {
	h := newAzure(refresh)
	clients := &zoneClients{public: publicClient, private: privateClient}
	for group, names := range keys {
		for _, name := range names {
			h.addZone(group, name, accessMap[group+name] == "private", clients)
		}
	}
	return h, nil
}

func newAzure(refresh time.Duration) *Azure {
	return &Azure{zones: make(zones), upstream: upstream.New(), refresh: refresh}
}

func (h *Azure) addZone(group, name string, private bool, clients *zoneClients) {
	fqdn := dns.Fqdn(name)
	if _, ok := h.zones[fqdn]; !ok {
		h.zoneNames = append(h.zoneNames, fqdn)
	}
	h.zones[fqdn] = append(h.zones[fqdn], &zone{
		id: group, zone: name, private: private, clients: clients,
		z: file.NewZone(fqdn, ""),
	})
}

// Run starts initial and periodic zone synchronization in the background.
func (h *Azure) Run(ctx context.Context) error {
	h.updates.Go(func() {
		h.run(ctx, h.refresh)
	})
	return nil
}

func (h *Azure) run(ctx context.Context, interval time.Duration) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			if ctx.Err() != nil {
				return
			}
			if err := h.updateZones(ctx); err != nil && ctx.Err() == nil {
				log.Errorf("Failed to update zones %v: %v", h.zoneNames, err)
			}
			timer.Reset(interval)
		}
	}
}

func (h *Azure) updateZones(ctx context.Context) error {
	errs := make([]string, 0)
	for zName, z := range h.zones {
		for _, hostedZone := range z {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err := h.updateZone(ctx, zName, hostedZone); err != nil {
				errs = append(errs, fmt.Sprintf("failed to update %s:%s from azure: %v", hostedZone.id, hostedZone.zone, err))
			}
		}
	}

	if len(errs) != 0 {
		return fmt.Errorf("errors updating zones: %v", errs)
	}
	return nil
}

func (h *Azure) updateZone(ctx context.Context, name string, hostedZone *zone) error {
	// Bound the entire listing, including SDK retries and all pages, so a
	// failing zone cannot indefinitely prevent other zones from updating.
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	newZ := file.NewZone(name, "")
	if hostedZone.private {
		pager := hostedZone.clients.private.NewListPager(hostedZone.id, hostedZone.zone, nil)
		for pager.More() {
			page, err := pager.NextPage(ctx)
			if err != nil {
				return err
			}
			if page.Value == nil {
				return fmt.Errorf("missing record sets in Azure DNS response")
			}
			for _, set := range page.Value {
				if set == nil || set.Properties == nil {
					return fmt.Errorf("missing private record set properties")
				}
				if err := insertRecords(newZ, privateRecords(set.Properties)); err != nil {
					return err
				}
			}
		}
	} else {
		pager := hostedZone.clients.public.NewListByDNSZonePager(hostedZone.id, hostedZone.zone, nil)
		for pager.More() {
			page, err := pager.NextPage(ctx)
			if err != nil {
				return err
			}
			if page.Value == nil {
				return fmt.Errorf("missing record sets in Azure DNS response")
			}
			for _, set := range page.Value {
				if set == nil || set.Properties == nil {
					return fmt.Errorf("missing public record set properties")
				}
				if err := insertRecords(newZ, set.Properties); err != nil {
					return err
				}
			}
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if newZ.SOA == nil {
		return fmt.Errorf("zone has no SOA record")
	}
	newZ.Upstream = h.upstream
	h.zMu.Lock()
	hostedZone.z = newZ
	h.zMu.Unlock()
	return nil
}

// ServeDNS implements the plugin.Handler interface.
func (h *Azure) ServeDNS(ctx context.Context, w dns.ResponseWriter, r *dns.Msg) (int, error) {
	state := request.Request{W: w, Req: r}
	qname := state.Name()

	zone := plugin.Zones(h.zoneNames).Matches(qname)
	if zone == "" {
		return plugin.NextOrFailure(h.Name(), h.Next, ctx, w, r)
	}

	zones, ok := h.zones[zone] // ok true if we are authoritative for the zone.
	if !ok || zones == nil {
		return dns.RcodeServerFailure, nil
	}

	m := new(dns.Msg)
	m.SetReply(r)
	m.Authoritative = true
	var result file.Result
	var truncated bool
	for _, z := range zones {
		// Only the zone pointer itself needs to be guarded against a
		// concurrent swap in updateZones; Lookup can run unlocked since it
		// may block for a while resolving external names via upstream.
		h.zMu.RLock()
		zz := z.z
		h.zMu.RUnlock()

		m.Answer, m.Ns, m.Extra, result, truncated = zz.Lookup(ctx, state, qname)
		m.Truncated = m.Truncated || truncated

		// record type exists for this name (NODATA).
		if len(m.Answer) != 0 || result == file.NoData {
			break
		}
	}

	if len(m.Answer) == 0 && result != file.NoData && h.Fall.Through(qname) {
		return plugin.NextOrFailure(h.Name(), h.Next, ctx, w, r)
	}

	switch result {
	case file.Success:
	case file.NoData:
	case file.NameError:
		m.Rcode = dns.RcodeNameError
	case file.Delegation:
		m.Authoritative = false
	case file.ServerFailure:
		return dns.RcodeServerFailure, nil
	}

	w.WriteMsg(m)
	return dns.RcodeSuccess, nil
}

// Name implements plugin.Handler.Name.
func (h *Azure) Name() string { return "azure" }
