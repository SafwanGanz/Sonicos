package command

import (
	"context"
	"errors"
	"fmt"
	"image"
	"strings"
	"sync"
	"time"
)

type StickerInfo struct {
	FileSHA256     string `json:"file_sha256,omitempty"`
	AudioSHA256    string `json:"audio_sha256,omitempty"`
	IsAudioSticker bool   `json:"is_audio_sticker,omitempty"`
	IsAnimated     bool   `json:"is_animated,omitempty"`
}

type BannedSticker struct {
	FileSHA256  string `json:"file_sha256,omitempty"`
	AudioSHA256 string `json:"audio_sha256,omitempty"`
	Reason      string `json:"reason,omitempty"`
	AddedBy     string `json:"added_by,omitempty"`
	AddedAt     int64  `json:"added_at,omitempty"`
}

type LinkBlacklistEntry struct {
	UserJID string `json:"user_jid"`
	AddedBy string `json:"added_by,omitempty"`
	AddedAt int64  `json:"added_at,omitempty"`
}

type ModerationStore interface {
	BanSticker(ctx context.Context, groupJID string, entry BannedSticker) error
	UnbanSticker(ctx context.Context, groupJID, fileSHA256, audioSHA256 string) (bool, error)
	UnbanStickerByPrefix(ctx context.Context, groupJID, hashPrefix string) (bool, error)
	IsStickerBanned(ctx context.Context, groupJID, fileSHA256, audioSHA256 string) (BannedSticker, bool, error)
	ListBannedStickers(ctx context.Context, groupJID string) ([]BannedSticker, error)
	AddStrike(ctx context.Context, groupJID, userID string) (int, error)
	GetStrikes(ctx context.Context, groupJID, userID string) (int, error)
	ResetStrikes(ctx context.Context, groupJID, userID string) error
	SetGroupMessageRestrictions(ctx context.Context, groupJID string, userJIDs, messageTypes []string) error
	IsGroupMessageRestricted(ctx context.Context, groupJID string, userJIDs []string, messageType string) (bool, error)
	AddLinkBlacklist(ctx context.Context, groupJID string, userJIDs []string, addedBy string) error
	IsLinkBlacklisted(ctx context.Context, groupJID string, userJIDs []string) (bool, error)
	RemoveLinkBlacklist(ctx context.Context, groupJID string, userJIDs []string) (bool, error)
	ListLinkBlacklist(ctx context.Context, groupJID string) ([]LinkBlacklistEntry, error)
	RememberSticker(ctx context.Context, groupJID, messageID string, info StickerInfo) error
	LookupSticker(ctx context.Context, groupJID, messageID string) (StickerInfo, bool, error)
	GetShields(ctx context.Context, groupJID string) (GroupShields, error)
	SetShield(ctx context.Context, groupJID, field, value string) error
	IncrementRate(ctx context.Context, groupJID, bucket, userID string, windowSec int) (int, error)
	SaveStage(ctx context.Context, scopeKey string, media StagedMedia, ttlSec int) error
	LoadStage(ctx context.Context, scopeKey string) (StagedMedia, bool, error)
	ClearStage(ctx context.Context, scopeKey string) error
	SaveReactionSticker(ctx context.Context, ownerID, emoji string, sticker SavedReactionSticker) error
	GetReactionSticker(ctx context.Context, ownerID, emoji string) (SavedReactionSticker, bool, error)
	DeleteReactionSticker(ctx context.Context, ownerID, emoji string) (bool, error)
	ListReactionStickers(ctx context.Context, ownerID string) ([]SavedReactionSticker, error)
	GetWelcomeSettings(ctx context.Context, groupJID string) (WelcomeSettings, error)
	SetWelcomeEnabled(ctx context.Context, groupJID string, enabled bool) error
	SetWelcomeCustomText(ctx context.Context, groupJID, text string) error
	GetGroupConfig(ctx context.Context, groupJID string) (GroupConfig, error)
	SetGroupConfigField(ctx context.Context, groupJID, field, value string) error
	SetWelcomeBackground(ctx context.Context, groupJID, mimeType string, data []byte) error
	GetWelcomeBackground(ctx context.Context, groupJID string) ([]byte, string, error)
	ClearWelcomeBackground(ctx context.Context, groupJID string) error
	RecordActivity(ctx context.Context, groupJID, userJID, displayName string, isSticker bool) error
	GetTopActivity(ctx context.Context, groupJID string, limit int) ([]ActivityEntry, int, int, error)
	GetInactiveActivity(ctx context.Context, groupJID string, olderThanUnix int64, limit int) ([]ActivityEntry, error)
	AddReminder(ctx context.Context, r Reminder) error
	ListReminders(ctx context.Context, chatJID string) ([]Reminder, error)
	DeleteReminder(ctx context.Context, chatJID, idPrefix string) (bool, error)
	PopDueReminders(ctx context.Context, nowUnix int64, limit int) ([]Reminder, error)
	GetBotSetting(ctx context.Context, key string) (string, bool, error)
	SetBotSetting(ctx context.Context, key, value string) error
	ListDisabledChats(ctx context.Context) ([]string, error)
	ListPrivateChats(ctx context.Context) ([]string, error)
}

type GroupConfig struct {
	CommunityEnabled     bool     `json:"community_enabled"`
	BotEnabled           bool     `json:"bot_enabled"`
	ModerationEnabled    bool     `json:"moderation_enabled"`
	AdminOnlyCommands    bool     `json:"admin_only_commands"`
	SudoOnly             bool     `json:"sudo_only"`
	DisabledCommands     []string `json:"disabled_commands"`
	WelcomeTheme         string   `json:"welcome_theme"`
	WelcomeAutoDeleteSec int      `json:"welcome_auto_delete_sec"`
	GoodbyeEnabled       bool     `json:"goodbye_enabled"`
	GoodbyeText          string   `json:"goodbye_text"`
}

type ActivityEntry struct {
	UserJID     string `json:"user_jid"`
	DisplayName string `json:"display_name"`
	Messages    int    `json:"messages"`
	Stickers    int    `json:"stickers"`
	LastSeen    int64  `json:"last_seen"`
}

type Reminder struct {
	ID            string    `json:"id"`
	ChatJID       string    `json:"chat_jid"`
	CreatorJID    string    `json:"creator_jid"`
	Text          string    `json:"text"`
	FireAt        int64     `json:"fire_at"`
	IntervalSec   int64     `json:"interval_sec"`
	CreatedAt     int64     `json:"created_at"`
	MediaScopeKey string    `json:"media_scope_key,omitempty"`
	MediaKind     MediaKind `json:"media_kind,omitempty"`
}

type ProfileLookup interface {
	ResolvePublicName(ctx context.Context, groupJID, targetJID, nameHint string) string
	FetchAvatar(ctx context.Context, groupJID, targetJID string) image.Image
	FetchGroupIcon(ctx context.Context, groupJID string) image.Image
}

type WelcomeSettings struct {
	Enabled    bool   `json:"enabled"`
	CustomText string `json:"custom_text"`
}

type WelcomeService interface {
	SendWelcomePreview(ctx context.Context, groupJID, targetJID, nameHint string) error
	SendGoodbyePreview(ctx context.Context, groupJID, targetJID, nameHint string) error
	RenderWelcomePreview(ctx context.Context, groupJID string) ([]byte, error)
}

type SavedReactionSticker struct {
	Emoji    string `json:"emoji"`
	Data     []byte `json:"data"`
	Animated bool   `json:"animated,omitempty"`
	SavedAt  int64  `json:"saved_at,omitempty"`
}

type GroupShields struct {
	AntiLoud         bool     `json:"anti_loud"`
	AntiLoudDB       float64  `json:"anti_loud_db"`
	AntiLink         bool     `json:"anti_link"`
	AntiLinkMode     string   `json:"anti_link_mode"`
	AntiLinkAllow    []string `json:"anti_link_allow,omitempty"`
	AntiLinkBlock    []string `json:"anti_link_block,omitempty"`
	AntiWord         bool     `json:"anti_word"`
	AntiWordMode     string   `json:"anti_word_mode"`
	AntiWordPreset   bool     `json:"anti_word_preset"`
	AntiWordList     []string `json:"anti_word_list,omitempty"`
	AntiStatus       bool     `json:"anti_status"`
	AntiStatusMode   string   `json:"anti_status_mode"`
	WarnLimit        int      `json:"warn_limit"`
	AntiSpam         bool     `json:"anti_spam"`
	AntiStickerFlood bool     `json:"anti_sticker_flood"`
	AntiRaid         bool     `json:"anti_raid"`
	AntiTag          bool     `json:"anti_tag"`
	AntiTagLimit     int      `json:"anti_tag_limit"`
	AntiTagMode      string   `json:"anti_tag_mode"`
	AntiForeign      bool     `json:"anti_foreign"`
	AntiForeignAllow []string `json:"anti_foreign_allow,omitempty"`
	AntiDemote       bool     `json:"anti_demote"`
	AntiPromote      bool     `json:"anti_promote"`
	TopDigest        string   `json:"top_digest"`
	AutoDL           bool     `json:"auto_dl"`
	AIChatEnabled    bool     `json:"ai_chat_enabled"`
}

type AFKEntry struct {
	UserID string `json:"user_id"`
	Reason string `json:"reason"`
	Since  int64  `json:"since"`
}

type AFKStore interface {
	SetAFK(ctx context.Context, userID, reason string, since int64) error
	GetAFK(ctx context.Context, userID string) (AFKEntry, bool, error)
	ClearAFK(ctx context.Context, userID string) (bool, error)
}

type FAQTrigger struct {
	ID          string   `json:"id"`
	GroupJID    string   `json:"group_jid"`
	TriggerType string   `json:"trigger_type"` // "keyword" or "regex"
	Pattern     string   `json:"pattern"`
	Aliases     []string `json:"aliases,omitempty"`
	Response    string   `json:"response"`
	CreatedBy   string   `json:"created_by,omitempty"`
	CreatedAt   int64    `json:"created_at"`
}

type FAQStore interface {
	AddFAQ(ctx context.Context, item FAQTrigger) error
	ListFAQ(ctx context.Context, groupJID string) ([]FAQTrigger, error)
	DeleteFAQ(ctx context.Context, groupJID, idOrPattern string) (bool, error)
}

type ScheduledAction struct {
	ID          string `json:"id"`
	GroupJID    string `json:"group_jid"`
	Action      string `json:"action"` // "mute", "unmute", "top_daily", "top_weekly"
	FireAt      int64  `json:"fire_at"`
	IntervalSec int64  `json:"interval_sec"`
	CreatedBy   string `json:"created_by,omitempty"`
	CreatedAt   int64  `json:"created_at"`
}

type ScheduledActionStore interface {
	UpsertScheduledAction(ctx context.Context, a ScheduledAction) error
	ListScheduledActions(ctx context.Context, groupJID string) ([]ScheduledAction, error)
	DeleteScheduledAction(ctx context.Context, groupJID, action string) (bool, error)
	PopDueScheduledActions(ctx context.Context, nowUnix int64, limit int) ([]ScheduledAction, error)
}

type AccountService interface {
	PinMessage(ctx context.Context, chatJID, senderJID, messageID string, fromMe bool, pin bool, durationSec uint32) error
	JoinGroupByLink(ctx context.Context, codeOrURL string) (string, error)
	SetSelfPhoto(ctx context.Context, jpegData []byte) error
	GetPrivacySettings(ctx context.Context) (map[string]string, error)
	SetPrivacySetting(ctx context.Context, setting, value string) (map[string]string, error)
}

type StagedMedia struct {
	Kind     MediaKind `json:"kind"`
	MIMEType string    `json:"mime_type"`
	Data     []byte    `json:"data"`
	Animated bool      `json:"animated,omitempty"`
}

type PollVote struct {
	PollMessageID  string
	SelectedHashes [][]byte
}

type Message struct {
	SupportsMessageEdits      bool
	ID                        string
	Chat                      string
	ChatAlt                   string
	Sender                    string
	SenderAlt                 string
	SenderName                string
	FromMe                    bool
	Text                      string
	Group                     bool
	Timestamp                 time.Time
	MentionedJIDs             []string
	QuotedSender              string
	QuotedMessageID           string
	QuotedMediaKind           MediaKind
	InteractionOption         string
	QuizPromptID              string
	QuotedFromMe              bool
	QuotedText                string
	Sticker                   *StickerInfo
	QuotedSticker             *StickerInfo
	IsViewOnce                bool
	QuotedViewOnce            bool
	QuotedViewOnceUnavailable bool
	IsGroupStatus             bool
	BotMentioned              bool
	PollVote                  *PollVote
	MediaSource               MediaSource
	QuotedMedia               MediaSource
	StickerAudioSource        MediaSource
	GroupService              GroupService
	AccountService            AccountService
	ModerationStore           ModerationStore
	WelcomeService            WelcomeService
	ProfileLookup             ProfileLookup
}

type MediaKind string

const (
	MediaImage   MediaKind = "image"
	MediaVideo   MediaKind = "video"
	MediaAudio   MediaKind = "audio"
	MediaSticker MediaKind = "sticker"
)

type Attachment struct {
	Kind     MediaKind
	MIMEType string
	Data     []byte
}

type MediaSource interface {
	Download(context.Context) (Attachment, error)
}

type Sticker struct {
	Data          []byte
	MIMEType      string
	Animated      bool
	ExifOffset    uint32
	Emojis        []string
	Audio         bool
	AudioData     []byte
	AudioMIMEType string
	Seconds       uint32
	Waveform      []byte
}

type ImageReply struct {
	// HelpMenuBody selects the interactive help card on WhatsApp. Caption holds the full directory.
	HelpMenuBody string
	Data         []byte
	FilePath     string
	MIMEType     string
	Caption      string
	Width        uint32
	Height       uint32
	Thumb        []byte
	Mentions     []string
}

type AudioReply struct {
	Data     []byte
	FilePath string
	MIMEType string
	Seconds  uint32
	Waveform []byte
	PTT      bool
}

type VideoNoteReply struct {
	Data    []byte
	Thumb   []byte
	Seconds uint32
	Width   uint32
	Height  uint32
}

type VideoReply struct {
	Data     []byte
	FilePath string
	Thumb    []byte
	Caption  string
	Mentions []string
	Seconds  uint32
	Width    uint32
	Height   uint32
}

type DocumentReply struct {
	Data     []byte
	FilePath string
	MIMEType string
	FileName string
	Title    string
	Caption  string
}

type StickerReaction struct {
	Sticker           Sticker
	TargetStanzaID    string
	TargetParticipant string
	TargetFromMe      bool
}

type RichHTMLReply struct {
	HTML       string
	BotJID     string
	Disclaimer string
	EditBypass *bool
}

type PollReply struct {
	Name            string
	Options         []string
	SelectableCount int
	OnSent          func(messageID string)
}

type AlbumItem struct {
	Kind     MediaKind
	Data     []byte
	FilePath string
	MIMEType string
	Caption  string
	Width    uint32
	Height   uint32
	Seconds  uint32
	Thumb    []byte
}

type AlbumReply struct {
	RequireAll bool
	Items      []AlbumItem
}

// TextStatus creates a bot-owned status or edits the one identified by ID.
type TextStatus struct {
	ID     string
	Text   string
	OnSent func(string)
}

type Reply struct {
	// VerbatimText preserves content such as extracted text and generated code.
	VerbatimText    bool
	OnTextSent      func(string) error
	Status          *TextStatus
	Text            string
	Mentions        []string
	Reaction        string
	RevokeMessageID string
	Poll            *PollReply
	Sticker         *Sticker
	Image           *ImageReply
	Audio           *AudioReply
	Video           *VideoReply
	VideoNote       *VideoNoteReply
	Document        *DocumentReply
	Album           *AlbumReply
	StickerReaction *StickerReaction
	RichHTML        *RichHTMLReply
}

type ParticipantAction string

const (
	ParticipantAdd     ParticipantAction = "add"
	ParticipantRemove  ParticipantAction = "remove"
	ParticipantPromote ParticipantAction = "promote"
	ParticipantDemote  ParticipantAction = "demote"
)

type GroupParticipant struct {
	JID          string
	LID          string
	PhoneNumber  string
	IsAdmin      bool
	IsSuperAdmin bool
}

type GroupInfo struct {
	JID          string
	Name         string
	Topic        string
	Owner        string
	BotJID       string
	BotLID       string
	Locked       bool
	Announce     bool
	Approval     bool
	EphemeralSec uint32
	MemberAddAll bool
	Participants []GroupParticipant
}

type GroupRequest struct {
	JID         string
	RequestedAt int64
}

type GroupService interface {
	GetInfo(ctx context.Context, groupJID string) (GroupInfo, error)
	ListJoined(ctx context.Context) ([]GroupInfo, error)
	UpdateParticipants(ctx context.Context, groupJID string, targets []string, action ParticipantAction) error
	SetName(ctx context.Context, groupJID, name string) error
	SetDescription(ctx context.Context, groupJID, description string) error
	SetPhoto(ctx context.Context, groupJID string, image []byte) error
	SetAnnounce(ctx context.Context, groupJID string, announce bool) error
	SetLocked(ctx context.Context, groupJID string, locked bool) error
	SetJoinApproval(ctx context.Context, groupJID string, requireApproval bool) error
	SetMemberAddMode(ctx context.Context, groupJID string, allowAll bool) error
	SetDisappearing(ctx context.Context, groupJID string, seconds uint32) error
	GetInviteLink(ctx context.Context, groupJID string, reset bool) (string, error)
	GetJoinRequests(ctx context.Context, groupJID string) ([]GroupRequest, error)
	UpdateJoinRequests(ctx context.Context, groupJID string, targets []string, approve bool) error
	RevokeMessage(ctx context.Context, chatJID, senderJID, messageID string) error
	Leave(ctx context.Context, groupJID string) error
}

type Handler func(context.Context, Message, []string, ReplyFunc) error

type Watcher func(context.Context, Message, ReplyFunc) error

type PollHandler func(context.Context, Message, ReplyFunc) error

type ReplyFunc func(context.Context, Reply) error

type Command struct {
	Name         string
	Aliases      []string
	Category     string
	Description  string
	Permission   string
	ReplySection string
	Hidden       bool
	Handler      Handler
}

// GroupGuard returns true when moderation has consumed the message.
type GroupGuard func(context.Context, Message, ReplyFunc) (bool, error)

// InteractionResolver recognizes a quoted answer or poll vote and routes it
// through the same permission checks as an explicitly typed command.
type InteractionResolver func(context.Context, Message, string) (Message, bool, error)
type Registry struct {
	interactions []InteractionResolver
	guard        GroupGuard
	mu           sync.RWMutex
	commands     map[string]Command
	watchers     []Watcher
	dmWatchers   []Watcher
	pollHandlers []PollHandler
}

func (r *Registry) RegisterInteraction(f InteractionResolver) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.interactions = append(r.interactions, f)
}
func (r *Registry) resolveInteraction(ctx context.Context, m Message, prefix string) (Message, bool, error) {
	r.mu.RLock()
	resolvers := append([]InteractionResolver(nil), r.interactions...)
	r.mu.RUnlock()
	for _, resolve := range resolvers {
		resolved, ok, err := resolve(ctx, m, prefix)
		if ok || err != nil {
			return resolved, ok, err
		}
	}
	return m, false, nil
}
func NewRegistry() *Registry {
	return &Registry{commands: make(map[string]Command)}
}

func (r *Registry) SetGroupGuard(g GroupGuard) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.guard = g
}

func (r *Registry) groupGuard() GroupGuard {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.guard
}

func (r *Registry) Watch(w Watcher) {
	if w == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.watchers = append(r.watchers, w)
}

func (r *Registry) Watchers() []Watcher {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Watcher, len(r.watchers))
	copy(out, r.watchers)
	return out
}

func (r *Registry) WatchDM(w Watcher) {
	if w == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dmWatchers = append(r.dmWatchers, w)
}

func (r *Registry) DMWatchers() []Watcher {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Watcher, len(r.dmWatchers))
	copy(out, r.dmWatchers)
	return out
}

func (r *Registry) RegisterPollHandler(h PollHandler) {
	if h == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pollHandlers = append(r.pollHandlers, h)
}

func (r *Registry) PollHandlers() []PollHandler {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]PollHandler, len(r.pollHandlers))
	copy(out, r.pollHandlers)
	return out
}

func (r *Registry) Register(cmd Command) error {
	cmd.Name = normalize(cmd.Name)
	if cmd.Name == "" || cmd.Handler == nil {
		return errors.New("command name and handler are required")
	}
	if !Permission(cmd.Permission).Valid() {
		return fmt.Errorf("command %q has invalid permission %q", cmd.Name, cmd.Permission)
	}

	keys := append([]string{cmd.Name}, cmd.Aliases...)
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, key := range keys {
		key = normalize(key)
		if key == "" {
			return errors.New("command aliases cannot be empty")
		}
		if _, exists := r.commands[key]; exists {
			return fmt.Errorf("command %q is already registered", key)
		}
	}
	for _, key := range keys {
		key = normalize(key)
		r.commands[key] = cmd
	}
	return nil
}

func (r *Registry) Dispatch(ctx context.Context, prefix string, msg Message, reply ReplyFunc) (bool, error) {
	name, args, ok := ParseArgs(msg.Text, prefix)
	if !ok {
		return false, nil
	}
	r.mu.RLock()
	cmd, exists := r.commands[normalize(name)]
	r.mu.RUnlock()
	if !exists {
		return false, nil
	}
	return true, cmd.Handler(ctx, msg, args, cmd.StyleReply(reply))
}

func (r *Registry) Lookup(name string) (Command, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	cmd, ok := r.commands[normalize(name)]
	return cmd, ok
}

func (r *Registry) Commands() []Command {
	r.mu.RLock()
	defer r.mu.RUnlock()

	commands := make([]Command, 0, len(r.commands))
	seen := make(map[string]struct{}, len(r.commands))
	for _, cmd := range r.commands {
		if _, exists := seen[cmd.Name]; exists {
			continue
		}
		seen[cmd.Name] = struct{}{}
		commands = append(commands, cmd)
	}
	return commands
}

func normalize(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}
