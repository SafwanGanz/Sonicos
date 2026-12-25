package plugins

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/owner"
	"github.com/SafwanGanz/Sonicos/internal/streaming"
	"github.com/polymorfa/hypermeow/types"
)

func init() {
	command.Register(command.Command{
		Name: "sc", Category: "Media & Stickers",
		Description: "Owner only: stream replied audio into an active group call or end it from a DM: !sc <group JID> (reply to audio) | !sc end",
		Handler:     streamFromDM,
	})
	command.Register(command.Command{
		Name: "groups", Aliases: []string{"group"}, Category: "General",
		Description: "Owner only: list joined group names and JIDs: !groups",
		Handler:     listGroupsPoll,
	})
	command.Register(command.Command{
		Name: "aicall", Category: "Group (Admins)",
		Description: "Admin only: start or stop Sonicos Voice in the active group call: !aicall | !aicall stop",
		Handler:     aiCallCommand,
	})
}

func aiCallCommand(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	if _, ok, err := requireGroupAdmin(ctx, msg, reply, false); err != nil || !ok {
		return err
	}
	groupJID, err := types.ParseJID(msg.Chat)
	if err != nil || groupJID.IsEmpty() {
		return reply(ctx, command.Reply{Text: "Couldn't resolve this group."})
	}
	if len(args) > 0 {
		if len(args) == 1 && (strings.EqualFold(strings.TrimSpace(args[0]), "who") || strings.EqualFold(strings.TrimSpace(args[0]), "speaker")) {
			if !streaming.ActiveForGroup(groupJID) || !streaming.AICallActive() {
				return reply(ctx, command.Reply{Text: "Sonicos Voice is not active in this call."})
			}
			speaker := streaming.AICallSpeaker()
			if speaker == "" {
				return reply(ctx, command.Reply{Text: "Sonicos Voice is waiting for the first person to speak."})
			}
			return reply(ctx, command.Reply{Text: "Sonicos Voice is locked to " + speaker})
		}
		if len(args) != 1 || (!strings.EqualFold(strings.TrimSpace(args[0]), "stop") && !strings.EqualFold(strings.TrimSpace(args[0]), "end")) {
			return reply(ctx, command.Reply{Text: "Usage: !aicall, !aicall who, or !aicall stop (also !aicall end)"})
		}
		if !streaming.ActiveForGroup(groupJID) || !streaming.AICallActive() {
			return reply(ctx, command.Reply{Text: "Sonicos Voice is not active in this call."})
		}
		streaming.StopAICall()
		return reply(ctx, command.Reply{Text: "Stopped Sonicos Voice. The group call is still active."})
	}
	if !streaming.ActiveForGroup(groupJID) {
		return reply(ctx, command.Reply{Text: "Start or join the group call first, then run !aicall."})
	}
	if err := streaming.StartAICall(ctx, groupJID); err != nil {
		slog.Warn("Sonicos Voice failed to start", "error", err)
		return reply(ctx, command.Reply{Text: "Sonicos Voice couldn't start. Check the bot logs for details."})
	}
	return reply(ctx, command.Reply{Text: "Sonicos Voice is active in this call. Use !aicall stop to turn it off."})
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
	const maxReplyBytes = 3500
	var chunks []string
	var chunk strings.Builder
	chunk.WriteString(fmt.Sprintf("Joined groups (%d):\n", len(groups)))
	for i, group := range groups {
		name := strings.TrimSpace(group.Name)
		if name == "" {
			name = "Unnamed group"
		}
		entry := fmt.Sprintf("\n%d. %s\n   JID: %s\n", i+1, truncateRunes(name, 120), group.JID)
		if chunk.Len()+len(entry) > maxReplyBytes && chunk.Len() > 0 {
			chunks = append(chunks, chunk.String())
			chunk.Reset()
			chunk.WriteString(fmt.Sprintf("Joined groups (%d), continued:\n", len(groups)))
		}
		chunk.WriteString(entry)
	}
	if chunk.Len() > 0 {
		chunks = append(chunks, chunk.String())
	}
	for _, text := range chunks {
		if err := reply(ctx, command.Reply{Text: text}); err != nil {
			return err
		}
	}
	return nil
}
