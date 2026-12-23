package library

import (
	"os"

	"app/audio"
)

// ScanStore is the persistence subset required by scanning and processing.
type ScanStore interface {
	SyncDiscovered(files []DiscoveredFile) (SyncResult, error)
	PendingTracks() ([]Track, error)
	ProcessedTracks() ([]Track, error)
	FalsePositivePairs() (map[[2]int64]struct{}, error)
	MarkTrackProcessed(trackID int64, fingerprint []int64, filename string, duration float64,
		bitrate int64, sampleRate int64, codec string, title string, artist string, album string) error
	MarkTrackFailed(trackID int64, message string) error
}

// AnalysisStore is the persistence subset required to analyze duplicate groups.
type AnalysisStore interface {
	ProcessedTracks() ([]Track, error)
	FalsePositivePairs() (map[[2]int64]struct{}, error)
}

// ReconcileStore is the persistence subset required by quarantine reconciliation.
type ReconcileStore interface {
	AllTracks() ([]Track, error)
	GetTrashBatch(batchID string) (*TrashBatch, error)
}

// Store is the full persistence contract used by a library service.
type Store interface {
	ScanStore
	AnalysisStore
	ReconcileStore
	AllTracks() ([]Track, error)
	FailedTracks() ([]Track, error)
	GetTrack(trackID int64) (*Track, error)
	TracksByIDs(trackIDs []int64) (map[int64]Track, error)
	CountTracks() (int, error)
	PathsExistingInTracks(paths []string) ([]string, error)
	AddFalsePositives(pairs [][2]int64, createdAt string) (int, error)
	RemoveFalsePositive(trackA int64, trackB int64) (bool, error)
	ListFalsePositives() ([]StoredFalsePositive, error)
	RecordTrashBatch(batch TrashBatch) error
	TrashBatchExists(batchID string) (bool, error)
	ListTrashBatches() ([]TrashBatch, error)
	MarkBatchRestored(batchID string, entries []TrashEntry, restoredAt string) error
	GetMeta(key string) (string, bool, error)
	SetMeta(key string, value string) error
}

// Package-level seams mirror the V1 behavior of monkeypatching audio helpers
// in tests. Production code always uses the real implementations.
type fingerprintOpenFileFunc func(*os.File) ([]int64, float64, error)
type probeOpenFileFunc func(*os.File) (audio.Metadata, error)

var (
	fingerprintOpenFile fingerprintOpenFileFunc = audio.FingerprintOpenFile
	probeOpenFile       probeOpenFileFunc       = audio.ProbeOpenFile
)

// analyzeDatabase is a variable so tests can inject post-commit analysis
// failures exactly like the V1 regression suite.
var analyzeDatabase = AnalyzeDatabase

// runScanHook is assigned by scanner.go; it is a package variable to allow
// deterministic scan failure/panic tests.
var runScanHook func(ScanStore, string, func(ScanProgress), *RootIdentity) (ScanOutcome, error) = RunScan
