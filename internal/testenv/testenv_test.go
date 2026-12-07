package testenv

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestIsPHPTestCommand(t *testing.T) {
	shouldMatch := [][]string{
		{"php", "artisan", "test"},
		{"php", "artisan", "test", "--filter=OrderTest"},
		{"php", "-d", "memory_limit=512M", "artisan", "test"},
		{"artisan", "test"},
		{"./vendor/bin/phpunit"},
		{"vendor/bin/phpunit", "tests/Feature"},
		{"phpunit", "--stop-on-failure"},
		{"./vendor/bin/pest", "--parallel"},
		{"php", "vendor/bin/pest"},
		{"composer", "test"},
		{"composer", "run", "test"},
	}
	for _, cmd := range shouldMatch {
		if !IsPHPTestCommand(cmd) {
			t.Errorf("IsPHPTestCommand(%v) = false, want true", cmd)
		}
	}

	shouldNotMatch := [][]string{
		{"php", "artisan", "migrate"},
		{"php", "artisan", "migrate:fresh", "--seed"},
		{"php", "artisan", "tinker"},
		{"php", "artisan", "queue:work"},
		{"php", "-v"},
		{"composer", "install"},
		{"npm", "test"},
		{"go", "test", "./..."},
	}
	for _, cmd := range shouldNotMatch {
		if IsPHPTestCommand(cmd) {
			t.Errorf("IsPHPTestCommand(%v) = true, want false", cmd)
		}
	}
}

func TestWrapExecCommandRespectsPHPUnitAndEnvTesting(t *testing.T) {
	// 1. Default Laravel phpunit.xml (DB_DATABASE=testing without force="true")
	dir1 := t.TempDir()
	phpunitDefault := `<?xml version="1.0" encoding="UTF-8"?>
<phpunit>
  <php>
    <env name="APP_ENV" value="testing"/>
    <env name="DB_DATABASE" value="testing"/>
  </php>
</phpunit>`
	if err := os.WriteFile(filepath.Join(dir1, "phpunit.xml"), []byte(phpunitDefault), 0o644); err != nil {
		t.Fatal(err)
	}
	wrapped, applied, _ := WrapExecCommand(dir1, []string{"php", "artisan", "test", "--filter=UserTest"}, nil)
	if !applied {
		t.Fatal("expected WrapExecCommand to isolate php artisan test")
	}
	wantPrefix := []string{"env", "-u", "DATABASE_URL", "-u", "DB_URL", "APP_ENV=testing", "APP_CONFIG_CACHE=" + DisabledConfigCachePath, "DB_DATABASE=testing", "php", "artisan", "test", "--filter=UserTest"}
	if !slices.Equal(wrapped, wantPrefix) {
		t.Fatalf("wrapped = %v\nwant    = %v", wrapped, wantPrefix)
	}

	// 2. Non-test command is never altered.
	plain, applied, _ := WrapExecCommand(dir1, []string{"php", "artisan", "migrate"}, nil)
	if applied || !slices.Equal(plain, []string{"php", "artisan", "migrate"}) {
		t.Fatalf("non-test command was altered: applied=%v cmd=%v", applied, plain)
	}

	// 3. Project with phpunit.xml configured for SQLite :memory:
	dir2 := t.TempDir()
	phpunitSQLite := `<?xml version="1.0" encoding="UTF-8"?>
<phpunit><php>
  <env name="DB_CONNECTION" value="sqlite"/>
  <env name="DB_DATABASE" value=":memory:"/>
</php></phpunit>`
	if err := os.WriteFile(filepath.Join(dir2, "phpunit.xml"), []byte(phpunitSQLite), 0o644); err != nil {
		t.Fatal(err)
	}
	wrapped2, applied, _ := WrapExecCommand(dir2, []string{"./vendor/bin/pest"}, nil)
	if !applied || !slices.Contains(wrapped2, "DB_CONNECTION=sqlite") || !slices.Contains(wrapped2, "DB_DATABASE=:memory:") {
		t.Fatalf("sqlite phpunit.xml not respected: %v", wrapped2)
	}

	// 4. Project with .env.testing custom database takes precedence over phpunit.xml.
	if err := os.WriteFile(filepath.Join(dir2, ".env.testing"), []byte("DB_CONNECTION=mysql\nDB_DATABASE=custom_ci_test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wrapped3, applied, _ := WrapExecCommand(dir2, []string{"php", "artisan", "test"}, nil)
	if !applied || !slices.Contains(wrapped3, "DB_DATABASE=custom_ci_test") || !slices.Contains(wrapped3, "DB_CONNECTION=mysql") {
		t.Fatalf(".env.testing not respected: %v", wrapped3)
	}

	// 5. Explicit caller override takes highest precedence.
	wrapped4, applied, _ := WrapExecCommand(dir2, []string{"php", "artisan", "test"}, []string{"DB_DATABASE=explicit_test_db"})
	if !applied || !slices.Contains(wrapped4, "DB_DATABASE=explicit_test_db") {
		t.Fatalf("caller override not respected: %v", wrapped4)
	}
}

func TestWrapShellCommand(t *testing.T) {
	dir := t.TempDir()
	cmd, applied, _ := WrapShellCommand(dir, "php artisan test --compact")
	if !applied {
		t.Fatal("expected shell command to be wrapped")
	}
	if !strings.Contains(cmd, "unset DATABASE_URL DB_URL") || !strings.Contains(cmd, "export DB_DATABASE='testing'") {
		t.Fatalf("unexpected wrapped shell cmd: %s", cmd)
	}

	// Explicit inline DB_DATABASE override is preserved.
	cmd2, applied, _ := WrapShellCommand(dir, "DB_DATABASE=special_test php artisan test")
	if !applied {
		t.Fatal("expected inline-override test command to unset DATABASE_URL")
	}
	if !strings.Contains(cmd2, "unset DATABASE_URL DB_URL") || strings.Contains(cmd2, "export DB_DATABASE=") {
		t.Fatalf("inline DB_DATABASE should not be overwritten: %s", cmd2)
	}

	// Non-test command is untouched.
	cmd3, applied, _ := WrapShellCommand(dir, "php artisan migrate")
	if applied || cmd3 != "php artisan migrate" {
		t.Fatalf("non-test shell cmd modified: %q", cmd3)
	}
}

