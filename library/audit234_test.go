package library

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

func seedAndQuarantineDefault(t *testing.T, specs []seedSpec) (*Manager, *Service, map[string]int64, RemovalResult) {
	t.Helper()
	manager, service, ids := makeLibrary(t, specs)
	group := mustAnalysis(t, service).Groups[0]
	plan := planGroup(t, service, group.ID, ids["keeper.flac"])
	if specs != nil {
		// caller may have a specific keeper key; find recommended keeper track
		keeperFile := ""
		for _, track := range group.Tracks {
			if track.ID == group.RecommendedKeeperID {
				keeperFile = track.Filename
			}
		}
		for rel, id := range ids {
			if id == group.RecommendedKeeperID {
				keeperFile = rel
				break
			}
		}
		if keeperFile != "" && ids[keeperFile] != ids["keeper.flac"] {
			// Recreate plan using the recommended keeper to keep tests simple.
			group = mustAnalysis(t, service).Groups[0]
			plan = planGroup(t, service, group.ID, group.RecommendedKeeperID)
		}
	}
	result, err := service.ConfirmPlan(plan.Token, plan.Phrase)
	if err != nil {
		t.Fatalf("confirm: %v", err)
	}
	return manager, service, ids, result
}

type commitRaiseStore struct {
	Store
	recordAfter  error
	restoreAfter error
}

func (c *commitRaiseStore) RecordTrashBatch(batch TrashBatch) error {
	err := c.Store.RecordTrashBatch(batch)
	if err != nil {
		return err
	}
	return c.recordAfter
}

func (c *commitRaiseStore) MarkBatchRestored(batchID string, entries []TrashEntry, restoredAt string) error {
	err := c.Store.MarkBatchRestored(batchID, entries, restoredAt)
	if err != nil {
		return err
	}
	return c.restoreAfter
}

type panicAfterCommitStore struct {
	Store
	recordPanic  any
	restorePanic any
}

func (p *panicAfterCommitStore) RecordTrashBatch(batch TrashBatch) error {
	if err := p.Store.RecordTrashBatch(batch); err != nil {
		return err
	}
	panic(p.recordPanic)
}

func (p *panicAfterCommitStore) MarkBatchRestored(batchID string, entries []TrashEntry, restoredAt string) error {
	if err := p.Store.MarkBatchRestored(batchID, entries, restoredAt); err != nil {
		return err
	}
	panic(p.restorePanic)
}

func TestQuarantineCommitThenRaiseKeepsCommittedState(t *testing.T) {
	sentinel := errors.New("commit raised after write")
	cases := []struct {
		name  string
		store func(Store) Store
	}{
		{"error", func(store Store) Store { return &commitRaiseStore{Store: store, recordAfter: sentinel} }},
		{"panic", func(store Store) Store {
			return &panicAfterCommitStore{Store: store, recordPanic: "interrupt-after-commit"}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, service, ids := makeLibrary(t, nil)
			group := mustAnalysis(t, service).Groups[0]
			plan := planGroup(t, service, group.ID, ids["keeper.flac"])
			service.db = tc.store(service.db)
			result, err := service.ConfirmPlan(plan.Token, plan.Phrase)
			if err != nil {
				t.Fatalf("commit-then-raise after a persisted commit must return success, got %v", err)
			}
			if result.BatchID == "" || result.MovedCount != 2 {
				t.Fatalf("unexpected removal result after commit-then-raise: %+v", result)
			}
			_ = sentinel
			batches, _ := service.ListTrashBatches()
			if len(batches) != 1 || batches[0].State != "quarantined" || len(batches[0].Entries) != 2 {
				t.Fatalf("committed batch must remain: %+v", batches)
			}
			batchDir := filepath.Join(service.root, ".wavetwin", "trash", batches[0].BatchID)
			if !pathExists(filepath.Join(batchDir, "copy2.ogg")) || !pathExists(filepath.Join(batchDir, "low", "copy1.mp3")) {
				t.Fatal("files must stay in quarantine")
			}
			if pathExists(filepath.Join(service.root, "copy2.ogg")) || !pathExists(filepath.Join(service.root, "keeper.flac")) {
				t.Fatal("root state mismatch")
			}
			if track, _ := service.db.GetTrack(ids["copy2.ogg"]); track != nil {
				t.Fatal("removed track still present")
			}
			if manifest := readManifestFile(t, filepath.Join(batchDir, "manifest.json")); manifest["state"] != "quarantined" {
				t.Fatalf("manifest should be repaired quarantined: %+v", manifest)
			}
			if analysis := mustAnalysis(t, service); len(analysis.Groups) != 0 {
				t.Fatalf("analysis should reflect committed state, got %+v", analysis.Groups)
			}
			_, reloaded := reloadLibrary(t, service.manager.DataDir(), service.ID())
			if warnings := reloaded.ReconcileWarnings(); len(warnings) != 0 {
				t.Fatalf("unexpected reload warnings: %v", warnings)
			}
			if batches, _ := reloaded.ListTrashBatches(); len(batches) != 1 || batches[0].State != "quarantined" {
				t.Fatal("batch should remain quarantined after reload")
			}
			if !pathExists(filepath.Join(batchDir, "copy2.ogg")) || !pathExists(filepath.Join(service.root, "keeper.flac")) {
				t.Fatal("filesystem state should stay committed")
			}
		})
	}
}

func TestRestoreCommitThenRaiseKeepsCommittedState(t *testing.T) {
	sentinel := errors.New("restore raised after write")
	cases := []struct {
		name  string
		store func(Store) Store
	}{
		{"error", func(store Store) Store { return &commitRaiseStore{Store: store, restoreAfter: sentinel} }},
		{"panic", func(store Store) Store {
			return &panicAfterCommitStore{Store: store, restorePanic: "restore-interrupt-after-commit"}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, service, ids := makeLibrary(t, nil)
			group := mustAnalysis(t, service).Groups[0]
			plan := planGroup(t, service, group.ID, ids["keeper.flac"])
			confirmed, err := service.ConfirmPlan(plan.Token, plan.Phrase)
			if err != nil {
				t.Fatal(err)
			}
			service.db = tc.store(service.db)
			result, err := service.RestoreBatch(confirmed.BatchID)
			if err != nil {
				t.Fatalf("commit-then-raise after a persisted restore must return success, got %v", err)
			}
			if result.BatchID != confirmed.BatchID || result.RestoredCount != 2 {
				t.Fatalf("unexpected restore result after commit-then-raise: %+v", result)
			}
			_ = sentinel
			if !pathExists(filepath.Join(service.root, "copy2.ogg")) || !pathExists(filepath.Join(service.root, "low", "copy1.mp3")) {
				t.Fatal("restored files must remain in root")
			}
			if track, _ := service.db.GetTrack(ids["copy2.ogg"]); track == nil {
				t.Fatal("restored track missing")
			}
			batches, _ := service.ListTrashBatches()
			if len(batches) != 1 || batches[0].State != "restored" {
				t.Fatalf("batch should be restored: %+v", batches)
			}
			batchDir := filepath.Join(service.root, ".wavetwin", "trash", confirmed.BatchID)
			if manifest := readManifestFile(t, filepath.Join(batchDir, "manifest.json")); manifest["state"] != "restored" {
				t.Fatalf("manifest should be repaired restored: %+v", manifest)
			}
			_, reloaded := reloadLibrary(t, service.manager.DataDir(), service.ID())
			if warnings := reloaded.ReconcileWarnings(); len(warnings) != 0 {
				t.Fatalf("unexpected reload warnings: %v", warnings)
			}
			if batch, _ := reloaded.GetTrashBatch(confirmed.BatchID); batch == nil || batch.State != "restored" {
				t.Fatal("batch should stay restored after reload")
			}
		})
	}
}

func TestReconcileIgnoresForgedExtraPendingRestoreEntry(t *testing.T) {
	_, service, ids, result := seedAndQuarantineDefault(t, nil)
	root := service.root
	batchDir := filepath.Join(root, ".wavetwin", "trash", result.BatchID)
	if err := os.Rename(filepath.Join(batchDir, "copy2.ogg"), filepath.Join(root, "copy2.ogg")); err != nil {
		t.Fatal(err)
	}
	manifest := readManifestFile(t, filepath.Join(batchDir, "manifest.json"))
	manifest["state"] = "pending_restore"
	keeper := filepath.Join(root, "keeper.flac")
	keeperInfo, _ := os.Lstat(keeper)
	keeperTrack, _ := service.db.GetTrack(ids["keeper.flac"])
	entry := map[string]any{
		"track_id": keeperTrack.ID, "original_path": keeper, "relative_path": "keeper.flac",
		"filename": "keeper.flac", "size": keeperInfo.Size(),
		"mtime":    float64(keeperInfo.ModTime().Unix()) + float64(keeperInfo.ModTime().Nanosecond())/1e9,
		"duration": 10.0, "fingerprint": []any{1, 2, 3, 4, 5},
		"bitrate": 0, "sample_rate": 0, "codec": "flac", "title": "", "artist": "", "album": "",
	}
	entries := manifest["entries"].([]any)
	manifest["entries"] = append(entries, entry)
	if err := writeManifestPath(filepath.Join(batchDir, "manifest.json"), manifest); err != nil {
		t.Fatal(err)
	}
	keeperBytes, _ := os.ReadFile(keeper)
	_, reloaded := reloadLibrary(t, service.manager.DataDir(), service.ID())
	warnings := reloaded.ReconcileWarnings()
	if len(warnings) == 0 {
		t.Fatal("expected warnings")
	}
	foundUnexpected := false
	for _, warning := range warnings {
		if strings.Contains(warning, "unexpected entry") && strings.Contains(warning, "keeper.flac") {
			foundUnexpected = true
		}
	}
	if !foundUnexpected {
		t.Fatalf("expected unexpected entry warning, got %v", warnings)
	}
	currentKeeper, _ := os.ReadFile(keeper)
	if string(currentKeeper) != string(keeperBytes) {
		t.Fatal("keeper must not be modified")
	}
	if pathExists(filepath.Join(batchDir, "keeper.flac")) {
		t.Fatal("keeper must not be moved into trash")
	}
	if pathExists(filepath.Join(root, "copy2.ogg")) || !pathExists(filepath.Join(batchDir, "copy2.ogg")) {
		t.Fatal("DB-entry pending restore should roll back copy2")
	}
	batches, _ := reloaded.ListTrashBatches()
	if len(batches) != 1 || batches[0].State != "quarantined" {
		t.Fatalf("batch should stay quarantined: %+v", batches)
	}
	repaired := readManifestFile(t, filepath.Join(batchDir, "manifest.json"))
	if repaired["state"] != "quarantined" {
		t.Fatalf("manifest should be repaired quarantined: %+v", repaired)
	}
	relatives := []string{}
	for _, raw := range repaired["entries"].([]any) {
		relatives = append(relatives, raw.(map[string]any)["relative_path"].(string))
	}
	sort.Strings(relatives)
	if strings.Join(relatives, ",") != "copy2.ogg,low/copy1.mp3" {
		t.Fatalf("manifest entries should be authoritative DB entries, got %v", relatives)
	}
}

func TestReconcileRepairsManifestMismatchPartialAndExtras(t *testing.T) {
	t.Run("mismatched-state", func(t *testing.T) {
		_, service, _, result := seedAndQuarantineDefault(t, nil)
		batchDir := filepath.Join(service.root, ".wavetwin", "trash", result.BatchID)
		manifestPath := filepath.Join(batchDir, "manifest.json")
		manifest := readManifestFile(t, manifestPath)
		manifest["state"] = "restored"
		if err := writeManifestPath(manifestPath, manifest); err != nil {
			t.Fatal(err)
		}
		_, reloaded := reloadLibrary(t, service.manager.DataDir(), service.ID())
		warnings := reloaded.ReconcileWarnings()
		if len(warnings) == 0 || !containsWarning(warnings, "does not match the database") {
			t.Fatalf("expected mismatch warning, got %v", warnings)
		}
		if !pathExists(filepath.Join(batchDir, "copy2.ogg")) || !pathExists(filepath.Join(batchDir, "low", "copy1.mp3")) {
			t.Fatal("files must not move")
		}
		batch, _ := reloaded.GetTrashBatch(result.BatchID)
		if batch == nil || batch.State != "quarantined" {
			t.Fatal("batch should remain quarantined")
		}
		repaired := readManifestFile(t, manifestPath)
		if repaired["state"] != "quarantined" || len(repaired["entries"].([]any)) != 2 {
			t.Fatalf("manifest should be repaired: %+v", repaired)
		}
	})
	t.Run("partial-manifest", func(t *testing.T) {
		_, service, _, result := seedAndQuarantineDefault(t, nil)
		batchDir := filepath.Join(service.root, ".wavetwin", "trash", result.BatchID)
		manifestPath := filepath.Join(batchDir, "manifest.json")
		manifest := readManifestFile(t, manifestPath)
		entries := manifest["entries"].([]any)
		manifest["entries"] = entries[:1]
		if err := writeManifestPath(manifestPath, manifest); err != nil {
			t.Fatal(err)
		}
		_, reloaded := reloadLibrary(t, service.manager.DataDir(), service.ID())
		warnings := reloaded.ReconcileWarnings()
		if len(warnings) == 0 || !containsWarning(warnings, "missing database entries") {
			t.Fatalf("expected missing entries warning, got %v", warnings)
		}
		repaired := readManifestFile(t, manifestPath)
		if len(repaired["entries"].([]any)) != 2 {
			t.Fatalf("manifest should be canonicalized from DB: %+v", repaired)
		}
		if !pathExists(filepath.Join(batchDir, "copy2.ogg")) || !pathExists(filepath.Join(batchDir, "low", "copy1.mp3")) {
			t.Fatal("files must remain in quarantine")
		}
	})
	t.Run("extra-files", func(t *testing.T) {
		_, service, _, result := seedAndQuarantineDefault(t, nil)
		batchDir := filepath.Join(service.root, ".wavetwin", "trash", result.BatchID)
		if err := os.WriteFile(filepath.Join(batchDir, "unexpected.txt"), []byte("extra"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, reloaded := reloadLibrary(t, service.manager.DataDir(), service.ID())
		warnings := reloaded.ReconcileWarnings()
		if len(warnings) == 0 || !containsWarning(warnings, "unexpected files") {
			t.Fatalf("expected extra files warning, got %v", warnings)
		}
		if !pathExists(filepath.Join(batchDir, "unexpected.txt")) {
			t.Fatal("unexpected file must be left in place")
		}
		if !pathExists(filepath.Join(batchDir, "copy2.ogg")) {
			t.Fatal("expected file must stay")
		}
	})
}

func containsWarning(warnings []string, needle string) bool {
	for _, warning := range warnings {
		if strings.Contains(warning, needle) {
			return true
		}
	}
	return false
}

func setupPendingQuarantineOrphan(t *testing.T, contentOverride []byte) (*Manager, *Service, map[string]int64, string, string, string, string) {
	t.Helper()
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
	destInfo, _ := os.Lstat(destination)
	track, _ := service.db.GetTrack(ids["low/copy1.mp3"])
	if contentOverride != nil {
		if err := os.WriteFile(destination, contentOverride, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(destination, destInfo.ModTime(), destInfo.ModTime()); err != nil {
			t.Fatal(err)
		}
	}
	manifest := map[string]any{
		"version": 2, "state": "pending_quarantine", "batch_id": batch,
		"created_at": "2026-12-22T00:00:00+00:00", "library_root": service.root, "keepers": []any{},
		"entries": []any{map[string]any{
			"track_id": track.ID, "original_path": source, "relative_path": "low/copy1.mp3",
			"filename": "copy1.mp3", "size": track.Size, "mtime": track.Mtime,
			"duration": track.Duration, "fingerprint": []any{},
			"bitrate": 128000, "sample_rate": 44100, "codec": "mp3",
			"title": "", "artist": "", "album": "",
		}},
	}
	if err := writeManifestPath(filepath.Join(batchDir, "manifest.json"), manifest); err != nil {
		t.Fatal(err)
	}
	return manager, service, ids, source, destination, batchDir, string(original)
}

func TestReconcileOrphanPendingQuarantineValidation(t *testing.T) {
	t.Run("forged-wrong-track-id", func(t *testing.T) {
		manager, service, ids, source, destination, batchDir, _ := setupPendingQuarantineOrphan(t, nil)
		manifestPath := filepath.Join(batchDir, "manifest.json")
		manifest := readManifestFile(t, manifestPath)
		entry := manifest["entries"].([]any)[0].(map[string]any)
		entry["track_id"] = ids["low/copy1.mp3"] + 999
		if err := writeManifestPath(manifestPath, manifest); err != nil {
			t.Fatal(err)
		}
		_, reloaded := reloadLibrary(t, manager.DataDir(), service.ID())
		if len(reloaded.ReconcileWarnings()) == 0 || !strings.Contains(strings.Join(reloaded.ReconcileWarnings(), "\n"), "track id does not match") {
			t.Fatalf("expected track id mismatch warning, got %v", reloaded.ReconcileWarnings())
		}
		if pathExists(source) || !pathExists(destination) || !pathExists(batchDir) {
			t.Fatal("forged orphan file must be left untouched in quarantine")
		}
	})
	t.Run("forged-content", func(t *testing.T) {
		// Same size and mtime as the DB track, but different content.
		manager, service, _, source, destination, batchDir, _ := setupPendingQuarantineOrphan(t, fingerprintCSV(testOtherFP))
		_, reloaded := reloadLibrary(t, manager.DataDir(), service.ID())
		joined := strings.Join(reloaded.ReconcileWarnings(), "\n")
		if !strings.Contains(joined, "content does not match the library track") {
			t.Fatalf("expected content mismatch warning, got %v", reloaded.ReconcileWarnings())
		}
		if pathExists(source) || !pathExists(destination) || !pathExists(batchDir) {
			t.Fatal("forged content must stay in quarantine")
		}
	})
}

func TestReconcileOrphanPendingRestoreNeverMovesRootFiles(t *testing.T) {
	useFakeAudio(t)
	manager, _ := testManager(t)
	root := filepath.Join(t.TempDir(), "music")
	service, ids := seedLibrary(t, manager, root, []seedSpec{
		{Relative: "keeper.flac", Fingerprint: testFP, Duration: 10, Bitrate: 320000, SampleRate: 96000, Codec: "flac"},
		{Relative: "copy2.ogg", Fingerprint: testFP, Duration: 10, Bitrate: 128000, SampleRate: 44100, Codec: "ogg"},
	})
	keeperPath := filepath.Join(service.root, "keeper.flac")
	keeperInfo, _ := os.Lstat(keeperPath)
	keeperBytes, _ := os.ReadFile(keeperPath)
	track, _ := service.db.GetTrack(ids["keeper.flac"])
	batch := "20261222T000000Z-forged01"
	batchDir := filepath.Join(service.root, ".wavetwin", "trash", batch)
	if err := os.MkdirAll(batchDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := map[string]any{
		"version": 2, "state": "pending_restore", "batch_id": batch,
		"created_at": "2026-12-22T00:00:00+00:00", "library_root": service.root, "keepers": []any{},
		"entries": []any{map[string]any{
			"track_id": track.ID, "original_path": keeperPath, "relative_path": "keeper.flac",
			"filename": "keeper.flac", "size": keeperInfo.Size(),
			"mtime":    float64(keeperInfo.ModTime().Unix()) + float64(keeperInfo.ModTime().Nanosecond())/1e9,
			"duration": 10.0, "fingerprint": []any{1, 2, 3, 4, 5},
			"bitrate": 0, "sample_rate": 0, "codec": "flac", "title": "", "artist": "", "album": "",
		}},
	}
	if err := writeManifestPath(filepath.Join(batchDir, "manifest.json"), manifest); err != nil {
		t.Fatal(err)
	}
	_, reloaded := reloadLibrary(t, manager.DataDir(), service.ID())
	if len(reloaded.ReconcileWarnings()) == 0 || !containsWarning(reloaded.ReconcileWarnings(), "unexpected state") {
		t.Fatalf("expected orphan pending_restore warning, got %v", reloaded.ReconcileWarnings())
	}
	current, _ := os.ReadFile(keeperPath)
	if string(current) != string(keeperBytes) {
		t.Fatal("root keeper must not be modified")
	}
	if pathExists(filepath.Join(batchDir, "keeper.flac")) {
		t.Fatal("root keeper must never be moved into trash")
	}
	if !pathExists(batchDir) {
		t.Fatal("orphan batch folder should remain untouched")
	}
	// Unresolved orphan blocks scanning.
	if err := reloaded.StartScan(); err != nil {
		t.Fatal(err)
	}
	if err := reloaded.WaitForScan(5 * time.Second); err != nil {
		t.Fatal(err)
	}
	if progress := reloaded.ScanStatus(); progress.Phase != ScanPhaseFailed || !strings.Contains(strings.ToLower(progress.Message), "pending") {
		t.Fatalf("expected scan abort, got %+v", progress)
	}
}

func TestReconcileForgedPendingRestoreContentMismatchAndMissingFingerprint(t *testing.T) {
	t.Run("content-mismatch", func(t *testing.T) {
		manager, service, _, result := seedAndQuarantineDefault(t, []seedSpec{
			{Relative: "keeper.flac", Fingerprint: testFP, Duration: 10, Bitrate: 320000, SampleRate: 96000, Codec: "flac"},
			{Relative: "copy2.ogg", Fingerprint: testFP, Duration: 10, Bitrate: 128000, SampleRate: 44100, Codec: "ogg"},
		})
		root := service.root
		batchDir := filepath.Join(root, ".wavetwin", "trash", result.BatchID)
		manifestPath := filepath.Join(batchDir, "manifest.json")
		manifest := readManifestFile(t, manifestPath)
		manifest["state"] = "pending_restore"
		if err := writeManifestPath(manifestPath, manifest); err != nil {
			t.Fatal(err)
		}
		batchFile := filepath.Join(batchDir, "copy2.ogg")
		batchInfo, _ := os.Lstat(batchFile)
		discard := filepath.Join(t.TempDir(), "discarded")
		if err := os.Rename(batchFile, discard); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(root, "copy2.ogg")
		if err := os.WriteFile(target, fingerprintCSV(testOtherFP), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(target, batchInfo.ModTime(), batchInfo.ModTime()); err != nil {
			t.Fatal(err)
		}
		targetBytes, _ := os.ReadFile(target)
		_ = manager
		_, reloaded := reloadLibrary(t, service.manager.DataDir(), service.ID())
		if !containsWarning(reloaded.ReconcileWarnings(), "content does not match") {
			t.Fatalf("expected content mismatch warning, got %v", reloaded.ReconcileWarnings())
		}
		current, _ := os.ReadFile(target)
		if string(current) != string(targetBytes) {
			t.Fatal("root file must be left untouched")
		}
		if pathExists(batchFile) {
			t.Fatal("forged root file must not be moved into quarantine")
		}
	})
	t.Run("missing-fingerprint", func(t *testing.T) {
		_, service, _, result := seedAndQuarantineDefault(t, []seedSpec{
			{Relative: "keeper.flac", Fingerprint: testFP, Duration: 10, Bitrate: 320000, SampleRate: 96000, Codec: "flac"},
			{Relative: "copy2.ogg", Fingerprint: testFP, Duration: 10, Bitrate: 128000, SampleRate: 44100, Codec: "ogg"},
		})
		root := service.root
		batchDir := filepath.Join(root, ".wavetwin", "trash", result.BatchID)
		manifestPath := filepath.Join(batchDir, "manifest.json")
		manifest := readManifestFile(t, manifestPath)
		manifest["state"] = "pending_restore"
		if err := writeManifestPath(manifestPath, manifest); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(filepath.Join(batchDir, "copy2.ogg"), filepath.Join(root, "copy2.ogg")); err != nil {
			t.Fatal(err)
		}
		raw, err := sql.Open("sqlite", service.db.(*Database).Path())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := raw.Exec("UPDATE trash_entries SET fingerprint='' WHERE batch_id=?", result.BatchID); err != nil {
			t.Fatal(err)
		}
		raw.Close()
		_, reloaded := reloadLibrary(t, service.manager.DataDir(), service.ID())
		if !containsWarning(reloaded.ReconcileWarnings(), "no recorded fingerprint") {
			t.Fatalf("expected missing fingerprint warning, got %v", reloaded.ReconcileWarnings())
		}
		if !pathExists(filepath.Join(root, "copy2.ogg")) {
			t.Fatal("target must be left untouched when fingerprint missing")
		}
	})
}

func TestReconcileGenuinePendingRestoreWithRealFpcalc(t *testing.T) {
	useRealAudio(t)
	manager, _ := testManager(t)
	root := filepath.Join(t.TempDir(), "music")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	writeToneWAV(t, filepath.Join(root, "keeper.wav"), 4.0, 44100, 220.0, 0)
	data, _ := os.ReadFile(filepath.Join(root, "keeper.wav"))
	if err := os.WriteFile(filepath.Join(root, "copy.wav"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	service, _, err := manager.OpenLibrary(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.StartScan(); err != nil {
		t.Fatal(err)
	}
	if err := service.WaitForScan(30 * time.Second); err != nil {
		t.Fatal(err)
	}
	if service.ScanStatus().Phase != ScanPhaseDone {
		t.Fatalf("scan failed: %+v", service.ScanStatus())
	}
	analysis := mustAnalysis(t, service)
	if len(analysis.Groups) != 1 {
		failed, _ := service.FailedTracks()
		processed, _ := service.db.ProcessedTracks()
		errs := []string{}
		for _, track := range failed {
			if track.Error != nil {
				errs = append(errs, *track.Error)
			}
		}
		t.Fatalf("expected duplicate group, got %+v outcome=%+v failed=%+v processed=%d errs=%v", analysis, service.LastScanOutcome(), failed, len(processed), errs)
	}
	group := analysis.Groups[0]
	plan := planGroup(t, service, group.ID, group.RecommendedKeeperID)
	result, err := service.ConfirmPlan(plan.Token, plan.Phrase)
	if err != nil {
		t.Fatal(err)
	}
	batchDir := filepath.Join(service.root, ".wavetwin", "trash", result.BatchID)
	manifestPath := filepath.Join(batchDir, "manifest.json")
	manifest := readManifestFile(t, manifestPath)
	manifest["state"] = "pending_restore"
	if err := writeManifestPath(manifestPath, manifest); err != nil {
		t.Fatal(err)
	}
	// Determine which file was removed.
	batchFiles, _ := filepath.Glob(filepath.Join(batchDir, "*.wav"))
	if len(batchFiles) != 1 {
		t.Fatalf("expected one quarantined wav, got %v", batchFiles)
	}
	batchFile := batchFiles[0]
	target := filepath.Join(service.root, filepath.Base(batchFile))
	if err := os.Rename(batchFile, target); err != nil {
		t.Fatal(err)
	}
	_, reloaded := reloadLibrary(t, manager.DataDir(), service.ID())
	if warnings := reloaded.ReconcileWarnings(); len(warnings) != 0 {
		t.Fatalf("unexpected warnings with real fpcalc: %v", warnings)
	}
	if pathExists(target) || !pathExists(batchFile) {
		t.Fatal("genuine pending restore should roll back with real fingerprint verification")
	}
}

func TestScanReconcilesPendingQuarantineBeforeDiscovery(t *testing.T) {
	_, service, ids := makeLibrary(t, nil)
	root := service.root
	before := fileMap(root)
	group := mustAnalysis(t, service).Groups[0]
	plan := planGroup(t, service, group.ID, ids["keeper.flac"])
	base := service.db
	wrapped := &faultStore{Store: base, recordErr: databaseError("simulated record failure", nil), getErr: databaseError("simulated read failure", nil)}
	service.db = wrapped
	if _, err := service.ConfirmPlan(plan.Token, plan.Phrase); err == nil {
		t.Fatal("expected confirm error")
	}
	batchDirs, _ := filepath.Glob(filepath.Join(root, ".wavetwin", "trash", "*"))
	if len(batchDirs) != 1 {
		t.Fatalf("expected one pending batch, got %v", batchDirs)
	}
	manifest := readManifestFile(t, filepath.Join(batchDirs[0], "manifest.json"))
	if manifest["state"] != "pending_quarantine" {
		t.Fatal("manifest should be pending_quarantine")
	}
	if len(mustAllTracks(t, service)) != 3 {
		t.Fatal("tracks must remain in DB after unknown commit")
	}
	service.db = base
	if err := service.StartScan(); err != nil {
		t.Fatal(err)
	}
	if err := service.WaitForScan(10 * time.Second); err != nil {
		t.Fatal(err)
	}
	progress := service.ScanStatus()
	if progress.Phase != ScanPhaseDone {
		t.Fatalf("scan should succeed after reconciliation, got %+v", progress)
	}
	outcome := service.LastScanOutcome()
	if outcome == nil || outcome.Added != 0 || outcome.Changed != 0 || outcome.Pruned != 0 {
		t.Fatalf("unexpected outcome %+v", outcome)
	}
	if warnings := service.ReconcileWarnings(); len(warnings) != 0 {
		t.Fatalf("unexpected warnings %v", warnings)
	}
	assertFilesUnchanged(t, root, before)
	if len(mustAllTracks(t, service)) != 3 {
		t.Fatal("tracks must be restored")
	}
	if len(mustTrashBatches(t, service)) != 0 || pathExists(filepath.Join(root, ".wavetwin")) {
		t.Fatal("no quarantine leftovers expected")
	}
}

func TestScanAbortsWhenPendingQuarantineDatabaseReadStillFails(t *testing.T) {
	_, service, ids := makeLibrary(t, nil)
	root := service.root
	group := mustAnalysis(t, service).Groups[0]
	plan := planGroup(t, service, group.ID, ids["keeper.flac"])
	base := service.db
	failing := &faultStore{Store: base, recordErr: databaseError("simulated record failure", nil), getErr: databaseError("simulated read failure", nil)}
	service.db = failing
	if _, err := service.ConfirmPlan(plan.Token, plan.Phrase); err == nil {
		t.Fatal("expected confirm error")
	}
	batchDirs, _ := filepath.Glob(filepath.Join(root, ".wavetwin", "trash", "*"))
	if len(batchDirs) != 1 {
		t.Fatal("expected pending batch folder")
	}
	// Keep GetTrashBatch failing while AllTracks works during scan.
	service.db = &faultStore{Store: base, getErr: databaseError("simulated read failure", nil)}
	if err := service.StartScan(); err != nil {
		t.Fatal(err)
	}
	if err := service.WaitForScan(10 * time.Second); err != nil {
		t.Fatal(err)
	}
	progress := service.ScanStatus()
	if progress.Phase != ScanPhaseFailed || !strings.Contains(strings.ToLower(progress.Message), "quarantine") || !strings.Contains(strings.ToLower(progress.Message), "pending") {
		t.Fatalf("scan should abort with pending quarantine message, got %+v", progress)
	}
	if !containsWarning(service.ReconcileWarnings(), "simulated read failure") {
		t.Fatalf("expected database read warning, got %v", service.ReconcileWarnings())
	}
	if service.LastScanOutcome() != nil {
		t.Fatal("no outcome on aborted scan")
	}
	if len(mustAllTracks(t, service)) != 3 {
		t.Fatal("tracks must not be pruned")
	}
	if pathExists(filepath.Join(root, "copy2.ogg")) || pathExists(filepath.Join(root, "low", "copy1.mp3")) {
		t.Fatal("files must still be in quarantine")
	}
	if !pathExists(filepath.Join(batchDirs[0], "copy2.ogg")) || !pathExists(filepath.Join(batchDirs[0], "low", "copy1.mp3")) {
		t.Fatal("quarantined files must remain")
	}
	// Restart with working DB restores pending files.
	service.db = base
	_, reloaded := reloadLibrary(t, service.manager.DataDir(), service.ID())
	if warnings := reloaded.ReconcileWarnings(); len(warnings) != 0 {
		t.Fatalf("unexpected warnings on working reload: %v", warnings)
	}
	if pathExists(batchDirs[0]) || !pathExists(filepath.Join(root, "copy2.ogg")) || !pathExists(filepath.Join(root, "low", "copy1.mp3")) {
		t.Fatal("reconciliation on restart should restore files")
	}
	if len(mustAllTracks(t, reloaded)) != 3 {
		t.Fatal("tracks should remain after restart reconciliation")
	}
}

func mustTrashBatches(t *testing.T, service *Service) []TrashBatch {
	t.Helper()
	batches, err := service.ListTrashBatches()
	if err != nil {
		t.Fatal(err)
	}
	return batches
}

func TestScanAbortsWhenManifestDeletedAndQuarantineDBReadFails(t *testing.T) {
	_, service, ids := makeLibrary(t, nil)
	root := service.root
	group := mustAnalysis(t, service).Groups[0]
	plan := planGroup(t, service, group.ID, ids["keeper.flac"])
	base := service.db
	wrapped := &faultStore{Store: base, recordErr: databaseError("simulated record failure", nil), getErr: databaseError("simulated read failure", nil)}
	service.db = wrapped
	if _, err := service.ConfirmPlan(plan.Token, plan.Phrase); err == nil {
		t.Fatal("expected confirm error")
	}
	batchDirs, _ := filepath.Glob(filepath.Join(root, ".wavetwin", "trash", "*"))
	if len(batchDirs) != 1 {
		t.Fatal("expected one pending batch")
	}
	batchDir := batchDirs[0]
	manifestPath := filepath.Join(batchDir, "manifest.json")
	manifestBytes, _ := os.ReadFile(manifestPath)
	if manifestBytes == nil {
		t.Fatal("missing manifest")
	}
	if err := os.Remove(manifestPath); err != nil {
		t.Fatal(err)
	}
	if err := service.StartScan(); err != nil {
		t.Fatal(err)
	}
	if err := service.WaitForScan(10 * time.Second); err != nil {
		t.Fatal(err)
	}
	progress := service.ScanStatus()
	if progress.Phase != ScanPhaseFailed || !strings.Contains(strings.ToLower(progress.Message), "quarantine") || !strings.Contains(strings.ToLower(progress.Message), "pending") {
		t.Fatalf("expected failed scan progress, got %+v", progress)
	}
	warnings := service.ReconcileWarnings()
	if !containsWarning(warnings, "Could not inspect database for quarantine") || !containsWarning(warnings, "no readable manifest") {
		t.Fatalf("unexpected warnings %v", warnings)
	}
	if service.LastScanOutcome() != nil || len(mustAllTracks(t, service)) != 3 {
		t.Fatal("scan abort must not prune tracks")
	}
	if pathExists(filepath.Join(root, "copy2.ogg")) || !pathExists(filepath.Join(batchDir, "copy2.ogg")) {
		t.Fatal("files must stay in trash")
	}
	if err := os.WriteFile(manifestPath, manifestBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	service.db = base
	_, reloaded := reloadLibrary(t, service.manager.DataDir(), service.ID())
	if warnings := reloaded.ReconcileWarnings(); len(warnings) != 0 {
		t.Fatalf("unexpected warnings after DB fixed: %v", warnings)
	}
	if !pathExists(filepath.Join(root, "copy2.ogg")) || pathExists(batchDir) {
		t.Fatal("reload should restore files and remove batch folder")
	}
	if err := reloaded.StartScan(); err != nil {
		t.Fatal(err)
	}
	if err := reloaded.WaitForScan(10 * time.Second); err != nil {
		t.Fatal(err)
	}
	if reloaded.ScanStatus().Phase != ScanPhaseDone {
		t.Fatalf("scan should succeed after recovery, got %+v", reloaded.ScanStatus())
	}
}

func TestReconcileHandlesRawSQLiteErrorsOnInitAndScan(t *testing.T) {
	_, service, ids, result := seedAndQuarantineDefault(t, []seedSpec{
		{Relative: "keeper.flac", Fingerprint: testFP, Duration: 10, Bitrate: 320000, SampleRate: 96000, Codec: "flac"},
		{Relative: "copy2.ogg", Fingerprint: testFP, Duration: 10, Bitrate: 128000, SampleRate: 44100, Codec: "ogg"},
	})
	root := service.root
	batchDir := filepath.Join(root, ".wavetwin", "trash", result.BatchID)
	base := service.db
	wrapped := &faultStore{Store: base, tracksErr: errors.New("disk I/O error"), getErr: errors.New("disk I/O error")}
	reloaded, err := newService(service.ID(), root, wrapped, nil, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	initWarnings := reloaded.ReconcileWarnings()
	if !containsWarning(initWarnings, "disk I/O error") || !containsWarning(initWarnings, "Could not inspect database for quarantine") {
		t.Fatalf("unexpected init warnings %v", initWarnings)
	}
	if len(mustAllTracks(t, service)) == 0 {
		t.Fatal("original db tracks should remain")
	}
	if err := reloaded.StartScan(); err != nil {
		t.Fatal(err)
	}
	if err := reloaded.WaitForScan(10 * time.Second); err != nil {
		t.Fatal(err)
	}
	progress := reloaded.ScanStatus()
	if progress.Phase != ScanPhaseFailed || !strings.Contains(strings.ToLower(progress.Message), "quarantine") || !strings.Contains(strings.ToLower(progress.Message), "pending") {
		t.Fatalf("expected abort scan, got %+v", progress)
	}
	scanWarnings := reloaded.ReconcileWarnings()
	if !containsWarning(scanWarnings, "disk I/O error") {
		t.Fatalf("expected disk I/O warning on scan, got %v", scanWarnings)
	}
	if reloaded.LastScanOutcome() != nil {
		t.Fatal("no outcome on aborted scan")
	}
	if !pathExists(filepath.Join(batchDir, "copy2.ogg")) || pathExists(filepath.Join(root, "copy2.ogg")) {
		t.Fatal("files should stay quarantined")
	}
	_ = ids
}

func TestCleanQuarantinedAndRestoredBatchesAllowScanning(t *testing.T) {
	specs := []seedSpec{
		{Relative: "keep-a.flac", Fingerprint: testFP, Duration: 10, Bitrate: 320000, SampleRate: 96000, Codec: "flac"},
		{Relative: "copy-a.mp3", Fingerprint: testFP, Duration: 10, Bitrate: 128000, SampleRate: 44100, Codec: "mp3"},
		{Relative: "keep-b.flac", Fingerprint: testOtherFP, Duration: 10, Bitrate: 320000, SampleRate: 96000, Codec: "flac"},
		{Relative: "copy-b.mp3", Fingerprint: testOtherFP, Duration: 10, Bitrate: 128000, SampleRate: 44100, Codec: "mp3"},
	}
	_, service, ids := makeLibrary(t, specs)
	analysis := mustAnalysis(t, service)
	var groupA, groupB DuplicateGroup
	for _, group := range analysis.Groups {
		if containsID(group.MemberIDs, ids["keep-a.flac"]) {
			groupA = group
		} else {
			groupB = group
		}
	}
	planA := planGroup(t, service, groupA.ID, ids["keep-a.flac"])
	resultA, err := service.ConfirmPlan(planA.Token, planA.Phrase)
	if err != nil {
		t.Fatal(err)
	}
	planB := planGroup(t, service, groupB.ID, ids["keep-b.flac"])
	resultB, err := service.ConfirmPlan(planB.Token, planB.Phrase)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.RestoreBatch(resultB.BatchID); err != nil {
		t.Fatal(err)
	}
	trashDir := filepath.Join(service.root, ".wavetwin", "trash")
	emptyBatch := filepath.Join(trashDir, "20261222T000000Z-empty001")
	if err := os.MkdirAll(emptyBatch, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := service.StartScan(); err != nil {
		t.Fatal(err)
	}
	if err := service.WaitForScan(10 * time.Second); err != nil {
		t.Fatal(err)
	}
	progress := service.ScanStatus()
	if progress.Phase != ScanPhaseDone {
		t.Fatalf("scan should succeed with clean batches, got %+v", progress)
	}
	if warnings := service.ReconcileWarnings(); len(warnings) != 0 {
		t.Fatalf("unexpected warnings %v", warnings)
	}
	if service.LastScanOutcome() == nil {
		t.Fatal("expected scan outcome")
	}
	if pathExists(emptyBatch) {
		t.Fatal("empty orphan batch folder should be removed")
	}
	if count := len(mustAllTracks(t, service)); count != 3 {
		t.Fatalf("expected 3 tracks, got %d", count)
	}
	_ = resultA
}

func containsID(ids []int64, wanted int64) bool {
	for _, id := range ids {
		if id == wanted {
			return true
		}
	}
	return false
}

func TestDatabaseReadMethodsWrapErrorsAndInitializeErrors(t *testing.T) {
	db := NewDatabase(filepath.Join(t.TempDir(), "library.db"))
	if err := db.Initialize(); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", db.Path())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec("DROP TABLE tracks; DROP TABLE trash_batches; DROP TABLE trash_entries"); err != nil {
		t.Fatal(err)
	}
	raw.Close()
	if _, err := db.AllTracks(); err == nil || CodeOf(err) != CodeDatabase || !strings.Contains(err.Error(), "Could not read tracks") || !strings.Contains(err.Error(), "no such table") {
		t.Fatalf("unexpected AllTracks error %v", err)
	}
	if _, err := db.GetTrashBatch("batch-1"); err == nil || !strings.Contains(err.Error(), "Could not read quarantine batch") {
		t.Fatalf("unexpected GetTrashBatch error %v", err)
	}
	if _, err := db.ListTrashBatches(); err == nil || !strings.Contains(err.Error(), "Could not list quarantine batches") {
		t.Fatalf("unexpected ListTrashBatches error %v", err)
	}
	db.Close()
	// Initialize wraps OS/SQLite errors.
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	bad := NewDatabase(filepath.Join(blocker, "child.db"))
	if err := bad.Initialize(); err == nil || CodeOf(err) != CodeDatabase || !strings.Contains(err.Error(), "Could not open library database") {
		t.Fatalf("expected wrapped initialize error, got %v", err)
	}
	badDir := NewDatabase(t.TempDir())
	if err := badDir.Initialize(); err == nil || !strings.Contains(err.Error(), "Could not open library database") {
		t.Fatalf("expected wrapped directory initialize error, got %v", err)
	}
}

func TestFalsePositiveArchiveSurvivesSplitBatchesAndRepeatedCycles(t *testing.T) {
	fpA := []int64{1, 2, 3, 4, 5}
	fpB := []int64{11, 12, 13, 14, 15}
	for _, restoreBFirst := range []bool{true, false} {
		name := "c-first"
		if restoreBFirst {
			name = "b-first"
		}
		t.Run(name, func(t *testing.T) {
			_, service, ids := makeLibrary(t, []seedSpec{
				{Relative: "a.flac", Fingerprint: fpA, Duration: 10, Bitrate: 320000, SampleRate: 96000, Codec: "flac"},
				{Relative: "b.mp3", Fingerprint: fpA, Duration: 10, Bitrate: 128000, SampleRate: 44100, Codec: "mp3"},
				{Relative: "c.flac", Fingerprint: fpB, Duration: 10, Bitrate: 320000, SampleRate: 96000, Codec: "flac"},
				{Relative: "d.mp3", Fingerprint: fpB, Duration: 10, Bitrate: 128000, SampleRate: 44100, Codec: "mp3"},
			})
			bID, cID := ids["b.mp3"], ids["c.flac"]
			if _, err := service.db.AddFalsePositives([][2]int64{{bID, cID}}, "2026-01-01T00:00:00+00:00"); err != nil {
				t.Fatal(err)
			}
			analysis := mustAnalysis(t, service)
			var groupAB, groupCD DuplicateGroup
			for _, group := range analysis.Groups {
				if containsID(group.MemberIDs, ids["a.flac"]) {
					groupAB = group
				}
				if containsID(group.MemberIDs, ids["c.flac"]) {
					groupCD = group
				}
			}
			planB := planGroup(t, service, groupAB.ID, ids["a.flac"])
			resultB, err := service.ConfirmPlan(planB.Token, planB.Phrase)
			if err != nil {
				t.Fatal(err)
			}
			planC := planGroup(t, service, groupCD.ID, ids["d.mp3"])
			resultC, err := service.ConfirmPlan(planC.Token, planC.Phrase)
			if err != nil {
				t.Fatal(err)
			}
			pair := canonicalPair(bID, cID)
			if hasPair(t, service, pair) {
				t.Fatal("pair should not be active with both endpoints quarantined")
			}
			if archivedCount(t, service, pair) != 1 {
				t.Fatal("archived pair should be kept")
			}
			first, second := resultB.BatchID, resultC.BatchID
			if !restoreBFirst {
				first, second = second, first
			}
			if _, err := service.RestoreBatch(first); err != nil {
				t.Fatal(err)
			}
			if hasPair(t, service, pair) {
				t.Fatal("pair must not reactivate with one endpoint still quarantined")
			}
			if archivedCount(t, service, pair) != 1 {
				t.Fatal("archived pair must survive first restore")
			}
			if _, err := service.RestoreBatch(second); err != nil {
				t.Fatal(err)
			}
			if !hasPair(t, service, pair) {
				t.Fatal("pair should reactivate when both endpoints live")
			}
			for cycle := 0; cycle < 2; cycle++ {
				analysis := mustAnalysis(t, service)
				for _, group := range analysis.Groups {
					if containsID(group.MemberIDs, ids["a.flac"]) {
						plan := planGroup(t, service, group.ID, ids["a.flac"])
						res, err := service.ConfirmPlan(plan.Token, plan.Phrase)
						if err != nil {
							t.Fatal(err)
						}
						if hasPair(t, service, pair) {
							t.Fatal("pair should be archived during cycle")
						}
						if _, err := service.RestoreBatch(res.BatchID); err != nil {
							t.Fatal(err)
						}
						if !hasPair(t, service, pair) {
							t.Fatal("pair should reactivate after cycle B")
						}
					}
				}
				analysis = mustAnalysis(t, service)
				for _, group := range analysis.Groups {
					if containsID(group.MemberIDs, ids["c.flac"]) {
						plan := planGroup(t, service, group.ID, ids["d.mp3"])
						res, err := service.ConfirmPlan(plan.Token, plan.Phrase)
						if err != nil {
							t.Fatal(err)
						}
						if _, err := service.RestoreBatch(res.BatchID); err != nil {
							t.Fatal(err)
						}
						if !hasPair(t, service, pair) {
							t.Fatal("pair should reactivate after cycle C")
						}
					}
				}
			}
		})
	}
}

func canonicalPair(a, b int64) [2]int64 {
	if a > b {
		return [2]int64{b, a}
	}
	return [2]int64{a, b}
}

func hasPair(t *testing.T, service *Service, pair [2]int64) bool {
	t.Helper()
	pairs, err := service.db.FalsePositivePairs()
	if err != nil {
		t.Fatal(err)
	}
	_, ok := pairs[pair]
	return ok
}

func archivedCount(t *testing.T, service *Service, pair [2]int64) int {
	t.Helper()
	raw, err := sql.Open("sqlite", service.db.(*Database).Path())
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	var count int
	if err := raw.QueryRow("SELECT COUNT(*) FROM archived_false_positives WHERE track_a=? AND track_b=?", pair[0], pair[1]).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestReprocessedAndPrunedEndpointsDropArchivedFalsePositive(t *testing.T) {
	specs := []seedSpec{
		{Relative: "a.flac", Fingerprint: testFP, Duration: 10, Bitrate: 320000, SampleRate: 96000, Codec: "flac"},
		{Relative: "b.mp3", Fingerprint: testFP, Duration: 10, Bitrate: 128000, SampleRate: 44100, Codec: "mp3"},
		{Relative: "c.flac", Fingerprint: testOtherFP, Duration: 10, Bitrate: 320000, SampleRate: 96000, Codec: "flac"},
		{Relative: "d.mp3", Fingerprint: testOtherFP, Duration: 10, Bitrate: 128000, SampleRate: 44100, Codec: "mp3"},
	}
	t.Run("reprocessed", func(t *testing.T) {
		_, service, ids := makeLibrary(t, specs)
		bID, cID := ids["b.mp3"], ids["c.flac"]
		if _, err := service.db.AddFalsePositives([][2]int64{{bID, cID}}, testNowISO()); err != nil {
			t.Fatal(err)
		}
		group := groupContaining(t, service, ids["a.flac"])
		plan := planGroup(t, service, group.ID, ids["a.flac"])
		result, err := service.ConfirmPlan(plan.Token, plan.Phrase)
		if err != nil {
			t.Fatal(err)
		}
		pair := canonicalPair(bID, cID)
		if archivedCount(t, service, pair) != 1 {
			t.Fatal("expected archive")
		}
		tracks := mustAllTracks(t, service)
		var discovered []DiscoveredFile
		for _, track := range tracks {
			size := track.Size
			if track.ID == cID {
				size++
			}
			discovered = append(discovered, DiscoveredFile{Path: track.Path, Filename: track.Filename, Size: size, Mtime: track.Mtime})
		}
		if _, err := service.db.SyncDiscovered(discovered); err != nil {
			t.Fatal(err)
		}
		if archivedCount(t, service, pair) != 0 {
			t.Fatal("reprocessed endpoint should drop archive")
		}
		if _, err := service.RestoreBatch(result.BatchID); err != nil {
			t.Fatal(err)
		}
		if hasPair(t, service, pair) {
			t.Fatal("pair must not reactivate after endpoint reprocessing")
		}
	})
	t.Run("pruned", func(t *testing.T) {
		_, service, ids := makeLibrary(t, specs)
		bID, cID := ids["b.mp3"], ids["c.flac"]
		if _, err := service.db.AddFalsePositives([][2]int64{{bID, cID}}, testNowISO()); err != nil {
			t.Fatal(err)
		}
		group := groupContaining(t, service, ids["a.flac"])
		plan := planGroup(t, service, group.ID, ids["a.flac"])
		result, err := service.ConfirmPlan(plan.Token, plan.Phrase)
		if err != nil {
			t.Fatal(err)
		}
		pair := canonicalPair(bID, cID)
		if archivedCount(t, service, pair) != 1 {
			t.Fatal("expected archive")
		}
		tracks := mustAllTracks(t, service)
		var discovered []DiscoveredFile
		for _, track := range tracks {
			if track.ID == cID {
				continue
			}
			discovered = append(discovered, DiscoveredFile{Path: track.Path, Filename: track.Filename, Size: track.Size, Mtime: track.Mtime})
		}
		if _, err := service.db.SyncDiscovered(discovered); err != nil {
			t.Fatal(err)
		}
		if archivedCount(t, service, pair) != 0 {
			t.Fatal("pruned endpoint should drop archive")
		}
		if _, err := service.RestoreBatch(result.BatchID); err != nil {
			t.Fatal(err)
		}
		if hasPair(t, service, pair) {
			t.Fatal("pair must not reactivate after endpoint pruned")
		}
	})
}

func groupContaining(t *testing.T, service *Service, id int64) DuplicateGroup {
	t.Helper()
	for _, group := range mustAnalysis(t, service).Groups {
		if containsID(group.MemberIDs, id) {
			return group
		}
	}
	t.Fatalf("no group containing %d", id)
	return DuplicateGroup{}
}

func TestReconcileWarnsOnMissingOrModifiedQuarantinedFiles(t *testing.T) {
	t.Run("missing-trash-file", func(t *testing.T) {
		_, service, _, result := seedAndQuarantineDefault(t, nil)
		batchDir := filepath.Join(service.root, ".wavetwin", "trash", result.BatchID)
		missing := filepath.Join(batchDir, "copy2.ogg")
		if err := os.Remove(missing); err != nil {
			t.Fatal(err)
		}
		_, reloaded := reloadLibrary(t, service.manager.DataDir(), service.ID())
		warnings := reloaded.ReconcileWarnings()
		if len(warnings) == 0 || !containsWarning(warnings, "Quarantined file is missing") || !containsWarning(warnings, missing) {
			t.Fatalf("expected missing quarantined file warning, got %v", warnings)
		}
		batches, err := reloaded.ListTrashBatches()
		if err != nil {
			t.Fatal(err)
		}
		if len(batches) != 1 || batches[0].State != "quarantined" || len(batches[0].Entries) != 2 {
			t.Fatalf("batch listing should remain authoritative: %+v", batches)
		}
	})

	t.Run("modified-size", func(t *testing.T) {
		_, service, _, result := seedAndQuarantineDefault(t, nil)
		batchDir := filepath.Join(service.root, ".wavetwin", "trash", result.BatchID)
		changed := filepath.Join(batchDir, "copy2.ogg")
		if err := os.WriteFile(changed, []byte("tampered"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, reloaded := reloadLibrary(t, service.manager.DataDir(), service.ID())
		warnings := reloaded.ReconcileWarnings()
		if len(warnings) == 0 || !containsWarning(warnings, "Quarantined file changed size") || !containsWarning(warnings, changed) {
			t.Fatalf("expected changed size warning, got %v", warnings)
		}
		data, err := os.ReadFile(changed)
		if err != nil || string(data) != "tampered" {
			t.Fatalf("tampered quarantined file should be left untouched: %q %v", data, err)
		}
	})

	t.Run("missing-batch-folder", func(t *testing.T) {
		_, service, _, result := seedAndQuarantineDefault(t, nil)
		batchDir := filepath.Join(service.root, ".wavetwin", "trash", result.BatchID)
		if err := os.RemoveAll(batchDir); err != nil {
			t.Fatal(err)
		}
		_, reloaded := reloadLibrary(t, service.manager.DataDir(), service.ID())
		warnings := reloaded.ReconcileWarnings()
		if len(warnings) == 0 || !containsWarning(warnings, "Quarantine batch folder is missing") || !containsWarning(warnings, result.BatchID) {
			t.Fatalf("expected missing batch folder warning, got %v", warnings)
		}
	})

	t.Run("pending-restore-both-missing", func(t *testing.T) {
		_, service, _, result := seedAndQuarantineDefault(t, nil)
		batchDir := filepath.Join(service.root, ".wavetwin", "trash", result.BatchID)
		if err := os.Remove(filepath.Join(batchDir, "copy2.ogg")); err != nil {
			t.Fatal(err)
		}
		manifestPath := filepath.Join(batchDir, "manifest.json")
		manifest := readManifestFile(t, manifestPath)
		manifest["state"] = "pending_restore"
		if err := writeManifestPath(manifestPath, manifest); err != nil {
			t.Fatal(err)
		}
		warnings, unresolved, err := ReconcileTrashBatchesDetailed(service.root, service.db, &service.rootIdentity)
		if err != nil {
			t.Fatal(err)
		}
		if !unresolved {
			t.Fatal("pending restore missing both copies must remain unresolved")
		}
		if len(warnings) == 0 || !containsWarning(warnings, "missing from both") {
			t.Fatalf("expected both-missing pending restore warning, got %v", warnings)
		}
		_, reloaded := reloadLibrary(t, service.manager.DataDir(), service.ID())
		if !containsWarning(reloaded.ReconcileWarnings(), "missing from both") {
			t.Fatalf("expected warning on service reload, got %v", reloaded.ReconcileWarnings())
		}
	})
}
