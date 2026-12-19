package plugins

import (
	"context"
	"fmt"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/functions/welcomecard"
)

func photoFX(ctx context.Context, msg command.Message, preset, text string, att command.Attachment, reply command.ReplyFunc) error {
	send := func(t string) error { return reply(ctx, command.Reply{Text: t}) }
	att = stickerToPNGAttachment(ctx, att)
	if att.Kind != command.MediaImage {
		return send("Reply to an image or sticker.")
	}
	var second []byte
	key := stageKeyFor("collage", msg)
	if preset == "collage" {
		if msg.ModerationStore == nil {
			return send("Collage storage is unavailable.")
		}
		saved, ok, err := msg.ModerationStore.LoadStage(ctx, key)
		if err != nil {
			return send("Couldn't load your first photo.")
		}
		if !ok {
			if err := msg.ModerationStore.SaveStage(ctx, key, command.StagedMedia{Kind: att.Kind, MIMEType: att.MIMEType, Data: att.Data}, stageTTLSeconds); err != nil {
				return send("Couldn't stage that image. Try a smaller file.")
			}
			return send(fmt.Sprintf("First photo saved for 10 minutes. Reply to the second with `%scollage`, or use `%scollage clear`.", botPrefix(), botPrefix()))
		}
		att.Data, second = saved.Data, att.Data
	}
	var themeMode string
	if preset == "palette" || preset == "collage" {
		themeMode = groupCardTheme(ctx, msg)
	}
	out, caption, err := welcomecard.StudioPhoto(preset, att.Data, second, text, themeMode)
	if err != nil {
		body := err.Error()
		switch preset {
		case "meme":
			body += "\n\n" + commandSection("Usage", guideRow(botPrefix(), "meme Top | Bottom", "Caption a photo"))
		case "watermark":
			body += "\n\n" + commandSection("Usage", guideRow(botPrefix(), "watermark Your name", "Sign a photo"))
		}
		return send(body)
	}
	if caption == "" {
		caption = fmt.Sprintf("> *Edit:* %s", preset)
	} else if preset == "palette" {
		caption = "── *Colour palette* ──\n" + caption
	}
	if err = reply(ctx, command.Reply{Image: &command.ImageReply{Data: out, MIMEType: "image/jpeg", Caption: caption}}); err != nil {
		return err
	}
	if preset == "collage" {
		_ = msg.ModerationStore.ClearStage(ctx, key)
	}
	return nil
}
