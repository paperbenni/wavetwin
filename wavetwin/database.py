"""SQLite persistence for a single Wave Twin library.

Each operation opens its own short-lived connection, which keeps worker
threads safe. WAL mode, a busy timeout and foreign keys are enabled for every
connection. Old prototype databases are migrated in place on startup.
"""

from __future__ import annotations

import sqlite3
from collections.abc import Generator, Iterable, Sequence
from contextlib import contextmanager
from dataclasses import dataclass
from pathlib import Path

from wavetwin.domain import (
    FINGERPRINT_MODE,
    DatabaseError,
    DiscoveredFile,
    StoredFalsePositive,
    Track,
    TrashBatch,
    TrashEntry,
)

SCHEMA_VERSION = 3

_SCHEMA_STATEMENTS = (
    """
    CREATE TABLE IF NOT EXISTS tracks (
        id INTEGER PRIMARY KEY AUTOINCREMENT,
        path TEXT NOT NULL UNIQUE,
        filename TEXT NOT NULL DEFAULT '',
        size INTEGER NOT NULL DEFAULT 0,
        mtime REAL NOT NULL DEFAULT 0,
        duration REAL NOT NULL DEFAULT 0,
        fingerprint TEXT NOT NULL DEFAULT '',
        bitrate INTEGER NOT NULL DEFAULT 0,
        sample_rate INTEGER NOT NULL DEFAULT 0,
        codec TEXT NOT NULL DEFAULT 'unknown',
        processed INTEGER NOT NULL DEFAULT 0,
        error TEXT,
        title TEXT NOT NULL DEFAULT '',
        artist TEXT NOT NULL DEFAULT '',
        album TEXT NOT NULL DEFAULT ''
    )
    """,
    """
    CREATE TABLE IF NOT EXISTS false_positives (
        track_a INTEGER NOT NULL REFERENCES tracks(id) ON DELETE CASCADE,
        track_b INTEGER NOT NULL REFERENCES tracks(id) ON DELETE CASCADE,
        created_at TEXT NOT NULL,
        PRIMARY KEY (track_a, track_b),
        CHECK (track_a < track_b)
    )
    """,
    """
    CREATE TABLE IF NOT EXISTS trash_batches (
        id INTEGER PRIMARY KEY AUTOINCREMENT,
        batch_id TEXT NOT NULL UNIQUE,
        created_at TEXT NOT NULL,
        state TEXT NOT NULL DEFAULT 'quarantined'
            CHECK (state IN ('quarantined', 'restored')),
        library_root TEXT NOT NULL,
        total_bytes INTEGER NOT NULL DEFAULT 0,
        keeper_summary TEXT NOT NULL DEFAULT '',
        restored_at TEXT
    )
    """,
    """
    CREATE TABLE IF NOT EXISTS trash_entries (
        id INTEGER PRIMARY KEY AUTOINCREMENT,
        batch_id TEXT NOT NULL REFERENCES trash_batches(batch_id) ON DELETE CASCADE,
        original_track_id INTEGER NOT NULL,
        original_path TEXT NOT NULL,
        relative_path TEXT NOT NULL,
        filename TEXT NOT NULL,
        size INTEGER NOT NULL,
        mtime REAL NOT NULL,
        duration REAL NOT NULL DEFAULT 0,
        fingerprint TEXT NOT NULL DEFAULT '',
        bitrate INTEGER NOT NULL DEFAULT 0,
        sample_rate INTEGER NOT NULL DEFAULT 0,
        codec TEXT NOT NULL DEFAULT 'unknown',
        title TEXT NOT NULL DEFAULT '',
        artist TEXT NOT NULL DEFAULT '',
        album TEXT NOT NULL DEFAULT '',
        metadata_fresh INTEGER NOT NULL DEFAULT 0,
        UNIQUE (batch_id, relative_path)
    )
    """,
    """
    CREATE TABLE IF NOT EXISTS archived_false_positives (
        track_a INTEGER NOT NULL,
        track_b INTEGER NOT NULL,
        path_a TEXT NOT NULL,
        path_b TEXT NOT NULL,
        created_at TEXT NOT NULL,
        PRIMARY KEY (track_a, track_b)
    )
    """,
    """
    CREATE TABLE IF NOT EXISTS meta (
        key TEXT PRIMARY KEY,
        value TEXT NOT NULL
    )
    """,
)

_MIGRATING_TRACK_COLUMNS: dict[str, str] = {
    "title": "TEXT NOT NULL DEFAULT ''",
    "artist": "TEXT NOT NULL DEFAULT ''",
    "album": "TEXT NOT NULL DEFAULT ''",
    "error": "TEXT",
}


@dataclass(frozen=True, slots=True)
class SyncResult:
    """Counts from synchronizing the discovery walk with the database."""

    added: int
    changed: int
    pruned: int


def fingerprint_to_text(fingerprint: Sequence[int]) -> str:
    """Serialize fingerprint integers for SQLite."""
    return ",".join(str(value) for value in fingerprint)


def parse_fingerprint_text(text: str | None) -> tuple[int, ...]:
    """Parse a CSV fingerprint from SQLite. Raises ValueError on corrupt data."""
    if not text:
        return ()
    values: list[int] = []
    for part in text.split(","):
        part = part.strip()
        if part:
            values.append(int(part))
    return tuple(values)


def _as_text(value: object, default: str = "") -> str:
    return default if value is None else str(value)


def _as_int(value: object, default: int = 0) -> int:
    if isinstance(value, (int, float, str)):
        try:
            return int(value)
        except ValueError:
            return default
    return default


def _as_float(value: object, default: float = 0.0) -> float:
    if isinstance(value, (int, float, str)):
        try:
            return float(value)
        except ValueError:
            return default
    return default


def _row_to_track(row: sqlite3.Row) -> Track:
    try:
        fingerprint = parse_fingerprint_text(
            None if row["fingerprint"] is None else str(row["fingerprint"])
        )
    except ValueError as exc:
        raise DatabaseError(f"Stored fingerprint for track {row['id']} is invalid.") from exc
    return Track(
        id=int(row["id"]),
        path=str(row["path"]),
        filename=_as_text(row["filename"]),
        size=_as_int(row["size"]),
        mtime=_as_float(row["mtime"]),
        duration=_as_float(row["duration"]),
        fingerprint=fingerprint,
        bitrate=_as_int(row["bitrate"]),
        sample_rate=_as_int(row["sample_rate"]),
        codec=_as_text(row["codec"], "unknown"),
        title=_as_text(row["title"]),
        artist=_as_text(row["artist"]),
        album=_as_text(row["album"]),
        processed=bool(row["processed"]),
        error=str(row["error"]) if row["error"] is not None else None,
    )


def _row_to_trash_entry(row: sqlite3.Row) -> TrashEntry:
    try:
        fingerprint = parse_fingerprint_text(row["fingerprint"])
    except ValueError as exc:
        raise DatabaseError(
            f"Stored fingerprint for quarantined file {row['original_path']} is invalid."
        ) from exc
    return TrashEntry(
        batch_id=str(row["batch_id"]),
        original_track_id=int(row["original_track_id"]),
        original_path=str(row["original_path"]),
        relative_path=str(row["relative_path"]),
        filename=str(row["filename"]),
        size=int(row["size"]),
        mtime=float(row["mtime"]),
        duration=float(row["duration"]),
        fingerprint=fingerprint,
        bitrate=int(row["bitrate"]),
        sample_rate=int(row["sample_rate"]),
        codec=str(row["codec"]),
        title=str(row["title"] or ""),
        artist=str(row["artist"] or ""),
        album=str(row["album"] or ""),
        metadata_fresh=bool(row["metadata_fresh"]),
    )


class Database:
    """SQLite database belonging to one library or to a legacy --db file."""

    def __init__(self, path: str | Path) -> None:
        self.path = Path(path).expanduser()

    @contextmanager
    def _connection(self) -> Generator[sqlite3.Connection]:
        connection = sqlite3.connect(str(self.path), timeout=10.0)
        connection.row_factory = sqlite3.Row
        try:
            connection.execute("PRAGMA busy_timeout = 10000")
            connection.execute("PRAGMA foreign_keys = ON")
            yield connection
        finally:
            connection.close()

    def initialize(self) -> None:
        """Create or migrate the schema. Safe to call on every startup."""
        try:
            self.path.parent.mkdir(parents=True, exist_ok=True)
            with self._connection() as connection:
                connection.execute("PRAGMA journal_mode = WAL")
                with connection:
                    for statement in _SCHEMA_STATEMENTS:
                        connection.execute(statement)
                    columns = {
                        str(row["name"])
                        for row in connection.execute("PRAGMA table_info(tracks)").fetchall()
                    }
                    for name, definition in _MIGRATING_TRACK_COLUMNS.items():
                        if name not in columns:
                            connection.execute(f"ALTER TABLE tracks ADD COLUMN {name} {definition}")
                    # Prototype rows could contain NULLs for pending tracks.
                    connection.execute(
                        """
                        UPDATE tracks SET
                            filename = COALESCE(filename, ''),
                            size = COALESCE(size, 0),
                            mtime = COALESCE(mtime, 0),
                            duration = COALESCE(duration, 0),
                            fingerprint = COALESCE(fingerprint, ''),
                            bitrate = COALESCE(bitrate, 0),
                            sample_rate = COALESCE(sample_rate, 0),
                            codec = COALESCE(codec, 'unknown'),
                            processed = COALESCE(processed, 0),
                            title = COALESCE(title, ''),
                            artist = COALESCE(artist, ''),
                            album = COALESCE(album, '')
                        """
                    )
                    self._migrate_fingerprint_mode(connection)
                    self._migrate_fingerprints(connection)
                    self._migrate_trash_entries(connection)
                    self._migrate_archived_false_positives(connection)
                    connection.execute(
                        "INSERT INTO meta (key, value) VALUES ('schema_version', ?) "
                        "ON CONFLICT(key) DO UPDATE SET value = excluded.value",
                        (str(SCHEMA_VERSION),),
                    )
        except (sqlite3.Error, OSError) as exc:
            raise DatabaseError(f"Could not open library database {self.path}: {exc}") from exc

    @staticmethod
    def _migrate_fingerprint_mode(connection: sqlite3.Connection) -> None:
        """Reset stored fingerprints created with a different fpcalc mode.

        Older versions capped fingerprints at 120 seconds. Full-length
        fingerprints have a different shape, so all processed rows and
        quarantined entries from an old mode must be reprocessed instead of
        being silently reused.
        """
        row = connection.execute("SELECT value FROM meta WHERE key = 'fingerprint_mode'").fetchone()
        stored_mode = str(row["value"]) if row is not None else None
        if stored_mode == FINGERPRINT_MODE:
            return
        connection.execute("UPDATE tracks SET processed = 0, fingerprint = '', error = NULL")
        connection.execute("UPDATE trash_entries SET fingerprint = ''")
        connection.execute("DELETE FROM archived_false_positives")
        connection.execute(
            "INSERT INTO meta (key, value) VALUES ('fingerprint_mode', ?) "
            "ON CONFLICT(key) DO UPDATE SET value = excluded.value",
            (FINGERPRINT_MODE,),
        )

    @staticmethod
    def _migrate_fingerprints(connection: sqlite3.Connection) -> None:
        """Reset processed rows whose stored fingerprints cannot be parsed."""
        rows = connection.execute(
            "SELECT id, fingerprint, processed FROM tracks WHERE processed = 1"
        ).fetchall()
        for row in rows:
            try:
                valid = bool(parse_fingerprint_text(row["fingerprint"]))
            except ValueError:
                valid = False
            if not valid:
                connection.execute(
                    "UPDATE tracks SET processed = 0, fingerprint = '', error = NULL WHERE id = ?",
                    (row["id"],),
                )
                Database._invalidate_archived_false_positives_for_track(connection, int(row["id"]))

    @staticmethod
    def _migrate_trash_entries(connection: sqlite3.Connection) -> None:
        """Add metadata freshness tracking to older quarantine entry tables."""
        columns = {
            str(row["name"])
            for row in connection.execute("PRAGMA table_info(trash_entries)").fetchall()
        }
        if "metadata_fresh" not in columns:
            connection.execute(
                "ALTER TABLE trash_entries ADD COLUMN metadata_fresh INTEGER NOT NULL DEFAULT 0"
            )

    @staticmethod
    def _migrate_archived_false_positives(connection: sqlite3.Connection) -> None:
        """Move batch-owned FP archives to batch-independent pair storage."""
        columns = {
            str(row["name"])
            for row in connection.execute("PRAGMA table_info(archived_false_positives)").fetchall()
        }
        if not columns or "batch_id" not in columns:
            return
        connection.execute(
            "ALTER TABLE archived_false_positives RENAME TO archived_false_positives_legacy"
        )
        connection.execute(
            """
            CREATE TABLE archived_false_positives (
                track_a INTEGER NOT NULL,
                track_b INTEGER NOT NULL,
                path_a TEXT NOT NULL,
                path_b TEXT NOT NULL,
                created_at TEXT NOT NULL,
                PRIMARY KEY (track_a, track_b)
            )
            """
        )
        connection.execute(
            """
            INSERT OR IGNORE INTO archived_false_positives
                (track_a, track_b, path_a, path_b, created_at)
            SELECT track_a, track_b, path_a, path_b, created_at
            FROM archived_false_positives_legacy
            ORDER BY id
            """
        )
        connection.execute("DROP TABLE archived_false_positives_legacy")

    def _tracks_by_ids_conn(
        self, connection: sqlite3.Connection, track_ids: Iterable[int]
    ) -> dict[int, Track]:
        wanted = sorted(set(track_ids))
        if not wanted:
            return {}
        result: dict[int, Track] = {}
        for offset in range(0, len(wanted), 500):
            chunk = wanted[offset : offset + 500]
            placeholders = ",".join("?" for _ in chunk)
            rows = connection.execute(
                f"SELECT * FROM tracks WHERE id IN ({placeholders})", chunk
            ).fetchall()
            for row in rows:
                track = _row_to_track(row)
                result[track.id] = track
        return result

    @staticmethod
    def _invalidate_archived_false_positives_for_track(
        connection: sqlite3.Connection, track_id: int
    ) -> None:
        """Drop archived false-positive rows involving one reprocessed track."""
        row = connection.execute("SELECT path FROM tracks WHERE id = ?", (track_id,)).fetchone()
        if row is None:
            connection.execute(
                "DELETE FROM archived_false_positives WHERE track_a = ? OR track_b = ?",
                (track_id, track_id),
            )
            return
        path = str(row["path"])
        connection.execute(
            "DELETE FROM archived_false_positives "
            "WHERE track_a = ? OR track_b = ? OR path_a = ? OR path_b = ?",
            (track_id, track_id, path, path),
        )

    def sync_discovered(self, files: Sequence[DiscoveredFile]) -> SyncResult:
        """Update tracks for a discovery walk: add, mark changed, prune vanished."""
        discovered = {discovered.path: discovered for discovered in files}
        try:
            with self._connection() as connection, connection:
                existing = {
                    str(row["path"]): row
                    for row in connection.execute(
                        "SELECT id, path, size, mtime FROM tracks"
                    ).fetchall()
                }
                added = 0
                changed = 0
                for path, found in discovered.items():
                    row = existing.get(path)
                    if row is None:
                        connection.execute(
                            "INSERT INTO tracks (path, filename, size, mtime, processed) "
                            "VALUES (?, ?, ?, ?, 0)",
                            (found.path, found.filename, found.size, found.mtime),
                        )
                        added += 1
                    elif int(row["size"]) != found.size or float(row["mtime"]) != found.mtime:
                        connection.execute(
                            "DELETE FROM false_positives WHERE track_a = ? OR track_b = ?",
                            (row["id"], row["id"]),
                        )
                        connection.execute(
                            "DELETE FROM archived_false_positives "
                            "WHERE track_a = ? OR track_b = ? OR path_a = ? OR path_b = ?",
                            (row["id"], row["id"], path, path),
                        )
                        connection.execute(
                            "UPDATE tracks SET filename = ?, size = ?, mtime = ?, "
                            "processed = 0, error = NULL, fingerprint = '', duration = 0, "
                            "bitrate = 0, sample_rate = 0, codec = 'unknown', "
                            "title = '', artist = '', album = '' WHERE id = ?",
                            (found.filename, found.size, found.mtime, row["id"]),
                        )
                        changed += 1
                vanished = [path for path in existing if path not in discovered]
                for path in vanished:
                    track_id = int(existing[path]["id"])
                    connection.execute(
                        "DELETE FROM false_positives WHERE track_a = ? OR track_b = ?",
                        (track_id, track_id),
                    )
                    connection.execute(
                        "DELETE FROM archived_false_positives "
                        "WHERE track_a = ? OR track_b = ? OR path_a = ? OR path_b = ?",
                        (track_id, track_id, path, path),
                    )
                    connection.execute("DELETE FROM tracks WHERE path = ?", (path,))
                return SyncResult(added=added, changed=changed, pruned=len(vanished))
        except sqlite3.Error as exc:
            raise DatabaseError(f"Could not update tracks: {exc}") from exc

    def all_tracks(self) -> list[Track]:
        """Return every track ordered by path."""
        try:
            with self._connection() as connection:
                rows = connection.execute("SELECT * FROM tracks ORDER BY path").fetchall()
            return [_row_to_track(row) for row in rows]
        except sqlite3.Error as exc:
            raise DatabaseError(f"Could not read tracks: {exc}") from exc

    def processed_tracks(self) -> list[Track]:
        """Return processed tracks that have a fingerprint."""
        try:
            with self._connection() as connection:
                rows = connection.execute(
                    "SELECT * FROM tracks WHERE processed = 1 ORDER BY duration, id"
                ).fetchall()
            tracks = [_row_to_track(row) for row in rows]
            return [track for track in tracks if track.processed and track.fingerprint]
        except sqlite3.Error as exc:
            raise DatabaseError(f"Could not read processed tracks: {exc}") from exc

    def pending_tracks(self) -> list[Track]:
        """Return tracks waiting for fingerprinting, including earlier failures."""
        try:
            with self._connection() as connection:
                rows = connection.execute(
                    "SELECT * FROM tracks WHERE processed = 0 ORDER BY path"
                ).fetchall()
            return [_row_to_track(row) for row in rows]
        except sqlite3.Error as exc:
            raise DatabaseError(f"Could not read pending tracks: {exc}") from exc

    def failed_tracks(self) -> list[Track]:
        """Return tracks whose last processing attempt failed."""
        try:
            with self._connection() as connection:
                rows = connection.execute(
                    "SELECT * FROM tracks WHERE processed = 0 AND error IS NOT NULL ORDER BY path"
                ).fetchall()
            return [_row_to_track(row) for row in rows]
        except sqlite3.Error as exc:
            raise DatabaseError(f"Could not read failed tracks: {exc}") from exc

    def get_track(self, track_id: int) -> Track | None:
        """Return a track by id, or None if it is no longer present."""
        try:
            with self._connection() as connection:
                row = connection.execute(
                    "SELECT * FROM tracks WHERE id = ?", (track_id,)
                ).fetchone()
            return _row_to_track(row) if row is not None else None
        except sqlite3.Error as exc:
            raise DatabaseError(f"Could not read track {track_id}: {exc}") from exc

    def tracks_by_ids(self, track_ids: Iterable[int]) -> dict[int, Track]:
        """Return existing tracks keyed by id."""
        try:
            with self._connection() as connection:
                return self._tracks_by_ids_conn(connection, track_ids)
        except sqlite3.Error as exc:
            raise DatabaseError(f"Could not read tracks: {exc}") from exc

    def count_tracks(self) -> int:
        """Return the number of audio track rows in the library."""
        try:
            with self._connection() as connection:
                row = connection.execute("SELECT COUNT(*) AS count FROM tracks").fetchone()
            return int(row["count"])
        except sqlite3.Error as exc:
            raise DatabaseError(f"Could not count tracks: {exc}") from exc

    def paths_existing_in_tracks(self, paths: Sequence[str]) -> list[str]:
        """Return the subset of paths that already have a track row."""
        if not paths:
            return []
        found: list[str] = []
        try:
            with self._connection() as connection:
                for offset in range(0, len(paths), 500):
                    chunk = list(paths[offset : offset + 500])
                    placeholders = ",".join("?" for _ in chunk)
                    rows = connection.execute(
                        f"SELECT path FROM tracks WHERE path IN ({placeholders})", chunk
                    ).fetchall()
                    found.extend(str(row["path"]) for row in rows)
        except sqlite3.Error as exc:
            raise DatabaseError(f"Could not check existing track paths: {exc}") from exc
        return sorted(found)

    def mark_track_processed(
        self,
        track_id: int,
        *,
        fingerprint: tuple[int, ...],
        filename: str,
        duration: float,
        bitrate: int,
        sample_rate: int,
        codec: str,
        title: str,
        artist: str,
        album: str,
    ) -> None:
        """Store fingerprint and metadata for a successfully processed track."""
        try:
            with self._connection() as connection, connection:
                cursor = connection.execute(
                    """
                    UPDATE tracks
                    SET fingerprint = ?, filename = ?, duration = ?, bitrate = ?,
                        sample_rate = ?, codec = ?, title = ?, artist = ?, album = ?,
                        processed = 1, error = NULL
                    WHERE id = ?
                    """,
                    (
                        fingerprint_to_text(fingerprint),
                        filename,
                        duration,
                        bitrate,
                        sample_rate,
                        codec,
                        title,
                        artist,
                        album,
                        track_id,
                    ),
                )
                if cursor.rowcount != 1:
                    raise DatabaseError(
                        f"Track {track_id} disappeared while it was being processed."
                    )
                self._invalidate_archived_false_positives_for_track(connection, track_id)
        except sqlite3.Error as exc:
            raise DatabaseError(f"Could not save track metadata: {exc}") from exc

    def mark_track_failed(self, track_id: int, error: str) -> None:
        """Record a processing error and keep the track pending for the next scan."""
        try:
            with self._connection() as connection, connection:
                cursor = connection.execute(
                    "UPDATE tracks SET processed = 0, fingerprint = '', error = ? WHERE id = ?",
                    (error[:1000], track_id),
                )
                if cursor.rowcount != 1:
                    raise DatabaseError(
                        f"Track {track_id} disappeared while it was being processed."
                    )
                self._invalidate_archived_false_positives_for_track(connection, track_id)
        except sqlite3.Error as exc:
            raise DatabaseError(f"Could not record processing error: {exc}") from exc

    def false_positive_pairs(self) -> set[tuple[int, int]]:
        """Return all excluded pairs in canonical (lower id, higher id) form."""
        try:
            with self._connection() as connection:
                rows = connection.execute("SELECT track_a, track_b FROM false_positives").fetchall()
            return {(int(row["track_a"]), int(row["track_b"])) for row in rows}
        except sqlite3.Error as exc:
            raise DatabaseError(f"Could not read false positives: {exc}") from exc

    def add_false_positives(self, pairs: Iterable[tuple[int, int]], created_at: str) -> int:
        """Insert canonical pairs, ignoring pairs already present."""
        canonical = sorted({(min(a, b), max(a, b)) for a, b in pairs if a != b})
        if not canonical:
            return 0
        inserted = 0
        try:
            with self._connection() as connection, connection:
                for pair in canonical:
                    cursor = connection.execute(
                        "INSERT OR IGNORE INTO false_positives (track_a, track_b, created_at) "
                        "VALUES (?, ?, ?)",
                        (pair[0], pair[1], created_at),
                    )
                    inserted += cursor.rowcount
        except sqlite3.IntegrityError as exc:
            raise DatabaseError(
                "Could not mark false positives because a track no longer exists."
            ) from exc
        except sqlite3.Error as exc:
            raise DatabaseError(f"Could not mark false positives: {exc}") from exc
        return inserted

    def remove_false_positive(self, track_a: int, track_b: int) -> bool:
        """Delete one canonical false-positive pair. Returns whether it existed."""
        if track_a == track_b:
            return False
        first, second = sorted((track_a, track_b))
        try:
            with self._connection() as connection, connection:
                cursor = connection.execute(
                    "DELETE FROM false_positives WHERE track_a = ? AND track_b = ?",
                    (first, second),
                )
                removed = cursor.rowcount > 0
                if removed:
                    connection.execute(
                        "DELETE FROM archived_false_positives "
                        "WHERE (track_a = ? AND track_b = ?) OR (track_a = ? AND track_b = ?)",
                        (first, second, second, first),
                    )
                    rows = connection.execute(
                        "SELECT id, path FROM tracks WHERE id IN (?, ?)", (first, second)
                    ).fetchall()
                    paths = {int(row["id"]): str(row["path"]) for row in rows}
                    path_a = paths.get(first)
                    path_b = paths.get(second)
                    if path_a is not None and path_b is not None:
                        connection.execute(
                            "DELETE FROM archived_false_positives "
                            "WHERE (path_a = ? AND path_b = ?) OR (path_a = ? AND path_b = ?)",
                            (path_a, path_b, path_b, path_a),
                        )
                return removed
        except sqlite3.Error as exc:
            raise DatabaseError(f"Could not remove false positive: {exc}") from exc

    def list_false_positives(self) -> list[StoredFalsePositive]:
        """Return excluded pairs with track rows, newest first."""
        try:
            with self._connection() as connection:
                rows = connection.execute(
                    "SELECT track_a, track_b, created_at FROM false_positives "
                    "ORDER BY created_at DESC, track_a, track_b"
                ).fetchall()
                ids = [int(row["track_a"]) for row in rows] + [int(row["track_b"]) for row in rows]
                tracks = self._tracks_by_ids_conn(connection, ids)
            records: list[StoredFalsePositive] = []
            for row in rows:
                first = tracks.get(int(row["track_a"]))
                second = tracks.get(int(row["track_b"]))
                if first is None or second is None:
                    continue
                records.append(
                    StoredFalsePositive(
                        first=first, second=second, created_at=str(row["created_at"])
                    )
                )
            return records
        except sqlite3.Error as exc:
            raise DatabaseError(f"Could not read false positives: {exc}") from exc

    def record_trash_batch(self, batch: TrashBatch) -> None:
        """Atomically delete trashed tracks and record the batch and entries."""
        if not batch.entries:
            raise DatabaseError("Cannot record an empty quarantine batch.")
        try:
            with self._connection() as connection, connection:
                removed_ids = sorted({entry.original_track_id for entry in batch.entries})
                path_by_id: dict[int, str] = {}
                for offset in range(0, len(removed_ids), 400):
                    chunk = removed_ids[offset : offset + 400]
                    placeholders = ",".join("?" for _ in chunk)
                    for row in connection.execute(
                        f"SELECT id, path FROM tracks WHERE id IN ({placeholders})", chunk
                    ).fetchall():
                        path_by_id[int(row["id"])] = str(row["path"])
                archived_pairs: list[tuple[int, int, str, str, str]] = []
                pair_ids: set[int] = set()
                for offset in range(0, len(removed_ids), 400):
                    chunk = removed_ids[offset : offset + 400]
                    placeholders = ",".join("?" for _ in chunk)
                    rows = connection.execute(
                        "SELECT track_a, track_b, created_at FROM false_positives "
                        f"WHERE track_a IN ({placeholders}) OR track_b IN ({placeholders})",
                        chunk + chunk,
                    ).fetchall()
                    for row in rows:
                        pair_ids.add(int(row["track_a"]))
                        pair_ids.add(int(row["track_b"]))
                missing_ids = sorted(pair_ids - set(path_by_id))
                for offset in range(0, len(missing_ids), 400):
                    chunk = missing_ids[offset : offset + 400]
                    placeholders = ",".join("?" for _ in chunk)
                    for row in connection.execute(
                        f"SELECT id, path FROM tracks WHERE id IN ({placeholders})", chunk
                    ).fetchall():
                        path_by_id[int(row["id"])] = str(row["path"])
                seen_pairs: set[tuple[int, int]] = set()
                for offset in range(0, len(removed_ids), 400):
                    chunk = removed_ids[offset : offset + 400]
                    placeholders = ",".join("?" for _ in chunk)
                    rows = connection.execute(
                        "SELECT track_a, track_b, created_at FROM false_positives "
                        f"WHERE track_a IN ({placeholders}) OR track_b IN ({placeholders})",
                        chunk + chunk,
                    ).fetchall()
                    for row in rows:
                        pair = (int(row["track_a"]), int(row["track_b"]))
                        if pair in seen_pairs:
                            continue
                        seen_pairs.add(pair)
                        path_a = path_by_id.get(pair[0])
                        path_b = path_by_id.get(pair[1])
                        if path_a is None or path_b is None:
                            continue
                        archived_pairs.append(
                            (pair[0], pair[1], path_a, path_b, str(row["created_at"]))
                        )
                for entry in batch.entries:
                    cursor = connection.execute(
                        "DELETE FROM tracks WHERE id = ?", (entry.original_track_id,)
                    )
                    if cursor.rowcount != 1:
                        raise DatabaseError(
                            f"Track {entry.original_track_id} is no longer in the library."
                        )
                connection.execute(
                    """
                    INSERT INTO trash_batches
                        (batch_id, created_at, state, library_root, total_bytes,
                         keeper_summary, restored_at)
                    VALUES (?, ?, ?, ?, ?, ?, ?)
                    """,
                    (
                        batch.batch_id,
                        batch.created_at,
                        batch.state,
                        batch.library_root,
                        batch.total_bytes,
                        batch.keeper_summary,
                        batch.restored_at,
                    ),
                )
                for track_a, track_b, path_a, path_b, created_at in archived_pairs:
                    connection.execute(
                        """
                        INSERT OR IGNORE INTO archived_false_positives
                            (track_a, track_b, path_a, path_b, created_at)
                        VALUES (?, ?, ?, ?, ?)
                        """,
                        (track_a, track_b, path_a, path_b, created_at),
                    )
                for entry in batch.entries:
                    connection.execute(
                        """
                        INSERT INTO trash_entries
                            (batch_id, original_track_id, original_path, relative_path,
                             filename, size, mtime, duration, fingerprint, bitrate,
                             sample_rate, codec, title, artist, album, metadata_fresh)
                        VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
                        """,
                        (
                            entry.batch_id,
                            entry.original_track_id,
                            entry.original_path,
                            entry.relative_path,
                            entry.filename,
                            entry.size,
                            entry.mtime,
                            entry.duration,
                            fingerprint_to_text(entry.fingerprint),
                            entry.bitrate,
                            entry.sample_rate,
                            entry.codec,
                            entry.title,
                            entry.artist,
                            entry.album,
                            1 if entry.metadata_fresh else 0,
                        ),
                    )
        except sqlite3.Error as exc:
            raise DatabaseError(f"Could not record quarantine batch: {exc}") from exc

    def trash_batch_exists(self, batch_id: str) -> bool:
        """Return whether a batch id is already recorded."""
        try:
            with self._connection() as connection:
                row = connection.execute(
                    "SELECT 1 FROM trash_batches WHERE batch_id = ?", (batch_id,)
                ).fetchone()
            return row is not None
        except sqlite3.Error as exc:
            raise DatabaseError(f"Could not check quarantine batch {batch_id}: {exc}") from exc

    def _entries_for_batch(
        self, connection: sqlite3.Connection, batch_id: str
    ) -> tuple[TrashEntry, ...]:
        rows = connection.execute(
            "SELECT * FROM trash_entries WHERE batch_id = ? ORDER BY id", (batch_id,)
        ).fetchall()
        return tuple(_row_to_trash_entry(row) for row in rows)

    def get_trash_batch(self, batch_id: str) -> TrashBatch | None:
        """Return one quarantine batch with its entries."""
        try:
            with self._connection() as connection:
                row = connection.execute(
                    "SELECT * FROM trash_batches WHERE batch_id = ?", (batch_id,)
                ).fetchone()
                if row is None:
                    return None
                entries = self._entries_for_batch(connection, batch_id)
            return TrashBatch(
                batch_id=str(row["batch_id"]),
                created_at=str(row["created_at"]),
                state=str(row["state"]),
                library_root=str(row["library_root"]),
                total_bytes=int(row["total_bytes"]),
                keeper_summary=str(row["keeper_summary"] or ""),
                restored_at=row["restored_at"],
                entries=entries,
            )
        except sqlite3.Error as exc:
            raise DatabaseError(f"Could not read quarantine batch {batch_id}: {exc}") from exc

    def list_trash_batches(self) -> list[TrashBatch]:
        """Return all quarantine batches, newest first."""
        try:
            with self._connection() as connection:
                batch_rows = connection.execute(
                    "SELECT * FROM trash_batches ORDER BY created_at DESC, id DESC"
                ).fetchall()
                entries_by_batch: dict[str, list[TrashEntry]] = {}
                for entry_row in connection.execute(
                    "SELECT * FROM trash_entries ORDER BY id"
                ).fetchall():
                    entry = _row_to_trash_entry(entry_row)
                    entries_by_batch.setdefault(entry.batch_id, []).append(entry)
            return [
                TrashBatch(
                    batch_id=str(row["batch_id"]),
                    created_at=str(row["created_at"]),
                    state=str(row["state"]),
                    library_root=str(row["library_root"]),
                    total_bytes=int(row["total_bytes"]),
                    keeper_summary=str(row["keeper_summary"] or ""),
                    restored_at=row["restored_at"],
                    entries=tuple(entries_by_batch.get(str(row["batch_id"]), [])),
                )
                for row in batch_rows
            ]
        except sqlite3.Error as exc:
            raise DatabaseError(f"Could not list quarantine batches: {exc}") from exc

    def mark_batch_restored(
        self, batch_id: str, entries: Sequence[TrashEntry], restored_at: str
    ) -> None:
        """Atomically re-insert restored tracks, reactivate pairs and mark restored."""
        try:
            with self._connection() as connection, connection:
                batch_row = connection.execute(
                    "SELECT state FROM trash_batches WHERE batch_id = ?", (batch_id,)
                ).fetchone()
                if batch_row is None:
                    raise DatabaseError("Quarantine batch is no longer recorded.")
                if str(batch_row["state"]) != "quarantined":
                    raise DatabaseError("This quarantine batch has already been restored.")
                restored_endpoints: dict[int, tuple[int, str, bool]] = {}
                for entry in entries:
                    conflict = connection.execute(
                        "SELECT id FROM tracks WHERE path = ?", (entry.original_path,)
                    ).fetchone()
                    if conflict is not None:
                        raise DatabaseError(
                            "A track with this path is already in the library: "
                            f"{entry.original_path}"
                        )
                    id_taken = connection.execute(
                        "SELECT 1 FROM tracks WHERE id = ?", (entry.original_track_id,)
                    ).fetchone()
                    has_fingerprint = bool(entry.fingerprint)
                    freshly_processed = has_fingerprint and bool(entry.metadata_fresh)
                    columns = (
                        "id, path, filename, size, mtime, duration, fingerprint, bitrate, "
                        "sample_rate, codec, processed, error, title, artist, album"
                        if id_taken is None
                        else "path, filename, size, mtime, duration, fingerprint, bitrate, "
                        "sample_rate, codec, processed, error, title, artist, album"
                    )
                    placeholders = ",".join("?" for _ in columns.split(","))
                    values: list[object] = []
                    if id_taken is None:
                        values.append(entry.original_track_id)
                    values.extend(
                        [
                            entry.original_path,
                            entry.filename,
                            entry.size,
                            entry.mtime,
                            entry.duration,
                            fingerprint_to_text(entry.fingerprint),
                            entry.bitrate,
                            entry.sample_rate,
                            entry.codec,
                            1 if freshly_processed else 0,
                            None,
                            entry.title,
                            entry.artist,
                            entry.album,
                        ]
                    )
                    cursor = connection.execute(
                        f"INSERT INTO tracks ({columns}) VALUES ({placeholders})", values
                    )
                    new_id = (
                        entry.original_track_id if id_taken is None else int(cursor.lastrowid or 0)
                    )
                    restored_endpoints[entry.original_track_id] = (
                        new_id,
                        entry.original_path,
                        has_fingerprint,
                    )

                def live_endpoint(original_id: int, path: str) -> int | None:
                    restored = restored_endpoints.get(original_id)
                    if restored is not None:
                        new_id, restored_path, valid = restored
                        return new_id if valid and restored_path == path else None
                    row = connection.execute(
                        "SELECT id, fingerprint FROM tracks WHERE path = ?", (path,)
                    ).fetchone()
                    if row is None:
                        row = connection.execute(
                            "SELECT id, path, fingerprint FROM tracks WHERE id = ?",
                            (original_id,),
                        ).fetchone()
                        if row is None or str(row["path"]) != path:
                            return None
                    try:
                        valid = bool(parse_fingerprint_text(str(row["fingerprint"])))
                    except ValueError:
                        valid = False
                    return int(row["id"]) if valid else None

                archived = connection.execute(
                    "SELECT track_a, track_b, path_a, path_b, created_at "
                    "FROM archived_false_positives ORDER BY track_a, track_b"
                ).fetchall()
                for row in archived:
                    first = live_endpoint(int(row["track_a"]), str(row["path_a"]))
                    second = live_endpoint(int(row["track_b"]), str(row["path_b"]))
                    if first is None or second is None or first == second:
                        continue
                    pair = (min(first, second), max(first, second))
                    connection.execute(
                        "INSERT OR IGNORE INTO false_positives (track_a, track_b, created_at) "
                        "VALUES (?, ?, ?)",
                        (pair[0], pair[1], str(row["created_at"])),
                    )
                cursor = connection.execute(
                    "UPDATE trash_batches SET state = 'restored', restored_at = ? "
                    "WHERE batch_id = ? AND state = 'quarantined'",
                    (restored_at, batch_id),
                )
                if cursor.rowcount != 1:
                    raise DatabaseError("Could not update the quarantine batch state.")
        except sqlite3.Error as exc:
            raise DatabaseError(f"Could not record restored tracks: {exc}") from exc

    def get_meta(self, key: str) -> str | None:
        """Read a metadata value."""
        try:
            with self._connection() as connection:
                row = connection.execute("SELECT value FROM meta WHERE key = ?", (key,)).fetchone()
            return str(row["value"]) if row is not None else None
        except sqlite3.Error as exc:
            raise DatabaseError(f"Could not read database metadata: {exc}") from exc

    def set_meta(self, key: str, value: str) -> None:
        """Write a metadata value."""
        try:
            with self._connection() as connection, connection:
                connection.execute(
                    "INSERT INTO meta (key, value) VALUES (?, ?) "
                    "ON CONFLICT(key) DO UPDATE SET value = excluded.value",
                    (key, value),
                )
        except sqlite3.Error as exc:
            raise DatabaseError(f"Could not write database metadata: {exc}") from exc
