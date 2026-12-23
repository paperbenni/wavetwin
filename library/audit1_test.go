package library

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"app/audio"
)

func recoverPanic(fn func()) (recovered any) {
	defer func() { recovered = recover() }()
	fn()
	return nil
}

func reloadLibrary(t *testing.T, dataDir, libraryID string) (*Manager, *Service) {
	t.Helper()
	manager, err := NewManager(dataDir)
	if err != nil {
		t.Fatalf("reload manager: %v", err)
	}
	t.Cleanup(manager.Close)
	service, err := manager.GetLibrary(libraryID)
	if err != nil {
		t.Fatalf("reload library: %v", err)
	}
	if service == nil {
		t.Fatal("reloaded library missing")
	}
	return manager, service
}

func swapRootWithSymlink(t *testing.T, root, backup, outside string) {
	t.Helper()
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(root, backup); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, root); err != nil {
		t.Fatal(err)
	}
}

func TestFreshConfirmationUsesFullLengthFingerprints(t *testing.T) {
	useRealAudio(t)
	manager, _ := testManager(t)
	root := filepath.Join(t.TempDir(), "music")
	service, ids := seedLibrary(t, manager, root, []seedSpec{
		{Relative: "keeper.flac", Fingerprint: testFP, Duration: 10, Bitrate: 320000, SampleRate: 96000, Codec: "flac"},
		{Relative: "copy2.ogg", Fingerprint: testFP, Duration: 10, Bitrate: 128000, SampleRate: 44100, Codec: "ogg"},
	})
	writeSignatureWAV(t, filepath.Join(service.root, "keeper.flac"), 121, 35, 1, 22050)
	writeSignatureWAV(t, filepath.Join(service.root, "copy2.ogg"), 121, 35, 2, 22050)
	group := mustAnalysis(t, service).Groups[0]
	plan := planGroup(t, service, group.ID, ids["keeper.flac"])
	before := fileMap(service.root)
	_, err := service.ConfirmPlan(plan.Token, plan.Phrase)
	if CodeOf(err) != CodeFingerprintChanged || !strings.Contains(err.Error(), "Fresh fingerprint check failed") {
		t.Fatalf("expected fresh fingerprint rejection, got %v", err)
	}
	assertFilesUnchanged(t, service.root, before)
	if pathExists(filepath.Join(service.root, ".wavetwin")) {
		t.Fatal("rejected confirm must not create quarantine")
	}
}

func TestFingerprintModeMigrationResetsServiceStateAndRestore(t *testing.T) {
	manager, service, ids := makeLibrary(t, []seedSpec{
		{Relative: "keeper.flac", Fingerprint: testFP, Duration: 10, Bitrate: 320000, SampleRate: 96000, Codec: "flac"},
		{Relative: "copy2.ogg", Fingerprint: testFP, Duration: 10, Bitrate: 128000, SampleRate: 44100, Codec: "ogg"},
	})
	dataDir := manager.DataDir()
	group := mustAnalysis(t, service).Groups[0]
	plan := planGroup(t, service, group.ID, ids["keeper.flac"])
	if _, err := service.ConfirmPlan(plan.Token, plan.Phrase); err != nil {
		t.Fatal(err)
	}
	if err := service.db.SetMeta("fingerprint_mode", "120s-capped"); err != nil {
		t.Fatal(err)
	}
	_, reloaded := reloadLibrary(t, dataDir, service.ID())
	keeper, _ := reloaded.db.GetTrack(ids["keeper.flac"])
	if keeper == nil || keeper.Processed || len(keeper.Fingerprint) != 0 {
		t.Fatalf("keeper should reset: %+v", keeper)
	}
	batches, _ := reloaded.ListTrashBatches()
	if len(batches) != 1 || len(batches[0].Entries[0].Fingerprint) != 0 {
		t.Fatalf("trash entry fingerprint should reset: %+v", batches)
	}
	if _, err := reloaded.RestoreBatch(batches[0].BatchID); err != nil {
		t.Fatal(err)
	}
	restored := findTrack(t, reloaded, "copy2.ogg")
	if restored.Processed || len(restored.Fingerprint) != 0 {
		t.Fatalf("restored track should be unprocessed: %+v", restored)
	}
	if mode, _, _ := reloaded.db.GetMeta("fingerprint_mode"); mode != FingerprintMode {
		t.Fatal("fingerprint mode not reset")
	}
}

func TestPanicDuringQuarantineRollsBackAndReraises(t *testing.T) {
	_, service, ids := makeLibrary(t, nil)
	before := fileMap(service.root)
	group := mustAnalysis(t, service).Groups[0]
	plan := planGroup(t, service, group.ID, ids["keeper.flac"])
	calls := 0
	movePathHook = func(sourcePath, destinationPath string) error {
		calls++
		if calls == 2 {
			panic("simulated interrupted move")
		}
		return nil
	}
	t.Cleanup(func() { movePathHook = nil })
	recovered := recoverPanic(func() {
		_, _ = service.ConfirmPlan(plan.Token, plan.Phrase)
	})
	if recovered != "simulated interrupted move" {
		t.Fatalf("expected panic to propagate, got %v", recovered)
	}
	if calls < 3 {
		t.Fatalf("expected rollback move call, got %d", calls)
	}
	assertFilesUnchanged(t, service.root, before)
	if pathExists(filepath.Join(service.root, ".wavetwin")) {
		t.Fatal("interrupted quarantine should clean .wavetwin")
	}
	tracks, _ := service.db.AllTracks()
	if len(tracks) != 3 {
		t.Fatalf("tracks should remain, got %d", len(tracks))
	}
	batches, _ := service.ListTrashBatches()
	if len(batches) != 0 {
		t.Fatal("no batch should be recorded")
	}
	if service.IsScanning() || service.mutationActiveActive() {
		t.Fatal("locks should be released after panic")
	}
}

func (s *Service) mutationActiveActive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mutationActive
}

func TestPanicDuringRestoreRollsBackAndReraises(t *testing.T) {
	_, service, ids := makeLibrary(t, nil)
	group := mustAnalysis(t, service).Groups[0]
	plan := planGroup(t, service, group.ID, ids["keeper.flac"])
	confirmed, err := service.ConfirmPlan(plan.Token, plan.Phrase)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(service.root, "low")); err != nil {
		// low still exists empty after quarantine; V1 test removes it.
		_ = os.RemoveAll(filepath.Join(service.root, "low"))
	}
	calls := 0
	movePathHook = func(sourcePath, destinationPath string) error {
		calls++
		if calls == 2 {
			panic("simulated interrupted restore move")
		}
		return nil
	}
	t.Cleanup(func() { movePathHook = nil })
	recovered := recoverPanic(func() {
		_, _ = service.RestoreBatch(confirmed.BatchID)
	})
	if recovered != "simulated interrupted restore move" {
		t.Fatalf("expected panic to propagate, got %v", recovered)
	}
	if calls < 3 {
		t.Fatalf("expected rollback move call, got %d", calls)
	}
	if pathExists(filepath.Join(service.root, "copy2.ogg")) || pathExists(filepath.Join(service.root, "low", "copy1.mp3")) {
		t.Fatal("restored files should be rolled back to quarantine")
	}
	if pathExists(filepath.Join(service.root, "low")) {
		t.Fatal("created restore folder should be cleaned up")
	}
	batchDir := filepath.Join(service.root, ".wavetwin", "trash", confirmed.BatchID)
	if !pathExists(filepath.Join(batchDir, "copy2.ogg")) || !pathExists(filepath.Join(batchDir, "low", "copy1.mp3")) {
		t.Fatal("quarantine files should remain")
	}
	batch, _ := service.GetTrashBatch(confirmed.BatchID)
	if batch == nil || batch.State != "quarantined" {
		t.Fatalf("batch should stay quarantined: %+v", batch)
	}
	if manifest := readManifestFile(t, filepath.Join(batchDir, "manifest.json")); manifest["state"] != "quarantined" {
		t.Fatalf("manifest should be quarantined: %+v", manifest)
	}
}

func TestPendingManifestDurableBeforeFirstMove(t *testing.T) {
	_, service, ids := makeLibrary(t, nil)
	group := mustAnalysis(t, service).Groups[0]
	plan := planGroup(t, service, group.ID, ids["keeper.flac"])
	observed := false
	movePathHook = func(sourcePath, destinationPath string) error {
		if !observed {
			matches, _ := filepath.Glob(filepath.Join(service.root, ".wavetwin", "trash", "*", "manifest.json"))
			if len(matches) != 1 {
				return errors.New("manifest missing before first move")
			}
			manifest := readManifestFile(t, matches[0])
			if manifest["state"] != "pending_quarantine" {
				return errors.New("manifest not pending before first move")
			}
			observed = true
			panic("simulated interrupt after manifest")
		}
		return nil
	}
	t.Cleanup(func() { movePathHook = nil })
	recovered := recoverPanic(func() { _, _ = service.ConfirmPlan(plan.Token, plan.Phrase) })
	if recovered == nil {
		t.Fatal("expected panic")
	}
	if !observed {
		t.Fatal("manifest pending state was never observed")
	}
	if pathExists(filepath.Join(service.root, ".wavetwin")) {
		t.Fatal("interrupted quarantine should clean quarantine directories")
	}
	tracks, _ := service.db.AllTracks()
	if len(tracks) != 3 {
		t.Fatal("tracks must remain")
	}
}

func TestStartupReconciliationRollsBackPendingQuarantine(t *testing.T) {
	useFakeAudio(t)
	manager, _ := testManager(t)
	root := filepath.Join(t.TempDir(), "music")
	service, ids := seedLibrary(t, manager, root, []seedSpec{
		{Relative: "keeper.flac", Fingerprint: testFP, Duration: 10, Bitrate: 320000, SampleRate: 96000, Codec: "flac"},
		{Relative: "low/copy1.mp3", Fingerprint: testFP, Duration: 10, Bitrate: 128000, SampleRate: 44100, Codec: "mp3"},
	})
	batch := "20261222T000000Z-deadbeef"
	batchDir := filepath.Join(service.root, ".wavetwin", "trash", batch)
	if err := os.MkdirAll(filepath.Join(batchDir, "low"), 0o755); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(service.root, "low", "copy1.mp3")
	destination := filepath.Join(batchDir, "low", "copy1.mp3")
	original, _ := os.ReadFile(source)
	if err := os.Rename(source, destination); err != nil {
		t.Fatal(err)
	}
	track, _ := service.db.GetTrack(ids["low/copy1.mp3"])
	manifest := map[string]any{
		"version": 2, "state": "pending_quarantine", "batch_id": batch,
		"created_at": "2026-12-22T00:00:00+00:00", "library_root": service.root, "keepers": []any{},
		"entries": []any{map[string]any{
			"track_id": track.ID, "original_path": source, "relative_path": "low/copy1.mp3",
			"filename": "copy1.mp3", "size": track.Size, "mtime": track.Mtime,
			"duration": track.Duration, "fingerprint": []any{1, 2, 3, 4, 5},
			"bitrate": 128000, "sample_rate": 44100, "codec": "mp3",
			"title": "", "artist": "", "album": "",
		}},
	}
	if err := writeManifestPath(filepath.Join(batchDir, "manifest.json"), manifest); err != nil {
		t.Fatal(err)
	}
	_, reloaded := reloadLibrary(t, manager.DataDir(), service.ID())
	if warnings := reloaded.ReconcileWarnings(); len(warnings) != 0 {
		t.Fatalf("unexpected warnings %v", warnings)
	}
	restored, _ := os.ReadFile(source)
	if string(restored) != string(original) {
		t.Fatal("pending quarantine should restore bytes")
	}
	if pathExists(batchDir) {
		t.Fatal("reconciled batch folder should be removed")
	}
	tracks, _ := reloaded.db.AllTracks()
	if len(tracks) != 2 {
		t.Fatal("tracks must remain")
	}
}

func writeManifestPath(path string, manifest map[string]any) error {
	payload, err := jsonMarshalIndent(manifest)
	if err != nil {
		return err
	}
	return os.WriteFile(path, payload, 0o644)
}

func TestStartupReconciliationNeverOverwritesExistingTarget(t *testing.T) {
	useFakeAudio(t)
	manager, _ := testManager(t)
	root := filepath.Join(t.TempDir(), "music")
	service, ids := seedLibrary(t, manager, root, []seedSpec{
		{Relative: "keeper.flac", Fingerprint: testFP, Duration: 10, Bitrate: 320000, SampleRate: 96000, Codec: "flac"},
		{Relative: "low/copy1.mp3", Fingerprint: testFP, Duration: 10, Bitrate: 128000, SampleRate: 44100, Codec: "mp3"},
	})
	batch := "20261222T000000Z-deadbeef"
	batchDir := filepath.Join(service.root, ".wavetwin", "trash", batch)
	if err := os.MkdirAll(filepath.Join(batchDir, "low"), 0o755); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(service.root, "low", "copy1.mp3")
	destination := filepath.Join(batchDir, "low", "copy1.mp3")
	original, _ := os.ReadFile(source)
	if err := os.Rename(source, destination); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("new user file"), 0o644); err != nil {
		t.Fatal(err)
	}
	track, _ := service.db.GetTrack(ids["low/copy1.mp3"])
	manifest := map[string]any{
		"version": 2, "state": "pending_quarantine", "batch_id": batch,
		"created_at": "2026-12-22T00:00:00+00:00", "library_root": service.root, "keepers": []any{},
		"entries": []any{map[string]any{
			"track_id": track.ID, "original_path": source, "relative_path": "low/copy1.mp3",
			"filename": "copy1.mp3", "size": track.Size, "mtime": track.Mtime,
			"duration": track.Duration, "fingerprint": []any{1, 2, 3, 4, 5},
			"bitrate": 0, "sample_rate": 0, "codec": "mp3", "title": "", "artist": "", "album": "",
		}},
	}
	if err := writeManifestPath(filepath.Join(batchDir, "manifest.json"), manifest); err != nil {
		t.Fatal(err)
	}
	_, reloaded := reloadLibrary(t, manager.DataDir(), service.ID())
	if len(reloaded.ReconcileWarnings()) == 0 {
		t.Fatal("expected reconciliation warning for existing target")
	}
	userData, _ := os.ReadFile(source)
	if string(userData) != "new user file" {
		t.Fatal("existing root target must not be overwritten")
	}
	quarantined, _ := os.ReadFile(destination)
	if string(quarantined) != string(original) {
		t.Fatal("quarantined file must remain untouched")
	}
	if !pathExists(batchDir) {
		t.Fatal("unresolved batch folder must remain")
	}
	// A scan must abort before discovery/pruning while unresolved pending remains.
	if err := reloaded.StartScan(); err != nil {
		t.Fatal(err)
	}
	if err := reloaded.WaitForScan(5 * time.Second); err != nil {
		t.Fatal(err)
	}
	progress := reloaded.ScanStatus()
	if progress.Phase != ScanPhaseFailed || !strings.Contains(strings.ToLower(progress.Message), "pending") || !strings.Contains(strings.ToLower(progress.Message), "quarantine") {
		t.Fatalf("expected scan abort for pending quarantine, got %+v", progress)
	}
	if reloaded.LastScanOutcome() != nil {
		t.Fatal("no scan outcome on abort")
	}
	tracks, _ := reloaded.db.AllTracks()
	if len(tracks) != 2 {
		t.Fatal("scan abort must not prune tracks")
	}
}

func TestStartupReconciliationRollsBackPendingRestore(t *testing.T) {
	_, service, ids := makeLibrary(t, []seedSpec{
		{Relative: "keeper.flac", Fingerprint: testFP, Duration: 10, Bitrate: 320000, SampleRate: 96000, Codec: "flac"},
		{Relative: "low/copy1.mp3", Fingerprint: testFP, Duration: 10, Bitrate: 128000, SampleRate: 44100, Codec: "mp3"},
	})
	dataDir := service.manager.DataDir()
	group := mustAnalysis(t, service).Groups[0]
	plan := planGroup(t, service, group.ID, ids["keeper.flac"])
	confirmed, err := service.ConfirmPlan(plan.Token, plan.Phrase)
	if err != nil {
		t.Fatal(err)
	}
	batchDir := filepath.Join(service.root, ".wavetwin", "trash", confirmed.BatchID)
	source := filepath.Join(batchDir, "low", "copy1.mp3")
	target := filepath.Join(service.root, "low", "copy1.mp3")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(source, target); err != nil {
		t.Fatal(err)
	}
	manifest := readManifestFile(t, filepath.Join(batchDir, "manifest.json"))
	manifest["state"] = "pending_restore"
	if err := writeManifestPath(filepath.Join(batchDir, "manifest.json"), manifest); err != nil {
		t.Fatal(err)
	}
	_, reloaded := reloadLibrary(t, dataDir, service.ID())
	if len(reloaded.ReconcileWarnings()) != 0 {
		t.Fatalf("unexpected warnings %v", reloaded.ReconcileWarnings())
	}
	if pathExists(target) {
		t.Fatal("pending restore target should be rolled back")
	}
	if !pathExists(source) {
		t.Fatal("pending restore file should be back in quarantine")
	}
	batches, _ := reloaded.ListTrashBatches()
	if len(batches) != 1 || batches[0].State != "quarantined" {
		t.Fatalf("batch should remain quarantined: %+v", batches)
	}
	repaired := readManifestFile(t, filepath.Join(batchDir, "manifest.json"))
	if repaired["state"] != "quarantined" {
		t.Fatalf("manifest should be repaired to quarantined: %+v", repaired)
	}
	// Genuine interrupted restore can be restored afterwards cleanly.
	if _, err := reloaded.RestoreBatch(confirmed.BatchID); err != nil {
		t.Fatalf("restore after reconciliation failed: %v", err)
	}
	if !pathExists(target) {
		t.Fatal("restored file missing")
	}
}

func TestPanicDuringDatabaseCommitRollsBackFiles(t *testing.T) {
	_, service, ids := makeLibrary(t, nil)
	before := fileMap(service.root)
	group := mustAnalysis(t, service).Groups[0]
	plan := planGroup(t, service, group.ID, ids["keeper.flac"])
	wrapped := &faultStore{Store: service.db}
	wrapped.afterCommitHook = func() {}
	// Panic before writing to simulate interrupt in database commit.
	origRecord := wrapped.Store
	service.db = &panicRecordStore{Store: origRecord}
	recovered := recoverPanic(func() { _, _ = service.ConfirmPlan(plan.Token, plan.Phrase) })
	if recovered == nil {
		t.Fatal("expected panic")
	}
	assertFilesUnchanged(t, service.root, before)
	if len(mustAllTracks(t, service)) != 3 {
		t.Fatal("tracks must remain")
	}
	batches, _ := service.ListTrashBatches()
	if len(batches) != 0 || pathExists(filepath.Join(service.root, ".wavetwin")) {
		t.Fatal("panic before commit must roll back and clean up")
	}
}

type panicRecordStore struct{ Store }

func (p *panicRecordStore) RecordTrashBatch(batch TrashBatch) error {
	panic("simulated commit interrupt")
}

func TestPanicDuringRestoreDatabaseCommitRollsBackFiles(t *testing.T) {
	_, service, ids := makeLibrary(t, nil)
	group := mustAnalysis(t, service).Groups[0]
	plan := planGroup(t, service, group.ID, ids["keeper.flac"])
	confirmed, err := service.ConfirmPlan(plan.Token, plan.Phrase)
	if err != nil {
		t.Fatal(err)
	}
	baseStore := service.db
	service.db = &panicRestoreStore{Store: baseStore}
	recovered := recoverPanic(func() { _, _ = service.RestoreBatch(confirmed.BatchID) })
	if recovered == nil {
		t.Fatal("expected panic")
	}
	if pathExists(filepath.Join(service.root, "copy2.ogg")) || pathExists(filepath.Join(service.root, "low", "copy1.mp3")) {
		t.Fatal("files should be back in quarantine")
	}
	batchDir := filepath.Join(service.root, ".wavetwin", "trash", confirmed.BatchID)
	if !pathExists(filepath.Join(batchDir, "copy2.ogg")) || !pathExists(filepath.Join(batchDir, "low", "copy1.mp3")) {
		t.Fatal("quarantine files missing")
	}
	batch, _ := service.GetTrashBatch(confirmed.BatchID)
	if batch == nil || batch.State != "quarantined" {
		t.Fatal("batch must remain quarantined")
	}
	if manifest := readManifestFile(t, filepath.Join(batchDir, "manifest.json")); manifest["state"] != "quarantined" {
		t.Fatalf("manifest should be quarantined: %+v", manifest)
	}
}

type panicRestoreStore struct{ Store }

func (p *panicRestoreStore) MarkBatchRestored(batchID string, entries []TrashEntry, restoredAt string) error {
	panic("simulated restore commit interrupt")
}

func mustAllTracks(t *testing.T, service *Service) []Track {
	t.Helper()
	tracks, err := service.db.AllTracks()
	if err != nil {
		t.Fatal(err)
	}
	return tracks
}

func TestPanicDuringManifestFinalizeKeepsCommittedState(t *testing.T) {
	_, service, ids := makeLibrary(t, nil)
	group := mustAnalysis(t, service).Groups[0]
	plan := planGroup(t, service, group.ID, ids["keeper.flac"])
	calls := 0
	writeManifestHook = func(fd int, manifest map[string]any) error {
		calls++
		if calls == 2 {
			panic("simulated finalize interrupt")
		}
		return writeManifestImpl(fd, manifest)
	}
	t.Cleanup(func() { writeManifestHook = nil })
	recovered := recoverPanic(func() { _, _ = service.ConfirmPlan(plan.Token, plan.Phrase) })
	if recovered != "simulated finalize interrupt" {
		t.Fatalf("expected finalize panic, got %v", recovered)
	}
	if pathExists(filepath.Join(service.root, "copy2.ogg")) || pathExists(filepath.Join(service.root, "low", "copy1.mp3")) {
		t.Fatal("committed quarantine must stay")
	}
	batches, _ := service.ListTrashBatches()
	if len(batches) != 1 {
		t.Fatalf("batch must be recorded: %v", batches)
	}
	batchDir := filepath.Join(service.root, ".wavetwin", "trash", batches[0].BatchID)
	manifest := readManifestFile(t, filepath.Join(batchDir, "manifest.json"))
	if manifest["state"] != "pending_quarantine" {
		t.Fatalf("manifest should remain pending after interrupted finalize: %+v", manifest)
	}
	writeManifestHook = nil
	_, reloaded := reloadLibrary(t, service.manager.DataDir(), service.ID())
	if warnings := reloaded.ReconcileWarnings(); len(warnings) != 0 {
		t.Fatalf("unexpected warnings after reconcile: %v", warnings)
	}
	repaired := readManifestFile(t, filepath.Join(batchDir, "manifest.json"))
	if repaired["state"] != "quarantined" {
		t.Fatalf("manifest should be finalized by reconciliation: %+v", repaired)
	}
	if !pathExists(filepath.Join(batchDir, "copy2.ogg")) {
		t.Fatal("quarantined file missing")
	}
}

func TestPanicDuringRestoreManifestFinalizeKeepsCommittedState(t *testing.T) {
	_, service, ids := makeLibrary(t, nil)
	group := mustAnalysis(t, service).Groups[0]
	plan := planGroup(t, service, group.ID, ids["keeper.flac"])
	confirmed, err := service.ConfirmPlan(plan.Token, plan.Phrase)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	writeManifestHook = func(fd int, manifest map[string]any) error {
		calls++
		if calls == 2 {
			panic("simulated restore finalize interrupt")
		}
		return writeManifestImpl(fd, manifest)
	}
	t.Cleanup(func() { writeManifestHook = nil })
	recovered := recoverPanic(func() { _, _ = service.RestoreBatch(confirmed.BatchID) })
	if recovered != "simulated restore finalize interrupt" {
		t.Fatalf("expected finalize panic, got %v", recovered)
	}
	if !pathExists(filepath.Join(service.root, "copy2.ogg")) || !pathExists(filepath.Join(service.root, "low", "copy1.mp3")) {
		t.Fatal("committed restore must stay")
	}
	batch, _ := service.GetTrashBatch(confirmed.BatchID)
	if batch == nil || batch.State != "restored" {
		t.Fatalf("batch should be restored: %+v", batch)
	}
	batchDir := filepath.Join(service.root, ".wavetwin", "trash", confirmed.BatchID)
	manifest := readManifestFile(t, filepath.Join(batchDir, "manifest.json"))
	if manifest["state"] != "pending_restore" {
		t.Fatalf("manifest should remain pending_restore: %+v", manifest)
	}
	writeManifestHook = nil
	_, reloaded := reloadLibrary(t, service.manager.DataDir(), service.ID())
	if warnings := reloaded.ReconcileWarnings(); len(warnings) != 0 {
		t.Fatalf("unexpected warnings after restore reconcile: %v", warnings)
	}
	repaired := readManifestFile(t, filepath.Join(batchDir, "manifest.json"))
	if repaired["state"] != "restored" {
		t.Fatalf("manifest should be finalized restored: %+v", repaired)
	}
}

func TestRootSymlinkSwapRejectedForAudioScanPlanConfirmRestore(t *testing.T) {
	_, service, ids := makeLibrary(t, nil)
	root := service.root
	group := mustAnalysis(t, service).Groups[0]
	plan := planGroup(t, service, group.ID, ids["keeper.flac"])
	base := t.TempDir()
	backup := filepath.Join(filepath.Dir(root), "music-original")
	outside := filepath.Join(filepath.Dir(root), "outside")
	swapRootWithSymlink(t, root, backup, outside)
	if err := os.WriteFile(filepath.Join(outside, "keeper.flac"), []byte("outside keeper"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "copy2.ogg"), []byte("outside copy"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := service.AudioFileFor(ids["keeper.flac"]); err == nil {
		t.Fatal("audio lookup must reject symlink root")
	}
	if err := service.StartScan(); err == nil || CodeOf(err) != CodeLibraryError {
		t.Fatalf("scan must reject symlink root, got %v", err)
	}
	if _, err := service.CreateGroupPlan(group.ID, ids["keeper.flac"]); err == nil {
		t.Fatal("plan must reject symlink root")
	}
	if _, err := service.ConfirmPlan(plan.Token, plan.Phrase); err == nil {
		t.Fatal("confirm must reject symlink root")
	}
	keeperOutside, _ := os.ReadFile(filepath.Join(outside, "keeper.flac"))
	copyOutside, _ := os.ReadFile(filepath.Join(outside, "copy2.ogg"))
	if string(keeperOutside) != "outside keeper" || string(copyOutside) != "outside copy" {
		t.Fatal("symlink target files must not be touched")
	}
	if pathExists(filepath.Join(outside, ".wavetwin")) {
		t.Fatal("no quarantine inside symlink target")
	}
	_ = base

	// Restore also refuses swapped root.
	useFakeAudio(t)
	manager2, _ := testManager(t)
	root2 := filepath.Join(t.TempDir(), "music2")
	service2, ids2 := seedLibrary(t, manager2, root2, []seedSpec{
		{Relative: "keeper.flac", Fingerprint: testFP, Duration: 10, Bitrate: 320000, SampleRate: 96000, Codec: "flac"},
		{Relative: "copy2.ogg", Fingerprint: testFP, Duration: 10, Bitrate: 128000, SampleRate: 44100, Codec: "ogg"},
	})
	g2 := mustAnalysis(t, service2).Groups[0]
	p2 := planGroup(t, service2, g2.ID, ids2["keeper.flac"])
	r2, err := service2.ConfirmPlan(p2.Token, p2.Phrase)
	if err != nil {
		t.Fatal(err)
	}
	backup2 := filepath.Join(filepath.Dir(service2.root), "music2-original")
	outside2 := filepath.Join(filepath.Dir(service2.root), "outside2")
	swapRootWithSymlink(t, service2.root, backup2, outside2)
	if _, err := service2.RestoreBatch(r2.BatchID); err == nil {
		t.Fatal("restore must reject symlink root")
	}
	if pathExists(filepath.Join(outside2, "copy2.ogg")) {
		t.Fatal("restore must not touch symlink target")
	}
	if !pathExists(filepath.Join(backup2, ".wavetwin", "trash", r2.BatchID, "copy2.ogg")) {
		t.Fatal("quarantined file should remain in original root")
	}
	batches, _ := service2.ListTrashBatches()
	if batches[0].State != "quarantined" {
		t.Fatal("batch should remain quarantined")
	}
}

func TestReplacedRealRootDirectoryRejected(t *testing.T) {
	_, service, ids := makeLibrary(t, nil)
	root := service.root
	backup := filepath.Join(filepath.Dir(root), "music-original")
	if err := os.Rename(root, backup); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "keeper.flac"), fingerprintCSV(testFP), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := service.AudioFileFor(ids["keeper.flac"]); err == nil {
		t.Fatal("replaced root must be rejected")
	}
}

func TestParentSymlinkSwapBeforeMoveAbortsWithoutMoving(t *testing.T) {
	_, service, ids := makeLibrary(t, nil)
	group := mustAnalysis(t, service).Groups[0]
	plan := planGroup(t, service, group.ID, ids["keeper.flac"])
	base := filepath.Dir(service.root)
	outsideLow := filepath.Join(base, "outside", "low")
	if err := os.MkdirAll(outsideLow, 0o755); err != nil {
		t.Fatal(err)
	}
	attacker := filepath.Join(outsideLow, "copy1.mp3")
	if err := os.WriteFile(attacker, fingerprintCSV(testFP), 0o644); err != nil {
		t.Fatal(err)
	}
	swapped := false
	writeManifestHook = func(fd int, manifest map[string]any) error {
		if err := writeManifestImpl(fd, manifest); err != nil {
			return err
		}
		if !swapped {
			swapped = true
			held := filepath.Join(base, "held-low")
			if err := os.Rename(filepath.Join(service.root, "low"), held); err != nil {
				return err
			}
			if err := os.Symlink(outsideLow, filepath.Join(service.root, "low")); err != nil {
				return err
			}
		}
		return nil
	}
	t.Cleanup(func() { writeManifestHook = nil })
	if _, err := service.ConfirmPlan(plan.Token, plan.Phrase); err == nil {
		t.Fatal("expected parent symlink swap abort")
	}
	data, _ := os.ReadFile(attacker)
	if string(data) != string(fingerprintCSV(testFP)) {
		t.Fatal("attacker file changed")
	}
	if !pathExists(filepath.Join(base, "held-low", "copy1.mp3")) {
		t.Fatal("original file should remain in held-low")
	}
	if len(mustAllTracks(t, service)) != 3 {
		t.Fatal("tracks must remain")
	}
	if pathExists(filepath.Join(service.root, ".wavetwin")) {
		t.Fatal("aborted quarantine must clean up")
	}
}

func TestSourceReplacementBetweenVerificationAndMoveAborts(t *testing.T) {
	_, service, ids := makeLibrary(t, nil)
	group := mustAnalysis(t, service).Groups[0]
	plan := planGroup(t, service, group.ID, ids["keeper.flac"])
	source := filepath.Join(service.root, "copy2.ogg")
	info, _ := os.Lstat(source)
	done := false
	writeManifestHook = func(fd int, manifest map[string]any) error {
		if err := writeManifestImpl(fd, manifest); err != nil {
			return err
		}
		if !done {
			done = true
			data, _ := os.ReadFile(source)
			temp := filepath.Join(service.root, ".replacement.tmp")
			if err := os.WriteFile(temp, data, 0o644); err != nil {
				return err
			}
			if err := os.Chtimes(temp, info.ModTime(), info.ModTime()); err != nil {
				return err
			}
			if err := os.Rename(temp, source); err != nil {
				return err
			}
		}
		return nil
	}
	t.Cleanup(func() { writeManifestHook = nil })
	_, err := service.ConfirmPlan(plan.Token, plan.Phrase)
	if err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("expected source change abort, got %v", err)
	}
	newInfo, _ := os.Lstat(source)
	oldInfo, _ := os.Lstat(filepath.Join(service.root, "keeper.flac"))
	_ = oldInfo
	if os.SameFile(info, newInfo) {
		t.Fatal("source inode should have changed")
	}
	if !pathExists(filepath.Join(service.root, "low", "copy1.mp3")) || !pathExists(filepath.Join(service.root, "keeper.flac")) {
		t.Fatal("files should remain")
	}
	if len(mustAllTracks(t, service)) != 3 || pathExists(filepath.Join(service.root, ".wavetwin")) {
		t.Fatal("failed quarantine must clean up")
	}
}

func TestKeeperReplacementAfterFpcalcAbortsBeforeCommit(t *testing.T) {
	_, service, ids := makeLibrary(t, nil)
	group := mustAnalysis(t, service).Groups[0]
	plan := planGroup(t, service, group.ID, ids["keeper.flac"])
	keeper := filepath.Join(service.root, "keeper.flac")
	info, _ := os.Lstat(keeper)
	done := false
	writeManifestHook = func(fd int, manifest map[string]any) error {
		if err := writeManifestImpl(fd, manifest); err != nil {
			return err
		}
		if !done {
			done = true
			data, _ := os.ReadFile(keeper)
			temp := filepath.Join(service.root, ".keeper-replacement.tmp")
			if err := os.WriteFile(temp, data, 0o644); err != nil {
				return err
			}
			if err := os.Chtimes(temp, info.ModTime(), info.ModTime()); err != nil {
				return err
			}
			if err := os.Rename(temp, keeper); err != nil {
				return err
			}
		}
		return nil
	}
	t.Cleanup(func() { writeManifestHook = nil })
	_, err := service.ConfirmPlan(plan.Token, plan.Phrase)
	if err == nil || !strings.Contains(err.Error(), "moved back") {
		t.Fatalf("expected keeper replacement abort, got %v", err)
	}
	if !pathExists(filepath.Join(service.root, "copy2.ogg")) || !pathExists(filepath.Join(service.root, "low", "copy1.mp3")) {
		t.Fatal("files must be moved back")
	}
	if len(mustAllTracks(t, service)) != 3 || pathExists(filepath.Join(service.root, ".wavetwin")) {
		t.Fatal("failed quarantine must clean up")
	}
	batches, _ := service.ListTrashBatches()
	if len(batches) != 0 {
		t.Fatal("no batch should be recorded")
	}
}

func TestRestoreRaceNeverOverwritesTargetAndRollsBack(t *testing.T) {
	_, service, ids := makeLibrary(t, nil)
	group := mustAnalysis(t, service).Groups[0]
	plan := planGroup(t, service, group.ID, ids["keeper.flac"])
	confirmed, err := service.ConfirmPlan(plan.Token, plan.Phrase)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.RemoveAll(filepath.Join(service.root, "low"))
	var attackerPath string
	calls := 0
	movePathHook = func(sourcePath, destinationPath string) error {
		calls++
		if calls == 1 {
			if err := os.WriteFile(destinationPath, []byte("attacker file"), 0o644); err != nil {
				return err
			}
			attackerPath = destinationPath
		}
		return nil
	}
	t.Cleanup(func() { movePathHook = nil })
	_, err = service.RestoreBatch(confirmed.BatchID)
	if CodeOf(err) != CodeRestoreConflict || !containsConflict(err, "Destination already exists") {
		t.Fatalf("expected restore conflict, got %v conflicts=%v", err, ConflictsOf(err))
	}
	if calls < 1 {
		t.Fatal("expected move race hook")
	}
	data, _ := os.ReadFile(attackerPath)
	if string(data) != "attacker file" {
		t.Fatal("attacker target must not be overwritten")
	}
	batchDir := filepath.Join(service.root, ".wavetwin", "trash", confirmed.BatchID)
	if !pathExists(filepath.Join(batchDir, "copy2.ogg")) || !pathExists(filepath.Join(batchDir, "low", "copy1.mp3")) {
		t.Fatal("all quarantined files must remain")
	}
	if pathExists(filepath.Join(service.root, "copy2.ogg")) {
		t.Fatal("other file must be rolled back")
	}
	if track, _ := service.db.GetTrack(ids["copy2.ogg"]); track != nil {
		t.Fatal("trashed track must not be restored")
	}
	batches, _ := service.ListTrashBatches()
	if batches[0].State != "quarantined" {
		t.Fatal("batch must stay quarantined")
	}
	if manifest := readManifestFile(t, filepath.Join(batchDir, "manifest.json")); manifest["state"] != "quarantined" {
		t.Fatalf("manifest should be quarantined: %+v", manifest)
	}
}

func TestMovePathNeverReplacesExistingDestinationDirect(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "source.mp3")
	destination := filepath.Join(dir, "destination.mp3")
	if err := os.WriteFile(source, []byte("source"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destination, []byte("destination"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := MovePath(source, destination); err == nil {
		t.Fatal("expected existing destination error")
	}
	src, _ := os.ReadFile(source)
	dst, _ := os.ReadFile(destination)
	if string(src) != "source" || string(dst) != "destination" {
		t.Fatal("MovePath must not replace existing destination")
	}
}

func TestFalsePositivePairsSurviveQuarantineAndRestore(t *testing.T) {
	_, service, ids := makeLibrary(t, []seedSpec{
		{Relative: "a.flac", Fingerprint: testFP, Duration: 10, Bitrate: 320000, SampleRate: 96000, Codec: "flac"},
		{Relative: "b.mp3", Fingerprint: testFP, Duration: 10, Bitrate: 128000, SampleRate: 44100, Codec: "mp3"},
		{Relative: "c.ogg", Fingerprint: testFP, Duration: 10, Bitrate: 128000, SampleRate: 44100, Codec: "ogg"},
	})
	bID, cID := ids["b.mp3"], ids["c.ogg"]
	if _, err := service.db.AddFalsePositives([][2]int64{{bID, cID}}, "2026-01-01T00:00:00+00:00"); err != nil {
		t.Fatal(err)
	}
	group := mustAnalysis(t, service).Groups[0]
	pairMetrics := mustAnalysis(t, service).PairFor(bID, cID)
	if pairMetrics == nil || !pairMetrics.Excluded {
		t.Fatal("expected pair excluded")
	}
	plan := planGroup(t, service, group.ID, ids["a.flac"])
	result, err := service.ConfirmPlan(plan.Token, plan.Phrase)
	if err != nil {
		t.Fatal(err)
	}
	pairs, _ := service.db.FalsePositivePairs()
	if len(pairs) != 0 {
		t.Fatal("active pairs should be archived on quarantine")
	}
	if _, err := service.RestoreBatch(result.BatchID); err != nil {
		t.Fatal(err)
	}
	pairs, _ = service.db.FalsePositivePairs()
	key := [2]int64{bID, cID}
	if bID > cID {
		key = [2]int64{cID, bID}
	}
	if _, ok := pairs[key]; !ok {
		t.Fatalf("pair should be reactivated, got %v", pairs)
	}
	records, _ := service.ListFalsePositives()
	if len(records) != 1 || records[0].First.ID != key[0] || records[0].Second.ID != key[1] {
		t.Fatalf("unexpected false positive records %+v", records)
	}
	metrics := mustAnalysis(t, service).PairFor(bID, cID)
	if metrics == nil || !metrics.Excluded {
		t.Fatal("pair should be excluded in analysis")
	}
}

func TestArchivedFalsePositiveWithActiveEndpointAndDropsOnSync(t *testing.T) {
	_, service, ids := makeLibrary(t, []seedSpec{
		{Relative: "a.flac", Fingerprint: testFP, Duration: 10, Bitrate: 320000, SampleRate: 96000, Codec: "flac"},
		{Relative: "b.mp3", Fingerprint: testFP, Duration: 10, Bitrate: 128000, SampleRate: 44100, Codec: "mp3"},
		{Relative: "c.ogg", Fingerprint: testFP, Duration: 10, Bitrate: 128000, SampleRate: 44100, Codec: "ogg"},
	})
	bID, cID := ids["b.mp3"], ids["c.ogg"]
	if _, err := service.db.AddFalsePositives([][2]int64{{bID, cID}}, "2026-01-01T00:00:00+00:00"); err != nil {
		t.Fatal(err)
	}
	trackB, _ := service.db.GetTrack(bID)
	entry := TrashEntry{
		BatchID: "batch-one", OriginalTrackID: bID, OriginalPath: trackB.Path,
		RelativePath: "b.mp3", Filename: "b.mp3", Size: trackB.Size, Mtime: trackB.Mtime,
		Duration: trackB.Duration, Fingerprint: trackB.Fingerprint, Bitrate: trackB.Bitrate,
		SampleRate: trackB.SampleRate, Codec: trackB.Codec, MetadataFresh: true,
	}
	if err := service.db.RecordTrashBatch(TrashBatch{BatchID: "batch-one", CreatedAt: "2026-01-01T00:00:01+00:00", State: "quarantined", LibraryRoot: service.root, TotalBytes: entry.Size, Entries: []TrashEntry{entry}}); err != nil {
		t.Fatal(err)
	}
	if err := service.db.MarkBatchRestored("batch-one", []TrashEntry{entry}, "2026-01-02T00:00:00+00:00"); err != nil {
		t.Fatal(err)
	}
	key := [2]int64{bID, cID}
	if bID > cID {
		key = [2]int64{cID, bID}
	}
	pairs, _ := service.db.FalsePositivePairs()
	if _, ok := pairs[key]; !ok {
		t.Fatal("active endpoint should reactivate pair")
	}
	// Record batch-two and change c.ogg size, then restore -> pair dropped.
	entryTwo := entry
	entryTwo.BatchID = "batch-two"
	if err := service.db.RecordTrashBatch(TrashBatch{BatchID: "batch-two", CreatedAt: "2026-01-03T00:00:00+00:00", State: "quarantined", LibraryRoot: service.root, TotalBytes: entry.Size, Entries: []TrashEntry{entryTwo}}); err != nil {
		t.Fatal(err)
	}
	tracks, _ := service.db.AllTracks()
	var discovered []DiscoveredFile
	for _, track := range tracks {
		info, _ := os.Lstat(track.Path)
		size := track.Size
		if track.Filename == "c.ogg" {
			size = track.Size + 1
		}
		discovered = append(discovered, DiscoveredFile{Path: track.Path, Filename: track.Filename, Size: size, Mtime: track.Mtime})
		_ = info
	}
	if _, err := service.db.SyncDiscovered(discovered); err != nil {
		t.Fatal(err)
	}
	if err := service.db.MarkBatchRestored("batch-two", []TrashEntry{entryTwo}, "2026-01-04T00:00:00+00:00"); err != nil {
		t.Fatal(err)
	}
	pairs, _ = service.db.FalsePositivePairs()
	if len(pairs) != 0 {
		t.Fatalf("reprocessed endpoint should drop archived pair, got %v", pairs)
	}
}

func TestConfirmCapturesFreshFingerprintAndMetadataForRestore(t *testing.T) {
	baseFP := []int64{100, 101, 102, 103, 104, 105, 106, 107, 108, 109}
	freshFP := []int64{100, 101, 102, 103, 104, 105, 106, 107, 108, 199}
	_, service, ids := makeLibrary(t, []seedSpec{
		{Relative: "keeper.flac", Fingerprint: baseFP, Duration: 10, Bitrate: 320000, SampleRate: 96000, Codec: "flac"},
		{Relative: "copy2.ogg", Fingerprint: baseFP, Duration: 10, Bitrate: 128000, SampleRate: 44100, Codec: "ogg"},
	})
	copyPath := filepath.Join(service.root, "copy2.ogg")
	info, _ := os.Lstat(copyPath)
	if err := os.WriteFile(copyPath, fingerprintCSV(freshFP), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(copyPath, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	origProbe := probeOpenFile
	probeOpenFile = func(f *os.File) (audio.Metadata, error) {
		return audio.Metadata{
			Filename: "copy2.ogg", Duration: 42.0, Bitrate: 192000, SampleRate: 48000,
			Codec: "mp3", Title: "Fresh Title", Artist: "Fresh Artist", Album: "Fresh Album",
		}, nil
	}
	t.Cleanup(func() { probeOpenFile = origProbe })
	group := mustAnalysis(t, service).Groups[0]
	plan := planGroup(t, service, group.ID, ids["keeper.flac"])
	result, err := service.ConfirmPlan(plan.Token, plan.Phrase)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.RestoreBatch(result.BatchID); err != nil {
		t.Fatal(err)
	}
	restored := findTrack(t, service, "copy2.ogg")
	if len(restored.Fingerprint) != len(freshFP) || restored.Fingerprint[9] != 199 {
		t.Fatalf("fresh fingerprint not captured: %v", restored.Fingerprint)
	}
	if restored.Duration != 42.0 || restored.Bitrate != 192000 || restored.SampleRate != 48000 ||
		restored.Title != "Fresh Title" || restored.Artist != "Fresh Artist" || restored.Album != "Fresh Album" {
		t.Fatalf("fresh metadata not captured: %+v", restored)
	}
	finalInfo, _ := os.Lstat(copyPath)
	if restored.Size != finalInfo.Size() || !restored.Processed {
		t.Fatalf("size/processed mismatch: %+v", restored)
	}
}

func TestForgetRefusedDuringVerifyRootAndConfirmValidation(t *testing.T) {
	// Scan verify-root window.
	manager, service, _ := makeLibrary(t, nil)
	entered := make(chan struct{})
	release := make(chan struct{})
	service.verifyRootFn = func() (RootIdentity, error) {
		close(entered)
		<-release
		return VerifyLibraryRoot(service.root, &service.rootIdentity)
	}
	origRunScan := runScanHook
	runScanHook = func(db ScanStore, root string, progress func(ScanProgress), identity *RootIdentity) (ScanOutcome, error) {
		analysis, err := AnalyzeDatabase(db)
		return ScanOutcome{Groups: len(analysis.Groups), Analysis: analysis}, err
	}
	t.Cleanup(func() { runScanHook = origRunScan })
	scanDone := make(chan error, 1)
	go func() { scanDone <- service.StartScan() }()
	<-entered
	if !service.IsScanning() {
		t.Fatal("scan should be marked active during root verification")
	}
	if _, err := manager.ForgetLibrary(service.ID()); err == nil || CodeOf(err) != CodeScanRunning {
		t.Fatalf("forget during verify must be refused, got %v", err)
	}
	same, _ := manager.GetLibrary(service.ID())
	if same != service {
		t.Fatal("service should remain registered")
	}
	entries, _ := manager.ListLibraries()
	found := false
	for _, entry := range entries {
		if entry.ID == service.ID() {
			found = true
		}
	}
	if !found {
		t.Fatal("registry entry should remain")
	}
	close(release)
	if err := <-scanDone; err != nil {
		t.Fatal(err)
	}
	if err := service.WaitForScan(5 * time.Second); err != nil {
		t.Fatal(err)
	}
	service.verifyRootFn = nil

	// Start scan verify failure clears active state.
	failing := func() (RootIdentity, error) { return RootIdentity{}, pathSafetyError("simulated root failure") }
	service.verifyRootFn = failing
	if err := service.StartScan(); err == nil || CodeOf(err) != CodeLibraryError {
		t.Fatalf("expected library error on verify failure, got %v", err)
	}
	if service.IsScanning() {
		t.Fatal("failed scan start must clear active state")
	}
	if existed, err := manager.ForgetLibrary(service.ID()); err != nil || !existed {
		t.Fatalf("forget should succeed after failed start: %v %v", existed, err)
	}

	// Forget refused while confirm is validating.
	manager2, service2, ids2 := makeLibrary(t, nil)
	group := mustAnalysis(t, service2).Groups[0]
	plan := planGroup(t, service2, group.ID, ids2["keeper.flac"])
	entered2 := make(chan struct{})
	release2 := make(chan struct{})
	service2.beforeValidatePlan = func() {
		close(entered2)
		<-release2
	}
	confirmResult := make(chan error, 1)
	go func() {
		_, err := service2.ConfirmPlan(plan.Token, plan.Phrase)
		confirmResult <- err
	}()
	<-entered2
	if _, err := manager2.ForgetLibrary(service2.ID()); err == nil || CodeOf(err) != CodeScanRunning {
		t.Fatalf("forget during confirm must be refused, got %v", err)
	}
	if cached, _ := manager2.GetLibrary(service2.ID()); cached != service2 {
		t.Fatal("service should remain registered during confirm")
	}
	close(release2)
	if err := <-confirmResult; err != nil {
		t.Fatalf("confirm should succeed: %v", err)
	}
	if cached, _ := manager2.GetLibrary(service2.ID()); cached != service2 {
		t.Fatal("service should remain registered after confirm")
	}
}

func TestConfirmUsesOpenFileDescriptorDuringPathnameSwap(t *testing.T) {
	useFakeAudio(t)
	manager, _ := testManager(t)
	root := filepath.Join(t.TempDir(), "music")
	service, ids := seedLibrary(t, manager, root, []seedSpec{
		{Relative: "keeper.flac", Fingerprint: testFP, Duration: 10, Bitrate: 320000, SampleRate: 96000, Codec: "flac"},
		{Relative: "copy2.ogg", Fingerprint: testFP, Duration: 10, Bitrate: 128000, SampleRate: 44100, Codec: "ogg"},
	})
	group := mustAnalysis(t, service).Groups[0]
	plan := planGroup(t, service, group.ID, ids["keeper.flac"])
	copyPath := filepath.Join(service.root, "copy2.ogg")
	keeperPath := filepath.Join(service.root, "keeper.flac")
	keeperBytes, _ := os.ReadFile(keeperPath)
	info, _ := os.Lstat(copyPath)
	if err := os.WriteFile(copyPath, fingerprintCSV(testOtherFP), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(copyPath, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	originalBytes, _ := os.ReadFile(copyPath)
	backup := filepath.Join(service.root, ".copy2.original.swap")
	baseFake := fingerprintOpenFile
	swapped := false
	fingerprintOpenFile = func(f *os.File) ([]int64, float64, error) {
		target, _ := os.Readlink(filepath.Join("/proc/self/fd", itoa(int(f.Fd()))))
		if !swapped && target == copyPath {
			swapped = true
			if err := os.Rename(copyPath, backup); err != nil {
				return nil, 0, err
			}
			if err := os.WriteFile(copyPath, keeperBytes, 0o644); err != nil {
				return nil, 0, err
			}
			if err := os.Chtimes(copyPath, info.ModTime(), info.ModTime()); err != nil {
				return nil, 0, err
			}
			defer func() {
				_ = os.Remove(copyPath)
				_ = os.Rename(backup, copyPath)
			}()
		}
		return baseFake(f)
	}
	t.Cleanup(func() { fingerprintOpenFile = baseFake })
	_, err := service.ConfirmPlan(plan.Token, plan.Phrase)
	if CodeOf(err) != CodeFingerprintChanged || !strings.Contains(err.Error(), "Fresh fingerprint check failed") {
		t.Fatalf("expected fresh fingerprint rejection, got %v", err)
	}
	if !swapped {
		t.Fatal("swap hook never fired")
	}
	current, _ := os.ReadFile(copyPath)
	if string(current) != string(originalBytes) {
		t.Fatal("original copy bytes should be restored")
	}
	if !pathExists(keeperPath) || pathExists(backup) || pathExists(filepath.Join(service.root, ".wavetwin")) {
		t.Fatal("unexpected leftover files")
	}
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	digits := ""
	for value > 0 {
		digits = string(rune('0'+value%10)) + digits
		value /= 10
	}
	return digits
}

func TestScanUsesOpenFileDescriptorDuringPathnameSwap(t *testing.T) {
	useFakeAudio(t)
	root := filepath.Join(t.TempDir(), "music")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	paths := map[string][]byte{
		"a.wav": fingerprintCSV(testFP),
		"b.wav": fingerprintCSV(testOtherFP),
		"c.wav": fingerprintCSV(testFP),
	}
	for name, content := range paths {
		if err := os.WriteFile(filepath.Join(root, name), content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cPath := filepath.Join(root, "c.wav")
	cInfo, _ := os.Lstat(cPath)
	cBytes, _ := os.ReadFile(cPath)
	backup := filepath.Join(root, ".c.original.swap")
	baseFake := fingerprintOpenFile
	swapped := false
	fingerprintOpenFile = func(f *os.File) ([]int64, float64, error) {
		target, _ := os.Readlink(filepath.Join("/proc/self/fd", itoa(int(f.Fd()))))
		if !swapped && target == cPath {
			swapped = true
			if err := os.Rename(cPath, backup); err != nil {
				return nil, 0, err
			}
			if err := os.WriteFile(cPath, fingerprintCSV(testOtherFP), 0o644); err != nil {
				return nil, 0, err
			}
			if err := os.Chtimes(cPath, cInfo.ModTime(), cInfo.ModTime()); err != nil {
				return nil, 0, err
			}
			defer func() {
				_ = os.Remove(cPath)
				_ = os.Rename(backup, cPath)
			}()
		}
		return baseFake(f)
	}
	t.Cleanup(func() { fingerprintOpenFile = baseFake })
	database := NewDatabase(filepath.Join(t.TempDir(), "library.db"))
	if err := database.Initialize(); err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	outcome, err := RunScan(database, root, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !swapped {
		t.Fatal("swap hook never fired")
	}
	if outcome.Processed != 3 || outcome.Failed != 0 || len(outcome.Analysis.Groups) != 1 {
		t.Fatalf("unexpected outcome %+v", outcome)
	}
	names := []string{}
	for _, track := range outcome.Analysis.Groups[0].Tracks {
		names = append(names, track.Filename)
	}
	sortStrings(names)
	if len(names) != 2 || names[0] != "a.wav" || names[1] != "c.wav" {
		t.Fatalf("unexpected group %v", names)
	}
	final, _ := os.ReadFile(cPath)
	if string(final) != string(cBytes) {
		t.Fatal("original c.wav bytes should be restored")
	}
}

func TestScanRejectsPathSwappedToDecoyDuringFingerprint(t *testing.T) {
	useFakeAudio(t)
	root := filepath.Join(t.TempDir(), "music")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "song.wav")
	if err := os.WriteFile(target, fingerprintCSV(testFP), 0o644); err != nil {
		t.Fatal(err)
	}
	originalInfo, _ := os.Lstat(target)
	backup := filepath.Join(root, ".song.original.swap")
	decoy := fingerprintCSV(testOtherFP)
	database := NewDatabase(filepath.Join(t.TempDir(), "library.db"))
	if err := database.Initialize(); err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if _, err := database.SyncDiscovered([]DiscoveredFile{{Path: target, Filename: "song.wav", Size: originalInfo.Size(), Mtime: float64(originalInfo.ModTime().Unix()) + float64(originalInfo.ModTime().Nanosecond())/1e9}}); err != nil {
		t.Fatal(err)
	}
	baseFake := fingerprintOpenFile
	swapped := false
	fingerprintOpenFile = func(f *os.File) ([]int64, float64, error) {
		targetPath, _ := os.Readlink(filepath.Join("/proc/self/fd", itoa(int(f.Fd()))))
		if !swapped && targetPath == target {
			swapped = true
			if err := os.Rename(target, backup); err != nil {
				return nil, 0, err
			}
			if err := os.WriteFile(target, decoy, 0o644); err != nil {
				return nil, 0, err
			}
			if err := os.Chtimes(target, originalInfo.ModTime(), originalInfo.ModTime()); err != nil {
				return nil, 0, err
			}
		}
		return baseFake(f)
	}
	t.Cleanup(func() { fingerprintOpenFile = baseFake })
	outcome, err := RunScan(database, root, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !swapped {
		t.Fatal("swap hook never fired")
	}
	if outcome.Processed != 0 || outcome.Failed != 1 {
		t.Fatalf("unexpected outcome %+v", outcome)
	}
	processed, _ := database.ProcessedTracks()
	if len(processed) != 0 {
		t.Fatal("no tracks should be processed")
	}
	failed, _ := database.FailedTracks()
	if len(failed) != 1 || failed[0].Filename != "song.wav" {
		t.Fatalf("unexpected failed tracks %+v", failed)
	}
	current, _ := os.ReadFile(target)
	if string(current) != string(decoy) || !pathExists(backup) {
		t.Fatal("decoy and backup should remain")
	}
}
