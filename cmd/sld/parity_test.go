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

