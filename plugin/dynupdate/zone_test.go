package dynupdate

import (
	"reflect"
	"testing"

	"github.com/miekg/dns"
)

func TestSameRR(t *testing.T) {
	tests := []struct {
		name string
		a, b string
		want bool
	}{
		{"owner case and TTL", "host.example.org. 60 IN A 192.0.2.1", "HOST.example.org. 120 IN A 192.0.2.1", true},
		{"other owner", "host.example.org. 60 IN A 192.0.2.1", "other.example.org. 60 IN A 192.0.2.1", false},
		{"other type", "host.example.org. 60 IN A 192.0.2.1", "host.example.org. 60 IN AAAA 2001:db8::1", false},
		{"other address", "host.example.org. 60 IN A 192.0.2.1", "host.example.org. 60 IN A 192.0.2.2", false},
		{"domain RDATA case", "alias.example.org. 60 IN CNAME host.example.org.", "alias.example.org. 60 IN CNAME HOST.example.org.", true},
		{"text RDATA case", `host.example.org. 60 IN TXT "text"`, `host.example.org. 60 IN TXT "TEXT"`, false},
		{"text parts", `host.example.org. 60 IN TXT "a" "b"`, `host.example.org. 60 IN TXT "ab"`, false},
		{"escaped owner", `a\.b.example.org. 60 IN A 192.0.2.1`, `a.b.example.org. 60 IN A 192.0.2.1`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, class := range []uint16{dns.ClassINET, dns.ClassNONE} {
				a := mustRR(t, tt.a)
				b := withClass(t, mustRR(t, tt.b), class)
				beforeA, beforeB := dns.Copy(a), dns.Copy(b)
				if got := sameRR(a, b); got != tt.want {
					t.Errorf("sameRR(%v, %v) = %t, want %t", a, b, got, tt.want)
				}
				if got := sameRR(b, a); got != tt.want {
					t.Errorf("sameRR(%v, %v) = %t, want %t", b, a, got, tt.want)
				}
				if !reflect.DeepEqual(a, beforeA) || !reflect.DeepEqual(b, beforeB) {
					t.Fatal("comparison mutated an input record")
				}
			}
		})
	}
	rr := mustRR(t, "host.example.org. 60 IN A 192.0.2.1")
	if sameRR(nil, rr) || sameRR(rr, nil) || sameRR(nil, nil) {
		t.Fatal("nil record compared equal")
	}
}

func TestSameRRBareHeader(t *testing.T) {
	rr := mustRR(t, "host.example.org. 60 IN A 192.0.2.1")
	header := *rr.Header()
	for _, class := range []uint16{dns.ClassINET, dns.ClassNONE} {
		header.Class = class
		other := header
		for _, b := range []dns.RR{&other, rr} {
			if sameRR(&header, b) || sameRR(b, &header) {
				t.Fatalf("bare header compared equal to %T with class %d", b, class)
			}
		}
	}
	var missing *dns.RR_Header
	if sameRR(missing, rr) || sameRR(rr, missing) || sameRR(missing, missing) {
		t.Fatal("nil header compared equal")
	}
}
