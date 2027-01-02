package rewrite

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/coredns/coredns/plugin"
	"github.com/coredns/coredns/plugin/pkg/dnstest"
	"github.com/coredns/coredns/plugin/test"
	"github.com/coredns/coredns/request"

	"github.com/miekg/dns"
)

type MockedUpstream struct{}

func (u *MockedUpstream) Lookup(_ctx context.Context, state request.Request, _name string, _typ uint16) (*dns.Msg, error) {
	m := new(dns.Msg)
	m.SetReply(state.Req)
	m.Authoritative = true
	switch state.Req.Question[0].Name {
	case "xyz.example.com.":
		switch state.Req.Question[0].Qtype {
		case dns.TypeA:
			m.Answer = []dns.RR{
				test.A("xyz.example.com.  3600  IN  A 3.4.5.6"),
			}
		case dns.TypeAAAA:
			m.Answer = []dns.RR{
				test.AAAA("xyz.example.com.  3600  IN  AAAA 3a01:7e00::f03c:91ff:fe79:234c"),
			}
		}
		return m, nil
	case "bard.google.com.cdn.cloudflare.net.":
		m.Answer = []dns.RR{
			test.A("bard.google.com.cdn.cloudflare.net.  1800  IN  A  9.7.2.1"),
		}
		return m, nil
	case "www.hosting.xyz.":
		m.Answer = []dns.RR{
			test.A("www.hosting.xyz.  500  IN  A  20.30.40.50"),
		}
		return m, nil
	case "abcd.zzzz.www.pqrst.":
		m.Answer = []dns.RR{
			test.A("abcd.zzzz.www.pqrst.   120  IN  A   101.20.5.1"),
			test.A("abcd.zzzz.www.pqrst.   120  IN  A   101.20.5.2"),
		}
		return m, nil
	case "orders.webapp.eu.org.":
		m.Answer = []dns.RR{
			test.A("orders.webapp.eu.org.   120  IN  A   20.0.0.9"),
		}
		return m, nil
	case "music.truncated.spotify.com.":
		m.Answer = []dns.RR{
			test.A("music.truncated.spotify.com.   120  IN  A   10.1.0.9"),
		}
		m.Truncated = true
		return m, nil
	case "intermediate-2.staging.":
		m.Answer = []dns.RR{
			test.CNAME("intermediate-2.staging.   200  IN  CNAME  final.staging.net."),
			test.A("final.staging.net.  120  IN  A  5.6.7.8"),
		}
		return m, nil
	}
	return &dns.Msg{}, nil
}

func TestCNameTargetRewrite(t *testing.T) {
	ruleset := []struct {
		args         []string
		expectedType reflect.Type
	}{
		{[]string{"continue", "cname", "exact", "def.example.com", "xyz.example.com"}, reflect.TypeFor[*cnameTargetRule]()},
		{[]string{"continue", "cname", "prefix", "Chat.OpenAI.com", "bard.google.com"}, reflect.TypeFor[*cnameTargetRule]()},
		{[]string{"continue", "cname", "suffix", "UVW.", "xyz."}, reflect.TypeFor[*cnameTargetRule]()},
		{[]string{"continue", "cname", "substring", "EFGH", "zzzz.www"}, reflect.TypeFor[*cnameTargetRule]()},
		{[]string{"continue", "cname", "regex", `(.*)\.web\.(.*)\.site\.`, `{1}.webapp.{2}.org.`}, reflect.TypeFor[*cnameTargetRule]()},
		{[]string{"continue", "cname", "exact", "music.truncated.spotify.com.", "music.truncated.spotify.com."}, reflect.TypeFor[*cnameTargetRule]()},
		{[]string{"continue", "cname", "suffix", "prod.", "staging."}, reflect.TypeFor[*cnameTargetRule]()},
	}
	rules := make([]Rule, 0, len(ruleset))
	for i, r := range ruleset {
		rule, err := newRule(r.args...)
		if err != nil {
			t.Fatalf("Rule %d: FAIL, %s: %s", i, r.args, err)
		}
		if reflect.TypeOf(rule) != r.expectedType {
			t.Fatalf("Rule %d: FAIL, %s: rule type mismatch, expected %q, but got %q", i, r.args, r.expectedType, rule)
		}
		cnameTargetRule := rule.(*cnameTargetRule)
		cnameTargetRule.Upstream = &MockedUpstream{}
		rules = append(rules, rule)
	}
	doTestCNameTargetTests(t, rules)
}

func doTestCNameTargetTests(t *testing.T, rules []Rule) {
	t.Helper()
	tests := []struct {
		from              string
		fromType          uint16
		answer            []dns.RR
		expectedAnswer    []dns.RR
		expectedTruncated bool
	}{
		{"abc.example.com", dns.TypeA,
			[]dns.RR{
				test.CNAME("abc.example.com.  5   IN  CNAME  def.example.com."),
				test.A("def.example.com.   5  IN  A   1.2.3.4"),
			},
			[]dns.RR{
				test.CNAME("abc.example.com.  5   IN  CNAME  xyz.example.com."),
				test.A("xyz.example.com.  3600  IN  A  3.4.5.6"),
			},
			false,
		},
		{"abc.example.com", dns.TypeAAAA,
			[]dns.RR{
				test.CNAME("abc.example.com.  5   IN  CNAME  def.example.com."),
				test.AAAA("def.example.com.   5  IN  AAAA   2a01:7e00::f03c:91ff:fe79:234c"),
			},
			[]dns.RR{
				test.CNAME("abc.example.com.  5   IN  CNAME  xyz.example.com."),
				test.AAAA("xyz.example.com.  3600  IN  AAAA  3a01:7e00::f03c:91ff:fe79:234c"),
			},
			false,
		},
		{"chat.openai.com", dns.TypeA,
			[]dns.RR{
				test.CNAME("chat.openai.com.  20   IN  CNAME  chat.openai.com.cdn.cloudflare.net."),
				test.A("chat.openai.com.cdn.cloudflare.net.   30  IN  A   23.2.1.2"),
				test.A("chat.openai.com.cdn.cloudflare.net.   30  IN  A   24.6.0.8"),
			},
			[]dns.RR{
				test.CNAME("chat.openai.com.  20   IN  CNAME  bard.google.com.cdn.cloudflare.net."),
				test.A("bard.google.com.cdn.cloudflare.net.  1800  IN  A  9.7.2.1"),
			},
			false,
		},
		{"coredns.io", dns.TypeA,
			[]dns.RR{
				test.CNAME("coredns.io.  100   IN  CNAME  www.hosting.uvw."),
				test.A("www.hosting.uvw.   200  IN  A   7.2.3.4"),
			},
			[]dns.RR{
				test.CNAME("coredns.io.  100   IN  CNAME  www.hosting.xyz."),
				test.A("www.hosting.xyz.  500  IN  A  20.30.40.50"),
			},
			false,
		},
		{"core.dns.rocks", dns.TypeA,
			[]dns.RR{
				test.CNAME("core.dns.rocks.  200   IN  CNAME  abcd.efgh.pqrst."),
				test.A("abcd.efgh.pqrst.   100  IN  A   200.30.45.67"),
			},
			[]dns.RR{
				test.CNAME("core.dns.rocks.  200   IN  CNAME  abcd.zzzz.www.pqrst."),
				test.A("abcd.zzzz.www.pqrst.   120  IN  A   101.20.5.1"),
				test.A("abcd.zzzz.www.pqrst.   120  IN  A   101.20.5.2"),
			},
			false,
		},
		{"order.service.eu", dns.TypeA,
			[]dns.RR{
				test.CNAME("order.service.eu.  200   IN  CNAME  orders.web.eu.site."),
				test.A("orders.web.eu.site.   50  IN  A   10.10.15.1"),
			},
			[]dns.RR{
				test.CNAME("order.service.eu.  200   IN  CNAME  orders.webapp.eu.org."),
				test.A("orders.webapp.eu.org.   120  IN  A   20.0.0.9"),
			},
			false,
		},
		{"music.spotify.com", dns.TypeA,
			[]dns.RR{
				test.CNAME("music.spotify.com.  200   IN  CNAME  music.truncated.spotify.com."),
			},
			[]dns.RR{
				test.CNAME("music.spotify.com.  200   IN  CNAME  music.truncated.spotify.com."),
				test.A("music.truncated.spotify.com.   120  IN  A   10.1.0.9"),
			},
			true,
		},
		{"cname-chain.org.", dns.TypeA,
			[]dns.RR{
				test.CNAME("cname-chain.org.   200  IN  CNAME  intermediate-1.com"),
				test.CNAME("intermediate-1.com   200  IN  CNAME  intermediate-2.prod."),
				test.CNAME("intermediate-2.prod.   200  IN  CNAME  final.prod.net."),
				test.A("final.prod.net.  120  IN  A  1.2.3.4"),
			},
			[]dns.RR{
				test.CNAME("cname-chain.org.  200   IN  CNAME  intermediate-1.com"),
				test.CNAME("intermediate-1.com   200  IN  CNAME  intermediate-2.staging."),
				test.CNAME("intermediate-2.staging.   200  IN  CNAME  final.staging.net."),
				test.A("final.staging.net.  120  IN  A  5.6.7.8"),
			},
			false,
		},
	}
	ctx := context.TODO()
	for i, tc := range tests {
		m := new(dns.Msg)
		m.SetQuestion(tc.from, tc.fromType)
		m.Question[0].Qclass = dns.ClassINET
		m.Answer = tc.answer
		rw := Rewrite{
			Next:  plugin.HandlerFunc(msgPrinter),
			Rules: rules,
		}
		rec := dnstest.NewRecorder(&test.ResponseWriter{})
		rw.ServeDNS(ctx, rec, m)
		resp := rec.Msg
		if len(resp.Answer) == 0 {
			t.Errorf("Test %d: FAIL %s (%d) Expected valid response but received %q", i, tc.from, tc.fromType, resp)
			continue
		}
		if !reflect.DeepEqual(resp.Answer, tc.expectedAnswer) {
			t.Errorf("Test %d: FAIL %s (%d) Actual are expected answer does not match, actual: %v, expected: %v",
				i, tc.from, tc.fromType, resp.Answer, tc.expectedAnswer)
			continue
		}
		if resp.Truncated != tc.expectedTruncated {
			t.Errorf("Test %d: FAIL %s (%d) Actual and expected truncated flag do not match, actual: %v, expected: %v",
				i, tc.from, tc.fromType, resp.Truncated, tc.expectedTruncated)
		}
	}
}

// nilUpstream returns a nil message to simulate an upstream failure path.
type nilUpstream struct{}

func (f *nilUpstream) Lookup(_ctx context.Context, _state request.Request, _name string, _typ uint16) (*dns.Msg, error) {
	return nil, nil
}

// errUpstream returns a nil message with an error to simulate an upstream failure path.
type errUpstream struct{}

func (f *errUpstream) Lookup(_ctx context.Context, _state request.Request, _name string, _typ uint16) (*dns.Msg, error) {
	return nil, errors.New("upstream failure")
}

func TestCNAMETargetRewrite_upstreamFailurePaths(t *testing.T) {
	cases := []struct {
		name     string
		upstream UpstreamInt
	}{
		{name: "nil message, no error", upstream: &nilUpstream{}},
		{name: "nil message, with error", upstream: &errUpstream{}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rule := cnameTargetRule{
				rewriteType:     ExactMatch,
				paramFromTarget: "bad.target.",
				paramToTarget:   "good.target.",
				nextAction:      Stop,
				Upstream:        tc.upstream,
			}

			req := new(dns.Msg)
			req.SetQuestion("bad.test.", dns.TypeA)
			state := request.Request{Req: req}

			rrState := &cnameTargetRuleWithReqState{rule: &rule, state: state, ctx: context.Background()}

			res := new(dns.Msg)
			res.SetReply(req)
			res.Answer = []dns.RR{&dns.CNAME{Hdr: dns.RR_Header{Name: "bad.test.", Rrtype: dns.TypeCNAME, Class: dns.ClassINET, Ttl: 60}, Target: "bad.target."}}

			rr := &dns.CNAME{Hdr: dns.RR_Header{Name: "bad.test.", Rrtype: dns.TypeCNAME, Class: dns.ClassINET, Ttl: 60}, Target: "bad.target."}

			rrState.RewriteResponse(res, rr)

			finalTarget := res.Answer[0].(*dns.CNAME).Target
			if finalTarget != "bad.target." {
				t.Errorf("Expected answer to be %q, but got %q", "bad.target.", finalTarget)
			}
		})
	}
}

// BenchmarkCNAMETargetRuleRewrite isolates cnameTargetRule.Rewrite - the call
// that used to copy the whole shared rule struct by value into
// cnameTargetRuleWithReqState on every matching request. It deliberately
// excludes RewriteResponse/the upstream lookup, whose own allocations would
// dwarf the struct copy and hide the difference this benchmark exists to show.
func BenchmarkCNAMETargetRuleRewrite(b *testing.B) {
	rule, err := newCNAMERule("stop", "exact", "def.example.com", "xyz.example.com")
	if err != nil {
		b.Fatal(err)
	}
	rule.(*cnameTargetRule).Upstream = &MockedUpstream{}

	ctx := b.Context()
	m := new(dns.Msg)
	m.SetQuestion("abc.example.com.", dns.TypeA)
	state := request.Request{Req: m}

	b.ReportAllocs()
	for b.Loop() {
		rules, _ := rule.Rewrite(ctx, state)
		rulesSink = rules
	}
}

func TestCNAMETargetRewriteCase(t *testing.T) {
	tests := []struct {
		args   []string
		target string
		want   string
	}{
		// A target with upper case letters.
		{[]string{"exact", "def.example.com", "xyz.example.com"}, "DEF.Example.com.", "xyz.example.com."},
		{[]string{"prefix", "chat.openai.com", "bard.google.com"}, "Chat.OpenAI.com.cdn.cloudflare.net.", "bard.google.com.cdn.cloudflare.net."},
		{[]string{"suffix", "uvw.", "xyz."}, "www.hosting.UVW.", "www.hosting.xyz."},
		{[]string{"substring", "efgh", "zzzz.www"}, "abcd.EFGH.pqrst.", "abcd.zzzz.www.pqrst."},
		{[]string{"regex", `(.*)\.web\.(.*)\.site\.`, `{1}.webapp.{2}.org.`}, "Orders.Web.EU.Site.", "orders.webapp.eu.org."},
		// A rule with upper case letters.
		{[]string{"exact", "DEF.Example.com", "XYZ.example.com"}, "def.example.com.", "xyz.example.com."},
		{[]string{"regex", `(.*)\.WEB\.(.*)\.site\.`, `{1}.webapp.{2}.org.`}, "orders.web.eu.site.", "orders.webapp.eu.org."},
		// A regular expression keeps the meaning of its upper case escapes and group names.
		{[]string{"regex", `^(\D+)\.web\.eu\.site\.$`, `{1}.webapp.eu.org.`}, "orders.web.eu.site.", "orders.webapp.eu.org."},
		{[]string{"regex", `^(\D+)\.web\.eu\.site\.$`, `{1}.webapp.eu.org.`}, "123.web.eu.site.", "123.web.eu.site."},
		{[]string{"regex", `^(?P<app>.*)\.web\.eu\.site\.$`, `{1}.webapp.eu.org.`}, "orders.web.eu.site.", "orders.webapp.eu.org."},
	}
	for i, tc := range tests {
		rule, err := newCNAMERule("stop", tc.args...)
		if err != nil {
			t.Errorf("Test %d: cname %v: %v", i, tc.args, err)
			continue
		}
		rule.(*cnameTargetRule).Upstream = &MockedUpstream{}

		m := new(dns.Msg)
		m.SetQuestion("app.example.org.", dns.TypeA)
		m.Answer = []dns.RR{test.CNAME("app.example.org.  5  IN  CNAME  " + tc.target)}
		rw := Rewrite{Next: plugin.HandlerFunc(msgPrinter), Rules: []Rule{rule}}
		rec := dnstest.NewRecorder(&test.ResponseWriter{})
		rw.ServeDNS(context.TODO(), rec, m)

		if len(rec.Msg.Answer) == 0 {
			t.Errorf("Test %d: cname %v: no answer for target %q", i, tc.args, tc.target)
			continue
		}
		cname, ok := rec.Msg.Answer[0].(*dns.CNAME)
		if !ok {
			t.Errorf("Test %d: cname %v: first answer is %T, want a CNAME", i, tc.args, rec.Msg.Answer[0])
			continue
		}
		if cname.Target != tc.want {
			t.Errorf("Test %d: cname %v: target %q became %q, want %q", i, tc.args, tc.target, cname.Target, tc.want)
		}
	}
}

func TestNewCNAMERuleLargeRegex(t *testing.T) {
	largeRegex := strings.Repeat("a", maxRegexpLen+1)
	_, err := newCNAMERule("stop", "regex", largeRegex, "replacement")
	if err == nil {
		t.Fatal("Expected error for large regex, got nil")
	}
	if !strings.Contains(err.Error(), "too long") {
		t.Errorf("Expected 'too long' error, got: %v", err)
	}
}

func TestNewCNAMERuleNormalization(t *testing.T) {
	rule, err := newCNAMERule("stop", "exact", "newyork.foo.com", "vpce-123.amazonaws.com")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	cnameRule, ok := rule.(*cnameTargetRule)
	if !ok {
		t.Fatalf("expected *cnameTargetRule, got %T", rule)
	}
	if cnameRule.paramFromTarget != "newyork.foo.com." {
		t.Errorf("expected fromTarget to be normalized to 'newyork.foo.com.', got %q", cnameRule.paramFromTarget)
	}
	if cnameRule.paramToTarget != "vpce-123.amazonaws.com." {
		t.Errorf("expected toTarget to be normalized to 'vpce-123.amazonaws.com.', got %q", cnameRule.paramToTarget)
	}
}

type cnameLoopBackend struct{}

func (cnameLoopBackend) Name() string { return "cname-loop" }

func (cnameLoopBackend) ServeDNS(_ context.Context, w dns.ResponseWriter, r *dns.Msg) (int, error) {
	m := new(dns.Msg)
	m.SetReply(r)
	m.Authoritative = true

	switch r.Question[0].Name {
	case "victim.poc.internal.", "target.poc.internal.":
		m.Answer = []dns.RR{
			test.CNAME(r.Question[0].Name + " 500 IN CNAME loop.poc.internal."),
			test.A("loop.poc.internal. 500 IN A 192.0.2.1"),
		}
	}

	w.WriteMsg(m)
	return dns.RcodeSuccess, nil
}

type reentrantCNAMEUpstream struct {
	top      plugin.Handler
	calls    int
	maxCalls int
	exceeded bool
}

func (u *reentrantCNAMEUpstream) Lookup(ctx context.Context, state request.Request, name string, typ uint16) (*dns.Msg, error) {
	u.calls++
	if u.calls > u.maxCalls {
		u.exceeded = true
		return nil, errors.New("test recursion limit exceeded")
	}

	req := state.NewWithQuestion(name, typ)
	rec := dnstest.NewRecorder(state.W)
	_, err := u.top.ServeDNS(ctx, rec, req.Req)
	return rec.Msg, err
}

func TestCNAMETargetRewriteLoop(t *testing.T) {
	rule, err := newCNAMERule(Stop, ExactMatch, "loop.poc.internal.", "target.poc.internal.")
	if err != nil {
		t.Fatalf("newCNAMERule failed: %v", err)
	}

	rw := &Rewrite{
		Next:  cnameLoopBackend{},
		Rules: []Rule{rule},
	}
	const maxExpectedLookups = 9
	upstream := &reentrantCNAMEUpstream{top: rw, maxCalls: maxExpectedLookups + 1}
	rule.(*cnameTargetRule).Upstream = upstream

	req := new(dns.Msg)
	req.SetQuestion("victim.poc.internal.", dns.TypeA)
	rec := dnstest.NewRecorder(&test.ResponseWriter{})
	if _, err := rw.ServeDNS(context.Background(), rec, req); err != nil {
		t.Fatalf("ServeDNS returned error: %v", err)
	}

	if upstream.exceeded {
		t.Fatalf("rewrite cname recursion exceeded %d internal lookups", upstream.maxCalls)
	}
	if upstream.calls > maxExpectedLookups {
		t.Fatalf("rewrite cname recursion was not bounded: got %d internal lookups", upstream.calls)
	}
}
