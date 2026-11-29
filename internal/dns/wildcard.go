package dns

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// OSGuide holds the one-time split-DNS setup and removal commands for an OS
// so *.<tld> resolves via SLD's local sld-dns container without affecting
// regular internet DNS.
type OSGuide struct {
	OS        string `json:"os"`
	Label     string `json:"label"`
	SetupCmd  string `json:"setup_cmd"`
	RemoveCmd string `json:"remove_cmd"`
	Notes     string `json:"notes,omitempty"`
}

// WildcardGuides returns cross-platform split-DNS commands (Windows, macOS,
// Linux) that forward only *.<tld> queries to 127.0.0.1:<dnsPort>.
func WildcardGuides(tld string, dnsPort int) []OSGuide {
	tld = normalizeTLD(tld)
	if dnsPort <= 0 {
		dnsPort = 53
	}

	winNotes := "Run once in an Administrator PowerShell window. Survives reboots and only routes *." + tld + " queries."
	if dnsPort != 53 {
		winNotes = fmt.Sprintf("Windows NRPT requires DNS port 53 (SLD_DNS_PORT is currently %d; set it back to 53 to use NRPT).", dnsPort)
	}

	macSetup := fmt.Sprintf(`sudo mkdir -p /etc/resolver && printf "nameserver 127.0.0.1\nport %d\n" | sudo tee /etc/resolver/%s >/dev/null`, dnsPort, tld)
	macRemove := fmt.Sprintf("sudo rm -f /etc/resolver/%s", tld)

	linuxNMSetup := fmt.Sprintf(
		`sudo nmcli connection delete sld-dns 2>/dev/null; sudo nmcli connection add type dummy ifname sld0 con-name sld-dns ipv4.method manual ipv4.addresses 169.254.53.1/32 ipv4.dns 127.0.0.1 ipv4.dns-search "~%s" ipv4.never-default yes`,
		tld,
	)
	linuxNMNotes := "Works on Ubuntu, Fedora, Debian and Arch desktops using NetworkManager + systemd-resolved. Keeps your normal internet DNS untouched."
	if dnsPort != 53 {
		linuxNMSetup = fmt.Sprintf(
			`printf "server=/%s/127.0.0.1#%d\n" | sudo tee /etc/NetworkManager/dnsmasq.d/sld-%s.conf >/dev/null && sudo systemctl reload NetworkManager`,
			tld, dnsPort, tld,
		)
		linuxNMNotes = fmt.Sprintf("Custom DNS port %d uses NetworkManager's dnsmasq plugin (enable dns=dnsmasq in NetworkManager.conf) or set SLD_DNS_PORT=53 for standard nmcli.", dnsPort)
	}

	linuxDNSMasqSetup := fmt.Sprintf(
		`printf "server=/%s/127.0.0.1#%d\n" | sudo tee /etc/dnsmasq.d/sld-%s.conf >/dev/null && sudo systemctl restart dnsmasq`,
		tld, dnsPort, tld,
	)
	linuxDNSMasqRemove := fmt.Sprintf("sudo rm -f /etc/dnsmasq.d/sld-%s.conf && sudo systemctl restart dnsmasq", tld)

	return []OSGuide{
		{
			OS:        "windows",
			Label:     "Windows",
			SetupCmd:  fmt.Sprintf(`Add-DnsClientNrptRule -Namespace ".%s" -NameServers "127.0.0.1" -Comment "SLD wildcard DNS for *.%s"`, tld, tld),
			RemoveCmd: fmt.Sprintf(`Get-DnsClientNrptRule | Where-Object { $_.Namespace -eq ".%s" } | Remove-DnsClientNrptRule -Force`, tld),
			Notes:     winNotes,
		},
		{
			OS:        "macos",
			Label:     "macOS",
			SetupCmd:  macSetup,
			RemoveCmd: macRemove,
			Notes:     fmt.Sprintf("macOS natively routes *.%s through /etc/resolver/%s. Survives reboots and never affects other domains.", tld, tld),
		},
		{
			OS:        "linux",
			Label:     "Linux (NetworkManager)",
			SetupCmd:  linuxNMSetup,
			RemoveCmd: "sudo nmcli connection delete sld-dns",
			Notes:     linuxNMNotes,
		},
		{
			OS:        "linux-dnsmasq",
			Label:     "Linux (dnsmasq)",
			SetupCmd:  linuxDNSMasqSetup,
			RemoveCmd: linuxDNSMasqRemove,
			Notes:     "Use this if your Linux machine runs local dnsmasq instead of NetworkManager + systemd-resolved.",
		},
	}
}

// GuideForCurrentOS returns the recommended split-DNS guide for runtime.GOOS.
func GuideForCurrentOS(tld string, dnsPort int) OSGuide {
	guides := WildcardGuides(tld, dnsPort)
	want := "linux"
	switch runtime.GOOS {
	case "windows":
		want = "windows"
	case "darwin":
		want = "macos"
	}
	for _, g := range guides {
		if g.OS == want {
			return g
		}
	}
	return guides[0]
}

// ApplyWildcardDNS configures the host OS split-DNS rule so *.<tld> resolves
// through 127.0.0.1:<dnsPort>. Requires elevated privileges (Administrator on
// Windows, root/sudo on macOS and Linux).
func ApplyWildcardDNS(tld string, dnsPort int) error {
	tld = normalizeTLD(tld)
	if dnsPort <= 0 {
		dnsPort = 53
	}
	switch runtime.GOOS {
	case "windows":
		if dnsPort != 53 {
			return fmt.Errorf("Windows NRPT requires SLD_DNS_PORT=53 (got %d)", dnsPort)
		}
		script := fmt.Sprintf(
			`$ns = ".%s"; Get-DnsClientNrptRule | Where-Object { $_.Namespace -eq $ns } | Remove-DnsClientNrptRule -Force -ErrorAction SilentlyContinue; Add-DnsClientNrptRule -Namespace $ns -NameServers "127.0.0.1" -Comment "SLD wildcard DNS for *.%s"`,
			tld, tld,
		)
		out, err := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", script).CombinedOutput()
		if err != nil {
			return fmt.Errorf("failed to add Windows NRPT rule (run as Administrator): %w: %s", err, strings.TrimSpace(string(out)))
		}
		return nil

	case "darwin":
		dir := "/etc/resolver"
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("failed to create %s (run with sudo): %w", dir, err)
		}
		content := fmt.Sprintf("# Managed by SLD\nnameserver 127.0.0.1\nport %d\n", dnsPort)
		target := filepath.Join(dir, tld)
		if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
			return fmt.Errorf("failed to write %s (run with sudo): %w", target, err)
		}
		return nil

	case "linux":
		if _, err := exec.LookPath("nmcli"); err == nil && dnsPort == 53 {
			_ = exec.Command("nmcli", "connection", "delete", "sld-dns").Run()
			out, err := exec.Command(
				"nmcli", "connection", "add",
				"type", "dummy", "ifname", "sld0", "con-name", "sld-dns",
				"ipv4.method", "manual", "ipv4.addresses", "169.254.53.1/32",
				"ipv4.dns", "127.0.0.1", "ipv4.dns-search", "~"+tld,
				"ipv4.never-default", "yes",
			).CombinedOutput()
			if err != nil {
				return fmt.Errorf("failed to configure NetworkManager split DNS (run with sudo): %w: %s", err, strings.TrimSpace(string(out)))
			}
			return nil
		}
		if _, err := os.Stat("/etc/dnsmasq.d"); err == nil {
			target := filepath.Join("/etc/dnsmasq.d", "sld-"+tld+".conf")
			content := fmt.Sprintf("# Managed by SLD\nserver=/%s/127.0.0.1#%d\n", tld, dnsPort)
			if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
				return fmt.Errorf("failed to write %s (run with sudo): %w", target, err)
			}
			_ = exec.Command("systemctl", "restart", "dnsmasq").Run()
			return nil
		}
		g := GuideForCurrentOS(tld, dnsPort)
		return fmt.Errorf("automatic Linux split-DNS setup requires NetworkManager (nmcli) or /etc/dnsmasq.d; run manually:\n  %s", g.SetupCmd)

	default:
		return fmt.Errorf("automatic wildcard DNS setup is not implemented for %s", runtime.GOOS)
	}
}

// RemoveWildcardDNS removes the host OS split-DNS rule for *.<tld>.
func RemoveWildcardDNS(tld string) error {
	tld = normalizeTLD(tld)
	switch runtime.GOOS {
	case "windows":
		script := fmt.Sprintf(`Get-DnsClientNrptRule | Where-Object { $_.Namespace -eq ".%s" } | Remove-DnsClientNrptRule -Force`, tld)
		out, err := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", script).CombinedOutput()
		if err != nil {
			return fmt.Errorf("failed to remove Windows NRPT rule (run as Administrator): %w: %s", err, strings.TrimSpace(string(out)))
		}
		return nil

	case "darwin":
		target := filepath.Join("/etc/resolver", tld)
		if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("failed to remove %s (run with sudo): %w", target, err)
		}
		return nil

	case "linux":
		if _, err := exec.LookPath("nmcli"); err == nil {
			_ = exec.Command("nmcli", "connection", "delete", "sld-dns").Run()
		}
		target := filepath.Join("/etc/dnsmasq.d", "sld-"+tld+".conf")
		if err := os.Remove(target); err == nil {
			_ = exec.Command("systemctl", "restart", "dnsmasq").Run()
		}
		return nil

	default:
		return fmt.Errorf("automatic wildcard DNS removal is not implemented for %s", runtime.GOOS)
	}
}

func normalizeTLD(tld string) string {
	tld = strings.Trim(strings.ToLower(strings.TrimSpace(tld)), ".")
	if tld == "" {
		return DefaultTLD
	}
	return tld
}

