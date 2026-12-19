package plugins

import (
	"context"
	"fmt"
	"strings"
	"time"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/functions/community"
	"github.com/SafwanGanz/Sonicos/internal/functions/welcomecard"
	"github.com/SafwanGanz/Sonicos/internal/shared"
)

func init() {
	command.Register(command.Command{Name: "wrapped", Category: "Community", ReplySection: "GROUP WRAPPED", Description: "Weekly group recap with XP leaders, quiz wins and a shareable card", Handler: wrappedCmd})
}
func wrappedCmd(ctx context.Context, m command.Message, args []string, reply command.ReplyFunc) error {
	send := func(body string) error { return reply(ctx, command.Reply{Text: body}) }
	if !m.Group {
		return send("Wrapped is available in group chats.")
	}
	imageOnly := len(args) == 1 && strings.EqualFold(args[0], "image")
	htmlOnly := len(args) == 1 && strings.EqualFold(args[0], "html")
	if len(args) > 0 && !imageOnly && !htmlOnly {
		return send(commandSection("Usage", guideRow(botPrefix(), "wrapped", "Weekly recap and shareable card"), guideRow(botPrefix(), "wrapped image", "Shareable card only"), guideRow(botPrefix(), "wrapped html", "Export the interactive recap")))
	}
	store, ok := m.ModerationStore.(interface {
		WeeklyRecap(context.Context, string, time.Time) (community.Recap, error)
	})
	if !ok {
		return send("Community storage is unavailable.")
	}
	cfg, err := m.ModerationStore.GetGroupConfig(ctx, m.Chat)
	if err != nil {
		return err
	}
	if !cfg.CommunityEnabled {
		return send(fmt.Sprintf("Community is off. A group admin can enable scoring with `%scommunity on`.", botPrefix()))
	}
	now := time.Now()
	r, err := store.WeeklyRecap(ctx, m.Chat, now)
	if err != nil {
		return err
	}
	if r.Members == 0 {
		return send(fmt.Sprintf("No XP recorded this week. Chat or start a round with `%squiz`.", botPrefix()))
	}
	r.Group = "Group recap"
	if m.GroupService != nil {
		if info, e := m.GroupService.GetInfo(ctx, m.Chat); e == nil && strings.TrimSpace(info.Name) != "" {
			r.Group = strings.Join(strings.Fields(info.Name), " ")
		}
	}
	if htmlOnly {
		html, err := welcomecard.WrappedHTML(r, cfg.WelcomeTheme)
		if err != nil {
			return send("Couldn’t render the interactive recap.")
		}
		return reply(ctx, command.Reply{Document: &command.DocumentReply{Data: html, MIMEType: "text/html", FileName: "sonicos-wrapped-" + community.WeekStart(now).Format("2006-01-02") + ".html", Title: "Sonicos Wrapped", Caption: "> Open the recap to explore weekly XP and quiz wins."}})
	}
	release, err := shared.AcquireRenderSlot(ctx)
	if err != nil {
		return err
	}
	data, thumb, w, h, err := welcomecard.WrappedJPEG(r, cfg.WelcomeTheme)
	release()
	caption := wrappedCaption(r, imageOnly)
	if err != nil {
		if !imageOnly {
			return send(caption)
		}
		return send("Couldn’t render the recap card. Try again.")
	}
	return reply(ctx, command.Reply{Image: &command.ImageReply{Data: data, Thumb: thumb, Width: uint32(w), Height: uint32(h), MIMEType: "image/jpeg", Caption: caption}})
}

func wrappedCaption(r community.Recap, compact bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "── *Week to date* ──\n> %s\n> *Group XP:* %d · *Quiz wins:* %d · *Scoring members:* %d", r.Period, r.XP, r.Wins, r.Members)
	if !compact {
		writeLeaders := func(title string, leaders []community.Leader, unit string) {
			fmt.Fprintf(&b, "\n\n── *%s* ──", title)
			if len(leaders) == 0 {
				b.WriteString("\n_No wins recorded yet._")
				return
			}
			for _, l := range leaders {
				name := truncateRunes(strings.Join(strings.Fields(l.Name), " "), 24)
				fmt.Fprintf(&b, "\n`%02d`  %s · %d%s", l.Rank, name, l.Points, unit)
			}
		}
		writeLeaders("XP leaders", r.XPLeaders, " XP")
		writeLeaders("Quiz wins", r.WinLeaders, "")
	}
	if r.Coverage != "" {
		fmt.Fprintf(&b, "\n\n_%s_", r.Coverage)
	}
	return b.String()
}
