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

func TestOpenAPIDiscoveryFromProjectFileAndLiveFallback(t *testing.T) {
	ws := t.TempDir()
	specYAML := `openapi: "3.0.3"
info:
  title: Shop API
  version: "1.2.0"
servers:
  - url: https://shop.test/api/v1
paths:
  /orders:
    get:
      summary: List orders
      tags: [Orders]
    post:
      summary: Create order
      tags: [Orders]
      requestBody:
        content:
          application/json:
            schema:
              type: object
              properties:
                amount:
                  type: integer
                email:
                  type: string
                  format: email
`
	writeTree(t, ws, map[string]string{
		"shop/.git/HEAD":         "x",
		"shop/Dockerfile":        "FROM nginx:alpine\n",
		"shop/index.html":        "ok",
		"shop/.sld/config.yaml":  "version: 2\nname: shop\napps:\n  web:\n    runtime: static\n    domain: shop.test\n",
		"shop/docs/openapi.yaml": specYAML,
	})

	dataDir := t.TempDir()
	env := hostenv.Host(dataDir)
	id, err := env.ProjectIdentity(filepath.Join(ws, "shop"))
	if err != nil {
		t.Fatal(err)
	}
	auth, token := newAuth(t)
	srv := New(Options{Engine: &fakeEngine{}, Env: env, Auth: auth, Workspaces: []string{ws}})
	mux := http.NewServeMux()
	srv.Register(mux)
	handler := auth.Middleware(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v2/projects/"+id.ID+"/openapi", nil)
	req.Host = "127.0.0.1:2025"
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("openapi status = %d: %s", rec.Code, rec.Body.String())
	}
	var disc OpenAPIDiscovery
	if err := json.Unmarshal(rec.Body.Bytes(), &disc); err != nil {
		t.Fatal(err)
	}
	if !disc.Found || disc.Title != "Shop API" || disc.Source != "docs/openapi.yaml" || len(disc.Endpoints) != 2 {
		t.Fatalf("unexpected discovery: %+v", disc)
	}
	if disc.Endpoints[0].Path != "/api/v1/orders" || disc.Endpoints[1].Method != "POST" {
		t.Fatalf("unexpected endpoints: %+v", disc.Endpoints)
	}
	if !strings.Contains(disc.Endpoints[1].SampleBody, "user@example.test") {
		t.Fatalf("expected synthesized sample body, got %q", disc.Endpoints[1].SampleBody)
	}

	// Remove file and verify live probe fallback finds /openapi.json.
	_ = os.Remove(filepath.Join(ws, "shop", "docs", "openapi.yaml"))
	liveSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/openapi.json" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"openapi":"3.1.0","info":{"title":"Live API","version":"2.0"},"paths":{"/ping":{"get":{"summary":"Ping"}}}}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer liveSrv.Close()
	srv.xrayReplayURL = liveSrv.URL

	req2 := httptest.NewRequest(http.MethodGet, "/api/v2/projects/"+id.ID+"/openapi?probe_live=1", nil)
	req2.Host = "127.0.0.1:2025"
	req2.Header.Set("Authorization", "Bearer "+token)
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	var disc2 OpenAPIDiscovery
	_ = json.Unmarshal(rec2.Body.Bytes(), &disc2)
	if !disc2.Found || disc2.Title != "Live API" || len(disc2.Endpoints) != 1 {
		t.Fatalf("expected live fallback discovery, got %+v", disc2)
	}
}

func TestOpenAPIRefResolutionAndSwagger2Body(t *testing.T) {
	// 1. OpenAPI 3 $ref to #/components/schemas/CreateItem
	oa3 := []byte(`{
		"openapi": "3.0.0",
		"info": {"title": "Ref API", "version": "1.0"},
		"paths": {
			"/items": {
				"post": {
					"requestBody": {
						"content": {
							"application/json": {
								"schema": {"$ref": "#/components/schemas/CreateItem"}
							}
						}
					}
				}
			}
		},
		"components": {
			"schemas": {
				"CreateItem": {
					"type": "object",
					"properties": {
						"sku": {"type": "string", "example": "SKU-99"},
						"qty": {"type": "integer"}
					}
				}
			}
		}
	}`)
	disc3, ok := parseOpenAPISpec(oa3, "openapi.json", "api.shop.test", "https")
	if !ok || len(disc3.Endpoints) != 1 || !strings.Contains(disc3.Endpoints[0].SampleBody, "SKU-99") {
		t.Fatalf("expected $ref sample body with SKU-99, got %+v", disc3.Endpoints)
	}

	// 2. Swagger 2.0 parameters[in=body] with $ref to #/definitions/LoginReq
	sw2 := []byte(`{
		"swagger": "2.0",
		"basePath": "/v2",
		"paths": {
			"/login": {
				"post": {
					"parameters": [
						{"name": "body", "in": "body", "schema": {"$ref": "#/definitions/LoginReq"}}
					]
				}
			}
		},
		"definitions": {
			"LoginReq": {
				"type": "object",
				"properties": {
					"email": {"type": "string", "format": "email"}
				}
			}
		}
	}`)
	disc2, ok := parseOpenAPISpec(sw2, "swagger.json", "api.shop.test", "http")
	if !ok || len(disc2.Endpoints) != 1 || disc2.Endpoints[0].Path != "/v2/login" || !strings.Contains(disc2.Endpoints[0].SampleBody, "user@example.test") {
		t.Fatalf("expected Swagger 2.0 body synthesis, got %+v", disc2.Endpoints)
	}
}
