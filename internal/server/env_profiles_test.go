package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
)

func TestEnvProfilesSaveApplyAndMaskedCompare(t *testing.T) {
	ws := t.TempDir()
	projDir := filepath.Join(ws, "shop")
	writeTree(t, ws, map[string]string{
		"shop/.git/HEAD":        "x",
		"shop/Dockerfile":       "FROM nginx:alpine\n",
		"shop/index.html":       "ok",
		"shop/.sld/config.yaml": "version: 2\nname: shop\napps:\n  web:\n    runtime: static\n    domain: shop.test\n",
		"shop/.env":             "APP_ENV=local\nDB_PASSWORD=supersecretlocal\nFEATURE_X=true\n",
		"shop/.env.example":     "APP_ENV=production\nDB_PASSWORD=\nNEW_KEY=hello\n",
	})

	dataDir := t.TempDir()
	env := hostenv.Host(dataDir)
	id, err := env.ProjectIdentity(projDir)
	if err != nil {
		t.Fatal(err)
	}
	auth, token := newAuth(t)
	srv := New(Options{Engine: &fakeEngine{}, Env: env, Auth: auth, Workspaces: []string{ws}})
	mux := http.NewServeMux()
	srv.Register(mux)
	handler := auth.Middleware(mux)

	call := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Host = "127.0.0.1:2025"
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 1. Save current .env as "Local Dev" profile
	save1 := call(http.MethodPost, "/api/v2/projects/"+id.ID+"/env/profiles", `{"name":"Local Dev","description":"Default local"}`)
	if save1.Code != http.StatusOK {
		t.Fatalf("save profile 1: %d %s", save1.Code, save1.Body.String())
	}

	// 2. Save a custom "Testing" profile -> Active must be false since .env is still local
	save2 := call(http.MethodPost, "/api/v2/projects/"+id.ID+"/env/profiles", `{"name":"Testing","content":"APP_ENV=testing\nDB_PASSWORD=testpass\n"}`)
	if save2.Code != http.StatusOK {
		t.Fatalf("save profile 2: %d %s", save2.Code, save2.Body.String())
	}
	var saved2 EnvProfile
	_ = json.Unmarshal(save2.Body.Bytes(), &saved2)
	if saved2.Active {
		t.Fatalf("expected custom non-matching profile to report active=false")
	}

	// 3. Compare .env vs .env.example — must mask DB_PASSWORD!
	cmpRec := call(http.MethodGet, "/api/v2/projects/"+id.ID+"/env/compare?a=.env&b=.env.example", "")
	if cmpRec.Code != http.StatusOK {
		t.Fatalf("compare: %d %s", cmpRec.Code, cmpRec.Body.String())
	}
	if strings.Contains(cmpRec.Body.String(), "supersecretlocal") {
		t.Fatalf("compare leaked raw DB_PASSWORD: %s", cmpRec.Body.String())
	}
	var cmp struct {
		Counts map[string]int  `json:"counts"`
		Rows   []EnvCompareRow `json:"rows"`
	}
	_ = json.Unmarshal(cmpRec.Body.Bytes(), &cmp)
	if cmp.Counts["changed"] != 2 || cmp.Counts["only_a"] != 1 || cmp.Counts["only_b"] != 1 {
		t.Fatalf("unexpected compare counts: %+v", cmp.Counts)
	}

	// 4. Apply "testing" profile -> backs up .env and overwrites .env
	appRec := call(http.MethodPost, "/api/v2/projects/"+id.ID+"/env/profiles/testing/apply", "{}")
	if appRec.Code != http.StatusOK {
		t.Fatalf("apply testing: %d %s", appRec.Code, appRec.Body.String())
	}
	rawEnv, err := os.ReadFile(filepath.Join(projDir, ".env"))
	if err != nil || !strings.Contains(string(rawEnv), "APP_ENV=testing") {
		t.Fatalf("expected testing .env on disk, got %q (err=%v)", string(rawEnv), err)
	}

	// Verify backup of previous .env was recorded
	bkRec := call(http.MethodGet, "/api/v2/projects/"+id.ID+"/env/backups?name=.env", "")
	if bkRec.Code != http.StatusOK || !strings.Contains(bkRec.Body.String(), "created_at") {
		t.Fatalf("expected automatic .env backup before profile switch: %d %s", bkRec.Code, bkRec.Body.String())
	}

	// 5. List profiles shows "testing" as active
	listRec := call(http.MethodGet, "/api/v2/projects/"+id.ID+"/env/profiles", "")
	var listBody struct {
		Profiles []EnvProfile `json:"profiles"`
	}
	_ = json.Unmarshal(listRec.Body.Bytes(), &listBody)
	foundActive := false
	for _, p := range listBody.Profiles {
		if p.ID == "testing" && p.Active {
			foundActive = true
		}
	}
	if !foundActive {
		t.Fatalf("expected testing profile to be marked active: %+v", listBody.Profiles)
	}
}
