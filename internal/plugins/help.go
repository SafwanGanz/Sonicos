package plugins

import (
	"context"
	"fmt"
	"log/slog"
	"runtime"
	"sort"
	"strings"
	"time"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/config"
	"github.com/SafwanGanz/Sonicos/internal/functions/welcomecard"
	"github.com/SafwanGanz/Sonicos/internal/owner"
)

func init() {
	command.Register(command.Command{
		Name:        "help",
		Aliases:     []string{"menu", "commands"},
		Category:    "General",
		Description: "Show the command menu or inspect a category/command: !help [category|command]",
		Handler:     help,
	})
}

type menuSection struct {
	id      string
	title   string
	aliases []string
}

var menuSections = []menuSection{
	{id: "core", title: "Core", aliases: []string{"general", "system", "info"}},
	{id: "sticker", title: "Media & Stickers", aliases: []string{"stickers", "media", "studio", "voice"}},
	{id: "download", title: "Downloads", aliases: []string{"dl", "downloader", "downloads"}},
	{id: "utilities", title: "Utilities & AI", aliases: []string{"util", "tools", "ai"}},
	{id: "group", title: "Group", aliases: []string{"members"}},
	{id: "community", title: "Community", aliases: []string{"games", "xp"}},
	{id: "admin", title: "Admin & Settings", aliases: []string{"admins", "settings", "manage"}},
	{id: "moderation", title: "Moderation & Shields", aliases: []string{"mod", "shields", "security"}},
	{id: "control", title: "Access & Control", aliases: []string{"owner", "sudo", "access", "private", "mode"}},
}

var moderationCommands = map[string]bool{
	"restrict":         true,
	"bansticker":       true,
	"unbansticker":     true,
	"bannedstickers":   true,
	"warn":             true,
	"warnings":         true,
	"resetwarns":       true,
	"antiloud":         true,
	"antilink":         true,
	"antiword":         true,
	"antistatus":       true,
	"antitag":          true,
	"antiforeign":      true,
	"antidemote":       true,
	"antipromote":      true,
	"warnlimit":        true,
	"antispam":         true,
	"antistickerflood": true,
	"antiraid":         true,
	"shields":          true,
}

var shortDesc = map[string]string{
	"help":             "Menu & command guides",
	"catchup":          "Summarize opted-in group text",
	"auto":             "Automate replies and announcements",
	"shazam":           "Identify music from audio or video",
	"songlink":         "Cross-platform links for any song",
	"movie":            "Search movies on IMDb",
	"tv":               "Search TV shows and schedules",
	"memegen":          "Random memes or caption templates",
	"shorturl":         "Shorten long URLs with is.gd",
	"expand":           "Safely trace shortened URL redirects",
	"ip":               "IP geolocation, ISP and ASN lookup",
	"dns":              "Domain RDAP registration & DNS records",
	"doctor":           "Check storage and dependencies",
	"short":            "Summarize a voice note",
	"tasks":            "Extract tasks from a voice note",
	"ping":             "Latency, host & memory",
	"git":              "Website, main repo & QR banner",
	"sticker":          "Photo, GIF or video to sticker",
	"stdio":            "Audio or video to sound sticker",
	"dub":              "Merge media + audio into sticker",
	"steal":            "Rebrand a sticker pack",
	"toimg":            "Sticker to PNG image",
	"tomp4":            "Animated sticker to MP4",
	"toaudio":          "Extract MP3/audio from media",
	"tape":             "Play song or replied audio in Tape Deck",
	"ptv":              "Video to circular video note",
	"sreact":           "Sticker reaction bindings",
	"fx":               "Audio/visual FX, mix & image-to-PDF",
	"tts":              "Emotional multi-provider voice notes",
	"ask":              "AI chat, vision & voice replies",
	"vv":               "Reveal quoted view-once media",
	"stream":           "Play audio or TTS in voice call",
	"sc":               "Owner: stream replied audio from DM to an active group call",
	"groups":           "Owner: choose a joined group and reveal its JID",
	"end":              "Leave active voice call",
	"groupinfo":        "Group dossier banner & info",
	"admins":           "List & mention group admins",
	"q":                "Message to editorial quote card",
	"top":              "Activity leaderboard card",
	"inactive":         "List or kick inactive members",
	"toggle":           "Enable/disable commands per group",
	"remind":           "Schedule duration, clock & media reminders",
	"reminders":        "List active reminders",
	"add":              "Add members by phone number",
	"addmode":          "Set who can add members",
	"approval":         "Toggle join approval mode",
	"approve":          "Approve pending join requests",
	"del":              "Delete quoted message",
	"restrict":         "Automatically delete selected message types from one group member",
	"unrestrict":       "Clear a member's message restrictions",
	"demote":           "Demote admin to member",
	"ephemeral":        "Set disappearing timer",
	"goodbye":          "Farewell message & preview",
	"hidetag":          "Mention all without visible tags",
	"kick":             "Remove member from group",
	"leave":            "Bot leaves this group",
	"link":             "Get group invite link",
	"lock":             "Lock group edits to admins",
	"mute":             "Restrict chat to admins only",
	"promote":          "Promote member to admin",
	"reject":           "Reject pending join requests",
	"requests":         "List pending join requests",
	"revokelink":       "Reset group invite link",
	"setdesc":          "Change group description",
	"setname":          "Change group name",
	"setpp":            "Change group profile photo",
	"tagall":           "Mention everyone in chat",
	"unlock":           "Allow all to edit group info",
	"unmute":           "Allow all members to message",
	"welcome":          "Welcome card, theme & backdrop",
	"bansticker":       "Blacklist a sticker",
	"unbansticker":     "Remove sticker from blacklist",
	"bannedstickers":   "List blacklisted stickers",
	"warnings":         "Check user warning count",
	"resetwarns":       "Clear user warning count",
	"antiloud":         "Guard against earrape audio",
	"antilink":         "Moderate links and manage the group link blacklist",
	"antiword":         "Block custom bad words & preset",
	"antistatus":       "Block group status posts/mentions",
	"warnlimit":        "Set warnings before auto-kick",
	"antispam":         "Stop rapid message spam",
	"antistickerflood": "Stop sticker floods",
	"antiraid":         "Auto-lock against join raids",
	"shields":          "Show active group shields",
	"dl":               "Download URLs or search via Poll",
	"play":             "Quick search & download MP3 audio",
	"autodl":           "Opt-in auto-download for chat links",
	"ig":               "Instagram posts, reels & carousels",
	"story":            "Instagram stories by user/link",
	"mp4":              "Download video from URL",
	"mp3":              "Download audio from URL",
	"mode":             "View or switch public/private mode",
	"private":          "Switch bot to private mode",
	"public":           "Switch bot to public mode",
	"sudo":             "Manage sudo numbers",
	"bot":              "Toggle bot on/off or private per chat",
	"botstatus":        "Group-by-group public, private, on & off status",
	"getjid":           "List all joined groups & JIDs",
	"antidelete":       "Recover deleted messages & media",
	"antiedit":         "Capture edited message diffs",
	"anticall":         "Auto-reject incoming calls",
	"privacy":          "Manage WhatsApp account privacy",
	"autovv":           "Auto-capture incoming view-once media",
	"autostatus":       "Auto-view & react to statuses",
	"joingc":           "Join group from invite link",
	"fullpp":           "Set full uncropped profile photo",
	"warn":             "Warn a member manually",
	"antitag":          "Block non-admin mass mentions",
	"antiforeign":      "Restrict joins by country code",
	"antidemote":       "Revert unauthorized admin demotions",
	"antipromote":      "Revert unauthorized promotions",
	"afk":              "Set away status & auto-notify",
	"faq":              "Zero-prefix keyword/regex auto-replies",
	"poll":             "Create a group poll",
	"pin":              "Pin a replied message (24h/7d/30d)",
	"unpin":            "Unpin a replied message",
	"stt":              "Transcribe voice notes with Whisper",
	"ocr":              "Extract text from images",
	"tr":               "Translate text or quoted messages",
	"lyrics":           "Search song lyrics",
	"weather":          "Weather & 3-day outlook",
	"wiki":             "Wikipedia article summaries",
	"calc":             "Math expression calculator",
	"qr":               "Generate a QR code PNG",
	"readqr":           "Decode QR code from image",
	"vcf":              "Export group contacts as .vcf",
	"telesticker":      "Import Telegram sticker packs",
	"ttt":              "Play Tic-Tac-Toe in chat",
	"coinflip":         "Flip a coin",
	"dice":             "Roll dice (dN or NdM)",
}

func sectionFor(cmd command.Command) string {
	cat := strings.TrimSpace(cmd.Category)
	switch cat {
	case "General":
		return "core"
	case "Media & Stickers":
		return "sticker"
	case "Utilities":
		return "utilities"
	case "Community":
		return "community"
	case "Group (Members)":
		return "group"
	case "Media":
		return "download"
	case "Control":
		return "control"
	case "Group (Admins)":
		if moderationCommands[cmd.Name] {
			return "moderation"
		}
		return "admin"
	}
	return "core"
}

func findSectionByQuery(query string) (menuSection, bool) {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return menuSection{}, false
	}
	for i, sec := range menuSections {
		if q == fmt.Sprintf("%02d", i+1) || strings.EqualFold(sec.id, q) || strings.EqualFold(sec.title, q) {
			return sec, true
		}
		for _, a := range sec.aliases {
			if a == q {
				return sec, true
			}
		}
	}
	return menuSection{}, false
}

func menuDescription(cmd command.Command) string {
	if d, ok := shortDesc[cmd.Name]; ok && d != "" {
		return d
	}
	d := cmd.Description
	if i := strings.Index(d, "Usage:"); i >= 0 {
		d = strings.TrimSpace(d[:i])
	}
	if i := strings.Index(d, " | "); i >= 0 {
		d = strings.TrimSpace(d[:i])
	}
	return d
}

func groupRegisteredCommands(commands []command.Command) map[string][]command.Command {
	grouped := make(map[string][]command.Command, len(menuSections))
	for _, cmd := range commands {
		if cmd.Hidden {
			continue
		}
		id := sectionFor(cmd)
		grouped[id] = append(grouped[id], cmd)
	}
	for id := range grouped {
		sort.Slice(grouped[id], func(i, j int) bool {
			return grouped[id][i].Name < grouped[id][j].Name
		})
	}
	return grouped
}

func visibleCommands(commands []command.Command) []command.Command {
	out := make([]command.Command, 0, len(commands))
	for _, cmd := range commands {
		if !cmd.Hidden {
			out = append(out, cmd)
		}
	}
	return out
}

func helpSessionStats(ctx context.Context, msg command.Message) (requester, hostLabel string, ramMB float64, uptimeStr string) {
	requester = strings.TrimSpace(msg.SenderName)
	if (requester == "" || requester == "New Member") && msg.ProfileLookup != nil && msg.Sender != "" {
		if resolved := strings.TrimSpace(msg.ProfileLookup.ResolvePublicName(ctx, msg.Chat, msg.Sender, requester)); resolved != "" && resolved != "New Member" {
			requester = resolved
		}
	}
	if requester == "" || requester == "New Member" {
		if u := jidUser(msg.Sender); u != "" {
			requester = "@" + u
		} else {
			requester = "Member"
		}
	}

	platform, _, _ := config.Cloud()
	osName := runtime.GOOS
	if len(osName) > 0 {
		osName = strings.ToUpper(osName[:1]) + osName[1:]
	}
	if platform != "" {
		hostLabel = fmt.Sprintf("%s (%s)", osName, platform)
	} else {
		hostLabel = osName
	}

	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	ramMB = float64(mem.Alloc) / 1e6

	uptime := time.Since(processStart)
	if uptime < time.Second {
		uptime = time.Second
	}
	uptimeStr = formatDurationShort(uptime)
	return requester, hostLabel, ramMB, uptimeStr
}

const helpMenuRule = command.MenuRule

func help(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	registry, err := command.Default()
	if err != nil {
		return err
	}
	prefix := botPrefix()
	commands := visibleCommands(registry.Commands())
	grouped := groupRegisteredCommands(commands)

	fullIndex := len(args) == 1 && strings.EqualFold(args[0], "index")
	if len(args) > 0 && !fullIndex {
		rawQuery := strings.Join(args, " ")
		if sec, ok := findSectionByQuery(rawQuery); ok {
			return reply(ctx, command.Reply{Text: buildCategoryHelpText(prefix, sec, grouped[sec.id])})
		}
		cmdKey := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(args[0])), strings.ToLower(prefix))
		if cmd, ok := registry.Lookup(cmdKey); ok && !cmd.Hidden {
			return reply(ctx, command.Reply{Text: buildCommandDetailText(prefix, cmd)})
		}
		return reply(ctx, command.Reply{
			Text: fmt.Sprintf("No category or command matching %q.\n\nAvailable sections: `core`, `sticker`, `download`, `group`, `admin`, `mod`\nOr run `%shelp` for the full menu.", rawQuery, prefix),
		})
	}

	requester, hostLabel, ramMB, uptimeStr := helpSessionStats(ctx, msg)

	var out strings.Builder
	out.WriteString("*SONICOS // COMMAND INDEX*\n")
	out.WriteString(helpMenuRule + "\n\n")
	out.WriteString("── *Session Info* ──\n")
	fmt.Fprintf(&out, "> *User:* %s  ·  *Host:* %s\n", requester, hostLabel)
	fmt.Fprintf(&out, "> *RAM:* %.0f MB  ·  *Uptime:* %s  ·  *Mode:* %s  ·  *Commands:* %d\n", ramMB, uptimeStr, strings.ToUpper(owner.Mode()), len(commands))

	intro := out.String()
	var catNames, sectionRows []string
	for i, sec := range menuSections {
		cmds := grouped[sec.id]
		if len(cmds) == 0 {
			continue
		}
		catNames = append(catNames, sec.title)
		sectionRows = append(sectionRows, fmt.Sprintf("%02d  │  *%s*", i+1, sec.title))
		fmt.Fprintf(&out, "\n── *%s* ──\n", sec.title)
		for _, cmd := range cmds {
			fmt.Fprintf(&out, "`%s%s` — %s\n", prefix, cmd.Name, strings.ReplaceAll(menuDescription(cmd), "!", prefix))
		}
	}

	prefixLabel := prefix
	if prefixLabel == "" {
		prefixLabel = "NONE"
	}
	fmt.Fprintf(&out, "\n`■ %d COMMANDS · PREFIX %s`\n_Tip:_ `%shelp <category|cmd>` _for aliases_", len(commands), prefixLabel, prefix)
	caption := out.String()
	if fullIndex {
		return reply(ctx, command.Reply{Text: caption})
	}
	style, err := currentHelpStyle(ctx, msg)
	if err != nil {
		slog.Warn("read help style, using classic menu", "error", err)
	}
	var helpMenuBody string
	if style == "interactive" {
		helpMenuBody = fmt.Sprintf("%s\n■  *SECTION DIRECTORY*\n%s\n%s\n\n■ %d COMMANDS · PREFIX %s\n_Tip:_ %shelp 02 — open Media & Stickers", intro, helpMenuRule, strings.Join(sectionRows, "\n"), len(commands), prefixLabel, prefix)
	}

	themeMode := groupCardTheme(ctx, msg)

	jpegData, thumbData, w, h, renderErr := welcomecard.GenerateHelpCardJPEG(welcomecard.HelpCardOptions{
		Title:         "SONICOS",
		Prefix:        prefix,
		CommandCount:  len(commands),
		CategoryCount: len(catNames),
		Uptime:        uptimeStr,
		Categories:    catNames,
		RequestedBy:   requester,
		ThemeMode:     themeMode,
	})
	if renderErr == nil && len(jpegData) > 0 {
		return reply(ctx, command.Reply{
			Image: &command.ImageReply{
				HelpMenuBody: helpMenuBody,
				Data:         jpegData,
				Thumb:        thumbData,
				MIMEType:     "image/jpeg",
				Width:        uint32(w),
				Height:       uint32(h),
				Caption:      caption,
			},
		})
	} else if renderErr != nil {
		slog.Warn("render help banner failed, falling back to text", "error", renderErr)
	}

	return reply(ctx, command.Reply{Text: caption})
}

func buildCategoryHelpText(prefix string, sec menuSection, cmds []command.Command) string {
	var b strings.Builder
	fmt.Fprintf(&b, "*SONICOS* — _%s (%d commands)_\n\n", sec.title, len(cmds))
	for _, cmd := range cmds {
		tokens := make([]string, 0, 1+len(cmd.Aliases))
		tokens = append(tokens, "`"+prefix+cmd.Name+"`")
		for _, a := range cmd.Aliases {
			tokens = append(tokens, "`"+prefix+a+"`")
		}
		fmt.Fprintf(&b, "── %s ──\n", strings.Join(tokens, " · "))
		fmt.Fprintf(&b, "> %s\n", strings.ReplaceAll(strings.TrimSpace(cmd.Description), "!", prefix))
	}
	fmt.Fprintf(&b, "\n_Tip:_ `%shelp <cmd>` _for details_", prefix)
	return b.String()
}

func buildCommandDetailText(prefix string, cmd command.Command) string {
	var b strings.Builder
	fmt.Fprintf(&b, "*%s%s*\n\n", prefix, cmd.Name)
	b.WriteString("── *Details* ──\n")
	if sec, ok := findSectionByQuery(sectionFor(cmd)); ok {
		fmt.Fprintf(&b, "> *Section:* %s\n", sec.title)
	}
	if len(cmd.Aliases) > 0 {
		aliases := make([]string, 0, len(cmd.Aliases))
		for _, a := range cmd.Aliases {
			aliases = append(aliases, "`"+prefix+a+"`")
		}
		fmt.Fprintf(&b, "> *Aliases:* %s\n", strings.Join(aliases, ", "))
	}
	fmt.Fprintf(&b, "> *Guide:* %s\n", strings.ReplaceAll(strings.TrimSpace(cmd.Description), "!", prefix))
	return b.String()
}

func groupCardTheme(ctx context.Context, msg command.Message) string {
	themeMode := "dark"
	if msg.Group && msg.ModerationStore != nil {
		if cfg, err := msg.ModerationStore.GetGroupConfig(ctx, msg.Chat); err == nil && cfg.WelcomeTheme != "" {
			themeMode = cfg.WelcomeTheme
		}
	}
	return themeMode
}
