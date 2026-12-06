package server

// Container & Dependency Security Radar: audits project files for exposed
// secrets / missing .gitignore rules, inspects live Docker containers for
// privileged mode, Docker socket mounts, 0.0.0.0 DB ports, and EOL base images,
// and parses lockfiles (composer.lock, package-lock.json, go.mod,
// requirements.txt) with optional live OSV.dev batch CVE lookup.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
)

const defaultOSVBatchURL = "https://api.osv.dev/v1/querybatch"

// SecurityFinding is one actionable issue surfaced by the Security Radar.
type SecurityFinding struct {
	ID          string `json:"id"`
	Severity    string `json:"severity"` // critical | high | medium | low | info
	Category    string `json:"category"` // secrets | container | dependencies | runtime | git
	ProjectID   string `json:"project_id,omitempty"`
	ProjectName string `json:"project_name,omitempty"`
	Target      string `json:"target"`
	Title       string `json:"title"`
	Detail      string `json:"detail"`
	Remediation string `json:"remediation"`
	CVE         string `json:"cve,omitempty"`
}

type securityRadarSummary struct {
	Score           int `json:"score"` // 0-100
	Critical        int `json:"critical"`
	High            int `json:"high"`
	Medium          int `json:"medium"`
	Low             int `json:"low"`
	Info            int `json:"info"`
	ProjectsScanned int `json:"projects_scanned"`
	PackagesScanned int `json:"packages_scanned"`
	Containers      int `json:"containers_scanned"`
}

type securityRadarResponse struct {
	ScannedAt  time.Time            `json:"scanned_at"`
	OnlineCVE  bool                 `json:"online_cve"`
	OSVWarning string               `json:"osv_warning,omitempty"`
	Summary    securityRadarSummary `json:"summary"`
	Findings   []SecurityFinding    `json:"findings"`
}

type parsedDep struct {
	ProjectID   string
	ProjectName string
	Ecosystem   string // Packagist | npm | Go | PyPI
	Name        string
	Version     string
	SourceFile  string
}

var (
	liveSecretPatternRe = regexp.MustCompile(`(?s)(-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----|sk_live_[A-Za-z0-9]{10,}|ghp_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|AKIA[0-9A-Z]{16})`)
	goModRequireRe      = regexp.MustCompile(`^\s*([a-zA-Z0-9.\-_/]+)\s+(v[0-9]+\.[0-9]+\.[0-9]+[^\s]*)`)
	reqTxtPinRe         = regexp.MustCompile(`^\s*([A-Za-z0-9_.\-]+)\s*==\s*([A-Za-z0-9_.\-]+)`)
)

func (s *Server) registerSecurityRadar(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/security/radar", s.handleSecurityRadar)
}

func (s *Server) handleSecurityRadar(w http.ResponseWriter, r *http.Request) {
	projectFilter := strings.TrimSpace(r.URL.Query().Get("project"))
	online := queryBoolDefault(r, "online", false)
	resp := s.runSecurityRadar(r.Context(), projectFilter, online)
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) runSecurityRadar(ctx context.Context, projectFilter string, onlineCVE bool) securityRadarResponse {
	findings := []SecurityFinding{}
	seenID := map[string]bool{}
	add := func(f SecurityFinding) {
		if f.ID == "" {
			f.ID = fmt.Sprintf("%s:%s:%s:%s", f.Category, f.ProjectID, f.Target, f.Title)
		}
		if seenID[f.ID] {
			return
		}
		seenID[f.ID] = true
		findings = append(findings, f)
	}

	scanned, _ := s.scan(false)
	allContainers, _ := s.opts.Engine.ListAllContainers(ctx)

	// Map project ID -> live containers.
	contByProj := map[string][]*reconcileContainerRef{}
	for _, c := range allContainers {
		pid := c.Labels[docker.LabelProject]
		contByProj[pid] = append(contByProj[pid], &reconcileContainerRef{
			ID:    c.ID,
			Name:  c.Name,
			Image: c.Image,
			State: c.State,
		})
	}

	// Track active running Share tunnels so we can warn when APP_DEBUG=true is publicly exposed.
	tunneledNames := map[string]bool{}
	for _, c := range allContainers {
		if c.State == "running" {
			if site := strings.ToLower(strings.TrimSpace(c.Labels[shareLabel])); site != "" {
				tunneledNames[site] = true
			}
		}
	}

	var allDeps []parsedDep
	projectsScanned := 0
	containersScanned := 0

	for _, p := range scanned {
		ident, err := s.opts.Env.ProjectIdentity(p.Root)
		if err != nil {
			continue
		}
		pid := ident.ID
		if projectFilter != "" && pid != projectFilter && !strings.EqualFold(p.Name, projectFilter) {
			continue
		}
		projectsScanned++

		// 1. Check tracked files for hardcoded live secrets / private keys.
		for _, rel := range []string{".env.example", "compose.yaml", "docker-compose.yml", ".sld/config.yaml"} {
			full := filepath.Join(p.Root, filepath.FromSlash(rel))
			raw, err := os.ReadFile(full)
			if err != nil || len(raw) > 512<<10 {
				continue
			}
			if liveSecretPatternRe.Match(raw) {
				add(SecurityFinding{
					Severity:    "critical",
					Category:    "secrets",
					ProjectID:   pid,
					ProjectName: p.Name,
					Target:      rel,
					Title:       "Live secret or private key in tracked file",
					Detail:      fmt.Sprintf("%s appears to contain a live API key (Stripe/AWS/GitHub) or PEM private key.", rel),
					Remediation: "Remove the credential from tracked files, rotate the exposed key, and store team secrets in .sld/vault.enc.",
				})
			}
		}

		// 2. Check .gitignore when .env exists inside a Git repo.
		if _, err := os.Stat(filepath.Join(p.Root, ".git")); err == nil {
			if _, envErr := os.Stat(filepath.Join(p.Root, ".env")); envErr == nil {
				giRaw, _ := os.ReadFile(filepath.Join(p.Root, ".gitignore"))
				if !gitignoreIgnoresEnv(string(giRaw)) {
					add(SecurityFinding{
						Severity:    "high",
						Category:    "git",
						ProjectID:   pid,
						ProjectName: p.Name,
						Target:      ".gitignore",
						Title:       ".env is not ignored in .gitignore",
						Detail:      "Project has a .env file and a .git repository, but .gitignore does not contain a .env rule.",
						Remediation: "Add `.env` to .gitignore immediately and seal shared development secrets into .sld/vault.enc.",
					})
				}
			}
		}

		// 3. Check .env for APP_DEBUG=true with public share tunnel or weak DB passwords.
		if envVars, _, hasEnv, _ := readProjectEnvVars(p.Root, ".env"); hasEnv {
			envMap := map[string]string{}
			for _, ev := range envVars {
				envMap[ev.Key] = ev.Value
			}
			if strings.EqualFold(envMap["APP_DEBUG"], "true") && (tunneledNames[strings.ToLower(p.Name)] || tunneledNames[strings.ToLower(pid)]) {
				add(SecurityFinding{
					Severity:    "high",
					Category:    "secrets",
					ProjectID:   pid,
					ProjectName: p.Name,
					Target:      ".env (APP_DEBUG)",
					Title:       "APP_DEBUG=true on a publicly tunneled project",
					Detail:      "Stack traces and environment variables can leak to external visitors while a Share tunnel is configured.",
					Remediation: "Set APP_DEBUG=false before sharing this project over a public tunnel.",
				})
			}
		}

		// 4. Inspect project containers for EOL images, privileged mode, docker.sock mounts, and 0.0.0.0 DB bindings.
		for _, c := range contByProj[pid] {
			containersScanned++
			if sev, title, rem := checkImageEOL(c.Image); sev != "" {
				add(SecurityFinding{
					Severity:    sev,
					Category:    "runtime",
					ProjectID:   pid,
					ProjectName: p.Name,
					Target:      c.Image,
					Title:       title,
					Detail:      fmt.Sprintf("Container %s runs %s.", c.Name, c.Image),
					Remediation: rem,
				})
			}
			if c.State == "running" {
				if info, iErr := s.opts.Engine.InspectContainer(ctx, c.ID); iErr == nil && info.ContainerJSONBase != nil && info.HostConfig != nil {
					if info.HostConfig.Privileged {
						add(SecurityFinding{
							Severity:    "critical",
							Category:    "container",
							ProjectID:   pid,
							ProjectName: p.Name,
							Target:      c.Name,
							Title:       "Container running in privileged mode",
							Detail:      fmt.Sprintf("Container %s has HostConfig.Privileged=true, granting full host kernel access.", c.Name),
							Remediation: "Remove `privileged: true` from compose.yaml and grant only minimal Linux capabilities if needed.",
						})
					}
					for _, b := range info.HostConfig.Binds {
						if strings.Contains(b, "docker.sock") {
							add(SecurityFinding{
								Severity:    "high",
								Category:    "container",
								ProjectID:   pid,
								ProjectName: p.Name,
								Target:      c.Name,
								Title:       "Docker socket mounted inside project container",
								Detail:      fmt.Sprintf("Container %s mounts docker.sock (%s), allowing root-equivalent container escape.", c.Name, b),
								Remediation: "Remove /var/run/docker.sock mount from application containers.",
							})
						}
					}
					if dbEngine(c.Image) != "" || isRedisImage(c.Image) {
						for portSpec, bindings := range info.HostConfig.PortBindings {
							for _, b := range bindings {
								if b.HostIP == "" || b.HostIP == "0.0.0.0" || b.HostIP == "::" {
									add(SecurityFinding{
										Severity:    "medium",
										Category:    "container",
										ProjectID:   pid,
										ProjectName: p.Name,
										Target:      c.Name + " (" + string(portSpec) + ")",
										Title:       "Database/cache port exposed on all interfaces (0.0.0.0)",
										Detail:      fmt.Sprintf("Container %s exposes %s on %s:%s instead of loopback 127.0.0.1.", c.Name, portSpec, b.HostIP, b.HostPort),
										Remediation: "Bind host ports to 127.0.0.1 (e.g. `127.0.0.1:3306:3306`) so LAN peers cannot reach local data stores.",
									})
								}
							}
						}
					}
				}
			}
		}

		// 5. Parse project lockfiles & check offline EOL frameworks + queue for optional OSV.dev batch CVE lookup.
		deps := parseProjectLockfiles(pid, p.Name, p.Root)
		allDeps = append(allDeps, deps...)
		for _, d := range deps {
			if f := checkOfflineDependencyRule(d); f != nil {
				add(*f)
			}
		}
	}

	// Optional live OSV.dev batch CVE lookup (opt-in via ?online=1).
	osvWarning := ""
	if onlineCVE && len(allDeps) > 0 {
		cveFindings, warn := s.queryOSVBatch(ctx, allDeps)
		osvWarning = warn
		for _, f := range cveFindings {
			add(f)
		}
	}

	// Sort findings by severity (critical -> high -> medium -> low -> info).
	sevOrder := map[string]int{"critical": 0, "high": 1, "medium": 2, "low": 3, "info": 4}
	sort.Slice(findings, func(i, j int) bool {
		if sevOrder[findings[i].Severity] != sevOrder[findings[j].Severity] {
			return sevOrder[findings[i].Severity] < sevOrder[findings[j].Severity]
		}
		if findings[i].ProjectName != findings[j].ProjectName {
			return findings[i].ProjectName < findings[j].ProjectName
		}
		return findings[i].Title < findings[j].Title
	})

	sum := securityRadarSummary{
		Score:           100,
		ProjectsScanned: projectsScanned,
		PackagesScanned: len(allDeps),
		Containers:      containersScanned,
	}
	for _, f := range findings {
		switch f.Severity {
		case "critical":
			sum.Critical++
			sum.Score -= 20
		case "high":
			sum.High++
			sum.Score -= 10
		case "medium":
			sum.Medium++
			sum.Score -= 4
		case "low":
			sum.Low++
			sum.Score -= 1
		default:
			sum.Info++
		}
	}
	if sum.Score < 0 {
		sum.Score = 0
	}

	return securityRadarResponse{
		ScannedAt:  time.Now().UTC(),
		OnlineCVE:  onlineCVE,
		OSVWarning: osvWarning,
		Summary:    sum,
		Findings:   findings,
	}
}

type reconcileContainerRef struct {
	ID, Name, Image, State string
}

func gitignoreIgnoresEnv(content string) bool {
	for _, line := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(line)
		if t == ".env" || t == "/.env" || t == "*.env" || t == ".env*" || t == "**/.env" {
			return true
		}
	}
	return false
}

func checkImageEOL(image string) (severity, title, remediation string) {
	low := strings.ToLower(strings.TrimSpace(image))
	if low == "" {
		return "", "", ""
	}
	base := path.Base(low)
	refNoDigest, digest, hasDigest := strings.Cut(base, "@")
	repo, tag, hasTag := strings.Cut(refNoDigest, ":")
	if !hasTag {
		if hasDigest && digest != "" {
			return "", "", "" // digest-pinned image
		}
		return "low", "Unpinned container image tag (implicit :latest)", "Pin an explicit major.minor image tag to prevent unexpected upgrades."
	}
	if tag == "latest" && !hasDigest {
		return "low", "Container uses mutable :latest tag", "Pin an explicit version tag (e.g. php:8.4, node:22-bookworm-slim) for reproducible builds."
	}
	verPrefix := strings.SplitN(tag, "-", 2)[0]
	parts := strings.Split(verPrefix, ".")
	major, majorErr := strconv.Atoi(parts[0])
	if majorErr != nil || major <= 0 {
		return "", "", "" // non-numeric tag (e.g. fpm-alpine)
	}
	minor := 0
	if len(parts) > 1 {
		minor, _ = strconv.Atoi(parts[1])
	}

	switch {
	case (repo == "php" || repo == "sld-php") && (major < 8 || (major == 8 && minor <= 1)):
		return "high", fmt.Sprintf("End-of-life PHP runtime (%s)", tag), "Upgrade to PHP 8.3 or 8.4 in the project's Runtime & Debugging card."
	case repo == "node" && major <= 18:
		return "medium", fmt.Sprintf("End-of-life Node.js runtime (%s)", tag), "Upgrade to Node 20 or 22 LTS in the project's Runtime & Debugging card."
	case repo == "python" && major == 3 && minor > 0 && minor <= 9:
		return "medium", fmt.Sprintf("End-of-life Python runtime (%s)", tag), "Upgrade to Python 3.12 or 3.13 in .sld/config.yaml."
	case repo == "mysql" && major == 5:
		return "high", fmt.Sprintf("End-of-life MySQL %s database", tag), "Upgrade to MySQL 8.0/8.4 or MariaDB 11.4."
	case repo == "postgres" && major <= 13:
		return "medium", fmt.Sprintf("Outdated PostgreSQL %s database", tag), "Upgrade to PostgreSQL 16 or 17."
	}
	return "", "", ""
}

func parseProjectLockfiles(projectID, projectName, root string) []parsedDep {
	var out []parsedDep
	const maxPerProject = 80

	// 1. composer.lock (Packagist)
	if raw, err := os.ReadFile(filepath.Join(root, "composer.lock")); err == nil && len(raw) < 12<<20 {
		var lock struct {
			Packages []struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			} `json:"packages"`
		}
		if json.Unmarshal(raw, &lock) == nil {
			for _, pkg := range lock.Packages {
				if pkg.Name == "" || pkg.Version == "" || !strings.Contains(pkg.Name, "/") {
					continue
				}
				out = append(out, parsedDep{
					ProjectID:   projectID,
					ProjectName: projectName,
					Ecosystem:   "Packagist",
					Name:        pkg.Name,
					Version:     strings.TrimPrefix(pkg.Version, "v"),
					SourceFile:  "composer.lock",
				})
				if len(out) >= maxPerProject {
					return out
				}
			}
		}
	}

	// 2. package-lock.json (npm — direct/top-level node_modules packages)
	if raw, err := os.ReadFile(filepath.Join(root, "package-lock.json")); err == nil && len(raw) < 20<<20 {
		var lock struct {
			Packages map[string]struct {
				Version string `json:"version"`
				Dev     bool   `json:"dev"`
			} `json:"packages"`
		}
		if json.Unmarshal(raw, &lock) == nil {
			keys := make([]string, 0, len(lock.Packages))
			for k := range lock.Packages {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				pkg := lock.Packages[k]
				if !strings.HasPrefix(k, "node_modules/") || pkg.Version == "" || pkg.Dev {
					continue
				}
				name := strings.TrimPrefix(k, "node_modules/")
				if strings.Contains(name, "node_modules/") {
					continue // skip deeply nested duplicates
				}
				out = append(out, parsedDep{
					ProjectID:   projectID,
					ProjectName: projectName,
					Ecosystem:   "npm",
					Name:        name,
					Version:     pkg.Version,
					SourceFile:  "package-lock.json",
				})
				if len(out) >= maxPerProject {
					return out
				}
			}
		}
	}

	// 3. go.mod (Go)
	if raw, err := os.ReadFile(filepath.Join(root, "go.mod")); err == nil && len(raw) < 2<<20 {
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.Contains(line, "// indirect") {
				continue
			}
			m := goModRequireRe.FindStringSubmatch(line)
			if len(m) == 3 {
				out = append(out, parsedDep{
					ProjectID:   projectID,
					ProjectName: projectName,
					Ecosystem:   "Go",
					Name:        m[1],
					Version:     m[2],
					SourceFile:  "go.mod",
				})
				if len(out) >= maxPerProject {
					return out
				}
			}
		}
	}

	// 4. requirements.txt (PyPI)
	if raw, err := os.ReadFile(filepath.Join(root, "requirements.txt")); err == nil && len(raw) < 1<<20 {
		for _, line := range strings.Split(string(raw), "\n") {
			m := reqTxtPinRe.FindStringSubmatch(line)
			if len(m) == 3 {
				out = append(out, parsedDep{
					ProjectID:   projectID,
					ProjectName: projectName,
					Ecosystem:   "PyPI",
					Name:        m[1],
					Version:     m[2],
					SourceFile:  "requirements.txt",
				})
				if len(out) >= maxPerProject {
					return out
				}
			}
		}
	}

	return out
}

func checkOfflineDependencyRule(d parsedDep) *SecurityFinding {
	parts := strings.Split(strings.TrimPrefix(d.Version, "v"), ".")
	major, _ := strconv.Atoi(parts[0])
	switch {
	case d.Ecosystem == "Packagist" && d.Name == "laravel/framework" && major > 0 && major < 10:
		return &SecurityFinding{
			Severity:    "high",
			Category:    "dependencies",
			ProjectID:   d.ProjectID,
			ProjectName: d.ProjectName,
			Target:      d.Name + "@" + d.Version,
			Title:       "End-of-life Laravel framework version",
			Detail:      fmt.Sprintf("%s pins laravel/framework %s which no longer receives security fixes.", d.SourceFile, d.Version),
			Remediation: "Upgrade laravel/framework to Laravel 11 or 12 via composer.",
		}
	case d.Ecosystem == "npm" && d.Name == "next" && major > 0 && major < 14:
		return &SecurityFinding{
			Severity:    "medium",
			Category:    "dependencies",
			ProjectID:   d.ProjectID,
			ProjectName: d.ProjectName,
			Target:      d.Name + "@" + d.Version,
			Title:       "Outdated Next.js major version",
			Detail:      fmt.Sprintf("%s pins next@%s; older Next.js releases miss recent middleware and SSR security patches.", d.SourceFile, d.Version),
			Remediation: "Upgrade `next` to the latest 14.x or 15.x release.",
		}
	}
	return nil
}

func (s *Server) queryOSVBatch(ctx context.Context, deps []parsedDep) ([]SecurityFinding, string) {
	endpoint := s.osvEndpointURL
	if endpoint == "" {
		endpoint = defaultOSVBatchURL
	}
	const maxTotal = 300
	const batchSize = 100
	if len(deps) > maxTotal {
		deps = deps[:maxTotal]
	}
	type osvPkg struct {
		Name      string `json:"name"`
		Ecosystem string `json:"ecosystem"`
	}
	type osvQuery struct {
		Version string `json:"version"`
		Package osvPkg `json:"package"`
	}

	var out []SecurityFinding
	for start := 0; start < len(deps); start += batchSize {
		end := start + batchSize
		if end > len(deps) {
			end = len(deps)
		}
		chunk := deps[start:end]
		reqBody := struct {
			Queries []osvQuery `json:"queries"`
		}{
			Queries: make([]osvQuery, len(chunk)),
		}
		for i, d := range chunk {
			reqBody.Queries[i] = osvQuery{
				Version: d.Version,
				Package: osvPkg{Name: d.Name, Ecosystem: d.Ecosystem},
			}
		}
		payload, err := json.Marshal(reqBody)
		if err != nil {
			return out, err.Error()
		}

		qctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		req, err := http.NewRequestWithContext(qctx, http.MethodPost, endpoint, bytes.NewReader(payload))
		if err != nil {
			cancel()
			return out, err.Error()
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			cancel()
			return out, "OSV.dev unreachable (showing local checks only): " + err.Error()
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		statusCode := resp.StatusCode
		_ = resp.Body.Close()
		cancel()
		if statusCode >= 400 {
			return out, fmt.Sprintf("OSV.dev returned HTTP %d (showing local checks only)", statusCode)
		}
		if readErr != nil {
			return out, readErr.Error()
		}
		var parsed struct {
			Results []struct {
				Vulns []struct {
					ID       string `json:"id"`
					Modified string `json:"modified"`
				} `json:"vulns"`
			} `json:"results"`
		}
		if err := json.Unmarshal(raw, &parsed); err != nil {
			return out, "invalid OSV.dev response"
		}

		for i, res := range parsed.Results {
			if i >= len(chunk) || len(res.Vulns) == 0 {
				continue
			}
			d := chunk[i]
			ids := make([]string, 0, len(res.Vulns))
			for _, v := range res.Vulns {
				if v.ID != "" {
					ids = append(ids, v.ID)
				}
				if len(ids) >= 3 {
					break
				}
			}
			sev := "high"
			if len(res.Vulns) >= 3 {
				sev = "critical"
			}
			out = append(out, SecurityFinding{
				Severity:    sev,
				Category:    "dependencies",
				ProjectID:   d.ProjectID,
				ProjectName: d.ProjectName,
				Target:      fmt.Sprintf("%s@%s (%s)", d.Name, d.Version, d.Ecosystem),
				Title:       fmt.Sprintf("Known vulnerability in %s (%d advisory/ies)", d.Name, len(res.Vulns)),
				Detail:      fmt.Sprintf("Detected in %s. Advisories: %s.", d.SourceFile, strings.Join(ids, ", ")),
				Remediation: fmt.Sprintf("Update %s to a patched version and review https://osv.dev/vulnerability/%s.", d.Name, ids[0]),
				CVE:         ids[0],
			})
		}
	}
	return out, ""
}

