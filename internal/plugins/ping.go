package plugins

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"time"

	"github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/config"
	"github.com/SafwanGanz/Sonicos/internal/owner"
)

// processStart is captured at package init and used as the process uptime baseline.
var processStart = time.Now()

func init() {
	command.Register(command.Command{
		Name:        "ping",
		Category:    "General",
		Description: "Show live bot status: latency, host, OS, uptime, memory, goroutines",
		Handler:     ping,
	})
}

func ping(ctx context.Context, msg command.Message, _ []string, reply command.ReplyFunc) error {
	start := time.Now()

	platform, hasVolume, ephemeral := config.Cloud()
	dbDriver := config.DBDriver()

	host := platform
	if host == "" {
		host = "local"
	}
	if ephemeral {
		host += " (ephemeral)"
	} else if hasVolume && platform != "" {
		host += " (volume)"
	}

	// End-to-end latency: WhatsApp message timestamp → now (real round trip).
	latency := time.Since(start)
	if !msg.Timestamp.IsZero() {
		if e2e := time.Since(msg.Timestamp); e2e > 0 {
			latency = e2e
		}
	}

	var m runtime.MemStats
	runtime.ReadMemStats(&m)

	var b strings.Builder
	b.WriteString("*SONICOS // LIVE STATUS*\n")
	b.WriteString(helpMenuRule + "\n\n")
	fmt.Fprintf(&b, "> *Latency:* %dms  ·  *Uptime:* %s  ·  *Mode:* %s\n", latency.Milliseconds(), formatDurationShort(time.Since(processStart)), strings.ToUpper(owner.Mode()))
	fmt.Fprintf(&b, "> *Host:* %s  ·  *OS:* %s/%s  ·  *DB:* %s\n", host, runtime.GOOS, runtime.GOARCH, dbDriver)
	fmt.Fprintf(&b, "> *Memory:* %.1f MB / %.1f MB  ·  *CPU:* %d cores  ·  *Goroutines:* %d",
		float64(m.HeapAlloc)/1e6, float64(m.Sys)/1e6, runtime.NumCPU(), runtime.NumGoroutine())

	return reply(ctx, command.Reply{Text: b.String()})
}
