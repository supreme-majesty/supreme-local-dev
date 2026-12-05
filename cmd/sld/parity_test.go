package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFormatHumanBytes(t *testing.T) {
	cases := map[int64]string{
		0:            "0 B",
		512:          "512 B",
		1536:         "1.5 KB",
		50 << 20:     "50.0 MB",
		2 << 30:      "2.0 GB",
		250 << 20:    "250 MB",
	}
	for in, want := range cases {
		if got := formatHumanBytes(in); got != want {
			t.Errorf("formatHumanBytes(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestAPIClientAuthAndJSON(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_ = json.NewEncoder(w).Encode(map[string]any{"auto_sleep_minutes": 30, "traffic_watch": true})
	}))
	defer srv.Close()

	t.Setenv("SLD_URL", srv.URL)
	t.Setenv("SLD_TOKEN", "secret-tok")

	var out struct {
		AutoSleepMinutes int  `json:"auto_sleep_minutes"`
		TrafficWatch     bool `json:"traffic_watch"`
	}
	if err := newAPIClient().do(http.MethodGet, "/api/v2/settings", nil, &out); err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer secret-tok" {
		t.Errorf("Authorization = %q, want Bearer secret-tok", gotAuth)
	}
	if out.AutoSleepMinutes != 30 || !out.TrafficWatch {
		t.Errorf("unexpected response: %+v", out)
	}
}

func TestTier6CLICommands(t *testing.T) {
	var hitWake, hitPorts, hitSched, hitProfile bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPut && r.URL.Path == "/api/v2/settings":
			hitWake = true
			_ = json.NewEncoder(w).Encode(map[string]any{"auto_wake": true})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/system/ports":
			hitPorts = true
			_ = json.NewEncoder(w).Encode(map[string]any{"ports": []any{}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/schedules":
			hitSched = true
			_ = json.NewEncoder(w).Encode([]any{})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/profiles":
			hitProfile = true
			_ = json.NewEncoder(w).Encode(map[string]any{"profiles": []any{}})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2/profiles/Client B/activate":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "j1", "status": "succeeded"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/jobs/j1":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "j1", "status": "succeeded", "output": "done\n", "offset": 5})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	t.Setenv("SLD_URL", srv.URL)
	if err := wakeCmd.RunE(wakeCmd, []string{"on"}); err != nil {
		t.Fatalf("wake on: %v", err)
	}
	if err := portsCmd.RunE(portsCmd, nil); err != nil {
		t.Fatalf("ports: %v", err)
	}
	if err := schedulesCmd.RunE(schedulesCmd, nil); err != nil {
		t.Fatalf("schedules: %v", err)
	}
	if err := profileCmd.RunE(profileCmd, nil); err != nil {
		t.Fatalf("profile: %v", err)
	}
	if err := profileUpCmd.RunE(profileUpCmd, []string{"Client B"}); err != nil {
		t.Fatalf("profile up with space: %v", err)
	}
	if !hitWake || !hitPorts || !hitSched || !hitProfile {
		t.Fatalf("expected all endpoints hit: wake=%t ports=%t sched=%t profile=%t", hitWake, hitPorts, hitSched, hitProfile)
	}
}

