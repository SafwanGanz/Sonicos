package config

import (
	"bufio"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/SafwanGanz/Sonicos/internal/functions/shuttumani"
)

type Config struct {
	ShuttumaniAPIBaseURL string
	DatabaseDriver       string
	DatabaseURL          string
	Prefix               string
	Workers              int
	QueueSize            int
	CommandTimeout       time.Duration
	LogLevel             string
	DashboardPassword    string
	Port                 string
	PortExplicit         bool
	CORSAllowedOrigins   []string
	CloudPlatform        string
	HasPersistentVolume  bool
	CloudEphemeral       bool
	AutoApproveRequests  bool
	BlockedNumbers       []string
	OwnerJIDs            []string
	SudoNumbers          []string
	BotMode              string
	GeminiAPIKey         string
	GroqAPIKey           string
	ElevenLabsAPIKey     string
	TTSProvider          string
	TTSVoice             string
	AIProvider           string
	AIModel              string
}

func Load() (Config, error) {
	loadDotEnv(".env")

	rawPort := strings.TrimSpace(os.Getenv("PORT"))
	port := rawPort
	if port == "" {
		port = "8080"
	} else {
		p, err := strconv.Atoi(port)
		if err != nil || p < 1 || p > 65535 {
			return Config{}, fmt.Errorf("PORT must be an integer between 1 and 65535")
		}
	}

	platform, hasVolume := detectCloudPlatform()
	dbURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if dbURL == "" {
		return Config{}, fmt.Errorf("DATABASE_URL is required (PostgreSQL / Supabase connection string)")
	}
	dbDriver := normalizeDriver(env("DATABASE_DRIVER", "pgx"), dbURL)
	if dbDriver != "pgx" && dbDriver != "sqlite3" {
		return Config{}, fmt.Errorf("DATABASE_DRIVER must be pgx or sqlite3")
	}
	var err error
	if dbDriver == "pgx" {
		var normalized string
		normalized, err = normalizePostgresURL(dbURL)
		if err != nil {
			return Config{}, fmt.Errorf("invalid Postgres DATABASE_URL: %w", err)
		}
		dbURL = normalized
	}

	botMode := strings.ToLower(env("BOT_MODE", "public"))
	if botMode != "public" && botMode != "private" {
		return Config{}, fmt.Errorf("BOT_MODE must be public or private")
	}

	rawPrefix := env("BOT_PREFIX", "!")
	prefix, validPrefix := parseBotPrefix(rawPrefix)
	if !validPrefix {
		return Config{}, fmt.Errorf("BOT_PREFIX must be 1-3 non-space characters or 'off'")
	}

	cfg := Config{
		ShuttumaniAPIBaseURL: strings.TrimRight(env("SHUTTUMANI_API_BASE_URL", shuttumani.DefaultBaseURL), "/"),
		DatabaseDriver:       dbDriver,
		DatabaseURL:          dbURL,
		Prefix:               prefix,
		LogLevel:             strings.ToLower(env("LOG_LEVEL", "info")),
		DashboardPassword:    strings.TrimSpace(os.Getenv("DASHBOARD_PASSWORD")),
		Port:                 port,
		PortExplicit:         rawPort != "",
		CORSAllowedOrigins:   splitCSV(os.Getenv("CORS_ALLOWED_ORIGINS")),
		CloudPlatform:        platform,
		HasPersistentVolume:  hasVolume,
		CloudEphemeral:       ephemeralStorage(platform, dbDriver, dbURL),
		AutoApproveRequests:  envBool("AUTO_APPROVE_REQUESTS", false),
		BlockedNumbers:       splitCSV(os.Getenv("BLOCKED_NUMBERS")),
		OwnerJIDs:            mergeCSV(splitCSV(os.Getenv("BOT_OWNER_JIDS")), splitCSV(os.Getenv("BOT_OWNER"))),
		SudoNumbers:          mergeCSV(splitCSV(os.Getenv("BOT_SUDO")), splitCSV(os.Getenv("SUDO_NUMBERS"))),
		BotMode:              botMode,
		GeminiAPIKey:         strings.TrimSpace(os.Getenv("GEMINI_API_KEY")),
		GroqAPIKey:           strings.TrimSpace(os.Getenv("GROQ_API_KEY")),
		ElevenLabsAPIKey:     strings.TrimSpace(os.Getenv("ELEVENLABS_API_KEY")),
		TTSProvider:          strings.ToLower(env("TTS_PROVIDER", "auto")),
		TTSVoice:             strings.TrimSpace(os.Getenv("TTS_VOICE")),
		AIProvider:           strings.ToLower(env("AI_PROVIDER", "auto")),
		AIModel:              strings.TrimSpace(os.Getenv("AI_MODEL")),
	}
	if _, err := shuttumani.NewClient(cfg.ShuttumaniAPIBaseURL); err != nil {
		return Config{}, err
	}

	cfg.CommandTimeout, err = envDuration("COMMAND_TIMEOUT", 300*time.Second)
	if err != nil {
		return Config{}, err
	}
	cfg.Workers, err = envInt("WORKERS", 8)
	if err != nil {
		return Config{}, err
	}
	cfg.QueueSize, err = envInt("QUEUE_SIZE", 512)
	if err != nil {
		return Config{}, err
	}
	if cfg.Workers < 1 || cfg.Workers > 256 {
		return Config{}, fmt.Errorf("WORKERS must be between 1 and 256")
	}
	if cfg.QueueSize < cfg.Workers {
		return Config{}, fmt.Errorf("QUEUE_SIZE must be at least WORKERS")
	}
	if cfg.DatabaseDriver != "pgx" && cfg.DatabaseDriver != "sqlite3" {
		return Config{}, fmt.Errorf("DATABASE_DRIVER must be pgx or sqlite3")
	}
	if cfg.DatabaseURL == "" {
		return Config{}, fmt.Errorf("DATABASE_URL cannot be empty")
	}
	return cfg, nil
}

// Cloud reports the detected hosting platform, whether a persistent volume is
// attached, and whether the runtime is ephemeral.
func Cloud() (platform string, hasPersistentVolume bool, ephemeral bool) {
	platform, hasVolume := detectCloudPlatform()
	return platform, hasVolume, ephemeralStorage(platform, DBDriver(), os.Getenv("DATABASE_URL"))
}

// DBDriver returns the effective database driver using the same rules as Load.
func DBDriver() string {
	return normalizeDriver(env("DATABASE_DRIVER", "pgx"), os.Getenv("DATABASE_URL"))
}

func ephemeralStorage(platform, driver, dsn string) bool {
	if driver != "sqlite3" {
		return false
	}
	name, query, _ := strings.Cut(strings.TrimPrefix(dsn, "file:"), "?")
	params, _ := url.ParseQuery(query)
	if name == ":memory:" || name == "" || params.Get("mode") == "memory" {
		return true
	}
	if platform == "" {
		return false
	}
	mount := strings.TrimSpace(os.Getenv("RAILWAY_VOLUME_MOUNT_PATH"))
	if platform != "railway" || !filepath.IsAbs(mount) {
		return true
	}
	path, err := url.PathUnescape(name)
	if err != nil {
		return true
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return true
	}
	rel, err := filepath.Rel(mount, abs)
	return err != nil || !filepath.IsLocal(rel)
}

func detectCloudPlatform() (platform string, hasVolume bool) {
	if envSet("RAILWAY_ENVIRONMENT") || envSet("RAILWAY_PROJECT_ID") || envSet("RAILWAY_SERVICE_ID") {
		return "railway", envSet("RAILWAY_VOLUME_MOUNT_PATH")
	}
	if envSet("DYNO") || envSet("HEROKU_APP_ID") || envSet("HEROKU_APP_NAME") {
		return "heroku", false
	}
	return "", true
}

func envSet(key string) bool {
	return strings.TrimSpace(os.Getenv(key)) != ""
}

func normalizeDriver(driver, dbURL string) string {
	lowerURL := strings.ToLower(strings.TrimSpace(dbURL))
	if strings.HasPrefix(lowerURL, "postgres://") || strings.HasPrefix(lowerURL, "postgresql://") {
		return "pgx"
	}
	if strings.HasPrefix(lowerURL, "file:") {
		return "sqlite3"
	}
	switch strings.ToLower(strings.TrimSpace(driver)) {
	case "postgres", "postgresql", "pgx":
		return "pgx"
	case "sqlite", "sqlite3":
		return "sqlite3"
	default:
		return strings.ToLower(strings.TrimSpace(driver))
	}
}

func normalizePostgresURL(rawURL string) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || (u.Host == "" && strings.Contains(trimmed, "@")) || strings.Contains(u.Fragment, "@") {
		if repaired, ok := repairUnencodedPasswordURI(trimmed); ok {
			if u2, err2 := url.Parse(repaired); err2 == nil {
				u, err = u2, nil
			}
		}
	}
	if err != nil {
		return "", err
	}
	if u.Scheme == "" {
		return trimmed, nil
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	q := u.Query()

	if host != "" && !isLocalHost(host) && !q.Has("sslmode") {
		q.Set("sslmode", "require")
	}

	if (port == "6543" || (strings.Contains(host, "pooler.supabase.com") && port != "5432")) && !q.Has("default_query_exec_mode") {
		q.Set("default_query_exec_mode", "simple_protocol")
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func repairUnencodedPasswordURI(raw string) (string, bool) {
	schemeIdx := strings.Index(raw, "://")
	if schemeIdx <= 0 {
		return "", false
	}
	scheme := raw[:schemeIdx]
	rest := raw[schemeIdx+3:]
	atIdx := strings.LastIndex(rest, "@")
	if atIdx <= 0 || atIdx == len(rest)-1 {
		return "", false
	}
	userinfo := rest[:atIdx]
	hostAndPath := rest[atIdx+1:]
	user, pass, hasPass := strings.Cut(userinfo, ":")
	if !hasPass {
		return "", false
	}
	return scheme + "://" + url.UserPassword(user, pass).String() + "@" + hostAndPath, true
}

func isLocalHost(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1" || host == "postgres" || host == "db"
}

func parseBotPrefix(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	switch strings.ToLower(trimmed) {
	case "off", "none", "disable", "clear":
		return "", true
	case "":
		return "", false
	}
	for _, r := range trimmed {
		if unicode.IsSpace(r) {
			return "", false
		}
	}
	if utf8.RuneCountInString(trimmed) > 3 {
		return "", false
	}
	return trimmed, true
}

func env(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func envInt(key string, fallback int) (int, error) {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback, nil
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer: %w", key, err)
	}
	return parsed, nil
}

func envBool(key string, fallback bool) bool {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	return strings.ToLower(value) == "true" || value == "1" || strings.ToLower(value) == "yes"
}

func envDuration(key string, fallback time.Duration) (time.Duration, error) {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback, nil
	}
	parsed, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("%s must be a duration like 180s or 3m: %w", key, err)
	}
	if parsed <= 0 {
		return 0, fmt.Errorf("%s must be positive", key)
	}
	return parsed, nil
}

func mergeCSV(lists ...[]string) []string {
	var out []string
	seen := map[string]struct{}{}
	for _, list := range lists {
		for _, v := range list {
			key := strings.ToLower(strings.TrimSpace(v))
			if key == "" {
				continue
			}
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, v)
		}
	}
	return out
}

func splitCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" {
			out = append(out, strings.TrimRight(trimmed, "/"))
		}
	}
	return out
}

// loadDotEnv loads KEY=VALUE pairs from path into the process environment
// without overwriting variables that are already set (e.g. Railway/Docker/shell).
func loadDotEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "export ") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		if _, exists := os.LookupEnv(key); exists {
			continue
		}
		val = parseDotEnvValue(strings.TrimSpace(val))
		_ = os.Setenv(key, val)
	}
}

func parseDotEnvValue(raw string) string {
	if len(raw) >= 2 {
		if (raw[0] == '"' && raw[len(raw)-1] == '"') || (raw[0] == '\'' && raw[len(raw)-1] == '\'') {
			return raw[1 : len(raw)-1]
		}
	}
	if idx := strings.Index(raw, " #"); idx >= 0 {
		raw = strings.TrimSpace(raw[:idx])
	}
	return raw
}
