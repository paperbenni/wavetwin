package library

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"app/audio"
)

func planGroup(t *testing.T, service *Service, groupID string, keeperID int64) *RemovalPlan {
	t.Helper()
	plan, err := service.CreateGroupPlan(groupID, keeperID)
	if err != nil {
		t.Fatalf("create plan: %v", err)
	}
	return plan
}

func TestGroupPlanConfirmQuarantineRestoreRoundTrip(t *testing.T) {
	manager, service, ids := makeLibrary(t, nil)
	before := fileMap(service.root)
	group := mustAnalysis(t, service).Groups[0]
	if group.RecommendedKeeperID != ids["keeper.flac"] {
		t.Fatalf("unexpected keeper %d", group.RecommendedKeeperID)
	}
	plan := planGroup(t, service, group.ID, ids["keeper.flac"])
	if plan.Phrase != "remove 2 files" || plan.RemovalCount() != 2 || plan.Bulk {
		t.Fatalf("unexpected plan %+v", plan)
	}
	expectedBytes := plan.TotalBytes()
	gotPlan, err := service.GetPlan(plan.Token)
	if err != nil || gotPlan.Token != plan.Token || gotPlan.Phrase != plan.Phrase {
		t.Fatalf("get plan failed: %+v %v", gotPlan, err)
	}
	result, err := service.ConfirmPlan(plan.Token, plan.Phrase)
	if err != nil {
		t.Fatalf("confirm failed: %v", err)
	}
	if result.MovedCount != 2 || result.TotalBytes != expectedBytes {
		t.Fatalf("unexpected result %+v", result)
	}
	if pathExists(filepath.Join(service.root, "copy2.ogg")) || pathExists(filepath.Join(service.root, "low", "copy1.mp3")) {
		t.Fatal("removals should be gone from root")
	}
	if !pathExists(filepath.Join(service.root, "keeper.flac")) {
		t.Fatal("keeper must remain")
	}
	if analysis := mustAnalysis(t, service); len(analysis.Groups) != 0 {
		t.Fatalf("expected no groups after quarantine, got %+v", analysis.Groups)
	}
	batches, err := service.ListTrashBatches()
	if err != nil || len(batches) != 1 {
		t.Fatalf("expected one batch, got %v %v", batches, err)
	}
	batch := batches[0]
	if batch.State != "quarantined" || len(batch.Entries) != 2 || batch.TotalBytes != expectedBytes || batch.KeeperSummary != "keeper.flac" {
		t.Fatalf("unexpected batch %+v", batch)
	}
	for _, entry := range batch.Entries {
		if !entry.MetadataFresh || len(entry.Fingerprint) != 5 {
			t.Fatalf("entry should have fresh metadata/fingerprint: %+v", entry)
		}
	}
	batchDir := filepath.Join(service.root, ".wavetwin", "trash", batch.BatchID)
	if !pathExists(filepath.Join(batchDir, "copy2.ogg")) || !pathExists(filepath.Join(batchDir, "low", "copy1.mp3")) {
		t.Fatal("quarantine files missing")
	}
	manifest := readManifestFile(t, filepath.Join(batchDir, "manifest.json"))
	if manifest["state"] != "quarantined" || manifest["batch_id"] != batch.BatchID {
		t.Fatalf("unexpected manifest %+v", manifest)
	}
	// GetPlan after confirm is single-use.
	if _, err := service.GetPlan(plan.Token); CodeOf(err) != CodePlanUsed {
		t.Fatalf("expected plan_used, got %v", err)
	}
	// Restore round trip is byte-identical.
	restoreResult, err := service.RestoreBatch(batch.BatchID)
	if err != nil {
		t.Fatalf("restore failed: %v", err)
	}
	if restoreResult.RestoredCount != 2 || len(restoreResult.TargetPaths) != 2 {
		t.Fatalf("unexpected restore result %+v", restoreResult)
	}
	after := fileMap(service.root)
	if len(after) != len(before) {
		t.Fatalf("file map size changed: %d vs %d", len(after), len(before))
	}
	for name, data := range before {
		if string(after[name]) != string(data) {
			t.Fatalf("file %s content changed after restore", name)
		}
	}
	batches, _ = service.ListTrashBatches()
	if batches[0].State != "restored" || batches[0].RestoredAt == nil {
		t.Fatalf("batch should be restored: %+v", batches[0])
	}
	manifest = readManifestFile(t, filepath.Join(batchDir, "manifest.json"))
	if manifest["state"] != "restored" {
		t.Fatalf("manifest should be restored: %+v", manifest)
	}
	restoredTrack := findTrack(t, service, "copy2.ogg")
	if !restoredTrack.Processed || len(restoredTrack.Fingerprint) != 5 {
		t.Fatalf("restored track should be processed: %+v", restoredTrack)
	}
	if analysis := mustAnalysis(t, service); len(analysis.Groups) != 1 {
		t.Fatalf("expected group to re-form after restore, got %+v", analysis.Groups)
	}
	entries, err := manager.ListLibraries()
	if err != nil || len(entries) != 1 {
		t.Fatalf("manager entries %v %v", entries, err)
	}
	if entries[0].TrackCount != 3 || entries[0].GroupCount != 1 {
		t.Fatalf("summary should refresh after restore: %+v", entries[0])
	}
}

func readManifestFile(t *testing.T, path string) map[string]any {
	t.Helper()
	fd, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer fd.Close()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	_ = info
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	dec := jsonNewDecoderBytes(data)
	var result map[string]any
	if err := dec.Decode(&result); err != nil {
		t.Fatal(err)
	}
	return result
}

func mustAnalysis(t *testing.T, service *Service) AnalysisResult {
	t.Helper()
	analysis, err := service.Analysis()
	if err != nil {
		t.Fatalf("analysis: %v", err)
	}
	return analysis
}

func TestSingleRemovalUsesSingularPhrase(t *testing.T) {
	_, service, ids := makeLibrary(t, []seedSpec{
		{Relative: "keeper.flac", Fingerprint: testFP, Duration: 10, Bitrate: 320000, SampleRate: 96000, Codec: "flac"},
		{Relative: "copy2.ogg", Fingerprint: testFP, Duration: 10, Bitrate: 128000, SampleRate: 44100, Codec: "ogg"},
	})
	group := mustAnalysis(t, service).Groups[0]
	plan := planGroup(t, service, group.ID, ids["keeper.flac"])
	if plan.Phrase != "remove 1 file" {
		t.Fatalf("unexpected phrase %q", plan.Phrase)
	}
	result, err := service.ConfirmPlan(plan.Token, plan.Phrase)
	if err != nil || result.MovedCount != 1 {
		t.Fatalf("confirm result %+v err %v", result, err)
	}
}

func TestPlanValidationTokensAndExpiry(t *testing.T) {
	_, service, ids := makeLibrary(t, nil)
	before := fileMap(service.root)
	group := mustAnalysis(t, service).Groups[0]
	if _, err := service.CreateGroupPlan("missing-group", ids["keeper.flac"]); CodeOf(err) != CodeGroupNotFound {
		t.Fatalf("expected group_not_found, got %v", err)
	}
	if _, err := service.CreateGroupPlan(group.ID, 99999); CodeOf(err) != CodeRemovalNotAllowed {
		t.Fatalf("expected removal_not_allowed, got %v", err)
	}
	clock := &fakeClock{now: time.Unix(1700000000, 0)}
	service.clock = clock.Now
	plan := planGroup(t, service, group.ID, ids["keeper.flac"])
	if _, err := service.ConfirmPlan(plan.Token, "wrong phrase"); CodeOf(err) != CodePhraseMismatch {
		t.Fatalf("expected phrase_mismatch, got %v", err)
	}
	if _, err := service.GetPlan(plan.Token); CodeOf(err) != CodePlanUsed {
		t.Fatalf("expected plan_used after wrong phrase, got %v", err)
	}
	if _, err := service.ConfirmPlan(plan.Token, plan.Phrase); CodeOf(err) != CodePlanUsed {
		t.Fatalf("expected plan_used on second confirm, got %v", err)
	}
	if fileMap(service.root)["copy2.ogg"] == nil {
		t.Fatal("wrong phrase must not move files")
	}
	expiring := planGroup(t, service, group.ID, ids["keeper.flac"])
	clock.Advance(16 * time.Minute)
	if _, err := service.GetPlan(expiring.Token); CodeOf(err) != CodePlanExpired {
		t.Fatalf("expected plan_expired from get, got %v", err)
	}
	if _, err := service.ConfirmPlan(expiring.Token, expiring.Phrase); CodeOf(err) != CodePlanExpired {
		t.Fatalf("expected plan_expired from confirm, got %v", err)
	}
	if _, err := service.GetPlan("unknown-token"); CodeOf(err) != CodePlanMissing {
		t.Fatalf("expected plan_missing, got %v", err)
	}
	if _, err := service.ConfirmPlan("unknown-token", "remove 2 files"); CodeOf(err) != CodePlanMissing {
		t.Fatalf("expected plan_missing from confirm, got %v", err)
	}
	after := fileMap(service.root)
	for name := range before {
		if string(after[name]) != string(before[name]) {
			t.Fatalf("file %s changed during rejected confirms", name)
		}
	}
	if pathExists(filepath.Join(service.root, ".wavetwin")) {
		t.Fatal("rejected confirms must not create quarantine")
	}
}

func TestConfirmRejectsGroupAndFileChanges(t *testing.T) {
	// Group composition changed after plan.
	_, service, ids := makeLibrary(t, nil)
	before := fileMap(service.root)
	group := mustAnalysis(t, service).Groups[0]
	plan := planGroup(t, service, group.ID, ids["keeper.flac"])
	if _, err := service.db.AddFalsePositives([][2]int64{{ids["keeper.flac"], ids["low/copy1.mp3"]}, {ids["keeper.flac"], ids["copy2.ogg"]}}, testNowISO()); err != nil {
		t.Fatal(err)
	}
	if _, err := service.ConfirmPlan(plan.Token, plan.Phrase); CodeOf(err) != CodeGroupChanged {
		t.Fatalf("expected group_changed, got %v", err)
	}
	assertFilesUnchanged(t, service.root, before)

	// File size/mtime changed after plan.
	_, service, ids = makeLibrary(t, nil)
	before = fileMap(service.root)
	group = mustAnalysis(t, service).Groups[0]
	plan = planGroup(t, service, group.ID, ids["keeper.flac"])
	copyPath := filepath.Join(service.root, "copy2.ogg")
	if err := os.WriteFile(copyPath, []byte("different longer content"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := service.ConfirmPlan(plan.Token, plan.Phrase); CodeOf(err) != CodeFileChanged {
		t.Fatalf("expected file_changed, got %v", err)
	}
	if pathExists(filepath.Join(service.root, ".wavetwin")) {
		t.Fatal("rejected confirm must not create quarantine")
	}
	if !pathExists(filepath.Join(service.root, "keeper.flac")) || !pathExists(filepath.Join(service.root, "low", "copy1.mp3")) {
		t.Fatal("other files must remain")
	}

	// Same size/mtime but different content: fresh full fingerprint check fails.
	_, service, ids = makeLibrary(t, nil)
	group = mustAnalysis(t, service).Groups[0]
	plan = planGroup(t, service, group.ID, ids["keeper.flac"])
	copyPath = filepath.Join(service.root, "copy2.ogg")
	info, err := os.Lstat(copyPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(copyPath, fingerprintCSV(testOtherFP), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(copyPath, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if _, err := service.ConfirmPlan(plan.Token, plan.Phrase); CodeOf(err) != CodeFingerprintChanged || !strings.Contains(err.Error(), "Fresh fingerprint check failed") {
		t.Fatalf("expected fingerprint_changed, got %v", err)
	}
	if pathExists(filepath.Join(service.root, ".wavetwin")) {
		t.Fatal("rejected confirm must not create quarantine")
	}

	// Symlink replacement after plan.
	_, service, ids = makeLibrary(t, nil)
	group = mustAnalysis(t, service).Groups[0]
	plan = planGroup(t, service, group.ID, ids["keeper.flac"])
	copyPath = filepath.Join(service.root, "copy2.ogg")
	keeperPath := filepath.Join(service.root, "keeper.flac")
	if err := os.Remove(copyPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(keeperPath, copyPath); err != nil {
		t.Fatal(err)
	}
	if _, err := service.ConfirmPlan(plan.Token, plan.Phrase); err == nil {
		t.Fatal("expected symlink replacement rejection")
	}
	if pathExists(filepath.Join(service.root, ".wavetwin")) {
		t.Fatal("symlink rejection must not move files")
	}

	// Keeper changed after plan.
	_, service, ids = makeLibrary(t, nil)
	group = mustAnalysis(t, service).Groups[0]
	plan = planGroup(t, service, group.ID, ids["keeper.flac"])
	keeperPath = filepath.Join(service.root, "keeper.flac")
	if err := os.WriteFile(keeperPath, []byte("keeper changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := service.ConfirmPlan(plan.Token, plan.Phrase); CodeOf(err) != CodeFileChanged {
		t.Fatalf("expected file_changed for keeper, got %v", err)
	}
	if pathExists(filepath.Join(service.root, ".wavetwin")) {
		t.Fatal("keeper change rejection must not move files")
	}
}

func assertFilesUnchanged(t *testing.T, root string, before map[string][]byte) {
	t.Helper()
	after := fileMap(root)
	if len(after) != len(before) {
		t.Fatalf("file map size changed: %d vs %d", len(after), len(before))
	}
	for name, data := range before {
		if string(after[name]) != string(data) {
			t.Fatalf("file %s changed unexpectedly", name)
		}
	}
}

func TestMoveFailureRollsBackEveryFile(t *testing.T) {
	_, service, ids := makeLibrary(t, nil)
	before := fileMap(service.root)
	group := mustAnalysis(t, service).Groups[0]
	plan := planGroup(t, service, group.ID, ids["keeper.flac"])
	calls := 0
	movePathHook = func(sourceName, destinationName string) error {
		calls++
		if calls == 2 {
			return errors.New("simulated move failure")
		}
		return nil
	}
	t.Cleanup(func() { movePathHook = nil })
	_, err := service.ConfirmPlan(plan.Token, plan.Phrase)
	if err == nil {
		t.Fatal("expected move failure")
	}
	if calls < 2 {
		t.Fatalf("expected at least 2 move calls, got %d", calls)
	}
	assertFilesUnchanged(t, service.root, before)
	if pathExists(filepath.Join(service.root, ".wavetwin")) {
		t.Fatal("failed quarantine must clean up .wavetwin")
	}
	tracks, _ := service.db.AllTracks()
	if len(tracks) != 3 {
		t.Fatalf("tracks should remain, got %d", len(tracks))
	}
	batches, _ := service.ListTrashBatches()
	if len(batches) != 0 {
		t.Fatalf("no batches should be recorded, got %d", len(batches))
	}
}

func TestDatabaseFailureAfterMovesRollsBackFiles(t *testing.T) {
	_, service, ids := makeLibrary(t, nil)
	before := fileMap(service.root)
	group := mustAnalysis(t, service).Groups[0]
	plan := planGroup(t, service, group.ID, ids["keeper.flac"])
	wrapped := &faultStore{Store: service.db}
	wrapped.recordErr = errors.New("simulated database failure")
	service.db = wrapped
	_, err := service.ConfirmPlan(plan.Token, plan.Phrase)
	if err == nil || CodeOf(err) != CodeIOError || !strings.Contains(err.Error(), "Could not record the removal") {
		t.Fatalf("unexpected error %v code=%s", err, CodeOf(err))
	}
	assertFilesUnchanged(t, service.root, before)
	if pathExists(filepath.Join(service.root, ".wavetwin")) {
		t.Fatal("failed quarantine must clean up .wavetwin")
	}
	batches, _ := service.ListTrashBatches()
	if len(batches) != 0 {
		t.Fatal("no batch should be recorded")
	}
	if len(before) != 3 {
		t.Fatal("sanity")
	}
}

type faultStore struct {
	Store
	recordErr       error
	getErr          error
	restoreErr      error
	tracksErr       error
	afterCommitHook func()
}

func (f *faultStore) RecordTrashBatch(batch TrashBatch) error {
	if f.recordErr != nil {
		return f.recordErr
	}
	if err := f.Store.RecordTrashBatch(batch); err != nil {
		return err
	}
	if f.afterCommitHook != nil {
		f.afterCommitHook()
	}
	return nil
}

func (f *faultStore) GetTrashBatch(batchID string) (*TrashBatch, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	return f.Store.GetTrashBatch(batchID)
}

func (f *faultStore) MarkBatchRestored(batchID string, entries []TrashEntry, restoredAt string) error {
	if f.restoreErr != nil {
		return f.restoreErr
	}
	if err := f.Store.MarkBatchRestored(batchID, entries, restoredAt); err != nil {
		return err
	}
	if f.afterCommitHook != nil {
		f.afterCommitHook()
	}
	return nil
}

func (f *faultStore) AllTracks() ([]Track, error) {
	if f.tracksErr != nil {
		return nil, f.tracksErr
	}
	return f.Store.AllTracks()
}

func TestBulkEligibilitySnapshotAwareAndPlannerShared(t *testing.T) {
	specs := []seedSpec{
		{Relative: "a1.flac", Fingerprint: testFP, Duration: 10, Bitrate: 320000, SampleRate: 96000, Codec: "flac"},
		{Relative: "a2.mp3", Fingerprint: testFP, Duration: 10, Bitrate: 128000, SampleRate: 44100, Codec: "mp3"},
		{Relative: "b1.flac", Fingerprint: testOtherFP, Duration: 10, Bitrate: 320000, SampleRate: 96000, Codec: "flac"},
		{Relative: "b2.mp3", Fingerprint: testOtherFP, Duration: 10, Bitrate: 128000, SampleRate: 44100, Codec: "mp3"},
	}
	_, service, _ := makeLibrary(t, specs)
	if err := os.Remove(filepath.Join(service.root, "b2.mp3")); err != nil {
		t.Fatal(err)
	}
	eligibility, err := service.BulkEligibility()
	if err != nil {
		t.Fatal(err)
	}
	if eligibility.EligibleGroupCount() != 1 || eligibility.RemovalCount() != 1 {
		t.Fatalf("unexpected eligibility %+v", eligibility)
	}
	skipped := eligibility.Skipped()
	if len(skipped) != 1 || !strings.Contains(skipped[0].Reason, "b2.mp3") || skipped[0].Keeper.Filename != "b1.flac" {
		t.Fatalf("unexpected skipped %+v", skipped)
	}
	plan, err := service.CreateBulkPlan()
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Groups) != 1 || plan.RemovalCount() != 1 || plan.Phrase != "remove 1 file" || plan.Groups[0].KeeperFilename != "a1.flac" {
		t.Fatalf("unexpected bulk plan %+v", plan)
	}
	if err := os.Remove(filepath.Join(service.root, "a2.mp3")); err != nil {
		t.Fatal(err)
	}
	eligibility, _ = service.BulkEligibility()
	if eligibility.EligibleGroupCount() != 0 {
		t.Fatalf("expected no eligible groups, got %+v", eligibility)
	}
	if _, err := service.CreateBulkPlan(); CodeOf(err) != CodeNoEligible {
		t.Fatalf("expected no_eligible, got %v", err)
	}
}

func TestBulkPlanTokensReusedAndPriorInvalidated(t *testing.T) {
	specs := []seedSpec{
		{Relative: "a1.flac", Fingerprint: testFP, Duration: 10, Bitrate: 320000, SampleRate: 96000, Codec: "flac"},
		{Relative: "a2.mp3", Fingerprint: testFP, Duration: 10, Bitrate: 128000, SampleRate: 44100, Codec: "mp3"},
		{Relative: "b1.flac", Fingerprint: testOtherFP, Duration: 10, Bitrate: 320000, SampleRate: 96000, Codec: "flac"},
		{Relative: "b2.mp3", Fingerprint: testOtherFP, Duration: 10, Bitrate: 128000, SampleRate: 44100, Codec: "mp3"},
	}
	_, service, _ := makeLibrary(t, specs)
	first, err := service.GetOrCreateBulkPlan()
	if err != nil {
		t.Fatal(err)
	}
	second, err := service.GetOrCreateBulkPlan()
	if err != nil {
		t.Fatal(err)
	}
	if first.Token != second.Token {
		t.Fatal("bulk plan token should be reused")
	}
	bulkCount := 0
	service.mu.Lock()
	for _, plan := range service.plans {
		if plan.Bulk {
			bulkCount++
		}
	}
	service.mu.Unlock()
	if bulkCount != 1 {
		t.Fatalf("expected one bulk plan, got %d", bulkCount)
	}
	third, err := service.CreateBulkPlan()
	if err != nil {
		t.Fatal(err)
	}
	if third.Token == first.Token {
		t.Fatal("new bulk plan must have new token")
	}
	bulkCount = 0
	service.mu.Lock()
	for _, plan := range service.plans {
		if plan.Bulk {
			bulkCount++
		}
	}
	service.mu.Unlock()
	if bulkCount != 1 {
		t.Fatalf("prior bulk plan should be invalidated, got %d", bulkCount)
	}
	if _, err := service.GetPlan(first.Token); CodeOf(err) != CodePlanMissing {
		t.Fatalf("expected invalidated plan_missing, got %v", err)
	}
}

func TestBulkPlanRemovesAllEligibleGroups(t *testing.T) {
	specs := []seedSpec{
		{Relative: "a1.flac", Fingerprint: testFP, Duration: 10, Bitrate: 320000, SampleRate: 96000, Codec: "flac"},
		{Relative: "a2.mp3", Fingerprint: testFP, Duration: 10, Bitrate: 128000, SampleRate: 44100, Codec: "mp3"},
		{Relative: "b1.flac", Fingerprint: testOtherFP, Duration: 10, Bitrate: 320000, SampleRate: 96000, Codec: "flac"},
		{Relative: "b2.mp3", Fingerprint: testOtherFP, Duration: 10, Bitrate: 128000, SampleRate: 44100, Codec: "mp3"},
	}
	_, service, _ := makeLibrary(t, specs)
	plan, err := service.CreateBulkPlan()
	if err != nil {
		t.Fatal(err)
	}
	if plan.Phrase != "remove 2 files" || len(plan.Groups) != 2 {
		t.Fatalf("unexpected bulk plan %+v", plan)
	}
	result, err := service.ConfirmPlan(plan.Token, plan.Phrase)
	if err != nil {
		t.Fatal(err)
	}
	if result.MovedCount != 2 {
		t.Fatalf("unexpected moved count %d", result.MovedCount)
	}
	if !pathExists(filepath.Join(service.root, "a1.flac")) || !pathExists(filepath.Join(service.root, "b1.flac")) {
		t.Fatal("keepers must remain")
	}
	if pathExists(filepath.Join(service.root, "a2.mp3")) || pathExists(filepath.Join(service.root, "b2.mp3")) {
		t.Fatal("non-keepers must be quarantined")
	}
	batch, _ := service.GetTrashBatch(result.BatchID)
	if batch == nil || batch.KeeperSummary != "2 groups kept (recommended keepers)" || len(batch.Entries) != 2 {
		t.Fatalf("unexpected bulk batch %+v", batch)
	}
	if len(mustAnalysis(t, service).Groups) != 0 {
		t.Fatal("all groups should be gone")
	}
}

func TestBulkConfirmRejectedWhenOneGroupChangesAndMoveFailureRollsBack(t *testing.T) {
	specs := []seedSpec{
		{Relative: "a1.flac", Fingerprint: testFP, Duration: 10, Bitrate: 320000, SampleRate: 96000, Codec: "flac"},
		{Relative: "a2.mp3", Fingerprint: testFP, Duration: 10, Bitrate: 128000, SampleRate: 44100, Codec: "mp3"},
		{Relative: "b1.flac", Fingerprint: testOtherFP, Duration: 10, Bitrate: 320000, SampleRate: 96000, Codec: "flac"},
		{Relative: "b2.mp3", Fingerprint: testOtherFP, Duration: 10, Bitrate: 128000, SampleRate: 44100, Codec: "mp3"},
	}
	_, service, _ := makeLibrary(t, specs)
	before := fileMap(service.root)
	plan, err := service.CreateBulkPlan()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(service.root, "b2.mp3"), []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := service.ConfirmPlan(plan.Token, plan.Phrase); CodeOf(err) != CodeFileChanged {
		t.Fatalf("expected file_changed for changed group member, got %v", err)
	}
	if pathExists(filepath.Join(service.root, ".wavetwin")) {
		t.Fatal("rejected bulk confirm must move nothing")
	}
	// Restore b2 content and try a move failure across groups.
	if err := os.WriteFile(filepath.Join(service.root, "b2.mp3"), before["b2.mp3"], 0o644); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Lstat(filepath.Join(service.root, "b1.flac"))
	_ = info
	// Rewrite changes mtime, so recreate the bulk plan (analysis snapshot matches new mtime).
	plan2, err := service.CreateBulkPlan()
	if err != nil {
		t.Fatalf("create new bulk plan: %v", err)
	}
	calls := 0
	movePathHook = func(sourceName, destinationName string) error {
		calls++
		if calls == 2 {
			return errors.New("simulated move failure")
		}
		return nil
	}
	t.Cleanup(func() { movePathHook = nil })
	if _, err := service.ConfirmPlan(plan2.Token, plan2.Phrase); err == nil {
		t.Fatal("expected move failure")
	}
	assertFilesUnchanged(t, service.root, before)
	if pathExists(filepath.Join(service.root, ".wavetwin")) {
		t.Fatal("rollback must clean quarantine folder")
	}
}

func TestFalsePositiveMarkListUnmark(t *testing.T) {
	_, service, ids := makeLibrary(t, nil)
	group := mustAnalysis(t, service).Groups[0]
	inserted, err := service.MarkGroupFalsePositive(group.ID)
	if err != nil || inserted != 3 {
		t.Fatalf("mark inserted=%d err=%v", inserted, err)
	}
	if len(mustAnalysis(t, service).Groups) != 0 {
		t.Fatal("excluded group should disappear")
	}
	records, err := service.ListFalsePositives()
	if err != nil || len(records) != 3 {
		t.Fatalf("expected 3 records, got %d %v", len(records), err)
	}
	for _, record := range records {
		if record.Similarity != 1.0 || record.DurationDiff != 0 {
			t.Fatalf("unexpected record similarity %+v", record)
		}
	}
	removed, err := service.UnmarkFalsePositive(ids["keeper.flac"], ids["copy2.ogg"])
	if err != nil || !removed {
		t.Fatalf("unmark failed: %v %v", removed, err)
	}
	removedAgain, err := service.UnmarkFalsePositive(ids["keeper.flac"], ids["copy2.ogg"])
	if err != nil || removedAgain {
		t.Fatalf("second unmark should be false: %v %v", removedAgain, err)
	}
	analysis := mustAnalysis(t, service)
	if len(analysis.Groups) != 1 || len(analysis.Groups[0].MemberIDs) != 2 {
		t.Fatalf("expected group of 2 after partial unmark, got %+v", analysis.Groups)
	}
	if _, err := service.MarkGroupFalsePositive("stale-group"); CodeOf(err) != CodeGroupNotFound {
		t.Fatalf("expected group_not_found, got %v", err)
	}
}

func TestScanBlocksMutationsAndSingleScan(t *testing.T) {
	_, service, ids := makeLibrary(t, nil)
	before := fileMap(service.root)
	group := mustAnalysis(t, service).Groups[0]
	entered := make(chan struct{})
	release := make(chan struct{})
	origRunScan := runScanHook
	runScanHook = func(db ScanStore, root string, progress func(ScanProgress), identity *RootIdentity) (ScanOutcome, error) {
		close(entered)
		<-release
		return RunScan(db, root, progress, identity)
	}
	t.Cleanup(func() { runScanHook = origRunScan })
	if err := service.StartScan(); err != nil {
		t.Fatal(err)
	}
	<-entered
	if !service.IsScanning() {
		t.Fatal("IsScanning should be true")
	}
	if err := service.StartScan(); CodeOf(err) != CodeScanRunning {
		t.Fatalf("second scan should be scan_running, got %v", err)
	}
	if _, err := service.CreateGroupPlan(group.ID, ids["keeper.flac"]); CodeOf(err) != CodeScanRunning {
		t.Fatalf("plan during scan should be scan_running, got %v", err)
	}
	if _, err := service.MarkGroupFalsePositive(group.ID); CodeOf(err) != CodeScanRunning {
		t.Fatalf("mark during scan should be scan_running, got %v", err)
	}
	if _, err := service.RestoreBatch("missing"); CodeOf(err) != CodeScanRunning {
		t.Fatalf("restore during scan should be scan_running, got %v", err)
	}
	close(release)
	if err := service.WaitForScan(10 * time.Second); err != nil {
		t.Fatal(err)
	}
	if service.IsScanning() {
		t.Fatal("scan should be finished")
	}
	status := service.ScanStatus()
	if status.Phase != ScanPhaseDone || status.Completed != 0 || status.Total != 0 {
		t.Fatalf("unexpected final status %+v", status)
	}
	if outcome := service.LastScanOutcome(); outcome == nil || outcome.Groups != 1 {
		t.Fatalf("unexpected last outcome %+v", outcome)
	}
	assertFilesUnchanged(t, service.root, before)
}

func TestFailedScanInvalidatesAndRefreshesAnalysisCache(t *testing.T) {
	_, service, _ := makeLibrary(t, []seedSpec{
		{Relative: "keeper.flac", Fingerprint: testFP, Duration: 10, Bitrate: 320000, SampleRate: 96000, Codec: "flac"},
		{Relative: "copy2.ogg", Fingerprint: testFP, Duration: 10, Bitrate: 128000, SampleRate: 44100, Codec: "ogg"},
	})
	if groups := len(mustAnalysis(t, service).Groups); groups != 1 {
		t.Fatalf("expected 1 group, got %d", groups)
	}
	origRunScan := runScanHook
	runScanHook = func(db ScanStore, root string, progress func(ScanProgress), identity *RootIdentity) (ScanOutcome, error) {
		tracks, _ := service.db.AllTracks()
		var kept []DiscoveredFile
		for _, track := range tracks {
			if track.Filename == "copy2.ogg" {
				continue
			}
			info, _ := os.Lstat(track.Path)
			kept = append(kept, DiscoveredFile{Path: track.Path, Filename: track.Filename, Size: info.Size(), Mtime: float64(info.ModTime().Unix()) + float64(info.ModTime().Nanosecond())/1e9})
		}
		_, _ = db.SyncDiscovered(kept)
		return ScanOutcome{}, errors.New("simulated partial scan failure")
	}
	t.Cleanup(func() { runScanHook = origRunScan })
	if err := service.StartScan(); err != nil {
		t.Fatal(err)
	}
	if err := service.WaitForScan(10 * time.Second); err != nil {
		t.Fatal(err)
	}
	progress := service.ScanStatus()
	if progress.Phase != ScanPhaseFailed || !strings.Contains(progress.Message, "simulated partial scan failure") {
		t.Fatalf("unexpected failed progress %+v", progress)
	}
	if groups := len(mustAnalysis(t, service).Groups); groups != 0 {
		t.Fatalf("cache must refresh to 0 groups, got %d", groups)
	}
	entries, err := service.manager.ListLibraries()
	if err != nil || len(entries) != 1 {
		t.Fatalf("manager entries %v %v", entries, err)
	}
	if entries[0].TrackCount != 1 || entries[0].GroupCount != 0 {
		t.Fatalf("summary should be refreshed after failed scan: %+v", entries[0])
	}
}

func TestScanPanicSetsFailedProgressClearsActiveAndInvalidatesCache(t *testing.T) {
	_, service, _ := makeLibrary(t, []seedSpec{
		{Relative: "keeper.flac", Fingerprint: testFP, Duration: 10, Bitrate: 320000, SampleRate: 96000, Codec: "flac"},
		{Relative: "copy2.ogg", Fingerprint: testFP, Duration: 10, Bitrate: 128000, SampleRate: 44100, Codec: "ogg"},
	})
	if groups := len(mustAnalysis(t, service).Groups); groups != 1 {
		t.Fatalf("expected 1 group, got %d", groups)
	}
	service.mu.Lock()
	if service.analysisCache == nil {
		t.Fatal("expected analysis cache populated")
	}
	service.mu.Unlock()
	origRunScan := runScanHook
	runScanHook = func(db ScanStore, root string, progress func(ScanProgress), identity *RootIdentity) (ScanOutcome, error) {
		panic("simulated scan panic")
	}
	t.Cleanup(func() { runScanHook = origRunScan })
	if err := service.StartScan(); err != nil {
		t.Fatal(err)
	}
	if err := service.WaitForScan(10 * time.Second); err != nil {
		t.Fatal(err)
	}
	if service.IsScanning() {
		t.Fatal("scan should not be active after panic")
	}
	progress := service.ScanStatus()
	if progress.Phase != ScanPhaseFailed || !strings.Contains(progress.Message, "simulated scan panic") {
		t.Fatalf("unexpected panic progress %+v", progress)
	}
	service.mu.Lock()
	cache := service.analysisCache
	done := service.scanDone
	service.mu.Unlock()
	if cache != nil || done != nil {
		t.Fatal("panic cleanup should invalidate cache and clear scan handle")
	}
}

func TestPostCommitAnalysisErrorsDoNotFailCommittedConfirmOrRestore(t *testing.T) {
	_, service, ids := makeLibrary(t, []seedSpec{
		{Relative: "keeper.flac", Fingerprint: testFP, Duration: 10, Bitrate: 320000, SampleRate: 96000, Codec: "flac"},
		{Relative: "copy2.ogg", Fingerprint: testFP, Duration: 10, Bitrate: 128000, SampleRate: 44100, Codec: "ogg"},
	})
	group := mustAnalysis(t, service).Groups[0]
	plan := planGroup(t, service, group.ID, ids["keeper.flac"])
	origAnalyze := analyzeDatabase
	calls := 0
	analyzeDatabase = func(db AnalysisStore) (AnalysisResult, error) {
		calls++
		if calls >= 1 {
			return AnalysisResult{}, databaseError("simulated post-commit analysis failure", nil)
		}
		return origAnalyze(db)
	}
	// First call in confirm validation must still succeed; second (post-commit) fails.
	analyzeDatabase = func(db AnalysisStore) (AnalysisResult, error) {
		calls++
		if calls >= 2 {
			return AnalysisResult{}, databaseError("simulated post-commit analysis failure", nil)
		}
		return origAnalyze(db)
	}
	t.Cleanup(func() { analyzeDatabase = origAnalyze })
	result, err := service.ConfirmPlan(plan.Token, plan.Phrase)
	if err != nil {
		t.Fatalf("post-commit analysis error must not fail confirm: %v", err)
	}
	if result.MovedCount != 1 || pathExists(filepath.Join(service.root, "copy2.ogg")) {
		t.Fatalf("unexpected confirm result %+v", result)
	}
	analyzeDatabase = func(db AnalysisStore) (AnalysisResult, error) {
		return AnalysisResult{}, databaseError("simulated restore analysis failure", nil)
	}
	restoreResult, err := service.RestoreBatch(result.BatchID)
	if err != nil {
		t.Fatalf("post-commit analysis error must not fail restore: %v", err)
	}
	if restoreResult.RestoredCount != 1 || !pathExists(filepath.Join(service.root, "copy2.ogg")) {
		t.Fatalf("unexpected restore result %+v", restoreResult)
	}
	batches, _ := service.ListTrashBatches()
	if batches[0].State != "restored" {
		t.Fatal("batch should be restored")
	}
}

func TestRestoreConflictsAndErrors(t *testing.T) {
	// Target conflict: nothing moved.
	_, service, ids := makeLibrary(t, nil)
	group := mustAnalysis(t, service).Groups[0]
	plan := planGroup(t, service, group.ID, ids["keeper.flac"])
	confirmed, err := service.ConfirmPlan(plan.Token, plan.Phrase)
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(service.root, "copy2.ogg")
	if err := os.WriteFile(target, []byte("existing target"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = service.RestoreBatch(confirmed.BatchID)
	if CodeOf(err) != CodeRestoreConflict || !containsConflict(err, target) {
		t.Fatalf("expected restore_conflict for target, got %v conflicts=%v", err, ConflictsOf(err))
	}
	data, _ := os.ReadFile(target)
	if string(data) != "existing target" {
		t.Fatal("existing target must not be overwritten")
	}
	batchDir := filepath.Join(service.root, ".wavetwin", "trash", confirmed.BatchID)
	if !pathExists(filepath.Join(batchDir, "copy2.ogg")) || !pathExists(filepath.Join(batchDir, "low", "copy1.mp3")) {
		t.Fatal("quarantine files must remain after conflict")
	}
	if pathExists(filepath.Join(service.root, "low", "copy1.mp3")) {
		t.Fatal("other file must not be restored on conflict")
	}
	batch, _ := service.GetTrashBatch(confirmed.BatchID)
	if batch == nil || batch.State != "quarantined" {
		t.Fatal("batch must remain quarantined")
	}
	// Unknown and already restored errors.
	if _, err := service.RestoreBatch("does-not-exist"); CodeOf(err) != CodeRestore {
		t.Fatalf("expected restore_error for unknown batch, got %v", err)
	}
	if _, err := service.RestoreBatch("../bad"); CodeOf(err) != CodeRestore && CodeOf(err) != CodePathSafety {
		t.Fatalf("invalid batch id should fail, got %v", err)
	}
	// Remove target, restore succeeds, then second restore fails.
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if _, err := service.RestoreBatch(confirmed.BatchID); err != nil {
		t.Fatalf("restore after clearing conflict failed: %v", err)
	}
	if _, err := service.RestoreBatch(confirmed.BatchID); CodeOf(err) != CodeRestore || !strings.Contains(err.Error(), "already been restored") {
		t.Fatalf("expected already restored error, got %v", err)
	}
}

func containsConflict(err error, needle string) bool {
	for _, conflict := range ConflictsOf(err) {
		if strings.Contains(conflict, needle) {
			return true
		}
	}
	return false
}

func TestRestoreMoveAndDatabaseFailuresRollBack(t *testing.T) {
	// Move failure on second restore rolls back first file.
	_, service, ids := makeLibrary(t, nil)
	before := fileMap(service.root)
	group := mustAnalysis(t, service).Groups[0]
	plan := planGroup(t, service, group.ID, ids["keeper.flac"])
	confirmed, err := service.ConfirmPlan(plan.Token, plan.Phrase)
	if err != nil {
		t.Fatal(err)
	}
	batchDir := filepath.Join(service.root, ".wavetwin", "trash", confirmed.BatchID)
	calls := 0
	movePathHook = func(sourceName, destinationName string) error {
		calls++
		if calls == 2 {
			return errors.New("simulated restore move failure")
		}
		return nil
	}
	t.Cleanup(func() { movePathHook = nil })
	if _, err := service.RestoreBatch(confirmed.BatchID); err == nil {
		t.Fatal("expected restore move failure")
	}
	batch, _ := service.GetTrashBatch(confirmed.BatchID)
	if batch == nil || batch.State != "quarantined" {
		t.Fatalf("batch should remain quarantined: %+v", batch)
	}
	manifest := readManifestFile(t, filepath.Join(batchDir, "manifest.json"))
	if manifest["state"] != "quarantined" {
		t.Fatalf("manifest should be quarantined after rollback: %+v", manifest)
	}
	if !pathExists(filepath.Join(batchDir, "copy2.ogg")) || !pathExists(filepath.Join(batchDir, "low", "copy1.mp3")) {
		t.Fatal("both files should be back in quarantine")
	}
	if pathExists(filepath.Join(service.root, "copy2.ogg")) || pathExists(filepath.Join(service.root, "low", "copy1.mp3")) {
		t.Fatal("restored files should be rolled back out of root")
	}
	assertFilesUnchanged(t, service.root, map[string][]byte{"keeper.flac": before["keeper.flac"]})
	movePathHook = nil

	// Database failure during restore rolls back files.
	wrapped := &faultStore{Store: service.db}
	wrapped.restoreErr = errors.New("simulated restore database failure")
	service.db = wrapped
	_, err = service.RestoreBatch(confirmed.BatchID)
	if err == nil || !strings.Contains(err.Error(), "Could not record the restore") {
		t.Fatalf("expected simulated restore db error, got %v", err)
	}
	batch, _ = service.GetTrashBatch(confirmed.BatchID)
	if batch == nil || batch.State != "quarantined" {
		t.Fatalf("batch should stay quarantined: %+v", batch)
	}
	if pathExists(filepath.Join(service.root, "copy2.ogg")) || pathExists(filepath.Join(service.root, "low", "copy1.mp3")) {
		t.Fatal("files must be returned to quarantine")
	}
	manifest = readManifestFile(t, filepath.Join(batchDir, "manifest.json"))
	if manifest["state"] != "quarantined" {
		t.Fatalf("manifest should be quarantined: %+v", manifest)
	}
}

func TestRestoreConflictSeparatesExistingPathsAndOtherReasons(t *testing.T) {
	t.Run("destination exists is a bare path", func(t *testing.T) {
		_, service, ids := makeLibrary(t, nil)
		group := mustAnalysis(t, service).Groups[0]
		plan := planGroup(t, service, group.ID, ids["keeper.flac"])
		confirmed, err := service.ConfirmPlan(plan.Token, plan.Phrase)
		if err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(service.root, "copy2.ogg")
		if err := os.WriteFile(target, []byte("existing target"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err = service.RestoreBatch(confirmed.BatchID)
		if CodeOf(err) != CodeRestoreConflict {
			t.Fatalf("expected restore_conflict, got %v", err)
		}
		existing := ExistingPathsOf(err)
		if len(existing) != 1 || existing[0] != target {
			t.Fatalf("existing paths = %v, want [%s]", existing, target)
		}
		if conflicts := ConflictsOf(err); len(conflicts) != 1 || conflicts[0] != target {
			t.Fatalf("conflict details = %v, want [%s]", conflicts, target)
		}
	})

	t.Run("missing quarantined file is message detail not existing path", func(t *testing.T) {
		_, service, ids := makeLibrary(t, nil)
		group := mustAnalysis(t, service).Groups[0]
		plan := planGroup(t, service, group.ID, ids["keeper.flac"])
		confirmed, err := service.ConfirmPlan(plan.Token, plan.Phrase)
		if err != nil {
			t.Fatal(err)
		}
		batchDir := filepath.Join(service.root, ".wavetwin", "trash", confirmed.BatchID)
		if err := os.Remove(filepath.Join(batchDir, "copy2.ogg")); err != nil {
			t.Fatal(err)
		}
		_, err = service.RestoreBatch(confirmed.BatchID)
		if CodeOf(err) != CodeRestoreConflict {
			t.Fatalf("expected restore_conflict, got %v", err)
		}
		if existing := ExistingPathsOf(err); len(existing) != 0 {
			t.Fatalf("missing quarantined file mislabeled as existing paths: %v", existing)
		}
		if !containsConflict(err, "Quarantined file is missing: ") {
			t.Fatalf("missing quarantined conflict detail missing: %v", ConflictsOf(err))
		}
		for _, conflict := range ConflictsOf(err) {
			if conflict == filepath.Join(service.root, "copy2.ogg") {
				t.Fatalf("missing quarantined conflict returned bare target path: %v", ConflictsOf(err))
			}
		}
		if pathExists(filepath.Join(service.root, "low", "copy1.mp3")) {
			t.Fatal("other files must not be restored on conflict")
		}
		batch, _ := service.GetTrashBatch(confirmed.BatchID)
		if batch == nil || batch.State != "quarantined" {
			t.Fatalf("batch must remain quarantined: %+v", batch)
		}
	})

	t.Run("tampered quarantined file is message detail not existing path", func(t *testing.T) {
		_, service, ids := makeLibrary(t, nil)
		group := mustAnalysis(t, service).Groups[0]
		plan := planGroup(t, service, group.ID, ids["keeper.flac"])
		confirmed, err := service.ConfirmPlan(plan.Token, plan.Phrase)
		if err != nil {
			t.Fatal(err)
		}
		quarantined := filepath.Join(service.root, ".wavetwin", "trash", confirmed.BatchID, "copy2.ogg")
		if err := os.WriteFile(quarantined, []byte("tampered with extra bytes"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err = service.RestoreBatch(confirmed.BatchID)
		if CodeOf(err) != CodeRestoreConflict {
			t.Fatalf("expected restore_conflict, got %v", err)
		}
		if existing := ExistingPathsOf(err); len(existing) != 0 {
			t.Fatalf("tampered quarantined file mislabeled as existing paths: %v", existing)
		}
		if !containsConflict(err, "Quarantined file changed size: ") {
			t.Fatalf("tampered conflict detail missing: %v", ConflictsOf(err))
		}
	})
}

func TestRestoreConflictWhenDatabasePathOccupied(t *testing.T) {
	_, service, ids := makeLibrary(t, nil)
	group := mustAnalysis(t, service).Groups[0]
	plan := planGroup(t, service, group.ID, ids["keeper.flac"])
	confirmed, err := service.ConfirmPlan(plan.Token, plan.Phrase)
	if err != nil {
		t.Fatal(err)
	}
	database := service.db.(*Database)
	raw, err := sql.Open("sqlite", database.Path())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec("INSERT INTO tracks (path, filename, size, mtime, processed) VALUES (?, 'copy2.ogg', 10, 1.0, 0)", filepath.Join(service.root, "copy2.ogg")); err != nil {
		t.Fatal(err)
	}
	raw.Close()
	_, err = service.RestoreBatch(confirmed.BatchID)
	if CodeOf(err) != CodeRestoreConflict || !containsConflict(err, filepath.Join(service.root, "copy2.ogg")) {
		t.Fatalf("expected db path conflict, got %v conflicts=%v", err, ConflictsOf(err))
	}
	batch, _ := service.GetTrashBatch(confirmed.BatchID)
	if batch == nil || batch.State != "quarantined" {
		t.Fatal("batch must remain quarantined")
	}
	if pathExists(filepath.Join(service.root, "copy2.ogg")) || pathExists(filepath.Join(service.root, "low", "copy1.mp3")) {
		t.Fatal("zero files should be restored on db conflict")
	}
}

func TestMetadataFreshFalseMarksRestoredUnprocessed(t *testing.T) {
	_, service, ids := makeLibrary(t, []seedSpec{
		{Relative: "keeper.flac", Fingerprint: testFP, Duration: 10, Bitrate: 320000, SampleRate: 96000, Codec: "flac"},
		{Relative: "copy2.ogg", Fingerprint: testFP, Duration: 10, Bitrate: 128000, SampleRate: 44100, Codec: "ogg"},
	})
	group := mustAnalysis(t, service).Groups[0]
	plan := planGroup(t, service, group.ID, ids["keeper.flac"])
	origProbe := probeOpenFile
	probeOpenFile = func(f *os.File) (audio.Metadata, error) {
		return audio.Metadata{}, &audio.ProcessingError{Message: "simulated ffprobe failure"}
	}
	t.Cleanup(func() { probeOpenFile = origProbe })
	result, err := service.ConfirmPlan(plan.Token, plan.Phrase)
	if err != nil {
		t.Fatal(err)
	}
	batch, _ := service.GetTrashBatch(result.BatchID)
	if len(batch.Entries) != 1 || batch.Entries[0].MetadataFresh || len(batch.Entries[0].Fingerprint) != 5 {
		t.Fatalf("expected metadata_fresh false with fingerprint stored: %+v", batch.Entries)
	}
	if _, err := service.RestoreBatch(result.BatchID); err != nil {
		t.Fatal(err)
	}
	restored, _ := service.GetTrack(ids["copy2.ogg"])
	if restored == nil || restored.Processed || len(restored.Fingerprint) != 5 || restored.Error != nil {
		t.Fatalf("restored track should be unprocessed: %+v", restored)
	}
}

func TestAudioFileAndOpenTrackValidation(t *testing.T) {
	_, service, ids := makeLibrary(t, nil)
	path, err := service.AudioFileFor(ids["keeper.flac"])
	if err != nil || path != filepath.Join(service.root, "keeper.flac") {
		t.Fatalf("unexpected audio path %q %v", path, err)
	}
	file, snapshot, err := service.OpenAudioFile(ids["keeper.flac"])
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Size <= 0 || file.Name() != path {
		t.Fatalf("unexpected open snapshot %+v", snapshot)
	}
	file.Close()
	if _, err := service.AudioFileFor(99999); CodeOf(err) != CodeTrackNotFound {
		t.Fatalf("expected track_not_found, got %v", err)
	}
	// Symlink replacement is refused.
	keeper := filepath.Join(service.root, "keeper.flac")
	if err := os.Remove(keeper); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(service.root, "copy2.ogg"), keeper); err != nil {
		t.Fatal(err)
	}
	if _, err := service.AudioFileFor(ids["keeper.flac"]); err == nil {
		t.Fatal("symlink track must be rejected")
	}
}

func TestManagerMalformedRegistryAndForget(t *testing.T) {
	manager, dataDir := testManager(t)
	music := filepath.Join(t.TempDir(), "music")
	if err := os.MkdirAll(music, 0o755); err != nil {
		t.Fatal(err)
	}
	registry := `{"version":1,"libraries":{
		"coerced":{"root":"` + strings.ReplaceAll(music, "\\", "\\\\") + `","created_at":123,"last_opened_at":null,"last_scan_at":456,"track_count":"not-a-number","group_count":null},
		"numeric":{"root":"` + strings.ReplaceAll(music, "\\", "\\\\") + `","track_count":"42","group_count":3},
		"bad-root":{"root":123},
		"missing-root":{}
	}}`
	if err := os.WriteFile(filepath.Join(dataDir, "libraries.json"), []byte(registry), 0o644); err != nil {
		t.Fatal(err)
	}
	entries, err := manager.ListLibraries()
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]RegistryEntry{}
	for _, entry := range entries {
		byID[entry.ID] = entry
	}
	if len(byID) != 2 {
		t.Fatalf("expected 2 valid entries, got %v", byID)
	}
	if byID["coerced"].TrackCount != 0 || byID["coerced"].GroupCount != 0 || byID["coerced"].LastScanAt != nil || byID["coerced"].CreatedAt != "" {
		t.Fatalf("unexpected coerced entry %+v", byID["coerced"])
	}
	if byID["numeric"].TrackCount != 42 || byID["numeric"].GroupCount != 3 {
		t.Fatalf("unexpected numeric entry %+v", byID["numeric"])
	}
	if _, err := manager.GetLibrary("bad-root"); err == nil || CodeOf(err) != CodeLibraryError {
		t.Fatalf("expected library error for bad root, got %v", err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "libraries.json"), []byte("{not valid json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.ListLibraries(); err == nil || CodeOf(err) != CodeLibraryError {
		t.Fatalf("expected damaged registry error, got %v", err)
	}
	// Forget only removes the registry entry; files are untouched.
	useFakeAudio(t)
	manager2, _ := testManager(t)
	root := filepath.Join(t.TempDir(), "music")
	service, ids := seedLibrary(t, manager2, root, defaultSpecs())
	before := fileMap(root)
	existed, err := manager2.ForgetLibrary(service.ID())
	if err != nil || !existed {
		t.Fatalf("forget failed: %v %v", existed, err)
	}
	list, _ := manager2.ListLibraries()
	if len(list) != 0 {
		t.Fatalf("registry should be empty, got %v", list)
	}
	assertFilesUnchanged(t, root, before)
	if _, err := service.CreateGroupPlan(mustAnalysis(t, service).Groups[0].ID, ids["keeper.flac"]); err == nil {
		t.Fatal("forgotten service must not mutate")
	}
	if err := service.StartScan(); err == nil || !strings.Contains(err.Error(), "forgotten") {
		t.Fatalf("forgotten service must not scan: %v", err)
	}
}

func TestDefaultDataDirEnvironment(t *testing.T) {
	t.Setenv("WAVETWIN_DATA_DIR", filepath.Join(t.TempDir(), "custom"))
	if got := DefaultDataDir(); got != filepath.Join(t.TempDir(), "custom") && !strings.HasSuffix(got, "custom") {
		t.Fatalf("unexpected WAVETWIN_DATA_DIR result %q", got)
	}
	t.Setenv("WAVETWIN_DATA_DIR", "")
	xdg := filepath.Join(t.TempDir(), "xdg")
	t.Setenv("XDG_DATA_HOME", xdg)
	if got := DefaultDataDir(); got != filepath.Join(xdg, "wavetwin") {
		t.Fatalf("unexpected XDG result %q", got)
	}
}
