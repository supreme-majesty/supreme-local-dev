package orchestrate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/supreme-majesty/supreme-local-dev/internal/config"
	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
)

const (
	// DNSImage is the lightweight CoreDNS image used for wildcard local TLD
	// resolution (e.g. *.test -> 127.0.0.1) on Windows, macOS and Linux.
	DNSImage = "coredns/coredns:1.12.0"
)

// DNSContainer is the name of SLD's wildcard DNS container.
var DNSContainer = envOr("SLD_DNS_CONTAINER", "sld-dns")

// DNSCorefile generates the CoreDNS configuration that resolves every name
// under .<tld> (at any subdomain depth) to 127.0.0.1 for IPv4 A queries and
// returns clean empty NOERROR responses for AAAA / HTTPS queries so browsers
// do not stall waiting on IPv6 loopback.
func DNSCorefile(tld string) string {
	tld = strings.Trim(strings.ToLower(strings.TrimSpace(tld)), ".")
	if tld == "" {
		tld = "test"
	}
	return fmt.Sprintf(`# Managed by SLD. Do not edit.
%s:53 {
    template IN A {
        answer "{{ .Name }} 60 IN A 127.0.0.1"
    }
    template ANY ANY {
        rcode NOERROR
    }
    errors
}
`, tld)
}

// EnsureDNS starts or reconciles the sld-dns CoreDNS container whenever SLD_TLD
// is not an auto-resolving domain (like .localhost) and SLD_DNS_DISABLE is not
// set. When switching back to .localhost (or disabling DNS), any existing
// sld-dns container is stopped and removed so host port 53 is released.
func (o *Orchestrator) EnsureDNS(ctx context.Context) error {
	tld, wantDNS := o.dnsTLD()

	containers, err := o.engine.ListAllContainers(ctx)
	if err != nil {
		return fmt.Errorf("failed to list containers: %w", err)
	}
	var actual *reconcile.ActualContainer
	for _, c := range containers {
		if c.Name == DNSContainer {
			actual = c
			break
		}
	}

	if !wantDNS {
		if actual != nil {
			if actual.State == "running" {
				_ = o.engine.StopContainer(ctx, actual.ID, 5)
			}
			if err := o.engine.RemoveContainer(ctx, actual.ID, true); err != nil {
				return fmt.Errorf("failed to remove %s: %w", DNSContainer, err)
			}
		}
		return nil
	}

	corefile := DNSCorefile(tld)
	dnsDir := filepath.Join(o.env.DataDir(), "dns")
	if err := os.MkdirAll(dnsDir, 0o755); err != nil {
		return fmt.Errorf("failed to create %s: %w", dnsDir, err)
	}
	if err := os.WriteFile(filepath.Join(dnsDir, "Corefile"), []byte(corefile), 0o644); err != nil {
		return fmt.Errorf("failed to write CoreDNS config: %w", err)
	}
	dnsMount, err := o.env.MountFor(dnsDir, "/etc/coredns", true)
	if err != nil {
		return fmt.Errorf("DNS container cannot access SLD config (mount SLD's data directory as a volume): %w", err)
	}

	dnsSum := sha256.Sum256([]byte(corefile))
	dnsPort := o.env.DNSPort()
	desired := &reconcile.DesiredContainer{
		Name:  DNSContainer,
		Image: DNSImage,
		Cmd:   []string{"-conf", "/etc/coredns/Corefile"},
		Labels: map[string]string{
			docker.LabelSLD:              "true",
			docker.LabelVersion:          docker.CurrentVersion,
			docker.LabelManagedBy:        docker.ManagedBySLD,
			docker.LabelService:          docker.ServiceDNS,
			docker.LabelResourceType:     docker.ResourceTypeContainer,
			"com.supreme.sld.dns-tld":    tld,
			"com.supreme.sld.dns-config": hex.EncodeToString(dnsSum[:8]),
		},
		LogOptions: map[string]string{"max-size": "5m", "max-file": "2"},
		Ports: []string{
			o.env.PublishPort(dnsPort, "53/udp"),
			o.env.PublishPort(dnsPort, "53/tcp"),
		},
		Networks:      []string{GlobalNetwork},
		Mounts:        []reconcile.Mount{dnsMount},
		RestartPolicy: "unless-stopped",
	}
	desired.ConfigHash = specHash(desired)
	desired.Labels[docker.LabelConfigHash] = desired.ConfigHash

	plan := reconcile.DiffContainer(desired, actual)
	if _, err := o.applyPlan(ctx, plan); err != nil {
		return fmt.Errorf("failed to start wildcard DNS (%s on port %d): %w (set SLD_DNS_PORT to another port or SLD_DNS_DISABLE=1 to skip)", DNSContainer, dnsPort, err)
	}
	if plan.Action == reconcile.ActionCreate || plan.Action == reconcile.ActionRecreate || plan.Action == reconcile.ActionStart {
		dnsHeal.reset()
	}
	// A running container is not enough: the OS resolver talks UDP, and
	// Docker Desktop can lose a published UDP forward while TCP keeps working.
	if err := o.HealDNS(ctx); err != nil {
		fmt.Printf("[SLD] ⚠️  %v\n", err)
	}
	return nil
}

// dnsTLD returns the TLD sld-dns serves, or ok=false when no sld-dns is wanted.
func (o *Orchestrator) dnsTLD() (string, bool) {
	tld := config.DefaultTLD()
	if config.IsAutoResolvingDomain("x."+tld) || o.env.DNSDisabled() {
		return "", false
	}
	return tld, true
}

// dnsProbeAddr is the address the host's resolver reaches sld-dns at. It
// returns ok=false when SLD runs inside a container: 127.0.0.1 there is the
// container's own loopback, so a probe would not test the host's port forward.
func (o *Orchestrator) dnsProbeAddr() (string, bool) {
	if o.env.InContainer() {
		return "", false
	}
	host := strings.Trim(o.env.BindHost(), "[]")
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	return net.JoinHostPort(host, strconv.Itoa(o.env.DNSPort())), true
}

// CheckDNS sends one UDP lookup for sld.<tld> to sld-dns the way the OS
// resolver does. It returns nil when no sld-dns is wanted or when the probe
// cannot reach the host (SLD running in a container).
func (o *Orchestrator) CheckDNS(ctx context.Context) error {
	tld, ok := o.dnsTLD()
	if !ok {
		return nil
	}
	addr, ok := o.dnsProbeAddr()
	if !ok {
		return nil
	}
	return o.dnsProbe(ctx, addr, "sld."+tld)
}

// waitDNS retries CheckDNS so a freshly (re)started CoreDNS has time to bind.
func (o *Orchestrator) waitDNS(ctx context.Context) error {
	attempts := max(1, o.dnsProbeAttempts)
	var err error
	for i := 0; i < attempts; i++ {
		probeCtx, cancel := context.WithTimeout(ctx, time.Second)
		err = o.CheckDNS(probeCtx)
		cancel()
		if err == nil || i == attempts-1 {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(o.dnsProbeWait):
		}
	}
	return err
}

var dnsHealRunMu sync.Mutex

// HealDNS checks that a running sld-dns answers UDP lookups and restarts it
// once if not, which makes Docker re-create the lost port forward. It leaves
// a missing or stopped sld-dns alone (EnsureDNS creates it; a user may have
// stopped it on purpose) and returns an error only if the restart did not help.
func (o *Orchestrator) HealDNS(ctx context.Context) error {
	dnsHealRunMu.Lock()
	defer dnsHealRunMu.Unlock()

	tld, ok := o.dnsTLD()
	if !ok {
		return nil
	}
	addr, ok := o.dnsProbeAddr()
	if !ok {
		return nil
	}
	containers, err := o.engine.ListAllContainers(ctx)
	if err != nil {
		return fmt.Errorf("failed to list containers: %w", err)
	}
	var dnsC *reconcile.ActualContainer
	for _, c := range containers {
		if c.Name == DNSContainer {
			dnsC = c
			break
		}
	}
	if dnsC == nil || dnsC.State != "running" {
		return nil
	}
	// After a restart that did not help, do not keep restarting (each restart
	// briefly takes DNS down): one quick probe tells whether it recovered.
	if until, backingOff := dnsHeal.backingOff(time.Now()); backingOff {
		probeCtx, cancel := context.WithTimeout(ctx, time.Second)
		err := o.CheckDNS(probeCtx)
		cancel()
		if err == nil {
			dnsHeal.reset()
			fmt.Printf("[SLD] ✅ %s answers UDP DNS again on %s\n", DNSContainer, addr)
			return nil
		}
		return &DNSBackoffError{Until: until, Err: err}
	}

	probeErr := o.waitDNS(ctx)
	if probeErr == nil {
		dnsHeal.reset()
		return nil
	}

	fmt.Printf("[SLD] %s is running but not answering UDP DNS on %s (%v); restarting it\n", DNSContainer, addr, probeErr)
	_ = o.engine.StopContainer(ctx, dnsC.ID, 5)
	if err := o.engine.StartContainer(ctx, dnsC.ID); err != nil {
		dnsHeal.failed(time.Now())
		return fmt.Errorf("failed to restart %s: %w", DNSContainer, err)
	}
	if err := o.waitDNS(ctx); err != nil {
		next := dnsHeal.failed(time.Now())
		return fmt.Errorf("%s does not answer UDP DNS on %s even after a restart (%v): *.%s will not resolve; check that nothing else is using UDP port %d, or set SLD_DNS_PORT (next restart attempt after %s)", DNSContainer, addr, err, tld, o.env.DNSPort(), next.Format("15:04"))
	}
	dnsHeal.reset()
	fmt.Printf("[SLD] ✅ %s answers UDP DNS again on %s\n", DNSContainer, addr)
	return nil
}

// DNSBackoffError means sld-dns still does not answer, and HealDNS skipped
// restarting it because a recent restart did not help.
type DNSBackoffError struct {
	Until time.Time
	Err   error
}

func (e *DNSBackoffError) Error() string {
	return fmt.Sprintf("%s still does not answer UDP DNS (%v); not restarting it again before %s", DNSContainer, e.Err, e.Until.Format("15:04"))
}

func (e *DNSBackoffError) Unwrap() error { return e.Err }

// dnsHealBackoff spaces out restarts of an sld-dns that a restart does not
// fix: 2, 4, 8... minutes, at most 30. It is shared by every Orchestrator
// (the server creates one per request) since there is one sld-dns.
type dnsHealBackoff struct {
	mu       sync.Mutex
	failures int
	until    time.Time
}

var dnsHeal = &dnsHealBackoff{}

const dnsHealMaxBackoff = 30 * time.Minute

func (b *dnsHealBackoff) backingOff(now time.Time) (time.Time, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.until, now.Before(b.until)
}

// failed records a restart that did not help and returns when the next may happen.
func (b *dnsHealBackoff) failed(now time.Time) time.Time {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.failures++
	wait := time.Minute << min(b.failures, 5) // 2m, 4m, ... 32m
	b.until = now.Add(min(wait, dnsHealMaxBackoff))
	return b.until
}

func (b *dnsHealBackoff) reset() {
	b.mu.Lock()
	b.failures, b.until = 0, time.Time{}
	b.mu.Unlock()
}

// WatchDNS runs HealDNS every interval until ctx is done, so a UDP forward
// lost after sleep or a network change comes back without user action.
func (o *Orchestrator) WatchDNS(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			// While backing off, stay quiet: the failure was already reported.
			var backoff *DNSBackoffError
			if err := o.HealDNS(ctx); err != nil && !errors.As(err, &backoff) {
				fmt.Printf("[SLD] ⚠️  %v\n", err)
			}
		}
	}
}
