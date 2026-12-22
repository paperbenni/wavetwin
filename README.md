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

Open that address in a browser. The random access key is generated on every start and is required to use the app. The key is only printed in that startup address, so keep it private. The interface works from a desktop browser or a phone that can reach the server, including through a tunnel: the first request with `?key=` sets a server-side session cookie and removes the key from the address.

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
5. **Bulk removal of recommended keepers.** When every copy in a group directly matches its recommended keeper and every file is present on disk, the library page offers **Review recommended removals**. The count and the plan use the same snapshot check; groups skipped because a file is missing or unsafe are listed with their reasons. All eligible groups are reviewed together with the same typed phrase and are moved in one all-or-nothing batch. Reloading the recommended review reuses the active plan instead of accumulating unused tokens.
6. **Restore from Recently removed.** Batches stay listed with their files and state (**In quarantine** or **Restored**). **Restore N files** moves every file back to its original path. Restore never overwrites an existing path, including when a file appears during the restore: an atomic no-replace rename fails, every already-restored file is returned to quarantine and the conflicting paths are listed.
7. **False positives.** If files are not really duplicates, choose **Mark as false positive** in the group page. Marking a group stores every pair in the group as an excluded pair; the false positives page lists those pairs and lets you detect them as duplicates again. Pair exclusions involving quarantined files are archived independently of individual batches and reactivated whenever both endpoints are live after a restore; an archived pair is dropped when an endpoint is changed, reprocessed or failed during processing, pruned, or unmarked, and old fingerprint-mode resets clear archived pairs.

Wave Twin itself never permanently deletes audio files. Quarantined files live under `<library>/.wavetwin/trash/<timestamp>-<short token>/` with a `manifest.json`. To free disk space permanently, empty the quarantine folder manually after you are sure you no longer need the files.

## Why removals are safe

- **Quarantine only.** There is no permanent delete action or endpoint. Removal is a rename into the library's own quarantine folder on the same filesystem. A durable pending manifest is written and fsynced before the first move; it is finalized after the database commit. Pending or orphaned batches are reconciled safely on service startup and before every scan without overwriting anything; a scan is aborted before discovery or pruning while any pending recovery remains unresolved, including when the database cannot be inspected.
- **Rollback everywhere.** If any move fails (including a cross-device error), the process is interrupted with KeyboardInterrupt/BaseException before a commit, or the database cannot record the batch, every file already moved is moved back without overwriting anything and the empty batch folder is removed when safe. When a database call raises after its commit already persisted, the service re-reads the recorded batch and track state, keeps committed files in place, repairs the manifest and does not roll back persisted changes. Restore uses the same rollback approach and writes a pending restore journal before moving files.
- **Revalidated at confirmation.** The plan token must exist, be unused and be less than 15 minutes old. The typed phrase must match exactly. No scan may be running. The current analysis must still contain that exact group with the same keeper. Every removal must still directly match the keeper and must not be a false positive. Fresh full-length fpcalc fingerprints of the keeper and each removal must still directly match; fresh ffprobe metadata is captured at the same validated file state for the batch entry. External tools read the validated open file descriptor through /proc/self/fd with pass_fds on Linux, with a pathname fallback on other platforms, and descriptor plus pathname identity are checked before and after each tool. Files must still be regular, non-symlink files under the verified library root with unchanged size, mtime and inode before and after external tools run and immediately before each move. Trash targets must not exist. Any failure moves zero files and consumes the token. Restored entries without a fresh fingerprint or fresh metadata are marked unprocessed so the next scan reprocesses them. Crash reconciliation rolls back pending restores only after verifying the full-length fingerprint of the target file against the recorded database entry, and orphan pending quarantine rollbacks require a valid track id, matching database path, size and mtime, and a verified full-length fingerprint of the quarantined file.
- **Group and scan rules.** Duplicate detection uses full-length fingerprints (fpcalc length 0, no 120 second cap), a 0.60 quick ratio prefilter, a strict 0.80 SequenceMatcher ratio threshold and a 3.0 second duration tolerance. The fingerprint mode is versioned in database metadata; opening an older database resets processed rows and quarantined fingerprints so old capped fingerprints are never silently reused. One scan per library runs in the background; destructive actions and false-positive changes are blocked while it runs. Rescanning reprocesses files whose size or mtime changed, drops false-positive pairs involving changed tracks, and prunes vanished files. If a scan fails, the analysis cache is refreshed and the page states that partial library data may already have changed.
- **Path safety.** Only paths recorded in the library database are served or moved. Every operation verifies that the library root is still a real, resolved directory with the same device and inode identity captured at startup, then walks folders relative to an opened root directory descriptor with O_NOFOLLOW. Symbolic links and replaced roots or parent folders are refused. Audio is streamed by track id through a validated route with an explicit media type and HTTP Range support.
- **Access control.** By default every page, audio request and websocket handshake requires a server-side session token created by the access key flow. Sessions are random, expire after 7 days, are stored only on the server and are revoked on logout. The cookie is set with `HttpOnly`, `SameSite=Lax`, `Path=/` and a 7 day lifetime, plus `Secure` when the request arrived over HTTPS or with `X-Forwarded-Proto: https` (that header is trusted only for the cookie flag, never for authentication). Unauthenticated page requests redirect to a self-contained `/login` form; data, audio and socket requests receive 401/403 responses. WebSocket requests with a mismatched Origin host are rejected. `/logout` is reachable without a session so it clears stale cookies without creating a login redirect loop. Success notices for removals are verified against the actual quarantine batch, and other notices use server-side opaque tokens instead of trusting query text or counts. Only `/login`, `/logout`, `/healthz`, `/favicon.ico` and NiceGUI's `/_nicegui/` static assets bypass the cookie check.
- **Restore safety.** Restore preflights every target path and every quarantined file before moving anything, never overwrites, uses an atomic no-replace rename, recreates missing parent folders, reinserts track rows with their original id when free, reactivates archived false-positive pairs whose endpoints still exist, and rolls back moves if recording the restore fails. Startup and pre-scan reconciliation use database batch state and entries as the authority for recorded batches, repair mismatched manifests with warnings, never move files based on forged, mismatched or extra manifest entries, verify fingerprints before any rollback move, and only roll orphan pending quarantine moves back from quarantine. Recovery warnings are shown in the library view.
- **Responsive interface.** Blocking database, fingerprint, folder browsing, planning, confirmation and restore work runs in worker threads through NiceGUI's thread pool so the event loop, websocket and `/healthz` stay responsive. Scan progress is updated in place and polling stops when a scan finishes; action buttons are disabled while work is in flight and duplicate clicks are ignored.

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
