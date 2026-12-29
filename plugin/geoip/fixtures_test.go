package geoip

import (
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/maxmind/mmdbwriter"
	"github.com/maxmind/mmdbwriter/mmdbtype"
)

const fixtureCIDR = "81.2.69.142/32"

func writeMMDB(tb testing.TB, opts mmdbwriter.Options, records map[string]mmdbtype.Map) string {
	tb.Helper()
	writer, err := mmdbwriter.New(opts)
	if err != nil {
		tb.Fatal(err)
	}
	for cidr, record := range records {
		_, network, err := net.ParseCIDR(cidr)
		if err != nil {
			tb.Fatal(err)
		}
		if err := writer.Insert(network, record); err != nil {
			tb.Fatalf("inserting %s into %s: %v", cidr, opts.DatabaseType, err)
		}
	}

	path := filepath.Join(tb.TempDir(), opts.DatabaseType+".mmdb")
	file, err := os.Create(path)
	if err != nil {
		tb.Fatal(err)
	}
	_, writeErr := writer.WriteTo(file)
	closeErr := file.Close()
	if writeErr != nil {
		tb.Fatalf("writing %s: %v", path, writeErr)
	}
	if closeErr != nil {
		tb.Fatal(closeErr)
	}
	return path
}

func createCityDB(tb testing.TB, dbType string) string {
	tb.Helper()
	record := mmdbtype.Map{
		"city": mmdbtype.Map{
			"geoname_id": mmdbtype.Uint64(2653941),
			"names": mmdbtype.Map{
				"en": mmdbtype.String("Cambridge"),
				"es": mmdbtype.String("Cambridge"),
			},
		},
		"continent": mmdbtype.Map{
			"code":       mmdbtype.String("EU"),
			"geoname_id": mmdbtype.Uint64(6255148),
			"names": mmdbtype.Map{
				"en": mmdbtype.String("Europe"),
				"es": mmdbtype.String("Europa"),
			},
		},
		"country": mmdbtype.Map{
			"iso_code":   mmdbtype.String("GB"),
			"geoname_id": mmdbtype.Uint64(2635167),
			"names": mmdbtype.Map{
				"en": mmdbtype.String("United Kingdom"),
				"es": mmdbtype.String("Reino Unido"),
			},
			// Deliberately use true for GB to distinguish the decoded flag from Go's zero value.
			"is_in_european_union": mmdbtype.Bool(true),
		},
		"location": mmdbtype.Map{
			"accuracy_radius": mmdbtype.Uint16(200),
			"latitude":        mmdbtype.Float64(52.2242),
			"longitude":       mmdbtype.Float64(0.1315),
			"metro_code":      mmdbtype.Uint64(0),
			"time_zone":       mmdbtype.String("Europe/London"),
		},
		"postal": mmdbtype.Map{
			"code": mmdbtype.String("CB4"),
		},
		"registered_country": mmdbtype.Map{
			"iso_code":             mmdbtype.String("GB"),
			"geoname_id":           mmdbtype.Uint64(2635167),
			"names":                mmdbtype.Map{"en": mmdbtype.String("United Kingdom")},
			"is_in_european_union": mmdbtype.Bool(false),
		},
		"subdivisions": mmdbtype.Slice{
			mmdbtype.Map{
				"iso_code":   mmdbtype.String("ENG"),
				"geoname_id": mmdbtype.Uint64(6269131),
				"names":      mmdbtype.Map{"en": mmdbtype.String("England")},
			},
			mmdbtype.Map{
				"iso_code":   mmdbtype.String("CAM"),
				"geoname_id": mmdbtype.Uint64(2653940),
				"names":      mmdbtype.Map{"en": mmdbtype.String("Cambridgeshire")},
			},
		},
	}
	return writeMMDB(tb, mmdbwriter.Options{DatabaseType: dbType}, map[string]mmdbtype.Map{fixtureCIDR: record})
}

func asnRecord() mmdbtype.Map {
	return mmdbtype.Map{
		"autonomous_system_number":       mmdbtype.Uint64(12345),
		"autonomous_system_organization": mmdbtype.String("Test ASN Organization"),
	}
}

func createASNDB(tb testing.TB) string {
	tb.Helper()
	opts := mmdbwriter.Options{DatabaseType: "GeoLite2-ASN", IncludeReservedNetworks: true}
	return writeMMDB(tb, opts, map[string]mmdbtype.Map{
		fixtureCIDR: asnRecord(),
		"10.0.0.0/8": {
			"autonomous_system_number":       mmdbtype.Uint64(0),
			"autonomous_system_organization": mmdbtype.String("Not routed"),
		},
	})
}

func createSingleRecordASNDB(tb testing.TB, opts mmdbwriter.Options) string {
	tb.Helper()
	opts.DatabaseType = "GeoLite2-ASN"
	return writeMMDB(tb, opts, map[string]mmdbtype.Map{fixtureCIDR: asnRecord()})
}

func cleanupReader(tb testing.TB, g *GeoIP) {
	tb.Helper()
	tb.Cleanup(func() {
		if err := g.db.Close(); err != nil {
			tb.Errorf("closing database: %v", err)
		}
	})
}
