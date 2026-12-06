package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/supreme-majesty/supreme-local-dev/internal/hostenv"
)

func TestMeilisearchAndRabbitMQInspectors(t *testing.T) {
	var purgedQueue string
	var publishedKey string

	meili := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/stats":
			_, _ = w.Write([]byte(`{"databaseSize":1024,"indexes":{"products":{"numberOfDocuments":42,"isIndexing":false}}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/tasks":
			_, _ = w.Write([]byte(`{"results":[{"uid":1,"status":"succeeded","type":"documentAdditionOrUpdate"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/indexes/products/search":
			_, _ = w.Write([]byte(`{"hits":[{"id":1,"name":"Shoes"}],"estimatedTotalHits":1,"processingTimeMs":2}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/indexes/products/documents":
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"taskUid":2}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer meili.Close()

	rabbit := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/overview":
			_, _ = w.Write([]byte(`{"rabbitmq_version":"4.0.0"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/queues":
			_, _ = w.Write([]byte(`[{"name":"emails","vhost":"/","state":"running","messages":5,"messages_ready":5,"messages_unacknowledged":0,"consumers":1}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/exchanges":
			_, _ = w.Write([]byte(`[{"name":"","vhost":"/","type":"direct"}]`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/publish"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			publishedKey, _ = body["routing_key"].(string)
			_, _ = w.Write([]byte(`{"routed":true}`))
		case r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/contents"):
			purgedQueue = r.URL.Path
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer rabbit.Close()

	srv := New(Options{Engine: &fakeEngine{}, Env: hostenv.Host(t.TempDir())})
	srv.meiliURL = meili.URL
	srv.rabbitURL = rabbit.URL
	mux := http.NewServeMux()
	srv.Register(mux)

	// 1. Meilisearch overview + search + clear docs
	mOv := httptest.NewRecorder()
	mux.ServeHTTP(mOv, httptest.NewRequest(http.MethodGet, "/api/v2/meili/overview", nil))
	if mOv.Code != http.StatusOK || !strings.Contains(mOv.Body.String(), `"products"`) {
		t.Fatalf("meili overview: %d %s", mOv.Code, mOv.Body.String())
	}
	mSearch := httptest.NewRecorder()
	mux.ServeHTTP(mSearch, httptest.NewRequest(http.MethodPost, "/api/v2/meili/search", strings.NewReader(`{"index":"products","q":"Shoes"}`)))
	if mSearch.Code != http.StatusOK || !strings.Contains(mSearch.Body.String(), `"Shoes"`) {
		t.Fatalf("meili search: %d %s", mSearch.Code, mSearch.Body.String())
	}
	mClear := httptest.NewRecorder()
	mux.ServeHTTP(mClear, httptest.NewRequest(http.MethodDelete, "/api/v2/meili/indexes/products?documents_only=1", nil))
	if mClear.Code != http.StatusOK {
		t.Fatalf("meili clear: %d %s", mClear.Code, mClear.Body.String())
	}

	// 2. RabbitMQ overview + publish + purge
	rOv := httptest.NewRecorder()
	mux.ServeHTTP(rOv, httptest.NewRequest(http.MethodGet, "/api/v2/rabbit/overview", nil))
	if rOv.Code != http.StatusOK || !strings.Contains(rOv.Body.String(), `"emails"`) {
		t.Fatalf("rabbit overview: %d %s", rOv.Code, rOv.Body.String())
	}
	rPub := httptest.NewRecorder()
	mux.ServeHTTP(rPub, httptest.NewRequest(http.MethodPost, "/api/v2/rabbit/publish", strings.NewReader(`{"routing_key":"emails","payload":"{\"hi\":1}"}`)))
	if rPub.Code != http.StatusOK || publishedKey != "emails" {
		t.Fatalf("rabbit publish: %d key=%q body=%s", rPub.Code, publishedKey, rPub.Body.String())
	}
	rPurge := httptest.NewRecorder()
	mux.ServeHTTP(rPurge, httptest.NewRequest(http.MethodPost, "/api/v2/rabbit/queues/purge", strings.NewReader(`{"name":"emails"}`)))
	if rPurge.Code != http.StatusOK || !strings.Contains(purgedQueue, "emails") {
		t.Fatalf("rabbit purge: %d path=%q", rPurge.Code, purgedQueue)
	}
}


func TestSoketiInspectorOverviewAndTrigger(t *testing.T) {
	var triggeredEvent string
	var triggeredChannel string
	var sawSig bool

	soketi := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("auth_signature") != "" && r.URL.Query().Get("auth_key") == "sld-key" {
			sawSig = true
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apps/sld/channels":
			_, _ = w.Write([]byte(`{"channels":{"orders":{"subscription_count":3,"user_count":2}}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/apps/sld/events":
			var body struct {
				Name    string `json:"name"`
				Channel string `json:"channel"`
				Data    string `json:"data"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			triggeredEvent = body.Name
			triggeredChannel = body.Channel
			_, _ = w.Write([]byte(`{}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer soketi.Close()

	srv := New(Options{Engine: &fakeEngine{}, Env: hostenv.Host(t.TempDir())})
	srv.soketiURL = soketi.URL
	mux := http.NewServeMux()
	srv.Register(mux)

	ovRec := httptest.NewRecorder()
	mux.ServeHTTP(ovRec, httptest.NewRequest(http.MethodGet, "/api/v2/soketi/overview", nil))
	if ovRec.Code != http.StatusOK || !strings.Contains(ovRec.Body.String(), `"orders"`) || !sawSig {
		t.Fatalf("soketi overview: code=%d sig=%v body=%s", ovRec.Code, sawSig, ovRec.Body.String())
	}

	trigRec := httptest.NewRecorder()
	mux.ServeHTTP(trigRec, httptest.NewRequest(http.MethodPost, "/api/v2/soketi/trigger", strings.NewReader(`{"channel":"orders","event":"OrderPaid","data":"{\"id\":9}"}`)))
	if trigRec.Code != http.StatusOK || triggeredEvent != "OrderPaid" || triggeredChannel != "orders" {
		t.Fatalf("soketi trigger: code=%d ev=%q ch=%q body=%s", trigRec.Code, triggeredEvent, triggeredChannel, trigRec.Body.String())
	}
}

func TestSoketiLiveStreamSSE(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		// 1. Send connection_established
		_ = conn.WriteJSON(map[string]any{"event": "pusher:connection_established", "data": "{}"})
		// 2. Read pusher:subscribe
		var sub struct {
			Event string `json:"event"`
			Data  struct {
				Channel string `json:"channel"`
			} `json:"data"`
		}
		if err := conn.ReadJSON(&sub); err != nil {
			return
		}
		if sub.Event == "pusher:subscribe" && sub.Data.Channel == "orders" {
			_ = conn.WriteJSON(map[string]any{
				"event":   "OrderShipped",
				"channel": "orders",
				"data":    `{"order_id":77}`,
			})
		}
	}))
	defer wsSrv.Close()

	srv := New(Options{Engine: &fakeEngine{}, Env: hostenv.Host(t.TempDir())})
	srv.soketiURL = wsSrv.URL
	mux := http.NewServeMux()
	srv.Register(mux)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/api/v2/soketi/stream?channel=orders", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, "OrderShipped") || !strings.Contains(body, "order_id") {
		t.Fatalf("expected OrderShipped SSE event, got code=%d body=%s", rec.Code, body)
	}
}
