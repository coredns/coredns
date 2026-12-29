package geoip

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/coredns/caddy"
	"github.com/coredns/coredns/core/dnsserver"

	"github.com/maxmind/mmdbwriter"
)

func TestProbingIP(t *testing.T) {
	if !probingIP.IsValid() {
		t.Fatalf("Invalid probing IP: %q", probingIP)
	}
}

func geoIPDirective(path string) string {
	// Caddyfile quoted strings only escape double quotes.
	return pluginName + ` "` + strings.ReplaceAll(filepath.ToSlash(path), `"`, `\"`) + `"`
}

func TestGeoIPDirective(t *testing.T) {
	path := `test data\city "sample".mmdb`
	c := caddy.NewTestController("dns", geoIPDirective(path))
	if !c.Next() || !c.NextArg() || c.Val() != filepath.ToSlash(path) {
		t.Fatalf("database path did not round-trip: got %q, want %q", c.Val(), filepath.ToSlash(path))
	}
}

func TestSetup(t *testing.T) {
	cityDBPath := createCityDB(t, "DBIP-City-Lite")
	c := caddy.NewTestController("dns", geoIPDirective(cityDBPath))
	plugins := dnsserver.GetConfig(c).Plugin
	if len(plugins) != 0 {
		t.Fatalf("Expected zero plugins after setup, %d found", len(plugins))
	}
	if err := setup(c); err != nil {
		t.Fatalf("Expected no errors, but got: %v", err)
	}
	plugins = dnsserver.GetConfig(c).Plugin
	if len(plugins) != 1 {
		t.Fatalf("Expected one plugin after setup, %d found", len(plugins))
	}
	handler := plugins[0](nil)
	g, ok := handler.(*GeoIP)
	if !ok {
		t.Fatalf("expected *GeoIP handler, got %T", handler)
	}
	cleanupReader(t, g)
}

func TestGeoIPParse(t *testing.T) {
	cityConfig := geoIPDirective(createCityDB(t, "DBIP-City-Lite"))
	asnConfig := geoIPDirective(createASNDB(t))
	unknownConfig := geoIPDirective(createCityDB(t, "UnknownDbType"))
	// ISP databases also provide ASN lookups. Domain databases provide neither supported schema.
	ispConfig := geoIPDirective(writeMMDB(t, mmdbwriter.Options{DatabaseType: "GeoIP2-ISP"}, nil))
	domainConfig := geoIPDirective(writeMMDB(t, mmdbwriter.Options{DatabaseType: "GeoIP2-Domain"}, nil))

	tests := []struct {
		shouldErr      bool
		config         string
		expectedErr    string
		expectedDBType int
	}{
		// Valid - City database
		{false, cityConfig, "", city},
		{false, cityConfig + " { edns-subnet }", "", city},
		// Valid - ASN database
		{false, asnConfig, "", asn},
		{false, asnConfig + " { edns-subnet }", "", asn},
		{false, ispConfig, "", asn},

		// Invalid
		{true, pluginName, "Wrong argument count", 0},
		{true, cityConfig + " {\n\tlanguages en fr es zh-CN\n}\n", "unknown property \"languages\"", 0},
		{true, cityConfig + "\n" + cityConfig, "configuring multiple databases is not supported", 0},
		{true, fmt.Sprintf("%s 1 2 3", pluginName), "Wrong argument count", 0},
		{true, fmt.Sprintf("%s { }", pluginName), "Error during parsing", 0},
		{true, fmt.Sprintf("%s /dbpath { city }", pluginName), "unknown property \"city\"", 0},
		{true, fmt.Sprintf("%s /invalidPath\n", pluginName), "failed to open database file: open /invalidPath:", 0},
		{true, unknownConfig, "reader does not support the \"UnknownDbType\" database type", 0},
		{true, domainConfig, "database does not provide any supported schema (city, asn)", 0},
	}

	for i, test := range tests {
		c := caddy.NewTestController("dns", test.config)
		geoIP, err := geoipParse(c)

		if test.shouldErr && err == nil {
			t.Errorf("Test %d: expected error but found none for input %s", i, test.config)
		}

		if err != nil {
			if !test.shouldErr {
				t.Errorf("Test %d: expected no error but found one for input %s, got: %v", i, test.config, err)
			}

			if !strings.Contains(err.Error(), test.expectedErr) {
				t.Errorf("Test %d: expected error to contain: %v, found error: %v, input: %s", i, test.expectedErr, err, test.config)
			}
			continue
		}

		if geoIP.db.Reader == nil {
			t.Errorf("Test %d: after parsing database reader should be initialized", i)
			continue
		}

		cleanupReader(t, geoIP)

		if geoIP.db.provides&test.expectedDBType == 0 {
			t.Errorf("Test %d: expected db type %d not found, database file provides %d", i, test.expectedDBType, geoIP.db.provides)
		}
	}
}

func TestInvalidDatabaseContents(t *testing.T) {
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"empty", nil},
		{"corrupt", []byte("invalid MMDB data")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "invalid.mmdb")
			if err := os.WriteFile(path, tc.data, 0600); err != nil {
				t.Fatal(err)
			}
			g, err := newGeoIP(path, false)
			if err == nil {
				cleanupReader(t, g)
				t.Fatal("expected invalid database to be rejected")
			}
			if !strings.Contains(err.Error(), "failed to open database file") {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}
