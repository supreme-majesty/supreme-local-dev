package runtime

import (
	"testing"
)

func TestPublicURLOverrides(t *testing.T) {
	const appURL = "http://shop.localhost:8888"
	hosts := []string{"shop.localhost", "api.shop.localhost"}
	cases := []struct {
		name string
		env  map[string]string
		want map[string]string
	}{
		{"old published port", map[string]string{"APP_URL": "http://localhost:8080"}, map[string]string{"APP_URL": appURL}},
		{"keeps the path", map[string]string{"ASSET_URL": "http://127.0.0.1:8080/cdn/"}, map[string]string{"ASSET_URL": appURL + "/cdn"}},
		{"own domain, wrong port", map[string]string{"WP_HOME": "http://shop.localhost"}, map[string]string{"WP_HOME": appURL}},
		{"several frameworks", map[string]string{"NEXTAUTH_URL": "http://localhost:3000", "ORIGIN": "http://localhost:5173"},
			map[string]string{"NEXTAUTH_URL": appURL, "ORIGIN": appURL}},
		{"already right", map[string]string{"APP_URL": appURL + "/"}, nil},
		{"service URLs are never touched", map[string]string{"API_URL": "http://localhost:4000", "VITE_API_URL": "http://localhost:8000"}, nil},
		{"tunnel or production URL", map[string]string{"APP_URL": "https://abc.ngrok.app"}, nil},
		{"interpolated", map[string]string{"APP_URL": "http://localhost:${APP_PORT}"}, nil},
		{"not http", map[string]string{"SITE_URL": "redis://localhost:6379"}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := PublicURLOverrides(tc.env, appURL, hosts)
			if len(got) != len(tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			for k, v := range tc.want {
				if got[k] != v {
					t.Errorf("%s = %q, want %q", k, got[k], v)
				}
			}
		})
	}
}

func TestReadEnvFiles(t *testing.T) {
	ctx := testContext(t, "version: 2\napps:\n  web:\n    runtime: node\n    port: 3000\n", map[string]string{
		".env":       "export APP_URL=http://localhost:3000\nSITE_URL='http://localhost' # comment\nA=1\n",
		".env.local": "A=2\n",
	})
	env := ReadEnvFiles(ctx.ProjectRoot)
	if env["APP_URL"] != "http://localhost:3000" || env["SITE_URL"] != "http://localhost" || env["A"] != "2" {
		t.Errorf("env: %v", env)
	}
}

// SLD-run apps get the corrected value as an environment variable, which
// frameworks prefer over their .env files; the SLD config still wins.
func TestPublicURLEnv_InContainer(t *testing.T) {
	files := map[string]string{
		".env":     "APP_URL=http://localhost:8080\nNEXTAUTH_URL=http://localhost:3000\n",
		"artisan":  "",
		"api/.env": "APP_URL=http://localhost:8000\n",
	}
	yaml := "version: 2\napps:\n  web:\n    runtime: php\n    version: \"8.3\"\n    environment:\n      NEXTAUTH_URL: http://custom.example\n  api:\n    runtime: python\n    path: api\n    port: 8000\n    command: python main.py\n"
	ctx := testContext(t, yaml, files)

	envOf := func(app string) map[string]string {
		merged := map[string]string{}
		for _, c := range plan(t, ctx, app).Containers {
			for k, v := range c.Environment {
				merged[k] = v
			}
		}
		return merged
	}
	web, api := envOf("web"), envOf("api")
	webApp, _ := ctx.Config.App("web")
	apiApp, _ := ctx.Config.App("api")
	if want := ctx.Env.SiteURL(webApp.Domain, false); web["APP_URL"] != want {
		t.Errorf("web APP_URL = %q, want %q", web["APP_URL"], want)
	}
	if web["NEXTAUTH_URL"] != "http://custom.example" {
		t.Errorf("the SLD config must win: NEXTAUTH_URL = %q", web["NEXTAUTH_URL"])
	}
	if want := ctx.Env.SiteURL(apiApp.Domain, false); api["APP_URL"] != want {
		t.Errorf("api APP_URL = %q, want %q (its own env file and domain)", api["APP_URL"], want)
	}
}

func TestViteAllowedHost(t *testing.T) {
	cases := map[string]string{
		"":                                    "",
		"localhost":                           "",
		"shop.localhost":                      "",
		"frontend.shop.localhost":             "",
		"gifec-it-asset-tracking-system.test": ".test",
		"frontend.gifec-it-asset-tracking-system.test": ".test",
		"SHOP.DEV.": ".dev",
	}
	for in, want := range cases {
		if got := ViteAllowedHost(in); got != want {
			t.Errorf("ViteAllowedHost(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPublicURLOverrides_HTTPSAssetsAndProxies(t *testing.T) {
	hosts := []string{"lms.test"}
	// Laravel app already has APP_URL=https://lms.test, no ASSET_URL -> SLD injects ASSET_URL.
	got := PublicURLOverrides(map[string]string{"APP_URL": "https://lms.test"}, "https://lms.test", hosts)
	if got["ASSET_URL"] != "https://lms.test" || len(got) != 1 {
		t.Errorf("https laravel ASSET_URL: got %v", got)
	}
	// Explicit non-local ASSET_URL (e.g. CDN) is left untouched.
	got = PublicURLOverrides(map[string]string{"APP_URL": "https://lms.test", "ASSET_URL": "https://cdn.example.com"}, "https://lms.test", hosts)
	if len(got) != 0 {
		t.Errorf("custom CDN ASSET_URL should not be overwritten: %v", got)
	}
	// Tunnel/production APP_URL does not trigger ASSET_URL injection.
	got = PublicURLOverrides(map[string]string{"APP_URL": "https://abc.trycloudflare.com"}, "https://lms.test", hosts)
	if len(got) != 0 {
		t.Errorf("tunnel APP_URL should not inject ASSET_URL: %v", got)
	}
	// Symfony app gets TRUSTED_PROXIES when unset.
	got = PublicURLOverrides(map[string]string{"DEFAULT_URI": "http://localhost:8000"}, "https://lms.test", hosts)
	if got["DEFAULT_URI"] != "https://lms.test" || got["TRUSTED_PROXIES"] != "127.0.0.1,REMOTE_ADDR" {
		t.Errorf("https symfony overrides: got %v", got)
	}
}

func TestSiblingPublicURLOverrides(t *testing.T) {
	siblings := map[int]string{
		3001: "http://dashboard.tapweft.test",
		8000: "http://api.tapweft.test",
	}
	env := map[string]string{
		"NEXT_PUBLIC_DASHBOARD_URL": "http://localhost:3001",
		"NEXT_PUBLIC_API_URL":       "http://localhost:8000/api/v1",
		"VITE_API_ENDPOINT":         "http://127.0.0.1:8000/graphql?v=1",
		"API_URL":                   "http://localhost:8000/api/v1", // server-only: untouched
		"NEXT_PUBLIC_PROD_URL":      "https://prod.example.com:3001",
		"NEXT_PUBLIC_UNKNOWN_URL":   "http://localhost:9999",
		"NEXT_PUBLIC_APP_URL":       "http://localhost:3001", // own-app key: handled by PublicURLOverrides
	}
	got := SiblingPublicURLOverrides(env, siblings)
	want := map[string]string{
		"NEXT_PUBLIC_DASHBOARD_URL": "http://dashboard.tapweft.test",
		"NEXT_PUBLIC_API_URL":       "http://api.tapweft.test/api/v1",
		"VITE_API_ENDPOINT":         "http://api.tapweft.test/graphql?v=1",
	}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
}

func TestPublicURLEnv_SiblingWorkspaceInContainer(t *testing.T) {
	files := map[string]string{
		"package.json":        `{"name":"root"}`,
		"apps/web/.env.local": "NEXT_PUBLIC_DASHBOARD_URL=http://localhost:3001\nNEXT_PUBLIC_API_URL=http://localhost:8000/api/v1\n",
	}
	yaml := `version: 2
apps:
  web:
    runtime: node
    package_manager: pnpm
    command: corepack pnpm --filter ./apps/web run dev -H 0.0.0.0
    port: 3000
  dashboard:
    runtime: node
    package_manager: pnpm
    command: corepack pnpm --filter ./apps/dashboard run dev -H 0.0.0.0
    port: 3001
  api:
    runtime: proxy
    port: 8000
`
	ctx := testContext(t, yaml, files)
	env := plan(t, ctx, "web").Containers[0].Environment
	if env["NEXT_PUBLIC_DASHBOARD_URL"] != "http://dashboard.shop.localhost" {
		t.Errorf("NEXT_PUBLIC_DASHBOARD_URL = %q", env["NEXT_PUBLIC_DASHBOARD_URL"])
	}
	if env["NEXT_PUBLIC_API_URL"] != "http://api.shop.localhost/api/v1" {
		t.Errorf("NEXT_PUBLIC_API_URL = %q", env["NEXT_PUBLIC_API_URL"])
	}
}
