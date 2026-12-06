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
)

func TestEnvVaultSealUnsealAndDelete(t *testing.T) {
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
	if err := os.WriteFile(filepath.Join(projDir, ".env"), []byte("APP_ENV=local\nSTRIPE_SECRET=sk_live_teamsecret99\nDB_PASSWORD=team_db_pass\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ident, err := srv.opts.Env.ProjectIdentity(projDir)
	if err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	srv.Register(mux)

	// 1. Keygen returns a strong sld_vault_ key
	recKey := httptest.NewRecorder()
	mux.ServeHTTP(recKey, httptest.NewRequest(http.MethodPost, "/api/v2/vault/keygen", nil))
	if recKey.Code != http.StatusOK {
		t.Fatalf("keygen status=%d body=%s", recKey.Code, recKey.Body.String())
	}
	var keyRes struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(recKey.Body.Bytes(), &keyRes); err != nil || !strings.HasPrefix(keyRes.Key, "sld_vault_") || len(keyRes.Key) < 32 {
		t.Fatalf("unexpected generated key: %+v", keyRes)
	}

	// 2. Initially vault does not exist
	recStatus := httptest.NewRecorder()
	mux.ServeHTTP(recStatus, httptest.NewRequest(http.MethodGet, "/api/v2/projects/"+ident.ID+"/vault", nil))
	if recStatus.Code != http.StatusOK || !strings.Contains(recStatus.Body.String(), `"exists":false`) {
		t.Fatalf("initial status=%d body=%s", recStatus.Code, recStatus.Body.String())
	}

	// 3. Seal sensitive keys with generated key
	sealBody, _ := json.Marshal(map[string]any{"passphrase": keyRes.Key})
	recSeal := httptest.NewRecorder()
	mux.ServeHTTP(recSeal, httptest.NewRequest(http.MethodPost, "/api/v2/projects/"+ident.ID+"/vault/seal", bytes.NewReader(sealBody)))
	if recSeal.Code != http.StatusOK {
		t.Fatalf("seal status=%d body=%s", recSeal.Code, recSeal.Body.String())
	}
	var status envVaultStatus
	if err := json.Unmarshal(recSeal.Body.Bytes(), &status); err != nil || !status.Exists || status.KeyCount != 2 {
		t.Fatalf("unexpected seal status: %+v", status)
	}

	// Verify ciphertext on disk never contains plaintext secrets or passphrase
	vaultRaw, err := os.ReadFile(filepath.Join(projDir, ".sld", "vault.enc"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"sk_live_teamsecret99", "team_db_pass", keyRes.Key} {
		if strings.Contains(string(vaultRaw), secret) {
			t.Fatalf("vault.enc leaked %q!", secret)
		}
	}

	// 4. Wrong passphrase fails with 403
	badBody, _ := json.Marshal(map[string]any{"passphrase": "wrong-passphrase-123", "apply": false})
	recBad := httptest.NewRecorder()
	mux.ServeHTTP(recBad, httptest.NewRequest(http.MethodPost, "/api/v2/projects/"+ident.ID+"/vault/unseal", bytes.NewReader(badBody)))
	if recBad.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for wrong passphrase, got %d: %s", recBad.Code, recBad.Body.String())
	}

	// 5. Simulate fresh teammate machine with exported & empty secret values in .env, then unseal & apply
	_ = os.WriteFile(filepath.Join(projDir, ".env"), []byte("APP_ENV=local\nexport STRIPE_SECRET=\n"), 0o600)

	unsealBody, _ := json.Marshal(map[string]any{"passphrase": keyRes.Key, "apply": true})
	recUnseal := httptest.NewRecorder()
	mux.ServeHTTP(recUnseal, httptest.NewRequest(http.MethodPost, "/api/v2/projects/"+ident.ID+"/vault/unseal", bytes.NewReader(unsealBody)))
	if recUnseal.Code != http.StatusOK {
		t.Fatalf("unseal apply status=%d body=%s", recUnseal.Code, recUnseal.Body.String())
	}
	envAfter, _ := os.ReadFile(filepath.Join(projDir, ".env"))
	if !strings.Contains(string(envAfter), "export STRIPE_SECRET=sk_live_teamsecret99") || !strings.Contains(string(envAfter), "DB_PASSWORD=team_db_pass") {
		t.Fatalf("expected .env populated with export preserved after unseal, got:\n%s", envAfter)
	}

	// 6. Delete vault cleanly
	recDel := httptest.NewRecorder()
	mux.ServeHTTP(recDel, httptest.NewRequest(http.MethodDelete, "/api/v2/projects/"+ident.ID+"/vault", nil))
	if recDel.Code != http.StatusOK {
		t.Fatalf("delete vault status=%d body=%s", recDel.Code, recDel.Body.String())
	}
}

