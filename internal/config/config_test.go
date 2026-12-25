package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizePostgresURLSupabasePooler(t *testing.T) {
	txPooler, err := normalizePostgresURL("postgresql://postgres.ref:pass@aws-0-us-east-1.pooler.supabase.com:6543/postgres")
	if err != nil {
		t.Fatalf("normalize tx pooler: %v", err)
	}
	if !strings.Contains(txPooler, "default_query_exec_mode=simple_protocol") {
		t.Fatalf("expected simple_protocol on port 6543, got %s", txPooler)
	}
	if !strings.Contains(txPooler, "sslmode=require") {
		t.Fatalf("expected sslmode=require, got %s", txPooler)
	}

	sessPooler, err := normalizePostgresURL("postgresql://postgres.ref:pass@aws-0-us-east-1.pooler.supabase.com:5432/postgres")
	if err != nil {
		t.Fatalf("normalize session pooler: %v", err)
	}
	if strings.Contains(sessPooler, "default_query_exec_mode=simple_protocol") {
		t.Fatalf("did not expect simple_protocol on port 5432 session pooler, got %s", sessPooler)
	}
}

func TestLoadBotModeAndSudoNumbers(t *testing.T) {
	t.Setenv("DATABASE_URL", "file:./data/test.db")

	t.Setenv("BOT_MODE", "")
	t.Setenv("BOT_SUDO", "+15550001111, 15550002222@s.whatsapp.net")
	t.Setenv("SUDO_NUMBERS", "15550002222@s.whatsapp.net, 15550003333")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load default mode: %v", err)
	}
	if cfg.BotMode != "public" {
		t.Fatalf("expected default BotMode public, got %q", cfg.BotMode)
	}
	if len(cfg.SudoNumbers) != 3 {
		t.Fatalf("expected 3 merged SudoNumbers, got %v", cfg.SudoNumbers)
	}

	t.Setenv("BOT_MODE", "PRIVATE")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load private mode: %v", err)
	}
	if cfg.BotMode != "private" {
		t.Fatalf("expected BotMode private, got %q", cfg.BotMode)
	}

	t.Setenv("BOT_MODE", "friends-only")
	if _, err := Load(); err == nil {
		t.Fatal("expected error for invalid BOT_MODE")
	}
}

func TestLoadShuttumaniBaseURL(t *testing.T) {
	t.Setenv("DATABASE_URL", "file:./data/test.db")
	t.Setenv("SHUTTUMANI_API_BASE_URL", "https://voice.example.test/root/")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ShuttumaniAPIBaseURL != "https://voice.example.test/root" {
		t.Fatalf("unexpected Shuttumani base URL %q", cfg.ShuttumaniAPIBaseURL)
	}

	t.Setenv("SHUTTUMANI_API_BASE_URL", "file:///tmp/api")
	if _, err := Load(); err == nil {
		t.Fatal("expected invalid Shuttumani base URL error")
	}
}

func TestLoadDotEnvDoesNotOverrideExistingEnv(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	content := strings.Join([]string{
		"# comment",
		"BOT_OWNER=917736889417 # inline comment",
		"export BOT_MODE='private'",
		`BOT_SUDO="15550001111,15550002222"`,
	}, "\n")
	if err := os.WriteFile(envPath, []byte(content), 0o600); err != nil {
		t.Fatalf("write .env: %v", err)
	}

	// Existing env var must take precedence over .env; missing ones should be populated.
	t.Setenv("BOT_MODE", "public")
	t.Setenv("BOT_OWNER", "")
	_ = os.Unsetenv("BOT_OWNER")
	_ = os.Unsetenv("BOT_SUDO")
	t.Cleanup(func() {
		_ = os.Unsetenv("BOT_OWNER")
		_ = os.Unsetenv("BOT_SUDO")
	})

	loadDotEnv(envPath)

	if got := os.Getenv("BOT_OWNER"); got != "917736889417" {
		t.Fatalf("expected BOT_OWNER from .env, got %q", got)
	}
	if got := os.Getenv("BOT_MODE"); got != "public" {
		t.Fatalf("expected existing BOT_MODE to win over .env, got %q", got)
	}
	if got := os.Getenv("BOT_SUDO"); got != "15550001111,15550002222" {
		t.Fatalf("expected unquoted/stripped BOT_SUDO, got %q", got)
	}
}

func TestRailwayStorage(t *testing.T) {
	t.Setenv("RAILWAY_PROJECT_ID", "test")
	for _, tc := range []struct {
		dsn, mount, driver string
		temporary          bool
	}{
		{"file:/app/data/bot.db?_journal_mode=WAL", "", "sqlite3", true},
		{"file:/app/data/bot.db", "/app/data", "sqlite3", false},
		{"file:/app/data-other/bot.db", "/app/data", "sqlite3", true},
		{"file:/app/data/../bot.db", "/app/data", "sqlite3", true},
		{"postgresql://localhost/bot", "", "pgx", false},
	} {
		t.Setenv("DATABASE_URL", tc.dsn)
		t.Setenv("DATABASE_DRIVER", "sqlite3")
		t.Setenv("RAILWAY_VOLUME_MOUNT_PATH", tc.mount)
		cfg, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		_, _, temporary := Cloud()
		if cfg.CloudEphemeral != tc.temporary || temporary != tc.temporary || DBDriver() != tc.driver || cfg.DatabaseDriver != tc.driver {
			t.Errorf("storage mismatch for %v", tc)
		}
	}
}
