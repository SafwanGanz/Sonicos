package whatsapp

import (
	"context"
	"fmt"
	"strings"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/polymorfa/hypermeow/proto/waCommon"
	"github.com/polymorfa/hypermeow/proto/waE2E"
	"github.com/polymorfa/hypermeow/types"
	"github.com/polymorfa/hypermeow/types/events"
	"google.golang.org/protobuf/proto"
)

func (b *Bot) sendAlbumReply(ctx context.Context, chatJID types.JID, album command.AlbumReply, source *events.Message) error {
	var valid []command.AlbumItem
	var imgCount, vidCount uint32
	for _, it := range album.Items {
		if len(it.Data) == 0 && strings.TrimSpace(it.FilePath) == "" {
			continue
		}
		switch it.Kind {
		case command.MediaVideo:
			vidCount++
			valid = append(valid, it)
		case command.MediaImage, "":
			it.Kind = command.MediaImage
			imgCount++
			valid = append(valid, it)
		}
	}
	if len(valid) == 0 {
		return fmt.Errorf("album reply contains no valid media items")
	}

	if len(valid) == 1 {
		msg, err := b.encodeAlbumChild(ctx, valid[0], source)
		if err != nil {
			return err
		}
		_, _, _, err = b.sender.Send(ctx, chatJID, msg)
		return err
	}

	var contextInfo *waE2E.ContextInfo
	if source != nil {
		contextInfo = quotedContext(source)
	}
	parentMsg := &waE2E.Message{
		AlbumMessage: &waE2E.AlbumMessage{
			ExpectedImageCount: proto.Uint32(imgCount),
			ExpectedVideoCount: proto.Uint32(vidCount),
			ContextInfo:        contextInfo,
		},
	}
	resp, _, _, err := b.sender.Send(ctx, chatJID, parentMsg)
	if err != nil {
		return fmt.Errorf("send album header: %w", err)
	}

	parentKey := &waCommon.MessageKey{
		RemoteJID: proto.String(chatJID.String()),
		FromMe:    proto.Bool(true),
		ID:        proto.String(string(resp.ID)),
	}

	var sentCount int
	var firstErr error
	for i, it := range valid {
		childMsg, encErr := b.encodeAlbumChild(ctx, it, nil)
		if encErr != nil {
			if firstErr == nil {
				firstErr = encErr
			}
			continue
		}
		childMsg.MessageContextInfo = &waE2E.MessageContextInfo{
			MessageAssociation: &waE2E.MessageAssociation{
				AssociationType:  waE2E.MessageAssociation_MEDIA_ALBUM.Enum(),
				ParentMessageKey: parentKey,
				MessageIndex:     proto.Int32(int32(i)),
			},
		}
		if _, _, _, sendErr := b.sender.Send(ctx, chatJID, childMsg); sendErr != nil {
			if firstErr == nil {
				firstErr = sendErr
			}
			continue
		}
		sentCount++
	}
	if firstErr != nil && (album.RequireAll || sentCount == 0) {
		return firstErr
	}
	return nil
}

func (b *Bot) encodeAlbumChild(ctx context.Context, it command.AlbumItem, source *events.Message) (*waE2E.Message, error) {
	if it.Kind == command.MediaVideo {
		return b.encodeVideoReply(ctx, command.VideoReply{
			Data:     it.Data,
			FilePath: it.FilePath,
			Thumb:    it.Thumb,
			Caption:  it.Caption,
			Seconds:  it.Seconds,
			Width:    it.Width,
			Height:   it.Height,
		}, source)
	}
	return b.encodeImageReply(ctx, command.ImageReply{
		Data:     it.Data,
		FilePath: it.FilePath,
		MIMEType: it.MIMEType,
		Caption:  it.Caption,
		Width:    it.Width,
		Height:   it.Height,
		Thumb:    it.Thumb,
	}, source)
}
