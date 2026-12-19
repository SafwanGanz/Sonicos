package plugins

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/functions/community"
	"github.com/SafwanGanz/Sonicos/internal/functions/welcomecard"
	"github.com/SafwanGanz/Sonicos/internal/shared"
)

func init() {
	for _, def := range []struct {
		name, description string
		aliases           []string
	}{
		{"community", "Group XP and games · status, on or off", []string{"games"}},
		{"profile", "Your level, rank, streak and badges · profile forget deletes your score", []string{"level", "badges", "streak"}},
		{"rank", "Top ten by XP · rank weekly or rank all", []string{"xp"}},
		{"quiz", "Start a group trivia challenge", nil},
		{"mathquiz", "Race to solve an arithmetic question", nil},
		{"scramble", "Unscramble a word before time runs out", nil},
		{"flag", "Guess the country from its flag", nil},
		{"emojiquiz", "Guess the phrase from emojis", nil},
		{"answer", "Submit an answer to the active group challenge", []string{"guess"}},
	} {
		section := "GROUP CHALLENGE"
		switch def.name {
		case "community":
			section = "COMMUNITY"
		case "profile":
			section = "MEMBER PROFILE"
		case "rank":
			section = "XP LEADERBOARD"
		}
		command.Register(command.Command{Name: def.name, ReplySection: section, Aliases: def.aliases, Category: "Community", Description: def.description, Handler: func(ctx context.Context, m command.Message, args []string, reply command.ReplyFunc) error {
			return communityCommand(ctx, m, def.name, args, reply)
		}})
	}
	command.RegisterInteraction(resolveQuotedAnswer)
	command.Watch(awardChatXP)
}

func resolveQuotedAnswer(ctx context.Context, m command.Message, prefix string) (command.Message, bool, error) {
	store, ok := m.ModerationStore.(community.Store)
	if !ok || !m.Group || m.QuotedMessageID == "" || m.IsViewOnce || m.QuotedViewOnce || m.PollVote != nil || strings.TrimSpace(m.Text) == "" {
		return m, false, nil
	}
	matches, err := store.IsRoundPrompt(ctx, m.Chat, m.QuotedMessageID, time.Now())
	if err != nil || !matches {
		return m, false, err
	}
	m.QuizPromptID = m.QuotedMessageID
	m.Text = prefix + "answer " + m.Text
	return m, true, nil
}

func playerID(m command.Message) string {
	sender := m.Sender
	if strings.HasSuffix(m.SenderAlt, "@s.whatsapp.net") {
		sender = m.SenderAlt
	}
	if user, server, ok := strings.Cut(sender, "@"); ok {
		return jidUser(user) + "@" + server
	}
	return sender
}
func awardChatXP(ctx context.Context, m command.Message, _ command.ReplyFunc) error {
	store, ok := m.ModerationStore.(community.Store)
	if !ok || !m.Group || m.FromMe || m.Sender == "" || m.IsViewOnce || strings.TrimSpace(m.Text) == "" {
		return nil
	}
	cfg, err := m.ModerationStore.GetGroupConfig(ctx, m.Chat)
	if err == nil && cfg.BotEnabled && cfg.CommunityEnabled {
		if err := store.ScoreChat(ctx, m.Chat, playerID(m), m.SenderName, time.Now()); err != nil {
			slog.Warn("community score unavailable", "error", err)
		}
	}
	return nil
}

func communityCommand(ctx context.Context, m command.Message, cmd string, args []string, reply command.ReplyFunc) error {
	send := func(text string) error { return reply(ctx, command.Reply{Text: text}) }
	if !m.Group {
		return send("Community features are available in groups only.")
	}
	store, ok := m.ModerationStore.(community.Store)
	if !ok || m.Sender == "" {
		return send("Community storage is unavailable.")
	}
	arg := strings.ToLower(strings.Join(args, " "))
	p := botPrefix()
	id, now := playerID(m), time.Now()
	if cmd == "profile" && arg == "forget" {
		if err := store.ForgetPlayer(ctx, m.Chat, id); err != nil {
			return err
		}
		return send("Your XP, wins and streak for this group were deleted. New activity can earn XP again.")
	}
	cfg, err := m.ModerationStore.GetGroupConfig(ctx, m.Chat)
	if err != nil {
		return err
	}
	if cmd == "community" && (arg == "on" || arg == "off" || arg == "stop") {
		if _, allowed, err := requireGroupAdmin(ctx, m, reply, false); !allowed || err != nil {
			return err
		}
		if arg != "on" {
			if err := store.ClearRound(ctx, m.Chat); err != nil {
				return err
			}
			if arg == "stop" {
				return send("The current round has ended.")
			}
			if err := m.ModerationStore.SetGroupConfigField(ctx, m.Chat, "community_enabled", "0"); err != nil {
				return err
			}
			return send("Community scoring and games paused. Existing scores are preserved.")
		}
		if err := m.ModerationStore.SetGroupConfigField(ctx, m.Chat, "community_enabled", "1"); err != nil {
			return err
		}
		return send(fmt.Sprintf("*Community enabled*\nThis group now stores display names, member IDs, XP, wins and streaks. Earn 1 XP per minute of chat and 10 XP per win. Use `%sprofile forget` to erase your score.\nStart with `%squiz` or `%scommunity`.", p, p, p))
	}
	if !cfg.CommunityEnabled {
		return send(fmt.Sprintf("Community is off. A group admin can enable games and XP with `%scommunity on`.", p))
	}
	switch cmd {
	case "community":
		return sendCommandMenu(ctx, m, strings.Join([]string{
			commandSection("Play", guideRow(p, "quiz", "General knowledge"), guideRow(p, "mathquiz", "Quick maths"), guideRow(p, "flag", "Guess the country"), guideRow(p, "scramble", "Unscramble a word"), guideRow(p, "emojiquiz", "Decode the phrase"), guideRow(p, "answer <guess>", "Enter your answer")),
			commandSection("Scores", guideRow(p, "profile", "See your level and badges"), guideRow(p, "wrapped", "Share this week’s group recap"), guideRow(p, "rank weekly", "This week's standings"), guideRow(p, "rank all", "All-time standings")),
			commandSection("Admin controls", guideRow(p, "community stop", "End the current round"), guideRow(p, "community off", "Pause games and scoring")),
		}, "\n\n"), reply)
	case "profile":
		player, err := store.Profile(ctx, m.Chat, id, now)
		if err != nil {
			return err
		}
		if m.SenderName != "" {
			player.Name = m.SenderName
		}
		if player.Name == "" {
			player.Name = "Group member"
		}
		caption := fmt.Sprintf("── *%s* ──\n> *Level:* %d · %d XP\n> *This week:* %d XP\n> *Wins:* %d\n> *Streak:* %d days", player.Name, player.Level(), player.XP, player.Weekly, player.Wins, player.Streak)
		if player.Rank > 0 {
			caption += fmt.Sprintf("\n> *Rank:* #%d\n> *Badges:* %s", player.Rank, strings.Join(player.Badges(), " · "))
		}
		release, err := shared.AcquireRenderSlot(ctx)
		if err != nil {
			return err
		}
		data, thumb, w, h, err := welcomecard.GenerateProfileJPEG(player, cfg.WelcomeTheme)
		release()
		if err != nil {
			return send(caption)
		}
		return reply(ctx, command.Reply{Image: &command.ImageReply{Data: data, Thumb: thumb, Width: uint32(w), Height: uint32(h), Caption: caption, MIMEType: "image/jpeg"}})
	case "rank":
		if arg != "" && arg != "weekly" && arg != "all" {
			return send(commandSection("Usage", guideRow(p, "rank weekly", "This week"), guideRow(p, "rank all", "All time")))
		}
		weekly := arg != "all"
		players, err := store.Standings(ctx, m.Chat, weekly, now)
		if err != nil {
			return err
		}
		if len(players) == 0 {
			return send("No scores yet. Chat or win a round to earn XP.")
		}
		var b strings.Builder
		if weekly {
			b.WriteString("── *Weekly XP* ──\n_Monday to Sunday UTC_")
		} else {
			b.WriteString("── *All-time XP* ──")
		}
		rank, last := 0, -1
		for i, player := range players {
			points := player.XP
			if weekly {
				points = player.Weekly
			}
			if points != last {
				rank = i + 1
				last = points
			}
			if player.Name == "" {
				player.Name = "Group member"
			}
			fmt.Fprintf(&b, "\n`%02d`  %s · %d XP", rank, player.Name, points)
		}
		return send(b.String())
	case "answer":
		if arg == "" {
			return send(commandSection("Usage", guideRow(p, "answer <guess>", "Enter your answer")))
		}
		round, won, err := store.GuessPrompt(ctx, m.Chat, id, m.SenderName, arg, m.QuizPromptID, now)
		if err != nil {
			return err
		}
		if won {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("🏆 @%s got it! *%s* · +10 XP", jidUser(m.Sender), round.Answer), Mentions: []string{m.Sender}})
		}
		if round.Expires == 0 {
			if m.QuizPromptID != "" {
				return nil
			}
			return send("No active challenge. Start one with `" + p + "quiz`.")
		}
		if round.Expires <= now.Unix() {
			return send("Time’s up! The answer was *" + round.Answer + "*.")
		}
		return send("Try again. " + strconv.FormatInt(round.Expires-now.Unix(), 10) + "s left.")
	}
	round, err := store.StartRound(ctx, m.Chat, newChallenge(cmd), now)
	if err != nil {
		return err
	}
	return reply(ctx, command.Reply{Text: fmt.Sprintf("── *%s* ──\n> *Time left:* %ds\n\n%s\n\nSwipe to reply with your answer, or use `%sanswer <guess>`. First correct answer wins 10 XP.", round.Game, round.Expires-now.Unix(), round.Prompt, p), OnTextSent: func(id string) error { return store.BindPrompt(ctx, round.Token, id) }})
}

func newChallenge(game string) community.Round {
	switch game {
	case "mathquiz":
		a, b, c := cryptoRandInt(18)+3, cryptoRandInt(11)+2, cryptoRandInt(50)+1
		return community.Round{Game: "Quick maths", Prompt: fmt.Sprintf("%d × %d + %d = ?", a, b, c), Answer: strconv.Itoa(a*b + c)}
	case "scramble":
		words := strings.Fields("lantern thunder rhythm keyboard village candle breeze planet forest telescope camera pebble compass coconut volcano rainbow waterfall bicycle balcony spinach")
		word := words[cryptoRandInt(len(words))]
		chars := []byte(word)
		for i := len(chars) - 1; i > 0; i-- {
			j := cryptoRandInt(i + 1)
			chars[i], chars[j] = chars[j], chars[i]
		}
		if string(chars) == word {
			chars = append(chars[1:], chars[0])
		}
		return community.Round{Game: "Word scramble", Prompt: "Unscramble " + strings.ToUpper(string(chars)), Answer: word}
	case "flag":
		flags := [][2]string{{"🇮🇳", "india"}, {"🇯🇵", "japan"}, {"🇧🇷", "brazil"}, {"🇱🇰", "sri lanka"}, {"🇨🇦", "canada"}, {"🇿🇦", "south africa"}, {"🇳🇵", "nepal"}, {"🇬🇭", "ghana"}, {"🇰🇪", "kenya"}, {"🇦🇷", "argentina"}, {"🇫🇷", "france"}, {"🇧🇹", "bhutan"}, {"🇲🇽", "mexico"}, {"🇮🇩", "indonesia"}, {"🇳🇬", "nigeria"}, {"🇵🇹", "portugal"}}
		pair := flags[cryptoRandInt(len(flags))]
		return community.Round{Game: "Name the flag", Prompt: "Which country is this? " + pair[0], Answer: pair[1]}
	case "emojiquiz":
		puzzles := [][2]string{{"🌧️🐱🐶", "raining cats and dogs"}, {"🍎🥧", "apple pie"}, {"🌙🚶", "moonwalk"}, {"🧊☕", "iced coffee"}, {"🌻", "sunflower"}, {"🔥🚒", "fire engine"}, {"🦷🧚", "tooth fairy"}, {"🌈🐟", "rainbow fish"}, {"📚🐛", "bookworm"}, {"🍯🌙", "honeymoon"}}
		pair := puzzles[cryptoRandInt(len(puzzles))]
		return community.Round{Game: "Emoji puzzle", Prompt: fmt.Sprintf("%s · %d letters", pair[0], len(strings.ReplaceAll(pair[1], " ", ""))), Answer: pair[1]}
	default:
		questions := [][2]string{{"Which planet has the shortest day?", "jupiter"}, {"What is the capital of Kenya?", "nairobi"}, {"What is the largest ocean? (one word)", "pacific"}, {"Which instrument has 88 keys in its standard modern form?", "piano"}, {"Which element has the symbol Fe?", "iron"}, {"What is the square root of 169?", "13"}, {"Which animal is the tallest living land mammal?", "giraffe"}, {"What is the capital of Bhutan?", "thimphu"}, {"Which language is Sonicos written in?", "go"}, {"How many sides does a dodecagon have? Use digits.", "12"}, {"Which gas makes up most of Earth's atmosphere?", "nitrogen"}, {"What is the largest hot desert?", "sahara"}, {"Which planet is known as the red planet?", "mars"}, {"What is the capital of Japan?", "tokyo"}, {"Which metal has the chemical symbol Au?", "gold"}}
		pair := questions[cryptoRandInt(len(questions))]
		return community.Round{Game: "Quick quiz", Prompt: pair[0], Answer: pair[1]}
	}
}
