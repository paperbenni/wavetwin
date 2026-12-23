# Wave Twin

Wave Twin finds duplicate music by sound on your computer. Add a music folder as a library, listen to matching copies side by side, choose the copy to keep, and move the extras into a quarantine folder you can restore from. Wave Twin never permanently deletes audio files.

## Requirements

- Go 1.27 or newer to build from source.
- Bun 1.5 or newer to build the React frontend.
- `fpcalc` from Chromaprint (`libchromaprint-tools`) and `ffprobe` from FFmpeg to read audio and compute fingerprints:
  - Debian/Ubuntu: `sudo apt install libchromaprint-tools ffmpeg`
  - macOS: `brew install chromaprint ffmpeg`

The web server and the `scan` command check for both tools and exit with install instructions when one is missing.

## Build and install

```sh
bun install
bun run build
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o wavetwin .
```

Or use `just build`, which builds the frontend and binary together. The binary is pure Go (`modernc.org/sqlite`, no C compiler needed). It needs `public/build` from the frontend build and a writable `storage` directory when deployed outside this checkout.

## Run the web app

```sh
./wavetwin web
```

Defaults:

- Address: `127.0.0.1`, port `8765`.
- Data folder: `$WAVETWIN_DATA_DIR`, or `$XDG_DATA_HOME/wavetwin`, or `~/.local/share/wavetwin`.

Options and environment equivalents:

| Flag | Environment | Purpose |
| --- | --- | --- |
| `--host ADDR` | `SERVER_HOST` | Listen address |
| `--port N` | `SERVER_PORT` | Listen port; `0` picks a free port |
| `--data-dir PATH` | `WAVETWIN_DATA_DIR` | Library registry and per-library SQLite databases |
| `--no-auth` | `WAVETWIN_NO_AUTH` | Disable the access key gate for local use |

On start, `wavetwin web` creates the data folder if needed, runs pending framework migrations, verifies the audio tools, and prints a URL containing the random access key for this run:

```
Wave Twin is ready.
Open http://127.0.0.1:8765/?key=<random key>
Keep this access key private. Anyone with it can open and change libraries while this server runs.
Data folder: /home/you/.local/share/wavetwin
```

The key is printed only in that startup line and is never written to logs, session storage or the data folder. Opening the key URL handles the key before the framework session starts, sets the session cookie and redirects to a clean URL without the key. It unlocks the browser for 7 days with an HttpOnly, SameSite=Lax session cookie that gains the Secure attribute on direct HTTPS or when HTTPS is forwarded by a trusted proxy listed in `TRUSTED_PROXIES`. Forwarded headers from direct peers are ignored by default. Sessions can be locked with Logout and are stored in memory, so restarting the server requires entering the new key. With `--no-auth`, the server prints a warning instead of a key.

The app runs on a fresh data folder and a fresh checkout without a separate migrate step. A missing `APP_KEY` gets an ephemeral per-process key; set `APP_KEY` in `.env` if you want stable encrypted cookies across restarts. Copy `.env.example` to `.env` to configure optional settings. The example and built-in defaults use `APP_ENV=production` and `APP_DEBUG=false` so server errors do not expose stack traces, source paths or query strings. Enable `APP_DEBUG=true` only for local server or frontend debugging.

## CLI scan

```sh
./wavetwin scan /path/to/music
./wavetwin scan /path/to/music --report duplicates.md
```

`scan` registers the folder, runs the same core scan synchronously, prints progress and a summary of duplicate groups, and optionally writes a Markdown report with quality scores, bitrates, sample rates, sizes, durations and paths. It exits nonzero when the folder is invalid, tools are missing, or writing the report fails. Built-in framework commands such as `list`, `help`, `migrate` and `migrate:status` remain available; `wavetwin web` and `wavetwin scan` are the Wave Twin commands.

## How it works

- **Home**: see your libraries and choose Add library to pick a folder on the computer and start scanning it. Hidden folders and symbolic links are skipped.
- **Library overview**: see audio file count, duplicate group count, reclaimable space, scan progress, unreadable files, folder warnings and recovery warnings. Scans run in the background and the page polls progress.
- **Group**: compare all copies in one aligned table with metadata, quality scores and explicit pairwise similarity, listen with one shared player and Range streaming that keeps the position when you switch copies, choose any copy as keeper, then review removal or mark the whole group as a false positive. A keeper is only valid when every other copy directly matches it.
- **Review removal**: every plan is single use, expires after 15 minutes and shows the exact files, destination trash root and typed confirmation phrase. A rejected confirmation returns HTTP 422 and consumes the token; no files move on any rejection.
- **Recently removed**: quarantine batches stay in `<library root>/.wavetwin/trash/<batch>`. Restore is all or nothing and never overwrites an existing file; conflicts list the target paths and leave every file in place.
- **False positives**: excluded pairs are skipped in future analyses. Enabling a pair checks it as a duplicate again.

## Safety guarantees

- Unauthenticated pages, error pages and unknown routes never receive library metadata or open libraries. Public routes are an explicit allowlist and protected API routes share the same gate.
- Full length Chromaprint fingerprints (`fpcalc -length 0 -raw -json`) and FFmpeg metadata (`ffprobe`) run on validated open file descriptors where the platform supports it.
- Similarity uses a SequenceMatcher-compatible algorithm (including autojunk behavior), with a 0.60 quick ratio prefilter, strict more-than-0.80 ratio and 3.0 second duration tolerance.
- Library roots are identity checked (device and inode), walked through directory descriptors without following symlinks, and only regular files inside the root are read.
- Removal plans snapshot keeper and removal files, revalidate the exact current group, direct matches, false positive state, fresh fingerprints, file size, mtime, identity, path safety and trash destination before moving anything. Any confirm attempt consumes the token.
- Quarantine uses atomic no-replace directory moves into a pending manifest that is fsynced before moving, rolls back on error, and reconciles interrupted batches on startup and scans. Forged or unrelated paths are never moved.
- Restore is all or nothing with no overwrite, preserves false-positive archive rules, and rolls back on failure.
- File contents are only served from tracks recorded in the library database and verified beneath the library root. Audio responses set explicit MIME types, `Cache-Control: no-store` and `X-Content-Type-Options: nosniff`, and support HTTP Range and HEAD requests.

## Stack and layout

- Laravel for Go (`go.laravel.com`) with routes, middleware, sessions, CSRF, validation, Inertia responses, flash data, console commands and feature test helpers.
- Inertia React v3, React 19, Tailwind CSS v4, shadcn components with UI SDK primitives and Vite Plus for the single page frontend.
- SQLite per library through pure-Go `modernc.org/sqlite`, plus a JSON registry in the data folder.

Key packages:

- `audio/`: Chromaprint and ffprobe runners, metadata parsing and open-descriptor tool invocation.
- `similarity/`: `SequenceMatcher` parity implementation and direct match rules.
- `library/`: per-library SQLite store, scanner, analysis, removal plans, quarantine, restore and reconciliation.
- `access/`: constant-time key compare, server-side sessions, cookie helpers and safe redirect checks.
- `services/`: shared app services, library manager lifecycle, access key generation and summaries.
- `handlers/web/`: Inertia page, action, auth and audio handlers.
- `commands/`: `web` and `scan` console commands.
- `tests/feature/`: authentication, pages, plans, restore, audio streaming and CLI feature tests.

Runtime files:

- Data folder: `libraries.json` plus `libraries/<library id>.db`.
- Quarantine: `<library root>/.wavetwin/trash/<batch id>/`.
- Framework SQLite (sessions, cache, jobs): `storage/database.sqlite` relative to the base path.

## Development and tests

```sh
bun install              # install frontend packages
bun run check            # typecheck, lint and format check
bun run types:check      # TypeScript only
bun run build            # build public/build assets
go test ./...            # core and feature tests
go vet ./...             # Go static checks
just check               # go vet, gofmt check, bun check, go test
just build               # frontend build and stripped static binary
go run . web --data-dir /tmp/wavetwin-dev --port 8765
```

`bun run dev` starts the Go server and Vite dev server together for frontend work. The feature tests use temporary data folders and temporary audio fixtures; they never touch the demo data or a real library.

## Deployment

Ship the `wavetwin` binary, `public/` (including `public/build/`), and a writable `storage/` directory. Set `WAVETWIN_DATA_DIR` (or pass `--data-dir`) to the desired library data location, and optionally provide `.env` for `APP_KEY`, `APP_URL` and logging settings. The server listens on `127.0.0.1:8765` by default; use a reverse proxy or tunnel for remote access and keep the access key private.

Set `APP_URL` to the public URL when using a tunnel or reverse proxy so host checks accept its Host header. Host checks always accept the `APP_URL` host and its subdomains; list any additional hosts in `TRUSTED_HOSTS` (comma-separated host names or `*.example.com` patterns), which adds to the `APP_URL` host rather than replacing it. When TLS terminates at a proxy, list the proxy address or CIDR range in `TRUSTED_PROXIES` so its `X-Forwarded-Proto: https` header is trusted and session cookies get the Secure attribute. Do not use `*` for `TRUSTED_PROXIES`; wildcard proxy trust is rejected.

## License

Wave Twin is open-source software licensed under the GNU General Public License v2.0. See `LICENSE`.
