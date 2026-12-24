# Sonicos

A WhatsApp bot written in Go using [Hypermeow](https://github.com/polymorfa/hypermeow). It links to a real WhatsApp account, processes messages through a durable database-backed queue, and includes an embedded web dashboard for onboarding and management.

This is the complete practical guide: requirements, configuration, local setup, Supabase database setup, Railway/Heroku deployment, backups, tuning, monitoring, troubleshooting, and security.

---

## Requirements

- **Go 1.26+** for local builds.
- **Docker** (optional) for container builds.
- **ffmpeg** and **ffprobe** on `PATH` (or set `FFMPEG_PATH`) for sticker/audio/video conversion.
- **yt-dlp** (`yt-dlp[default,curl-cffi]`) and **Node.js** (or Deno) on `PATH` for local fallback downloads and `!dl`, `!mp4`, and `!mp3` across supported sites.
- **gallery-dl** on `PATH` (`uv tool install gallery-dl` or `pip install gallery-dl`) for Instagram galleries and stories when using local fallback handling.
- A **WhatsApp account** — you link it after the bot starts (QR or phone-number pairing).
- A **PostgreSQL database** (Supabase) for cloud hosting, or nothing extra for local SQLite.

---

## Configuration

Configuration is entirely environment-based. `.env.example` contains the full annotated list.

| Variable | Default | Purpose |
|---|---|---|
| `DATABASE_DRIVER` | `sqlite3` | `sqlite3` or `pgx` (PostgreSQL). Auto-detected from `DATABASE_URL`. |
| `DATABASE_URL` | Required locally, SQLite in Docker | SQLite path or `postgresql://...` connection string. |
| `AUDD_API_TOKEN` | _(empty)_ | Optional token for music recognition via [AudD](https://docs.audd.io/). |
| `BOT_PREFIX` | `!` | Command prefix. |
| `DASHBOARD_PASSWORD` | _(empty)_ | Enables the web dashboard when set. Empty = terminal-only QR pairing. |
| `PORT` | `8080` | HTTP port. Provided automatically by Railway/Heroku — do not set it there. |
| `WORKERS` | `8` | Concurrent message workers (1–256). |
| `QUEUE_SIZE` | `512` | In-memory queue buffer (must be ≥ `WORKERS`). |
| `COMMAND_TIMEOUT` | `300s` | Per-command timeout (e.g. `120s`, `300s`). |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error`. |
| `FFMPEG_PATH` | `ffmpeg` | Path to the ffmpeg binary. |
| `BOT_OWNER` | _(empty)_ | Owner phone number. |
| `BOT_OWNER_JIDS` | _(empty)_ | Comma-separated owner numbers/JIDs (merged with `BOT_OWNER`). |
| `BOT_MODE` | `public` | Access mode: `public` (everyone) or `private` (bot account, owners & sudo only). |
| `BOT_SUDO` / `SUDO_NUMBERS` | _(empty)_ | Comma-separated sudo phone numbers/JIDs allowed in `private` mode. |
| `AUTO_APPROVE_REQUESTS` | `false` | Auto-approve group join requests (`true`/`1`/`yes`). |
| `BLOCKED_NUMBERS` | _(empty)_ | Comma-separated numbers to auto-reject. |
| `CORS_ALLOWED_ORIGINS` | _(empty)_ | Extra allowed CORS origins (same-origin always allowed). |
| `COOKIES_FILE` | _(empty; Docker image uses `/run/secrets/media-cookies.txt`)_ | Path to a Netscape-format cookies file for login-gated Instagram or YouTube posts. |
| `COOKIES_B64` | _(empty)_ | Base64-encoded Netscape `cookies.txt`; use as a runtime environment variable on Railway, Heroku, or a VM. |
| `MEDIA_PROXY` | _(empty)_ | Optional HTTP/SOCKS5 proxy URL used only for local media downloads (`yt-dlp`/`gallery-dl`). |
| `TIKTOK_PROXY` | _(empty)_ | Optional proxy override for TikTok URLs when blocked locally by your ISP. |
| `WHATSAPP_MEDIA_SOCKS5_PROXY` | _(empty)_ | Optional SOCKS5 proxy for WhatsApp voice-call media; the proxy must support UDP ASSOCIATE. |
| `SOCIAL_DL_API_URL` | _(empty)_ | Optional public URL for the standalone `social-dl` service; routes YouTube and Instagram media downloads through it when set. |
| `SOCIAL_DL_API_KEY` | _(empty)_ | Bearer key shared by the bot and standalone `social-dl` service. |

> **Never commit `.env`.** It is gitignored because it holds your database URL and dashboard password. On Railway/Heroku, set these as environment variables in the host dashboard.

---

## Run locally (SQLite)

```sh
cp .env.example .env
# For local SQLite, replace the example PostgreSQL settings in .env with
# DATABASE_DRIVER=sqlite3
# DATABASE_URL='file:./data/sonicos.db?_foreign_keys=on&_journal_mode=WAL&_busy_timeout=5000'
mkdir -p data
set -a && . ./.env && set +a
go run ./cmd/sonicos
```

On first start, scan the QR code from **WhatsApp → Linked devices**. The session is stored in `data/sonicos.db` — keep it private, it contains linked-device credentials.

### Media Downloader Setup (Local)

- `!dl <url>` supports videos, music, image posts, carousels, and stories (with a one-shot WhatsApp Poll picker for locally handled multi-quality videos or multi-slide posts). `!mp4 <url>`, `!mp3 <url>`, `!ig <url>`, and `!story <username_or_url>` work as direct shortcuts. When `SOCIAL_DL_API_URL` is configured, YouTube and Instagram media URL downloads are handled by the standalone service.
- **Instagram Stories & login-walled posts:** Export cookies from a secondary Instagram browser session to `cookies.txt` and set `COOKIES_FILE=./cookies.txt` in `.env` (or `COOKIES_B64` on Railway/Heroku).
- **YouTube on datacenter VMs:** YouTube downloads are routed through `social-dl` when configured. Its image includes the bgutil PO-token provider, but tokens do not guarantee access when YouTube flags the service's outbound IP. The standalone service currently has no cookie input; restricted videos may fail. For local bot fallback downloads, a Netscape-format YouTube cookies file can be provided at runtime. Do not copy cookies into either Docker build or commit them.
- **ISP-blocked sites (e.g. TikTok):** Either run a system VPN or set `TIKTOK_PROXY=socks5h://127.0.0.1:1080` (or `MEDIA_PROXY=...`) in `.env` to route only media downloads through a local proxy without affecting WhatsApp. (`socks5://` is automatically upgraded to `socks5h://` so DNS resolves remotely through the proxy.)

### Standalone social-dl service

The `social-dl` API lives in its own repository and deploys as a separate Railway service. Create the service from that repository and leave its Root Directory at the repository root. Configure `SOCIAL_DL_API_KEY` in the service, deploy it, then set the service's public URL as `SOCIAL_DL_API_URL` and the same key as `SOCIAL_DL_API_KEY` in the Sonicos service. The bot routes YouTube and Instagram URL downloads through this API when configured; if the URL is empty, it uses its local handlers.

Build a binary:

```sh
go vet ./...
go build -o bin/sonicos ./cmd/sonicos
```

---

## Create the Supabase database

1. Create a free project at [supabase.com](https://supabase.com).
2. In the project, click **Connect** and copy a connection string:
   - **Session pooler** (port `5432`) — recommended for a long-running bot.
   - **Transaction pooler** (port `6543`) — also works.
   - **Direct** connection (`db.<ref>.supabase.co:5432`) — also works.
3. The URL looks like:
   ```
   postgresql://postgres.<ref>:<password>@<host>:5432/postgres
   ```
4. Sonicos auto-detects PostgreSQL from the URL and applies the required SSL and pooler settings. No volume is required.

No tables are created manually — the bot creates its schema on startup.

---

## Deploy to Railway

1. Push this repo to GitHub and create a new Railway project from it. Railway builds the root `Dockerfile` (see `railway.toml`).
2. In **Variables**, add:
   - `DATABASE_URL` = your persistent PostgreSQL connection string (Railway Postgres or Supabase)
   - `DASHBOARD_PASSWORD` = a strong password
   - `BOT_OWNER` = your phone number (optional)
   - `BOT_PREFIX` = `!` (optional)
   - **Do not** set `PORT` — Railway provides it.
3. Deploy. Open the generated public URL, sign in with `DASHBOARD_PASSWORD`, and link WhatsApp via QR or phone-number pairing.

Railway checks `/ready` before routing traffic. The database must respond, but WhatsApp pairing can happen after deployment. Run one replica per WhatsApp account and use a separate database for each installation. Keep the same database across redeployments. A fresh database requires fresh pairing.

If you choose Docker's SQLite default instead of PostgreSQL, attach a persistent volume at `/app/data` **before pairing**. The dashboard and startup logs warn when the SQLite path is outside the configured Railway mount. Changing storage backends does not copy your existing data.

### New commands

Examples use the default prefix. No new API keys are required to start Sonicos.

| Command | Behavior |
|---|---|
| `!doctor` | Owner-only storage read, tool discovery and AI key configuration check. This does not validate credentials with providers. |
| `!auto when rules \| Be kind` | Group admins can create a keyword reply. Use `!auto replies` and `!auto remove reply <id>` to manage it. |
| `!auto every 7d Weekly check-in` | Start a recurring announcement. Use `!auto schedules` and `!auto remove schedule <id>`. These share existing FAQ and reminder storage. |
| `!catchup on` | Admins can announce and start a temporary group summary session. Configure Gemini or Groq first. |
| `!catchup 8h` | Members can request a public AI summary for a window up to 24 hours. Use `!catchup status` or have an admin run `!catchup off` to clear it. |
| `!short` and `!tasks` | Reply to a voice note to get a summary or action items. Audio goes to Groq for transcription and the transcript goes to the configured AI service. |
| `!shazam` | Reply to ordinary audio or video up to 24 MiB. FFmpeg extracts up to 12 seconds of audio for AudD. Requires `AUDD_API_TOKEN`. |

Catch-up is off by default. Obtain group agreement before enabling it. Each session keeps the latest 200 eligible group texts in memory, with up to 400 bytes per text. It excludes commands, view-once messages and media. A summary request sends selected excerpts to an external AI provider. The session ends on restart, after 24 hours or when turned off. This is independent of queue storage. Provider charges and data policies may apply.

### Queue upgrades and retention

Startup creates the cleanup index automatically. Completed and permanently failed jobs clear their payloads. Retryable jobs keep them for recovery. A background task scrubs old terminal payloads and deletes terminal rows older than 24 hours in batches at startup and every minute. Back up existing installations before upgrading if historical queue data matters. This cleanup does not remove WhatsApp credentials, settings, backups or separate feature caches.

The recovery timeout follows `COMMAND_TIMEOUT` plus one minute. Live work runs in arrival order within a chat. Recovery can retry interrupted work, so an external side effect just before a crash may still be repeated. During shutdown live handlers get five seconds to finish before cancellation.


---

## Deploy to Heroku

1. Create a new Heroku app and deploy this repo (the `Dockerfile` is used via `heroku.yml`).
2. In **Settings → Config Vars**, add:
   - `DATABASE_URL` = your Supabase connection string
   - `DASHBOARD_PASSWORD` = a strong password
   - `BOT_OWNER` = your phone number (optional)
   - **Do not** set `PORT` — Heroku provides it.
3. Open the app URL, sign in with `DASHBOARD_PASSWORD`, and link WhatsApp.

---

## Deploy on an Azure VM (Docker)

The root `Dockerfile` is shared with Railway and provides local media fallback tools. YouTube PO-token support is installed in the separate `social-dl` repository's image. The Azure-only `compose.yaml` builds the bot Dockerfile and mounts the host cookies file read-only. Railway continues to build the bot Dockerfile directly and is unaffected by Compose.

On the VM, make sure the repo has a `.env` with your external `DATABASE_URL` and other runtime settings, and that your Netscape-format cookie file is at `/etc/sonicos/media-cookies.txt` with restricted permissions. Then run Compose from the repo directory:

```sh
docker compose up -d --build
docker compose exec sonicos sh -lc 'test -s "$COOKIES_FILE" && echo "cookies mounted"'
```

Compose passes `.env` into the container and sets `COOKIES_FILE` to `/run/secrets/media-cookies.txt`; it also keeps SQLite data in a named volume if you later use SQLite. If an old container already uses the name `sonicos`, stop and rename it before starting this Compose project; keep it until you verify the new container. Do not remove or replace any existing external database or session data.

Treat cookies as account credentials, use a dedicated account, and never put them in the image or source control. PO tokens and cookies may still not work if YouTube blocks the VM's network/IP.

---

## Web dashboard

The embedded console is served at `/` on `$PORT`.

- **With `DASHBOARD_PASSWORD` set** — the dashboard is enabled. Open the app URL, sign in, and link WhatsApp by QR or phone number.
- **With `DASHBOARD_PASSWORD` empty** — the dashboard is disabled; pairing uses the terminal QR in the logs. `/health` still returns `200` so host health checks pass.

The overview shows incoming messages by hour, active groups, active dashboard rules, connection time, recent activity and service health. The chart reads queue timestamps and excludes outgoing messages. Its 6, 12 and 24 hour views include the current partial hour. The console assets and pairing QR image are served locally.

### Sonicos themes

Use the theme switch in the dashboard header to choose dark or light on this browser. The dashboard uses the website’s dark, light and orange brand palettes and serves Geist and Geist Mono locally.

Each WhatsApp group keeps its own card theme. A group admin can use `!welcome theme dark` or `!welcome theme light`. The same choice applies to `!help`, `!top`, `!profile`, `!palette` and the border of `!collage`. Photo edits and exports do not add a Sonicos watermark.

### Try the dashboard offline

Open `cmd/static/index.html` in a browser with `?mock=1` appended to the file URL. Demo mode uses generated groups and messages, with changes kept in this tab until reload. It never sends WhatsApp messages. Regular expression tests require the Go backend.

### Media studio

Open **Media studio** to adjust brightness, contrast, saturation and blur, rotate, crop a square or add a watermark. The browser reads JPEG, PNG and WebP files up to 20 MiB and exports PNGs up to 2400 pixels on the long edge. Files stay in the browser. Export before leaving the page.

In WhatsApp, send `!studio` for the menu. Reply to a regular photo with `!studio` to choose Enhance, Before and after, Grayscale, Pixelate or Colour palette in a poll. The requester can pick one edit within ten minutes. Pending photo polls expire on restart. Reply to ordinary media using your configured prefix. View-once media is excluded. Audio and video processing uses local FFmpeg and FFprobe.

- **Photos** — Try `!meme Before | After`, `!watermark Your name`, `!palette`, `!blur`, `!pixelate`, `!enhance`, `!upscale` or `!grayscale`. Reply to a photo with `!enhance compare` for an album containing the original and enhanced versions. Downloads and media edits update a single WhatsApp progress message as they run. Reply to two photos with `!collage` within ten minutes. The first photo is staged for your account in that chat. Use `!collage clear` to discard it.
- **Clips** — Try `!speed 1.5` (0.5–2×), `!slowmo`, `!mutevideo` or `!thumbnail 3` for a frame at three seconds. Trim to 15 seconds or less before using `!reverse`, which buffers frames in memory.
- **Sound** — Try `!denoise`, `!normalize`, `!reverb`, `!8d` or `!ringtone` for a clip of up to 30 seconds.

### Community games and XP

Send `!wrapped` in a participating group for a shareable JPEG with the full week-to-date standings in its WhatsApp caption. Use `!wrapped image` for the card with a short caption, or `!wrapped html` to export an interactive copy. The recap follows the group’s card theme and lists up to five leaders by XP and by wins across all five quiz modes. Weeks start Monday at 00:00 UTC. Existing groups keep their weekly XP. Weekly win counts begin when this update is installed.

Community is off by default. A group admin can send `!community on` to start scoring in that group. The bot records member IDs, display names, scores, wins and timing information for streaks and cooldowns. The existing `!top` activity ranking is separate.

- Earn 1 XP for a regular text message at most once per minute. Each 100 XP adds a level. Streak days use UTC.
- Start one 90-second round per group with `!quiz`, `!mathquiz`, `!flag`, `!scramble` or `!emojiquiz`. Swipe to reply directly to the question with your guess, or type `!answer <guess>`. The first correct answer earns 10 XP. Admins can end a round with `!community stop`.
- Use `!profile` for your card and badges. View the top ten in **Community** or send `!rank weekly` or `!rank all`. Weeks start Monday at 00:00 UTC.
- Admins can pause games and scoring with `!community off`. Scores are preserved. Use `!profile forget` even while paused to delete your own score for that group. Future activity can earn points again when scoring is enabled.

### Build an automation

1. Open **Automations → New automation**. Name the rule and choose a group.
2. Choose a case-insensitive substring or exact match, a Go regular expression, or a recurring schedule. Optionally require a mention of the bot or a reply to a message. Set a per-rule cooldown from 5 seconds to 24 hours.
3. Write the response. Use `{{sender}}` to insert a sender’s display name in message replies. Scheduled announcements use plain text and repeat at fixed intervals of 10 minutes to 365 days. The first run uses the browser’s local time.
4. Use **Run test** with a sample message before saving. This checks the pattern and condition without sending, advancing a schedule, or consuming the cooldown. Turn off **Enabled** to save a paused rule.

The authenticated dashboard stores rules in `sonicos_rules`, created automatically at startup. The first eligible matching dashboard rule replies. Existing FAQ and reminder rules remain separate and may also respond. Disabling `auto` for a group suspends dashboard rule execution. Runs count claimed attempts, not delivery receipts. Missed schedule intervals collapse to one occurrence after reconnecting. Failed sends are not retried automatically.

---

## Backups and the WhatsApp session

Your linked WhatsApp session lives in the database (a `whatsmeow_*` table in Postgres, or `data/sonicos.db` for SQLite). This is the most important thing to protect.

- **With Supabase** — the session persists across restarts and redeploys automatically. Use Supabase's built-in backups/PITR for extra safety.
- **With SQLite** — back up `data/sonicos.db` regularly. Because it is a single file, stop the bot (or copy the `-wal`/`-shm` files too) before copying to avoid a partial snapshot.
- If the session is lost, you simply re-link by scanning a new QR code; no data is migrated automatically.

---

## Performance and tuning

- **Workers / queue** — increase `WORKERS` (and keep `QUEUE_SIZE` ≥ `WORKERS`) on CPU-heavy hosts with many groups; lower them on small instances to save memory.
- **Command timeout** — raise `COMMAND_TIMEOUT` (e.g. `90s`–`180s`) if large stickers/videos or TTS jobs time out on slow CPUs.
- **ffmpeg** — media conversion is CPU-bound; a host with more cores handles sticker/TTS/download load better.
- **Postgres pooler** — prefer the Session pooler (`5432`) for a persistent bot; the Transaction pooler (`6543`) works but is tuned for short queries.
- **Logging** — console logs are concise, human-readable lines. Message logs include sender/recipient JIDs and a text preview capped at 120 characters; restrict access to logs because previews can contain private content. Use `LOG_LEVEL=warn` in production to reduce noise, `debug` when diagnosing.

---

## Updating and redeploying

- **Railway** — push to the connected GitHub branch; Railway rebuilds and redeploys. Database-backed state is preserved.
- **Heroku** — push to the `main` branch (or trigger a redeploy); state in Supabase is preserved.
- **Local** — `git pull`, then `go run ./cmd/sonicos` (or rebuild the binary).
- After changing environment variables, redeploy/restart so the new values take effect.

---

## Contributors

[![Sonicos contributors](https://contrib.rocks/image?repo=SafwanGanz/Sonicos)](https://github.com/SafwanGanz/Sonicos/graphs/contributors)

---

## Monitoring and health

- Use `GET /health` for HTTP liveness and `GET /ready` for database readiness. Railway uses `/ready`. Neither endpoint requires a paired WhatsApp account.
- Watch the console logs for `WhatsApp connected`, pairing QR output, message direction (`from`/`to`), call events, and error reasons.
- The dashboard's overview shows connection status, uptime, and recent activity.

---

## Troubleshooting

- **`ERROR: type "blob" does not exist (SQLSTATE 42704)` on startup** — the queue table used a SQLite-only `BLOB` column. This is fixed: the column is `bytea` on PostgreSQL and `blob` on SQLite. Run a build that includes the fix.
- **502 / web console not reachable** — the console requires `DASHBOARD_PASSWORD`. Set it in the host's variables and redeploy. `/health` stays `200`.
- **Dashboard shows "disabled"** — `DASHBOARD_PASSWORD` is empty. Set it and restart.
- **WhatsApp disconnects after every redeploy** — the session is stored in the database. With SQLite on an ephemeral container it is lost on redeploy; use Supabase `DATABASE_URL` (or a volume) to persist it.
- **Sticker/TTS/download commands fail** — ensure `ffmpeg`/`ffprobe` are installed (they are in the Docker image) and `FFMPEG_PATH` is correct.
- **Slow or timing-out commands** — increase `COMMAND_TIMEOUT` and `WORKERS` as above.

---

## Security

- Do not commit `.env`, `data/`, or any `*.db` file — they are gitignored.
- Keep `DASHBOARD_PASSWORD` and the database URL only in your host's environment variables.
- The WhatsApp session grants access to your linked account; treat it as a secret.
- Dashboard sessions use opaque server-side tokens in `HttpOnly`, `SameSite=Lax` cookies (`Secure` over HTTPS). Login is rate-limited per IP, and administrative actions emit audit logs.
- Same-origin CORS is enforced by default; extend with `CORS_ALLOWED_ORIGINS` only if hosting the UI separately.

---

## License

See [LICENSE](LICENSE).
