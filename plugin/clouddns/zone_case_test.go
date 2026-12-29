package clouddns

import (
	"strings"
	"testing"

	"github.com/coredns/caddy"
)

func TestSetupZoneCase(t *testing.T) {
	for _, tc := range []struct {
		name    string
		core    string
		wantErr string
	}{
		{
			name:    "same zone different case",
			core:    "clouddns example.org.:proj:zone1 Example.ORG.:proj:zone1",
			wantErr: "conflict zone",
		},
		{
			name:    "same zone trailing dot",
			core:    "clouddns example.org:proj:zone1 example.org.:proj:zone1",
			wantErr: "conflict zone",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := caddy.NewTestController("dns", tc.core)
			err := setup(c)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("setup error = %v, want %q", err, tc.wantErr)
			}
		})
	}
}
