# Wave Twin

Wave Twin finds duplicate audio files in a music folder using acoustic fingerprints (Chromaprint via fpcalc), shows you why files match, lets you compare and listen to each copy, and moves the copies you do not want to keep into a quarantine folder inside the library. Nothing is permanently deleted by the app.

## Requirements

- Python 3.11 or newer
- `fpcalc` from libchromaprint-tools
- `ffprobe` from ffmpeg

Install the audio tools:

```bash
# Debian / Ubuntu
sudo apt install libchromaprint-tools ffmpeg

# macOS
brew install chromaprint ffmpeg
```

`uv` runs Wave Twin without a separate install and can provision Python for you.

## Quick start

Start the local web interface:

```bash
uvx --from git+https://github.com/paperbenni/wavetwin.git wavetwin web
```

The shorter form also works:

```bash
uvx https://github.com/paperbenni/wavetwin.git web
```

Wave Twin binds to `127.0.0.1:8765` and prints a startup address such as:

```
http://127.0.0.1:8765/?key=<random access key>
```

Open that address in a browser. The random access key is generated on every start and is required to use the app. The key is only printed in that startup address, so keep it private. The interface works from a desktop browser or a phone that can reach the server, including through a tunnel: the first request with `?key=` sets a signed session cookie and removes the key from the address.

Startup options:

```bash
wavetwin web --host 127.0.0.1 --port 8765 --data-dir ~/.local/share/wavetwin
wavetwin web --no-auth
```

`--no-auth` disables the access key and prints a warning. Use it only on a trusted local machine or for automated testing. The default data folder is `~/.local/share/wavetwin`; it holds the library registry (`libraries.json`) and one SQLite database per library.

Wave Twin checks for `fpcalc` and `ffprobe` at startup and exits with install hints if either tool is missing.

## Using the web interface

1. **Scan a folder.** On the home page, browse folders on the host or type a path, then choose **Scan this folder**. Hidden files, hidden folders (including `.wavetwin`), symbolic links and non-audio files are skipped. A new library starts scanning in the background and shows progress.
2. **Review the overview.** The library page shows audio files, duplicate groups, reclaimable space and failed files. Duplicate cards show the recommended keeper, its format, bitrate, size and quality score. Failed files are listed in an expandable section with their error messages. Recent libraries on the home page can be opened or forgotten; forgetting removes only the registry entry and never touches files or quarantine.
3. **Compare and listen.** Open **Compare & listen** on a group to see the explanation (fingerprints more than 80% similar and durations within 3 seconds), pairwise similarity and duration differences, tags, format, codec, bitrate, sample rate, size, duration, the full quality score breakdown, and an audio player for every copy. The highest score is preselected as the recommended keeper; another copy can be chosen if every other copy directly matches it.
4. **Review removal.** Choose **Review removal of other copies** to create a review page. It lists the keeper and every file that will be moved, with paths and sizes. Type the exact phrase shown, for example `remove 2 files`, and confirm with **Move 2 files to quarantine**. A plan is valid for 15 minutes and can be used once.
5. **Bulk removal of recommended keepers.** When every copy in a group directly matches its recommended keeper, the library page offers **Review recommended removals**. All eligible groups are reviewed together with the same typed phrase and are moved in one all-or-nothing batch.
6. **Restore from Recently removed.** Batches stay listed with their files and state (**In quarantine** or **Restored**). **Restore N files** moves every file back to its original path. Restore never overwrites an existing path: any conflict aborts the whole restore before anything is moved and lists the conflicting paths.
7. **False positives.** If files are not really duplicates, choose **Mark as false positive** in the group page. Marking a group stores every pair in the group as an excluded pair; the false positives page lists those pairs and lets you detect them as duplicates again.

Wave Twin itself never permanently deletes audio files. Quarantined files live under `<library>/.wavetwin/trash/<timestamp>-<short token>/` with a `manifest.json`. To free disk space permanently, empty the quarantine folder manually after you are sure you no longer need the files.

## Why removals are safe

- **Quarantine only.** There is no permanent delete action or endpoint. Removal is a rename into the library's own quarantine folder on the same filesystem.
- **Rollback everywhere.** If any move fails (including a cross-device error) or the database cannot record the batch, every file already moved is moved back and the empty batch folder is removed. Restore uses the same rollback approach.
- **Revalidated at confirmation.** The plan token must exist, be unused and be less than 15 minutes old. The typed phrase must match exactly. No scan may be running. The current analysis must still contain that exact group with the same keeper. Every removal must still directly match the keeper and must not be a false positive. Fresh fpcalc fingerprints of the keeper and each removal must still directly match. Files must still be regular, non-symlink files under the resolved library root with unchanged size and mtime. Trash targets must not exist. Any failure moves zero files and consumes the token.
- **Group and scan rules.** Duplicate detection uses a 0.60 quick ratio prefilter, a strict 0.80 SequenceMatcher ratio threshold and a 3.0 second duration tolerance. One scan per library runs in the background; destructive actions and false-positive changes are blocked while it runs. Rescanning reprocesses files whose size or mtime changed, drops false-positive pairs involving changed tracks, and prunes vanished files.
- **Path safety.** Only paths recorded in the library database are served or moved. Every path must resolve under the resolved library root; symbolic links anywhere below the root are refused. Audio is streamed by track id through a validated route with an explicit media type and HTTP Range support.
- **Access control.** By default every page, audio request and websocket handshake requires the access key session cookie. The cookie is an HMAC-SHA256 value signed with a per-start secret and is set with `HttpOnly`, `SameSite=Lax`, `Path=/` and a 7 day lifetime. Unauthenticated page requests redirect to a self-contained `/login` form; data, audio and socket requests receive 401/403 responses. WebSocket requests with a mismatched Origin host are rejected. Only `/login`, `/healthz`, `/favicon.ico` and NiceGUI's `/_nicegui/` static assets bypass the cookie check.
- **Restore safety.** Restore preflights every target path and every quarantined file before moving anything, never overwrites, recreates missing parent folders, reinserts track rows with their original id when free, and rolls back moves if recording the restore fails.

## Legacy command line mode

The original scan and Markdown report workflow is still available:

```bash
wavetwin /path/to/music
wavetwin /path/to/music --db my_scan.db --report my_report.md
```

or through uvx:

```bash
uvx --from git+https://github.com/paperbenni/wavetwin.git wavetwin /path/to/music --db scan.db --report report.md
```

Legacy mode scans the folder, fingerprints new or changed files with two worker threads, stores results in the SQLite database (resumable across runs), analyzes duplicates and writes a Markdown report with keeper recommendations and quality scores. `wavetwin --version`, `wavetwin --help` and `python -m wavetwin` work as well.

## Development

```bash
uv sync                  # install runtime and dev dependencies
uv run pytest            # core, safety, real server, audio tool and UI flow tests
uv run ruff format .     # format
uv run ruff check .      # lint
uv run ty check          # type check
just check               # format check, lint, typecheck and tests
uv run wavetwin web --no-auth --data-dir /tmp/wavetwin-dev
```

The web UI is built with NiceGUI 4.2 using pure Python components. FastAPI, Starlette and uvicorn come with NiceGUI, and all frontend assets are bundled in the Python package. End users and developers do not need Node, Bun, Jinja or a frontend build step. The CLI uses tqdm; packaging uses hatchling.

## License

MIT
