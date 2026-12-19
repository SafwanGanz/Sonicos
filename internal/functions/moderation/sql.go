package moderation

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/SafwanGanz/Sonicos/internal/commands"
)

const (
	sqlCacheTTL               = 60 * time.Second
	sqlCacheMaxEntries        = 2000
	seenStickerTTL            = 24 * time.Hour
	defaultAntiLoudDB         = -6.0
	maxStagedMediaSize        = 10 << 20
	maxReactionStickerBytes   = 1 << 20
	maxReactionLibraryEntries = 100
	maxWelcomeBgBytes         = 2 << 20
)

func normHash(h string) string {
	return strings.ToLower(strings.TrimSpace(h))
}

func rateKey(groupJID, bucket, userID string) string {
	return groupJID + ":" + bucket + ":" + userID
}

func normReactionEmojiKey(raw string) string {
	cleaned := strings.TrimSpace(raw)
	cleaned = strings.ReplaceAll(cleaned, "\uFE0F", "")
	cleaned = strings.ReplaceAll(cleaned, "\uFE0E", "")
	return strings.ToLower(cleaned)
}

type rateBucket struct {
	count     int
	expiresAt time.Time
}

type cachedShields struct {
	shields   command.GroupShields
	expiresAt time.Time
}

type cachedBanned struct {
	byFile    map[string]command.BannedSticker
	byAudio   map[string]command.BannedSticker
	expiresAt time.Time
}

type cachedSeen struct {
	info      command.StickerInfo
	expiresAt time.Time
}

type cachedWelcome struct {
	settings  WelcomeSettings
	expiresAt time.Time
}

type cachedGroupConfig struct {
	cfg       command.GroupConfig
	expiresAt time.Time
}

type cachedFAQ struct {
	items     []command.FAQTrigger
	expiresAt time.Time
}

type SQLStore struct {
	db               *sql.DB
	isPostgres       bool
	rateMu           sync.Mutex
	rates            map[string]rateBucket
	cacheMu          sync.RWMutex
	shieldsCache     map[string]cachedShields
	bannedCache      map[string]cachedBanned
	seenCache        map[string]cachedSeen
	welcomeCache     map[string]cachedWelcome
	groupConfigCache map[string]cachedGroupConfig
	faqCache         map[string]cachedFAQ
}

func NewSQLStore(ctx context.Context, db *sql.DB, driver string) (*SQLStore, error) {
	if db == nil {
		return nil, errors.New("sql database handle is required")
	}
	lower := strings.ToLower(strings.TrimSpace(driver))
	store := &SQLStore{
		db:               db,
		isPostgres:       lower == "pgx" || strings.HasPrefix(lower, "postgres"),
		rates:            make(map[string]rateBucket),
		shieldsCache:     make(map[string]cachedShields),
		bannedCache:      make(map[string]cachedBanned),
		seenCache:        make(map[string]cachedSeen),
		welcomeCache:     make(map[string]cachedWelcome),
		groupConfigCache: make(map[string]cachedGroupConfig),
		faqCache:         make(map[string]cachedFAQ),
	}
	if err := store.initSchema(ctx); err != nil {
		return nil, err
	}
	return store, nil
}

func (s *SQLStore) initSchema(ctx context.Context) error {
	blobType := "BLOB"
	if s.isPostgres {
		blobType = "bytea"
	}
	stmts := []string{
		rulesDDL,
		playersDDL, roundsDDL, roundPromptsDDL,
		`CREATE INDEX IF NOT EXISTS sonicos_rules_group ON sonicos_rules (group_jid, enabled)`,
		`CREATE TABLE IF NOT EXISTS sonicos_banned_stickers (
			group_jid TEXT NOT NULL,
			file_sha256 TEXT NOT NULL DEFAULT '',
			audio_sha256 TEXT NOT NULL DEFAULT '',
			reason TEXT NOT NULL DEFAULT '',
			added_by TEXT NOT NULL DEFAULT '',
			added_at BIGINT NOT NULL,
			PRIMARY KEY (group_jid, file_sha256, audio_sha256)
		)`,
		`CREATE TABLE IF NOT EXISTS sonicos_strikes (
			group_jid TEXT NOT NULL,
			user_id TEXT NOT NULL,
			strikes INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (group_jid, user_id)
		)`,
		`CREATE TABLE IF NOT EXISTS sonicos_group_message_restrictions (
			group_jid TEXT NOT NULL,
			user_jid TEXT NOT NULL,
			message_type TEXT NOT NULL,
			PRIMARY KEY (group_jid, user_jid, message_type)
		)`,
		`CREATE TABLE IF NOT EXISTS sonicos_link_blacklist (
			group_jid TEXT NOT NULL,
			user_jid TEXT NOT NULL,
			canonical_jid TEXT NOT NULL,
			added_by TEXT NOT NULL DEFAULT '',
			added_at BIGINT NOT NULL,
			PRIMARY KEY (group_jid, user_jid)
		)`,
		`CREATE TABLE IF NOT EXISTS sonicos_seen_stickers (
			group_jid TEXT NOT NULL,
			message_id TEXT NOT NULL,
			payload TEXT NOT NULL,
			expires_at BIGINT NOT NULL,
			PRIMARY KEY (group_jid, message_id)
		)`,
		`CREATE TABLE IF NOT EXISTS sonicos_group_shields (
			group_jid TEXT NOT NULL,
			field TEXT NOT NULL,
			value TEXT NOT NULL,
			PRIMARY KEY (group_jid, field)
		)`,
		`CREATE TABLE IF NOT EXISTS sonicos_staged_media (
			scope_key TEXT PRIMARY KEY,
			payload TEXT NOT NULL,
			expires_at BIGINT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS sonicos_reaction_stickers (
			owner_id TEXT NOT NULL,
			emoji_key TEXT NOT NULL,
			payload TEXT NOT NULL,
			PRIMARY KEY (owner_id, emoji_key)
		)`,
		`CREATE TABLE IF NOT EXISTS sonicos_welcome_settings (
			group_jid TEXT PRIMARY KEY,
			enabled INTEGER NOT NULL DEFAULT 0,
			custom_text TEXT NOT NULL DEFAULT '',
			updated_at BIGINT NOT NULL
		)`,
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS sonicos_welcome_backgrounds (
			group_jid TEXT PRIMARY KEY,
			mime_type TEXT NOT NULL,
			data %s NOT NULL,
			updated_at BIGINT NOT NULL
		)`, blobType),
		`CREATE TABLE IF NOT EXISTS sonicos_group_activity (
			group_jid TEXT NOT NULL,
			user_jid TEXT NOT NULL,
			display_name TEXT NOT NULL DEFAULT '',
			messages INTEGER NOT NULL DEFAULT 0,
			stickers INTEGER NOT NULL DEFAULT 0,
			last_seen BIGINT NOT NULL,
			PRIMARY KEY (group_jid, user_jid)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_sonicos_activity_top ON sonicos_group_activity (group_jid, messages DESC)`,
		`CREATE TABLE IF NOT EXISTS sonicos_reminders (
			id TEXT PRIMARY KEY,
			chat_jid TEXT NOT NULL,
			creator_jid TEXT NOT NULL,
			text TEXT NOT NULL,
			fire_at BIGINT NOT NULL,
			interval_sec BIGINT NOT NULL DEFAULT 0,
			created_at BIGINT NOT NULL,
			media_scope_key TEXT NOT NULL DEFAULT '',
			media_kind TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE INDEX IF NOT EXISTS idx_sonicos_reminders_due ON sonicos_reminders (fire_at)`,
		`CREATE TABLE IF NOT EXISTS sonicos_bot_settings (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL,
			updated_at BIGINT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS sonicos_afk (
			user_id TEXT PRIMARY KEY,
			reason TEXT NOT NULL DEFAULT '',
			since BIGINT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS sonicos_faq (
			id TEXT PRIMARY KEY,
			group_jid TEXT NOT NULL,
			trigger_type TEXT NOT NULL DEFAULT 'keyword',
			pattern TEXT NOT NULL,
			aliases TEXT NOT NULL DEFAULT '',
			response TEXT NOT NULL,
			created_by TEXT NOT NULL DEFAULT '',
			created_at BIGINT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_sonicos_faq_group ON sonicos_faq (group_jid)`,
		`CREATE TABLE IF NOT EXISTS sonicos_scheduled_actions (
			id TEXT PRIMARY KEY,
			group_jid TEXT NOT NULL,
			action TEXT NOT NULL,
			fire_at BIGINT NOT NULL,
			interval_sec BIGINT NOT NULL DEFAULT 0,
			created_by TEXT NOT NULL DEFAULT '',
			created_at BIGINT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_sonicos_sched_due ON sonicos_scheduled_actions (fire_at)`,
	}
	for _, stmt := range stmts {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("create moderation schema: %w", err)
		}
	}
	if err := s.ensureReminderMediaColumns(ctx); err != nil {
		return err
	}
	return s.ensureWeeklyWins(ctx)
}

func (s *SQLStore) ensureReminderMediaColumns(ctx context.Context) error {
	if s.isPostgres {
		for _, stmt := range []string{
			`ALTER TABLE sonicos_reminders ADD COLUMN IF NOT EXISTS media_scope_key TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE sonicos_reminders ADD COLUMN IF NOT EXISTS media_kind TEXT NOT NULL DEFAULT ''`,
		} {
			if _, err := s.db.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("alter reminders schema: %w", err)
			}
		}
		return nil
	}
	rows, err := s.db.QueryContext(ctx, `PRAGMA table_info(sonicos_reminders)`)
	if err != nil {
		return fmt.Errorf("inspect reminders schema: %w", err)
	}
	cols := map[string]bool{}
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err == nil {
			cols[strings.ToLower(name)] = true
		}
	}
	rows.Close()
	for _, col := range []string{"media_scope_key", "media_kind"} {
		if !cols[col] {
			if _, err := s.db.ExecContext(ctx, fmt.Sprintf(`ALTER TABLE sonicos_reminders ADD COLUMN %s TEXT NOT NULL DEFAULT ''`, col)); err != nil {
				return fmt.Errorf("add reminder column %s: %w", col, err)
			}
		}
	}
	return nil
}

func (s *SQLStore) rebind(query string) string {
	if !s.isPostgres || !strings.Contains(query, "?") {
		return query
	}
	var b strings.Builder
	b.Grow(len(query) + 8)
	n := 1
	for i := 0; i < len(query); i++ {
		if query[i] == '?' {
			b.WriteByte('$')
			b.WriteString(strconv.Itoa(n))
			n++
		} else {
			b.WriteByte(query[i])
		}
	}
	return b.String()
}

func pruneCacheMap[V any](m map[string]V, expiresFn func(V) time.Time, now time.Time) {
	if len(m) < sqlCacheMaxEntries {
		return
	}
	for k, v := range m {
		if !now.Before(expiresFn(v)) {
			delete(m, k)
		}
	}
	if len(m) >= sqlCacheMaxEntries {
		clear(m)
	}
}

func (s *SQLStore) invalidateBanned(groupJID string) {
	s.cacheMu.Lock()
	delete(s.bannedCache, groupJID)
	s.cacheMu.Unlock()
}

func (s *SQLStore) loadBannedGroup(ctx context.Context, groupJID string) (cachedBanned, error) {
	now := time.Now()
	s.cacheMu.RLock()
	if s.bannedCache != nil {
		if entry, ok := s.bannedCache[groupJID]; ok && now.Before(entry.expiresAt) {
			s.cacheMu.RUnlock()
			return entry, nil
		}
	}
	s.cacheMu.RUnlock()

	entries, err := s.ListBannedStickers(ctx, groupJID)
	if err != nil {
		return cachedBanned{}, err
	}

	byFile := make(map[string]command.BannedSticker, len(entries))
	byAudio := make(map[string]command.BannedSticker, len(entries))
	for _, entry := range entries {
		if fh := normHash(entry.FileSHA256); fh != "" {
			if _, exists := byFile[fh]; !exists {
				byFile[fh] = entry
			}
		}
		if ah := normHash(entry.AudioSHA256); ah != "" {
			if _, exists := byAudio[ah]; !exists {
				byAudio[ah] = entry
			}
		}
	}

	cached := cachedBanned{
		byFile:    byFile,
		byAudio:   byAudio,
		expiresAt: time.Now().Add(sqlCacheTTL),
	}
	s.cacheMu.Lock()
	if s.bannedCache == nil {
		s.bannedCache = make(map[string]cachedBanned)
	}
	pruneCacheMap(s.bannedCache, func(v cachedBanned) time.Time { return v.expiresAt }, time.Now())
	s.bannedCache[groupJID] = cached
	s.cacheMu.Unlock()
	return cached, nil
}

func (s *SQLStore) BanSticker(ctx context.Context, groupJID string, entry command.BannedSticker) error {
	entry.FileSHA256 = normHash(entry.FileSHA256)
	entry.AudioSHA256 = normHash(entry.AudioSHA256)
	if entry.FileSHA256 == "" && entry.AudioSHA256 == "" {
		return errors.New("at least one of file or audio SHA-256 hash is required")
	}
	if entry.AddedAt == 0 {
		entry.AddedAt = time.Now().Unix()
	}
	query := s.rebind(`
		INSERT INTO sonicos_banned_stickers (group_jid, file_sha256, audio_sha256, reason, added_by, added_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (group_jid, file_sha256, audio_sha256)
		DO UPDATE SET reason = excluded.reason, added_by = excluded.added_by, added_at = excluded.added_at
	`)
	if _, err := s.db.ExecContext(ctx, query, groupJID, entry.FileSHA256, entry.AudioSHA256, entry.Reason, entry.AddedBy, entry.AddedAt); err != nil {
		return fmt.Errorf("store banned sticker: %w", err)
	}
	s.invalidateBanned(groupJID)
	return nil
}

func (s *SQLStore) UnbanSticker(ctx context.Context, groupJID, fileSHA256, audioSHA256 string) (bool, error) {
	fileHash := normHash(fileSHA256)
	audioHash := normHash(audioSHA256)
	if fileHash == "" && audioHash == "" {
		return false, nil
	}
	query := s.rebind(`
		DELETE FROM sonicos_banned_stickers
		WHERE group_jid = ?
		  AND ((? <> '' AND file_sha256 = ?) OR (? <> '' AND audio_sha256 = ?))
	`)
	res, err := s.db.ExecContext(ctx, query, groupJID, fileHash, fileHash, audioHash, audioHash)
	if err != nil {
		return false, fmt.Errorf("remove banned sticker: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("check deleted banned sticker rows: %w", err)
	}
	if n > 0 {
		s.invalidateBanned(groupJID)
	}
	return n > 0, nil
}

func (s *SQLStore) UnbanStickerByPrefix(ctx context.Context, groupJID, hashPrefix string) (bool, error) {
	prefix := normHash(hashPrefix)
	if len(prefix) < 6 {
		return false, errors.New("hash prefix must be at least 6 characters")
	}
	entries, err := s.ListBannedStickers(ctx, groupJID)
	if err != nil {
		return false, err
	}
	var matches []command.BannedSticker
	for _, entry := range entries {
		if (entry.FileSHA256 != "" && strings.HasPrefix(entry.FileSHA256, prefix)) ||
			(entry.AudioSHA256 != "" && strings.HasPrefix(entry.AudioSHA256, prefix)) {
			matches = append(matches, entry)
		}
	}
	if len(matches) == 0 {
		return false, nil
	}
	if len(matches) > 1 {
		return false, fmt.Errorf("hash prefix %q matches %d entries; provide more characters", prefix, len(matches))
	}
	return s.UnbanSticker(ctx, groupJID, matches[0].FileSHA256, matches[0].AudioSHA256)
}

func (s *SQLStore) IsStickerBanned(ctx context.Context, groupJID, fileSHA256, audioSHA256 string) (command.BannedSticker, bool, error) {
	fh := normHash(fileSHA256)
	ah := normHash(audioSHA256)
	if fh == "" && ah == "" {
		return command.BannedSticker{}, false, nil
	}
	cached, err := s.loadBannedGroup(ctx, groupJID)
	if err != nil {
		return command.BannedSticker{}, false, err
	}
	if fh != "" {
		if entry, ok := cached.byFile[fh]; ok {
			return entry, true, nil
		}
	}
	if ah != "" {
		if entry, ok := cached.byAudio[ah]; ok {
			return entry, true, nil
		}
	}
	return command.BannedSticker{}, false, nil
}

func (s *SQLStore) ListBannedStickers(ctx context.Context, groupJID string) ([]command.BannedSticker, error) {
	rows, err := s.db.QueryContext(ctx, s.rebind(`
		SELECT file_sha256, audio_sha256, reason, added_by, added_at
		FROM sonicos_banned_stickers
		WHERE group_jid = ?
		ORDER BY added_at ASC, file_sha256 ASC, audio_sha256 ASC
	`), groupJID)
	if err != nil {
		return nil, fmt.Errorf("list banned stickers: %w", err)
	}
	defer rows.Close()

	var out []command.BannedSticker
	for rows.Next() {
		var entry command.BannedSticker
		if err := rows.Scan(&entry.FileSHA256, &entry.AudioSHA256, &entry.Reason, &entry.AddedBy, &entry.AddedAt); err != nil {
			return nil, fmt.Errorf("scan banned sticker: %w", err)
		}
		out = append(out, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate banned stickers: %w", err)
	}
	return out, nil
}

func (s *SQLStore) AddStrike(ctx context.Context, groupJID, userID string) (int, error) {
	var strikes int
	err := s.db.QueryRowContext(ctx, s.rebind(`
		INSERT INTO sonicos_strikes (group_jid, user_id, strikes)
		VALUES (?, ?, 1)
		ON CONFLICT (group_jid, user_id)
		DO UPDATE SET strikes = sonicos_strikes.strikes + 1
		RETURNING strikes
	`), groupJID, userID).Scan(&strikes)
	if err != nil {
		return 0, fmt.Errorf("increment sticker strike: %w", err)
	}
	return strikes, nil
}

func (s *SQLStore) GetStrikes(ctx context.Context, groupJID, userID string) (int, error) {
	var strikes int
	err := s.db.QueryRowContext(ctx, s.rebind(`
		SELECT strikes FROM sonicos_strikes WHERE group_jid = ? AND user_id = ?
	`), groupJID, userID).Scan(&strikes)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("get sticker strikes: %w", err)
	}
	return strikes, nil
}

func (s *SQLStore) ResetStrikes(ctx context.Context, groupJID, userID string) error {
	if _, err := s.db.ExecContext(ctx, s.rebind(`
		DELETE FROM sonicos_strikes WHERE group_jid = ? AND user_id = ?
	`), groupJID, userID); err != nil {
		return fmt.Errorf("reset sticker strikes: %w", err)
	}
	return nil
}

var supportedGroupMessageTypes = map[string]struct{}{
	"text": {}, "video": {}, "audio": {}, "sticker": {}, "document": {}, "image": {},
}

func (s *SQLStore) SetGroupMessageRestrictions(ctx context.Context, groupJID string, userJIDs, messageTypes []string) error {
	groupJID = strings.ToLower(strings.TrimSpace(groupJID))
	if groupJID == "" {
		return errors.New("group JID is required")
	}

	users := make([]string, 0, len(userJIDs))
	seenUsers := make(map[string]struct{}, len(userJIDs))
	for _, jid := range userJIDs {
		jid = strings.ToLower(strings.TrimSpace(jid))
		if jid == "" {
			return errors.New("user JID is required")
		}
		if _, ok := seenUsers[jid]; ok {
			continue
		}
		seenUsers[jid] = struct{}{}
		users = append(users, jid)
	}
	if len(users) == 0 {
		return errors.New("at least one user JID is required")
	}

	types := make([]string, 0, len(messageTypes))
	seenTypes := make(map[string]struct{}, len(messageTypes))
	for _, messageType := range messageTypes {
		messageType = strings.ToLower(strings.TrimSpace(messageType))
		if _, ok := supportedGroupMessageTypes[messageType]; !ok {
			return fmt.Errorf("unsupported restricted message type %q", messageType)
		}
		if _, ok := seenTypes[messageType]; ok {
			continue
		}
		seenTypes[messageType] = struct{}{}
		types = append(types, messageType)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin group message restriction update: %w", err)
	}
	defer tx.Rollback()

	for _, userJID := range users {
		if _, err := tx.ExecContext(ctx, s.rebind(`
			DELETE FROM sonicos_group_message_restrictions WHERE group_jid = ? AND user_jid = ?
		`), groupJID, userJID); err != nil {
			return fmt.Errorf("replace restrictions for %s: %w", userJID, err)
		}
		for _, messageType := range types {
			if _, err := tx.ExecContext(ctx, s.rebind(`
				INSERT INTO sonicos_group_message_restrictions (group_jid, user_jid, message_type)
				VALUES (?, ?, ?)
			`), groupJID, userJID, messageType); err != nil {
				return fmt.Errorf("save %s restriction for %s: %w", messageType, userJID, err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit group message restrictions: %w", err)
	}
	return nil
}

func (s *SQLStore) IsGroupMessageRestricted(ctx context.Context, groupJID string, userJIDs []string, messageType string) (bool, error) {
	groupJID = strings.ToLower(strings.TrimSpace(groupJID))
	messageType = strings.ToLower(strings.TrimSpace(messageType))
	if groupJID == "" || len(userJIDs) == 0 {
		return false, nil
	}
	if _, ok := supportedGroupMessageTypes[messageType]; !ok {
		return false, fmt.Errorf("unsupported restricted message type %q", messageType)
	}

	users := make([]string, 0, len(userJIDs))
	seen := make(map[string]struct{}, len(userJIDs))
	for _, jid := range userJIDs {
		jid = strings.ToLower(strings.TrimSpace(jid))
		if jid == "" {
			continue
		}
		if _, ok := seen[jid]; ok {
			continue
		}
		seen[jid] = struct{}{}
		users = append(users, jid)
	}
	if len(users) == 0 {
		return false, nil
	}

	placeholders := strings.TrimRight(strings.Repeat("?,", len(users)), ",")
	args := make([]any, 0, len(users)+2)
	args = append(args, groupJID)
	for _, userJID := range users {
		args = append(args, userJID)
	}
	args = append(args, messageType)
	query := fmt.Sprintf(`
		SELECT 1 FROM sonicos_group_message_restrictions
		WHERE group_jid = ? AND user_jid IN (%s) AND message_type = ? LIMIT 1
	`, placeholders)
	var exists int
	err := s.db.QueryRowContext(ctx, s.rebind(query), args...).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check group message restriction: %w", err)
	}
	return true, nil
}

func normalizeLinkBlacklistJIDs(userJIDs []string) ([]string, error) {
	users := make([]string, 0, len(userJIDs))
	seen := make(map[string]struct{}, len(userJIDs))
	for _, jid := range userJIDs {
		jid = strings.ToLower(strings.TrimSpace(jid))
		user, server, ok := strings.Cut(jid, "@")
		if !ok || user == "" || server == "" {
			continue
		}
		switch server {
		case "s.whatsapp.net", "lid", "c.us":
		default:
			continue
		}
		if device := strings.IndexByte(user, ':'); device >= 0 {
			user = user[:device]
		}
		jid = user + "@" + server
		if _, ok := seen[jid]; ok {
			continue
		}
		seen[jid] = struct{}{}
		users = append(users, jid)
	}
	if len(users) == 0 {
		return nil, errors.New("at least one valid user JID is required")
	}
	return users, nil
}

func (s *SQLStore) AddLinkBlacklist(ctx context.Context, groupJID string, userJIDs []string, addedBy string) error {
	groupJID = strings.ToLower(strings.TrimSpace(groupJID))
	if groupJID == "" {
		return errors.New("group JID is required")
	}
	users, err := normalizeLinkBlacklistJIDs(userJIDs)
	if err != nil {
		return err
	}

	now := time.Now().Unix()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin link blacklist update: %w", err)
	}
	defer tx.Rollback()

	canonical := users[0]
	placeholders := strings.TrimRight(strings.Repeat("?,", len(users)), ",")
	mergeArgs := make([]any, 0, len(users)*2+2)
	mergeArgs = append(mergeArgs, canonical, groupJID)
	for _, userJID := range users {
		mergeArgs = append(mergeArgs, userJID)
	}
	for _, userJID := range users {
		mergeArgs = append(mergeArgs, userJID)
	}
	mergeQuery := fmt.Sprintf(`
		UPDATE sonicos_link_blacklist SET canonical_jid = ?
		WHERE group_jid = ? AND (user_jid IN (%s) OR canonical_jid IN (%s))
	`, placeholders, placeholders)
	if _, err := tx.ExecContext(ctx, s.rebind(mergeQuery), mergeArgs...); err != nil {
		return fmt.Errorf("merge link blacklist aliases: %w", err)
	}
	for _, userJID := range users {
		if _, err := tx.ExecContext(ctx, s.rebind(`
			INSERT INTO sonicos_link_blacklist (group_jid, user_jid, canonical_jid, added_by, added_at)
			VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (group_jid, user_jid) DO UPDATE SET canonical_jid = excluded.canonical_jid
		`), groupJID, userJID, canonical, addedBy, now); err != nil {
			return fmt.Errorf("add %s to link blacklist: %w", userJID, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit link blacklist update: %w", err)
	}
	return nil
}

func (s *SQLStore) IsLinkBlacklisted(ctx context.Context, groupJID string, userJIDs []string) (bool, error) {
	groupJID = strings.ToLower(strings.TrimSpace(groupJID))
	if groupJID == "" || len(userJIDs) == 0 {
		return false, nil
	}
	users, err := normalizeLinkBlacklistJIDs(userJIDs)
	if err != nil {
		return false, err
	}

	placeholders := strings.TrimRight(strings.Repeat("?,", len(users)), ",")
	args := make([]any, 0, len(users)+1)
	args = append(args, groupJID)
	for _, userJID := range users {
		args = append(args, userJID)
	}
	query := fmt.Sprintf(`
		SELECT 1 FROM sonicos_link_blacklist
		WHERE group_jid = ? AND user_jid IN (%s) LIMIT 1
	`, placeholders)
	var exists int
	err = s.db.QueryRowContext(ctx, s.rebind(query), args...).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check link blacklist: %w", err)
	}
	return true, nil
}

func (s *SQLStore) RemoveLinkBlacklist(ctx context.Context, groupJID string, userJIDs []string) (bool, error) {
	groupJID = strings.ToLower(strings.TrimSpace(groupJID))
	if groupJID == "" {
		return false, errors.New("group JID is required")
	}
	users, err := normalizeLinkBlacklistJIDs(userJIDs)
	if err != nil {
		return false, err
	}

	placeholders := strings.TrimRight(strings.Repeat("?,", len(users)), ",")
	args := make([]any, 0, len(users)*2+1)
	args = append(args, groupJID)
	for _, userJID := range users {
		args = append(args, userJID)
	}
	for _, userJID := range users {
		args = append(args, userJID)
	}
	query := fmt.Sprintf(`
		DELETE FROM sonicos_link_blacklist
		WHERE group_jid = ? AND (user_jid IN (%s) OR canonical_jid IN (%s))
	`, placeholders, placeholders)
	result, err := s.db.ExecContext(ctx, s.rebind(query), args...)
	if err != nil {
		return false, fmt.Errorf("remove link blacklist entry: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("count removed link blacklist entries: %w", err)
	}
	return affected > 0, nil
}

func (s *SQLStore) ListLinkBlacklist(ctx context.Context, groupJID string) ([]command.LinkBlacklistEntry, error) {
	groupJID = strings.ToLower(strings.TrimSpace(groupJID))
	if groupJID == "" {
		return nil, errors.New("group JID is required")
	}
	rows, err := s.db.QueryContext(ctx, s.rebind(`
		SELECT canonical_jid, MIN(added_by), MIN(added_at)
		FROM sonicos_link_blacklist
		WHERE group_jid = ?
		GROUP BY canonical_jid
		ORDER BY canonical_jid
	`), groupJID)
	if err != nil {
		return nil, fmt.Errorf("list link blacklist: %w", err)
	}
	defer rows.Close()

	entries := make([]command.LinkBlacklistEntry, 0)
	for rows.Next() {
		var entry command.LinkBlacklistEntry
		if err := rows.Scan(&entry.UserJID, &entry.AddedBy, &entry.AddedAt); err != nil {
			return nil, fmt.Errorf("scan link blacklist entry: %w", err)
		}
		entries = append(entries, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read link blacklist entries: %w", err)
	}
	return entries, nil
}

func seenCacheKey(groupJID, messageID string) string {
	return groupJID + "\x00" + messageID
}

func (s *SQLStore) RememberSticker(ctx context.Context, groupJID, messageID string, info command.StickerInfo) error {
	if strings.TrimSpace(groupJID) == "" || strings.TrimSpace(messageID) == "" {
		return nil
	}
	info.FileSHA256 = normHash(info.FileSHA256)
	info.AudioSHA256 = normHash(info.AudioSHA256)
	raw, err := json.Marshal(info)
	if err != nil {
		return err
	}
	expiresAt := time.Now().Add(seenStickerTTL).Unix()
	query := s.rebind(`
		INSERT INTO sonicos_seen_stickers (group_jid, message_id, payload, expires_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT (group_jid, message_id)
		DO UPDATE SET payload = excluded.payload, expires_at = excluded.expires_at
	`)
	key := seenCacheKey(groupJID, messageID)
	now := time.Now()
	s.cacheMu.Lock()
	if s.seenCache == nil {
		s.seenCache = make(map[string]cachedSeen)
	}
	pruneCacheMap(s.seenCache, func(v cachedSeen) time.Time { return v.expiresAt }, now)
	s.seenCache[key] = cachedSeen{
		info:      info,
		expiresAt: now.Add(sqlCacheTTL),
	}
	s.cacheMu.Unlock()
	go func() {
		saveCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = s.db.ExecContext(saveCtx, query, groupJID, messageID, string(raw), expiresAt)
	}()
	return nil
}

func (s *SQLStore) LookupSticker(ctx context.Context, groupJID, messageID string) (command.StickerInfo, bool, error) {
	if strings.TrimSpace(groupJID) == "" || strings.TrimSpace(messageID) == "" {
		return command.StickerInfo{}, false, nil
	}
	key := seenCacheKey(groupJID, messageID)
	now := time.Now()
	s.cacheMu.RLock()
	if s.seenCache != nil {
		if entry, ok := s.seenCache[key]; ok && now.Before(entry.expiresAt) {
			s.cacheMu.RUnlock()
			return entry.info, true, nil
		}
	}
	s.cacheMu.RUnlock()

	var payload string
	var expiresAt int64
	err := s.db.QueryRowContext(ctx, s.rebind(`
		SELECT payload, expires_at FROM sonicos_seen_stickers WHERE group_jid = ? AND message_id = ?
	`), groupJID, messageID).Scan(&payload, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return command.StickerInfo{}, false, nil
	}
	if err != nil {
		return command.StickerInfo{}, false, fmt.Errorf("lookup seen sticker: %w", err)
	}
	if expiresAt > 0 && time.Now().Unix() > expiresAt {
		_, _ = s.db.ExecContext(ctx, s.rebind(`DELETE FROM sonicos_seen_stickers WHERE group_jid = ? AND message_id = ?`), groupJID, messageID)
		return command.StickerInfo{}, false, nil
	}
	var info command.StickerInfo
	if err := json.Unmarshal([]byte(payload), &info); err != nil {
		return command.StickerInfo{}, false, nil
	}
	now = time.Now()
	s.cacheMu.Lock()
	if s.seenCache == nil {
		s.seenCache = make(map[string]cachedSeen)
	}
	pruneCacheMap(s.seenCache, func(v cachedSeen) time.Time { return v.expiresAt }, now)
	s.seenCache[key] = cachedSeen{
		info:      info,
		expiresAt: now.Add(sqlCacheTTL),
	}
	s.cacheMu.Unlock()
	return info, true, nil
}

func (s *SQLStore) GetShields(ctx context.Context, groupJID string) (command.GroupShields, error) {
	now := time.Now()
	s.cacheMu.RLock()
	if s.shieldsCache != nil {
		if entry, ok := s.shieldsCache[groupJID]; ok && now.Before(entry.expiresAt) {
			s.cacheMu.RUnlock()
			return entry.shields, nil
		}
	}
	s.cacheMu.RUnlock()

	shields := command.GroupShields{
		AntiLoudDB:     defaultAntiLoudDB,
		AntiLinkMode:   "warn",
		AntiWordMode:   "warn",
		AntiStatusMode: "delete",
		WarnLimit:      3,
		AntiTagLimit:   10,
		AntiTagMode:    "warn",
	}
	rows, err := s.db.QueryContext(ctx, s.rebind(`
		SELECT field, value FROM sonicos_group_shields WHERE group_jid = ?
	`), groupJID)
	if err != nil {
		return shields, fmt.Errorf("get group shields: %w", err)
	}
	defer rows.Close()

	vals := make(map[string]string)
	for rows.Next() {
		var field, value string
		if err := rows.Scan(&field, &value); err != nil {
			return shields, fmt.Errorf("scan group shield: %w", err)
		}
		vals[field] = value
	}
	if err := rows.Err(); err != nil {
		return shields, fmt.Errorf("iterate group shields: %w", err)
	}

	parseBoolVal := func(v string) bool {
		return v == "1" || strings.EqualFold(v, "true")
	}
	parseCSVList := func(raw string) []string {
		if strings.TrimSpace(raw) == "" {
			return nil
		}
		var out []string
		seen := make(map[string]struct{})
		for _, part := range strings.Split(raw, ",") {
			item := strings.ToLower(strings.TrimSpace(part))
			if item == "" {
				continue
			}
			if _, ok := seen[item]; ok {
				continue
			}
			seen[item] = struct{}{}
			out = append(out, item)
		}
		return out
	}

	shields.AntiLoud = parseBoolVal(vals["anti_loud"])
	shields.AntiLink = parseBoolVal(vals["anti_link"])
	if m := strings.ToLower(strings.TrimSpace(vals["anti_link_mode"])); m == "warn" || m == "delete" || m == "kick" {
		shields.AntiLinkMode = m
	}
	shields.AntiLinkAllow = parseCSVList(vals["anti_link_allow"])
	shields.AntiLinkBlock = parseCSVList(vals["anti_link_block"])

	shields.AntiWord = parseBoolVal(vals["anti_word"])
	if m := strings.ToLower(strings.TrimSpace(vals["anti_word_mode"])); m == "warn" || m == "delete" || m == "kick" {
		shields.AntiWordMode = m
	}
	shields.AntiWordPreset = parseBoolVal(vals["anti_word_preset"])
	shields.AntiWordList = parseCSVList(vals["anti_word_list"])

	shields.AntiStatus = parseBoolVal(vals["anti_status"])
	if m := strings.ToLower(strings.TrimSpace(vals["anti_status_mode"])); m == "delete" || m == "warn" || m == "kick" {
		shields.AntiStatusMode = m
	}
	if rawLimit := strings.TrimSpace(vals["warn_limit"]); rawLimit != "" {
		if n, err := strconv.Atoi(rawLimit); err == nil && n >= 1 && n <= 20 {
			shields.WarnLimit = n
		}
	}

	shields.AntiSpam = parseBoolVal(vals["anti_spam"])
	shields.AntiStickerFlood = parseBoolVal(vals["anti_sticker_flood"])
	shields.AntiRaid = parseBoolVal(vals["anti_raid"])
	shields.AntiTag = parseBoolVal(vals["anti_tag"])
	if rawLim := strings.TrimSpace(vals["anti_tag_limit"]); rawLim != "" {
		if n, err := strconv.Atoi(rawLim); err == nil && n >= 2 && n <= 100 {
			shields.AntiTagLimit = n
		}
	}
	if m := strings.ToLower(strings.TrimSpace(vals["anti_tag_mode"])); m == "warn" || m == "delete" || m == "kick" {
		shields.AntiTagMode = m
	}
	shields.AntiForeign = parseBoolVal(vals["anti_foreign"])
	shields.AntiForeignAllow = parseCSVList(vals["anti_foreign_allow"])
	shields.AntiDemote = parseBoolVal(vals["anti_demote"])
	shields.AntiPromote = parseBoolVal(vals["anti_promote"])
	if td := strings.ToLower(strings.TrimSpace(vals["top_digest"])); td == "daily" || td == "weekly" || td == "off" {
		shields.TopDigest = td
	}
	shields.AutoDL = parseBoolVal(vals["auto_dl"])
	shields.AIChatEnabled = parseBoolVal(vals["ai_chat_enabled"])
	if rawDB := strings.TrimSpace(vals["anti_loud_db"]); rawDB != "" {
		if parsed, err := strconv.ParseFloat(rawDB, 64); err == nil {
			shields.AntiLoudDB = parsed
		}
	}

	now = time.Now()
	s.cacheMu.Lock()
	if s.shieldsCache == nil {
		s.shieldsCache = make(map[string]cachedShields)
	}
	pruneCacheMap(s.shieldsCache, func(v cachedShields) time.Time { return v.expiresAt }, now)
	s.shieldsCache[groupJID] = cachedShields{
		shields:   shields,
		expiresAt: now.Add(sqlCacheTTL),
	}
	s.cacheMu.Unlock()
	return shields, nil
}

func (s *SQLStore) SetShield(ctx context.Context, groupJID, field, value string) error {
	if _, err := s.db.ExecContext(ctx, s.rebind(`
		INSERT INTO sonicos_group_shields (group_jid, field, value)
		VALUES (?, ?, ?)
		ON CONFLICT (group_jid, field)
		DO UPDATE SET value = excluded.value
	`), groupJID, field, value); err != nil {
		return fmt.Errorf("set group shield %q: %w", field, err)
	}
	s.cacheMu.Lock()
	delete(s.shieldsCache, groupJID)
	delete(s.groupConfigCache, groupJID)
	s.cacheMu.Unlock()
	return nil
}

func (s *SQLStore) IncrementRate(_ context.Context, groupJID, bucket, userID string, windowSec int) (int, error) {
	if windowSec <= 0 {
		windowSec = 10
	}
	key := rateKey(groupJID, bucket, userID)
	now := time.Now()

	s.rateMu.Lock()
	defer s.rateMu.Unlock()

	for k, entry := range s.rates {
		if now.After(entry.expiresAt) {
			delete(s.rates, k)
		}
	}

	entry, ok := s.rates[key]
	if !ok || now.After(entry.expiresAt) {
		entry = rateBucket{
			count:     1,
			expiresAt: now.Add(time.Duration(windowSec) * time.Second),
		}
	} else {
		entry.count++
	}
	s.rates[key] = entry
	return entry.count, nil
}

func (s *SQLStore) SaveStage(ctx context.Context, scopeKey string, media command.StagedMedia, ttlSec int) error {
	if len(media.Data) > maxStagedMediaSize {
		return fmt.Errorf("staged media exceeds %d MiB limit", maxStagedMediaSize>>20)
	}
	var expiresAt int64
	if ttlSec == 0 {
		ttlSec = 600
	}
	if ttlSec > 0 {
		expiresAt = time.Now().Add(time.Duration(ttlSec) * time.Second).Unix()
	}
	raw, err := json.Marshal(media)
	if err != nil {
		return fmt.Errorf("marshal staged media: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, s.rebind(`
		INSERT INTO sonicos_staged_media (scope_key, payload, expires_at)
		VALUES (?, ?, ?)
		ON CONFLICT (scope_key)
		DO UPDATE SET payload = excluded.payload, expires_at = excluded.expires_at
	`), scopeKey, string(raw), expiresAt); err != nil {
		return fmt.Errorf("save staged media: %w", err)
	}
	return nil
}

func (s *SQLStore) LoadStage(ctx context.Context, scopeKey string) (command.StagedMedia, bool, error) {
	var payload string
	var expiresAt int64
	err := s.db.QueryRowContext(ctx, s.rebind(`
		SELECT payload, expires_at FROM sonicos_staged_media WHERE scope_key = ?
	`), scopeKey).Scan(&payload, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return command.StagedMedia{}, false, nil
	}
	if err != nil {
		return command.StagedMedia{}, false, fmt.Errorf("load staged media: %w", err)
	}
	if expiresAt > 0 && time.Now().Unix() > expiresAt {
		_, _ = s.db.ExecContext(ctx, s.rebind(`DELETE FROM sonicos_staged_media WHERE scope_key = ?`), scopeKey)
		return command.StagedMedia{}, false, nil
	}
	var media command.StagedMedia
	if err := json.Unmarshal([]byte(payload), &media); err != nil {
		return command.StagedMedia{}, false, nil
	}
	return media, true, nil
}

func (s *SQLStore) ClearStage(ctx context.Context, scopeKey string) error {
	if _, err := s.db.ExecContext(ctx, s.rebind(`
		DELETE FROM sonicos_staged_media WHERE scope_key = ?
	`), scopeKey); err != nil {
		return fmt.Errorf("clear staged media: %w", err)
	}
	return nil
}

func (s *SQLStore) SaveReactionSticker(ctx context.Context, ownerID, emoji string, sticker command.SavedReactionSticker) error {
	ownerID = strings.TrimSpace(ownerID)
	key := normReactionEmojiKey(emoji)
	if ownerID == "" || key == "" {
		return errors.New("owner and emoji key are required")
	}
	if len(sticker.Data) == 0 {
		return errors.New("reaction sticker data is empty")
	}
	if len(sticker.Data) > maxReactionStickerBytes {
		return fmt.Errorf("reaction sticker exceeds %d KiB limit", maxReactionStickerBytes>>10)
	}
	if strings.TrimSpace(sticker.Emoji) == "" {
		sticker.Emoji = strings.TrimSpace(emoji)
	}
	if sticker.SavedAt == 0 {
		sticker.SavedAt = time.Now().Unix()
	}

	var exists int
	err := s.db.QueryRowContext(ctx, s.rebind(`
		SELECT 1 FROM sonicos_reaction_stickers WHERE owner_id = ? AND emoji_key = ?
	`), ownerID, key).Scan(&exists)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("check reaction sticker library: %w", err)
	}
	if errors.Is(err, sql.ErrNoRows) {
		var count int
		if err := s.db.QueryRowContext(ctx, s.rebind(`
			SELECT COUNT(*) FROM sonicos_reaction_stickers WHERE owner_id = ?
		`), ownerID).Scan(&count); err != nil {
			return fmt.Errorf("count reaction sticker library: %w", err)
		}
		if count >= maxReactionLibraryEntries {
			return fmt.Errorf("reaction sticker library limit reached (%d max)", maxReactionLibraryEntries)
		}
	}

	payload, err := json.Marshal(sticker)
	if err != nil {
		return fmt.Errorf("marshal reaction sticker: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, s.rebind(`
		INSERT INTO sonicos_reaction_stickers (owner_id, emoji_key, payload)
		VALUES (?, ?, ?)
		ON CONFLICT (owner_id, emoji_key)
		DO UPDATE SET payload = excluded.payload
	`), ownerID, key, string(payload)); err != nil {
		return fmt.Errorf("save reaction sticker: %w", err)
	}
	return nil
}

func (s *SQLStore) GetReactionSticker(ctx context.Context, ownerID, emoji string) (command.SavedReactionSticker, bool, error) {
	ownerID = strings.TrimSpace(ownerID)
	key := normReactionEmojiKey(emoji)
	if ownerID == "" || key == "" {
		return command.SavedReactionSticker{}, false, nil
	}
	var payload string
	err := s.db.QueryRowContext(ctx, s.rebind(`
		SELECT payload FROM sonicos_reaction_stickers WHERE owner_id = ? AND emoji_key = ?
	`), ownerID, key).Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		return command.SavedReactionSticker{}, false, nil
	}
	if err != nil {
		return command.SavedReactionSticker{}, false, fmt.Errorf("get reaction sticker: %w", err)
	}
	var st command.SavedReactionSticker
	if err := json.Unmarshal([]byte(payload), &st); err != nil {
		return command.SavedReactionSticker{}, false, nil
	}
	return st, true, nil
}

func (s *SQLStore) DeleteReactionSticker(ctx context.Context, ownerID, emoji string) (bool, error) {
	ownerID = strings.TrimSpace(ownerID)
	key := normReactionEmojiKey(emoji)
	if ownerID == "" || key == "" {
		return false, nil
	}
	res, err := s.db.ExecContext(ctx, s.rebind(`
		DELETE FROM sonicos_reaction_stickers WHERE owner_id = ? AND emoji_key = ?
	`), ownerID, key)
	if err != nil {
		return false, fmt.Errorf("delete reaction sticker: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("check deleted reaction sticker rows: %w", err)
	}
	return n > 0, nil
}

func (s *SQLStore) ListReactionStickers(ctx context.Context, ownerID string) ([]command.SavedReactionSticker, error) {
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, s.rebind(`
		SELECT emoji_key, payload FROM sonicos_reaction_stickers WHERE owner_id = ?
	`), ownerID)
	if err != nil {
		return nil, fmt.Errorf("list reaction stickers: %w", err)
	}
	defer rows.Close()

	var out []command.SavedReactionSticker
	for rows.Next() {
		var key, payload string
		if err := rows.Scan(&key, &payload); err != nil {
			return nil, fmt.Errorf("scan reaction sticker: %w", err)
		}
		var st command.SavedReactionSticker
		if err := json.Unmarshal([]byte(payload), &st); err != nil {
			continue
		}
		if strings.TrimSpace(st.Emoji) == "" {
			st.Emoji = key
		}
		out = append(out, st)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate reaction stickers: %w", err)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].SavedAt != out[j].SavedAt {
			return out[i].SavedAt < out[j].SavedAt
		}
		return out[i].Emoji < out[j].Emoji
	})
	return out, nil
}

type WelcomeSettings = command.WelcomeSettings

func (s *SQLStore) GetWelcomeSettings(ctx context.Context, groupJID string) (WelcomeSettings, error) {
	now := time.Now()
	s.cacheMu.RLock()
	if s.welcomeCache != nil {
		if entry, ok := s.welcomeCache[groupJID]; ok && now.Before(entry.expiresAt) {
			s.cacheMu.RUnlock()
			return entry.settings, nil
		}
	}
	s.cacheMu.RUnlock()

	var enabled int
	var customText string
	var res WelcomeSettings

	err := s.db.QueryRowContext(ctx, s.rebind(`
		SELECT enabled, custom_text FROM sonicos_welcome_settings WHERE group_jid = ?
	`), groupJID).Scan(&enabled, &customText)
	if errors.Is(err, sql.ErrNoRows) {
		res = WelcomeSettings{Enabled: false, CustomText: ""}
	} else if err != nil {
		return WelcomeSettings{}, fmt.Errorf("get welcome settings: %w", err)
	} else {
		res = WelcomeSettings{Enabled: enabled == 1, CustomText: customText}
	}

	s.cacheMu.Lock()
	if s.welcomeCache == nil {
		s.welcomeCache = make(map[string]cachedWelcome)
	}
	pruneCacheMap(s.welcomeCache, func(v cachedWelcome) time.Time { return v.expiresAt }, now)
	s.welcomeCache[groupJID] = cachedWelcome{settings: res, expiresAt: now.Add(sqlCacheTTL)}
	s.cacheMu.Unlock()
	return res, nil
}

func (s *SQLStore) invalidateWelcome(groupJID string) {
	s.cacheMu.Lock()
	delete(s.welcomeCache, groupJID)
	s.cacheMu.Unlock()
}

func (s *SQLStore) SetWelcomeEnabled(ctx context.Context, groupJID string, enabled bool) error {
	now := time.Now().Unix()
	val := 0
	if enabled {
		val = 1
	}
	if _, err := s.db.ExecContext(ctx, s.rebind(`
		INSERT INTO sonicos_welcome_settings (group_jid, enabled, custom_text, updated_at)
		VALUES (?, ?, '', ?)
		ON CONFLICT (group_jid) DO UPDATE SET enabled = excluded.enabled, updated_at = excluded.updated_at
	`), groupJID, val, now); err != nil {
		return fmt.Errorf("set welcome enabled: %w", err)
	}
	s.invalidateWelcome(groupJID)
	return nil
}

func (s *SQLStore) SetWelcomeCustomText(ctx context.Context, groupJID, text string) error {
	now := time.Now().Unix()
	if _, err := s.db.ExecContext(ctx, s.rebind(`
		INSERT INTO sonicos_welcome_settings (group_jid, enabled, custom_text, updated_at)
		VALUES (?, 0, ?, ?)
		ON CONFLICT (group_jid) DO UPDATE SET custom_text = excluded.custom_text, updated_at = excluded.updated_at
	`), groupJID, text, now); err != nil {
		return fmt.Errorf("set welcome custom text: %w", err)
	}
	s.invalidateWelcome(groupJID)
	return nil
}

func (s *SQLStore) GetGroupConfig(ctx context.Context, groupJID string) (command.GroupConfig, error) {
	now := time.Now()
	s.cacheMu.RLock()
	if s.groupConfigCache != nil {
		if entry, ok := s.groupConfigCache[groupJID]; ok && now.Before(entry.expiresAt) {
			s.cacheMu.RUnlock()
			return entry.cfg, nil
		}
	}
	s.cacheMu.RUnlock()

	rows, err := s.db.QueryContext(ctx, s.rebind(`
		SELECT field, value FROM sonicos_group_shields WHERE group_jid = ?
	`), groupJID)
	if err != nil {
		return command.GroupConfig{BotEnabled: true, ModerationEnabled: true, WelcomeTheme: "dark"}, fmt.Errorf("get group config: %w", err)
	}
	defer rows.Close()

	vals := make(map[string]string)
	for rows.Next() {
		var field, value string
		if err := rows.Scan(&field, &value); err != nil {
			return command.GroupConfig{BotEnabled: true, ModerationEnabled: true, WelcomeTheme: "dark"}, fmt.Errorf("scan group config: %w", err)
		}
		vals[field] = value
	}
	if err := rows.Err(); err != nil {
		return command.GroupConfig{BotEnabled: true, ModerationEnabled: true, WelcomeTheme: "dark"}, fmt.Errorf("iterate group config: %w", err)
	}

	cfg := command.GroupConfig{
		BotEnabled:        true,
		ModerationEnabled: true,
		WelcomeTheme:      "dark",
	}
	cfg.CommunityEnabled = vals["community_enabled"] == "1"
	if v, ok := vals["bot_enabled"]; ok {
		cfg.BotEnabled = v == "1" || strings.EqualFold(v, "true")
	}
	if v, ok := vals["mod_enabled"]; ok {
		cfg.ModerationEnabled = v == "1" || strings.EqualFold(v, "true")
	}
	if v, ok := vals["admin_only_commands"]; ok {
		cfg.AdminOnlyCommands = v == "1" || strings.EqualFold(v, "true")
	}
	if v, ok := vals["sudo_only"]; ok {
		cfg.SudoOnly = v == "1" || strings.EqualFold(v, "true")
	}
	if raw := strings.TrimSpace(vals["disabled_commands"]); raw != "" {
		var list []string
		if err := json.Unmarshal([]byte(raw), &list); err == nil {
			cfg.DisabledCommands = list
		} else {
			for _, part := range strings.Split(raw, ",") {
				if t := strings.ToLower(strings.TrimSpace(part)); t != "" {
					cfg.DisabledCommands = append(cfg.DisabledCommands, t)
				}
			}
		}
	}
	if t := strings.ToLower(strings.TrimSpace(vals["welcome_theme"])); t == "light" || t == "dark" {
		cfg.WelcomeTheme = t
	}
	if rawSec := strings.TrimSpace(vals["welcome_autodelete_sec"]); rawSec != "" {
		if n, err := strconv.Atoi(rawSec); err == nil && n > 0 {
			cfg.WelcomeAutoDeleteSec = n
		}
	}
	if v, ok := vals["goodbye_enabled"]; ok {
		cfg.GoodbyeEnabled = v == "1" || strings.EqualFold(v, "true")
	}
	if v, ok := vals["goodbye_text"]; ok {
		cfg.GoodbyeText = v
	}

	now = time.Now()
	s.cacheMu.Lock()
	if s.groupConfigCache == nil {
		s.groupConfigCache = make(map[string]cachedGroupConfig)
	}
	pruneCacheMap(s.groupConfigCache, func(v cachedGroupConfig) time.Time { return v.expiresAt }, now)
	s.groupConfigCache[groupJID] = cachedGroupConfig{cfg: cfg, expiresAt: now.Add(sqlCacheTTL)}
	s.cacheMu.Unlock()
	return cfg, nil
}

func (s *SQLStore) SetGroupConfigField(ctx context.Context, groupJID, field, value string) error {
	return s.SetShield(ctx, groupJID, field, value)
}

func (s *SQLStore) SetWelcomeBackground(ctx context.Context, groupJID, mimeType string, data []byte) error {
	if len(data) == 0 {
		return errors.New("welcome background image is empty")
	}
	if len(data) > maxWelcomeBgBytes {
		return fmt.Errorf("welcome background exceeds %d MiB limit", maxWelcomeBgBytes>>20)
	}
	if strings.TrimSpace(mimeType) == "" {
		mimeType = "image/jpeg"
	}
	now := time.Now().Unix()
	if _, err := s.db.ExecContext(ctx, s.rebind(`
		INSERT INTO sonicos_welcome_backgrounds (group_jid, mime_type, data, updated_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT (group_jid) DO UPDATE SET mime_type = excluded.mime_type, data = excluded.data, updated_at = excluded.updated_at
	`), groupJID, mimeType, data, now); err != nil {
		return fmt.Errorf("save welcome background: %w", err)
	}
	return nil
}

func (s *SQLStore) GetWelcomeBackground(ctx context.Context, groupJID string) ([]byte, string, error) {
	var data []byte
	var mimeType string
	err := s.db.QueryRowContext(ctx, s.rebind(`
		SELECT data, mime_type FROM sonicos_welcome_backgrounds WHERE group_jid = ?
	`), groupJID).Scan(&data, &mimeType)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", fmt.Errorf("get welcome background: %w", err)
	}
	return data, mimeType, nil
}

func (s *SQLStore) ClearWelcomeBackground(ctx context.Context, groupJID string) error {
	if _, err := s.db.ExecContext(ctx, s.rebind(`
		DELETE FROM sonicos_welcome_backgrounds WHERE group_jid = ?
	`), groupJID); err != nil {
		return fmt.Errorf("clear welcome background: %w", err)
	}
	return nil
}

func (s *SQLStore) RecordActivity(ctx context.Context, groupJID, userJID, displayName string, isSticker bool) error {
	if strings.TrimSpace(groupJID) == "" || strings.TrimSpace(userJID) == "" {
		return nil
	}
	now := time.Now().Unix()
	stickerInc := 0
	if isSticker {
		stickerInc = 1
	}
	name := strings.TrimSpace(displayName)
	if _, err := s.db.ExecContext(ctx, s.rebind(`
		INSERT INTO sonicos_group_activity (group_jid, user_jid, display_name, messages, stickers, last_seen)
		VALUES (?, ?, ?, 1, ?, ?)
		ON CONFLICT (group_jid, user_jid) DO UPDATE SET
			messages = sonicos_group_activity.messages + 1,
			stickers = sonicos_group_activity.stickers + excluded.stickers,
			display_name = CASE WHEN excluded.display_name <> '' THEN excluded.display_name ELSE sonicos_group_activity.display_name END,
			last_seen = excluded.last_seen
	`), groupJID, userJID, name, stickerInc, now); err != nil {
		return fmt.Errorf("record group activity: %w", err)
	}
	return nil
}

func (s *SQLStore) GetTopActivity(ctx context.Context, groupJID string, limit int) ([]command.ActivityEntry, int, int, error) {
	if limit <= 0 {
		limit = 7
	}
	var totalMsgs, totalStickers int
	if err := s.db.QueryRowContext(ctx, s.rebind(`
		SELECT COALESCE(SUM(messages), 0), COALESCE(SUM(stickers), 0)
		FROM sonicos_group_activity WHERE group_jid = ?
	`), groupJID).Scan(&totalMsgs, &totalStickers); err != nil {
		return nil, 0, 0, fmt.Errorf("sum group activity: %w", err)
	}

	rows, err := s.db.QueryContext(ctx, s.rebind(`
		SELECT user_jid, display_name, messages, stickers, last_seen
		FROM sonicos_group_activity
		WHERE group_jid = ?
		ORDER BY messages DESC, stickers DESC, last_seen DESC
		LIMIT ?
	`), groupJID, limit)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("query top activity: %w", err)
	}
	defer rows.Close()

	var entries []command.ActivityEntry
	for rows.Next() {
		var e command.ActivityEntry
		if err := rows.Scan(&e.UserJID, &e.DisplayName, &e.Messages, &e.Stickers, &e.LastSeen); err != nil {
			return nil, 0, 0, fmt.Errorf("scan activity entry: %w", err)
		}
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, 0, fmt.Errorf("iterate activity entries: %w", err)
	}
	return entries, totalMsgs, totalStickers, nil
}

func (s *SQLStore) GetInactiveActivity(ctx context.Context, groupJID string, olderThanUnix int64, limit int) ([]command.ActivityEntry, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, s.rebind(`
		SELECT user_jid, display_name, messages, stickers, last_seen
		FROM sonicos_group_activity
		WHERE group_jid = ? AND last_seen < ?
		ORDER BY last_seen ASC
		LIMIT ?
	`), groupJID, olderThanUnix, limit)
	if err != nil {
		return nil, fmt.Errorf("query inactive activity: %w", err)
	}
	defer rows.Close()

	var entries []command.ActivityEntry
	for rows.Next() {
		var e command.ActivityEntry
		if err := rows.Scan(&e.UserJID, &e.DisplayName, &e.Messages, &e.Stickers, &e.LastSeen); err != nil {
			return nil, fmt.Errorf("scan inactive activity entry: %w", err)
		}
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate inactive activity entries: %w", err)
	}
	return entries, nil
}

func (s *SQLStore) AddReminder(ctx context.Context, r command.Reminder) error {
	if strings.TrimSpace(r.ID) == "" || strings.TrimSpace(r.ChatJID) == "" || (strings.TrimSpace(r.Text) == "" && strings.TrimSpace(r.MediaScopeKey) == "") {
		return errors.New("reminder id, chat, and text or media are required")
	}
	if r.CreatedAt == 0 {
		r.CreatedAt = time.Now().Unix()
	}
	if _, err := s.db.ExecContext(ctx, s.rebind(`
		INSERT INTO sonicos_reminders (id, chat_jid, creator_jid, text, fire_at, interval_sec, created_at, media_scope_key, media_kind)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`), r.ID, r.ChatJID, r.CreatorJID, r.Text, r.FireAt, r.IntervalSec, r.CreatedAt, r.MediaScopeKey, string(r.MediaKind)); err != nil {
		return fmt.Errorf("add reminder: %w", err)
	}
	return nil
}

func (s *SQLStore) ListReminders(ctx context.Context, chatJID string) ([]command.Reminder, error) {
	rows, err := s.db.QueryContext(ctx, s.rebind(`
		SELECT id, chat_jid, creator_jid, text, fire_at, interval_sec, created_at, media_scope_key, media_kind
		FROM sonicos_reminders
		WHERE chat_jid = ?
		ORDER BY fire_at ASC
	`), chatJID)
	if err != nil {
		return nil, fmt.Errorf("list reminders: %w", err)
	}
	defer rows.Close()

	var out []command.Reminder
	for rows.Next() {
		var r command.Reminder
		var kind string
		if err := rows.Scan(&r.ID, &r.ChatJID, &r.CreatorJID, &r.Text, &r.FireAt, &r.IntervalSec, &r.CreatedAt, &r.MediaScopeKey, &kind); err != nil {
			return nil, fmt.Errorf("scan reminder: %w", err)
		}
		r.MediaKind = command.MediaKind(kind)
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate reminders: %w", err)
	}
	return out, nil
}

func (s *SQLStore) DeleteReminder(ctx context.Context, chatJID, idPrefix string) (bool, error) {
	prefix := strings.ToLower(strings.TrimSpace(idPrefix))
	if prefix == "" {
		return false, nil
	}
	list, err := s.ListReminders(ctx, chatJID)
	if err != nil {
		return false, err
	}
	var matched *command.Reminder
	for i := range list {
		if strings.ToLower(list[i].ID) == prefix {
			matched = &list[i]
			break
		}
		if strings.HasPrefix(strings.ToLower(list[i].ID), prefix) {
			if matched != nil {
				return false, fmt.Errorf("multiple reminders match prefix %q", idPrefix)
			}
			matched = &list[i]
		}
	}
	if matched == nil {
		return false, nil
	}
	res, err := s.db.ExecContext(ctx, s.rebind(`
		DELETE FROM sonicos_reminders WHERE chat_jid = ? AND id = ?
	`), chatJID, matched.ID)
	if err != nil {
		return false, fmt.Errorf("delete reminder: %w", err)
	}
	n, _ := res.RowsAffected()
	if n > 0 && matched.MediaScopeKey != "" {
		_ = s.ClearStage(ctx, matched.MediaScopeKey)
	}
	return n > 0, nil
}

func (s *SQLStore) PopDueReminders(ctx context.Context, nowUnix int64, limit int) ([]command.Reminder, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, s.rebind(`
		SELECT id, chat_jid, creator_jid, text, fire_at, interval_sec, created_at, media_scope_key, media_kind
		FROM sonicos_reminders
		WHERE fire_at <= ?
		ORDER BY fire_at ASC
		LIMIT ?
	`), nowUnix, limit)
	if err != nil {
		return nil, fmt.Errorf("query due reminders: %w", err)
	}
	var candidates []command.Reminder
	for rows.Next() {
		var r command.Reminder
		var kind string
		if err := rows.Scan(&r.ID, &r.ChatJID, &r.CreatorJID, &r.Text, &r.FireAt, &r.IntervalSec, &r.CreatedAt, &r.MediaScopeKey, &kind); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan due reminder: %w", err)
		}
		r.MediaKind = command.MediaKind(kind)
		candidates = append(candidates, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("iterate due reminders: %w", err)
	}
	rows.Close()

	var popped []command.Reminder
	for _, r := range candidates {
		if r.IntervalSec <= 0 {
			res, err := s.db.ExecContext(ctx, s.rebind(`
				DELETE FROM sonicos_reminders WHERE id = ? AND fire_at = ?
			`), r.ID, r.FireAt)
			if err != nil {
				continue
			}
			if n, _ := res.RowsAffected(); n > 0 {
				popped = append(popped, r)
			}
			continue
		}

		nextFire := r.FireAt + r.IntervalSec
		for nextFire <= nowUnix {
			nextFire += r.IntervalSec
		}
		res, err := s.db.ExecContext(ctx, s.rebind(`
			UPDATE sonicos_reminders SET fire_at = ? WHERE id = ? AND fire_at = ?
		`), nextFire, r.ID, r.FireAt)
		if err != nil {
			continue
		}
		if n, _ := res.RowsAffected(); n > 0 {
			popped = append(popped, r)
		}
	}
	return popped, nil
}

func (s *SQLStore) GetBotSetting(ctx context.Context, key string) (string, bool, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return "", false, nil
	}
	var value string
	err := s.db.QueryRowContext(ctx, s.rebind(`
		SELECT value FROM sonicos_bot_settings WHERE key = ?
	`), key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("get bot setting %q: %w", key, err)
	}
	return value, true, nil
}

func (s *SQLStore) SetBotSetting(ctx context.Context, key, value string) error {
	key = strings.TrimSpace(key)
	if key == "" {
		return errors.New("bot setting key is required")
	}
	now := time.Now().Unix()
	if _, err := s.db.ExecContext(ctx, s.rebind(`
		INSERT INTO sonicos_bot_settings (key, value, updated_at)
		VALUES (?, ?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at
	`), key, value, now); err != nil {
		return fmt.Errorf("set bot setting %q: %w", key, err)
	}
	return nil
}

func (s *SQLStore) ListDisabledChats(ctx context.Context) ([]string, error) {
	return s.listShieldMatchingChats(ctx, `
		SELECT group_jid FROM sonicos_group_shields
		WHERE field = 'bot_enabled' AND (value = '0' OR LOWER(value) = 'false')
		ORDER BY group_jid ASC
	`, "disabled")
}

func (s *SQLStore) ListPrivateChats(ctx context.Context) ([]string, error) {
	return s.listShieldMatchingChats(ctx, `
		SELECT group_jid FROM sonicos_group_shields
		WHERE field = 'sudo_only' AND (value = '1' OR LOWER(value) = 'true')
		ORDER BY group_jid ASC
	`, "private")
}

func (s *SQLStore) listShieldMatchingChats(ctx context.Context, query, label string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("list %s chats: %w", label, err)
	}
	defer rows.Close()

	var chats []string
	for rows.Next() {
		var jid string
		if err := rows.Scan(&jid); err != nil {
			return nil, fmt.Errorf("scan %s chat: %w", label, err)
		}
		if trimmed := strings.TrimSpace(jid); trimmed != "" {
			chats = append(chats, trimmed)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate %s chats: %w", label, err)
	}
	return chats, nil
}

func (s *SQLStore) SetAFK(ctx context.Context, userID, reason string, since int64) error {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return errors.New("afk user id is required")
	}
	if since <= 0 {
		since = time.Now().Unix()
	}
	if _, err := s.db.ExecContext(ctx, s.rebind(`
		INSERT INTO sonicos_afk (user_id, reason, since)
		VALUES (?, ?, ?)
		ON CONFLICT (user_id) DO UPDATE SET reason = excluded.reason, since = excluded.since
	`), userID, strings.TrimSpace(reason), since); err != nil {
		return fmt.Errorf("set afk: %w", err)
	}
	return nil
}

func (s *SQLStore) GetAFK(ctx context.Context, userID string) (command.AFKEntry, bool, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return command.AFKEntry{}, false, nil
	}
	var entry command.AFKEntry
	err := s.db.QueryRowContext(ctx, s.rebind(`
		SELECT user_id, reason, since FROM sonicos_afk WHERE user_id = ?
	`), userID).Scan(&entry.UserID, &entry.Reason, &entry.Since)
	if errors.Is(err, sql.ErrNoRows) {
		return command.AFKEntry{}, false, nil
	}
	if err != nil {
		return command.AFKEntry{}, false, fmt.Errorf("get afk: %w", err)
	}
	return entry, true, nil
}

func (s *SQLStore) ClearAFK(ctx context.Context, userID string) (bool, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return false, nil
	}
	res, err := s.db.ExecContext(ctx, s.rebind(`
		DELETE FROM sonicos_afk WHERE user_id = ?
	`), userID)
	if err != nil {
		return false, fmt.Errorf("clear afk: %w", err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *SQLStore) AddFAQ(ctx context.Context, item command.FAQTrigger) error {
	item.ID = strings.TrimSpace(item.ID)
	item.GroupJID = strings.TrimSpace(item.GroupJID)
	item.Pattern = strings.TrimSpace(item.Pattern)
	item.Response = strings.TrimSpace(item.Response)
	if item.ID == "" || item.GroupJID == "" || item.Pattern == "" || item.Response == "" {
		return errors.New("faq id, group, pattern, and response are required")
	}
	if item.TriggerType != "regex" {
		item.TriggerType = "keyword"
	}
	if item.CreatedAt == 0 {
		item.CreatedAt = time.Now().Unix()
	}
	aliasesJSON, err := json.Marshal(item.Aliases)
	if err != nil {
		return fmt.Errorf("marshal faq aliases: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, s.rebind(`
		INSERT INTO sonicos_faq (id, group_jid, trigger_type, pattern, aliases, response, created_by, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET
			trigger_type = excluded.trigger_type,
			pattern = excluded.pattern,
			aliases = excluded.aliases,
			response = excluded.response
	`), item.ID, item.GroupJID, item.TriggerType, item.Pattern, string(aliasesJSON), item.Response, item.CreatedBy, item.CreatedAt); err != nil {
		return fmt.Errorf("add faq: %w", err)
	}
	s.cacheMu.Lock()
	delete(s.faqCache, item.GroupJID)
	s.cacheMu.Unlock()
	return nil
}

func (s *SQLStore) ListFAQ(ctx context.Context, groupJID string) ([]command.FAQTrigger, error) {
	groupJID = strings.TrimSpace(groupJID)
	if groupJID == "" {
		return nil, nil
	}
	now := time.Now()
	s.cacheMu.RLock()
	if s.faqCache != nil {
		if entry, ok := s.faqCache[groupJID]; ok && now.Before(entry.expiresAt) {
			out := append([]command.FAQTrigger(nil), entry.items...)
			s.cacheMu.RUnlock()
			return out, nil
		}
	}
	s.cacheMu.RUnlock()

	rows, err := s.db.QueryContext(ctx, s.rebind(`
		SELECT id, group_jid, trigger_type, pattern, aliases, response, created_by, created_at
		FROM sonicos_faq
		WHERE group_jid = ?
		ORDER BY created_at ASC, id ASC
	`), groupJID)
	if err != nil {
		return nil, fmt.Errorf("list faq: %w", err)
	}
	defer rows.Close()

	var items []command.FAQTrigger
	for rows.Next() {
		var item command.FAQTrigger
		var rawAliases string
		if err := rows.Scan(&item.ID, &item.GroupJID, &item.TriggerType, &item.Pattern, &rawAliases, &item.Response, &item.CreatedBy, &item.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan faq: %w", err)
		}
		if strings.TrimSpace(rawAliases) != "" {
			_ = json.Unmarshal([]byte(rawAliases), &item.Aliases)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate faq: %w", err)
	}

	s.cacheMu.Lock()
	if s.faqCache == nil {
		s.faqCache = make(map[string]cachedFAQ)
	}
	pruneCacheMap(s.faqCache, func(v cachedFAQ) time.Time { return v.expiresAt }, now)
	s.faqCache[groupJID] = cachedFAQ{
		items:     append([]command.FAQTrigger(nil), items...),
		expiresAt: now.Add(sqlCacheTTL),
	}
	s.cacheMu.Unlock()
	return items, nil
}

func (s *SQLStore) DeleteFAQ(ctx context.Context, groupJID, idOrPattern string) (bool, error) {
	groupJID = strings.TrimSpace(groupJID)
	target := strings.ToLower(strings.TrimSpace(idOrPattern))
	if groupJID == "" || target == "" {
		return false, nil
	}
	items, err := s.ListFAQ(ctx, groupJID)
	if err != nil {
		return false, err
	}
	var matchedID string
	for _, it := range items {
		if strings.ToLower(it.ID) == target || strings.HasPrefix(strings.ToLower(it.ID), target) || strings.ToLower(it.Pattern) == target {
			matchedID = it.ID
			break
		}
	}
	if matchedID == "" {
		return false, nil
	}
	res, err := s.db.ExecContext(ctx, s.rebind(`
		DELETE FROM sonicos_faq WHERE group_jid = ? AND id = ?
	`), groupJID, matchedID)
	if err != nil {
		return false, fmt.Errorf("delete faq: %w", err)
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		s.cacheMu.Lock()
		delete(s.faqCache, groupJID)
		s.cacheMu.Unlock()
	}
	return n > 0, nil
}

func (s *SQLStore) UpsertScheduledAction(ctx context.Context, a command.ScheduledAction) error {
	a.GroupJID = strings.TrimSpace(a.GroupJID)
	a.Action = strings.ToLower(strings.TrimSpace(a.Action))
	if a.GroupJID == "" || a.Action == "" {
		return errors.New("scheduled action group and action are required")
	}
	if a.ID == "" {
		a.ID = a.GroupJID + ":" + a.Action
	}
	if a.CreatedAt == 0 {
		a.CreatedAt = time.Now().Unix()
	}
	if _, err := s.db.ExecContext(ctx, s.rebind(`
		INSERT INTO sonicos_scheduled_actions (id, group_jid, action, fire_at, interval_sec, created_by, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET
			group_jid = excluded.group_jid,
			action = excluded.action,
			fire_at = excluded.fire_at,
			interval_sec = excluded.interval_sec,
			created_by = excluded.created_by
	`), a.ID, a.GroupJID, a.Action, a.FireAt, a.IntervalSec, a.CreatedBy, a.CreatedAt); err != nil {
		return fmt.Errorf("upsert scheduled action: %w", err)
	}
	return nil
}

func (s *SQLStore) ListScheduledActions(ctx context.Context, groupJID string) ([]command.ScheduledAction, error) {
	rows, err := s.db.QueryContext(ctx, s.rebind(`
		SELECT id, group_jid, action, fire_at, interval_sec, created_by, created_at
		FROM sonicos_scheduled_actions
		WHERE group_jid = ?
		ORDER BY fire_at ASC
	`), strings.TrimSpace(groupJID))
	if err != nil {
		return nil, fmt.Errorf("list scheduled actions: %w", err)
	}
	defer rows.Close()

	var out []command.ScheduledAction
	for rows.Next() {
		var a command.ScheduledAction
		if err := rows.Scan(&a.ID, &a.GroupJID, &a.Action, &a.FireAt, &a.IntervalSec, &a.CreatedBy, &a.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan scheduled action: %w", err)
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate scheduled actions: %w", err)
	}
	return out, nil
}

func (s *SQLStore) DeleteScheduledAction(ctx context.Context, groupJID, action string) (bool, error) {
	groupJID = strings.TrimSpace(groupJID)
	action = strings.ToLower(strings.TrimSpace(action))
	if groupJID == "" || action == "" {
		return false, nil
	}
	res, err := s.db.ExecContext(ctx, s.rebind(`
		DELETE FROM sonicos_scheduled_actions WHERE group_jid = ? AND action = ?
	`), groupJID, action)
	if err != nil {
		return false, fmt.Errorf("delete scheduled action: %w", err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *SQLStore) PopDueScheduledActions(ctx context.Context, nowUnix int64, limit int) ([]command.ScheduledAction, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, s.rebind(`
		SELECT id, group_jid, action, fire_at, interval_sec, created_by, created_at
		FROM sonicos_scheduled_actions
		WHERE fire_at <= ?
		ORDER BY fire_at ASC
		LIMIT ?
	`), nowUnix, limit)
	if err != nil {
		return nil, fmt.Errorf("query due scheduled actions: %w", err)
	}
	var candidates []command.ScheduledAction
	for rows.Next() {
		var a command.ScheduledAction
		if err := rows.Scan(&a.ID, &a.GroupJID, &a.Action, &a.FireAt, &a.IntervalSec, &a.CreatedBy, &a.CreatedAt); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan due scheduled action: %w", err)
		}
		candidates = append(candidates, a)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("iterate due scheduled actions: %w", err)
	}
	rows.Close()

	var popped []command.ScheduledAction
	for _, a := range candidates {
		if a.IntervalSec <= 0 {
			res, err := s.db.ExecContext(ctx, s.rebind(`
				DELETE FROM sonicos_scheduled_actions WHERE id = ? AND fire_at = ?
			`), a.ID, a.FireAt)
			if err != nil {
				continue
			}
			if n, _ := res.RowsAffected(); n > 0 {
				popped = append(popped, a)
			}
			continue
		}
		nextFire := a.FireAt + a.IntervalSec
		for nextFire <= nowUnix {
			nextFire += a.IntervalSec
		}
		res, err := s.db.ExecContext(ctx, s.rebind(`
			UPDATE sonicos_scheduled_actions SET fire_at = ? WHERE id = ? AND fire_at = ?
		`), nextFire, a.ID, a.FireAt)
		if err != nil {
			continue
		}
		if n, _ := res.RowsAffected(); n > 0 {
			popped = append(popped, a)
		}
	}
	return popped, nil
}
