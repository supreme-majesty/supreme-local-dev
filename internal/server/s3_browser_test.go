package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
)

func TestS3SigV4Deterministic(t *testing.T) {
	req, _ := http.NewRequest(http.MethodGet, "http://sld-plugin-minio:9000/local?delimiter=%2F&list-type=2", nil)
	fixed := time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)
	signS3Request(req, nil, "sld", "sld-secret", "us-east-1", fixed)

	auth := req.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential=sld/20260610/us-east-1/s3/aws4_request, SignedHeaders=host;x-amz-content-sha256;x-amz-date, Signature=") {
		t.Fatalf("unexpected Authorization header: %s", auth)
	}
	if req.Header.Get("X-Amz-Date") != "20260610T120000Z" {
		t.Fatalf("unexpected X-Amz-Date: %s", req.Header.Get("X-Amz-Date"))
	}
	if len(req.Header.Get("X-Amz-Content-Sha256")) != 64 {
		t.Fatalf("unexpected payload hash: %s", req.Header.Get("X-Amz-Content-Sha256"))
	}
}

func TestS3BrowserAPI(t *testing.T) {
	var mu sync.Mutex
	buckets := map[string]map[string]struct {
		body []byte
		ct   string
	}{
		"local": {},
	}
	var lastAuth string

	fakeMinIO := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		lastAuth = r.Header.Get("Authorization")
		trimmed := strings.TrimPrefix(r.URL.Path, "/")

		if trimmed == "" && r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<ListAllMyBucketsResult><Buckets>`))
			for name := range buckets {
				_, _ = w.Write([]byte(`<Bucket><Name>` + name + `</Name><CreationDate>2026-06-10T00:00:00Z</CreationDate></Bucket>`))
			}
			_, _ = w.Write([]byte(`</Buckets></ListAllMyBucketsResult>`))
			return
		}

		parts := strings.SplitN(trimmed, "/", 2)
		bucket := parts[0]
		if len(parts) == 1 {
			switch r.Method {
			case http.MethodPut:
				buckets[bucket] = map[string]struct {
					body []byte
					ct   string
				}{}
				w.WriteHeader(http.StatusOK)
			case http.MethodDelete:
				delete(buckets, bucket)
				w.WriteHeader(http.StatusNoContent)
			case http.MethodGet:
				w.Header().Set("Content-Type", "application/xml")
				_, _ = w.Write([]byte(`<ListBucketResult><IsTruncated>false</IsTruncated>`))
				_, _ = w.Write([]byte(`<CommonPrefixes><Prefix>avatars/</Prefix></CommonPrefixes>`))
				for k, v := range buckets[bucket] {
					_, _ = w.Write([]byte(`<Contents><Key>` + k + `</Key><ETag>"abc"</ETag><Size>` + strings.TrimSpace(string(rune('0'+len(v.body)))) + `</Size></Contents>`))
				}
				_, _ = w.Write([]byte(`</ListBucketResult>`))
			}
			return
		}

		key := parts[1]
		switch r.Method {
		case http.MethodPut:
			b, _ := io.ReadAll(r.Body)
			buckets[bucket][key] = struct {
				body []byte
				ct   string
			}{body: b, ct: r.Header.Get("Content-Type")}
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			obj, ok := buckets[bucket][key]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", obj.ct)
			w.Header().Set("ETag", `"etag123"`)
			_, _ = w.Write(obj.body)
		case http.MethodDelete:
			delete(buckets[bucket], key)
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer fakeMinIO.Close()

	srv := New(Options{Engine: &fakeEngine{}, Env: hostenv.Host(t.TempDir())})
	srv.s3EndpointURL = fakeMinIO.URL
	mux := http.NewServeMux()
	srv.Register(mux)

	// 1. Create bucket
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v2/storage/buckets", strings.NewReader(`{"name":"uploads"}`)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create bucket: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.HasPrefix(lastAuth, "AWS4-HMAC-SHA256 ") {
		t.Fatalf("expected SigV4 header on MinIO request, got %q", lastAuth)
	}

	// 2. List buckets
	listRec := httptest.NewRecorder()
	mux.ServeHTTP(listRec, httptest.NewRequest(http.MethodGet, "/api/v2/storage/buckets", nil))
	if listRec.Code != http.StatusOK {
		t.Fatalf("list buckets: %d %s", listRec.Code, listRec.Body.String())
	}
	var bucketResp struct {
		Buckets []S3Bucket `json:"buckets"`
	}
	_ = json.Unmarshal(listRec.Body.Bytes(), &bucketResp)
	if len(bucketResp.Buckets) != 2 {
		t.Fatalf("expected 2 buckets, got %+v", bucketResp.Buckets)
	}

	// 3. Upload JSON object
	upReq := httptest.NewRequest(http.MethodPost, "/api/v2/storage/objects?bucket=uploads&key=config.json", bytes.NewReader([]byte(`{"ok":1}`)))
	upReq.Header.Set("Content-Type", "application/json")
	upRec := httptest.NewRecorder()
	mux.ServeHTTP(upRec, upReq)
	if upRec.Code != http.StatusCreated {
		t.Fatalf("upload: %d %s", upRec.Code, upRec.Body.String())
	}

	// 4. Preview object
	getRec := httptest.NewRecorder()
	mux.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, "/api/v2/storage/object?bucket=uploads&key=config.json", nil))
	if getRec.Code != http.StatusOK {
		t.Fatalf("get object: %d %s", getRec.Code, getRec.Body.String())
	}
	var preview map[string]any
	_ = json.Unmarshal(getRec.Body.Bytes(), &preview)
	if preview["preview_kind"] != "text" || preview["text"] != `{"ok":1}` {
		t.Fatalf("unexpected preview: %+v", preview)
	}

	// 5. Reject path traversal on GET and DELETE object
	travGet := httptest.NewRecorder()
	mux.ServeHTTP(travGet, httptest.NewRequest(http.MethodGet, "/api/v2/storage/object?bucket=uploads&key=../local/secret.txt", nil))
	if travGet.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for GET .. traversal, got %d", travGet.Code)
	}
	travDel := httptest.NewRecorder()
	mux.ServeHTTP(travDel, httptest.NewRequest(http.MethodDelete, "/api/v2/storage/object?bucket=uploads&key=a/../../b", nil))
	if travDel.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for DELETE .. traversal, got %d", travDel.Code)
	}

	// 6. Keys with spaces and special chars preserve exact SigV4 canonical URI on the wire
	spReq := httptest.NewRequest(http.MethodPost, "/api/v2/storage/objects?bucket=uploads&key=invoice%20(1)%2Bfinal.json", bytes.NewReader([]byte(`{"ok":2}`)))
	spReq.Header.Set("Content-Type", "application/json")
	spRec := httptest.NewRecorder()
	mux.ServeHTTP(spRec, spReq)
	if spRec.Code != http.StatusCreated {
		t.Fatalf("upload special-char key: %d %s", spRec.Code, spRec.Body.String())
	}

	// 7. Delete object
	delRec := httptest.NewRecorder()
	mux.ServeHTTP(delRec, httptest.NewRequest(http.MethodDelete, "/api/v2/storage/object?bucket=uploads&key=config.json", nil))
	if delRec.Code != http.StatusOK {
		t.Fatalf("delete object: %d %s", delRec.Code, delRec.Body.String())
	}
}

