package plugins

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/functions/welcomecard"
	"github.com/SafwanGanz/Sonicos/internal/shared"
)

const (
	sonicosWebsiteURL   = "https://sonicos.safwanganz.tech/"
	sonicosMainRepoURL  = "https://github.com/SafwanGanz/Sonicos"
	sonicosGitHubAPIURL = "https://api.github.com/repos/SafwanGanz/Sonicos"
	gitStatsCacheTTL    = 10 * time.Minute
)

type gitRepoStats struct {
	Stars     int
	Forks     int
	Language  string
	License   string
	UpdatedAt time.Time
	Valid     bool
}

type gitStatsCache struct {
	mu        sync.Mutex
	cached    gitRepoStats
	expiresAt time.Time
	now       func() time.Time
	fetchFn   func(context.Context) (gitRepoStats, error)
}

var defaultGitStatsCache = &gitStatsCache{
	now:     time.Now,
	fetchFn: fetchGitHubRepoStats,
}

func init() {
	command.Register(command.Command{
		Name:        "git",
		Aliases:     []string{"repo", "github", "source"},
		Category:    "General",
		Description: "Show Sonicos QR banner, website, main repo, and builders",
		Handler:     gitInfo,
	})
}

func (c *gitStatsCache) get(ctx context.Context) gitRepoStats {
	c.mu.Lock()
	if c.cached.Valid && c.now().Before(c.expiresAt) {
		out := c.cached
		c.mu.Unlock()
		return out
	}
	prev := c.cached
	fetch := c.fetchFn
	c.mu.Unlock()

	if fetch == nil {
		return prev
	}

	reqCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	fresh, err := fetch(reqCtx)
	if err != nil || !fresh.Valid {
		if err != nil {
			slog.Debug("fetch github repo stats", "error", err)
		}
		return prev
	}

	c.mu.Lock()
	c.cached = fresh
	c.expiresAt = c.now().Add(gitStatsCacheTTL)
	c.mu.Unlock()
	return fresh
}

func fetchGitHubRepoStats(ctx context.Context) (gitRepoStats, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, sonicosGitHubAPIURL, nil)
	if err != nil {
		return gitRepoStats{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "Sonicos-Bot")

	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		return gitRepoStats{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return gitRepoStats{}, fmt.Errorf("github api status %d", resp.StatusCode)
	}

	var payload struct {
		StargazersCount int    `json:"stargazers_count"`
		ForksCount      int    `json:"forks_count"`
		Language        string `json:"language"`
		PushedAt        string `json:"pushed_at"`
		UpdatedAt       string `json:"updated_at"`
		License         *struct {
			SPDXID string `json:"spdx_id"`
		} `json:"license"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return gitRepoStats{}, err
	}
	stats := gitRepoStats{
		Stars:    payload.StargazersCount,
		Forks:    payload.ForksCount,
		Language: strings.TrimSpace(payload.Language),
		Valid:    true,
	}
	if payload.License != nil {
		stats.License = strings.TrimSpace(payload.License.SPDXID)
	}
	tsRaw := payload.PushedAt
	if tsRaw == "" {
		tsRaw = payload.UpdatedAt
	}
	if tsRaw != "" {
		if t, err := time.Parse(time.RFC3339, tsRaw); err == nil {
			stats.UpdatedAt = t
		}
	}
	return stats, nil
}

func buildCommitShort() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	var rev string
	var dirty bool
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = strings.TrimSpace(s.Value)
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}
	if len(rev) > 7 {
		rev = rev[:7]
	}
	if rev != "" && dirty {
		rev += "*"
	}
	return rev
}

func buildGitReplyText(stats gitRepoStats, buildCommit string) string {
	var b strings.Builder
	b.WriteString("*Sonicos* — _Self-hosted Go WhatsApp bot built on whatsmeow._\n\n")

	b.WriteString("── *Official Website & Docs* ──\n")
	b.WriteString("> " + sonicosWebsiteURL + "\n\n")

	b.WriteString("── *Main Repository* ──\n")
	b.WriteString("> " + sonicosMainRepoURL + "\n")
	if stats.Valid {
		lang := stats.Language
		if lang == "" {
			lang = "Go"
		}
		lic := stats.License
		if lic == "" {
			lic = "MIT"
		}
		fmt.Fprintf(&b, "> *%d* Stars  ·  *%d* Forks  ·  *%s*  ·  *%s*\n", stats.Stars, stats.Forks, lang, lic)
	}

	b.WriteString("\n── *Builders* ──\n")
	b.WriteString("- *Safwan Ganz* — _Creator & Lead Dev_\n")
	b.WriteString("- *Arshad Rafi* — _Co-Dev · System Engineer_\n")
	b.WriteString("- *Modder SoulKid* — _Co-Dev · Modder_\n\n")

	footerTag := "`GO + WHATSMEOW`"
	if buildCommit != "" {
		footerTag = fmt.Sprintf("`BUILD %s`", strings.ToUpper(buildCommit))
	}
	b.WriteString(footerTag)
	return b.String()
}

func gitInfo(ctx context.Context, msg command.Message, _ []string, reply command.ReplyFunc) error {
	stats := defaultGitStatsCache.get(ctx)
	commit := buildCommitShort()
	caption := buildGitReplyText(stats, commit)

	themeMode := "dark"
	if msg.Group && msg.ModerationStore != nil {
		if cfg, err := msg.ModerationStore.GetGroupConfig(ctx, msg.Chat); err == nil && cfg.WelcomeTheme != "" {
			themeMode = cfg.WelcomeTheme
		}
	}
	if release, err := shared.AcquireRenderSlot(ctx); err == nil {
		jpegData, thumbData, w, h, renderErr := welcomecard.GenerateGitCardJPEG(welcomecard.GitCardOptions{
			Title:       "Sonicos",
			Tagline:     "Self-hosted Go WhatsApp bot built on whatsmeow with an embedded web console.",
			WebsiteURL:  sonicosWebsiteURL,
			MainRepo:    sonicosMainRepoURL,
			Stars:       stats.Stars,
			Forks:       stats.Forks,
			HasStats:    stats.Valid,
			BuildCommit: commit,
			Developers:  []string{"Safwan Ganz", "Arshad Rafi", "Modder SoulKid"},
			ThemeMode:   themeMode,
		})
		release()
		if renderErr == nil && len(jpegData) > 0 {
			return reply(ctx, command.Reply{
				Image: &command.ImageReply{
					Data:     jpegData,
					Thumb:    thumbData,
					MIMEType: "image/jpeg",
					Width:    uint32(w),
					Height:   uint32(h),
					Caption:  caption,
				},
			})
		} else if renderErr != nil {
			slog.Warn("render git card failed, falling back to text", "error", renderErr)
		}
	}

	return reply(ctx, command.Reply{Text: caption})
}
