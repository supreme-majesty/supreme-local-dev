package orchestrate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/supreme-majesty/supreme-local-dev/internal/project"
	appruntime "github.com/supreme-majesty/supreme-local-dev/internal/runtime"
)

func TestGhostComposeOverride(t *testing.T) {
	var resolved composeConfig
	if err := json.Unmarshal([]byte(`{
	  "name": "shop-exp",
	  "services": {
	    "app": {"container_name": "shop-app", "networks": {"back": null, "proxy": null},
	            "environment": {"DB_DATABASE": "shop", "DATABASE_URL": "mysql://u:p@db/shop"}},
	    "db":  {"image": "mysql:8.0", "container_name": "shop-db", "networks": {"back": null}, "environment": {"MYSQL_DATABASE": "shop"}},
	    "web": {"networks": {"back": null}}
	  },
	  "volumes": {"data": {"name": "shop-data"}, "own": {"name": "shop-exp_own"}, "ext": {"name": "ext", "external": true}},
	  "networks": {"back": {"name": "shop-net"}, "proxy": {"name": "proxy", "external": true}}
	}`), &resolved); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "shop-exp")
	stack := &appruntime.ComposeStack{Dir: root, Files: []string{"compose.yaml"}}
	names := ghostRenames(ghostComposeProject(root, stack), &resolved)
	env := ghostDatabaseEnv(&project.Ghost{Database: "shop_exp_db"}, &resolved)
	out, err := buildComposeOverride(&ProjectSpec{Identity: &project.Identity{ID: "x"}}, stack, &resolved, env, names)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	for _, want := range []string{
		"container_name: shop-exp-app", "container_name: shop-exp-db", "- shop-app", "- shop-db",
		"DB_DATABASE: shop_exp_db", "MYSQL_DATABASE: shop_exp_db", "DATABASE_URL: mysql://u:p@db/shop_exp_db",
		"name: shop-exp_data", "name: shop-exp_back",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("override misses %q:\n%s", want, got)
		}
	}
	for _, no := range []string{"shop-exp-web", "own:", "ext:", "proxy:"} {
		if strings.Contains(got, no) {
			t.Errorf("override has %q:\n%s", no, got)
		}
	}
	if len(names.shared) != 2 {
		t.Errorf("shared = %v", names.shared)
	}
}

func TestGhostComposeProject(t *testing.T) {
	for _, c := range [][3]string{
		{"/w/Shop Exp.v2", "/w/Shop Exp.v2", "shopexpv2"},
		{"/w/shop-exp", "/w/shop-exp/docker/dev", "shop-exp-docker-dev"},
	} {
		if got := ghostComposeProject(c[0], &appruntime.ComposeStack{Dir: c[1]}); got != c[2] {
			t.Errorf("%v = %q", c, got)
		}
	}
}

func TestLoadGhost(t *testing.T) {
	root := t.TempDir()
	if g, err := project.LoadGhost(root); g != nil || err != nil {
		t.Fatalf("ordinary project: %v, %v", g, err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".sld"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".sld", "ghost-of"), []byte("/w/shop\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if g, err := project.LoadGhost(root); g == nil || err != nil || g.Seed {
		t.Fatalf("older clone: %v, %v", g, err)
	}
}
