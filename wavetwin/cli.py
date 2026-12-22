"""Command line entry point: web interface and legacy scan/report mode."""

from __future__ import annotations

import argparse
import secrets
import socket
import sys
from collections.abc import Sequence
from pathlib import Path

from tqdm import tqdm

from wavetwin import __version__
from wavetwin.audio import (
    fingerprint_file,
    install_hint_text,
    missing_audio_tools,
    probe_file,
)
from wavetwin.database import Database
from wavetwin.domain import (
    AUDIO_EXTENSIONS,
    MAX_WORKERS,
    SIMILARITY_QUICK_THRESHOLD,
    SIMILARITY_THRESHOLD,
    InvalidLibraryRoot,
    WaveTwinError,
)
from wavetwin.formatting import format_size
from wavetwin.library import LibraryManager
from wavetwin.paths import resolve_library_root
from wavetwin.report import generate_report
from wavetwin.scanner import (
    ScanProgress,
    analyze_database,
    discover_audio_files,
    process_track,
    run_scan,
)

# Re-export commonly used helpers for backwards compatibility with the prototype.
__all__ = [
    "AUDIO_EXTENSIONS",
    "MAX_WORKERS",
    "SIMILARITY_QUICK_THRESHOLD",
    "SIMILARITY_THRESHOLD",
    "analyze_database",
    "discover_audio_files",
    "fingerprint_file",
    "main",
    "missing_audio_tools",
    "probe_file",
    "process_track",
    "run_scan",
]


class _CliProgress:
    """Print scan phases and drive a tqdm bar for fingerprinting."""

    def __init__(self) -> None:
        self._bar: tqdm | None = None
        self._phase: str | None = None
        self._completed = 0
        self._closed = False

    def _close_bar(self) -> None:
        if self._bar is not None:
            self._bar.close()
            self._bar = None

    def __call__(self, progress: ScanProgress) -> None:
        if progress.phase != self._phase:
            self._close_bar()
            self._phase = progress.phase
            self._completed = 0
            if progress.phase == "discovering":
                print("Scanning folder for audio files...", flush=True)
            elif progress.phase == "fingerprinting":
                if progress.total > 0:
                    self._bar = tqdm(
                        total=progress.total,
                        desc="Fingerprinting",
                        unit="file",
                    )
                else:
                    print("No new audio files to fingerprint.", flush=True)
            elif progress.phase == "analyzing":
                print("Analyzing duplicates...", flush=True)
        if progress.phase == "fingerprinting" and self._bar is not None:
            delta = progress.completed - self._completed
            if delta > 0:
                self._bar.update(delta)
            self._completed = progress.completed
            if progress.completed >= progress.total:
                self._close_bar()

    def close(self) -> None:
        if not self._closed:
            self._close_bar()
            self._closed = True


def _legacy_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        prog="wavetwin",
        description=(
            "Find duplicate audio files with acoustic fingerprints, or start the "
            "local Wave Twin web interface."
        ),
        epilog=(
            "Examples:\n"
            "  wavetwin /path/to/music\n"
            "  wavetwin /path/to/music --db scan.db --report duplicates.md\n"
            "  wavetwin web\n"
            "  wavetwin web --host 127.0.0.1 --port 8765 --data-dir ~/.local/share/wavetwin\n"
            "  wavetwin web --no-auth"
        ),
        formatter_class=argparse.RawDescriptionHelpFormatter,
    )
    parser.add_argument(
        "--version",
        action="version",
        version=f"%(prog)s {__version__}",
    )
    parser.add_argument(
        "directory",
        nargs="?",
        default=".",
        help="folder to scan in legacy mode (default: current folder)",
    )
    parser.add_argument(
        "--db",
        default="music_scan.db",
        help="SQLite database file for legacy mode (default: music_scan.db)",
    )
    parser.add_argument(
        "--report",
        default="duplicates_report.md",
        help="Markdown report file for legacy mode (default: duplicates_report.md)",
    )
    return parser


def _web_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        prog="wavetwin web",
        description="Start the local Wave Twin web interface.",
    )
    parser.add_argument(
        "--version",
        action="version",
        version=f"%(prog)s {__version__}",
    )
    parser.add_argument("--host", default="127.0.0.1", help="address to bind (default: 127.0.0.1)")
    parser.add_argument("--port", type=int, default=8765, help="port to listen on (default: 8765)")
    parser.add_argument(
        "--data-dir",
        default=None,
        help="folder for the library registry and databases (default: ~/.local/share/wavetwin)",
    )
    parser.add_argument(
        "--no-auth",
        action="store_true",
        help="disable access-key authentication (only for trusted local machines)",
    )
    return parser


def _print_missing_tools() -> None:
    missing = missing_audio_tools()
    print(
        f"Error: Required audio tools are missing: {', '.join(missing) or 'fpcalc, ffprobe'}.",
        file=sys.stderr,
    )
    print(install_hint_text(), file=sys.stderr)


def _run_legacy(argv: Sequence[str]) -> int:
    args = _legacy_parser().parse_args(list(argv))
    if missing_audio_tools():
        _print_missing_tools()
        return 1
    try:
        root = resolve_library_root(args.directory)
    except InvalidLibraryRoot as exc:
        print(f"Error: {exc}", file=sys.stderr)
        return 1
    db_path = Path(args.db).expanduser().resolve()
    report_path = Path(args.report).expanduser()
    print(f"Library folder: {root}")
    print(f"Database file:  {db_path}")
    print(f"Report file:    {report_path.resolve()}")
    try:
        database = Database(db_path)
        database.initialize()
        progress = _CliProgress()
        try:
            outcome = run_scan(database, root, progress)
        finally:
            progress.close()
        generate_report(outcome.analysis, report_path, root)
    except KeyboardInterrupt:
        print(
            "\nInterrupted. Progress is saved in the database. "
            "Run the same command again to resume.",
            file=sys.stderr,
        )
        return 130
    except WaveTwinError as exc:
        print(f"Error: {exc}", file=sys.stderr)
        return 1
    print(
        f"Files discovered: {outcome.discovered} "
        f"(new: {outcome.added}, changed: {outcome.changed}, removed: {outcome.pruned})"
    )
    print(f"Fingerprinted: {outcome.processed}, failed: {outcome.failed}")
    if outcome.discovery_errors:
        print(f"Folder warnings: {len(outcome.discovery_errors)}")
        for warning in outcome.discovery_errors:
            print(f"  {warning}")
    if outcome.failed:
        print("Failed files:")
        for track in database.failed_tracks():
            print(f"  {track.path}: {track.error or 'Unknown error'}")
    group_word = "group" if outcome.groups == 1 else "groups"
    print(
        f"Found {outcome.groups} duplicate {group_word}. "
        f"Potential space saving: "
        f"{format_size(sum(group.reclaimable_bytes for group in outcome.analysis.groups))}"
    )
    print(f"Report saved to {report_path.resolve()}")
    return 0


def _port_available(host: str, port: int) -> bool:
    try:
        addresses = socket.getaddrinfo(host, port, type=socket.SOCK_STREAM)
    except OSError:
        return False
    if not addresses:
        return False
    for family, socktype, protocol, _canonical, sockaddr in addresses:
        sock = socket.socket(family, socktype, protocol)
        try:
            sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
            sock.bind(sockaddr)
        except OSError:
            return False
        finally:
            sock.close()
    return True


def _display_host(host: str) -> str:
    if host in {"0.0.0.0", "::"}:
        return "127.0.0.1"
    if ":" in host and not host.startswith("["):
        return f"[{host}]"
    return host


def _run_web(argv: Sequence[str]) -> int:
    args = _web_parser().parse_args(list(argv))
    if not 1 <= args.port <= 65535:
        print("Error: Port must be between 1 and 65535.", file=sys.stderr)
        return 2
    if missing_audio_tools():
        _print_missing_tools()
        return 1
    if not _port_available(args.host, args.port):
        print(
            f"Error: Cannot listen on {args.host}:{args.port}. The port may already be in use. "
            "Choose another port with --port.",
            file=sys.stderr,
        )
        return 1
    try:
        manager = LibraryManager(args.data_dir)
    except WaveTwinError as exc:
        print(f"Error: {exc}", file=sys.stderr)
        return 1
    access_key = None if args.no_auth else secrets.token_urlsafe(32)
    session_secret = secrets.token_bytes(32)
    from wavetwin.web import register_web

    try:
        register_web(manager, access_key, session_secret)
    except Exception as exc:
        print(f"Error: Could not prepare the web interface: {exc}", file=sys.stderr)
        return 1
    base_url = f"http://{_display_host(args.host)}:{args.port}"
    if access_key is None:
        print(
            "Warning: authentication is disabled. Anyone who can reach this server can "
            "browse and move files.",
            file=sys.stderr,
            flush=True,
        )
        print(f"Wave Twin is starting at {base_url}", flush=True)
    else:
        print("Wave Twin is starting. Open this address in a browser:", flush=True)
        print(f"  {base_url}/?key={access_key}", flush=True)
        print(
            "Keep this address private: the access key unlocks the server.",
            flush=True,
        )
    from nicegui import ui

    try:
        ui.run(
            host=args.host,
            port=args.port,
            show=False,
            reload=False,
            title="Wave Twin",
            storage_secret=secrets.token_urlsafe(32),
            reconnect_timeout=30,
            uvicorn_logging_level="warning",
        )
    except KeyboardInterrupt:
        return 0
    except SystemExit as exc:
        code = exc.code
        if code in (0, None):
            return 0
        print(
            f"Error: Wave Twin could not start on {args.host}:{args.port}.",
            file=sys.stderr,
        )
        return code if isinstance(code, int) else 1
    except Exception as exc:
        print(f"Error: Wave Twin could not start: {exc}", file=sys.stderr)
        return 1
    return 0


def main(argv: Sequence[str] | None = None) -> None:
    """Entry point for the wavetwin console script and python -m wavetwin."""
    arguments = list(sys.argv[1:] if argv is None else argv)
    if arguments and arguments[0] == "web":
        code = _run_web(arguments[1:])
    else:
        code = _run_legacy(arguments)
    if code:
        raise SystemExit(code)
