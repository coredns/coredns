package kubernetes

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"k8s.io/client-go/tools/clientcmd"
)

const testKubeconfig = `apiVersion: v1
kind: Config
clusters:
- name: test
  cluster:
    server: https://127.0.0.1:6443
users:
- name: test
  user:
    token: secret
contexts:
- name: test
  context:
    cluster: test
    user: test
current-context: test
`

func TestGetClientConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kubeconfig")
	if err := os.WriteFile(path, []byte(testKubeconfig), 0o600); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		k    *Kubernetes
	}{
		{"kubeconfig", &Kubernetes{ClientConfig: clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
			&clientcmd.ClientConfigLoadingRules{ExplicitPath: path}, &clientcmd.ConfigOverrides{})}},
		{"endpoint", &Kubernetes{APIServerList: []string{"https://127.0.0.1:6443"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cc, err := tc.k.getClientConfig()
			if err != nil {
				t.Fatal(err)
			}
			if cc.Host != "https://127.0.0.1:6443" {
				t.Errorf("got Host %q, want https://127.0.0.1:6443", cc.Host)
			}
			if cc.ContentType != "application/vnd.kubernetes.protobuf" {
				t.Errorf("got ContentType %q, want protobuf", cc.ContentType)
			}
			if !strings.HasPrefix(cc.UserAgent, "CoreDNS/") {
				t.Errorf("got UserAgent %q, want a CoreDNS one", cc.UserAgent)
			}
		})
	}
}
