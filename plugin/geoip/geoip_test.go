package geoip

import (
	"context"
	"fmt"
	"net"
	"testing"

	"github.com/coredns/coredns/plugin/metadata"
	"github.com/coredns/coredns/plugin/test"
	"github.com/coredns/coredns/request"

	"github.com/maxmind/mmdbwriter"
	"github.com/maxmind/mmdbwriter/mmdbtype"
	"github.com/miekg/dns"
)

func TestMetadata(t *testing.T) {
	cityDBPath := createCityDB(t, "DBIP-City-Lite")
	asnDBPath := createASNDB(t)

	tests := []struct {
		label         string
		expectedValue string
		dbPath        string
		remoteIP      string
	}{
		// City database tests
		{"geoip/city/name", "Cambridge", cityDBPath, "81.2.69.142"},
		{"geoip/country/code", "GB", cityDBPath, "81.2.69.142"},
		{"geoip/country/name", "United Kingdom", cityDBPath, "81.2.69.142"},
		{"geoip/country/is_in_european_union", "true", cityDBPath, "81.2.69.142"},
		{"geoip/continent/code", "EU", cityDBPath, "81.2.69.142"},
		{"geoip/continent/name", "Europe", cityDBPath, "81.2.69.142"},
		{"geoip/latitude", "52.2242", cityDBPath, "81.2.69.142"},
		{"geoip/longitude", "0.1315", cityDBPath, "81.2.69.142"},
		{"geoip/timezone", "Europe/London", cityDBPath, "81.2.69.142"},
		{"geoip/postalcode", "CB4", cityDBPath, "81.2.69.142"},
		{"geoip/subdivisions/code", "ENG,CAM", cityDBPath, "81.2.69.142"},

		// ASN database tests
		{"geoip/asn/number", "12345", asnDBPath, "81.2.69.142"},
		{"geoip/asn/org", "Test ASN Organization", asnDBPath, "81.2.69.142"},

		// ASN "Not routed" edge case tests (ASN=0)
		// Test data from iptoasn.com where some IP ranges have no assigned ASN.
		{"geoip/asn/number", "0", asnDBPath, "10.0.0.1"},
		{"geoip/asn/org", "Not routed", asnDBPath, "10.0.0.1"},
	}

	for _, tc := range tests {
		t.Run(fmt.Sprintf("%s/%s", tc.label, "direct"), func(t *testing.T) {
			geoIP, err := newGeoIP(tc.dbPath, false)
			if err != nil {
				t.Fatalf("unable to create geoIP plugin: %v", err)
			}
			cleanupReader(t, geoIP)
			state := request.Request{
				Req: new(dns.Msg),
				W:   &test.ResponseWriter{RemoteIP: tc.remoteIP},
			}
			testMetadata(t, state, geoIP, tc.label, tc.expectedValue)
		})

		t.Run(fmt.Sprintf("%s/%s", tc.label, "subnet"), func(t *testing.T) {
			geoIP, err := newGeoIP(tc.dbPath, true)
			if err != nil {
				t.Fatalf("unable to create geoIP plugin: %v", err)
			}
			cleanupReader(t, geoIP)
			state := request.Request{
				Req: new(dns.Msg),
				W:   &test.ResponseWriter{RemoteIP: "127.0.0.1"},
			}
			state.Req.SetEdns0(4096, false)
			if o := state.Req.IsEdns0(); o != nil {
				addr := net.ParseIP(tc.remoteIP)
				o.Option = append(o.Option, (&dns.EDNS0_SUBNET{
					SourceNetmask: 32,
					Address:       addr,
				}))
			}
			testMetadata(t, state, geoIP, tc.label, tc.expectedValue)
		})
	}
}

func TestMetadataUnknownIP(t *testing.T) {
	// Test that looking up an IP not explicitly in the database doesn't crash.
	// With IncludeReservedNetworks enabled in the test fixture, the geoip2 library
	// returns zero-initialized data rather than an error, so metadata is set with
	// zero values (ASN="0", org="").
	unknownIPAddr := "203.0.113.1" // TEST-NET-3, not explicitly in our fixture.

	asnDBPath := createASNDB(t)
	geoIP, err := newGeoIP(asnDBPath, false)
	if err != nil {
		t.Fatalf("unable to create geoIP plugin: %v", err)
	}
	cleanupReader(t, geoIP)

	state := request.Request{
		Req: new(dns.Msg),
		W:   &test.ResponseWriter{RemoteIP: unknownIPAddr},
	}

	ctx := metadata.ContextWithMetadata(context.Background())
	geoIP.Metadata(ctx, state)

	// For IPs not in the database, geoip2 returns zero values rather than errors.
	// Metadata is set with these zero values.
	fn := metadata.ValueFunc(ctx, "geoip/asn/number")
	if fn == nil {
		t.Errorf("expected metadata to be set for unknown IP")
		return
	}
	if fn() != "0" {
		t.Errorf("expected geoip/asn/number to be \"0\" for unknown IP, got %q", fn())
	}

	fn = metadata.ValueFunc(ctx, "geoip/asn/org")
	if fn == nil {
		t.Errorf("expected metadata to be set for unknown IP")
		return
	}
	if fn() != "" {
		t.Errorf("expected geoip/asn/org to be empty for unknown IP, got %q", fn())
	}
}

func testMetadata(t *testing.T, state request.Request, geoIP *GeoIP, label, expectedValue string) {
	t.Helper()
	ctx := metadata.ContextWithMetadata(context.Background())
	rCtx := geoIP.Metadata(ctx, state)
	if fmt.Sprintf("%p", ctx) != fmt.Sprintf("%p", rCtx) {
		t.Errorf("returned context is expected to be the same one passed in the Metadata function")
	}

	fn := metadata.ValueFunc(ctx, label)
	if fn == nil {
		t.Errorf("label %q not set in metadata plugin context", label)
		return
	}
	value := fn()
	if value != expectedValue {
		t.Errorf("expected value for label %q should be %q, got %q instead",
			label, expectedValue, value)
	}
}

// TestMetadataSubnetIPv4 checks that an IPv4 address received through EDNS0
// Client Subnet is looked up as native IPv4. The fixtures only hold a record
// for the ECS address, so the test also fails if the resolver's IP is used.
func TestMetadataSubnetIPv4(t *testing.T) {
	tests := []struct {
		name   string
		dbPath string
	}{
		{"IPv4-only database", createSingleRecordASNDB(t, mmdbwriter.Options{IPVersion: 4})},
		{"IPv6 database without IPv4 aliasing", createSingleRecordASNDB(t, mmdbwriter.Options{IPVersion: 6, DisableIPv4Aliasing: true})},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			geoIP, err := newGeoIP(tc.dbPath, true)
			if err != nil {
				t.Fatalf("unable to create geoIP plugin: %v", err)
			}
			cleanupReader(t, geoIP)

			state := subnetRequest(t, "127.0.0.1", "81.2.69.142")
			testMetadata(t, state, geoIP, "geoip/asn/number", "12345")
			testMetadata(t, state, geoIP, "geoip/asn/org", "Test ASN Organization")
		})
	}
}

// subnetRequest round-trips the message so ECS addresses have their wire-decoded
// representation, including IPv4-mapped addresses for IPv4 subnets.
func subnetRequest(t *testing.T, remote, subnet string) request.Request {
	t.Helper()
	msg := new(dns.Msg)
	msg.SetEdns0(4096, false)
	if subnet != "" {
		addr := net.ParseIP(subnet)
		ecs := &dns.EDNS0_SUBNET{Code: dns.EDNS0SUBNET, Family: 2, SourceNetmask: 128, Address: addr}
		if ip := addr.To4(); ip != nil {
			ecs.Family, ecs.SourceNetmask, ecs.Address = 1, 32, ip
		}
		opt := msg.IsEdns0()
		opt.Option = append(opt.Option, ecs)
	}
	buf, err := msg.Pack()
	if err != nil {
		t.Fatal(err)
	}
	req := new(dns.Msg)
	if err := req.Unpack(buf); err != nil {
		t.Fatal(err)
	}
	return request.Request{Req: req, W: &test.ResponseWriter{RemoteIP: remote}}
}

func TestMetadataSubnetSelection(t *testing.T) {
	const ipv4 = "81.2.69.142"
	const ipv6 = "2001:db8::1"
	opts := mmdbwriter.Options{DatabaseType: "GeoLite2-ASN", IPVersion: 6, IncludeReservedNetworks: true}
	path := writeMMDB(t, opts, map[string]mmdbtype.Map{
		ipv4 + "/32": asnRecord(),
		ipv6 + "/128": {
			"autonomous_system_number":       mmdbtype.Uint64(67890),
			"autonomous_system_organization": mmdbtype.String("Test IPv6 Organization"),
		},
	})
	for _, tc := range []struct {
		name                    string
		enabled                 bool
		remote, subnet, wantASN string
	}{
		{"direct IPv6", false, ipv6, "", "67890"},
		{"disabled ignores ECS", false, ipv4, ipv6, "12345"},
		{"enabled without ECS uses source", true, ipv6, "", "67890"},
		{"enabled uses IPv6 ECS", true, ipv4, ipv6, "67890"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, err := newGeoIP(path, tc.enabled)
			if err != nil {
				t.Fatal(err)
			}
			cleanupReader(t, g)
			state := subnetRequest(t, tc.remote, tc.subnet)
			testMetadata(t, state, g, "geoip/asn/number", tc.wantASN)
		})
	}
}

func TestMetadataPartialCity(t *testing.T) {
	path := writeMMDB(t, mmdbwriter.Options{DatabaseType: "DBIP-City-Lite"}, map[string]mmdbtype.Map{
		fixtureCIDR: {"country": mmdbtype.Map{"iso_code": mmdbtype.String("GB")}},
	})
	g, err := newGeoIP(path, false)
	if err != nil {
		t.Fatal(err)
	}
	cleanupReader(t, g)
	state := request.Request{Req: new(dns.Msg), W: &test.ResponseWriter{RemoteIP: "81.2.69.142"}}
	testMetadata(t, state, g, "geoip/country/code", "GB")
	testMetadata(t, state, g, "geoip/country/is_in_european_union", "false")
	for _, label := range []string{"city/name", "country/name", "continent/name", "continent/code", "latitude", "longitude", "timezone", "postalcode", "subdivisions/code"} {
		testMetadata(t, state, g, "geoip/"+label, "")
	}
}
