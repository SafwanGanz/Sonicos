package plugins

import (
	"context"
	"log/slog"
	"time"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
)

// A status belongs to one invocation. Download polls carry its ID into the
// next choice through the existing chat- and requester-scoped poll session.
type progressKey struct{}
type commandProgress struct {
	id, section, last string
	send              command.ReplyFunc
}

func progressFrom(ctx context.Context) *commandProgress {
	p, _ := ctx.Value(progressKey{}).(*commandProgress)
	return p
}
func progressID(ctx context.Context) string {
	if p := progressFrom(ctx); p != nil {
		return p.id
	}
	return ""
}
func (p *commandProgress) update(ctx context.Context, body string) bool {
	if p == nil || p.id == "" {
		return false
	}
	if body == p.last {
		return true
	}
	err := p.send(ctx, command.Reply{Status: &command.TextStatus{ID: p.id, Text: command.FormatReply(p.section, body)}})
	if err != nil {
		slog.Debug("status edit failed", "error", err)
		return false
	}
	p.last = body
	return true
}
func withProgress(ctx context.Context, msg command.Message, reply command.ReplyFunc, section, initial, id string, work func(context.Context, command.ReplyFunc) error) error {
	if !msg.SupportsMessageEdits {
		return work(ctx, reply)
	}
	p := &commandProgress{id: id, section: section, send: reply}
	if id != "" {
		p.update(ctx, initial)
	} else {
		err := reply(ctx, command.Reply{Status: &command.TextStatus{Text: command.FormatReply(section, initial), OnSent: func(id string) { p.id = id }}})
		if err != nil || p.id == "" {
			return work(ctx, reply)
		}
		p.last = initial
	}
	ctx = context.WithValue(ctx, progressKey{}, p)
	var delivered bool
	err := work(ctx, func(sendCtx context.Context, r command.Reply) error {
		switch {
		case r.Text != "":
			if p.update(sendCtx, r.Text) {
				return nil
			}
		case r.Poll != nil:
			p.update(sendCtx, "Choose an option in the poll.")
		case r.Audio != nil || r.Image != nil || r.Video != nil || r.Document != nil || r.Album != nil:
			p.update(sendCtx, "Sending the result…")
			if err := reply(sendCtx, r); err != nil {
				return err
			}
			delivered = true
			return nil
		}
		return reply(sendCtx, r)
	})
	if err != nil {
		finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Second)
		defer cancel()
		p.update(finish, "Couldn’t complete the request.")
	} else if delivered {
		p.update(ctx, "Ready.")
	}
	return err
}
