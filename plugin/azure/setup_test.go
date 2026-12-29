package azure

import (
	"maps"
	"testing"

	"github.com/coredns/caddy"
)

func TestSetup(t *testing.T) {
	tests := []struct {
		body            string
		expectedError   bool
		expectedPrivate map[string]bool
	}{
		{`azure`, false, nil},
		{`azure :`, true, nil},
		{`azure resource_set:zone`, false, nil},
		{`azure resource_set:zone {
    tenant
}`, true, nil},
		{`azure resource_set:zone {
    tenant abc
}`, false, nil},
		{`azure resource_set:zone {
    client
}`, true, nil},
		{`azure resource_set:zone {
    client abc
}`, false, nil},
		{`azure resource_set:zone {
    subscription
}`, true, nil},
		{`azure resource_set:zone {
    subscription abc
}`, false, nil},
		{`azure resource_set:zone {
    foo
}`, true, nil},
		{`azure resource_set:zone {
    refresh 3m
}`, false, nil},
		{`azure resource_set:zone {
    refresh 30
}`, false, nil},
		{`azure resource_set:zone {
    refresh
}`, true, nil},
		{`azure resource_set:zone {
    refresh abc
}`, true, nil},
		{`azure resource_set:zone {
    refresh 0
}`, true, nil},
		{`azure resource_set:zone {
    refresh -5m
}`, true, nil},
		{`azure resource_set:zone {
    tenant tenant_id
    client client_id
    secret client_secret
    subscription subscription_id
    access public
}`, false, nil},
		{`azure resource_set:zone {
    fallthrough
}`, false, nil},
		{`azure resource_set:zone {
		environment AZUREPUBLICCLOUD
	}`, false, nil},
		{`azure resource_set:zone resource_set:zone {
			fallthrough
		}`, true, nil},
		{`azure rg:example.org {
            subscription one
        }
        azure rg:example.org {
            subscription one
        }`, true, nil},
		{`azure rg:example.org {
            subscription one
        }
        azure rg:example.org {
            subscription two
        }`, false, nil},
		{`azure rg:example.org rg:Example.ORG {
        }`, true, nil},
		{`azure rg:example.org rg:example.org. {
        }`, true, nil},
		{`azure rg:example.org {
            subscription one
        }
        azure rg:Example.ORG. {
            subscription one
        }`, true, nil},
		{`azure rg1:example.org rg2:Example.ORG {
        }`, false, map[string]bool{"rg1:example.org": false, "rg2:Example.ORG": false}},
		{`azure a:bc.example ab:c.example`, false, nil},
		{`azure resource_set:zone,zone2 {
			access private
		}`, false, nil},
		{`azure resource-set:zone {
			access public
		}`, false, nil},
		{`azure resource-set:zone {
			access foo
		}`, true, nil},
		{`azure rg:zone1 rg:zone2 {
			access private
		}`, false, map[string]bool{"rg:zone1": true, "rg:zone2": true}},
		{`azure rg:zone1 {
			access private
		}
		azure rg:zone2 {
		}`, false, map[string]bool{"rg:zone1": true, "rg:zone2": false}},
		{`azure rg:zone1 rg:zone2 {
		}`, false, map[string]bool{"rg:zone1": false, "rg:zone2": false}},
	}

	for i, test := range tests {
		c := caddy.NewTestController("dns", test.body)
		groups, _, _, err := parse(c)
		if (err == nil) == test.expectedError {
			t.Fatalf("Unexpected errors: %v in test: %d\n\t%s", err, i, test.body)
		}
		if test.expectedPrivate == nil {
			continue
		}
		got := map[string]bool{}
		for _, group := range groups {
			for _, key := range group.keys {
				got[key.group+":"+key.name] = group.private
			}
		}
		if !maps.Equal(got, test.expectedPrivate) {
			t.Fatalf("Test %d: private zones = %v, want %v", i, got, test.expectedPrivate)
		}
	}
}
