package metrics

import (
	"bufio"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/coredns/coredns/plugin"

	"github.com/prometheus/client_golang/prometheus"
)

func init() {
	stat, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(stat), "\n") {
		if cgroup, ok := strings.CutPrefix(line, "0::"); ok && filepath.IsAbs(cgroup) {
			prometheus.MustRegister(&cgroupMemoryCollector{
				statPath: filepath.Join("/sys/fs/cgroup", cgroup, "memory.stat"),
				desc: prometheus.NewDesc(
					prometheus.BuildFQName(plugin.Namespace, "cgroup", "memory_bytes"),
					"Selected byte counters from the CoreDNS process's cgroup v2 memory.stat. Some categories overlap.",
					[]string{"kind"}, nil,
				),
			})
			return
		}
	}
}

type cgroupMemoryCollector struct {
	statPath string
	desc     *prometheus.Desc
}

func (c *cgroupMemoryCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.desc
}

func (c *cgroupMemoryCollector) Collect(ch chan<- prometheus.Metric) {
	stat, err := os.Open(c.statPath)
	if err != nil {
		return
	}
	defer stat.Close()

	scanner := bufio.NewScanner(stat)
	for scanner.Scan() {
		key, value, ok := strings.Cut(scanner.Text(), " ")
		if !ok {
			continue
		}
		switch key {
		case "anon", "anon_thp", "file", "kernel_stack", "sock":
			n, err := strconv.ParseUint(value, 10, 64)
			if err == nil {
				ch <- prometheus.MustNewConstMetric(c.desc, prometheus.GaugeValue, float64(n), key)
			}
		}
	}
}
