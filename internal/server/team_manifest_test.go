package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
)

func newTestServer(t *testing.T) (*Server, string, *fakeEngine) {
	t.Helper()
	ws := t.TempDir()
	dataDir := t.TempDir()
	env := hostenv.Host(dataDir)
	auth, _ := newAuth(t)
	fe := &fakeEngine{}
	srv := New(Options{Engine: fe, Env: env, Auth: auth, Workspaces: []string{ws}})
	return srv, ws, fe
}

func TestTeamManifestExportSanitizesSecretsAndSkipsWorktrees(t *testing.T) {
	srv, ws, _ := newTestServer(t)

	// Create a normal configured project with secrets in .env.
	projDir := filepath.Join(ws, "shop")
	if err := os.MkdirAll(filepath.Join(projDir, ".sld"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "Dockerfile"), []byte("FROM nginx:alpine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, ".sld", "config.yaml"), []byte("version: 2\nname: shop\napps:\n  web:\n    runtime: static\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	envContent := "APP_ENV=local\nDB_PASSWORD=super-secret-pw\nAPI_TOKEN=tok_12345\nDATABASE_URL=postgres://admin:topsecret@db:5432/shop\n"
	if err := os.WriteFile(filepath.Join(projDir, ".env"), []byte(envContent), 0o600); err != nil {
		t.Fatal(err)
	}

	// Create a worktree preview that must be excluded from the team manifest.
	wtDir := filepath.Join(ws, "shop--wt-feat-ui")
	if err := os.MkdirAll(filepath.Join(wtDir, ".sld"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtDir, "Dockerfile"), []byte("FROM nginx:alpine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtDir, ".sld", "config.yaml"), []byte("version: 2\nname: shop-wt\napps:\n  web:\n    runtime: static\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtDir, ".sld", worktreeMetaFile), []byte(`{"parent_id":"x","slug":"feat-ui"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// Export JSON
	mux := http.NewServeMux()
	srv.Register(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v2/team/manifest", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		YAML     string       `json:"yaml"`
		Manifest TeamManifest `json:"manifest"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Manifest.Version != 1 {
		t.Fatalf("expected version 1, got %d", resp.Manifest.Version)
	}
	if len(resp.Manifest.Projects) != 1 || resp.Manifest.Projects[0].Folder != "shop" {
		t.Fatalf("expected only 'shop' project (skipping worktree), got %+v", resp.Manifest.Projects)
	}
	defaults := resp.Manifest.Projects[0].EnvDefaults
	if defaults["APP_ENV"] != "local" {
		t.Fatalf("expected APP_ENV=local, got %+v", defaults)
	}
	if _, has := defaults["DB_PASSWORD"]; has {
		t.Fatalf("DB_PASSWORD must not be exported: %+v", defaults)
	}
	if _, has := defaults["API_TOKEN"]; has {
		t.Fatalf("API_TOKEN must not be exported: %+v", defaults)
	}
	if strings.Contains(resp.YAML, "topsecret") || strings.Contains(resp.YAML, "super-secret-pw") {
		t.Fatalf("exported YAML leaked secret:\n%s", resp.YAML)
	}

	// Export raw YAML download
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/api/v2/team/manifest?format=yaml", nil))
	if rec2.Code != http.StatusOK || !strings.Contains(rec2.Header().Get("Content-Disposition"), "sld.team.yaml") {
		t.Fatalf("expected yaml download, got %d headers=%v", rec2.Code, rec2.Header())
	}
}

func TestTeamManifestValidateRejectsUnsafePathsAndRepos(t *testing.T) {
	srv, _, _ := newTestServer(t)
	mux := http.NewServeMux()
	srv.Register(mux)

	badYAML := `
version: 1
projects:
  - name: escape
    folder: ../outside
    repo: file:///etc/passwd
`
	body, _ := json.Marshal(map[string]any{"yaml": badYAML})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v2/team/validate", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var res teamValidateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Valid || len(res.Errors) == 0 {
		t.Fatalf("expected validation failure for traversal path, got %+v", res)
	}
}

func TestTeamManifestApplySeedsMissingEnvAndAutostart(t *testing.T) {
	srv, ws, _ := newTestServer(t)
	projDir := filepath.Join(ws, "billing")
	if err := os.MkdirAll(filepath.Join(projDir, ".sld"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "Dockerfile"), []byte("FROM nginx:alpine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, ".sld", "config.yaml"), []byte("version: 2\nname: billing\napps:\n  web:\n    runtime: static\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, ".env"), []byte("APP_ENV=custom\nEMPTY_KEY=\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	manifestYAML := `
version: 1
name: Core Team
plugins:
  - unknown-plugin
projects:
  - name: billing
    folder: billing
    autostart: true
    env_defaults:
      APP_ENV: local
      EMPTY_KEY: filled-val
      MAIL_PORT: "1025"
`
	mux := http.NewServeMux()
	srv.Register(mux)

	// Validate first
	valBody, _ := json.Marshal(map[string]any{"yaml": manifestYAML})
	valRec := httptest.NewRecorder()
	mux.ServeHTTP(valRec, httptest.NewRequest(http.MethodPost, "/api/v2/team/validate", bytes.NewReader(valBody)))
	var valRes teamValidateResponse
	if err := json.Unmarshal(valRec.Body.Bytes(), &valRes); err != nil {
		t.Fatal(err)
	}
	if !valRes.Valid || len(valRes.Projects) != 1 || len(valRes.Projects[0].MissingEnvKeys) != 2 {
		t.Fatalf("unexpected validation plan: %+v", valRes)
	}

	// Apply
	applyBody, _ := json.Marshal(map[string]any{
		"yaml":               manifestYAML,
		"install_plugins":    true,
		"clone_missing":      false,
		"apply_env_defaults": true,
		"apply_autostart":    true,
	})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v2/team/apply", bytes.NewReader(applyBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var applyRes teamApplyResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &applyRes); err != nil {
		t.Fatal(err)
	}
	if applyRes.Failed != 0 || applyRes.Applied < 2 {
		t.Fatalf("unexpected apply result: %+v", applyRes)
	}

	// Verify existing APP_ENV=custom was preserved, EMPTY_KEY was filled, and MAIL_PORT=1025 was added.
	rawEnv, err := os.ReadFile(filepath.Join(projDir, ".env"))
	if err != nil {
		t.Fatal(err)
	}
	envText := string(rawEnv)
	if !strings.Contains(envText, "APP_ENV=custom") || !strings.Contains(envText, "EMPTY_KEY=filled-val") || !strings.Contains(envText, "MAIL_PORT=1025") {
		t.Fatalf("unexpected .env content:\n%s", envText)
	}
	ident, err := srv.opts.Env.ProjectIdentity(projDir)
	if err != nil {
		t.Fatal(err)
	}
	if !srv.settings.Get().Autostart[ident.ID] {
		t.Fatalf("expected autostart to be enabled for %s", ident.ID)
	}

	// Verify env_profile application when a saved profile exists.
	profDir := srv.envProfilesDir(ident.ID)
	if err := os.MkdirAll(profDir, 0o700); err != nil {
		t.Fatal(err)
	}
	profDisk, _ := json.Marshal(envProfileDisk{ID: "staging", Name: "staging", Content: "APP_ENV=staging\n"})
	if err := os.WriteFile(filepath.Join(profDir, "staging.json"), profDisk, 0o600); err != nil {
		t.Fatal(err)
	}
	profManifest := "version: 1\nprojects:\n  - name: billing\n    folder: billing\n    env_profile: staging\n"
	profBody, _ := json.Marshal(map[string]any{"yaml": profManifest, "install_plugins": false, "clone_missing": false})
	recProf := httptest.NewRecorder()
	mux.ServeHTTP(recProf, httptest.NewRequest(http.MethodPost, "/api/v2/team/apply", bytes.NewReader(profBody)))
	if recProf.Code != http.StatusOK {
		t.Fatalf("env_profile apply status=%d body=%s", recProf.Code, recProf.Body.String())
	}
	afterProf, _ := os.ReadFile(filepath.Join(projDir, ".env"))
	if strings.TrimSpace(string(afterProf)) != "APP_ENV=staging" {
		t.Fatalf("expected .env updated by env_profile, got %q", string(afterProf))
	}
}
