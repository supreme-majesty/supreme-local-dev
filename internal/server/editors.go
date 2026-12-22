package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Editors are opened through their URL schemes: the browser hands the link to
// the editor installed on the developer's machine. SLD often runs in a container
// and cannot inspect or start programs on the host itself, so users can also
// configure which editors are installed via Settings (enabled_editors) or
// SLD_EDITORS, while native host runs auto-detect installed IDEs across
// Windows, macOS, and Linux.

type editorScheme struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// build turns a host path (forward slashes, e.g. "C:/Users/me/app" or
	// "/home/me/app") into the editor's link.
	build func(path string) string
	// wsl builds a link for a folder inside a WSL distribution, if supported.
	wsl func(distro, path string) string
	// bins lists CLI executable names checked during native host auto-detection.
	bins []string
	// Platform detection hints for native host installs.
	macApps      []string
	winPaths     []string
	flatpakIDs   []string
	desktopFiles []string
	jetbrains    string
	lineStyle    string // "query" (&line=) vs default "colon" (:line)
}

type editorView struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Enabled  bool   `json:"enabled"`
	Detected bool   `json:"detected,omitempty"`
}

func fileURL(scheme string) func(string) string {
	return func(p string) string { return scheme + "://file" + slashPrefixed(p) }
}

func remoteWSL(scheme string) func(string, string) string {
	return func(distro, p string) string {
		return scheme + "://vscode-remote/wsl+" + url.PathEscape(distro) + slashPrefixed(p)
	}
}

func queryEscapePath(p string) string {
	// RFC 3986 percent-encoding (%20 instead of +) so strict macOS NSURLComponents
	// parsers (such as Nova) never interpret spaces as literal '+' characters.
	return strings.ReplaceAll(url.QueryEscape(p), "+", "%20")
}

func jetbrains(scheme string) func(string) string {
	return func(p string) string { return scheme + "://open?file=" + queryEscapePath(p) }
}

func openFileURL(scheme string) func(string) string {
	return func(p string) string {
		return scheme + "://open?url=" + queryEscapePath("file://"+slashPrefixed(p))
	}
}

var editorSchemes = []editorScheme{
	{
		ID: "antigravity", Name: "Antigravity",
		build: fileURL("antigravity"), wsl: remoteWSL("antigravity"),
		bins:         []string{"antigravity"},
		macApps:      []string{"Antigravity.app"},
		winPaths:     []string{`%LOCALAPPDATA%\Programs\antigravity\Antigravity.exe`, `%ProgramFiles%\Antigravity\Antigravity.exe`},
		desktopFiles: []string{"antigravity.desktop"},
	},
	{
		ID: "antigravity-ide", Name: "Antigravity IDE",
		build: fileURL("antigravity-ide"), wsl: remoteWSL("antigravity-ide"),
		bins:         []string{"antigravity-ide"},
		macApps:      []string{"Antigravity IDE.app"},
		winPaths:     []string{`%LOCALAPPDATA%\Programs\Antigravity IDE\Antigravity IDE.exe`, `%ProgramFiles%\Antigravity IDE\Antigravity IDE.exe`},
		desktopFiles: []string{"antigravity-ide.desktop"},
	},
	{
		ID: "vscode", Name: "Visual Studio Code",
		build: fileURL("vscode"), wsl: remoteWSL("vscode"),
		bins:         []string{"code"},
		macApps:      []string{"Visual Studio Code.app"},
		winPaths:     []string{`%LOCALAPPDATA%\Programs\Microsoft VS Code\Code.exe`, `%ProgramFiles%\Microsoft VS Code\Code.exe`},
		flatpakIDs:   []string{"com.visualstudio.code"},
		desktopFiles: []string{"code.desktop", "visual-studio-code.desktop"},
	},
	{
		ID: "vscode-insiders", Name: "VS Code Insiders",
		build: fileURL("vscode-insiders"), wsl: remoteWSL("vscode-insiders"),
		bins:         []string{"code-insiders"},
		macApps:      []string{"Visual Studio Code - Insiders.app"},
		winPaths:     []string{`%LOCALAPPDATA%\Programs\Microsoft VS Code Insiders\Code - Insiders.exe`, `%ProgramFiles%\Microsoft VS Code Insiders\Code - Insiders.exe`},
		flatpakIDs:   []string{"com.visualstudio.code.insiders"},
		desktopFiles: []string{"code-insiders.desktop"},
	},
	{
		ID: "cursor", Name: "Cursor",
		build: fileURL("cursor"), wsl: remoteWSL("cursor"),
		bins:         []string{"cursor"},
		macApps:      []string{"Cursor.app"},
		winPaths:     []string{`%LOCALAPPDATA%\Programs\cursor\Cursor.exe`, `%ProgramFiles%\cursor\Cursor.exe`},
		desktopFiles: []string{"cursor.desktop"},
	},
	{
		ID: "windsurf", Name: "Windsurf",
		build: fileURL("windsurf"), wsl: remoteWSL("windsurf"),
		bins:         []string{"windsurf"},
		macApps:      []string{"Windsurf.app"},
		winPaths:     []string{`%LOCALAPPDATA%\Programs\Windsurf\Windsurf.exe`, `%ProgramFiles%\Windsurf\Windsurf.exe`},
		desktopFiles: []string{"windsurf.desktop"},
	},
	{
		ID: "trae", Name: "Trae",
		build: fileURL("trae"), wsl: remoteWSL("trae"),
		bins:         []string{"trae"},
		macApps:      []string{"Trae.app"},
		winPaths:     []string{`%LOCALAPPDATA%\Programs\Trae\Trae.exe`, `%ProgramFiles%\Trae\Trae.exe`},
		desktopFiles: []string{"trae.desktop"},
	},
	{
		ID: "kiro", Name: "Kiro",
		build: fileURL("kiro"), wsl: remoteWSL("kiro"),
		bins:         []string{"kiro"},
		macApps:      []string{"Kiro.app"},
		winPaths:     []string{`%LOCALAPPDATA%\Programs\Kiro\Kiro.exe`, `%ProgramFiles%\Kiro\Kiro.exe`},
		desktopFiles: []string{"kiro.desktop"},
	},
	{
		ID: "vscodium", Name: "VSCodium",
		build: fileURL("vscodium"), wsl: remoteWSL("vscodium"),
		bins:         []string{"codium", "vscodium"},
		macApps:      []string{"VSCodium.app"},
		winPaths:     []string{`%LOCALAPPDATA%\Programs\VSCodium\VSCodium.exe`, `%ProgramFiles%\VSCodium\VSCodium.exe`},
		flatpakIDs:   []string{"com.vscodium.codium"},
		desktopFiles: []string{"codium.desktop", "vscodium.desktop"},
	},
	{
		ID: "zed", Name: "Zed",
		build:        fileURL("zed"),
		bins:         []string{"zed", "zeditor"},
		macApps:      []string{"Zed.app"},
		winPaths:     []string{`%LOCALAPPDATA%\Programs\Zed\Zed.exe`, `%ProgramFiles%\Zed\Zed.exe`},
		flatpakIDs:   []string{"dev.zed.Zed"},
		desktopFiles: []string{"dev.zed.Zed.desktop", "zed.desktop"},
	},
	{
		ID: "phpstorm", Name: "PhpStorm",
		build: jetbrains("phpstorm"), lineStyle: "query",
		bins: []string{"phpstorm"}, macApps: []string{"PhpStorm.app"},
		flatpakIDs: []string{"com.jetbrains.PhpStorm"}, desktopFiles: []string{"jetbrains-phpstorm.desktop", "phpstorm.desktop"},
		jetbrains: "PhpStorm",
	},
	{
		ID: "webstorm", Name: "WebStorm",
		build: jetbrains("webstorm"), lineStyle: "query",
		bins: []string{"webstorm"}, macApps: []string{"WebStorm.app"},
		flatpakIDs: []string{"com.jetbrains.WebStorm"}, desktopFiles: []string{"jetbrains-webstorm.desktop", "webstorm.desktop"},
		jetbrains: "WebStorm",
	},
	{
		ID: "idea", Name: "IntelliJ IDEA",
		build: jetbrains("idea"), lineStyle: "query",
		bins:         []string{"idea", "intellij-idea-ultimate", "intellij-idea-community"},
		macApps:      []string{"IntelliJ IDEA.app", "IntelliJ IDEA CE.app", "IntelliJ IDEA Ultimate.app"},
		flatpakIDs:   []string{"com.jetbrains.IntelliJ-IDEA-Ultimate", "com.jetbrains.IntelliJ-IDEA-Community"},
		desktopFiles: []string{"jetbrains-idea.desktop", "jetbrains-idea-ce.desktop"},
		jetbrains:    "IntelliJ IDEA",
	},
	{
		ID: "pycharm", Name: "PyCharm",
		build: jetbrains("pycharm"), lineStyle: "query",
		bins:         []string{"pycharm", "pycharm-professional", "pycharm-community"},
		macApps:      []string{"PyCharm.app", "PyCharm CE.app", "PyCharm Professional Edition.app"},
		flatpakIDs:   []string{"com.jetbrains.PyCharm-Professional", "com.jetbrains.PyCharm-Community"},
		desktopFiles: []string{"jetbrains-pycharm.desktop", "jetbrains-pycharm-ce.desktop"},
		jetbrains:    "PyCharm",
	},
	{
		ID: "rubymine", Name: "RubyMine",
		build: jetbrains("rubymine"), lineStyle: "query",
		bins: []string{"rubymine"}, macApps: []string{"RubyMine.app"},
		flatpakIDs: []string{"com.jetbrains.RubyMine"}, desktopFiles: []string{"jetbrains-rubymine.desktop"},
		jetbrains: "RubyMine",
	},
	{
		ID: "goland", Name: "GoLand",
		build: jetbrains("goland"), lineStyle: "query",
		bins: []string{"goland"}, macApps: []string{"GoLand.app"},
		flatpakIDs: []string{"com.jetbrains.GoLand"}, desktopFiles: []string{"jetbrains-goland.desktop"},
		jetbrains: "GoLand",
	},
	{
		ID: "rider", Name: "Rider",
		build: jetbrains("rider"), lineStyle: "query",
		bins: []string{"rider"}, macApps: []string{"Rider.app"},
		flatpakIDs: []string{"com.jetbrains.Rider"}, desktopFiles: []string{"jetbrains-rider.desktop"},
		jetbrains: "Rider",
	},
	{
		ID: "clion", Name: "CLion",
		build: jetbrains("clion"), lineStyle: "query",
		bins: []string{"clion"}, macApps: []string{"CLion.app"},
		flatpakIDs: []string{"com.jetbrains.CLion"}, desktopFiles: []string{"jetbrains-clion.desktop"},
		jetbrains: "CLion",
	},
	{
		ID: "rustrover", Name: "RustRover",
		build: jetbrains("rustrover"), lineStyle: "query",
		bins: []string{"rustrover"}, macApps: []string{"RustRover.app"},
		flatpakIDs: []string{"com.jetbrains.RustRover"}, desktopFiles: []string{"jetbrains-rustrover.desktop"},
		jetbrains: "RustRover",
	},
	{
		ID: "android-studio", Name: "Android Studio",
		build: jetbrains("android-studio"), lineStyle: "query",
		bins:         []string{"studio", "android-studio"},
		macApps:      []string{"Android Studio.app"},
		winPaths:     []string{`%ProgramFiles%\Android\Android Studio\bin\studio64.exe`},
		flatpakIDs:   []string{"com.google.AndroidStudio"},
		desktopFiles: []string{"android-studio.desktop", "jetbrains-studio.desktop"},
	},
	{
		ID: "fleet", Name: "JetBrains Fleet",
		build: jetbrains("fleet"), lineStyle: "query",
		bins: []string{"fleet"}, macApps: []string{"Fleet.app"},
		desktopFiles: []string{"jetbrains-fleet.desktop", "fleet.desktop"},
		jetbrains:    "Fleet",
	},
	{
		ID: "sublime", Name: "Sublime Text",
		build:        openFileURL("subl"),
		lineStyle:    "query",
		bins:         []string{"subl", "sublime_text"},
		macApps:      []string{"Sublime Text.app"},
		winPaths:     []string{`%ProgramFiles%\Sublime Text\sublime_text.exe`, `%ProgramFiles%\Sublime Text 3\sublime_text.exe`},
		flatpakIDs:   []string{"com.sublimetext.three"},
		desktopFiles: []string{"sublime_text.desktop"},
	},
	{
		ID: "nova", Name: "Nova",
		build: func(p string) string {
			return "nova://open?path=" + queryEscapePath(p)
		},
		lineStyle: "query",
		bins:      []string{"nova"},
		macApps:   []string{"Nova.app"},
	},
	{
		ID: "textmate", Name: "TextMate",
		build:     openFileURL("txmt"),
		lineStyle: "query",
		bins:      []string{"mate"},
		macApps:   []string{"TextMate.app"},
	},
	{
		ID: "bbedit", Name: "BBEdit",
		build:     openFileURL("x-bbedit"),
		lineStyle: "query",
		bins:      []string{"bbedit"},
		macApps:   []string{"BBEdit.app"},
	},
}

// slashPrefixed returns p as a URL path: a leading slash and each segment
// percent-encoded ("C:/Users/Supreme Majesty" -> "/C:/Users/Supreme%20Majesty").
func slashPrefixed(p string) string {
	trimmed := strings.TrimLeft(p, "/")
	segments := strings.Split(trimmed, "/")
	for i, s := range segments {
		segments[i] = strings.ReplaceAll(url.PathEscape(s), "%3A", ":")
	}
	return "/" + strings.Join(segments, "/")
}

var (
	desktopMount = regexp.MustCompile(`^(?:/run/desktop/mnt/host|/host_mnt|/mnt/host)/([a-zA-Z])(/.*)?$`)
	wslShare     = regexp.MustCompile(`(?i)^//wsl(?:\$|\.localhost)/([^/]+)(/.*)?$`)
)

// editorLink returns the editor link for a host path, as the developer's OS
// names it: "C:\Users\me\app", "/run/desktop/mnt/host/c/Users/me/app",
// "\\wsl$\Ubuntu\home\me\app" or "/home/me/app".
func editorLink(ed editorScheme, hostPath string) string {
	return editorLinkWithLine(ed, hostPath, 0)
}

func editorLinkWithLine(ed editorScheme, hostPath string, line int) string {
	p := strings.ReplaceAll(hostPath, `\`, "/")
	var link string
	if m := wslShare.FindStringSubmatch(p); m != nil {
		rest := m[2]
		if rest == "" {
			rest = "/"
		}
		if ed.wsl != nil {
			link = ed.wsl(m[1], rest)
		}
	}
	if link == "" {
		if m := desktopMount.FindStringSubmatch(p); m != nil {
			rest := m[2]
			if rest == "" {
				rest = "/"
			}
			p = strings.ToUpper(m[1]) + ":" + rest
		}
		link = ed.build(p)
	}
	if line > 0 {
		if ed.lineStyle == "query" {
			link += "&line=" + strconv.Itoa(line)
		} else {
			link += ":" + strconv.Itoa(line)
		}
	}
	return link
}

func parseEnvEditors(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		id := strings.ToLower(strings.TrimSpace(part))
		if id == "" || seen[id] || !isValidEditorID(id) {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

var (
	detectedEditorsMu    sync.Mutex
	detectedEditorsCache map[string]bool
	detectedEditorsAt    time.Time
)

// detectInstalledEditors inspects the local machine for installed editors when
// SLD runs natively outside a container (cached for 60s to avoid per-request
// PATH/filesystem scans).
func detectInstalledEditors() map[string]bool {
	detectedEditorsMu.Lock()
	defer detectedEditorsMu.Unlock()
	if detectedEditorsCache != nil && time.Since(detectedEditorsAt) < 60*time.Second {
		cp := make(map[string]bool, len(detectedEditorsCache))
		for k, v := range detectedEditorsCache {
			cp[k] = v
		}
		return cp
	}
	found := make(map[string]bool)
	home, _ := os.UserHomeDir()
	for _, ed := range editorSchemes {
		if isEditorInstalledLocally(ed, home) {
			found[ed.ID] = true
		}
	}
	detectedEditorsCache = found
	detectedEditorsAt = time.Now()
	cp := make(map[string]bool, len(found))
	for k, v := range found {
		cp[k] = v
	}
	return cp
}

func isEditorInstalledLocally(ed editorScheme, home string) bool {
	for _, b := range ed.bins {
		if _, err := exec.LookPath(b); err == nil {
			return true
		}
	}
	switch runtime.GOOS {
	case "windows":
		localAppData := os.Getenv("LOCALAPPDATA")
		programFiles := os.Getenv("ProgramFiles")
		for _, tmpl := range ed.winPaths {
			if strings.Contains(tmpl, "%LOCALAPPDATA%") && localAppData == "" {
				continue
			}
			if strings.Contains(tmpl, "%ProgramFiles%") && programFiles == "" {
				continue
			}
			p := strings.ReplaceAll(tmpl, "%LOCALAPPDATA%", localAppData)
			p = strings.ReplaceAll(p, "%ProgramFiles%", programFiles)
			if p != "" && !strings.Contains(p, "%") {
				if _, err := os.Stat(p); err == nil {
					return true
				}
			}
		}
		if ed.jetbrains != "" {
			var bases []string
			if programFiles != "" {
				bases = append(bases, filepath.Join(programFiles, "JetBrains"))
			}
			if localAppData != "" {
				bases = append(bases,
					filepath.Join(localAppData, "Programs"),
					filepath.Join(localAppData, "JetBrains", "Toolbox", "apps"),
				)
			}
			for _, base := range bases {
				if matches, _ := filepath.Glob(filepath.Join(base, ed.jetbrains+"*")); len(matches) > 0 {
					return true
				}
			}
		}
	case "darwin":
		appDirs := []string{"/Applications"}
		if home != "" {
			appDirs = append(appDirs,
				filepath.Join(home, "Applications"),
				filepath.Join(home, "Applications", "JetBrains Toolbox"),
			)
		}
		for _, dir := range appDirs {
			for _, app := range ed.macApps {
				if _, err := os.Stat(filepath.Join(dir, app)); err == nil {
					return true
				}
			}
			if ed.jetbrains != "" {
				if matches, _ := filepath.Glob(filepath.Join(dir, ed.jetbrains+"*.app")); len(matches) > 0 {
					return true
				}
			}
		}
	case "linux":
		// Snap binaries
		for _, b := range ed.bins {
			if _, err := os.Stat(filepath.Join("/snap/bin", b)); err == nil {
				return true
			}
		}
		// Flatpak exported launchers
		flatpakDirs := []string{"/var/lib/flatpak/exports/bin"}
		if home != "" {
			flatpakDirs = append(flatpakDirs, filepath.Join(home, ".local", "share", "flatpak", "exports", "bin"))
		}
		for _, dir := range flatpakDirs {
			for _, id := range ed.flatpakIDs {
				if _, err := os.Stat(filepath.Join(dir, id)); err == nil {
					return true
				}
			}
		}
		// XDG .desktop entries
		desktopDirs := []string{"/usr/share/applications", "/usr/local/share/applications"}
		if home != "" {
			desktopDirs = append(desktopDirs, filepath.Join(home, ".local", "share", "applications"))
		}
		for _, dir := range desktopDirs {
			for _, f := range ed.desktopFiles {
				if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
					return true
				}
			}
		}
		// JetBrains Toolbox scripts
		if ed.jetbrains != "" && home != "" {
			toolboxDir := filepath.Join(home, ".local", "share", "JetBrains", "Toolbox", "scripts")
			for _, b := range ed.bins {
				if _, err := os.Stat(filepath.Join(toolboxDir, b)); err == nil {
					return true
				}
			}
		}
	}
	return false
}

// resolveEditors computes the full catalog (with enabled/detected metadata)
// and the filtered list of active editors for UI pickers.
// Precedence:
//  1. User-configured Settings.EnabledEditors (when non-empty)
//  2. SLD_EDITORS environment variable (when non-empty)
//  3. Native host auto-detection when not running inside a container
//  4. Full catalog (fallback in containers before the user customizes it)
func (s *Server) resolveEditors(includeDetection bool) (all []editorView, enabled []editorView) {
	enabledSet := make(map[string]bool)
	var customOrder []string
	if s.settings != nil {
		if configured := s.settings.Get().EnabledEditors; len(configured) > 0 {
			for _, id := range configured {
				id = strings.ToLower(strings.TrimSpace(id))
				if isValidEditorID(id) && !enabledSet[id] {
					enabledSet[id] = true
					customOrder = append(customOrder, id)
				}
			}
		}
	}
	if len(enabledSet) == 0 {
		if envIDs := parseEnvEditors(os.Getenv("SLD_EDITORS")); len(envIDs) > 0 {
			for _, id := range envIDs {
				enabledSet[id] = true
				customOrder = append(customOrder, id)
			}
		}
	}

	var detected map[string]bool
	if (includeDetection || len(enabledSet) == 0) && s.opts.Env != nil && !s.opts.Env.InContainer() {
		detected = detectInstalledEditors()
	}

	if len(enabledSet) == 0 && len(detected) > 0 {
		for id := range detected {
			enabledSet[id] = true
		}
	}
	if len(enabledSet) == 0 {
		for _, ed := range editorSchemes {
			enabledSet[ed.ID] = true
		}
	}

	byID := make(map[string]editorView, len(editorSchemes))
	all = make([]editorView, 0, len(editorSchemes))
	for _, ed := range editorSchemes {
		v := editorView{
			ID:       ed.ID,
			Name:     ed.Name,
			Enabled:  enabledSet[ed.ID],
			Detected: detected[ed.ID],
		}
		all = append(all, v)
		byID[ed.ID] = v
	}

	if len(customOrder) > 0 {
		enabled = make([]editorView, 0, len(customOrder))
		for _, id := range customOrder {
			if v, ok := byID[id]; ok {
				enabled = append(enabled, v)
			}
		}
	} else {
		enabled = make([]editorView, 0, len(enabledSet))
		for _, v := range all {
			if v.Enabled {
				enabled = append(enabled, v)
			}
		}
	}
	return all, enabled
}

// handleEditors lists editors: GET /api/system/editors (enabled only) or
// GET /api/system/editors?all=1 (full catalog with enabled/detected flags).
func (s *Server) handleEditors(w http.ResponseWriter, r *http.Request) {
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("all")))
	wantAll := q == "1" || q == "true"
	all, enabled := s.resolveEditors(wantAll)
	if wantAll {
		writeJSON(w, http.StatusOK, all)
		return
	}
	writeJSON(w, http.StatusOK, enabled)
}

// handleOpenEditor returns the link that opens a project folder or file:line in an editor:
// POST /api/system/open-editor {path, editor, line, project} -> {success, url}. The dashboard
// navigates to it.
func (s *Server) handleOpenEditor(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Path    string `json:"path"`
		Editor  string `json:"editor"`
		Line    int    `json:"line"`
		Project string `json:"project"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&body); err != nil || strings.TrimSpace(body.Path) == "" {
		writeError(w, http.StatusBadRequest, "path is required")
		return
	}
	reqPath := strings.TrimSpace(body.Path)
	// Map container-side /app/... or project-relative paths when project is provided.
	if body.Project != "" {
		if projRoot := s.resolveProjectRootByIDOrName(body.Project); projRoot != "" {
			if rel, ok := strings.CutPrefix(reqPath, "/app/"); ok {
				reqPath = filepath.Join(projRoot, filepath.FromSlash(rel))
			} else if rel, ok := strings.CutPrefix(reqPath, "/var/www/html/"); ok {
				reqPath = filepath.Join(projRoot, filepath.FromSlash(rel))
			} else if !filepath.IsAbs(reqPath) {
				reqPath = filepath.Join(projRoot, filepath.FromSlash(reqPath))
			}
		}
	}
	path, err := s.inWorkspace(reqPath)
	if err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	wantedEditor := strings.ToLower(strings.TrimSpace(body.Editor))
	if wantedEditor != "" && !isValidEditorID(wantedEditor) {
		writeError(w, http.StatusBadRequest, "unknown editor id: "+wantedEditor)
		return
	}
	if wantedEditor == "" && s.settings != nil {
		wantedEditor = strings.ToLower(strings.TrimSpace(s.settings.Get().DefaultEditor))
	}
	if wantedEditor == "" {
		_, enabled := s.resolveEditors(false)
		if len(enabled) > 0 {
			wantedEditor = enabled[0].ID
		}
	}
	ed := editorSchemes[0]
	for _, e := range editorSchemes {
		if e.ID == wantedEditor {
			ed = e
			break
		}
	}
	hostPath := path
	if s.opts.Env != nil && s.opts.Env.InContainer() {
		hp, err := s.opts.Env.HostPath(path)
		if err != nil {
			writeError(w, http.StatusBadRequest, "cannot tell where this folder is on your machine: "+err.Error())
			return
		}
		hostPath = hp
	}
	if body.Line < 0 {
		body.Line = 0
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success":   true,
		"url":       editorLinkWithLine(ed, hostPath, body.Line),
		"host_path": hostPath,
	})
}

func (s *Server) resolveProjectRootByIDOrName(projectRef string) string {
	ref := strings.TrimSpace(projectRef)
	if ref == "" {
		return ""
	}
	if p, ok := s.lookup(ref); ok {
		return p.Root
	}
	if results, err := s.scan(false); err == nil {
		for _, res := range results {
			if strings.EqualFold(res.Name, ref) || strings.EqualFold(filepath.Base(res.Root), ref) {
				return res.Root
			}
		}
	}
	return ""
}
