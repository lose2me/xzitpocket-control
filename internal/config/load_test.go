package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func useTempConfigDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	previous, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(previous); err != nil {
			t.Error(err)
		}
	})
	return dir
}

func writeEnv(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "data"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "data", ".env"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLoadCreatesDefaultConfigWhenMissing(t *testing.T) {
	dir := useTempConfigDir(t)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Addr != "127.0.0.1:8080" || cfg.DBPath != "data/control.db" || cfg.AdminKey != "change-me" {
		t.Fatalf("defaults = %+v", cfg)
	}
	if len(cfg.TokenPepper) < 32 || len(cfg.IDPepper) < 32 || len(cfg.EncryptionKey) != 32 {
		t.Fatalf("generated secrets = %d/%d/%d", len(cfg.TokenPepper), len(cfg.IDPepper), len(cfg.EncryptionKey))
	}
	raw, err := os.ReadFile(filepath.Join(dir, "data", ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "CONTROL_ADDR=127.0.0.1:8080") {
		t.Fatalf("written env = %q", raw)
	}
	info, err := os.Stat(filepath.Join(dir, "data", ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("env mode = %o", info.Mode().Perm())
	}
}

func TestLoadRejectsBrokenConfigFiles(t *testing.T) {
	cases := map[string]string{
		"invalid line":  "CONTROL_ADDR\n",
		"invalid key":   "BAD-KEY=1\n",
		"missing token": "CONTROL_ID_PEPPER=id-pepper\nCONTROL_ENCRYPTION_KEY=MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY\n",
		"short pepper":  "CONTROL_TOKEN_PEPPER=c2hvcnQ\nCONTROL_ID_PEPPER=id-pepper\nCONTROL_ENCRYPTION_KEY=MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY\n",
		"bad encoding":  "CONTROL_TOKEN_PEPPER=!!!\nCONTROL_ID_PEPPER=id-pepper\nCONTROL_ENCRYPTION_KEY=MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY\n",
		"bad key size":  "CONTROL_TOKEN_PEPPER=YWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWE\nCONTROL_ID_PEPPER=id-pepper\nCONTROL_ENCRYPTION_KEY=c2hvcnQ\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			dir := useTempConfigDir(t)
			writeEnv(t, dir, body)
			if _, err := Load(); err == nil {
				t.Fatalf("expected %s to fail", name)
			}
		})
	}
}
