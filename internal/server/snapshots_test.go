package server

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
)

func TestTimeTravelSnapshotCaptureRestoreAndDelete(t *testing.T) {
	srv, ws, fe := newTestServer(t)
	projDir := filepath.Join(ws, "storefront")
	if err := os.MkdirAll(filepath.Join(projDir, ".sld"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "Dockerfile"), []byte("FROM nginx:alpine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, ".sld", "config.yaml"), []byte("version: 2\nname: storefront\napps:\n  web:\n    runtime: static\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, ".env"), []byte("APP_ENV=snapshot-orig\nAWS_BUCKET=storefront\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ident, err := srv.opts.Env.ProjectIdentity(projDir)
	if err != nil {
		t.Fatal(err)
	}

	// Stub Redis container exec calls.
	var redisCmds []string
	eng := &failedJobsFakeEngine{
		fakeEngine: fe,
		onExec: func(container string, cmd []string) (string, int, error) {
			joined := strings.Join(cmd, " ")
			redisCmds = append(redisCmds, joined)
			if strings.Contains(joined, "EVAL") {
				return `[{"key":"cart:42","type":"string","ttl":300,"value":"items=2"}]`, 0, nil
			}
			return "OK", 0, nil
		},
	}
	eng.containers = []*reconcile.ActualContainer{
		{
			ID: "r1", Name: "sld-" + ident.ID + "-redis", Service: "redis", Image: "redis:7-alpine", State: "running",
			Labels: map[string]string{docker.LabelProject: ident.ID},
		},
	}
	srv.opts.Engine = eng

	// Stub MinIO S3 endpoint with 1 object in bucket "storefront".
	var s3Mu sync.Mutex
	s3Objects := map[string][]byte{
		"avatar.png": []byte("PNG_DATA_V1"),
	}
	s3Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s3Mu.Lock()
		defer s3Mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/storefront" && r.URL.Query().Get("list-type") == "2":
			type obj struct {
				Key  string `xml:"Key"`
				Size int    `xml:"Size"`
			}
			type listRes struct {
				XMLName  xml.Name `xml:"ListBucketResult"`
				Contents []obj    `xml:"Contents"`
			}
			var res listRes
			for k, v := range s3Objects {
				res.Contents = append(res.Contents, obj{Key: k, Size: len(v)})
			}
			_ = xml.NewEncoder(w).Encode(res)
		case r.Method == http.MethodGet && r.URL.Path == "/storefront/avatar.png":
			_, _ = w.Write(s3Objects["avatar.png"])
		case r.Method == http.MethodPut && r.URL.Path == "/storefront":
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPut && r.URL.Path == "/storefront/avatar.png":
			b, _ := io.ReadAll(r.Body)
			s3Objects["avatar.png"] = b
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer s3Srv.Close()
	srv.s3EndpointURL = s3Srv.URL

	mux := http.NewServeMux()
	srv.Register(mux)

	// 1. Create snapshot
	createBody, _ := json.Marshal(map[string]any{"label": "Before Checkout Migration", "include_db": false})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v2/projects/"+ident.ID+"/snapshots", bytes.NewReader(createBody)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create snapshot status=%d body=%s", rec.Code, rec.Body.String())
	}
	var snap TimeTravelSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if !snap.HasEnv || !snap.HasConfig || !snap.HasRedis || snap.RedisKeys != 1 || !snap.HasStorage || snap.StorageObjects != 1 {
		t.Fatalf("unexpected snapshot manifest: %+v", snap)
	}

	// 2. Mutate .env and S3 object
	_ = os.WriteFile(filepath.Join(projDir, ".env"), []byte("APP_ENV=broken\nAWS_BUCKET=storefront\n"), 0o600)
	s3Mu.Lock()
	s3Objects["avatar.png"] = []byte("CORRUPTED")
	s3Mu.Unlock()

	// 3. Restore snapshot
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, httptest.NewRequest(http.MethodPost, "/api/v2/projects/"+ident.ID+"/snapshots/"+snap.ID+"/restore", nil))
	if rec2.Code != http.StatusOK {
		t.Fatalf("restore snapshot status=%d body=%s", rec2.Code, rec2.Body.String())
	}
	envAfter, _ := os.ReadFile(filepath.Join(projDir, ".env"))
	if !strings.Contains(string(envAfter), "APP_ENV=snapshot-orig") {
		t.Fatalf("expected .env restored, got %s", envAfter)
	}
	s3Mu.Lock()
	gotObj := string(s3Objects["avatar.png"])
	s3Mu.Unlock()
	if gotObj != "PNG_DATA_V1" {
		t.Fatalf("expected S3 object restored, got %q", gotObj)
	}
	joinedRedis := strings.Join(redisCmds, "\n")
	if !strings.Contains(joinedRedis, "SET cart:42 items=2") || !strings.Contains(joinedRedis, "EXPIRE cart:42 300") {
		t.Fatalf("expected Redis SET + EXPIRE on restore, got:\n%s", joinedRedis)
	}

	// 4. Delete snapshot
	recDel := httptest.NewRecorder()
	mux.ServeHTTP(recDel, httptest.NewRequest(http.MethodDelete, "/api/v2/projects/"+ident.ID+"/snapshots/"+snap.ID, nil))
	if recDel.Code != http.StatusOK {
		t.Fatalf("delete snapshot status=%d body=%s", recDel.Code, recDel.Body.String())
	}
}

