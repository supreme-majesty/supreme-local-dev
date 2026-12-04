package orchestrate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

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
	stubDNSProbe(orch, 0)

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

// stubDNSProbe replaces the UDP probe with one that fails the first `failures`
// calls, and records every address it was asked to probe.
func stubDNSProbe(orch *Orchestrator, failures int) *[]string {
	var addrs []string
	orch.dnsProbeAttempts = 2
	orch.dnsProbeWait = time.Millisecond
	orch.dnsProbe = func(ctx context.Context, addr, name string) error {
		addrs = append(addrs, addr+" "+name)
		if len(addrs) <= failures {
			return errors.New("i/o timeout")
		}
		return nil
	}
	return &addrs
}

func TestHealDNS(t *testing.T) {
	t.Setenv("SLD_TLD", "test")
	t.Setenv("SLD_DNS_DISABLE", "")
	t.Setenv("SLD_DNS_PORT", "")
	t.Setenv("SLD_BIND_HOST", "")
	running := func() map[string]*reconcile.ActualContainer {
		return map[string]*reconcile.ActualContainer{
			"dns-1": {ID: "dns-1", Name: DNSContainer, Image: DNSImage, State: "running"},
		}
	}
	newOrch := func(eng *mockEngine) *Orchestrator {
		dnsHeal.reset() // the restart backoff is shared package state
		orch := NewOrchestrator(eng)
		orch.SetEnv(hostenv.Host(t.TempDir()))
		return orch
	}
	t.Cleanup(dnsHeal.reset)

	t.Run("healthy: no restart", func(t *testing.T) {
		eng := newMockEngine()
		eng.containers = running()
		orch := newOrch(eng)
		probes := stubDNSProbe(orch, 0)
		if err := orch.HealDNS(context.Background()); err != nil {
			t.Fatal(err)
		}
		if len(eng.stoppedIDs) != 0 || len(eng.startedIDs) != 0 {
			t.Errorf("healthy sld-dns must not be restarted: stopped=%v started=%v", eng.stoppedIDs, eng.startedIDs)
		}
		if want := "127.0.0.1:53 sld.test"; len(*probes) != 1 || (*probes)[0] != want {
			t.Errorf("probes = %v, want [%s]", *probes, want)
		}
	})

	t.Run("lost UDP forward: restart fixes it", func(t *testing.T) {
		eng := newMockEngine()
		eng.containers = running()
		orch := newOrch(eng)
		stubDNSProbe(orch, 2) // both pre-restart attempts fail
		if err := orch.HealDNS(context.Background()); err != nil {
			t.Fatalf("expected restart to heal, got %v", err)
		}
		if !slices.Contains(eng.stoppedIDs, "dns-1") || !slices.Contains(eng.startedIDs, "dns-1") {
			t.Errorf("expected sld-dns restart: stopped=%v started=%v", eng.stoppedIDs, eng.startedIDs)
		}
	})

	t.Run("still broken after restart: error", func(t *testing.T) {
		eng := newMockEngine()
		eng.containers = running()
		orch := newOrch(eng)
		stubDNSProbe(orch, 100)
		err := orch.HealDNS(context.Background())
		if err == nil || !strings.Contains(err.Error(), "UDP port 53") {
			t.Fatalf("expected persistent-failure error, got %v", err)
		}
	})

	t.Run("failed heal backs off instead of restarting every time", func(t *testing.T) {
		eng := newMockEngine()
		eng.containers = running()
		orch := newOrch(eng)
		probes := stubDNSProbe(orch, 100)
		if err := orch.HealDNS(context.Background()); err == nil {
			t.Fatal("expected the first heal to fail")
		}
		restarts := len(eng.startedIDs)
		before := len(*probes)
		err := orch.HealDNS(context.Background())
		var backoff *DNSBackoffError
		if !errors.As(err, &backoff) {
			t.Fatalf("second heal should report backoff, got %v", err)
		}
		if len(eng.startedIDs) != restarts {
			t.Errorf("sld-dns restarted during backoff: starts %d -> %d", restarts, len(eng.startedIDs))
		}
		if got := len(*probes) - before; got != 1 {
			t.Errorf("backoff should do one quick probe, did %d", got)
		}

		// Recovery during backoff clears it.
		orch.dnsProbe = func(context.Context, string, string) error { return nil }
		if err := orch.HealDNS(context.Background()); err != nil {
			t.Fatalf("recovered DNS should heal cleanly: %v", err)
		}
		if _, on := dnsHeal.backingOff(time.Now()); on {
			t.Error("backoff should reset once DNS answers")
		}
	})

	t.Run("stopped sld-dns is left alone", func(t *testing.T) {
		eng := newMockEngine()
		eng.containers = running()
		eng.containers["dns-1"].State = "exited"
		orch := newOrch(eng)
		probes := stubDNSProbe(orch, 100)
		if err := orch.HealDNS(context.Background()); err != nil {
			t.Fatal(err)
		}
		if len(*probes) != 0 || len(eng.startedIDs) != 0 {
			t.Errorf("stopped sld-dns must not be probed or started: probes=%v started=%v", *probes, eng.startedIDs)
		}
	})

	t.Run("not wanted for .localhost", func(t *testing.T) {
		t.Setenv("SLD_TLD", "localhost")
		eng := newMockEngine()
		eng.containers = running()
		orch := newOrch(eng)
		probes := stubDNSProbe(orch, 100)
		if err := orch.HealDNS(context.Background()); err != nil || len(*probes) != 0 {
			t.Errorf("expected no-op, got err=%v probes=%v", err, *probes)
		}
	})

	t.Run("bind host 0.0.0.0 probes loopback", func(t *testing.T) {
		t.Setenv("SLD_BIND_HOST", "0.0.0.0")
		t.Setenv("SLD_DNS_PORT", "5353")
		eng := newMockEngine()
		eng.containers = running()
		orch := newOrch(eng)
		probes := stubDNSProbe(orch, 0)
		if err := orch.HealDNS(context.Background()); err != nil {
			t.Fatal(err)
		}
		if want := "127.0.0.1:5353 sld.test"; len(*probes) != 1 || (*probes)[0] != want {
			t.Errorf("probes = %v, want [%s]", *probes, want)
		}
	})
}
