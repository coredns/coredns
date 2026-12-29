package metrics

import (
	"github.com/coredns/coredns/plugin/pkg/dnstest"

	"github.com/miekg/dns"
)

// Recorder is a dnstest.Recorder specific to the metrics plugin.
type Recorder struct {
	*dnstest.Recorder
	// Plugin holds the name of the plugin that wrote the response.
	// This is set automatically by the plugin chain via the PluginTracker interface.
	Plugin string
}

// NewRecorder makes and returns a new Recorder.
func NewRecorder(w dns.ResponseWriter) *Recorder { return &Recorder{Recorder: dnstest.NewRecorder(w)} }

// WriteMsg records the status and the size of the finalized DNS reply.
func (r *Recorder) WriteMsg(res *dns.Msg) error {
	r.Rcode = res.Rcode
	r.Msg = res
	err := r.ResponseWriter.WriteMsg(res)
	// The server's scrub writer may add EDNS metadata, truncate, or enable
	// compression on the same message before sending it.
	r.Len += res.Len()
	return err
}

// SetPlugin implements the plugin.PluginTracker interface.
func (r *Recorder) SetPlugin(name string) {
	r.Plugin = name
}

// GetPlugin implements the plugin.PluginTracker interface.
func (r *Recorder) GetPlugin() string {
	return r.Plugin
}
