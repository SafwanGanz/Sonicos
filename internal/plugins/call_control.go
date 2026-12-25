package plugins

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/owner"
	"github.com/SafwanGanz/Sonicos/internal/streaming"
	"github.com/polymorfa/hypermeow/types"
)

const groupPollPageSize = 10

type groupPollSession struct {
	owner   string
	chat    string
	groups  []command.GroupInfo
	page    int
	expires time.Time
}

var groupPolls = struct {
	sync.Mutex
	sessions map[string]groupPollSession
}{sessions: make(map[string]groupPollSession)}

func init() {
	command.Register(command.Command{
		Name: "sc", Category: "Media & Stickers",
		Description: "Owner only: stream replied audio into an active group call or end it from a DM: !sc <group JID> (reply to audio) | !sc end",
		Handler:     streamFromDM,
	})
	command.Register(command.Command{
		Name: "groups", Category: "General",
		Description: "Owner only: list joined groups in a numbered poll; vote to reveal a group JID",
		Handler:     listGroupsPoll,
	})
	command.RegisterPollHandler(handleGroupsPollVote)
}

func streamFromDM(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	if !owner.IsOwner(msg.Sender, msg.SenderAlt) {
		return reply(ctx, command.Reply{Text: "Only the bot owner can use this command."})
	}
	if msg.Group {
		return reply(ctx, command.Reply{Text: "Use !sc in the bot's DM and reply to the audio you want to stream."})
	}
	if len(args) == 1 && strings.EqualFold(strings.TrimSpace(args[0]), "end") {
		if !streaming.Active() {
			return reply(ctx, command.Reply{Text: "No active voice call to end."})
		}
		if err := streaming.End(ctx); err != nil {
			slog.Error("owner DM end call failed", "error", err)
			return reply(ctx, command.Reply{Text: fmt.Sprintf("Couldn't end the call: %v", err)})
		}
		return reply(ctx, command.Reply{Text: "Ended the active group call."})
	}
	if len(args) != 1 || msg.QuotedMedia == nil {
		return reply(ctx, command.Reply{Text: "Reply to audio with !sc <group JID> to stream it, or use !sc end to leave the active call. Use !groups to find a group JID."})
	}
	groupJID, err := types.ParseJID(strings.TrimSpace(args[0]))
	if err != nil || groupJID.IsEmpty() || (groupJID.Server != "g.us" && groupJID.Server != "lid") {
		return reply(ctx, command.Reply{Text: "Provide a valid group JID or LID from !groups."})
	}
	if !streaming.ActiveForGroup(groupJID) {
		return reply(ctx, command.Reply{Text: "The bot is not in an active call for that group."})
	}
	wavPath, err := mediaToWAV(ctx, msg, reply)
	if err != nil {
		return err
	}
	defer os.Remove(wavPath)
	if err := streaming.StreamExistingCallAsOwner(ctx, groupJID, wavPath, msg.Sender); err != nil {
		slog.Warn("owner DM group stream failed", "group", groupJID.String(), "error", err)
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Couldn't stream into that call: %v", err)})
	}
	return reply(ctx, command.Reply{Text: fmt.Sprintf("Started streaming the quoted audio into %s.", groupJID.String())})
}

func listGroupsPoll(ctx context.Context, msg command.Message, _ []string, reply command.ReplyFunc) error {
	if !owner.IsOwner(msg.Sender, msg.SenderAlt) {
		return reply(ctx, command.Reply{Text: "Only the bot owner can use this command."})
	}
	if msg.Group {
		return reply(ctx, command.Reply{Text: "Use !groups in the bot's DM."})
	}
	if msg.GroupService == nil {
		return reply(ctx, command.Reply{Text: "Group listing is unavailable right now."})
	}
	groups, err := msg.GroupService.ListJoined(ctx)
	if err != nil {
		slog.Warn("list joined groups failed", "error", err)
		return reply(ctx, command.Reply{Text: "Couldn't load the joined groups."})
	}
	if len(groups) == 0 {
		return reply(ctx, command.Reply{Text: "The bot is not in any groups."})
	}
	return sendGroupsPoll(ctx, msg.Sender, msg.Chat, groups, 0, reply)
}

func sendGroupsPoll(ctx context.Context, sender, chat string, groups []command.GroupInfo, page int, reply command.ReplyFunc) error {
	start := page * groupPollPageSize
	if start >= len(groups) {
		return reply(ctx, command.Reply{Text: "That group list page is no longer available. Run !groups again."})
	}
	end := start + groupPollPageSize
	if end > len(groups) {
		end = len(groups)
	}
	options := make([]string, 0, end-start+1)
	for i, group := range groups[start:end] {
		name := strings.TrimSpace(group.Name)
		if name == "" {
			name = "Unnamed group"
		}
		options = append(options, groupPollLabel(start+i+1, name))
	}
	hasNext := end < len(groups)
	if hasNext {
		options = append(options, fmt.Sprintf("Next page (%d-%d)", end+1, min(end+groupPollPageSize, len(groups))))
	}
	session := groupPollSession{owner: sender, chat: chat, groups: append([]command.GroupInfo(nil), groups...), page: page, expires: time.Now().Add(10 * time.Minute)}
	return reply(ctx, command.Reply{Poll: &command.PollReply{
		Name: fmt.Sprintf("Joined groups · page %d", page+1), Options: options, SelectableCount: 1,
		OnSent: func(id string) {
			groupPolls.Lock()
			for key, old := range groupPolls.sessions {
				if time.Now().After(old.expires) {
					delete(groupPolls.sessions, key)
				}
			}
			groupPolls.sessions[id] = session
			groupPolls.Unlock()
		},
	}})
}

func handleGroupsPollVote(ctx context.Context, msg command.Message, reply command.ReplyFunc) error {
	if msg.PollVote == nil || msg.Group {
		return nil
	}
	groupPolls.Lock()
	session, ok := groupPolls.sessions[msg.PollVote.PollMessageID]
	if ok && time.Now().After(session.expires) {
		delete(groupPolls.sessions, msg.PollVote.PollMessageID)
		ok = false
	}
	if ok && !owner.IsOwner(msg.Sender, msg.SenderAlt) && owner.Normalize(session.chat) != owner.Normalize(msg.Chat) {
		ok = false
	}
	groupPolls.Unlock()
	if !ok || len(msg.PollVote.SelectedHashes) == 0 {
		return nil
	}

	start := session.page * groupPollPageSize
	end := min(start+groupPollPageSize, len(session.groups))
	for _, selected := range msg.PollVote.SelectedHashes {
		for i, group := range session.groups[start:end] {
			label := groupPollLabel(start+i+1, group.Name)
			hash := sha256.Sum256([]byte(label))
			if string(hash[:]) == string(selected) {
			groupPolls.Lock()
			delete(groupPolls.sessions, msg.PollVote.PollMessageID)
			groupPolls.Unlock()
			return reply(ctx, command.Reply{Status: &command.TextStatus{
				ID: msg.PollVote.PollMessageID,
				Text: fmt.Sprintf("%s\nJID: %s", label, group.JID),
			}})
			}
		}
	}
	if end < len(session.groups) {
		nextLabel := fmt.Sprintf("Next page (%d-%d)", end+1, min(end+groupPollPageSize, len(session.groups)))
		hash := sha256.Sum256([]byte(nextLabel))
		for _, selected := range msg.PollVote.SelectedHashes {
			if string(hash[:]) == string(selected) {
				groupPolls.Lock()
				delete(groupPolls.sessions, msg.PollVote.PollMessageID)
				groupPolls.Unlock()
				if err := reply(ctx, command.Reply{RevokeMessageID: msg.PollVote.PollMessageID}); err != nil {
					return err
				}
				return sendGroupsPoll(ctx, session.owner, session.chat, session.groups, session.page+1, reply)
			}
		}
	}
	return reply(ctx, command.Reply{Text: "I couldn't match that poll choice. Run !groups again and vote on the latest poll."})
}

func groupPollLabel(number int, name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "Unnamed group"
	}
	return fmt.Sprintf("%d. %s", number, truncateRunes(name, 80))
}
