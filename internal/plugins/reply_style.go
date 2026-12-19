package plugins

import (
	"context"
	"strings"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/functions/welcomecard"
)

func commandSection(title string, rows ...string) string {
	return "── *" + title + "* ──\n" + strings.Join(rows, "\n")
}

func guideRow(prefix, usage, description string) string {
	return "`" + prefix + usage + "` — " + description
}

func sendCommandMenu(ctx context.Context, msg command.Message, body string, reply command.ReplyFunc) error {
	data, thumb, w, h, err := welcomecard.GenerateHelpCardJPEG(welcomecard.HelpCardOptions{ThemeMode: groupCardTheme(ctx, msg)})
	if err != nil || len(data) == 0 {
		return reply(ctx, command.Reply{Text: body})
	}
	return reply(ctx, command.Reply{Image: &command.ImageReply{Data: data, Thumb: thumb, Width: uint32(w), Height: uint32(h), MIMEType: "image/jpeg", Caption: body}})
}
