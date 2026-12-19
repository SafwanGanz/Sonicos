package command

import (
	"context"
	"strings"
)

const MenuRule = "━━━━━━━━━━━━━━━━━━━━━"

// StyleReply uses the same WhatsApp markup as the command index. Media-only
// messages keep their native payload and captions are formatted on a copy.
func (cmd Command) StyleReply(next ReplyFunc) ReplyFunc {
	section := cmd.ReplySection
	if section == "" {
		return next
	}
	return func(ctx context.Context, r Reply) error {
		if r.Text != "" && !r.VerbatimText {
			r.Text = FormatReply(section, r.Text)
		}
		if r.Image != nil && r.Image.Caption != "" {
			img := *r.Image
			img.Caption = FormatReply(section, img.Caption)
			r.Image = &img
		}
		if r.Video != nil && r.Video.Caption != "" {
			v := *r.Video
			v.Caption = FormatReply(section, v.Caption)
			r.Video = &v
		}
		if r.Document != nil && r.Document.Caption != "" {
			d := *r.Document
			d.Caption = FormatReply(section, d.Caption)
			r.Document = &d
		}
		if r.Album != nil {
			album := *r.Album
			album.Items = append([]AlbumItem(nil), album.Items...)
			for i, item := range album.Items {
				if item.Caption != "" {
					album.Items[i].Caption = FormatReply(section, item.Caption)
				}
			}
			r.Album = &album
		}
		return next(ctx, r)
	}
}

func FormatReply(section, body string) string {
	header := "*SONICOS // " + section + "*"
	// Existing cards supply their own title and divider, including /ping.
	if title, rest, ok := strings.Cut(body, "\n"+MenuRule+"\n"); ok && !strings.Contains(title, "\n") {
		header = title
		body = strings.TrimLeft(rest, "\n")
	}
	lines := strings.Split(body, "\n")
	for i, line := range lines {
		if line == "" || strings.HasPrefix(line, "── ") || line == MenuRule {
			continue
		}
		lines[i] = formatReplyRow(line)
	}
	return header + "\n" + MenuRule + "\n\n" + strings.Join(lines, "\n")
}

func formatReplyRow(line string) string {
	row := strings.TrimPrefix(line, "> ")
	if label, value, ok := strings.Cut(row, ":"); ok && (value == "" || strings.HasPrefix(value, " ")) {
		switch label {
		case "Usage", "Example", "Examples", "Commands", "Options", "Try", "Tip", "Error", "Invalid URL", "Update", "Change", "Set", "Toggle", "Placeholders", "Add one", "Available sections", "AI model override":
			return "> *" + label + ":*" + value
		}
	}
	for _, start := range []string{"Couldn’t ", "Couldn't ", "Could not ", "Failed to ", "Invalid ", "Unknown command", "❌ "} {
		if strings.HasPrefix(row, start) {
			return "> *Error:* " + strings.TrimPrefix(row, "❌ ")
		}
	}
	if strings.HasPrefix(row, "Only ") && strings.Contains(row, " can ") {
		return "> *Access:* " + row
	}
	return "> " + row
}
