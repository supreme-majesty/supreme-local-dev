package dns

import (
	"strings"
	"testing"
)

func TestWildcardGuidesCrossPlatform(t *testing.T) {
	guides := WildcardGuides(".TEST ", 53)
	if len(guides) < 3 {
		t.Fatalf("expected guides for Windows, macOS, and Linux, got %d", len(guides))
	}

	byOS := map[string]OSGuide{}
	for _, g := range guides {
		byOS[g.OS] = g
	}

	win, ok := byOS["windows"]
	if !ok || !strings.Contains(win.SetupCmd, `Add-DnsClientNrptRule -Namespace ".test"`) || !strings.Contains(win.RemoveCmd, `Remove-DnsClientNrptRule`) {
		t.Errorf("unexpected windows guide: %+v", win)
	}

	mac, ok := byOS["macos"]
	if !ok || !strings.Contains(mac.SetupCmd, "/etc/resolver/test") || !strings.Contains(mac.SetupCmd, "port 53") {
		t.Errorf("unexpected macOS guide: %+v", mac)
	}

	lin, ok := byOS["linux"]
	if !ok || !strings.Contains(lin.SetupCmd, `nmcli`) || !strings.Contains(lin.SetupCmd, `~test`) || !strings.Contains(lin.SetupCmd, "never-default yes") {
		t.Errorf("unexpected linux guide: %+v", lin)
	}

	// Custom DNS port is reflected in macOS and Linux guides and noted on Windows.
	custom := WildcardGuides("dev", 5354)
	customByOS := map[string]OSGuide{}
	for _, g := range custom {
		customByOS[g.OS] = g
	}
	if !strings.Contains(customByOS["macos"].SetupCmd, "port 5354") || !strings.Contains(customByOS["macos"].SetupCmd, "/etc/resolver/dev") {
		t.Errorf("macOS guide did not use custom port/tld: %+v", customByOS["macos"])
	}
	if !strings.Contains(customByOS["windows"].Notes, "5354") {
		t.Errorf("Windows guide should warn about non-53 port: %+v", customByOS["windows"])
	}
	if !strings.Contains(customByOS["linux"].SetupCmd, "127.0.0.1#5354") {
		t.Errorf("Linux guide did not reflect custom port: %+v", customByOS["linux"])
	}
}

