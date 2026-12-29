package azure

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/coredns/caddy"
	"github.com/coredns/coredns/core/dnsserver"
	"github.com/coredns/coredns/plugin"
	"github.com/coredns/coredns/plugin/pkg/fall"
	clog "github.com/coredns/coredns/plugin/pkg/log"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/dns/armdns"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/privatedns/armprivatedns/v2"
)

var log = clog.NewWithPlugin("azure")

func init() { plugin.Register("azure", setup) }

type zoneKey struct {
	group, name string
}

// A single azure directive can supply several zones using the same credentials.
type zoneGroup struct {
	env     clientConfig
	keys    []zoneKey
	private bool
}

func setup(c *caddy.Controller) error {
	groups, fall, refresh, err := parse(c)
	if err != nil {
		return plugin.Error("azure", err)
	}
	h := newAzure(refresh)
	for _, group := range groups {
		cred, err := group.env.credential()
		if err != nil {
			return plugin.Error("azure", err)
		}
		if err := h.addGroup(group, cred, arm.ClientOptions{}); err != nil {
			return plugin.Error("azure", err)
		}
	}
	h.Fall = fall
	ctx, cancel := context.WithCancel(context.Background())

	dnsserver.GetConfig(c).AddPlugin(func(next plugin.Handler) plugin.Handler {
		h.Next = next
		return h
	})
	c.OnStartup(func() error { return h.Run(ctx) })
	c.OnShutdown(func() error {
		cancel()
		h.updates.Wait()
		return nil
	})
	return nil
}

func (h *Azure) addGroup(group zoneGroup, cred azcore.TokenCredential, options arm.ClientOptions) error {
	options.Cloud = group.env.cloud
	public, err := armdns.NewRecordSetsClient(group.env.subscription, cred, &options)
	if err != nil {
		return err
	}
	private, err := armprivatedns.NewRecordSetsClient(group.env.subscription, cred, &options)
	if err != nil {
		return err
	}
	clients := &zoneClients{public: public, private: private}
	for _, key := range group.keys {
		h.addZone(key.group, key.name, group.private, clients)
	}
	return nil
}

func parse(c *caddy.Controller) ([]zoneGroup, fall.F, time.Duration, error) {
	var groups []zoneGroup
	var fall fall.F
	refresh := time.Minute
	type zoneID struct {
		subscription string
		zoneKey
	}
	seen := make(map[zoneID]bool)
	for c.Next() {
		env := clientConfig{cloud: cloud.AzurePublic}
		var group zoneGroup
		args := c.RemainingArgs()
		for c.NextBlock() {
			switch c.Val() {
			case "subscription":
				if !c.NextArg() {
					return nil, fall, 0, c.ArgErr()
				}
				env.subscription = c.Val()
			case "tenant":
				if !c.NextArg() {
					return nil, fall, 0, c.ArgErr()
				}
				env.tenant = c.Val()
			case "client":
				if !c.NextArg() {
					return nil, fall, 0, c.ArgErr()
				}
				env.client = c.Val()
			case "secret":
				if !c.NextArg() {
					return nil, fall, 0, c.ArgErr()
				}
				env.secret = c.Val()
			case "environment":
				if !c.NextArg() {
					return nil, fall, 0, c.ArgErr()
				}
				var err error
				if env.cloud, err = azureCloud(c.Val()); err != nil {
					return nil, fall, 0, c.Errf("cannot set azure environment: %q", err.Error())
				}
			case "fallthrough":
				fall.SetZonesFromArgs(c.RemainingArgs())
			case "access":
				if !c.NextArg() {
					return nil, fall, 0, c.ArgErr()
				}
				access := c.Val()
				if access != "public" && access != "private" {
					return nil, fall, 0, c.Errf("invalid access value: can be public/private, found: %s", access)
				}
				group.private = access == "private"
			case "refresh":
				if !c.NextArg() {
					return nil, fall, 0, c.ArgErr()
				}
				refreshStr := c.Val()
				_, err := strconv.Atoi(refreshStr)
				if err == nil {
					refreshStr += "s"
				}
				refresh, err = time.ParseDuration(refreshStr)
				if err != nil {
					return nil, fall, 0, c.Errf("unable to parse duration: %v", err)
				}
				if refresh <= 0 {
					return nil, fall, 0, c.Errf("refresh interval must be greater than 0: %q", refreshStr)
				}
			default:
				return nil, fall, 0, c.Errf("unknown property: %q", c.Val())
			}
		}
		group.env = env
		group.keys = make([]zoneKey, 0, len(args))
		for _, arg := range args {
			rg, name, ok := strings.Cut(arg, ":")
			if !ok || rg == "" || name == "" {
				return nil, fall, 0, c.Errf("invalid resource group/zone: %q", arg)
			}
			key := zoneKey{group: rg, name: name}
			// Normalize only the conflict key so zone.zone keeps the spelling
			// passed to the Azure ARM API.
			id := zoneID{env.subscription, zoneKey{group: rg, name: plugin.Name(name).Normalize()}}
			if seen[id] {
				return nil, fall, 0, c.Errf("conflicting zone: %q", arg)
			}
			seen[id] = true
			group.keys = append(group.keys, key)
		}
		groups = append(groups, group)
	}
	return groups, fall, refresh, nil
}
