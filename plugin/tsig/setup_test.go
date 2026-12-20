package tsig

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/coredns/caddy"
	"github.com/coredns/coredns/plugin"
	"github.com/coredns/coredns/plugin/test"

	"github.com/miekg/dns"
)

func TestParse(t *testing.T) {
	secrets := map[string]string{
		"name.key.":  "test-key",
		"name2.key.": "test-key-2",
	}
	var secretConfig strings.Builder
	for k, s := range secrets {
		fmt.Fprintf(&secretConfig, "secret %s %s\n", k, s)
	}
	secretsFile, cleanup, err := test.TempFile(".", `key "name.key." {
	secret "test-key";
};
key "name2.key." {
	secret "test-key2";
};`)
	if err != nil {
		t.Fatalf("failed to create temp file: %v", err)
	}
	defer cleanup()

	tests := []struct {
		input              string
		shouldErr          bool
		expectedZones      []string
		expectedQTypes     qTypes
		expectedOpCodes    opCodes
		expectedSecrets    map[string]string
		expectedAllTypes   bool
		expectedAllOpcodes bool
	}{
		{
			input:           "tsig {\n " + secretConfig.String() + "}",
			expectedZones:   []string{"."},
			expectedQTypes:  defaultQTypes,
			expectedOpCodes: defaultOpCodes,
			expectedSecrets: secrets,
		},
		{
			input:           "tsig {\n secrets " + secretsFile + "\n}",
			expectedZones:   []string{"."},
			expectedQTypes:  defaultQTypes,
			expectedOpCodes: defaultOpCodes,
			expectedSecrets: secrets,
		},
		{
			input:           "tsig example.com {\n " + secretConfig.String() + "}",
			expectedZones:   []string{"example.com."},
			expectedQTypes:  defaultQTypes,
			expectedOpCodes: defaultOpCodes,
			expectedSecrets: secrets,
		},
		{
			input:            "tsig {\n " + secretConfig.String() + " require all \n}",
			expectedZones:    []string{"."},
			expectedQTypes:   qTypes{},
			expectedOpCodes:  defaultOpCodes,
			expectedAllTypes: true,
			expectedSecrets:  secrets,
		},
		{
			input:           "tsig {\n " + secretConfig.String() + " require none \n}",
			expectedZones:   []string{"."},
			expectedQTypes:  qTypes{},
			expectedOpCodes: defaultOpCodes,
			expectedSecrets: secrets,
		},
		{
			input:           "tsig {\n " + secretConfig.String() + " \n require A AAAA \n}",
			expectedZones:   []string{"."},
			expectedQTypes:  qTypes{dns.TypeA: {}, dns.TypeAAAA: {}},
			expectedOpCodes: defaultOpCodes,
			expectedSecrets: secrets,
		},
		{
			input:           "tsig {\n " + secretConfig.String() + " \n require_opcode UPDATE NOTIFY \n}",
			expectedZones:   []string{"."},
			expectedQTypes:  defaultQTypes,
			expectedOpCodes: opCodes{dns.OpcodeUpdate: {}, dns.OpcodeNotify: {}},
			expectedSecrets: secrets,
		},
		{
			input:              "tsig {\n " + secretConfig.String() + " \n require_opcode all \n}",
			expectedZones:      []string{"."},
			expectedQTypes:     defaultQTypes,
			expectedOpCodes:    opCodes{},
			expectedAllOpcodes: true,
			expectedSecrets:    secrets,
		},
		{
			input:           "tsig {\n " + secretConfig.String() + " \n require_opcode none \n}",
			expectedZones:   []string{"."},
			expectedQTypes:  defaultQTypes,
			expectedOpCodes: opCodes{},
			expectedSecrets: secrets,
		},
		{
			input:           "tsig {\n " + secretConfig.String() + " \n require AXFR \n require_opcode UPDATE \n}",
			expectedZones:   []string{"."},
			expectedQTypes:  qTypes{dns.TypeAXFR: {}},
			expectedOpCodes: opCodes{dns.OpcodeUpdate: {}},
			expectedSecrets: secrets,
		},
		{
			input:           "tsig {\n " + secretConfig.String() + " \n require axfr Aaaa \n require_opcode update Notify \n}",
			expectedZones:   []string{"."},
			expectedQTypes:  qTypes{dns.TypeAXFR: {}, dns.TypeAAAA: {}},
			expectedOpCodes: opCodes{dns.OpcodeUpdate: {}, dns.OpcodeNotify: {}},
			expectedSecrets: secrets,
		},
		{
			input:           "tsig {\n " + secretConfig.String() + " \n require None Reserved \n}",
			expectedZones:   []string{"."},
			expectedQTypes:  qTypes{dns.TypeNone: {}, dns.TypeReserved: {}},
			expectedOpCodes: defaultOpCodes,
			expectedSecrets: secrets,
		},
		{
			input:           "tsig {\n " + secretConfig.String() + " \n require all \n require A \n}",
			expectedZones:   []string{"."},
			expectedQTypes:  qTypes{dns.TypeA: {}},
			expectedOpCodes: defaultOpCodes,
			expectedSecrets: secrets,
		},
		{
			input:           "tsig {\n " + secretConfig.String() + " \n require all \n require none \n}",
			expectedZones:   []string{"."},
			expectedQTypes:  qTypes{},
			expectedOpCodes: defaultOpCodes,
			expectedSecrets: secrets,
		},
		{
			input:           "tsig {\n " + secretConfig.String() + " \n require_opcode all \n require_opcode UPDATE \n}",
			expectedZones:   []string{"."},
			expectedQTypes:  defaultQTypes,
			expectedOpCodes: opCodes{dns.OpcodeUpdate: {}},
			expectedSecrets: secrets,
		},
		{
			input:           "tsig {\n " + secretConfig.String() + " \n require_opcode all \n require_opcode none \n}",
			expectedZones:   []string{"."},
			expectedQTypes:  defaultQTypes,
			expectedOpCodes: opCodes{},
			expectedSecrets: secrets,
		},
		{
			input:     "tsig {\n blah \n}",
			shouldErr: true,
		},
		{
			input:     "tsig {\n secret name. too many parameters \n}",
			shouldErr: true,
		},
		{
			input:     "tsig {\n require \n}",
			shouldErr: true,
		},
		{
			input:     "tsig {\n require invalid-qtype \n}",
			shouldErr: true,
		},
		{
			input:     "tsig {\n require A none \n}",
			shouldErr: true,
		},
		{
			input:     "tsig {\n require all A \n}",
			shouldErr: true,
		},
		{
			input:     "tsig {\n require none A \n}",
			shouldErr: true,
		},
		{
			input:     "tsig {\n require_opcode \n}",
			shouldErr: true,
		},
		{
			input:     "tsig {\n require_opcode INVALID \n}",
			shouldErr: true,
		},
		{
			input:     "tsig {\n require_opcode all UPDATE \n}",
			shouldErr: true,
		},
		{
			input:     "tsig {\n require_opcode none UPDATE \n}",
			shouldErr: true,
		},
	}

	serverBlockKeys := []string{"."}
	for i, test := range tests {
		c := caddy.NewTestController("dns", test.input)
		c.ServerBlockKeys = serverBlockKeys
		ts, err := parse(c)

		if err == nil && test.shouldErr {
			t.Fatalf("Test %d expected errors, but got no error.", i)
		} else if err != nil && !test.shouldErr {
			t.Fatalf("Test %d expected no errors, but got '%v'", i, err)
		}

		if test.shouldErr {
			continue
		}

		if len(test.expectedZones) != len(ts.Zones) {
			t.Fatalf("Test %d expected zones '%v', but got '%v'.", i, test.expectedZones, ts.Zones)
		}
		for j := range test.expectedZones {
			if test.expectedZones[j] != ts.Zones[j] {
				t.Errorf("Test %d expected zones '%v', but got '%v'.", i, test.expectedZones, ts.Zones)
				break
			}
		}

		if test.expectedAllTypes != ts.allTypes {
			t.Errorf("Test %d expected require all types to be '%v', but got '%v'.", i, test.expectedAllTypes, ts.allTypes)
		}

		if test.expectedAllOpcodes != ts.allOpcodes {
			t.Errorf("Test %d expected require all opcodes to be '%v', but got '%v'.", i, test.expectedAllOpcodes, ts.allOpcodes)
		}

		if len(test.expectedQTypes) != len(ts.types) {
			t.Fatalf("Test %d expected required types '%v', but got '%v'.", i, test.expectedQTypes, ts.types)
		}
		for qt := range test.expectedQTypes {
			if _, ok := ts.types[qt]; !ok {
				t.Errorf("Test %d required types '%v', but got '%v'.", i, test.expectedQTypes, ts.types)
				break
			}
		}

		if len(test.expectedOpCodes) != len(ts.opcodes) {
			t.Fatalf("Test %d expected required opcodes '%v', but got '%v'.", i, test.expectedOpCodes, ts.opcodes)
		}
		for op := range test.expectedOpCodes {
			if _, ok := ts.opcodes[op]; !ok {
				t.Errorf("Test %d required opcodes '%v', but got '%v'.", i, test.expectedOpCodes, ts.opcodes)
				break
			}
		}

		if len(test.expectedSecrets) != len(ts.secrets) {
			t.Fatalf("Test %d expected secrets '%v', but got '%v'.", i, test.expectedSecrets, ts.secrets)
		}
		for qt := range test.expectedSecrets {
			secret, ok := ts.secrets[qt]
			if !ok {
				t.Errorf("Test %d required secrets '%v', but got '%v'.", i, test.expectedSecrets, ts.secrets)
				break
			}
			if secret != ts.secrets[qt] {
				t.Errorf("Test %d required secrets '%v', but got '%v'.", i, test.expectedSecrets, ts.secrets)
				break
			}
		}
	}
}

func TestParseKeyFile(t *testing.T) {
	var reader = strings.NewReader(`key "foo" {
	algorithm hmac-sha256;
	secret "36eowrtmxceNA3T5AdE+JNUOWFCw3amtcyHACnrDVgQ=";
};
key "bar" {
	algorithm hmac-sha256;
	secret "X28hl0BOfAL5G0jsmJWSacrwn7YRm2f6U5brnzwWEus=";
};
key "baz" {
	secret "BycDPXSx/5YCD44Q4g5Nd2QNxNRDKwWTXddrU/zpIQM=";
};`)

	secrets, err := parseKeyFile(reader)
	if err != nil {
		t.Fatalf("Unexpected error: %q", err)
	}
	expectedSecrets := map[string]string{
		"foo.": "36eowrtmxceNA3T5AdE+JNUOWFCw3amtcyHACnrDVgQ=",
		"bar.": "X28hl0BOfAL5G0jsmJWSacrwn7YRm2f6U5brnzwWEus=",
		"baz.": "BycDPXSx/5YCD44Q4g5Nd2QNxNRDKwWTXddrU/zpIQM=",
	}

	if len(secrets) != len(expectedSecrets) {
		t.Fatalf("result has %d keys. expected %d", len(secrets), len(expectedSecrets))
	}

	for k, sec := range secrets {
		expectedSec, ok := expectedSecrets[k]
		if !ok {
			t.Errorf("unexpected key in result. %q", k)
			continue
		}
		if sec != expectedSec {
			t.Errorf("incorrect secret in result for key %q. expected %q got %q ", k, expectedSec, sec)
		}
	}
}

func TestParseKeyFileErrors(t *testing.T) {
	tests := []struct {
		in  string
		err string
	}{
		{in: `key {`, err: "expected key name \"key {\""},
		{in: `foo "key" {`, err: "unexpected token \"foo\""},
		{
			in: `key "foo" {
		secret "36eowrtmxceNA3T5AdE+JNUOWFCw3amtcyHACnrDVgQ=";
	};
		key "foo" {
		secret "X28hl0BOfAL5G0jsmJWSacrwn7YRm2f6U5brnzwWEus=";
	}; `,
			err: "key \"foo.\" redefined",
		},
		{in: `key "foo" {
	schmalgorithm hmac-sha256;`,
			err: "unexpected token \"schmalgorithm\"",
		},
		{
			in: `key "foo" {
	schmecret "36eowrtmxceNA3T5AdE+JNUOWFCw3amtcyHACnrDVgQ=";`,
			err: "unexpected token \"schmecret\"",
		},
		{
			in: `key "foo" {
	secret`,
			err: "expected secret key \"\\tsecret\"",
		},
		{
			in: `key "foo" {
	secret ;`,
			err: "expected secret key \"\\tsecret ;\"",
		},
		{
			in: `key "foo" {
	};`,
			err: "expected secret for key \"foo.\"",
		},
	}
	for i, testcase := range tests {
		_, err := parseKeyFile(strings.NewReader(testcase.in))
		if err == nil {
			t.Errorf("Test %d: expected error, got no error", i)
			continue
		}
		if err.Error() != testcase.err {
			t.Errorf("Test %d: Expected error: %q, got %q", i, testcase.err, err.Error())
		}
	}
}

func TestSetupPreservesParseErrors(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		wantSub string
	}{
		{
			name:    "unknown query type",
			input:   "tsig {\n require invalid-qtype \n}",
			wantSub: "unknown query type 'invalid-qtype'",
		},
		{
			name:    "redefined secret",
			input:   "tsig {\n secret foo. a \n secret foo. b \n}",
			wantSub: `key "foo." redefined`,
		},
		{
			name:    "duplicate tsig block",
			input:   "tsig {\n secret foo. a \n}\ntsig {\n secret bar. b \n}",
			wantSub: plugin.ErrOnce.Error(),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := caddy.NewTestController("dns", tc.input)
			c.ServerBlockKeys = []string{"."}
			err := setup(c)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantSub)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Errorf("setup error = %q, want substring %q", err.Error(), tc.wantSub)
			}
		})
	}
}

type failingReader struct {
	prefix io.Reader
	err    error
}

func (r *failingReader) Read(p []byte) (int, error) {
	if r.prefix != nil {
		n, err := r.prefix.Read(p)
		if n > 0 {
			return n, nil
		}
		if err != io.EOF {
			return n, err
		}
		r.prefix = nil
	}
	return 0, r.err
}

func TestParseKeyFileScannerError(t *testing.T) {
	wantErr := errors.New("simulated read failure")

	t.Run("before key block", func(t *testing.T) {
		_, err := parseKeyFile(&failingReader{err: wantErr})
		if !errors.Is(err, wantErr) {
			t.Fatalf("parseKeyFile error = %v, want %v", err, wantErr)
		}
	})

	t.Run("inside key block", func(t *testing.T) {
		r := &failingReader{
			prefix: strings.NewReader("key \"foo\" {\n"),
			err:    wantErr,
		}
		_, err := parseKeyFile(r)
		if !errors.Is(err, wantErr) {
			t.Fatalf("parseKeyFile error = %v, want %v", err, wantErr)
		}
	})
}
