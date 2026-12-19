package plugins

import (
	"context"
	"crypto/rand"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"sync"
	"time"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
)

func init() {
	for _, cmd := range []command.Command{
		{
			Name:        "ttt",
			Aliases:     []string{"tictactoe"},
			Category:    "Group (Members)",
			Description: "Play Tic-Tac-Toe in chat: !ttt [bot|@user|1-9|quit]",
			Handler:     tttCmd,
		},
		{
			Name:        "coinflip",
			Aliases:     []string{"flip", "coin"},
			Category:    "Group (Members)",
			Description: "Flip a coin (Heads or Tails)",
			Handler:     coinflipCmd,
		},
		{
			Name:        "dice",
			Aliases:     []string{"roll"},
			Category:    "Group (Members)",
			Description: "Roll dice: !dice [sides | NdM] (e.g. !dice 20, !dice 2d6)",
			Handler:     diceCmd,
		},
	} {
		command.Register(cmd)
	}
}

func cryptoRandInt(max int) int {
	if max <= 1 {
		return 0
	}
	n, err := rand.Int(rand.Reader, big.NewInt(int64(max)))
	if err != nil {
		return int(time.Now().UnixNano() % int64(max))
	}
	return int(n.Int64())
}

func coinflipCmd(ctx context.Context, _ command.Message, _ []string, reply command.ReplyFunc) error {
	if cryptoRandInt(2) == 0 {
		return reply(ctx, command.Reply{Text: "🪙 *Heads!*"})
	}
	return reply(ctx, command.Reply{Text: "🪙 *Tails!*"})
}

func diceCmd(ctx context.Context, _ command.Message, args []string, reply command.ReplyFunc) error {
	count := 1
	sides := 6
	if len(args) > 0 {
		arg := strings.ToLower(strings.TrimSpace(args[0]))
		if strings.Contains(arg, "d") {
			parts := strings.SplitN(arg, "d", 2)
			c := 1
			if parts[0] != "" {
				parsedC, err := strconv.Atoi(parts[0])
				if err != nil || parsedC < 1 || parsedC > 10 {
					return reply(ctx, command.Reply{Text: "Dice count must be 1–10 (e.g. `" + botPrefix() + "dice 2d6`)."})
				}
				c = parsedC
			}
			parsedS, err := strconv.Atoi(parts[1])
			if err != nil || parsedS < 2 || parsedS > 1000 {
				return reply(ctx, command.Reply{Text: "Dice sides must be 2–1000 (e.g. `" + botPrefix() + "dice 2d6`)."})
			}
			count = c
			sides = parsedS
		} else {
			parsedS, err := strconv.Atoi(arg)
			if err != nil || parsedS < 2 || parsedS > 1000 {
				return reply(ctx, command.Reply{Text: fmt.Sprintf("Usage: `%sdice [sides | NdM]` (e.g. `20`, `2d6`)", botPrefix())})
			}
			sides = parsedS
		}
	}

	rolls := make([]string, 0, count)
	total := 0
	for i := 0; i < count; i++ {
		r := cryptoRandInt(sides) + 1
		total += r
		rolls = append(rolls, strconv.Itoa(r))
	}
	if count == 1 {
		return reply(ctx, command.Reply{Text: fmt.Sprintf("🎲 Rolled a *d%d*: *%d*", sides, total)})
	}
	return reply(ctx, command.Reply{Text: fmt.Sprintf("🎲 Rolled *%dd%d*: [%s] = *%d*", count, sides, strings.Join(rolls, ", "), total)})
}

type tttGame struct {
	board     [9]string // "", "X", "O"
	playerX   string
	playerO   string // "BOT" for AI
	turn      string // "X" or "O"
	updatedAt time.Time
}

var tttGames = struct {
	mu    sync.Mutex
	rooms map[string]*tttGame
}{
	rooms: make(map[string]*tttGame),
}

const tttIdleTTL = 10 * time.Minute

func tttCmd(ctx context.Context, msg command.Message, args []string, reply command.ReplyFunc) error {
	p := botPrefix()
	senderID := jidUser(msg.Sender)
	if senderID == "" {
		return reply(ctx, command.Reply{Text: "Could not identify player."})
	}

	tttGames.mu.Lock()
	defer tttGames.mu.Unlock()
	now := time.Now()
	for k, g := range tttGames.rooms {
		if now.Sub(g.updatedAt) > tttIdleTTL {
			delete(tttGames.rooms, k)
		}
	}

	arg := ""
	if len(args) > 0 {
		arg = strings.ToLower(strings.TrimSpace(args[0]))
	}

	if arg == "quit" || arg == "end" || arg == "stop" {
		g, exists := tttGames.rooms[msg.Chat]
		if !exists {
			return reply(ctx, command.Reply{Text: "No active Tic-Tac-Toe game in this chat."})
		}
		if g.playerX != senderID && g.playerO != senderID {
			return reply(ctx, command.Reply{Text: "Only current players can end the game."})
		}
		delete(tttGames.rooms, msg.Chat)
		return reply(ctx, command.Reply{Text: "🛑 Tic-Tac-Toe game ended."})
	}

	// Numeric move 1..9
	if cell, err := strconv.Atoi(arg); err == nil && cell >= 1 && cell <= 9 {
		g, exists := tttGames.rooms[msg.Chat]
		if !exists {
			return reply(ctx, command.Reply{Text: fmt.Sprintf("No active game. Start one with `%sttt bot` or `%sttt @opponent`.", p, p)})
		}
		expected := g.playerX
		if g.turn == "O" {
			expected = g.playerO
		}
		if expected != senderID {
			return reply(ctx, command.Reply{Text: "It's not your turn."})
		}
		idx := cell - 1
		if g.board[idx] != "" {
			return reply(ctx, command.Reply{Text: "That square is already taken. Pick another (1–9)."})
		}
		g.board[idx] = g.turn
		g.updatedAt = now

		if winner := tttWinner(g.board); winner != "" {
			boardStr := renderTTTBoard(g.board)
			delete(tttGames.rooms, msg.Chat)
			return reply(ctx, command.Reply{
				Text:     fmt.Sprintf("🏆 @%s (%s) wins!\n\n%s", senderID, winner, boardStr),
				Mentions: []string{msg.Sender},
			})
		}
		if tttIsFull(g.board) {
			boardStr := renderTTTBoard(g.board)
			delete(tttGames.rooms, msg.Chat)
			return reply(ctx, command.Reply{Text: fmt.Sprintf("🤝 It's a draw!\n\n%s", boardStr)})
		}

		if g.turn == "X" {
			g.turn = "O"
		} else {
			g.turn = "X"
		}

		if g.turn == "O" && g.playerO == "BOT" {
			move := tttBestMove(g.board)
			if move >= 0 {
				g.board[move] = "O"
				if winner := tttWinner(g.board); winner != "" {
					boardStr := renderTTTBoard(g.board)
					delete(tttGames.rooms, msg.Chat)
					return reply(ctx, command.Reply{Text: fmt.Sprintf("🤖 Sonicos (O) wins!\n\n%s", boardStr)})
				}
				if tttIsFull(g.board) {
					boardStr := renderTTTBoard(g.board)
					delete(tttGames.rooms, msg.Chat)
					return reply(ctx, command.Reply{Text: fmt.Sprintf("🤝 It's a draw!\n\n%s", boardStr)})
				}
				g.turn = "X"
			}
			return reply(ctx, command.Reply{
				Text: fmt.Sprintf("🎮 *Tic-Tac-Toe* (Your turn ❌ @%s)\n\n%s\n\nSend `%sttt <1-9>`", senderID, renderTTTBoard(g.board), p),
			})
		}

		nextUser := g.playerX
		sym := "❌"
		if g.turn == "O" {
			nextUser = g.playerO
			sym = "⭕"
		}
		return reply(ctx, command.Reply{
			Text: fmt.Sprintf("🎮 *Tic-Tac-Toe* (Turn: %s @%s)\n\n%s\n\nSend `%sttt <1-9>`", sym, nextUser, renderTTTBoard(g.board), p),
		})
	}

	// Start a new game
	if _, exists := tttGames.rooms[msg.Chat]; exists {
		g := tttGames.rooms[msg.Chat]
		return reply(ctx, command.Reply{
			Text: fmt.Sprintf("A Tic-Tac-Toe game is already active!\n\n%s\n\nPlay with `%sttt <1-9>` or end with `%sttt quit`.", renderTTTBoard(g.board), p, p),
		})
	}

	opponent := "BOT"
	oppLabel := "Sonicos Bot"
	if len(msg.MentionedJIDs) > 0 && jidUser(msg.MentionedJIDs[0]) != "" && jidUser(msg.MentionedJIDs[0]) != senderID {
		opponent = jidUser(msg.MentionedJIDs[0])
		oppLabel = "@" + opponent
	} else if msg.QuotedSender != "" && jidUser(msg.QuotedSender) != "" && jidUser(msg.QuotedSender) != senderID && arg != "bot" {
		opponent = jidUser(msg.QuotedSender)
		oppLabel = "@" + opponent
	}

	g := &tttGame{
		playerX:   senderID,
		playerO:   opponent,
		turn:      "X",
		updatedAt: now,
	}
	tttGames.rooms[msg.Chat] = g
	return reply(ctx, command.Reply{
		Text: fmt.Sprintf("🎮 *Tic-Tac-Toe Started!*\n❌ @%s vs ⭕ %s\n\n%s\n\n❌ plays first: `%sttt <1-9>`", senderID, oppLabel, renderTTTBoard(g.board), p),
	})
}

func renderTTTBoard(b [9]string) string {
	numGlyphs := [9]string{"1️⃣", "2️⃣", "3️⃣", "4️⃣", "5️⃣", "6️⃣", "7️⃣", "8️⃣", "9️⃣"}
	cell := func(i int) string {
		switch b[i] {
		case "X":
			return "❌"
		case "O":
			return "⭕"
		default:
			return numGlyphs[i]
		}
	}
	return fmt.Sprintf("%s %s %s\n%s %s %s\n%s %s %s",
		cell(0), cell(1), cell(2),
		cell(3), cell(4), cell(5),
		cell(6), cell(7), cell(8),
	)
}

var tttLines = [8][3]int{
	{0, 1, 2}, {3, 4, 5}, {6, 7, 8},
	{0, 3, 6}, {1, 4, 7}, {2, 5, 8},
	{0, 4, 8}, {2, 4, 6},
}

func tttWinner(b [9]string) string {
	for _, line := range tttLines {
		if b[line[0]] != "" && b[line[0]] == b[line[1]] && b[line[1]] == b[line[2]] {
			return b[line[0]]
		}
	}
	return ""
}

func tttIsFull(b [9]string) bool {
	for _, v := range b {
		if v == "" {
			return false
		}
	}
	return true
}

func tttBestMove(b [9]string) int {
	// 1. Win if possible
	for i := 0; i < 9; i++ {
		if b[i] == "" {
			b[i] = "O"
			if tttWinner(b) == "O" {
				return i
			}
			b[i] = ""
		}
	}
	// 2. Block X's winning move
	for i := 0; i < 9; i++ {
		if b[i] == "" {
			b[i] = "X"
			if tttWinner(b) == "X" {
				return i
			}
			b[i] = ""
		}
	}
	// 3. Center, corners, sides
	for _, idx := range []int{4, 0, 2, 6, 8, 1, 3, 5, 7} {
		if b[idx] == "" {
			return idx
		}
	}
	return -1
}
