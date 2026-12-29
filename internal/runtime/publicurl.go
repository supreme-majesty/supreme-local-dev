package runtime

import (
	"bufio"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// publicURLKeys are settings in which a framework expects the app's own
// public address, used only to build links, assets, redirects and callbacks.
// URLs of other services (API_URL, VITE_API_URL, ...) are deliberately not
// here: they may be called from inside a container, where the right address
// is the service name, not the public domain.
var publicURLKeys = map[string]bool{
	"APP_URL": true, "ASSET_URL": true, // Laravel
	"DEFAULT_URI": true,                     // Symfony
	"WP_HOME":     true, "WP_SITEURL": true, // WordPress (Bedrock)
	"NEXTAUTH_URL": true, "AUTH_URL": true, // Auth.js / NextAuth
	"NEXT_PUBLIC_SITE_URL": true, "NEXT_PUBLIC_APP_URL": true,
	"NUXT_PUBLIC_SITE_URL": true, "NUXT_SITE_URL": true,
	"PUBLIC_SITE_URL": true, "SITE_URL": true, "ORIGIN": true, // Astro, SvelteKit
}

// envFiles are the env files frameworks read in development, in load order
// (later files override earlier ones).
var envFiles = []string{".env", ".env.development", ".env.local", ".env.development.local"}

var localHosts = map[string]bool{"localhost": true, "127.0.0.1": true, "0.0.0.0": true, "::1": true}

const (
	// ViteAllowedHostsEnv is Vite 6+'s built-in env var for allowing extra
	// hostnames (including leading-dot wildcards like ".test") without editing
	// each project's vite.config.js.
	ViteAllowedHostsEnv = "__VITE_ADDITIONAL_SERVER_ALLOWED_HOSTS"
)

// ViteAllowedHost returns a leading-dot wildcard host pattern (e.g. ".test")
// for a non-localhost domain so Vite 6+ (and Vite-based frameworks like Nuxt,
// SvelteKit, Astro, Laravel+Vite) accepts SLD's custom TLD. Returns "" for
// *.localhost domains, which Vite allows by default.
func ViteAllowedHost(domain string) string {
	d := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(domain)), ".")
	if d == "" || d == "localhost" || strings.HasSuffix(d, ".localhost") {
		return ""
	}
	if i := strings.LastIndex(d, "."); i >= 0 && i+1 < len(d) {
		return "." + d[i+1:]
	}
	return d
}

// PublicURLOverrides returns corrected values for env settings that hold the
// app's own public address but still point where the app was served before
// SLD (localhost:8080, 127.0.0.1:3000, ...) or at its SLD domain with the
// wrong port or scheme. The path of the old value is kept. Tunnels, production
// URLs and ${...} values are left alone.
//
// env is what the app sees; appURL is the URL SLD serves it on; ownHosts are
// the project's SLD domains.
func PublicURLOverrides(env map[string]string, appURL string, ownHosts []string) map[string]string {
	want, err := url.Parse(appURL)
	if err != nil || want.Host == "" {
		return nil
	}
	own := map[string]bool{}
	for _, h := range ownHosts {
		own[strings.ToLower(h)] = true
	}
	var out map[string]string
	localOrOwn := func(value string) bool {
		if value == "" || strings.Contains(value, "${") {
			return false
		}
		got, err := url.Parse(value)
		if err != nil || got.Host == "" || (got.Scheme != "http" && got.Scheme != "https") {
			return false
		}
		host := strings.ToLower(got.Hostname())
		return localHosts[host] || own[host]
	}
	for key, value := range env {
		if !publicURLKeys[key] || !localOrOwn(value) {
			continue
		}
		got, _ := url.Parse(value)
		if origin(got) == origin(want) {
			continue
		}
		if out == nil {
			out = map[string]string{}
		}
		out[key] = want.Scheme + "://" + want.Host + strings.TrimRight(got.EscapedPath(), "/")
	}
	// When HTTPS is terminated at SLD's router, apps that haven't configured
	// TrustProxies can emit http:// asset URLs (blocked as mixed content).
	// Set ASSET_URL (Laravel) / TRUSTED_PROXIES (Symfony) when unset.
	if want.Scheme == "https" {
		if localOrOwn(env["APP_URL"]) && env["ASSET_URL"] == "" {
			if out == nil {
				out = map[string]string{}
			}
			out["ASSET_URL"] = want.Scheme + "://" + want.Host
		}
		if localOrOwn(env["DEFAULT_URI"]) && env["TRUSTED_PROXIES"] == "" {
			if out == nil {
				out = map[string]string{}
			}
			out["TRUSTED_PROXIES"] = "127.0.0.1,REMOTE_ADDR"
		}
	}
	return out
}

var browserPublicPrefixes = []string{
	"NEXT_PUBLIC_",
	"VITE_",
	"NUXT_PUBLIC_",
	"PUBLIC_",
	"REACT_APP_",
}

func isBrowserPublicURLKey(key string) bool {
	if publicURLKeys[key] {
		return false
	}
	if !strings.HasSuffix(key, "_URL") && !strings.HasSuffix(key, "_ORIGIN") && !strings.HasSuffix(key, "_ENDPOINT") {
		return false
	}
	for _, prefix := range browserPublicPrefixes {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}

// SiblingPublicURLOverrides rewrites browser-exposed env vars (NEXT_PUBLIC_*_URL,
// VITE_*_URL, etc.) that still point at a sibling app's local port
// (e.g. http://localhost:3001 or http://localhost:8000/api/v1) to that sibling
// app's SLD URL, preserving any path and query string. Server-only variables
// (like API_URL) and non-local/production URLs are never touched.
func SiblingPublicURLOverrides(env map[string]string, siblingPortToURL map[int]string) map[string]string {
	if len(env) == 0 || len(siblingPortToURL) == 0 {
		return nil
	}
	var out map[string]string
	for key, value := range env {
		if !isBrowserPublicURLKey(key) || value == "" || strings.Contains(value, "${") {
			continue
		}
		got, err := url.Parse(value)
		if err != nil || got.Host == "" || (got.Scheme != "http" && got.Scheme != "https") {
			continue
		}
		if !localHosts[strings.ToLower(got.Hostname())] {
			continue
		}
		portStr := got.Port()
		if portStr == "" {
			continue
		}
		port, err := strconv.Atoi(portStr)
		if err != nil {
			continue
		}
		targetRaw, ok := siblingPortToURL[port]
		if !ok || targetRaw == "" {
			continue
		}
		target, err := url.Parse(targetRaw)
		if err != nil || target.Host == "" || origin(got) == origin(target) {
			continue
		}
		rewritten := target.Scheme + "://" + target.Host + strings.TrimRight(got.EscapedPath(), "/")
		if got.RawQuery != "" {
			rewritten += "?" + got.RawQuery
		}
		if out == nil {
			out = map[string]string{}
		}
		out[key] = rewritten
	}
	return out
}

func origin(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Hostname()) + ":" + port
}

// ReadEnvFiles merges an app directory's development env files.
func ReadEnvFiles(dir string) map[string]string {
	env := map[string]string{}
	for _, name := range envFiles {
		for k, v := range readDotenv(filepath.Join(dir, name)) {
			env[k] = v
		}
	}
	return env
}

// readDotenv reads KEY=VALUE lines of a .env file. It handles comments,
// `export`, and quoted values followed by a comment.
func readDotenv(file string) map[string]string {
	out := map[string]string{}
	f, err := os.Open(file)
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') {
			if end := strings.IndexByte(value[1:], value[0]); end >= 0 {
				value = value[1 : end+1]
			}
		} else if i := strings.Index(value, " #"); i >= 0 {
			value = strings.TrimSpace(value[:i])
		}
		out[strings.TrimSpace(key)] = value
	}
	return out
}
