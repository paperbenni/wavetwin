package library

import (
	"database/sql"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func discovered(path string, size int64, mtime float64) DiscoveredFile {
	return DiscoveredFile{Path: path, Filename: BaseName(path), Size: size, Mtime: mtime}
}

func TestFingerprintSerializationRoundTrip(t *testing.T) {
	if FingerprintToText([]int64{1, 2, 3}) != "1,2,3" {
		t.Fatal("serialize mismatch")
	}
	parsed, err := ParseFingerprintText("1, 2,3")
	if err != nil || len(parsed) != 3 || parsed[0] != 1 || parsed[2] != 3 {
		t.Fatalf("parse mismatch %v %v", parsed, err)
	}
	empty, err := ParseFingerprintText("")
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty parse mismatch %v %v", empty, err)
	}
	if _, err := ParseFingerprintText("1,nope,3"); err == nil {
		t.Fatal("expected parse error")
	}
}

func TestMigratesOldPrototypeDatabase(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy.db")
	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	stmts := []string{
		`CREATE TABLE tracks (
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
		)`,
		`INSERT INTO tracks (path, filename, size, mtime, duration, fingerprint, bitrate, sample_rate, codec, processed)
		 VALUES ('/music/ok.mp3','ok.mp3',100,1.0,5,'1,2,3',128000,44100,'mp3',1)`,
		`INSERT INTO tracks (path, filename, size, mtime, duration, fingerprint, bitrate, sample_rate, codec, processed)
		 VALUES ('/music/bad.mp3','bad.mp3',100,1.0,5,'not-a-fingerprint',128000,44100,'mp3',1)`,
		`INSERT INTO tracks (path, processed) VALUES ('/music/pending.mp3', NULL)`,
	}
	for _, statement := range stmts {
		if _, err := raw.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	raw.Close()

	database := NewDatabase(dbPath)
	if err := database.Initialize(); err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	tracks, err := database.AllTracks()
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]Track{}
	for _, track := range tracks {
		byName[track.Filename] = track
	}
	ok := byName["ok.mp3"]
	if ok.Processed || len(ok.Fingerprint) != 0 || ok.Title != "" || ok.Artist != "" || ok.Album != "" || ok.Error != nil {
		t.Fatalf("ok track should reset: %+v", ok)
	}
	bad := byName["bad.mp3"]
	if bad.Processed || len(bad.Fingerprint) != 0 || bad.Error != nil {
		t.Fatalf("bad track should reset: %+v", bad)
	}
	pending := byName[""]
	if pending.Path != "/music/pending.mp3" || pending.Processed || pending.Size != 0 || pending.Duration != 0 ||
		pending.Bitrate != 0 || pending.SampleRate != 0 || pending.Codec != "unknown" || pending.Error != nil {
		t.Fatalf("unexpected pending track %+v", pending)
	}
	if value, present, err := database.GetMeta("schema_version"); err != nil || !present || value != "3" {
		t.Fatalf("schema version %q %v %v", value, present, err)
	}
	if value, present, err := database.GetMeta("fingerprint_mode"); err != nil || !present || value != FingerprintMode {
		t.Fatalf("fingerprint mode %q %v %v", value, present, err)
	}
	if err := database.SetMeta("probe", "value"); err != nil {
		t.Fatal(err)
	}
	if value, present, _ := database.GetMeta("probe"); !present || value != "value" {
		t.Fatal("set meta failed")
	}
	// Reinitialize must be idempotent.
	if err := database.Initialize(); err != nil {
		t.Fatal(err)
	}
	if _, err := database.CountTracks(); err != nil {
		t.Fatal(err)
	}
}

func TestMigratesLegacyTrashAndArchiveTables(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy-archive.db")
	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	stmts := []string{
		`CREATE TABLE tracks (
			id INTEGER PRIMARY KEY AUTOINCREMENT, path TEXT NOT NULL UNIQUE,
			filename TEXT NOT NULL DEFAULT '', size INTEGER NOT NULL DEFAULT 0,
			mtime REAL NOT NULL DEFAULT 0, duration REAL NOT NULL DEFAULT 0,
			fingerprint TEXT NOT NULL DEFAULT '', bitrate INTEGER NOT NULL DEFAULT 0,
			sample_rate INTEGER NOT NULL DEFAULT 0, codec TEXT NOT NULL DEFAULT 'unknown',
			processed INTEGER NOT NULL DEFAULT 0, error TEXT,
			title TEXT NOT NULL DEFAULT '', artist TEXT NOT NULL DEFAULT '', album TEXT NOT NULL DEFAULT ''
		)`,
		`INSERT INTO tracks (id, path, filename, size, mtime, duration, fingerprint, processed)
		 VALUES (1, '/music/a.mp3', 'a.mp3', 10, 1.0, 5, '1,2,3', 1)`,
		`CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
		`INSERT INTO meta (key, value) VALUES ('fingerprint_mode', 'full-length-v1'), ('schema_version', '2')`,
		`CREATE TABLE archived_false_positives (
			id INTEGER PRIMARY KEY AUTOINCREMENT, batch_id TEXT NOT NULL,
			track_a INTEGER NOT NULL, track_b INTEGER NOT NULL,
			path_a TEXT NOT NULL, path_b TEXT NOT NULL, created_at TEXT NOT NULL
		)`,
		`INSERT INTO archived_false_positives
			(batch_id, track_a, track_b, path_a, path_b, created_at)
			VALUES ('old-batch', 1, 2, '/music/a.mp3', '/music/b.mp3', '2026-01-01T00:00:00+00:00')`,
		`CREATE TABLE trash_batches (
			id INTEGER PRIMARY KEY AUTOINCREMENT, batch_id TEXT NOT NULL UNIQUE,
			created_at TEXT NOT NULL, state TEXT NOT NULL DEFAULT 'quarantined'
				CHECK (state IN ('quarantined', 'restored')),
			library_root TEXT NOT NULL, total_bytes INTEGER NOT NULL DEFAULT 0,
			keeper_summary TEXT NOT NULL DEFAULT '', restored_at TEXT
		)`,
		`INSERT INTO trash_batches (batch_id, created_at, state, library_root, total_bytes, keeper_summary)
		 VALUES ('old-batch', '2026-01-01T00:00:00+00:00', 'quarantined', '/music', 10, 'a') `,
		`CREATE TABLE trash_entries (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			batch_id TEXT NOT NULL REFERENCES trash_batches(batch_id) ON DELETE CASCADE,
			original_track_id INTEGER NOT NULL, original_path TEXT NOT NULL,
			relative_path TEXT NOT NULL, filename TEXT NOT NULL, size INTEGER NOT NULL,
			mtime REAL NOT NULL, duration REAL NOT NULL DEFAULT 0,
			fingerprint TEXT NOT NULL DEFAULT '', bitrate INTEGER NOT NULL DEFAULT 0,
			sample_rate INTEGER NOT NULL DEFAULT 0, codec TEXT NOT NULL DEFAULT 'unknown',
			title TEXT NOT NULL DEFAULT '', artist TEXT NOT NULL DEFAULT '',
			album TEXT NOT NULL DEFAULT '', UNIQUE (batch_id, relative_path)
		)`,
		`INSERT INTO trash_entries (batch_id, original_track_id, original_path, relative_path, filename, size, mtime, duration, fingerprint, codec)
		 VALUES ('old-batch', 2, '/music/b.mp3', 'b.mp3', 'b.mp3', 10, 1.0, 5, '1,2,3', 'mp3')`,
	}
	for _, statement := range stmts {
		if _, err := raw.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	raw.Close()
	database := NewDatabase(dbPath)
	if err := database.Initialize(); err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	// Archive table has batch_id removed and rows preserved.
	check, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer check.Close()
	rows, err := check.Query("PRAGMA table_info(archived_false_positives)")
	if err != nil {
		t.Fatal(err)
	}
	hasBatchID := false
	for rows.Next() {
		var cid, notnull, pk int
		var name, ctype string
		var dflt any
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			t.Fatal(err)
		}
		if name == "batch_id" {
			hasBatchID = true
		}
	}
	rows.Close()
	if hasBatchID {
		t.Fatal("legacy batch_id column should be migrated away")
	}
	var archivedCount int
	if err := check.QueryRow("SELECT COUNT(*) FROM archived_false_positives WHERE track_a=1 AND track_b=2").Scan(&archivedCount); err != nil || archivedCount != 1 {
		t.Fatalf("expected preserved archive row, got %d %v", archivedCount, err)
	}
	batch, err := database.GetTrashBatch("old-batch")
	if err != nil || batch == nil || len(batch.Entries) != 1 {
		t.Fatalf("unexpected batch %+v %v", batch, err)
	}
	if batch.Entries[0].MetadataFresh {
		t.Fatal("legacy trash entry metadata_fresh should default false")
	}
	tracks, _ := database.AllTracks()
	if len(tracks) != 1 || !tracks[0].Processed {
		t.Fatalf("valid full-length track should remain processed: %+v", tracks)
	}
}

func TestOpenV1FixtureDatabase(t *testing.T) {
	source, err := os.Open(filepath.Join("testdata", "v1_library.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	dest := filepath.Join(t.TempDir(), "v1_copy.db")
	target, err := os.Create(dest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(target, source); err != nil {
		t.Fatal(err)
	}
	target.Close()
	database := NewDatabase(dest)
	if err := database.Initialize(); err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	tracks, err := database.AllTracks()
	if err != nil {
		t.Fatal(err)
	}
	if len(tracks) != 2 {
		t.Fatalf("expected 2 tracks after batch record, got %d", len(tracks))
	}
	keeper := findTrackByName(tracks, "keeper.flac")
	if keeper == nil || !keeper.Processed || len(keeper.Fingerprint) != 5 || keeper.Title != "Keep" {
		t.Fatalf("unexpected keeper track %+v", keeper)
	}
	batch, err := database.GetTrashBatch("20260101T000000Z-fixture1")
	if err != nil || batch == nil {
		t.Fatalf("fixture batch missing: %v", err)
	}
	if batch.State != "quarantined" || len(batch.Entries) != 1 || !batch.Entries[0].MetadataFresh || len(batch.Entries[0].Fingerprint) != 5 {
		t.Fatalf("unexpected fixture batch %+v", batch)
	}
	pairs, err := database.FalsePositivePairs()
	if err != nil || len(pairs) != 0 {
		// The fixture's FP pair involved the trashed copy so it was archived.
		t.Fatalf("unexpected active pairs after v1 snapshot: %v %v", pairs, err)
	}
}

func findTrackByName(tracks []Track, name string) *Track {
	for i := range tracks {
		if tracks[i].Filename == name {
			return &tracks[i]
		}
	}
	return nil
}

func TestSyncDiscoveredAddsUpdatesPrunesAndDropsPairs(t *testing.T) {
	database := NewDatabase(filepath.Join(t.TempDir(), "library.db"))
	if err := database.Initialize(); err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	res, err := database.SyncDiscovered([]DiscoveredFile{
		discovered("/music/a.mp3", 10, 1.0),
		discovered("/music/b.mp3", 20, 2.0),
		discovered("/music/c.mp3", 30, 3.0),
	})
	if err != nil || res != (SyncResult{Added: 3}) {
		t.Fatalf("unexpected sync result %+v %v", res, err)
	}
	pending, _ := database.PendingTracks()
	if len(pending) != 3 {
		t.Fatalf("expected 3 pending, got %d", len(pending))
	}
	tracks := map[string]Track{}
	for _, track := range pending {
		tracks[track.Filename] = track
	}
	aID, bID, cID := tracks["a.mp3"].ID, tracks["b.mp3"].ID, tracks["c.mp3"].ID
	if err := database.MarkTrackProcessed(aID, []int64{1, 2}, "a.mp3", 10, 128000, 44100, "mp3", "A", "Artist", "Album"); err != nil {
		t.Fatal(err)
	}
	if _, err := database.AddFalsePositives([][2]int64{{aID, bID}, {aID, cID}}, testNowISO()); err != nil {
		t.Fatal(err)
	}
	res, err = database.SyncDiscovered([]DiscoveredFile{
		discovered("/music/a.mp3", 10, 1.0),
		discovered("/music/b.mp3", 20, 2.0),
		discovered("/music/c.mp3", 30, 3.0),
	})
	if err != nil || res != (SyncResult{}) {
		t.Fatalf("unchanged sync %+v %v", res, err)
	}
	res, err = database.SyncDiscovered([]DiscoveredFile{
		discovered("/music/a.mp3", 11, 1.0),
		discovered("/music/b.mp3", 20, 2.0),
		discovered("/music/d.mp3", 40, 4.0),
	})
	if err != nil || res != (SyncResult{Added: 1, Changed: 1, Pruned: 1}) {
		t.Fatalf("changed sync %+v %v", res, err)
	}
	all, _ := database.AllTracks()
	updated := map[string]Track{}
	for _, track := range all {
		updated[track.Filename] = track
	}
	if len(updated) != 3 || updated["a.mp3"].Processed || len(updated["a.mp3"].Fingerprint) != 0 || updated["a.mp3"].Title != "" || updated["a.mp3"].Size != 11 {
		t.Fatalf("unexpected updated tracks %+v", updated)
	}
	pairs, _ := database.FalsePositivePairs()
	if len(pairs) != 0 {
		t.Fatalf("expected pairs dropped, got %v", pairs)
	}
	if err := database.MarkTrackProcessed(updated["a.mp3"].ID, []int64{5}, "a.mp3", 10, 0, 0, "mp3", "", "", ""); err != nil {
		t.Fatal(err)
	}
	res, err = database.SyncDiscovered([]DiscoveredFile{
		discovered("/music/a.mp3", 11, 9.0),
		discovered("/music/b.mp3", 20, 2.0),
		discovered("/music/d.mp3", 40, 4.0),
	})
	if err != nil || res.Changed != 1 {
		t.Fatalf("mtime change sync %+v %v", res, err)
	}
	track, _ := database.GetTrack(updated["a.mp3"].ID)
	if track == nil || track.Processed {
		t.Fatalf("expected track reset on mtime change: %+v", track)
	}
}

func TestFailedTracksAndMarkProcessedLifecycle(t *testing.T) {
	database := NewDatabase(filepath.Join(t.TempDir(), "library.db"))
	if err := database.Initialize(); err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if _, err := database.SyncDiscovered([]DiscoveredFile{discovered("/music/a.mp3", 10, 1.0)}); err != nil {
		t.Fatal(err)
	}
	pending, _ := database.PendingTracks()
	track := pending[0]
	if err := database.MarkTrackFailed(track.ID, "fpcalc failed"); err != nil {
		t.Fatal(err)
	}
	failed, _ := database.FailedTracks()
	if len(failed) != 1 || failed[0].Error == nil || *failed[0].Error != "fpcalc failed" {
		t.Fatalf("unexpected failed tracks %+v", failed)
	}
	if err := database.MarkTrackProcessed(track.ID, []int64{7, 8}, "a.mp3", 12, 192000, 48000, "mp3", "T", "Ar", "Al"); err != nil {
		t.Fatal(err)
	}
	failed, _ = database.FailedTracks()
	if len(failed) != 0 {
		t.Fatal("expected no failed tracks after success")
	}
	processed, _ := database.ProcessedTracks()
	if len(processed) != 1 || !processed[0].Processed || processed[0].Error != nil || len(processed[0].Fingerprint) != 2 ||
		processed[0].Title != "T" || processed[0].Artist != "Ar" || processed[0].Album != "Al" {
		t.Fatalf("unexpected processed track %+v", processed)
	}
	if count, _ := database.CountTracks(); count != 1 {
		t.Fatalf("count %d", count)
	}
	if err := database.MarkTrackProcessed(9999, []int64{1}, "x", 1, 0, 0, "mp3", "", "", ""); err == nil || !strings.Contains(err.Error(), "disappeared") {
		t.Fatalf("expected disappeared error, got %v", err)
	}
}

func makeTrashEntry(batchID string, trackID int64, path, relative string, fp []int64, fresh bool) TrashEntry {
	return TrashEntry{
		BatchID: batchID, OriginalTrackID: trackID, OriginalPath: path,
		RelativePath: relative, Filename: BaseName(relative), Size: 10, Mtime: 1.0,
		Duration: 5.0, Fingerprint: append([]int64{}, fp...), Bitrate: 128000,
		SampleRate: 44100, Codec: "mp3", MetadataFresh: fresh,
	}
}

func TestRecordTrashBatchAtomicAndArchive(t *testing.T) {
	database := NewDatabase(filepath.Join(t.TempDir(), "library.db"))
	if err := database.Initialize(); err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if _, err := database.SyncDiscovered([]DiscoveredFile{discovered("/music/a.mp3", 10, 1.0), discovered("/music/b.mp3", 10, 1.0)}); err != nil {
		t.Fatal(err)
	}
	pending, _ := database.PendingTracks()
	byName := map[string]Track{}
	for _, tr := range pending {
		byName[tr.Filename] = tr
	}
	aID, bID := byName["a.mp3"].ID, byName["b.mp3"].ID
	if err := database.MarkTrackProcessed(aID, []int64{1, 2}, "a.mp3", 5, 128000, 44100, "mp3", "", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := database.MarkTrackProcessed(bID, []int64{1, 2}, "b.mp3", 5, 128000, 44100, "mp3", "", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := database.AddFalsePositives([][2]int64{{aID, bID}}, testNowISO()); err != nil {
		t.Fatal(err)
	}
	entry := makeTrashEntry("batch-1", byName["a.mp3"].ID, "/music/a.mp3", "a.mp3", []int64{1, 2}, true)
	badEntry := makeTrashEntry("batch-1", 9999, "/music/b.mp3", "b.mp3", []int64{1, 2}, true)
	batch := TrashBatch{BatchID: "batch-1", CreatedAt: testNowISO(), State: "quarantined", LibraryRoot: "/music", TotalBytes: 20, Entries: []TrashEntry{entry, badEntry}}
	if err := database.RecordTrashBatch(batch); err == nil || !strings.Contains(err.Error(), "no longer in the library") {
		t.Fatalf("expected missing track error, got %v", err)
	}
	if count, _ := database.CountTracks(); count != 2 {
		t.Fatal("transaction should roll back")
	}
	batches, _ := database.ListTrashBatches()
	if len(batches) != 0 {
		t.Fatal("no batch should be recorded")
	}
	// Archive pair and record a valid batch removing a.mp3 while b stays live.
	good := TrashBatch{BatchID: "batch-1", CreatedAt: testNowISO(), State: "quarantined", LibraryRoot: "/music", TotalBytes: 10, KeeperSummary: "keeper", Entries: []TrashEntry{entry}}
	if err := database.RecordTrashBatch(good); err != nil {
		t.Fatal(err)
	}
	if track, _ := database.GetTrack(byName["a.mp3"].ID); track != nil {
		t.Fatal("trashed track should be deleted")
	}
	batches, _ = database.ListTrashBatches()
	if len(batches) != 1 || batches[0].Entries[0].OriginalPath != "/music/a.mp3" || !batches[0].Entries[0].MetadataFresh {
		t.Fatalf("unexpected batches %+v", batches)
	}
	pairs, _ := database.FalsePositivePairs()
	if len(pairs) != 0 {
		t.Fatal("false positive pair with deleted endpoint should be removed, archive retained")
	}
	// Restoring reactivates the archived pair because b stayed live.
	if err := database.MarkBatchRestored("batch-1", []TrashEntry{entry}, "2026-01-02T00:00:00+00:00"); err != nil {
		t.Fatal(err)
	}
	pairs, _ = database.FalsePositivePairs()
	if _, ok := pairs[[2]int64{byName["a.mp3"].ID, byName["b.mp3"].ID}]; !ok {
		t.Fatalf("expected reactivated pair, got %v", pairs)
	}
	batchRec, _ := database.GetTrashBatch("batch-1")
	if batchRec == nil || batchRec.State != "restored" || batchRec.RestoredAt == nil || *batchRec.RestoredAt != "2026-01-02T00:00:00+00:00" {
		t.Fatalf("unexpected restored batch %+v", batchRec)
	}
	restoredTrack, _ := database.GetTrack(byName["a.mp3"].ID)
	if restoredTrack == nil || !restoredTrack.Processed || len(restoredTrack.Fingerprint) != 2 {
		t.Fatalf("unexpected restored track %+v", restoredTrack)
	}
	if err := database.MarkBatchRestored("batch-1", []TrashEntry{entry}, "2026-01-03T00:00:00+00:00"); err == nil {
		t.Fatal("second restore must fail")
	}
}

func TestMarkBatchRestoredRestoresIdsAndRollsBackConflicts(t *testing.T) {
	database := NewDatabase(filepath.Join(t.TempDir(), "library.db"))
	if err := database.Initialize(); err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if _, err := database.SyncDiscovered([]DiscoveredFile{discovered("/music/a.mp3", 10, 1.0), discovered("/music/b.mp3", 10, 1.0)}); err != nil {
		t.Fatal(err)
	}
	pending, _ := database.PendingTracks()
	byName := map[string]Track{}
	for _, tr := range pending {
		byName[tr.Filename] = tr
	}
	aID, bID := byName["a.mp3"].ID, byName["b.mp3"].ID
	entryA := makeTrashEntry("batch-1", aID, "/music/a.mp3", "a.mp3", []int64{1, 2}, true)
	entryB := makeTrashEntry("batch-1", bID, "/music/b.mp3", "b.mp3", []int64{1, 2}, true)
	if err := database.RecordTrashBatch(TrashBatch{BatchID: "batch-1", CreatedAt: testNowISO(), State: "quarantined", LibraryRoot: "/music", TotalBytes: 20, Entries: []TrashEntry{entryA, entryB}}); err != nil {
		t.Fatal(err)
	}
	// Occupy b path so restore must roll back entry A.
	raw, err := sql.Open("sqlite", database.Path())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec("INSERT INTO tracks (path, filename, size, mtime, processed) VALUES (?, ?, ?, ?, 0)", "/music/b.mp3", "b.mp3", 10, 1.0); err != nil {
		t.Fatal(err)
	}
	raw.Close()
	if err := database.MarkBatchRestored("batch-1", []TrashEntry{entryA, entryB}, "2026-01-02T00:00:00+00:00"); err == nil {
		t.Fatal("expected path conflict error")
	}
	tracks, _ := database.AllTracks()
	for _, tr := range tracks {
		if tr.Path == "/music/a.mp3" {
			t.Fatal("entry A should have been rolled back")
		}
	}
	batch, _ := database.GetTrashBatch("batch-1")
	if batch == nil || batch.State != "quarantined" {
		t.Fatal("batch should remain quarantined after conflict")
	}
	// Occupy a's old id with another track, free both paths, then restore with new id.
	raw, _ = sql.Open("sqlite", database.Path())
	if _, err := raw.Exec("DELETE FROM tracks"); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec("INSERT INTO tracks (id, path, filename, size, mtime, processed) VALUES (?, ?, ?, ?, ?, 0)", aID, "/music/other.mp3", "other.mp3", 10, 1.0); err != nil {
		t.Fatal(err)
	}
	raw.Close()
	if err := database.MarkBatchRestored("batch-1", []TrashEntry{entryA, entryB}, "2026-01-02T00:00:00+00:00"); err != nil {
		t.Fatal(err)
	}
	all, _ := database.AllTracks()
	byPath := map[string]Track{}
	for _, tr := range all {
		byPath[tr.Path] = tr
	}
	if byPath["/music/b.mp3"].ID != bID || byPath["/music/a.mp3"].ID == aID || !byPath["/music/a.mp3"].Processed || len(byPath["/music/a.mp3"].Fingerprint) != 2 {
		t.Fatalf("unexpected restored tracks %+v", byPath)
	}
	if byPath["/music/a.mp3"].Duration != 5.0 {
		t.Fatalf("duration not restored: %+v", byPath["/music/a.mp3"])
	}
}

func TestLegacyRestoreWithoutFingerprintIsUnprocessed(t *testing.T) {
	database := NewDatabase(filepath.Join(t.TempDir(), "library.db"))
	if err := database.Initialize(); err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if _, err := database.SyncDiscovered([]DiscoveredFile{discovered("/music/a.mp3", 10, 1.0)}); err != nil {
		t.Fatal(err)
	}
	pending, _ := database.PendingTracks()
	track := pending[0]
	entry := makeTrashEntry("batch-1", track.ID, "/music/a.mp3", "a.mp3", nil, true)
	if err := database.RecordTrashBatch(TrashBatch{BatchID: "batch-1", CreatedAt: testNowISO(), State: "quarantined", LibraryRoot: "/music", TotalBytes: 10, Entries: []TrashEntry{entry}}); err != nil {
		t.Fatal(err)
	}
	if err := database.MarkBatchRestored("batch-1", []TrashEntry{entry}, "2026-01-02T00:00:00+00:00"); err != nil {
		t.Fatal(err)
	}
	restored, _ := database.GetTrack(track.ID)
	if restored == nil || restored.Processed || len(restored.Fingerprint) != 0 || restored.Error != nil {
		t.Fatalf("legacy restored track should be unprocessed: %+v", restored)
	}
}

func TestArchivedFalsePositiveInvalidatedOnReprocessAndFailure(t *testing.T) {
	database := NewDatabase(filepath.Join(t.TempDir(), "library.db"))
	if err := database.Initialize(); err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if _, err := database.SyncDiscovered([]DiscoveredFile{discovered("/music/a.mp3", 10, 1.0), discovered("/music/b.mp3", 10, 1.0)}); err != nil {
		t.Fatal(err)
	}
	pending, _ := database.PendingTracks()
	byName := map[string]Track{}
	for _, tr := range pending {
		byName[tr.Filename] = tr
	}
	aID, bID := byName["a.mp3"].ID, byName["b.mp3"].ID
	if err := database.MarkTrackProcessed(aID, []int64{1, 2}, "a.mp3", 5, 0, 0, "mp3", "", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := database.AddFalsePositives([][2]int64{{aID, bID}}, testNowISO()); err != nil {
		t.Fatal(err)
	}
	entry := makeTrashEntry("batch-1", bID, "/music/b.mp3", "b.mp3", []int64{1, 2}, true)
	if err := database.RecordTrashBatch(TrashBatch{BatchID: "batch-1", CreatedAt: testNowISO(), State: "quarantined", LibraryRoot: "/music", TotalBytes: 10, Entries: []TrashEntry{entry}}); err != nil {
		t.Fatal(err)
	}
	// Reprocessing live endpoint a must drop archived pair.
	if err := database.MarkTrackProcessed(aID, []int64{7, 8}, "a.mp3", 5, 0, 0, "mp3", "", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := database.MarkBatchRestored("batch-1", []TrashEntry{entry}, "2026-01-02T00:00:00+00:00"); err != nil {
		t.Fatal(err)
	}
	pairs, _ := database.FalsePositivePairs()
	if len(pairs) != 0 {
		t.Fatalf("reprocessed endpoint should drop archive, got %v", pairs)
	}
	// Failed mark also invalidates archive for that track.
	if _, err := database.AddFalsePositives([][2]int64{{aID, bID}}, testNowISO()); err != nil {
		t.Fatal(err)
	}
	entry2 := makeTrashEntry("batch-2", bID, "/music/b.mp3", "b.mp3", []int64{7, 8}, true)
	if err := database.RecordTrashBatch(TrashBatch{BatchID: "batch-2", CreatedAt: testNowISO(), State: "quarantined", LibraryRoot: "/music", TotalBytes: 10, Entries: []TrashEntry{entry2}}); err != nil {
		t.Fatal(err)
	}
	if err := database.MarkTrackFailed(aID, "fpcalc broke"); err != nil {
		t.Fatal(err)
	}
	if err := database.MarkBatchRestored("batch-2", []TrashEntry{entry2}, "2026-01-03T00:00:00+00:00"); err != nil {
		t.Fatal(err)
	}
	pairs, _ = database.FalsePositivePairs()
	if len(pairs) != 0 {
		t.Fatalf("failed endpoint should drop archive, got %v", pairs)
	}
}

func TestFingerprintModeMigrationResetsAndClearsArchive(t *testing.T) {
	database := NewDatabase(filepath.Join(t.TempDir(), "library.db"))
	if err := database.Initialize(); err != nil {
		t.Fatal(err)
	}
	if _, err := database.SyncDiscovered([]DiscoveredFile{discovered("/music/a.mp3", 10, 1.0), discovered("/music/b.mp3", 10, 1.0)}); err != nil {
		t.Fatal(err)
	}
	pending, _ := database.PendingTracks()
	byName := map[string]Track{}
	for _, tr := range pending {
		byName[tr.Filename] = tr
	}
	if err := database.MarkTrackProcessed(byName["a.mp3"].ID, []int64{1, 2}, "a.mp3", 5, 0, 0, "mp3", "", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := database.AddFalsePositives([][2]int64{{byName["a.mp3"].ID, byName["b.mp3"].ID}}, testNowISO()); err != nil {
		t.Fatal(err)
	}
	entry := makeTrashEntry("b1", byName["b.mp3"].ID, "/music/b.mp3", "b.mp3", []int64{1, 2}, true)
	if err := database.RecordTrashBatch(TrashBatch{BatchID: "b1", CreatedAt: testNowISO(), State: "quarantined", LibraryRoot: "/music", TotalBytes: 10, Entries: []TrashEntry{entry}}); err != nil {
		t.Fatal(err)
	}
	if err := database.SetMeta("fingerprint_mode", "120s-capped"); err != nil {
		t.Fatal(err)
	}
	database.Close()
	reloaded := NewDatabase(database.Path())
	if err := reloaded.Initialize(); err != nil {
		t.Fatal(err)
	}
	defer reloaded.Close()
	keeper, _ := reloaded.GetTrack(byName["a.mp3"].ID)
	if keeper == nil || keeper.Processed || len(keeper.Fingerprint) != 0 {
		t.Fatalf("expected processed reset after mode change: %+v", keeper)
	}
	batch, _ := reloaded.GetTrashBatch("b1")
	if batch == nil || len(batch.Entries[0].Fingerprint) != 0 {
		t.Fatalf("expected trash fingerprint reset: %+v", batch)
	}
	if value, _, _ := reloaded.GetMeta("fingerprint_mode"); value != FingerprintMode {
		t.Fatal("fingerprint mode not updated")
	}
}
