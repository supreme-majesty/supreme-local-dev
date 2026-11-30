package orchestrate

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
)

func TestDNSCorefile(t *testing.T) {
	got := DNSCorefile(".TEST ")
	for _, want := range []string{
		"test:53 {",
		`answer "{{ .Name }} 60 IN A 127.0.0.1"`,
		"template ANY ANY",
		"rcode NOERROR",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("DNSCorefile missing %q:\n%s", want, got)
		}
	}
}

func TestEnsureDNSLifecycle(t *testing.T) {
	dataDir := t.TempDir()
	eng := newMockEngine()
	orch := NewOrchestrator(eng)
	orch.SetEnv(hostenv.Host(dataDir))

	findCreated := func(name string) *reconcile.DesiredContainer {
		for _, spec := range eng.createdSpecs {
			if spec.Name == name {
				return spec
			}
		}
		return nil
	}

	// 1. Default .localhost TLD does NOT create sld-dns.
	t.Setenv("SLD_TLD", "")
	t.Setenv("SLD_DNS_DISABLE", "")
	t.Setenv("SLD_DNS_PORT", "")
	if err := orch.EnsureDNS(context.Background()); err != nil {
		t.Fatal(err)
	}
	if findCreated(DNSContainer) != nil {
		t.Fatalf("sld-dns should not be created for .localhost TLD")
	}

	// 2. SLD_TLD=test creates sld-dns on 127.0.0.1:53 (UDP + TCP) with Corefile.
	t.Setenv("SLD_TLD", "test")
	if err := orch.EnsureDNS(context.Background()); err != nil {
		t.Fatal(err)
	}
	dnsSpec := findCreated(DNSContainer)
	if dnsSpec == nil {
		t.Fatalf("expected %s container to be created", DNSContainer)
	}
	if dnsSpec.Image != DNSImage {
		t.Errorf("image = %q, want %q", dnsSpec.Image, DNSImage)
	}
	ports := strings.Join(dnsSpec.Ports, ",")
	if !strings.Contains(ports, "127.0.0.1:53:53/udp") || !strings.Contains(ports, "127.0.0.1:53:53/tcp") {
		t.Errorf("unexpected DNS ports: %q", ports)
	}
	corefile, err := os.ReadFile(filepath.Join(dataDir, "dns", "Corefile"))
	if err != nil || !strings.Contains(string(corefile), "test:53 {") {
		t.Fatalf("Corefile not written properly: %v\n%s", err, corefile)
	}

	// 3. Switching back to .localhost removes sld-dns cleanly.
	eng.containers = map[string]*reconcile.ActualContainer{
		"dns-1": {ID: "dns-1", Name: DNSContainer, Image: DNSImage, State: "running", Labels: dnsSpec.Labels},
	}
	t.Setenv("SLD_TLD", "localhost")
	if err := orch.EnsureDNS(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(eng.removedIDs, "dns-1") {
		t.Errorf("expected sld-dns to be removed when switching back to .localhost; removed=%v", eng.removedIDs)
	}

	// 4. SLD_DNS_DISABLE=1 skips creating sld-dns even with SLD_TLD=test.
	eng.createdSpecs = nil
	eng.containers = map[string]*reconcile.ActualContainer{}
	t.Setenv("SLD_TLD", "test")
	t.Setenv("SLD_DNS_DISABLE", "1")
	if err := orch.EnsureDNS(context.Background()); err != nil {
		t.Fatal(err)
	}
	if findCreated(DNSContainer) != nil {
		t.Errorf("sld-dns should not be created when SLD_DNS_DISABLE=1")
	}
}
