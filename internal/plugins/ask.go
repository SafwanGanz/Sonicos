package plugins

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/functions/ai"
	"github.com/SafwanGanz/Sonicos/internal/owner"
)

const maxAskImageBytes = 8 * 1024 * 1024

func init() {
	command.Register(command.Command{
		Name:        "ask",
		Aliases:     []string{"ai", "gpt"},
		Category:    "Utilities",
		Description: "Ask AI (text, quoted image vision, or voice reply): !ask <prompt> | !ask voice <prompt> | !ask chat on|off | !ask reset | !ask provider",
		Handler:     askCmd,
	})
	command.Watch(watchAIChat)
	command.WatchDM(watchAIChat)
}

func askCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	prefix := botPrefix()

	if len(args) == 0 && strings.TrimSpace(msg.QuotedText) == "" && msg.MediaSource == nil && msg.QuotedMedia == nil {
		st := ai.Default().Status()
		return reply(ctx, command.Reply{
			Text: fmt.Sprintf(
				"🤖 *Sonicos AI* _(provider: %[2]s)_\n"+
					"• `%[1]sask <question>` _(or reply to a message/image)_\n"+
					"• `%[1]sask voice <question>` — spoken voice note reply\n"+
					"• `%[1]sask chat on|off` — opt-in auto-reply in this chat\n"+
					"• `%[1]sask reset` — clear conversation memory here\n"+
					"• `%[1]sask provider [auto|gemini|groq]` · `%[1]sask model [name]`",
				prefix, st.AIProvider,
			),
		})
	}

	if len(args) > 0 {
		sub := strings.ToLower(strings.TrimSpace(args[0]))
		switch sub {
		case "reset", "clear", "forget":
			res, err := ai.Default().Ask(ctx, ai.ChatRequest{ChatID: msg.Chat, Reset: true})
			if err != nil {
				return reply(ctx, command.Reply{Text: fmt.Sprintf("❌ %v", err)})
			}
			return reply(ctx, command.Reply{Text: "🧹 " + res.Text})
		case "provider", "engine":
			return askProviderCmd(ctx, msg, args[1:], reply, prefix)
		case "model":
			return askModelCmd(ctx, msg, args[1:], reply, prefix)
		case "chat", "auto", "mode":
			return askChatModeCmd(ctx, msg, args[1:], reply, prefix)
		case "voice", "tts", "speak":
			prompt := strings.TrimSpace(strings.Join(args[1:], " "))
			if prompt == "" && strings.TrimSpace(msg.QuotedText) == "" && msg.MediaSource == nil && msg.QuotedMedia == nil {
				return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%sask voice <question>`", prefix)})
			}
			return askAndReply(ctx, msg, prompt, true, true, reply)
		}
	}

	prompt := strings.TrimSpace(strings.Join(args, " "))
	return askAndReply(ctx, msg, prompt, false, true, reply)
}

func askProviderCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc, prefix string) error {
	if len(args) == 0 {
		st := ai.Default().Status()
		model := st.AIModel
		if model == "" {
			model = "(provider default)"
		}
		return reply(ctx, command.Reply{
			Text: fmt.Sprintf(
				"🤖 *AI Provider Status*\n"+
					"> *Active Engine:* %s\n"+
					"> *Model Override:* %s\n"+
					"> *Gemini Key:* %s · *Groq Key:* %s\n"+
					"Change: `%sask provider <auto|gemini|groq>`",
				st.AIProvider, model,
				configuredBadge(st.GeminiConfigured), configuredBadge(st.GroqConfigured),
				prefix,
			),
		})
	}
	if !owner.IsAuthorized(msg.FromMe, msg.Sender, msg.SenderAlt) {
		return reply(ctx, command.Reply{Text: "Only bot owner or sudo can change the global AI provider."})
	}
	norm, err := ai.Default().SetAIProvider(ctx, msg.ModerationStore, args[0])
	if err != nil {
		return reply(ctx, command.Reply{Text: err.Error()})
	}
	return reply(ctx, command.Reply{Text: fmt.Sprintf("✅ Default AI provider set to `%s`.", norm)})
}

func askModelCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc, prefix string) error {
	if len(args) == 0 {
		st := ai.Default().Status()
		model := st.AIModel
		if model == "" {
			model = "(provider default)"
		}
		return reply(ctx, command.Reply{Text: fmt.Sprintf("AI model override: `%s`\nSet with `%sask model <name>`.", model, prefix)})
	}
	if !owner.IsAuthorized(msg.FromMe, msg.Sender, msg.SenderAlt) {
		return reply(ctx, command.Reply{Text: "Only bot owner or sudo can change the global AI model."})
	}
	if err := ai.Default().SetAIModel(ctx, msg.ModerationStore, args[0]); err != nil {
		return reply(ctx, command.Reply{Text: err.Error()})
	}
	return reply(ctx, command.Reply{Text: fmt.Sprintf("✅ AI model override set to `%s`.", strings.TrimSpace(args[0]))})
}

func askChatModeCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc, prefix string) error {
	if msg.ModerationStore == nil {
		return reply(ctx, command.Reply{Text: "Chat settings storage is unavailable right now."})
	}
	if msg.Group {
		if _, ok, err := requireGroupAdmin(ctx, msg, reply, false); err != nil || !ok {
			return err
		}
	}
	shields, err := msg.ModerationStore.GetShields(ctx, msg.Chat)
	if err != nil {
		return reply(ctx, command.Reply{Text: "Could not load chat AI settings."})
	}
	if len(args) == 0 || strings.EqualFold(args[0], "status") {
		state := "OFF"
		hint := "I respond when you @mention me or reply to my messages."
		if !msg.Group {
			hint = "I respond to messages in this DM automatically when enabled."
		}
		if shields.AIChatEnabled {
			state = "ON"
		}
		return reply(ctx, command.Reply{
			Text: fmt.Sprintf("> *AI Auto-Reply Chat:* %s\n> *Behavior:* %s\n> *Enable:* %sask chat on\n> *Disable:* %sask chat off", state, hint, prefix, prefix),
		})
	}
	enable, ok := parseOnOff(args[0])
	if !ok {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%sask chat <on|off|status>`", prefix)})
	}
	val := "0"
	if enable {
		val = "1"
	}
	if err := msg.ModerationStore.SetShield(ctx, msg.Chat, "ai_chat_enabled", val); err != nil {
		return reply(ctx, command.Reply{Text: "Failed to save AI chat setting."})
	}
	if enable {
		return reply(ctx, command.Reply{Text: "✅ AI auto-reply chat *enabled* for this conversation."})
	}
	return reply(ctx, command.Reply{Text: "AI auto-reply chat *disabled* for this conversation."})
}

func watchAIChat(ctx context.Context, msg command.Message, reply command.ReplyFunc) error {
	if msg.FromMe || msg.ModerationStore == nil || msg.PollVote != nil {
		return nil
	}
	if msg.Group && !msg.BotMentioned && !msg.QuotedFromMe {
		return nil
	}
	prompt := strings.TrimSpace(msg.Text)
	if prompt == "" && msg.MediaSource == nil && msg.QuotedMedia == nil {
		return nil
	}
	if prefix := botPrefix(); prefix != "" && strings.HasPrefix(prompt, prefix) {
		return nil
	}
	shields, err := msg.ModerationStore.GetShields(ctx, msg.Chat)
	if err != nil || !shields.AIChatEnabled {
		return nil
	}
	st := ai.Default().Status()
	if !st.GeminiConfigured && !st.GroqConfigured {
		return nil
	}
	return askAndReply(ctx, msg, prompt, false, false, reply)
}

func askAndReply(ctx context.Context, msg command.Message, prompt string, voiceReply, notifyErrors bool, reply command.ReplyFunc) error {
	st := ai.Default().Status()
	if !st.GeminiConfigured && !st.GroqConfigured {
		if !notifyErrors {
			return nil
		}
		return reply(ctx, command.Reply{Text: "No AI provider API key is configured. Set `GEMINI_API_KEY` or `GROQ_API_KEY`, or configure one in the web dashboard Settings."})
	}

	var imgData []byte
	var imgMIME string
	if att, ok := downloadAskImage(ctx, msg); ok {
		imgData = att.Data
		imgMIME = att.MIMEType
		if imgMIME == "" {
			imgMIME = "image/jpeg"
		}
	}

	fullPrompt := strings.TrimSpace(prompt)
	if qt := strings.TrimSpace(msg.QuotedText); qt != "" {
		if fullPrompt == "" {
			fullPrompt = "Respond to or explain this message:\n\n" + qt
		} else {
			fullPrompt = fmt.Sprintf("[Quoted message]: %s\n\n%s", qt, fullPrompt)
		}
	} else if fullPrompt == "" && len(imgData) > 0 {
		fullPrompt = "Describe and analyze this image concisely."
	}

	req := ai.ChatRequest{
		ChatID:    msg.Chat,
		Prompt:    fullPrompt,
		ImageData: imgData,
		ImageMIME: imgMIME,
	}
	if voiceReply {
		req.SystemPrompt = "You are Sonicos AI inside WhatsApp. Reply naturally in 2-4 concise spoken sentences without markdown formatting or bullet lists so text-to-speech sounds conversational."
	}

	res, err := ai.Default().Ask(ctx, req)
	if err != nil {
		slog.Warn("ask ai failed", "chat", msg.Chat, "error", err)
		if !notifyErrors {
			return nil
		}
		return reply(ctx, command.Reply{Text: "❌ AI service could not answer right now. Please try again in a moment."})
	}

	if !voiceReply {
		return reply(ctx, command.Reply{VerbatimText: true, Text: res.Text})
	}

	ttsRes, ttsErr := ai.Default().SynthesizeTTS(ctx, ai.TTSRequest{
		Text: res.Text,
		EdgeFallback: func(fbCtx context.Context, fbText, fbVoice string) ([]byte, error) {
			v, _ := ttsReg.find(fbCtx, fbVoice)
			if v == nil {
				v, _ = ttsReg.find(fbCtx, "")
			}
			if v == nil {
				return nil, fmt.Errorf("edge voices unavailable")
			}
			return synthesizeTTS(fbCtx, fbText, v.ShortName)
		},
	})
	if ttsErr != nil {
		slog.Warn("ask voice synthesis fallback to text", "chat", msg.Chat, "error", ttsErr)
		return reply(ctx, command.Reply{VerbatimText: true, Text: res.Text})
	}

	opusData, seconds, waveform, encErr := audioToOpusPTT(ctx, ttsRes.Audio, ttsRes.Format)
	if encErr != nil {
		slog.Warn("ask voice encode fallback to text", "chat", msg.Chat, "error", encErr)
		return reply(ctx, command.Reply{VerbatimText: true, Text: res.Text})
	}

	return reply(ctx, command.Reply{
		Audio: &command.AudioReply{
			Data:     opusData,
			MIMEType: "audio/ogg; codecs=opus",
			Seconds:  seconds,
			Waveform: waveform,
			PTT:      true,
		},
	})
}

func downloadAskImage(ctx context.Context, msg command.Message) (command.Attachment, bool) {
	for _, src := range []command.MediaSource{msg.MediaSource, msg.QuotedMedia} {
		if src == nil {
			continue
		}
		att, err := src.Download(ctx)
		if err != nil || att.Kind != command.MediaImage || len(att.Data) == 0 || len(att.Data) > maxAskImageBytes {
			continue
		}
		return att, true
	}
	return command.Attachment{}, false
}

func parseOnOff(raw string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "on", "enable", "enabled", "true", "1", "yes":
		return true, true
	case "off", "disable", "disabled", "false", "0", "no":
		return false, true
	default:
		return false, false
	}
}
