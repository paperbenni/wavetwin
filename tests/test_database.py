"""Database schema, migration, synchronization and transaction tests."""

from __future__ import annotations

import sqlite3
from pathlib import Path

import pytest

from wavetwin.database import (
    Database,
    SyncResult,
    fingerprint_to_text,
    parse_fingerprint_text,
)
from wavetwin.domain import DatabaseError, DiscoveredFile, TrashBatch, TrashEntry


def test_fingerprint_serialization_round_trip() -> None:
    assert fingerprint_to_text((1, 2, 3)) == "1,2,3"
    assert parse_fingerprint_text("1, 2,3") == (1, 2, 3)
    assert parse_fingerprint_text("") == ()
    assert parse_fingerprint_text(None) == ()
    with pytest.raises(ValueError):
        parse_fingerprint_text("1,nope,3")


def test_migrates_old_prototype_database(tmp_path: Path) -> None:
    db_path = tmp_path / "legacy.db"
    connection = sqlite3.connect(db_path)
    connection.execute(
        """
        CREATE TABLE tracks (
            id INTEGER PRIMARY KEY AUTOINCREMENT,
            path TEXT UNIQUE,
            filename TEXT,
            size INTEGER,
            mtime REAL,
            duration INTEGER,
            fingerprint TEXT,
            bitrate INTEGER,
            sample_rate INTEGER,
            codec TEXT,
            processed INTEGER DEFAULT 0
        )
        """
    )
    connection.execute(
        "INSERT INTO tracks (path, filename, size, mtime, duration, fingerprint, bitrate, "
        "sample_rate, codec, processed) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
        ("/music/ok.mp3", "ok.mp3", 100, 1.0, 5, "1,2,3", 128000, 44100, "mp3", 1),
    )
    connection.execute(
        "INSERT INTO tracks (path, filename, size, mtime, duration, fingerprint, bitrate, "
        "sample_rate, codec, processed) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
        ("/music/bad.mp3", "bad.mp3", 100, 1.0, 5, "not-a-fingerprint", 128000, 44100, "mp3", 1),
    )
    connection.execute(
        "INSERT INTO tracks (path, processed) VALUES (?, NULL)", ("/music/pending.mp3",)
    )
    connection.commit()
    connection.close()

    database = Database(db_path)
    database.initialize()
    tracks = {track.filename: track for track in database.all_tracks()}
    # Old databases without the full-length fingerprint mode are reset for reprocessing.
    assert tracks["ok.mp3"].processed is False
    assert tracks["ok.mp3"].fingerprint == ()
    assert tracks["ok.mp3"].title == ""
    assert tracks["ok.mp3"].artist == ""
    assert tracks["ok.mp3"].album == ""
    assert tracks["ok.mp3"].error is None
    assert tracks["bad.mp3"].processed is False
    assert tracks["bad.mp3"].fingerprint == ()
    assert tracks["bad.mp3"].error is None
    pending = next(track for track in database.all_tracks() if track.path == "/music/pending.mp3")
    assert pending.processed is False
    assert pending.filename == ""
    assert pending.size == 0
    assert pending.duration == 0.0
    assert pending.bitrate == 0
    assert pending.sample_rate == 0
    assert pending.codec == "unknown"
    assert pending.title == ""
    assert pending.error is None
    assert database.get_meta("schema_version") == "3"
    assert database.get_meta("fingerprint_mode") == "full-length-v1"
    database.set_meta("probe", "value")
    assert database.get_meta("probe") == "value"
    database.initialize()


def _discovered(
    path: str, *, size: int = 10, mtime: float = 100.0, name: str = ""
) -> DiscoveredFile:
    return DiscoveredFile(path=path, filename=name or Path(path).name, size=size, mtime=mtime)


def test_sync_discovered_adds_updates_prunes_and_drops_pairs(tmp_path: Path) -> None:
    database = Database(tmp_path / "library.db")
    database.initialize()
    assert database.sync_discovered(
        [
            _discovered("/music/a.mp3", size=10, mtime=1.0),
            _discovered("/music/b.mp3", size=20, mtime=2.0),
            _discovered("/music/c.mp3", size=30, mtime=3.0),
        ]
    ) == SyncResult(added=3, changed=0, pruned=0)
    tracks = {track.filename: track for track in database.all_tracks()}
    assert len(database.pending_tracks()) == 3
    a_id = tracks["a.mp3"].id
    b_id = tracks["b.mp3"].id
    c_id = tracks["c.mp3"].id
    database.mark_track_processed(
        a_id,
        fingerprint=(1, 2),
        filename="a.mp3",
        duration=10.0,
        bitrate=128000,
        sample_rate=44100,
        codec="mp3",
        title="A",
        artist="Artist",
        album="Album",
    )
    database.add_false_positives([(a_id, b_id), (a_id, c_id)], "2026-01-01T00:00:00+00:00")
    assert database.sync_discovered(
        [
            _discovered("/music/a.mp3", size=10, mtime=1.0),
            _discovered("/music/b.mp3", size=20, mtime=2.0),
            _discovered("/music/c.mp3", size=30, mtime=3.0),
        ]
    ) == SyncResult(added=0, changed=0, pruned=0)
    assert database.sync_discovered(
        [
            _discovered("/music/a.mp3", size=11, mtime=1.0),
            _discovered("/music/b.mp3", size=20, mtime=2.0),
            _discovered("/music/d.mp3", size=40, mtime=4.0),
        ]
    ) == SyncResult(added=1, changed=1, pruned=1)
    updated = {track.filename: track for track in database.all_tracks()}
    assert set(updated) == {"a.mp3", "b.mp3", "d.mp3"}
    assert updated["a.mp3"].processed is False
    assert updated["a.mp3"].fingerprint == ()
    assert updated["a.mp3"].title == ""
    assert updated["a.mp3"].size == 11
    assert database.false_positive_pairs() == set()
    database.mark_track_processed(
        updated["a.mp3"].id,
        fingerprint=(5,),
        filename="a.mp3",
        duration=10.0,
        bitrate=0,
        sample_rate=0,
        codec="mp3",
        title="",
        artist="",
        album="",
    )
    assert database.sync_discovered(
        [
            _discovered("/music/a.mp3", size=11, mtime=9.0),
            _discovered("/music/b.mp3", size=20, mtime=2.0),
            _discovered("/music/d.mp3", size=40, mtime=4.0),
        ]
    ) == SyncResult(added=0, changed=1, pruned=0)
    assert database.tracks_by_ids([updated["a.mp3"].id])[updated["a.mp3"].id].processed is False


def test_failed_tracks_and_mark_processed_error_clearing(tmp_path: Path) -> None:
    database = Database(tmp_path / "library.db")
    database.initialize()
    database.sync_discovered([_discovered("/music/a.mp3")])
    track = database.pending_tracks()[0]
    database.mark_track_failed(track.id, "fpcalc failed")
    failed = database.failed_tracks()
    assert [item.path for item in failed] == ["/music/a.mp3"]
    assert failed[0].error == "fpcalc failed"
    assert len(database.pending_tracks()) == 1
    database.mark_track_processed(
        track.id,
        fingerprint=(7, 8),
        filename="a.mp3",
        duration=12.0,
        bitrate=192000,
        sample_rate=48000,
        codec="mp3",
        title="T",
        artist="Ar",
        album="Al",
    )
    assert database.failed_tracks() == []
    processed = database.processed_tracks()[0]
    assert processed.processed and processed.error is None
    assert processed.fingerprint == (7, 8)
    assert (processed.title, processed.artist, processed.album) == ("T", "Ar", "Al")
    assert database.count_tracks() == 1


def _trash_entry(batch_id: str, track_id: int, path: str, relative: str) -> TrashEntry:
    return TrashEntry(
        batch_id=batch_id,
        original_track_id=track_id,
        original_path=path,
        relative_path=relative,
        filename=Path(relative).name,
        size=10,
        mtime=1.0,
        duration=5.0,
        fingerprint=(1, 2),
        bitrate=128000,
        sample_rate=44100,
        codec="mp3",
        title="",
        artist="",
        album="",
    )


def test_record_trash_batch_is_atomic(tmp_path: Path) -> None:
    database = Database(tmp_path / "library.db")
    database.initialize()
    database.sync_discovered([_discovered("/music/a.mp3"), _discovered("/music/b.mp3")])
    pending = {track.filename: track for track in database.pending_tracks()}
    entry = _trash_entry("batch-1", pending["a.mp3"].id, "/music/a.mp3", "a.mp3")
    bad_entry = _trash_entry("batch-1", 9999, "/music/b.mp3", "b.mp3")
    batch = TrashBatch(
        batch_id="batch-1",
        created_at="2026-01-01T00:00:00+00:00",
        state="quarantined",
        library_root="/music",
        total_bytes=20,
        keeper_summary="",
        restored_at=None,
        entries=(entry, bad_entry),
    )
    with pytest.raises(DatabaseError):
        database.record_trash_batch(batch)
    assert database.count_tracks() == 2
    assert database.list_trash_batches() == []

    good_batch = TrashBatch(
        batch_id="batch-1",
        created_at="2026-01-01T00:00:00+00:00",
        state="quarantined",
        library_root="/music",
        total_bytes=10,
        keeper_summary="keeper",
        restored_at=None,
        entries=(entry,),
    )
    database.record_trash_batch(good_batch)
    assert database.count_tracks() == 1
    assert database.get_track(pending["a.mp3"].id) is None
    batches = database.list_trash_batches()
    assert len(batches) == 1
    assert batches[0].entries[0].original_path == "/music/a.mp3"


def _raw_connection(database: Database) -> sqlite3.Connection:
    connection = sqlite3.connect(database.path)
    connection.execute("PRAGMA foreign_keys = ON")
    return connection


def test_mark_batch_restored_restores_ids_and_rolls_back_conflicts(tmp_path: Path) -> None:
    database = Database(tmp_path / "library.db")
    database.initialize()
    database.sync_discovered([_discovered("/music/a.mp3"), _discovered("/music/b.mp3")])
    pending = {track.filename: track for track in database.pending_tracks()}
    a_id = pending["a.mp3"].id
    b_id = pending["b.mp3"].id
    entry_a = _trash_entry("batch-1", a_id, "/music/a.mp3", "a.mp3")
    entry_b = _trash_entry("batch-1", b_id, "/music/b.mp3", "b.mp3")
    database.record_trash_batch(
        TrashBatch(
            batch_id="batch-1",
            created_at="2026-01-01T00:00:00+00:00",
            state="quarantined",
            library_root="/music",
            total_bytes=20,
            keeper_summary="",
            restored_at=None,
            entries=(entry_a, entry_b),
        )
    )
    # A stale track row already owns /music/b.mp3. Restoring must roll back entry a.
    connection = _raw_connection(database)
    connection.execute(
        "INSERT INTO tracks (path, filename, size, mtime, processed) VALUES (?, ?, ?, ?, 0)",
        ("/music/b.mp3", "b.mp3", 10, 1.0),
    )
    connection.commit()
    connection.close()
    with pytest.raises(DatabaseError):
        database.mark_batch_restored("batch-1", (entry_a, entry_b), "2026-01-02T00:00:00+00:00")
    assert all(track.path != "/music/a.mp3" for track in database.all_tracks())
    batch = database.get_trash_batch("batch-1")
    assert batch is not None and batch.state == "quarantined"

    # Occupy a's old id with a different track while freeing both paths.
    connection = _raw_connection(database)
    connection.execute("DELETE FROM tracks")
    connection.execute(
        "INSERT INTO tracks (id, path, filename, size, mtime, processed) VALUES (?, ?, ?, ?, ?, 0)",
        (a_id, "/music/other.mp3", "other.mp3", 10, 1.0),
    )
    connection.commit()
    connection.close()
    database.mark_batch_restored("batch-1", (entry_a, entry_b), "2026-01-02T00:00:00+00:00")
    restored = {track.path: track for track in database.all_tracks()}
    assert restored["/music/b.mp3"].id == b_id
    assert restored["/music/a.mp3"].id != a_id
    assert restored["/music/a.mp3"].processed is True
    assert restored["/music/a.mp3"].fingerprint == (1, 2)
    assert restored["/music/a.mp3"].duration == 5.0
    assert restored["/music/b.mp3"].fingerprint == (1, 2)
    batch = database.get_trash_batch("batch-1")
    assert batch is not None
    assert batch.state == "restored"
    assert batch.restored_at == "2026-01-02T00:00:00+00:00"
    with pytest.raises(DatabaseError):
        database.mark_batch_restored("batch-1", (entry_a,), "2026-01-03T00:00:00+00:00")
