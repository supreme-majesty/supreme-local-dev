package orchestrate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"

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
	tld := config.DefaultTLD()
	wantDNS := !config.IsAutoResolvingDomain("x."+tld) && !o.env.DNSDisabled()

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
	return nil
}

