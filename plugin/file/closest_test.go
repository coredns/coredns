package file

import (
	"strings"
	"testing"
)

func TestClosestEncloser(t *testing.T) {
	z, err := Parse(strings.NewReader(dbMiekNL), testzone, "stdin", 0)
	if err != nil {
		t.Fatalf("Expect no error when reading zone, got %q", err)
	}

	tests := []struct {
		in, out string
	}{
		{"miek.nl.", "miek.nl."},
		{"www.miek.nl.", "www.miek.nl."},

		{"blaat.miek.nl.", "miek.nl."},
		{"blaat.www.miek.nl.", "www.miek.nl."},
		{"www.blaat.miek.nl.", "miek.nl."},
		{"blaat.a.miek.nl.", "a.miek.nl."},
		{"blaat.z.a.miek.nl.", "a.miek.nl."},
	}

	for _, tc := range tests {
		ce, _ := z.ClosestEncloser(tc.in)
		if ce == nil {
			if z.origin != tc.out {
				t.Errorf("Expected ce to be %s for %s, got %s", tc.out, tc.in, ce.Name())
			}
			continue
		}
		if ce.Name() != tc.out {
			t.Errorf("Expected ce to be %s for %s, got %s", tc.out, tc.in, ce.Name())
		}
	}
}

func TestClosestEncloserEnt(t *testing.T) {
	z, err := Parse(strings.NewReader(dbMiekENTNL), testzone, "stdin", 0)
	if err != nil {
		t.Fatalf("Expect no error when reading zone, got %q", err)
	}

	tests := []struct {
		in, out string
		ent     bool
	}{
		{"x.miek.nl.", "miek.nl.", false},
		{"x.a.b.c.miek.nl.", "a.b.c.miek.nl.", false},

		{"x.b.c.miek.nl.", "b.c.miek.nl.", true},
		{"x.c.miek.nl.", "c.miek.nl.", true},
		{"x.y.c.miek.nl.", "c.miek.nl.", true},
	}

	for _, tc := range tests {
		ce, found := z.ClosestEncloser(tc.in)
		if !found {
			t.Errorf("Expected ce to be %s for %s, got none", tc.out, tc.in)
			continue
		}
		if ce.Name() != tc.out {
			t.Errorf("Expected ce to be %s for %s, got %s", tc.out, tc.in, ce.Name())
		}
		if ce.Empty() != tc.ent {
			t.Errorf("Expected ce %s to be empty: %t, got %t", tc.out, tc.ent, ce.Empty())
		}
	}
}

func TestClosestEncloserConcurrentSetData(t *testing.T) {
	z, err := Parse(strings.NewReader(dbMiekNL), testzone, "stdin", 0)
	if err != nil {
		t.Fatalf("Expect no error when reading zone, got %q", err)
	}

	apex, zoneTree := z.snapshot()
	start := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-start
		for range 10000 {
			z.setData(apex, zoneTree)
		}
	}()

	close(start)
	for range 10000 {
		z.ClosestEncloser("blaat.www.miek.nl.")
	}
	<-done
}
