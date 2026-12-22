"""HTTP, auth, Range streaming and page rendering tests with real servers."""

from __future__ import annotations

import json
import os
import re
import socket
import sqlite3
import subprocess
import sys
import threading
import time
from collections.abc import Iterator
from dataclasses import dataclass
from pathlib import Path
from typing import Any
from unittest.mock import patch
from urllib.parse import quote

import httpx
import pytest

from tests.helpers import SeedSpec, seed_library
from wavetwin.library import LibraryManager, LibraryService

MAIN_FP = (1, 2, 3, 4, 5)
HISTORY_FP = (6, 7, 8, 9, 10)
MARKED_FP = (11, 12, 13, 14, 15)


def _fake_fp(path: str | Path) -> tuple[tuple[int, ...], float]:
    text = Path(path).read_text(encoding="utf-8")
    return tuple(int(part.strip()) for part in text.split(",") if part.strip()), 10.0


def _free_port() -> int:
    sock = socket.socket()
    sock.bind(("127.0.0.1", 0))
    port = sock.getsockname()[1]
    sock.close()
    return port


@dataclass
class RunningServer:
    process: subprocess.Popen[str]
    port: int
    key: str | None
    output: list[str]

    @property
    def base_url(self) -> str:
        return f"http://127.0.0.1:{self.port}"

    def close(self) -> None:
        if self.process.poll() is None:
            self.process.terminate()
            try:
                self.process.wait(timeout=5)
            except subprocess.TimeoutExpired:
                self.process.kill()
                self.process.wait(timeout=5)


def start_server(
    data_dir: Path, *, auth: bool = True, extra_args: list[str] | None = None
) -> RunningServer:
    port = _free_port()
    command = [
        sys.executable,
        "-m",
        "wavetwin",
        "web",
        "--port",
        str(port),
        "--data-dir",
        str(data_dir),
    ]
    if not auth:
        command.append("--no-auth")
    if extra_args:
        command.extend(extra_args)
    environment = os.environ.copy()
    environment.pop("PYTEST_CURRENT_TEST", None)
    environment.pop("NICEGUI_USER_SIMULATION", None)
    process = subprocess.Popen(
        command,
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        text=True,
        bufsize=1,
        env=environment,
    )
    output: list[str] = []
    ready = threading.Event()
    state: dict[str, str | None] = {"key": None}

    def reader() -> None:
        assert process.stdout is not None
        for line in process.stdout:
            stripped = line.rstrip()
            output.append(stripped)
            match = re.search(r"\?key=([A-Za-z0-9_\-]+)", stripped)
            if auth and match:
                state["key"] = match.group(1)
                ready.set()
            elif not auth and "Wave Twin is starting at" in stripped:
                ready.set()

    thread = threading.Thread(target=reader, daemon=True)
    thread.start()
    if not ready.wait(20.0):
        process.kill()
        raise AssertionError("Server did not print its startup line:\n" + "\n".join(output))
    deadline = time.time() + 25.0
    healthy = False
    while time.time() < deadline:
        if process.poll() is not None:
            raise AssertionError(
                f"Server exited early with {process.returncode}:\n" + "\n".join(output)
            )
        try:
            response = httpx.get(f"http://127.0.0.1:{port}/healthz", timeout=1.0)
            if response.status_code == 200:
                healthy = True
                break
        except httpx.HTTPError:
            pass
        time.sleep(0.1)
    if not healthy:
        process.kill()
        raise AssertionError("Server did not become healthy:\n" + "\n".join(output))
    return RunningServer(process=process, port=port, key=state["key"], output=output)


@pytest.fixture(scope="module")
def auth_env(tmp_path_factory: pytest.TempPathFactory) -> Iterator[dict[str, Any]]:
    tmp = tmp_path_factory.mktemp("web-auth")
    data_dir = tmp / "data"
    manager = LibraryManager(data_dir)
    main_copies = seed_library(
        manager,
        tmp / "main-music",
        [
            SeedSpec("keeper.flac", MAIN_FP, bitrate=320_000, sample_rate=96_000),
            SeedSpec(
                "low/copy1.mp3",
                MAIN_FP,
                bitrate=128_000,
                sample_rate=44_100,
                title="Copy One",
            ),
            SeedSpec("copy2.ogg", MAIN_FP, bitrate=128_000, sample_rate=44_100),
        ],
    )
    main_service, main_ids = main_copies
    main_group = main_service.analysis().groups[0]
    manager.update_summary(main_service.library_id, track_count=3, group_count=1)
    history_service, history_ids = seed_library(
        manager,
        tmp / "history-music",
        [
            SeedSpec("keep.flac", HISTORY_FP, bitrate=320_000, sample_rate=96_000),
            SeedSpec("removed.mp3", HISTORY_FP, bitrate=128_000, sample_rate=44_100),
        ],
    )
    with patch("wavetwin.library.fingerprint_file", _fake_fp):
        history_group = history_service.analysis().groups[0]
        history_plan = history_service.create_group_plan(history_group.id, history_ids["keep.flac"])
        history_result = history_service.confirm_plan(history_plan.token, history_plan.phrase)
    marked_service, marked_ids = seed_library(
        manager,
        tmp / "marked-music",
        [
            SeedSpec("marked-a.flac", MARKED_FP, bitrate=320_000, sample_rate=96_000),
            SeedSpec("marked-b.mp3", MARKED_FP, bitrate=128_000, sample_rate=44_100),
        ],
    )
    marked_group = marked_service.analysis().groups[0]
    marked_service.mark_group_false_positive(marked_group.id)
    unsafe_root = tmp / "unsafe-music"
    unsafe_root.mkdir()
    unsafe_service, _is_new = manager.open_library(unsafe_root)
    connection = sqlite3.connect(unsafe_service.db.path)
    connection.execute(
        "INSERT INTO tracks (path, filename, size, mtime, processed) VALUES (?, ?, ?, ?, 0)",
        ("/etc/passwd", "passwd", 10, 1.0),
    )
    connection.commit()
    connection.close()
    broken_service, broken_ids = seed_library(
        manager,
        tmp / "broken-music",
        [SeedSpec("broken.flac", MAIN_FP, bitrate=320_000, sample_rate=96_000)],
    )
    broken_batch = "20261222T000000Z-broken01"
    broken_dir = broken_service.root / ".wavetwin" / "trash" / broken_batch
    broken_dir.mkdir(parents=True)
    broken_target = broken_service.root / "broken.flac"
    forged_file = broken_dir / "broken.flac"
    forged_file.write_bytes(b"forged pending file")
    forged_info = os.lstat(forged_file)
    broken_manifest = {
        "version": 2,
        "state": "pending_quarantine",
        "batch_id": broken_batch,
        "created_at": "2026-12-22T00:00:00+00:00",
        "library_root": str(broken_service.root),
        "keepers": [],
        "entries": [
            {
                "track_id": broken_ids["broken.flac"],
                "original_path": str(broken_target),
                "relative_path": "broken.flac",
                "filename": "broken.flac",
                "size": forged_info.st_size,
                "mtime": forged_info.st_mtime,
                "duration": 10.0,
                "fingerprint": list(MAIN_FP),
                "bitrate": 0,
                "sample_rate": 0,
                "codec": "flac",
                "title": "",
                "artist": "",
                "album": "",
            }
        ],
    }
    (broken_dir / "manifest.json").write_text(json.dumps(broken_manifest))
    restored_service, restored_ids = seed_library(
        manager,
        tmp / "restored-music",
        [
            SeedSpec("keep.flac", HISTORY_FP, bitrate=320_000, sample_rate=96_000),
            SeedSpec("restored.mp3", HISTORY_FP, bitrate=128_000, sample_rate=44_100),
        ],
    )
    with patch("wavetwin.library.fingerprint_file", _fake_fp):
        restored_group = restored_service.analysis().groups[0]
        restored_plan = restored_service.create_group_plan(
            restored_group.id, restored_ids["keep.flac"]
        )
        restored_result = restored_service.confirm_plan(restored_plan.token, restored_plan.phrase)
    restored_service.restore_batch(restored_result.batch_id)

    server = start_server(data_dir, auth=True)
    env = {
        "server": server,
        "data_dir": data_dir,
        "base_url": server.base_url,
        "key": server.key,
        "main": main_service,
        "main_ids": main_ids,
        "main_group": main_group,
        "main_root": main_service.root,
        "history": history_service,
        "history_batch": history_result.batch_id,
        "history_trashed_id": history_ids["removed.mp3"],
        "marked": marked_service,
        "marked_ids": marked_ids,
        "marked_root": marked_service.root,
        "unsafe": unsafe_service,
        "broken": broken_service,
        "restored": restored_service,
        "restored_batch": restored_result.batch_id,
    }
    try:
        yield env
    finally:
        server.close()


@pytest.fixture(scope="module")
def open_env(tmp_path_factory: pytest.TempPathFactory) -> Iterator[dict[str, Any]]:
    tmp = tmp_path_factory.mktemp("web-open")
    manager = LibraryManager(tmp / "data")
    service, ids = seed_library(
        manager,
        tmp / "music",
        [SeedSpec("keeper.flac", MAIN_FP), SeedSpec("copy.mp3", MAIN_FP)],
    )
    server = start_server(tmp / "data", auth=False)
    try:
        yield {
            "server": server,
            "service": service,
            "ids": ids,
            "base_url": server.base_url,
        }
    finally:
        server.close()


def _login(client: httpx.Client, base_url: str, key: str) -> None:
    response = client.post(
        f"{base_url}/login", data={"key": key, "next": "/"}, follow_redirects=False
    )
    assert response.status_code == 303
    assert "wavetwin_session=" in response.headers.get("set-cookie", "")


def _authenticated(env: dict[str, Any]) -> httpx.Client:
    client = httpx.Client(base_url=env["base_url"], follow_redirects=False, timeout=20.0)
    _login(client, env["base_url"], env["key"])
    return client


def test_healthz_is_public_and_minimal(auth_env: dict[str, Any]) -> None:
    client = httpx.Client(base_url=auth_env["base_url"], timeout=10.0)
    response = client.get("/healthz")
    assert response.status_code == 200
    assert response.json() == {"status": "ok"}


def test_unauthenticated_requests_are_gated(auth_env: dict[str, Any]) -> None:
    client = httpx.Client(base_url=auth_env["base_url"], follow_redirects=False, timeout=10.0)
    library_id = auth_env["main"].library_id
    keeper_id = auth_env["main_ids"]["keeper.flac"]
    home = client.get("/")
    assert home.status_code == 303
    assert home.headers["location"] == "/login?next=%2F"
    assert "wavetwin_session=" not in home.headers.get("set-cookie", "")
    lib = client.get(f"/libraries/{library_id}")
    assert lib.status_code == 303
    assert lib.headers["location"] == ("/login?next=" + quote(f"/libraries/{library_id}", safe=""))
    with_query = client.get("/?browse=/tmp/music&x=1")
    assert with_query.status_code == 303
    assert "next=%2F%3Fbrowse%3D%252Ftmp%252Fmusic%26x%3D1" in with_query.headers["location"]
    audio = client.get(f"/libraries/{library_id}/tracks/{keeper_id}/audio")
    assert audio.status_code == 401
    assert audio.json()["detail"] == "Authentication required"
    head_audio = client.head(f"/libraries/{library_id}/tracks/{keeper_id}/audio")
    assert head_audio.status_code == 401
    socket_poll = client.get("/_nicegui_ws/socket.io/?EIO=4&transport=polling")
    assert socket_poll.status_code == 401
    post = client.post("/libraries/whatever", data={})
    assert post.status_code == 401
    logout = client.get("/logout")
    assert logout.status_code == 303
    assert logout.headers["location"] == "/login"
    assert "wavetwin_session=;" in logout.headers.get("set-cookie", "")
    # Public NiceGUI asset prefix reaches the app without a redirect.
    asset = client.get("/_nicegui/does-not-exist.js")
    assert asset.status_code != 303
    assert "location" not in asset.headers


def test_login_page_wrong_key_and_key_query(auth_env: dict[str, Any]) -> None:
    client = httpx.Client(base_url=auth_env["base_url"], follow_redirects=False, timeout=10.0)
    page = client.get("/login")
    assert page.status_code == 200
    assert 'action="/login"' in page.text
    assert 'name="key"' in page.text
    assert "Wave Twin" in page.text
    assert "http://" not in page.text and "https://" not in page.text
    wrong = client.post("/login", data={"key": "wrong", "next": "/"})
    assert wrong.status_code == 401
    assert "not correct" in wrong.text
    assert "wavetwin_session=" not in wrong.headers.get("set-cookie", "")
    wrong_query = client.get("/?key=wrong")
    assert wrong_query.status_code == 303
    assert wrong_query.headers["location"] == "/login?next=%2F"
    assert "wavetwin_session=" not in wrong_query.headers.get("set-cookie", "")
    key = auth_env["key"]
    target = "/?browse=%2Ftmp%2Fmusic&x=1"
    good_query = client.get(f"{target}&key={key}")
    assert good_query.status_code == 303
    assert good_query.headers["location"] == target
    cookie = good_query.headers["set-cookie"]
    assert cookie.startswith("wavetwin_session=")
    assert "HttpOnly" in cookie
    assert "SameSite=Lax" in cookie
    assert "Path=/" in cookie
    assert "Max-Age=604800" in cookie
    token = cookie.split(";", 1)[0].split("=", 1)[1]
    authed = httpx.Client(
        base_url=auth_env["base_url"],
        cookies={"wavetwin_session": token},
        follow_redirects=False,
        timeout=20.0,
    )
    home = authed.get("/")
    assert home.status_code == 200
    assert "Wave Twin" in home.text
    # Already authenticated GET with matching key still strips key and re-issues cookie.
    again = authed.get(f"/libraries/{auth_env['main'].library_id}?key={key}")
    assert again.status_code == 303
    assert again.headers["location"] == f"/libraries/{auth_env['main'].library_id}"
    assert "wavetwin_session=" in again.headers.get("set-cookie", "")


def test_login_post_next_validation_and_cookie(auth_env: dict[str, Any]) -> None:
    base = auth_env["base_url"]
    key = auth_env["key"]
    library_id = auth_env["main"].library_id
    cases = [
        (f"/libraries/{library_id}", f"/libraries/{library_id}"),
        ("/libraries/x?removed=b1&count=2", "/libraries/x?removed=b1&count=2"),
        ("/logout", "/"),
        ("//evil.example/path", "/"),
        ("https://evil.example/path", "/"),
        ("/\\evil.example/path", "/"),
        ("/line\nbreak", "/"),
        ("", "/"),
    ]
    for raw_next, expected in cases:
        response = httpx.post(
            f"{base}/login",
            data={"key": key, "next": raw_next},
            follow_redirects=False,
            timeout=10.0,
        )
        assert response.status_code == 303, raw_next
        assert response.headers["location"] == expected, raw_next
        assert "Max-Age=604800" in response.headers["set-cookie"]
    with_cookie = httpx.Client(
        base_url=base,
        cookies={"wavetwin_session": response.cookies.get("wavetwin_session") or ""},
        follow_redirects=False,
        timeout=10.0,
    )
    assert (
        with_cookie.get("/login", params={"next": f"/libraries/{library_id}"}).headers["location"]
        == f"/libraries/{library_id}"
    )
    assert with_cookie.get("/login", params={"next": "//evil.example"}).headers["location"] == "/"


def test_logout_clears_cookie(auth_env: dict[str, Any]) -> None:
    client = _authenticated(auth_env)
    response = client.get("/logout")
    assert response.status_code == 303
    assert response.headers["location"] == "/login"
    cookie = response.headers["set-cookie"]
    assert cookie.startswith("wavetwin_session=;")
    assert "Max-Age=0" in cookie
    assert "HttpOnly" in cookie


def test_websocket_path_origin_check(auth_env: dict[str, Any]) -> None:
    base = auth_env["base_url"]
    port = auth_env["server"].port
    socket_url = "/_nicegui_ws/socket.io/?EIO=4&transport=polling"
    client = _authenticated(auth_env)
    good = client.get(socket_url, headers={"Origin": f"http://127.0.0.1:{port}"})
    assert good.status_code == 200
    assert good.text.startswith("0{")
    no_origin = client.get(socket_url)
    assert no_origin.status_code == 200
    bad = client.get(socket_url, headers={"Origin": "http://evil.example"})
    assert bad.status_code == 403
    bad_port = client.get(socket_url, headers={"Origin": f"http://127.0.0.1:{port + 1}"})
    assert bad_port.status_code == 403
    null_origin = client.get(socket_url, headers={"Origin": "null"})
    assert null_origin.status_code == 403
    anon = httpx.Client(base_url=base, timeout=10.0)
    anon_good_origin = anon.get(socket_url, headers={"Origin": f"http://127.0.0.1:{port}"})
    assert anon_good_origin.status_code == 401


def test_authenticated_pages_render_plain_copy_without_em_dashes(auth_env: dict[str, Any]) -> None:
    client = _authenticated(auth_env)
    main = auth_env["main"]
    lib_id = main.library_id
    group_id = auth_env["main_group"].id
    keeper_id = auth_env["main_ids"]["keeper.flac"]
    paths = [
        "/",
        f"/?browse={quote(str(auth_env['main_root']), safe='')}",
        f"/libraries/{lib_id}",
        f"/libraries/{lib_id}?removed=batch-1&count=2",
        f"/libraries/{lib_id}?marked=1",
        f"/libraries/{lib_id}/groups/{group_id}",
        f"/libraries/{lib_id}/false-positives",
        f"/libraries/{lib_id}/removed",
        f"/libraries/{lib_id}/removals/missing-token",
        f"/libraries/{lib_id}/removals/recommended",
        f"/libraries/{auth_env['history'].library_id}/removed",
        f"/libraries/{auth_env['marked'].library_id}/false-positives",
        "/libraries/does-not-exist",
    ]
    pages: dict[str, str] = {}
    for path in paths:
        response = client.get(path)
        assert response.status_code == 200, path
        assert "text/html" in response.headers["content-type"], path
        assert "\u2014" not in response.text, path
        assert "â€”" not in response.text, path
        pages[path] = response.text
    home = pages["/"]
    assert "Wave Twin" in home
    assert "Recent libraries" in home
    assert "Scan a folder" in home
    assert "Scan this folder" in home
    assert str(auth_env["main_root"]) in home
    browse = pages[f"/?browse={quote(str(auth_env['main_root']), safe='')}"]
    assert "low" in browse
    assert "Current folder" in browse
    library = pages[f"/libraries/{lib_id}"]
    assert "Audio files" in library
    assert "Duplicate groups" in library
    assert "Reclaimable" in library
    assert "Failed files" in library
    assert "Recommended keeper" in library
    assert "Compare &amp; listen" in library or "Compare & listen" in library
    assert "Review recommended removals (2 files)" in library
    assert "Moved" not in pages[f"/libraries/{lib_id}?removed=batch-1&count=2"]
    assert "Marked as false positive" not in pages[f"/libraries/{lib_id}?marked=1"]
    group_page = pages[f"/libraries/{lib_id}/groups/{group_id}"]
    assert "Why these files are grouped" in group_page
    assert "Which copy do you want to keep?" in group_page
    assert "Recommended" in group_page
    assert "keeper.flac" in group_page
    assert "copy1.mp3" in group_page
    assert "copy2.ogg" in group_page
    assert "Quality component" in group_page
    assert "Total score" in group_page
    assert "100.0% similar" in group_page
    assert f"/libraries/{lib_id}/tracks/{keeper_id}/audio" in group_page
    assert "Mark as false positive" in group_page
    review = pages[f"/libraries/{lib_id}/removals/recommended"]
    assert "Review removal" in review
    assert "remove 2 files" in review
    assert "Move 2 files to quarantine" in review
    assert "Nothing is permanently deleted" in review
    assert ".wavetwin/trash" in review
    missing = pages[f"/libraries/{lib_id}/removals/missing-token"]
    assert "Review unavailable" in missing
    assert "No files were moved" in missing
    assert "No false positives are marked." in pages[f"/libraries/{lib_id}/false-positives"]
    marked = pages[f"/libraries/{auth_env['marked'].library_id}/false-positives"]
    assert "marked-a.flac" in marked
    assert "marked-b.mp3" in marked
    assert "Detect as duplicates again" in marked
    removed = pages[f"/libraries/{auth_env['history'].library_id}/removed"]
    assert auth_env["history_batch"] in removed
    assert "In quarantine" in removed
    assert "Restore 1 file" in removed
    assert "Kept: keep.flac" in removed
    assert "No files have been moved to quarantine yet." in pages[f"/libraries/{lib_id}/removed"]
    assert "Library not found" in pages["/libraries/does-not-exist"]


def test_audio_streaming_supports_ranges_and_rejects_bad_paths(auth_env: dict[str, Any]) -> None:
    client = _authenticated(auth_env)
    lib_id = auth_env["main"].library_id
    keeper_id = auth_env["main_ids"]["keeper.flac"]
    keeper_file = auth_env["main_root"] / "keeper.flac"
    data = keeper_file.read_bytes()
    url = f"/libraries/{lib_id}/tracks/{keeper_id}/audio"
    partial = client.get(url, headers={"Range": "bytes=0-3"})
    assert partial.status_code == 206
    assert partial.content == data[:4]
    assert partial.headers["content-range"] == f"bytes 0-3/{len(data)}"
    assert partial.headers["accept-ranges"] == "bytes"
    assert partial.headers["content-type"] == "audio/flac"
    assert partial.headers["content-length"] == "4"
    suffix = client.get(url, headers={"Range": "bytes=2-"})
    assert suffix.status_code == 206
    assert suffix.content == data[2:]
    assert suffix.headers["content-range"] == f"bytes 2-{len(data) - 1}/{len(data)}"
    full = client.get(url)
    assert full.status_code == 200
    assert full.content == data
    assert full.headers["content-type"] == "audio/flac"
    head = client.head(url)
    assert head.status_code == 200
    assert head.headers["content-length"] == str(len(data))
    bad_range = client.get(url, headers={"Range": f"bytes={len(data) + 50}-"})
    assert bad_range.status_code == 416
    missing_track = client.get(f"/libraries/{lib_id}/tracks/99999/audio")
    assert missing_track.status_code == 404
    missing_lib = client.get(f"/libraries/nope/tracks/{keeper_id}/audio")
    assert missing_lib.status_code == 404
    trashed = client.get(
        f"/libraries/{auth_env['history'].library_id}/tracks/{auth_env['history_trashed_id']}/audio"
    )
    assert trashed.status_code == 404
    unsafe = client.get(f"/libraries/{auth_env['unsafe'].library_id}/tracks/1/audio")
    assert unsafe.status_code == 403
    assert b"root:" not in unsafe.content
    # Unauthenticated audio access is denied.
    anon = httpx.Client(base_url=auth_env["base_url"], timeout=10.0)
    assert anon.get(url, headers={"Range": "bytes=0-3"}).status_code == 401


def test_no_auth_server_allows_pages_and_audio_and_warns(
    open_env: dict[str, Any],
) -> None:
    server: RunningServer = open_env["server"]
    assert any("authentication is disabled" in line for line in server.output)
    base = open_env["base_url"]
    client = httpx.Client(base_url=base, follow_redirects=False, timeout=20.0)
    home = client.get("/")
    assert home.status_code == 200
    assert "Scan a folder" in home.text
    login = client.get("/login")
    assert login.status_code == 303
    assert login.headers["location"] == "/"
    logout = client.get("/logout")
    assert logout.status_code == 303
    assert logout.headers["location"] == "/"
    service: LibraryService = open_env["service"]
    keeper_id = open_env["ids"]["keeper.flac"]
    url = f"/libraries/{service.library_id}/tracks/{keeper_id}/audio"
    partial = client.get(url, headers={"Range": "bytes=0-2"})
    assert partial.status_code == 206
    assert partial.content == (service.root / "keeper.flac").read_bytes()[:3]
    with_key = client.get("/?key=anything")
    assert with_key.status_code == 200


def test_port_in_use_prints_clear_error(auth_env: dict[str, Any]) -> None:
    busy_port = auth_env["server"].port
    result = subprocess.run(
        [
            sys.executable,
            "-m",
            "wavetwin",
            "web",
            "--no-auth",
            "--port",
            str(busy_port),
            "--data-dir",
            str(auth_env["data_dir"]),
        ],
        capture_output=True,
        text=True,
        timeout=30,
        check=False,
    )
    assert result.returncode == 1
    combined = result.stdout + result.stderr
    assert "port may already be in use" in combined
    assert "Cannot listen" in combined


def _raw_http(port: int, request: str) -> bytes:
    sock = socket.create_connection(("127.0.0.1", port), timeout=5.0)
    try:
        sock.sendall(request.encode("latin-1"))
        chunks: list[bytes] = []
        while True:
            chunk = sock.recv(4096)
            if not chunk:
                break
            chunks.append(chunk)
        return b"".join(chunks)
    finally:
        sock.close()


def test_protocol_relative_path_with_key_never_redirects_offsite(
    auth_env: dict[str, Any],
) -> None:
    server: RunningServer = auth_env["server"]
    key = auth_env["key"]
    host = f"127.0.0.1:{server.port}"
    raw = _raw_http(
        server.port,
        f"GET //evil.com/?key={key} HTTP/1.1\r\nHost: {host}\r\nConnection: close\r\n\r\n",
    )
    head = raw.split(b"\r\n\r\n", 1)[0].decode("latin-1")
    lines = head.split("\r\n")
    assert " 303 " in lines[0]
    headers = {
        line.split(":", 1)[0].strip().lower(): line.split(":", 1)[1].strip()
        for line in lines[1:]
        if ":" in line
    }
    location = headers["location"]
    assert location == "/evil.com/"
    assert not location.startswith("//")
    assert "set-cookie" in headers
    unauth = _raw_http(
        server.port,
        f"GET //evil.com/?x=1 HTTP/1.1\r\nHost: {host}\r\nConnection: close\r\n\r\n",
    )
    unauth_head = unauth.split(b"\r\n\r\n", 1)[0].decode("latin-1")
    unauth_headers = {
        line.split(":", 1)[0].strip().lower(): line.split(":", 1)[1].strip()
        for line in unauth_head.split("\r\n")[1:]
        if ":" in line
    }
    assert unauth_headers["location"].startswith("/login?next=")
    assert "next=%2F%2F" not in unauth_headers["location"]


def test_logout_revokes_session_server_side_and_old_cookie_is_rejected(
    auth_env: dict[str, Any],
) -> None:
    client = _authenticated(auth_env)
    assert client.get("/").status_code == 200
    token = client.cookies.get("wavetwin_session")
    assert token
    logout = client.get("/logout")
    assert logout.status_code == 303
    replay = httpx.Client(
        base_url=auth_env["base_url"],
        headers={"Cookie": f"wavetwin_session={token}"},
        follow_redirects=False,
        timeout=10.0,
    )
    denied = replay.get("/")
    assert denied.status_code == 303
    assert denied.headers["location"] == "/login?next=%2F"
    audio = replay.get(
        f"/libraries/{auth_env['main'].library_id}/tracks/"
        f"{auth_env['main_ids']['keeper.flac']}/audio"
    )
    assert audio.status_code == 401


def test_session_store_expiry_and_revocation() -> None:
    from wavetwin.auth import SessionStore

    now = [100.0]
    store = SessionStore(max_age=10, clock=lambda: now[0])
    token = store.create()
    assert store.is_valid(token) is True
    assert store.is_valid("tampered") is False
    now[0] = 110.5
    assert store.is_valid(token) is False
    refreshed = store.create()
    assert store.is_valid(refreshed) is True
    assert store.revoke(refreshed) is True
    assert store.is_valid(refreshed) is False
    assert store.revoke(refreshed) is False


def test_secure_cookie_flag_for_https_and_forwarded_https_only(
    auth_env: dict[str, Any],
) -> None:
    base = auth_env["base_url"]
    key = auth_env["key"]
    plain = httpx.post(
        f"{base}/login",
        data={"key": key, "next": "/"},
        follow_redirects=False,
        timeout=10.0,
    )
    assert "Secure" not in plain.headers["set-cookie"]
    forwarded = httpx.post(
        f"{base}/login",
        data={"key": key, "next": "/"},
        headers={"X-Forwarded-Proto": "https"},
        follow_redirects=False,
        timeout=10.0,
    )
    assert forwarded.status_code == 303
    assert "Secure" in forwarded.headers["set-cookie"]
    key_query_plain = httpx.get(
        f"{base}/?key={key}",
        follow_redirects=False,
        timeout=10.0,
    )
    assert "Secure" not in key_query_plain.headers["set-cookie"]
    key_query_forwarded = httpx.get(
        f"{base}/?key={key}",
        headers={"X-Forwarded-Proto": "https, http"},
        follow_redirects=False,
        timeout=10.0,
    )
    assert key_query_forwarded.status_code == 303
    assert "Secure" in key_query_forwarded.headers["set-cookie"]
    # Forwarded HTTPS never authenticates by itself.
    anonymous = httpx.get(
        f"{base}/",
        headers={"X-Forwarded-Proto": "https"},
        follow_redirects=False,
        timeout=10.0,
    )
    assert anonymous.status_code == 303
    assert anonymous.headers["location"] == "/login?next=%2F"
    # Logout also marks clearing cookies Secure on HTTPS.
    client = _authenticated(auth_env)
    logout = client.get("/logout", headers={"X-Forwarded-Proto": "https"})
    assert "Secure" in logout.headers["set-cookie"]


def test_removal_notice_requires_real_batch_and_ignores_query_count(
    auth_env: dict[str, Any],
) -> None:
    client = _authenticated(auth_env)
    main_id = auth_env["main"].library_id
    history_id = auth_env["history"].library_id
    history_batch = auth_env["history_batch"]
    spoof = client.get(f"/libraries/{main_id}?removed=missing&count=999")
    assert spoof.status_code == 200
    assert "Moved" not in spoof.text
    assert "999 files" not in spoof.text
    cross_library = client.get(f"/libraries/{main_id}?removed={history_batch}&count=999")
    assert cross_library.status_code == 200
    assert "Moved" not in cross_library.text
    spoof_marked = client.get(f"/libraries/{main_id}?marked=1&notice=spoofed")
    assert spoof_marked.status_code == 200
    assert "Marked as false positive" not in spoof_marked.text
    real = client.get(f"/libraries/{history_id}?removed={history_batch}&count=999")
    assert real.status_code == 200
    assert "Moved 1 file to quarantine." in real.text
    assert "Moved 1 files" not in real.text
    assert "Moved 999" not in real.text


def test_library_view_shows_recovery_warnings_and_hides_restored_removed_notice(
    auth_env: dict[str, Any],
) -> None:
    client = _authenticated(auth_env)
    broken_id = auth_env["broken"].library_id
    broken = client.get(f"/libraries/{broken_id}")
    assert broken.status_code == 200
    assert "Recovery warnings (1)" in broken.text
    assert "destination already exists" in broken.text
    restored_id = auth_env["restored"].library_id
    restored_batch = auth_env["restored_batch"]
    restored = client.get(f"/libraries/{restored_id}?removed={restored_batch}")
    assert restored.status_code == 200
    assert "Moved" not in restored.text
    assert "to quarantine." not in restored.text


def test_home_page_survives_malformed_registry_entries(open_env: dict[str, Any]) -> None:
    import json

    data_dir = Path(
        open_env["server"].process.args[open_env["server"].process.args.index("--data-dir") + 1]
    )
    registry_path = data_dir / "libraries.json"
    original = registry_path.read_text()
    client = httpx.Client(base_url=open_env["base_url"], follow_redirects=False, timeout=10.0)
    try:
        document = json.loads(original)
        for raw in document["libraries"].values():
            raw["track_count"] = "not-a-number"
            raw["group_count"] = None
        document["libraries"]["damaged"] = {"root": 42}
        registry_path.write_text(json.dumps(document))
        response = client.get("/")
        assert response.status_code == 200
        assert "Scan a folder" in response.text
        registry_path.write_text("{broken json")
        response = client.get("/")
        assert response.status_code == 200
        assert "Could not load recent libraries" in response.text
    finally:
        registry_path.write_text(original)
