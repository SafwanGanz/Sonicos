package plugins

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	command "github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/config"
	"github.com/SafwanGanz/Sonicos/internal/functions/ai"
)

func init() {
	command.Register(command.Command{Name: "doctor", Category: "General", Permission: string(command.PermOwner), Description: "Check storage, optional media tools and AI configuration (owner only)", ReplySection: "DIAGNOSTICS", Handler: doctor})
}

func doctor(ctx context.Context, msg command.Message, _ []string, reply command.ReplyFunc) error {
	var out strings.Builder
	platform, _, ephemeral := config.Cloud()
	if platform == "" {
		platform = "local"
	}
	fmt.Fprintf(&out, "── *System* ──\n> *Host:* %s\n> *Database:* %s", platform, config.DBDriver())
	if msg.ModerationStore != nil {
		if _, _, err := msg.ModerationStore.GetBotSetting(ctx, "bot_mode"); err != nil {
			out.WriteString(" (read failed)")
		} else {
			out.WriteString(" (read OK)")
		}
	}
	if ephemeral {
		out.WriteString("\n⚠ Temporary storage. Use PostgreSQL or mount a volume at the database directory before redeploying.")
	}
	out.WriteString("\n\n── *Media tools* ──")
	for _, name := range []string{"ffmpeg", "ffprobe", "yt-dlp", "gallery-dl", "edge-tts", "node"} {
		bin := name
		if name == "ffmpeg" && os.Getenv("FFMPEG_PATH") != "" {
			bin = os.Getenv("FFMPEG_PATH")
		}
		status := "found"
		if _, err := exec.LookPath(bin); err != nil {
			status = "missing"
		}
		fmt.Fprintf(&out, "\n> *%s:* %s", name, status)
	}
	st := ai.Default().Status()
	fmt.Fprintf(&out, "\n\n── *AI keys configured* ──\n> *Gemini:* %t\n> *Groq:* %t\n> *ElevenLabs:* %t", st.GeminiConfigured, st.GroqConfigured, st.ElevenLabsConfigured)
	healthCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	if health, err := ai.Default().CheckShuttumaniHealth(healthCtx); err == nil {
		fmt.Fprintf(&out, "\n\n── *Shuttumani* ──\n> *Health:* %s", health.Status)
	} else {
		out.WriteString("\n\n── *Shuttumani* ──\n> *Health:* unavailable")
	}
	return reply(ctx, command.Reply{Text: out.String()})
}
