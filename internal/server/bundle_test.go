package server

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
)

func setupBundleTestServer(t *testing.T) (*Server, *http.ServeMux, string, string) {
	t.Helper()
	ws := t.TempDir()
	projDir := filepath.Join(ws, "shop-app")
	if err := os.MkdirAll(filepath.Join(projDir, ".sld"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfgYAML := "version: 2\nname: shop-app\ndomain:\n  name: shop-app.test\napps:\n  web:\n    runtime: static\n"
	if err := os.WriteFile(filepath.Join(projDir, ".sld", "config.yaml"), []byte(cfgYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "Dockerfile"), []byte("FROM scratch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	envContent := "APP_NAME=ShopApp\nDB_PASSWORD=supersecretpassword123\nSTRIPE_SECRET=sk_live_verysecret\nAPP_URL=http://shop-app.test\n"
	if err := os.WriteFile(filepath.Join(projDir, ".env"), []byte(envContent), 0o644); err != nil {
		t.Fatal(err)
	}

	dataDir := t.TempDir()
	env := hostenv.Host(dataDir)
	auth, _ := newAuth(t)
	srv := New(Options{
		Engine:     &fakeEngine{},
		Env:        env,
		Auth:       auth,
		Workspaces: []string{ws},
		Version:    "test",
	})
	mux := http.NewServeMux()
	srv.Register(mux)

	id, err := env.ProjectIdentity(projDir)
	if err != nil {
		t.Fatal(err)
	}
	return srv, mux, id.ID, projDir
}

func TestProjectBundleExportRedactsSecretsAndRoundTrips(t *testing.T) {
	srv, mux, projID, projDir := setupBundleTestServer(t)

	// Seed a saved request with a webhook secret.
	if _, err := srv.savedReqs.upsert(SavedRequest{
		Name:    "Stripe Webhook",
		Project: "shop-app",
		Host:    "shop-app.test",
		Method:  "POST",
		URI:     "/webhooks/stripe",
		Sign:    &WebhookSignConfig{Provider: "stripe", Secret: "whsec_topsecret"},
	}); err != nil {
		t.Fatal(err)
	}

	// Seed a schedule for this project.
	if _, err := srv.schedules.upsert(Schedule{
		Name:      "Nightly DB Backup",
		Enabled:   true,
		Cron:      "0 2 * * *",
		Kind:      "db_checkpoint",
		ProjectID: projID,
	}, time.Now()); err != nil {
		t.Fatal(err)
	}

	// Seed a fake DB checkpoint (.sql.gz + .json).
	cpDir := srv.checkpointDir(projID)
	if err := os.MkdirAll(cpDir, 0o700); err != nil {
		t.Fatal(err)
	}
	cpID := "20261201-120000-abcdef"
	var sqlGz bytes.Buffer
	zw := gzip.NewWriter(&sqlGz)
	_, _ = zw.Write([]byte("CREATE TABLE items (id INT);\n"))
	_ = zw.Close()
	if err := os.WriteFile(filepath.Join(cpDir, cpID+".sql.gz"), sqlGz.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	cpMeta := Checkpoint{
		ID:        cpID,
		Container: "sld-shop-db",
		Engine:    "mysql",
		Database:  "shop",
		CreatedAt: time.Now().UTC(),
		Size:      int64(sqlGz.Len()),
	}
	metaRaw, _ := json.MarshalIndent(cpMeta, "", "  ")
	if err := os.WriteFile(filepath.Join(cpDir, cpID+".json"), metaRaw, 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Export bundle
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v2/projects/"+projID+"/bundle?include_db=1", nil)
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("export status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/gzip" {
		t.Fatalf("content-type = %q, want application/gzip", ct)
	}
	bundleBytes := rec.Body.Bytes()

	// Inspect tar entries & verify secrets are NEVER exported.
	gz, err := gzip.NewReader(bytes.NewReader(bundleBytes))
	if err != nil {
		t.Fatalf("gzip open: %v", err)
	}
	tr := tar.NewReader(gz)
	files := map[string][]byte{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("tar next: %v", err)
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			t.Fatalf("tar read %s: %v", hdr.Name, err)
		}
		files[hdr.Name] = data
	}
	_ = gz.Close()

	for _, want := range []string{
		bundleEntryManifest,
		bundleEntryConfig,
		bundleEntryEnvExample,
		bundleEntrySavedRequests,
		bundleEntrySchedules,
		bundleEntryDBMeta,
		bundleEntryDBDump,
	} {
		if _, ok := files[want]; !ok {
			t.Fatalf("missing expected bundle entry %q", want)
		}
	}
	if strings.Contains(string(files[bundleEntryEnvExample]), "supersecretpassword123") ||
		strings.Contains(string(files[bundleEntryEnvExample]), "sk_live_verysecret") {
		t.Fatalf("env.example leaked secrets: %s", string(files[bundleEntryEnvExample]))
	}
	if strings.Contains(string(files[bundleEntrySavedRequests]), "whsec_topsecret") {
		t.Fatalf("saved-requests.json leaked webhook secret: %s", string(files[bundleEntrySavedRequests]))
	}

	// 2. Dry-run import via multipart upload into a fresh second project
	targetDir := filepath.Join(filepath.Dir(projDir), "shop-clone")
	if err := os.MkdirAll(filepath.Join(targetDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(targetDir, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(targetDir, ".sld"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(targetDir, "Dockerfile"), []byte("FROM scratch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(targetDir, "index.html"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(targetDir, ".env"), []byte("DB_PASSWORD=clone-live-secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _ = srv.scan(true)
	cloneID, err := srv.opts.Env.ProjectIdentity(targetDir)
	if err != nil {
		t.Fatal(err)
	}

	makeUploadReq := func(url string) *http.Request {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		part, err := mw.CreateFormFile("file", "shop-bundle.tar.gz")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = part.Write(bundleBytes)
		_ = mw.Close()
		r := httptest.NewRequest(http.MethodPost, url, &body)
		r.Header.Set("Content-Type", mw.FormDataContentType())
		return r
	}

	dryRec := httptest.NewRecorder()
	mux.ServeHTTP(dryRec, makeUploadReq("/api/v2/projects/"+cloneID.ID+"/bundle/import?dry_run=1"))
	if dryRec.Code != http.StatusOK {
		t.Fatalf("dry-run status = %d, body = %s", dryRec.Code, dryRec.Body.String())
	}
	var dryRes BundleImportResult
	if err := json.Unmarshal(dryRec.Body.Bytes(), &dryRes); err != nil {
		t.Fatal(err)
	}
	if !dryRes.Preview || !dryRes.ConfigPresent || !dryRes.EnvExamplePresent || dryRes.SavedReqCount != 1 || dryRes.ScheduleCount != 1 || dryRes.DBCheckpoint == nil {
		t.Fatalf("unexpected dry-run result: %+v", dryRes)
	}

	// 3. Real import into clone project
	impRec := httptest.NewRecorder()
	mux.ServeHTTP(impRec, makeUploadReq("/api/v2/projects/"+cloneID.ID+"/bundle/import?restore_config=1&restore_env_example=1&restore_requests=1&restore_schedules=1&restore_db=1"))
	if impRec.Code != http.StatusOK {
		t.Fatalf("import status = %d, body = %s", impRec.Code, impRec.Body.String())
	}
	var impRes BundleImportResult
	if err := json.Unmarshal(impRec.Body.Bytes(), &impRes); err != nil {
		t.Fatal(err)
	}
	if impRes.Preview || impRes.ImportedCPID == "" {
		t.Fatalf("unexpected import result: %+v", impRes)
	}

	// Live .env must NOT have been overwritten!
	liveEnv, err := os.ReadFile(filepath.Join(targetDir, ".env"))
	if err != nil || string(liveEnv) != "DB_PASSWORD=clone-live-secret\n" {
		t.Fatalf("live .env was modified: %q (err=%v)", string(liveEnv), err)
	}
	// .env.example & .sld/config.yaml should exist.
	if _, err := os.Stat(filepath.Join(targetDir, ".env.example")); err != nil {
		t.Fatalf("missing restored .env.example: %v", err)
	}
	if _, err := os.Stat(filepath.Join(targetDir, ".sld", "config.yaml")); err != nil {
		t.Fatalf("missing restored .sld/config.yaml: %v", err)
	}
	// Imported schedule must be bound to cloneID and paused (Enabled: false).
	foundCloneSched := false
	for _, sc := range srv.schedules.list(time.Now()) {
		if sc.ProjectID == cloneID.ID && sc.Name == "Nightly DB Backup" {
			foundCloneSched = true
			if sc.Enabled {
				t.Fatal("imported schedule must default to disabled/paused")
			}
		}
	}
	if !foundCloneSched {
		t.Fatal("imported schedule not found for clone project")
	}
	// Imported DB checkpoint must be listed for cloneID.
	cps := srv.listCheckpoints(cloneID.ID)
	if len(cps) != 1 || cps[0].ID != impRes.ImportedCPID {
		t.Fatalf("expected 1 imported checkpoint for clone, got %+v", cps)
	}
}

func TestProjectBundleImportRejectsPathTraversal(t *testing.T) {
	_, mux, projID, _ := setupBundleTestServer(t)

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	data := []byte("evil")
	_ = tw.WriteHeader(&tar.Header{Name: "../../etc/passwd", Mode: 0o644, Size: int64(len(data))})
	_, _ = tw.Write(data)
	_ = tw.Close()
	_ = gz.Close()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v2/projects/"+projID+"/bundle/import", &buf)
	req.Header.Set("Content-Type", "application/gzip")
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for path traversal archive, got %d (%s)", rec.Code, rec.Body.String())
	}
}


func TestProjectBundleImportValidatesSchedulesAndSynthesizesDBMeta(t *testing.T) {
	srv, mux, projID, _ := setupBundleTestServer(t)

	// Build a bundle with a disallowed docker_prune schedule, a valid project_task schedule,
	// and a db-checkpoint.sql.gz without db-checkpoint.json.
	var sqlGz bytes.Buffer
	zw := gzip.NewWriter(&sqlGz)
	_, _ = zw.Write([]byte("SELECT 1;\n"))
	_ = zw.Close()

	schedJSON, _ := json.Marshal([]Schedule{
		{Name: "Evil Global Prune", Kind: "docker_prune", Cron: "0 3 * * *", Enabled: true},
		{Name: "Valid Cache Clear", Kind: "project_task", Cron: "0 4 * * *", Command: "php artisan cache:clear", Enabled: true},
	})

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	writeEntry := func(name string, data []byte) {
		_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data))})
		_, _ = tw.Write(data)
	}
	writeEntry(bundleEntrySchedules, schedJSON)
	writeEntry(bundleEntryDBDump, sqlGz.Bytes())
	_ = tw.Close()
	_ = gz.Close()

	// Dry-run must synthesize DBCheckpoint metadata so the UI shows the checkbox.
	dryRec := httptest.NewRecorder()
	dryReq := httptest.NewRequest(http.MethodPost, "/api/v2/projects/"+projID+"/bundle/import?dry_run=1", bytes.NewReader(buf.Bytes()))
	dryReq.Header.Set("Content-Type", "application/gzip")
	mux.ServeHTTP(dryRec, dryReq)
	if dryRec.Code != http.StatusOK {
		t.Fatalf("dry-run status = %d: %s", dryRec.Code, dryRec.Body.String())
	}
	var dryRes BundleImportResult
	if err := json.Unmarshal(dryRec.Body.Bytes(), &dryRes); err != nil {
		t.Fatal(err)
	}
	if dryRes.DBCheckpoint == nil || dryRes.DBCheckpoint.Size == 0 {
		t.Fatalf("expected synthesized DBCheckpoint in dry-run, got %+v", dryRes.DBCheckpoint)
	}

	// Real import must skip docker_prune and only import Valid Cache Clear (paused).
	impRec := httptest.NewRecorder()
	impReq := httptest.NewRequest(http.MethodPost, "/api/v2/projects/"+projID+"/bundle/import?restore_schedules=1&restore_db=1", bytes.NewReader(buf.Bytes()))
	impReq.Header.Set("Content-Type", "application/gzip")
	mux.ServeHTTP(impRec, impReq)
	if impRec.Code != http.StatusOK {
		t.Fatalf("import status = %d: %s", impRec.Code, impRec.Body.String())
	}
	list := srv.schedules.list(time.Now())
	if len(list) != 1 || list[0].Name != "Valid Cache Clear" || list[0].Enabled {
		t.Fatalf("expected only 1 paused project_task schedule, got %+v", list)
	}
}
