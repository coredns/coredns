package metrics

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

func TestCgroupMemoryCollector(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.stat")
	if err := os.WriteFile(path, []byte("anon 123\nfile 456\npgfault 78\nsock invalid\n"), 0600); err != nil {
		t.Fatal(err)
	}
	collector := &cgroupMemoryCollector{
		statPath: path,
		desc: prometheus.NewDesc(
			"coredns_cgroup_memory_bytes",
			"Selected cgroup memory in bytes.",
			[]string{"kind"}, nil,
		),
	}
	expected := `
# HELP coredns_cgroup_memory_bytes Selected cgroup memory in bytes.
# TYPE coredns_cgroup_memory_bytes gauge
coredns_cgroup_memory_bytes{kind="anon"} 123
coredns_cgroup_memory_bytes{kind="file"} 456
`
	if err := testutil.CollectAndCompare(collector, strings.NewReader(expected)); err != nil {
		t.Fatal(err)
	}
}
