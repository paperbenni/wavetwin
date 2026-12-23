package library

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	_ "modernc.org/sqlite"
)

const SchemaVersion = 3

// Database is the SQLite store for one library. It keeps schema and
// migrations compatible with Wave Twin V1 database files.
type Database struct {
	path  string
	sqlDB *sql.DB
}

// NewDatabase returns a Database handle for path. Call Initialize before use.
func NewDatabase(path string) *Database {
	return &Database{path: expandHome(path)}
}

// Path returns the database file path.
func (db *Database) Path() string { return db.path }

// Close closes the underlying connection pool.
func (db *Database) Close() error {
	if db.sqlDB == nil {
		return nil
	}
	err := db.sqlDB.Close()
	db.sqlDB = nil
	if err != nil {
		return databaseError("Could not close library database "+db.path+": "+err.Error(), err)
	}
	return nil
}

func expandHome(path string) string {
	if path == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
		return path
	}
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

func sqliteDSN(path string) string {
	// file: URI keeps spaces and special characters safe while applying the
	// per-connection pragmas and acquiring write locks up front.
	escaped := (&url.URL{Path: path}).EscapedPath()
	if !strings.HasPrefix(escaped, "/") {
		escaped = "/" + escaped
	}
	return "file:" + escaped + "?_pragma=busy_timeout(10000)&_pragma=foreign_keys(1)&_txlock=immediate"
}

var schemaStatements = []string{
	`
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
	)`,
	`
	CREATE TABLE IF NOT EXISTS false_positives (
		track_a INTEGER NOT NULL REFERENCES tracks(id) ON DELETE CASCADE,
		track_b INTEGER NOT NULL REFERENCES tracks(id) ON DELETE CASCADE,
		created_at TEXT NOT NULL,
		PRIMARY KEY (track_a, track_b),
		CHECK (track_a < track_b)
	)`,
	`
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
	)`,
	`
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
	)`,
	`
	CREATE TABLE IF NOT EXISTS archived_false_positives (
		track_a INTEGER NOT NULL,
		track_b INTEGER NOT NULL,
		path_a TEXT NOT NULL,
		path_b TEXT NOT NULL,
		created_at TEXT NOT NULL,
		PRIMARY KEY (track_a, track_b)
	)`,
	`
	CREATE TABLE IF NOT EXISTS meta (
		key TEXT PRIMARY KEY,
		value TEXT NOT NULL
	)`,
}

// Initialize creates or migrates the schema. Safe to call on every startup.
func (db *Database) Initialize() error {
	absolute, err := filepath.Abs(db.path)
	if err == nil {
		db.path = absolute
	}
	if err := os.MkdirAll(filepath.Dir(db.path), 0o755); err != nil {
		return databaseError(fmt.Sprintf("Could not open library database %s: %v", db.path, err), err)
	}
	conn, err := sql.Open("sqlite", sqliteDSN(db.path))
	if err != nil {
		return databaseError(fmt.Sprintf("Could not open library database %s: %v", db.path, err), err)
	}
	conn.SetMaxOpenConns(4)
	conn.SetMaxIdleConns(4)
	fail := func(err error) error {
		conn.Close()
		return databaseError(fmt.Sprintf("Could not open library database %s: %v", db.path, err), err)
	}
	var journalMode string
	if err := conn.QueryRow("PRAGMA journal_mode = WAL").Scan(&journalMode); err != nil {
		return fail(err)
	}
	tx, err := conn.BeginTx(context.Background(), nil)
	if err != nil {
		return fail(err)
	}
	rollback := func(err error) error {
		tx.Rollback()
		conn.Close()
		return databaseError(fmt.Sprintf("Could not open library database %s: %v", db.path, err), err)
	}
	for _, statement := range schemaStatements {
		if _, err := tx.Exec(statement); err != nil {
			return rollback(err)
		}
	}
	columns, err := tableColumns(tx, "tracks")
	if err != nil {
		return rollback(err)
	}
	for _, col := range []struct{ name, definition string }{
		{"title", "TEXT NOT NULL DEFAULT ''"},
		{"artist", "TEXT NOT NULL DEFAULT ''"},
		{"album", "TEXT NOT NULL DEFAULT ''"},
		{"error", "TEXT"},
	} {
		if !columns[col.name] {
			if _, err := tx.Exec("ALTER TABLE tracks ADD COLUMN " + col.name + " " + col.definition); err != nil {
				return rollback(err)
			}
		}
	}
	if _, err := tx.Exec(`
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
	`); err != nil {
		return rollback(err)
	}
	if err := migrateFingerprintMode(tx); err != nil {
		return rollback(err)
	}
	if err := migrateFingerprints(tx); err != nil {
		return rollback(err)
	}
	if err := migrateTrashEntries(tx); err != nil {
		return rollback(err)
	}
	if err := migrateArchivedFalsePositives(tx); err != nil {
		return rollback(err)
	}
	if _, err := tx.Exec(
		"INSERT INTO meta (key, value) VALUES ('schema_version', ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value",
		strconv.Itoa(SchemaVersion),
	); err != nil {
		return rollback(err)
	}
	if err := tx.Commit(); err != nil {
		conn.Close()
		return databaseError(fmt.Sprintf("Could not open library database %s: %v", db.path, err), err)
	}
	db.sqlDB = conn
	return nil
}

func tableColumns(tx *sql.Tx, table string) (map[string]bool, error) {
	rows, err := tx.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns := map[string]bool{}
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt any
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return nil, err
		}
		columns[name] = true
	}
	return columns, rows.Err()
}

func migrateFingerprintMode(tx *sql.Tx) error {
	var stored string
	err := tx.QueryRow("SELECT value FROM meta WHERE key = 'fingerprint_mode'").Scan(&stored)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil && stored == FingerprintMode {
		return nil
	}
	if _, err := tx.Exec("UPDATE tracks SET processed = 0, fingerprint = '', error = NULL"); err != nil {
		return err
	}
	if _, err := tx.Exec("UPDATE trash_entries SET fingerprint = ''"); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM archived_false_positives"); err != nil {
		return err
	}
	_, err = tx.Exec(
		"INSERT INTO meta (key, value) VALUES ('fingerprint_mode', ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value",
		FingerprintMode,
	)
	return err
}

func migrateFingerprints(tx *sql.Tx) error {
	rows, err := tx.Query("SELECT id, fingerprint, processed FROM tracks WHERE processed = 1")
	if err != nil {
		return err
	}
	type rowData struct {
		id          int64
		fingerprint sql.NullString
	}
	var invalid []int64
	for rows.Next() {
		var id int64
		var fp sql.NullString
		var processed int
		if err := rows.Scan(&id, &fp, &processed); err != nil {
			rows.Close()
			return err
		}
		valid := false
		if fp.Valid {
			parsed, err := parseFingerprintText(fp.String)
			if err == nil && len(parsed) > 0 {
				valid = true
			}
		}
		if !valid {
			invalid = append(invalid, id)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, id := range invalid {
		if _, err := tx.Exec("UPDATE tracks SET processed = 0, fingerprint = '', error = NULL WHERE id = ?", id); err != nil {
			return err
		}
		if err := invalidateArchivedForTrack(tx, id); err != nil {
			return err
		}
	}
	return nil
}

func migrateTrashEntries(tx *sql.Tx) error {
	columns, err := tableColumns(tx, "trash_entries")
	if err != nil {
		return err
	}
	if !columns["metadata_fresh"] {
		if _, err := tx.Exec("ALTER TABLE trash_entries ADD COLUMN metadata_fresh INTEGER NOT NULL DEFAULT 0"); err != nil {
			return err
		}
	}
	return nil
}

func migrateArchivedFalsePositives(tx *sql.Tx) error {
	columns, err := tableColumns(tx, "archived_false_positives")
	if err != nil {
		return err
	}
	if len(columns) == 0 || !columns["batch_id"] {
		return nil
	}
	if _, err := tx.Exec("ALTER TABLE archived_false_positives RENAME TO archived_false_positives_legacy"); err != nil {
		return err
	}
	if _, err := tx.Exec(`
		CREATE TABLE archived_false_positives (
			track_a INTEGER NOT NULL,
			track_b INTEGER NOT NULL,
			path_a TEXT NOT NULL,
			path_b TEXT NOT NULL,
			created_at TEXT NOT NULL,
			PRIMARY KEY (track_a, track_b)
		)`); err != nil {
		return err
	}
	if _, err := tx.Exec(`
		INSERT OR IGNORE INTO archived_false_positives
			(track_a, track_b, path_a, path_b, created_at)
		SELECT track_a, track_b, path_a, path_b, created_at
		FROM archived_false_positives_legacy
		ORDER BY id`); err != nil {
		return err
	}
	_, err = tx.Exec("DROP TABLE archived_false_positives_legacy")
	return err
}

func fingerprintToText(fingerprint []int64) string {
	if len(fingerprint) == 0 {
		return ""
	}
	parts := make([]string, len(fingerprint))
	for i, value := range fingerprint {
		parts[i] = strconv.FormatInt(value, 10)
	}
	return strings.Join(parts, ",")
}

func parseFingerprintText(text string) ([]int64, error) {
	if text == "" {
		return nil, nil
	}
	var values []int64
	parts := strings.Split(text, ",")
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}
		value, err := strconv.ParseInt(trimmed, 10, 64)
		if err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	if values == nil {
		values = []int64{}
	}
	return values, nil
}

// FingerprintToText serializes fingerprint integers for SQLite.
func FingerprintToText(fingerprint []int64) string { return fingerprintToText(fingerprint) }

// ParseFingerprintText parses a CSV fingerprint from SQLite storage.
func ParseFingerprintText(text string) ([]int64, error) { return parseFingerprintText(text) }

func (db *Database) handle() (*sql.DB, error) {
	if db.sqlDB == nil {
		return nil, databaseError("Could not open library database "+db.path+": database is not initialized", nil)
	}
	return db.sqlDB, nil
}

const trackColumns = "id, path, filename, size, mtime, duration, fingerprint, bitrate, sample_rate, codec, processed, error, title, artist, album"

type rowScanner interface {
	Scan(dest ...any) error
}

func scanTrack(scanner rowScanner) (Track, error) {
	var id int64
	var path, filename, fpText, codec, title, artist, album, errorText sql.NullString
	var size, bitrate, sampleRate, processed sql.NullInt64
	var mtimeF, durationF sql.NullFloat64
	if err := scanner.Scan(
		&id, &path, &filename, &size, &mtimeF, &durationF, &fpText,
		&bitrate, &sampleRate, &codec, &processed, &errorText, &title, &artist, &album,
	); err != nil {
		return Track{}, err
	}
	parsed, err := parseFingerprintText(fpText.String)
	if err != nil {
		return Track{}, databaseError(fmt.Sprintf("Stored fingerprint for track %d is invalid.", id), err)
	}
	codecText := "unknown"
	if codec.Valid {
		codecText = codec.String
	}
	var errorPtr *string
	if errorText.Valid {
		value := errorText.String
		errorPtr = &value
	}
	return Track{
		ID:          id,
		Path:        path.String,
		Filename:    filename.String,
		Size:        size.Int64,
		Mtime:       mtimeF.Float64,
		Duration:    durationF.Float64,
		Fingerprint: parsed,
		Bitrate:     bitrate.Int64,
		SampleRate:  sampleRate.Int64,
		Codec:       codecText,
		Title:       title.String,
		Artist:      artist.String,
		Album:       album.String,
		Processed:   processed.Int64 != 0,
		Error:       errorPtr,
	}, nil
}

const trashEntryColumns = "batch_id, original_track_id, original_path, relative_path, filename, size, mtime, duration, fingerprint, bitrate, sample_rate, codec, title, artist, album, metadata_fresh"

func scanTrashEntry(scanner rowScanner) (TrashEntry, error) {
	var batchID, originalPath, relativePath, filename, codec, title, artist, album, fpText sql.NullString
	var originalID, size, bitrate, sampleRate, freshInt sql.NullInt64
	var mtimeF, durationF sql.NullFloat64
	if err := scanner.Scan(
		&batchID, &originalID, &originalPath, &relativePath, &filename, &size, &mtimeF,
		&durationF, &fpText, &bitrate, &sampleRate, &codec, &title, &artist, &album, &freshInt,
	); err != nil {
		return TrashEntry{}, err
	}
	fp := []int64{}
	if fpText.Valid && fpText.String != "" {
		parsed, err := parseFingerprintText(fpText.String)
		if err != nil {
			return TrashEntry{}, databaseError(fmt.Sprintf("Stored fingerprint for quarantined file %s is invalid.", originalPath.String), err)
		}
		if parsed != nil {
			fp = parsed
		}
	}
	codecText := "unknown"
	if codec.Valid {
		codecText = codec.String
	}
	return TrashEntry{
		BatchID:         batchID.String,
		OriginalTrackID: originalID.Int64,
		OriginalPath:    originalPath.String,
		RelativePath:    relativePath.String,
		Filename:        filename.String,
		Size:            size.Int64,
		Mtime:           mtimeF.Float64,
		Duration:        durationF.Float64,
		Fingerprint:     fp,
		Bitrate:         bitrate.Int64,
		SampleRate:      sampleRate.Int64,
		Codec:           codecText,
		Title:           title.String,
		Artist:          artist.String,
		Album:           album.String,
		MetadataFresh:   freshInt.Int64 != 0,
	}, nil
}

func queryTracks(db *sql.DB, query string, args ...any) ([]Track, error) {
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tracks []Track
	for rows.Next() {
		track, err := scanTrack(rows)
		if err != nil {
			return nil, err
		}
		tracks = append(tracks, track)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return tracks, nil
}

// SyncDiscovered updates tracks for a discovery walk: add, mark changed, prune.
func (db *Database) SyncDiscovered(files []DiscoveredFile) (SyncResult, error) {
	return db.SyncDiscoveredWithPrune(files, true)
}

// SyncDiscoveredWithPrune updates tracks for a discovery walk. When prune is
// false, tracks absent from files are kept so an incomplete walk cannot delete
// entries hidden by unreadable folders.
func (db *Database) SyncDiscoveredWithPrune(files []DiscoveredFile, prune bool) (SyncResult, error) {
	handle, err := db.handle()
	if err != nil {
		return SyncResult{}, err
	}
	order := make([]string, 0, len(files))
	discovered := map[string]DiscoveredFile{}
	for _, file := range files {
		if _, exists := discovered[file.Path]; !exists {
			order = append(order, file.Path)
		}
		discovered[file.Path] = file
	}
	tx, err := handle.BeginTx(context.Background(), nil)
	if err != nil {
		return SyncResult{}, databaseError("Could not update tracks: "+err.Error(), err)
	}
	defer tx.Rollback()
	rows, err := tx.Query("SELECT id, path, size, mtime FROM tracks")
	if err != nil {
		return SyncResult{}, databaseError("Could not update tracks: "+err.Error(), err)
	}
	type existingRow struct {
		id    int64
		path  string
		size  int64
		mtime float64
	}
	existing := map[string]existingRow{}
	existingOrder := []string{}
	for rows.Next() {
		var row existingRow
		if err := rows.Scan(&row.id, &row.path, &row.size, &row.mtime); err != nil {
			rows.Close()
			return SyncResult{}, databaseError("Could not update tracks: "+err.Error(), err)
		}
		existing[row.path] = row
		existingOrder = append(existingOrder, row.path)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return SyncResult{}, databaseError("Could not update tracks: "+err.Error(), err)
	}
	rows.Close()
	result := SyncResult{}
	for _, path := range order {
		found := discovered[path]
		row, ok := existing[path]
		if !ok {
			if _, err := tx.Exec(
				"INSERT INTO tracks (path, filename, size, mtime, processed) VALUES (?, ?, ?, ?, 0)",
				found.Path, found.Filename, found.Size, found.Mtime,
			); err != nil {
				return SyncResult{}, databaseError("Could not update tracks: "+err.Error(), err)
			}
			result.Added++
			continue
		}
		if row.size != found.Size || row.mtime != found.Mtime {
			if _, err := tx.Exec("DELETE FROM false_positives WHERE track_a = ? OR track_b = ?", row.id, row.id); err != nil {
				return SyncResult{}, databaseError("Could not update tracks: "+err.Error(), err)
			}
			if _, err := tx.Exec(
				"DELETE FROM archived_false_positives WHERE track_a = ? OR track_b = ? OR path_a = ? OR path_b = ?",
				row.id, row.id, path, path,
			); err != nil {
				return SyncResult{}, databaseError("Could not update tracks: "+err.Error(), err)
			}
			if _, err := tx.Exec(
				"UPDATE tracks SET filename = ?, size = ?, mtime = ?, processed = 0, error = NULL, "+
					"fingerprint = '', duration = 0, bitrate = 0, sample_rate = 0, codec = 'unknown', "+
					"title = '', artist = '', album = '' WHERE id = ?",
				found.Filename, found.Size, found.Mtime, row.id,
			); err != nil {
				return SyncResult{}, databaseError("Could not update tracks: "+err.Error(), err)
			}
			result.Changed++
		}
	}
	for _, path := range existingOrder {
		if !prune {
			break
		}
		if _, ok := discovered[path]; ok {
			continue
		}
		row := existing[path]
		if _, err := tx.Exec("DELETE FROM false_positives WHERE track_a = ? OR track_b = ?", row.id, row.id); err != nil {
			return SyncResult{}, databaseError("Could not update tracks: "+err.Error(), err)
		}
		if _, err := tx.Exec(
			"DELETE FROM archived_false_positives WHERE track_a = ? OR track_b = ? OR path_a = ? OR path_b = ?",
			row.id, row.id, path, path,
		); err != nil {
			return SyncResult{}, databaseError("Could not update tracks: "+err.Error(), err)
		}
		if _, err := tx.Exec("DELETE FROM tracks WHERE path = ?", path); err != nil {
			return SyncResult{}, databaseError("Could not update tracks: "+err.Error(), err)
		}
		result.Pruned++
	}
	if err := tx.Commit(); err != nil {
		return SyncResult{}, databaseError("Could not update tracks: "+err.Error(), err)
	}
	return result, nil
}

// AllTracks returns every track ordered by path.
func (db *Database) AllTracks() ([]Track, error) {
	handle, err := db.handle()
	if err != nil {
		return nil, err
	}
	tracks, err := queryTracks(handle, "SELECT "+trackColumns+" FROM tracks ORDER BY path")
	if err != nil {
		var de *Error
		if errors.As(err, &de) {
			return nil, err
		}
		return nil, databaseError("Could not read tracks: "+err.Error(), err)
	}
	if tracks == nil {
		tracks = []Track{}
	}
	return tracks, nil
}

// ProcessedTracks returns processed tracks with a fingerprint, ordered by duration and id.
func (db *Database) ProcessedTracks() ([]Track, error) {
	handle, err := db.handle()
	if err != nil {
		return nil, err
	}
	tracks, err := queryTracks(handle, "SELECT "+trackColumns+" FROM tracks WHERE processed = 1 ORDER BY duration, id")
	if err != nil {
		var de *Error
		if errors.As(err, &de) {
			return nil, err
		}
		return nil, databaseError("Could not read processed tracks: "+err.Error(), err)
	}
	out := make([]Track, 0, len(tracks))
	for _, track := range tracks {
		if track.Processed && len(track.Fingerprint) > 0 {
			out = append(out, track)
		}
	}
	return out, nil
}

// PendingTracks returns unprocessed tracks ordered by path.
func (db *Database) PendingTracks() ([]Track, error) {
	handle, err := db.handle()
	if err != nil {
		return nil, err
	}
	tracks, err := queryTracks(handle, "SELECT "+trackColumns+" FROM tracks WHERE processed = 0 ORDER BY path")
	if err != nil {
		var de *Error
		if errors.As(err, &de) {
			return nil, err
		}
		return nil, databaseError("Could not read pending tracks: "+err.Error(), err)
	}
	if tracks == nil {
		tracks = []Track{}
	}
	return tracks, nil
}

// FailedTracks returns unprocessed tracks whose last attempt recorded an error.
func (db *Database) FailedTracks() ([]Track, error) {
	handle, err := db.handle()
	if err != nil {
		return nil, err
	}
	tracks, err := queryTracks(handle, "SELECT "+trackColumns+" FROM tracks WHERE processed = 0 AND error IS NOT NULL ORDER BY path")
	if err != nil {
		var de *Error
		if errors.As(err, &de) {
			return nil, err
		}
		return nil, databaseError("Could not read failed tracks: "+err.Error(), err)
	}
	if tracks == nil {
		tracks = []Track{}
	}
	return tracks, nil
}

// GetTrack returns a track by id, or nil if absent.
func (db *Database) GetTrack(trackID int64) (*Track, error) {
	handle, err := db.handle()
	if err != nil {
		return nil, err
	}
	tracks, err := queryTracks(handle, "SELECT "+trackColumns+" FROM tracks WHERE id = ?", trackID)
	if err != nil {
		var de *Error
		if errors.As(err, &de) {
			return nil, err
		}
		return nil, databaseError(fmt.Sprintf("Could not read track %d: %v", trackID, err), err)
	}
	if len(tracks) == 0 {
		return nil, nil
	}
	track := tracks[0]
	return &track, nil
}

// TracksByIDs returns existing tracks keyed by id.
func (db *Database) TracksByIDs(trackIDs []int64) (map[int64]Track, error) {
	handle, err := db.handle()
	if err != nil {
		return nil, err
	}
	result := map[int64]Track{}
	wanted := SortedUniqueInt64(trackIDs)
	for offset := 0; offset < len(wanted); offset += 500 {
		end := offset + 500
		if end > len(wanted) {
			end = len(wanted)
		}
		chunk := wanted[offset:end]
		placeholders := make([]string, len(chunk))
		args := make([]any, len(chunk))
		for i, id := range chunk {
			placeholders[i] = "?"
			args[i] = id
		}
		tracks, err := queryTracks(handle, "SELECT "+trackColumns+" FROM tracks WHERE id IN ("+strings.Join(placeholders, ",")+")", args...)
		if err != nil {
			var de *Error
			if errors.As(err, &de) {
				return nil, err
			}
			return nil, databaseError("Could not read tracks: "+err.Error(), err)
		}
		for _, track := range tracks {
			result[track.ID] = track
		}
	}
	return result, nil
}

// CountTracks returns the number of track rows.
func (db *Database) CountTracks() (int, error) {
	handle, err := db.handle()
	if err != nil {
		return 0, err
	}
	var count int
	if err := handle.QueryRow("SELECT COUNT(*) FROM tracks").Scan(&count); err != nil {
		return 0, databaseError("Could not count tracks: "+err.Error(), err)
	}
	return count, nil
}

// PathsExistingInTracks returns the subset of paths present as track rows.
func (db *Database) PathsExistingInTracks(paths []string) ([]string, error) {
	if len(paths) == 0 {
		return []string{}, nil
	}
	handle, err := db.handle()
	if err != nil {
		return nil, err
	}
	found := []string{}
	for offset := 0; offset < len(paths); offset += 500 {
		end := offset + 500
		if end > len(paths) {
			end = len(paths)
		}
		chunk := paths[offset:end]
		placeholders := make([]string, len(chunk))
		args := make([]any, len(chunk))
		for i, path := range chunk {
			placeholders[i] = "?"
			args[i] = path
		}
		rows, err := handle.Query("SELECT path FROM tracks WHERE path IN ("+strings.Join(placeholders, ",")+")", args...)
		if err != nil {
			return nil, databaseError("Could not check existing track paths: "+err.Error(), err)
		}
		for rows.Next() {
			var path string
			if err := rows.Scan(&path); err != nil {
				rows.Close()
				return nil, databaseError("Could not check existing track paths: "+err.Error(), err)
			}
			found = append(found, path)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, databaseError("Could not check existing track paths: "+err.Error(), err)
		}
		rows.Close()
	}
	sort.Strings(found)
	return found, nil
}

func invalidateArchivedForTrack(tx *sql.Tx, trackID int64) error {
	var path string
	err := tx.QueryRow("SELECT path FROM tracks WHERE id = ?", trackID).Scan(&path)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = tx.Exec("DELETE FROM archived_false_positives WHERE track_a = ? OR track_b = ?", trackID, trackID)
		return err
	}
	if err != nil {
		return err
	}
	_, err = tx.Exec(
		"DELETE FROM archived_false_positives WHERE track_a = ? OR track_b = ? OR path_a = ? OR path_b = ?",
		trackID, trackID, path, path,
	)
	return err
}

// MarkTrackProcessed stores fingerprint and metadata for a successfully
// processed track and drops archived false positives for that endpoint.
func (db *Database) MarkTrackProcessed(
	trackID int64,
	fingerprint []int64,
	filename string,
	duration float64,
	bitrate int64,
	sampleRate int64,
	codec string,
	title string,
	artist string,
	album string,
) error {
	handle, err := db.handle()
	if err != nil {
		return err
	}
	tx, err := handle.BeginTx(context.Background(), nil)
	if err != nil {
		return databaseError("Could not save track metadata: "+err.Error(), err)
	}
	defer tx.Rollback()
	result, err := tx.Exec(`
		UPDATE tracks
		SET fingerprint = ?, filename = ?, duration = ?, bitrate = ?,
			sample_rate = ?, codec = ?, title = ?, artist = ?, album = ?,
			processed = 1, error = NULL
		WHERE id = ?`,
		fingerprintToText(fingerprint), filename, duration, bitrate, sampleRate, codec, title, artist, album, trackID,
	)
	if err != nil {
		return databaseError("Could not save track metadata: "+err.Error(), err)
	}
	affected, err := result.RowsAffected()
	if err != nil || affected != 1 {
		return databaseError(fmt.Sprintf("Track %d disappeared while it was being processed.", trackID), err)
	}
	if err := invalidateArchivedForTrack(tx, trackID); err != nil {
		return databaseError("Could not save track metadata: "+err.Error(), err)
	}
	if err := tx.Commit(); err != nil {
		return databaseError("Could not save track metadata: "+err.Error(), err)
	}
	return nil
}

// MarkTrackFailed records a processing error and keeps the track pending.
func (db *Database) MarkTrackFailed(trackID int64, message string) error {
	handle, err := db.handle()
	if err != nil {
		return err
	}
	runes := []rune(message)
	if len(runes) > 1000 {
		message = string(runes[:1000])
	}
	tx, err := handle.BeginTx(context.Background(), nil)
	if err != nil {
		return databaseError("Could not record processing error: "+err.Error(), err)
	}
	defer tx.Rollback()
	result, err := tx.Exec("UPDATE tracks SET processed = 0, fingerprint = '', error = ? WHERE id = ?", message, trackID)
	if err != nil {
		return databaseError("Could not record processing error: "+err.Error(), err)
	}
	affected, err := result.RowsAffected()
	if err != nil || affected != 1 {
		return databaseError(fmt.Sprintf("Track %d disappeared while it was being processed.", trackID), err)
	}
	if err := invalidateArchivedForTrack(tx, trackID); err != nil {
		return databaseError("Could not record processing error: "+err.Error(), err)
	}
	if err := tx.Commit(); err != nil {
		return databaseError("Could not record processing error: "+err.Error(), err)
	}
	return nil
}

// FalsePositivePairs returns excluded pairs in canonical form.
func (db *Database) FalsePositivePairs() (map[[2]int64]struct{}, error) {
	handle, err := db.handle()
	if err != nil {
		return nil, err
	}
	rows, err := handle.Query("SELECT track_a, track_b FROM false_positives")
	if err != nil {
		return nil, databaseError("Could not read false positives: "+err.Error(), err)
	}
	defer rows.Close()
	pairs := map[[2]int64]struct{}{}
	for rows.Next() {
		var a, b int64
		if err := rows.Scan(&a, &b); err != nil {
			return nil, databaseError("Could not read false positives: "+err.Error(), err)
		}
		pairs[[2]int64{a, b}] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, databaseError("Could not read false positives: "+err.Error(), err)
	}
	return pairs, nil
}

// AddFalsePositives inserts canonical pairs, ignoring pairs already present.
func (db *Database) AddFalsePositives(pairs [][2]int64, createdAt string) (int, error) {
	canonicalMap := map[[2]int64]struct{}{}
	for _, pair := range pairs {
		if pair[0] == pair[1] {
			continue
		}
		low, high := pair[0], pair[1]
		if low > high {
			low, high = high, low
		}
		canonicalMap[[2]int64{low, high}] = struct{}{}
	}
	if len(canonicalMap) == 0 {
		return 0, nil
	}
	canonical := make([][2]int64, 0, len(canonicalMap))
	for pair := range canonicalMap {
		canonical = append(canonical, pair)
	}
	sort.Slice(canonical, func(i, j int) bool {
		if canonical[i][0] != canonical[j][0] {
			return canonical[i][0] < canonical[j][0]
		}
		return canonical[i][1] < canonical[j][1]
	})
	handle, err := db.handle()
	if err != nil {
		return 0, err
	}
	tx, err := handle.BeginTx(context.Background(), nil)
	if err != nil {
		return 0, databaseError("Could not mark false positives: "+err.Error(), err)
	}
	defer tx.Rollback()
	inserted := 0
	for _, pair := range canonical {
		result, err := tx.Exec(
			"INSERT OR IGNORE INTO false_positives (track_a, track_b, created_at) VALUES (?, ?, ?)",
			pair[0], pair[1], createdAt,
		)
		if err != nil {
			if strings.Contains(strings.ToUpper(err.Error()), "FOREIGN KEY") {
				return 0, databaseError("Could not mark false positives because a track no longer exists.", err)
			}
			return 0, databaseError("Could not mark false positives: "+err.Error(), err)
		}
		affected, _ := result.RowsAffected()
		inserted += int(affected)
	}
	if err := tx.Commit(); err != nil {
		return 0, databaseError("Could not mark false positives: "+err.Error(), err)
	}
	return inserted, nil
}

// RemoveFalsePositive deletes one canonical false-positive pair.
func (db *Database) RemoveFalsePositive(trackA, trackB int64) (bool, error) {
	if trackA == trackB {
		return false, nil
	}
	first, second := trackA, trackB
	if first > second {
		first, second = second, first
	}
	handle, err := db.handle()
	if err != nil {
		return false, err
	}
	tx, err := handle.BeginTx(context.Background(), nil)
	if err != nil {
		return false, databaseError("Could not remove false positive: "+err.Error(), err)
	}
	defer tx.Rollback()
	result, err := tx.Exec("DELETE FROM false_positives WHERE track_a = ? AND track_b = ?", first, second)
	if err != nil {
		return false, databaseError("Could not remove false positive: "+err.Error(), err)
	}
	affected, _ := result.RowsAffected()
	removed := affected > 0
	if removed {
		if _, err := tx.Exec(
			"DELETE FROM archived_false_positives WHERE (track_a = ? AND track_b = ?) OR (track_a = ? AND track_b = ?)",
			first, second, second, first,
		); err != nil {
			return false, databaseError("Could not remove false positive: "+err.Error(), err)
		}
		rows, err := tx.Query("SELECT id, path FROM tracks WHERE id IN (?, ?)", first, second)
		if err != nil {
			return false, databaseError("Could not remove false positive: "+err.Error(), err)
		}
		paths := map[int64]string{}
		for rows.Next() {
			var id int64
			var path string
			if err := rows.Scan(&id, &path); err != nil {
				rows.Close()
				return false, databaseError("Could not remove false positive: "+err.Error(), err)
			}
			paths[id] = path
		}
		rows.Close()
		pathA, okA := paths[first]
		pathB, okB := paths[second]
		if okA && okB {
			if _, err := tx.Exec(
				"DELETE FROM archived_false_positives WHERE (path_a = ? AND path_b = ?) OR (path_a = ? AND path_b = ?)",
				pathA, pathB, pathB, pathA,
			); err != nil {
				return false, databaseError("Could not remove false positive: "+err.Error(), err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return false, databaseError("Could not remove false positive: "+err.Error(), err)
	}
	return removed, nil
}

// ListFalsePositives returns excluded pairs with track rows, newest first.
func (db *Database) ListFalsePositives() ([]StoredFalsePositive, error) {
	handle, err := db.handle()
	if err != nil {
		return nil, err
	}
	rows, err := handle.Query("SELECT track_a, track_b, created_at FROM false_positives ORDER BY created_at DESC, track_a, track_b")
	if err != nil {
		return nil, databaseError("Could not read false positives: "+err.Error(), err)
	}
	type pairRow struct {
		a, b      int64
		createdAt string
	}
	var pairRows []pairRow
	var ids []int64
	for rows.Next() {
		var row pairRow
		if err := rows.Scan(&row.a, &row.b, &row.createdAt); err != nil {
			rows.Close()
			return nil, databaseError("Could not read false positives: "+err.Error(), err)
		}
		pairRows = append(pairRows, row)
		ids = append(ids, row.a, row.b)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, databaseError("Could not read false positives: "+err.Error(), err)
	}
	rows.Close()
	tracks, err := db.TracksByIDs(ids)
	if err != nil {
		var de *Error
		if errors.As(err, &de) && de.Code == CodeDatabase {
			return nil, databaseError("Could not read false positives: "+err.Error(), err)
		}
		return nil, err
	}
	records := make([]StoredFalsePositive, 0, len(pairRows))
	for _, row := range pairRows {
		first, okA := tracks[row.a]
		second, okB := tracks[row.b]
		if !okA || !okB {
			continue
		}
		records = append(records, StoredFalsePositive{First: first, Second: second, CreatedAt: row.createdAt})
	}
	return records, nil
}

// RecordTrashBatch atomically deletes trashed tracks and records batch/entries.
func (db *Database) RecordTrashBatch(batch TrashBatch) error {
	if len(batch.Entries) == 0 {
		return databaseError("Cannot record an empty quarantine batch.", nil)
	}
	handle, err := db.handle()
	if err != nil {
		return err
	}
	tx, err := handle.BeginTx(context.Background(), nil)
	if err != nil {
		return databaseError("Could not record quarantine batch: "+err.Error(), err)
	}
	defer tx.Rollback()
	wrapped := func(err error) error {
		var de *Error
		if errors.As(err, &de) {
			return err
		}
		return databaseError("Could not record quarantine batch: "+err.Error(), err)
	}
	removedMap := map[int64]struct{}{}
	for _, entry := range batch.Entries {
		removedMap[entry.OriginalTrackID] = struct{}{}
	}
	removedIDs := make([]int64, 0, len(removedMap))
	for id := range removedMap {
		removedIDs = append(removedIDs, id)
	}
	sort.Slice(removedIDs, func(i, j int) bool { return removedIDs[i] < removedIDs[j] })
	pathByID := map[int64]string{}
	queryPaths := func(ids []int64) error {
		for offset := 0; offset < len(ids); offset += 400 {
			end := offset + 400
			if end > len(ids) {
				end = len(ids)
			}
			chunk := ids[offset:end]
			placeholders := make([]string, len(chunk))
			args := make([]any, len(chunk))
			for i, id := range chunk {
				placeholders[i] = "?"
				args[i] = id
			}
			rows, err := tx.Query("SELECT id, path FROM tracks WHERE id IN ("+strings.Join(placeholders, ",")+")", args...)
			if err != nil {
				return err
			}
			for rows.Next() {
				var id int64
				var path string
				if err := rows.Scan(&id, &path); err != nil {
					rows.Close()
					return err
				}
				pathByID[id] = path
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				return err
			}
			rows.Close()
		}
		return nil
	}
	if err := queryPaths(removedIDs); err != nil {
		return wrapped(err)
	}
	type fpRow struct {
		a, b      int64
		createdAt string
	}
	queryPairs := func(chunk []int64) ([]fpRow, error) {
		placeholders := make([]string, len(chunk))
		args := make([]any, 0, len(chunk)*2)
		for i, id := range chunk {
			placeholders[i] = "?"
			args = append(args, id)
		}
		inClause := strings.Join(placeholders, ",")
		query := "SELECT track_a, track_b, created_at FROM false_positives WHERE track_a IN (" + inClause + ") OR track_b IN (" + inClause + ")"
		args = append(args, args...)
		rows, err := tx.Query(query, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var result []fpRow
		for rows.Next() {
			var row fpRow
			if err := rows.Scan(&row.a, &row.b, &row.createdAt); err != nil {
				return nil, err
			}
			result = append(result, row)
		}
		return result, rows.Err()
	}
	pairIDsMap := map[int64]struct{}{}
	var allPairs []fpRow
	for offset := 0; offset < len(removedIDs); offset += 400 {
		end := offset + 400
		if end > len(removedIDs) {
			end = len(removedIDs)
		}
		chunk := removedIDs[offset:end]
		rows, err := queryPairs(chunk)
		if err != nil {
			return wrapped(err)
		}
		for _, row := range rows {
			pairIDsMap[row.a] = struct{}{}
			pairIDsMap[row.b] = struct{}{}
			allPairs = append(allPairs, row)
		}
	}
	missingIDs := []int64{}
	for id := range pairIDsMap {
		if _, ok := pathByID[id]; !ok {
			missingIDs = append(missingIDs, id)
		}
	}
	sort.Slice(missingIDs, func(i, j int) bool { return missingIDs[i] < missingIDs[j] })
	if err := queryPaths(missingIDs); err != nil {
		return wrapped(err)
	}
	seenPairs := map[[2]int64]struct{}{}
	type archivedPair struct {
		a, b, pathA, pathB, createdAt string
		aID, bID                      int64
	}
	var archived []archivedPair
	for _, row := range allPairs {
		pairKey := [2]int64{row.a, row.b}
		if _, seen := seenPairs[pairKey]; seen {
			continue
		}
		seenPairs[pairKey] = struct{}{}
		pathA, okA := pathByID[row.a]
		pathB, okB := pathByID[row.b]
		if !okA || !okB {
			continue
		}
		archived = append(archived, archivedPair{aID: row.a, bID: row.b, pathA: pathA, pathB: pathB, createdAt: row.createdAt})
	}
	for _, entry := range batch.Entries {
		result, err := tx.Exec("DELETE FROM tracks WHERE id = ?", entry.OriginalTrackID)
		if err != nil {
			return wrapped(err)
		}
		affected, _ := result.RowsAffected()
		if affected != 1 {
			return databaseError(fmt.Sprintf("Track %d is no longer in the library.", entry.OriginalTrackID), nil)
		}
	}
	if _, err := tx.Exec(`
		INSERT INTO trash_batches
			(batch_id, created_at, state, library_root, total_bytes, keeper_summary, restored_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		batch.BatchID, batch.CreatedAt, batch.State, batch.LibraryRoot, batch.TotalBytes, batch.KeeperSummary, batch.RestoredAt,
	); err != nil {
		return wrapped(err)
	}
	for _, pair := range archived {
		if _, err := tx.Exec(
			"INSERT OR IGNORE INTO archived_false_positives (track_a, track_b, path_a, path_b, created_at) VALUES (?, ?, ?, ?, ?)",
			pair.aID, pair.bID, pair.pathA, pair.pathB, pair.createdAt,
		); err != nil {
			return wrapped(err)
		}
	}
	for _, entry := range batch.Entries {
		fresh := 0
		if entry.MetadataFresh {
			fresh = 1
		}
		if _, err := tx.Exec(`
			INSERT INTO trash_entries
				(batch_id, original_track_id, original_path, relative_path,
				 filename, size, mtime, duration, fingerprint, bitrate,
				 sample_rate, codec, title, artist, album, metadata_fresh)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			entry.BatchID, entry.OriginalTrackID, entry.OriginalPath, entry.RelativePath,
			entry.Filename, entry.Size, entry.Mtime, entry.Duration, fingerprintToText(entry.Fingerprint),
			entry.Bitrate, entry.SampleRate, entry.Codec, entry.Title, entry.Artist, entry.Album, fresh,
		); err != nil {
			return wrapped(err)
		}
	}
	if err := tx.Commit(); err != nil {
		return databaseError("Could not record quarantine batch: "+err.Error(), err)
	}
	return nil
}

// TrashBatchExists reports whether a batch id is already recorded.
func (db *Database) TrashBatchExists(batchID string) (bool, error) {
	handle, err := db.handle()
	if err != nil {
		return false, err
	}
	var one int
	err = handle.QueryRow("SELECT 1 FROM trash_batches WHERE batch_id = ?", batchID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, databaseError(fmt.Sprintf("Could not check quarantine batch %s: %v", batchID, err), err)
	}
	return true, nil
}

func entriesForBatchTx(tx *sql.Tx, batchID string) ([]TrashEntry, error) {
	rows, err := tx.Query("SELECT "+trashEntryColumns+" FROM trash_entries WHERE batch_id = ? ORDER BY id", batchID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	entries := []TrashEntry{}
	for rows.Next() {
		entry, err := scanTrashEntry(rows)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return entries, nil
}

// GetTrashBatch returns one quarantine batch with its entries.
func (db *Database) GetTrashBatch(batchID string) (*TrashBatch, error) {
	handle, err := db.handle()
	if err != nil {
		return nil, err
	}
	var createdAt, state, libraryRoot, keeperSummary string
	var totalBytes int64
	var restoredAt sql.NullString
	err = handle.QueryRow(
		"SELECT batch_id, created_at, state, library_root, total_bytes, keeper_summary, restored_at FROM trash_batches WHERE batch_id = ?",
		batchID,
	).Scan(&batchID, &createdAt, &state, &libraryRoot, &totalBytes, &keeperSummary, &restoredAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, databaseError(fmt.Sprintf("Could not read quarantine batch %s: %v", batchID, err), err)
	}
	rows, err := handle.Query("SELECT "+trashEntryColumns+" FROM trash_entries WHERE batch_id = ? ORDER BY id", batchID)
	if err != nil {
		return nil, databaseError(fmt.Sprintf("Could not read quarantine batch %s: %v", batchID, err), err)
	}
	entries := []TrashEntry{}
	for rows.Next() {
		entry, err := scanTrashEntry(rows)
		if err != nil {
			rows.Close()
			var de *Error
			if errors.As(err, &de) {
				return nil, err
			}
			return nil, databaseError(fmt.Sprintf("Could not read quarantine batch %s: %v", batchID, err), err)
		}
		entries = append(entries, entry)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, databaseError(fmt.Sprintf("Could not read quarantine batch %s: %v", batchID, err), err)
	}
	rows.Close()
	var restored *string
	if restoredAt.Valid {
		value := restoredAt.String
		restored = &value
	}
	return &TrashBatch{
		BatchID:       batchID,
		CreatedAt:     createdAt,
		State:         state,
		LibraryRoot:   libraryRoot,
		TotalBytes:    totalBytes,
		KeeperSummary: keeperSummary,
		RestoredAt:    restored,
		Entries:       entries,
	}, nil
}

// ListTrashBatches returns all quarantine batches newest first.
func (db *Database) ListTrashBatches() ([]TrashBatch, error) {
	handle, err := db.handle()
	if err != nil {
		return nil, err
	}
	batchRows, err := handle.Query("SELECT batch_id, created_at, state, library_root, total_bytes, keeper_summary, restored_at FROM trash_batches ORDER BY created_at DESC, id DESC")
	if err != nil {
		return nil, databaseError("Could not list quarantine batches: "+err.Error(), err)
	}
	type batchRow struct {
		batchID, createdAt, state, libraryRoot, keeperSummary string
		totalBytes                                            int64
		restoredAt                                            sql.NullString
	}
	var batches []batchRow
	for batchRows.Next() {
		var row batchRow
		if err := batchRows.Scan(&row.batchID, &row.createdAt, &row.state, &row.libraryRoot, &row.totalBytes, &row.keeperSummary, &row.restoredAt); err != nil {
			batchRows.Close()
			return nil, databaseError("Could not list quarantine batches: "+err.Error(), err)
		}
		batches = append(batches, row)
	}
	if err := batchRows.Err(); err != nil {
		batchRows.Close()
		return nil, databaseError("Could not list quarantine batches: "+err.Error(), err)
	}
	batchRows.Close()
	entriesByBatch := map[string][]TrashEntry{}
	entryRows, err := handle.Query("SELECT " + trashEntryColumns + " FROM trash_entries ORDER BY id")
	if err != nil {
		return nil, databaseError("Could not list quarantine batches: "+err.Error(), err)
	}
	for entryRows.Next() {
		entry, err := scanTrashEntry(entryRows)
		if err != nil {
			entryRows.Close()
			var de *Error
			if errors.As(err, &de) {
				return nil, err
			}
			return nil, databaseError("Could not list quarantine batches: "+err.Error(), err)
		}
		entriesByBatch[entry.BatchID] = append(entriesByBatch[entry.BatchID], entry)
	}
	if err := entryRows.Err(); err != nil {
		entryRows.Close()
		return nil, databaseError("Could not list quarantine batches: "+err.Error(), err)
	}
	entryRows.Close()
	result := make([]TrashBatch, 0, len(batches))
	for _, row := range batches {
		var restored *string
		if row.restoredAt.Valid {
			value := row.restoredAt.String
			restored = &value
		}
		entries := entriesByBatch[row.batchID]
		if entries == nil {
			entries = []TrashEntry{}
		}
		result = append(result, TrashBatch{
			BatchID:       row.batchID,
			CreatedAt:     row.createdAt,
			State:         row.state,
			LibraryRoot:   row.libraryRoot,
			TotalBytes:    row.totalBytes,
			KeeperSummary: row.keeperSummary,
			RestoredAt:    restored,
			Entries:       entries,
		})
	}
	return result, nil
}

// MarkBatchRestored atomically re-inserts restored tracks, reactivates the
// archived false-positive pairs whose endpoints are both live, and marks the
// batch restored.
func (db *Database) MarkBatchRestored(batchID string, entries []TrashEntry, restoredAt string) error {
	handle, err := db.handle()
	if err != nil {
		return err
	}
	tx, err := handle.BeginTx(context.Background(), nil)
	if err != nil {
		return databaseError("Could not record restored tracks: "+err.Error(), err)
	}
	defer tx.Rollback()
	wrapped := func(err error) error {
		var de *Error
		if errors.As(err, &de) {
			return err
		}
		return databaseError("Could not record restored tracks: "+err.Error(), err)
	}
	var state string
	err = tx.QueryRow("SELECT state FROM trash_batches WHERE batch_id = ?", batchID).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		return databaseError("Quarantine batch is no longer recorded.", nil)
	}
	if err != nil {
		return wrapped(err)
	}
	if state != "quarantined" {
		return databaseError("This quarantine batch has already been restored.", nil)
	}
	type restoredEndpoint struct {
		newID int64
		path  string
		valid bool
	}
	restoredEndpoints := map[int64]restoredEndpoint{}
	for _, entry := range entries {
		var conflictID int64
		err := tx.QueryRow("SELECT id FROM tracks WHERE path = ?", entry.OriginalPath).Scan(&conflictID)
		if err == nil {
			return databaseError("A track with this path is already in the library: "+entry.OriginalPath, nil)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return wrapped(err)
		}
		var takenID int64
		err = tx.QueryRow("SELECT id FROM tracks WHERE id = ?", entry.OriginalTrackID).Scan(&takenID)
		idTaken := err == nil
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return wrapped(err)
		}
		hasFingerprint := len(entry.Fingerprint) > 0
		freshlyProcessed := hasFingerprint && entry.MetadataFresh
		processed := 0
		if freshlyProcessed {
			processed = 1
		}
		var newID int64
		if idTaken {
			result, err := tx.Exec(`
				INSERT INTO tracks
					(path, filename, size, mtime, duration, fingerprint, bitrate,
					 sample_rate, codec, processed, error, title, artist, album)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				entry.OriginalPath, entry.Filename, entry.Size, entry.Mtime, entry.Duration,
				fingerprintToText(entry.Fingerprint), entry.Bitrate, entry.SampleRate, entry.Codec,
				processed, nil, entry.Title, entry.Artist, entry.Album,
			)
			if err != nil {
				return wrapped(err)
			}
			lastID, err := result.LastInsertId()
			if err != nil {
				return wrapped(err)
			}
			newID = lastID
		} else {
			_, err := tx.Exec(`
				INSERT INTO tracks
					(id, path, filename, size, mtime, duration, fingerprint, bitrate,
					 sample_rate, codec, processed, error, title, artist, album)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				entry.OriginalTrackID, entry.OriginalPath, entry.Filename, entry.Size, entry.Mtime,
				entry.Duration, fingerprintToText(entry.Fingerprint), entry.Bitrate, entry.SampleRate,
				entry.Codec, processed, nil, entry.Title, entry.Artist, entry.Album,
			)
			if err != nil {
				return wrapped(err)
			}
			newID = entry.OriginalTrackID
		}
		restoredEndpoints[entry.OriginalTrackID] = restoredEndpoint{newID: newID, path: entry.OriginalPath, valid: hasFingerprint}
	}
	liveEndpoint := func(originalID int64, path string) (int64, bool) {
		if restored, ok := restoredEndpoints[originalID]; ok {
			if restored.valid && restored.path == path {
				return restored.newID, true
			}
			return 0, false
		}
		var id int64
		var fpText sql.NullString
		err := tx.QueryRow("SELECT id, fingerprint FROM tracks WHERE path = ?", path).Scan(&id, &fpText)
		if errors.Is(err, sql.ErrNoRows) {
			var rowPath string
			var fpText2 sql.NullString
			err = tx.QueryRow("SELECT id, path, fingerprint FROM tracks WHERE id = ?", originalID).Scan(&id, &rowPath, &fpText2)
			if errors.Is(err, sql.ErrNoRows) {
				return 0, false
			}
			if err != nil || rowPath != path {
				return 0, false
			}
			fpText = fpText2
		} else if err != nil {
			return 0, false
		}
		if !fpText.Valid {
			return 0, false
		}
		parsed, err := parseFingerprintText(fpText.String)
		if err != nil || len(parsed) == 0 {
			return 0, false
		}
		return id, true
	}
	archivedRows, err := tx.Query("SELECT track_a, track_b, path_a, path_b, created_at FROM archived_false_positives ORDER BY track_a, track_b")
	if err != nil {
		return wrapped(err)
	}
	type archivedRow struct {
		a, b         int64
		pathA, pathB string
		createdAt    string
	}
	var archived []archivedRow
	for archivedRows.Next() {
		var row archivedRow
		if err := archivedRows.Scan(&row.a, &row.b, &row.pathA, &row.pathB, &row.createdAt); err != nil {
			archivedRows.Close()
			return wrapped(err)
		}
		archived = append(archived, row)
	}
	if err := archivedRows.Err(); err != nil {
		archivedRows.Close()
		return wrapped(err)
	}
	archivedRows.Close()
	for _, row := range archived {
		first, okA := liveEndpoint(row.a, row.pathA)
		second, okB := liveEndpoint(row.b, row.pathB)
		if !okA || !okB || first == second {
			continue
		}
		low, high := first, second
		if low > high {
			low, high = high, low
		}
		if _, err := tx.Exec(
			"INSERT OR IGNORE INTO false_positives (track_a, track_b, created_at) VALUES (?, ?, ?)",
			low, high, row.createdAt,
		); err != nil {
			return wrapped(err)
		}
	}
	result, err := tx.Exec(
		"UPDATE trash_batches SET state = 'restored', restored_at = ? WHERE batch_id = ? AND state = 'quarantined'",
		restoredAt, batchID,
	)
	if err != nil {
		return wrapped(err)
	}
	affected, _ := result.RowsAffected()
	if affected != 1 {
		return databaseError("Could not update the quarantine batch state.", nil)
	}
	if err := tx.Commit(); err != nil {
		return databaseError("Could not record restored tracks: "+err.Error(), err)
	}
	return nil
}

// GetMeta reads a metadata value. The boolean reports presence.
func (db *Database) GetMeta(key string) (string, bool, error) {
	handle, err := db.handle()
	if err != nil {
		return "", false, err
	}
	var value string
	err = handle.QueryRow("SELECT value FROM meta WHERE key = ?", key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, databaseError("Could not read database metadata: "+err.Error(), err)
	}
	return value, true, nil
}

// SetMeta writes a metadata value.
func (db *Database) SetMeta(key string, value string) error {
	handle, err := db.handle()
	if err != nil {
		return err
	}
	_, err = handle.Exec(
		"INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value",
		key, value,
	)
	if err != nil {
		return databaseError("Could not write database metadata: "+err.Error(), err)
	}
	return nil
}

// Ensure interface compliance at compile time.
var _ Store = (*Database)(nil)
