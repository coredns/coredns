package geoip

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/coredns/coredns/plugin/metadata"
	"github.com/coredns/coredns/plugin/test"
	"github.com/coredns/coredns/request"

	"github.com/miekg/dns"
)

func TestMetadata(t *testing.T) {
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
		// is_in_european_union is set to true only to work around bool zero value, and test is really being set.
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

	geoIP, err := newGeoIP(asnDBPath, false)
	if err != nil {
		t.Fatalf("unable to create geoIP plugin: %v", err)
	}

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

func TestMetadataSubnetIPv4OnlyDatabase(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "ipv4-only-asn.mmdb")
	if err := os.WriteFile(dbPath, ipv4OnlyASNDB(), 0o600); err != nil {
		t.Fatal(err)
	}
	geoIP, err := newGeoIP(dbPath, true)
	if err != nil {
		t.Fatalf("unable to create geoIP plugin: %v", err)
	}

	state := request.Request{
		Req: new(dns.Msg),
		W:   &test.ResponseWriter{RemoteIP: "127.0.0.1"},
	}
	state.Req.SetEdns0(4096, false)
	// Pack and unpack, so the option looks like one received from a client:
	// an IPv4 subnet then carries its address in the 16 byte IPv4-mapped form.
	o := state.Req.IsEdns0()
	o.Option = append(o.Option, &dns.EDNS0_SUBNET{Code: dns.EDNS0SUBNET, Family: 1, SourceNetmask: 32, Address: net.ParseIP("81.2.69.142").To4()})
	buf, err := state.Req.Pack()
	if err != nil {
		t.Fatal(err)
	}
	state.Req = new(dns.Msg)
	if err := state.Req.Unpack(buf); err != nil {
		t.Fatal(err)
	}

	testMetadata(t, state, geoIP, "geoip/asn/number", "12345")
}

// ipv4OnlyASNDB returns a minimal ASN database with ip_version 4, mapping every
// IPv4 address to AS12345.
func ipv4OnlyASNDB() []byte {
	str := func(s string) []byte { return append([]byte{0x40 | byte(len(s))}, s...) }

	const nodeCount = 1
	// A single node, both records point to the data at offset 0 of the data section.
	ptr := byte(nodeCount + 16)
	db := make([]byte, 0, 256)
	db = append(db, 0, 0, ptr, 0, 0, ptr)
	db = append(db, make([]byte, 16)...) // data section separator

	db = append(db, 0xE1) // map, 1 entry
	db = append(db, str("autonomous_system_number")...)
	db = append(db, 0xC2, 0x30, 0x39) // uint32 12345

	db = append(db, "\xAB\xCD\xEFMaxMind.com"...)
	db = append(db, 0xE6) // map, 6 entries
	db = append(db, str("binary_format_major_version")...)
	db = append(db, 0xA1, 2) // uint16 2
	db = append(db, str("database_type")...)
	db = append(db, str("GeoLite2-ASN")...)
	db = append(db, str("ip_version")...)
	db = append(db, 0xA1, 4) // uint16 4
	db = append(db, str("languages")...)
	db = append(db, 0x00, 0x04) // empty array
	db = append(db, str("node_count")...)
	db = append(db, 0xC1, nodeCount) // uint32
	db = append(db, str("record_size")...)
	db = append(db, 0xA1, 24) // uint16 24
	return db
}
