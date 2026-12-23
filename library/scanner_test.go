package library

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"app/audio"
)

func TestAnalyzeTracksIgnoresUnprocessedAndSorts(t *testing.T) {
	fp := []int64{1, 2, 3}
	result := AnalyzeTracks([]Track{
		synthTrack(1, "/a.mp3", fp, 10, 0, 0),
		{ID: 2, Path: "/b.mp3", Filename: "b.mp3", Duration: 10, Fingerprint: fp, Processed: false},
		{ID: 3, Path: "/c.mp3", Filename: "c.mp3", Duration: 10, Fingerprint: nil, Processed: true},
	}, nil)
	if len(result.Groups) != 0 {
		t.Fatalf("expected no groups, got %+v", result.Groups)
	}
	tracks := []Track{synthTrack(3, "/c.flac", fp, 10, 0, 0), synthTrack(1, "/a.flac", fp, 10, 0, 0), synthTrack(2, "/b.flac", fp, 10, 0, 0)}
	first := AnalyzeTracks(tracks, nil)
	second := AnalyzeTracks([]Track{tracks[2], tracks[1], tracks[0]}, nil)
	if len(first.Groups) != 1 || first.Groups[0].ID != second.Groups[0].ID {
		t.Fatalf("groups not deterministic: %+v", first.Groups)
	}
	group := first.Groups[0]
	if len(group.MemberIDs) != 3 || group.MemberIDs[0] != 1 || group.MemberIDs[2] != 3 {
		t.Fatalf("unexpected member order %v", group.MemberIDs)
	}
	if group.RecommendedKeeperID != 1 || group.ReclaimableBytes != 2048 {
		t.Fatalf("unexpected keeper/reclaimable %+v", group)
	}
}

func TestProcessTrackRecordsChangedFileError(t *testing.T) {
	useFakeAudio(t)
	root := filepath.Join(t.TempDir(), "music")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "changed.wav")
	if err := os.WriteFile(path, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	database := NewDatabase(filepath.Join(t.TempDir(), "library.db"))
	if err := database.Initialize(); err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	info, _ := os.Lstat(path)
	if _, err := database.SyncDiscovered([]DiscoveredFile{{Path: path, Filename: "changed.wav", Size: info.Size(), Mtime: float64(info.ModTime().Unix()) + float64(info.ModTime().Nanosecond())/1e9}}); err != nil {
		t.Fatal(err)
	}
	pending, _ := database.PendingTracks()
	track := pending[0]
	track.Size = info.Size() + 1
	message := ProcessTrack(database, root, track, nil)
	if message == "" || !strings.Contains(strings.ToLower(message), "changed") {
		t.Fatalf("unexpected error message %q", message)
	}
	failed, _ := database.FailedTracks()
	if len(failed) != 1 || failed[0].Error == nil || *failed[0].Error != message || failed[0].Processed {
		t.Fatalf("unexpected failed tracks %+v", failed)
	}
}

func TestRealScanFingerprintsGroupsAndReportsProgress(t *testing.T) {
	useRealAudio(t)
	root := filepath.Join(t.TempDir(), "music")
	if err := os.MkdirAll(filepath.Join(root, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeToneWAV(t, filepath.Join(root, "first.wav"), 4.0, 44100, 220.0, 0)
	writeToneWAV(t, filepath.Join(root, "nested", "second.wav"), 4.0, 44100, 220.0, 0)
	writeToneWAV(t, filepath.Join(root, "distinct.wav"), 5.0, 44100, 900.0, 0)
	database := NewDatabase(filepath.Join(t.TempDir(), "library.db"))
	if err := database.Initialize(); err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	events := []ScanProgress{}
	outcome, err := RunScan(database, root, func(progress ScanProgress) { events = append(events, progress) }, nil)
	if err != nil {
		t.Fatal(err)
	}
	phases := map[ScanPhase]bool{}
	for _, event := range events {
		phases[event.Phase] = true
	}
	for _, phase := range []ScanPhase{ScanPhaseDiscovering, ScanPhaseFingerprinting, ScanPhaseAnalyzing} {
		if !phases[phase] {
			t.Fatalf("missing progress phase %s", phase)
		}
	}
	if outcome.Discovered != 3 || outcome.Added != 3 || outcome.Processed != 3 || outcome.Failed != 0 || outcome.Groups != 1 {
		t.Fatalf("unexpected outcome %+v", outcome)
	}
	group := outcome.Analysis.Groups[0]
	names := []string{}
	for _, tr := range group.Tracks {
		names = append(names, tr.Filename)
	}
	sortStrings(names)
	if len(names) != 2 || names[0] != "first.wav" || names[1] != "second.wav" {
		t.Fatalf("unexpected group members %v", names)
	}
	lastProgress := ScanProgress{}
	for _, event := range events {
		if event.Phase == ScanPhaseFingerprinting {
			lastProgress = event
		}
	}
	if lastProgress.Completed != 3 || lastProgress.Total != 3 {
		t.Fatalf("unexpected final fingerprint progress %+v", lastProgress)
	}
	tracks, _ := database.ProcessedTracks()
	if len(tracks) != 3 {
		t.Fatalf("expected 3 processed, got %d", len(tracks))
	}
	for _, tr := range tracks {
		if tr.Filename == "first.wav" {
			if tr.Duration < 3.0 || tr.SampleRate != 44100 || !strings.HasPrefix(tr.Codec, "pcm") || tr.Bitrate <= 0 || len(tr.Fingerprint) == 0 {
				t.Fatalf("unexpected real metadata %+v", tr)
			}
		}
	}
}

func TestRealScanHandlesFailuresRescansChangesPruningAndPairs(t *testing.T) {
	useRealAudio(t)
	root := filepath.Join(t.TempDir(), "music")
	if err := os.MkdirAll(filepath.Join(root, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	first := filepath.Join(root, "first.wav")
	second := filepath.Join(root, "nested", "second.wav")
	distinct := filepath.Join(root, "distinct.wav")
	writeToneWAV(t, first, 4.0, 44100, 220.0, 0)
	writeToneWAV(t, second, 4.0, 44100, 220.0, 0)
	writeToneWAV(t, distinct, 5.0, 44100, 900.0, 0)
	broken := filepath.Join(root, "broken.wav")
	if err := os.WriteFile(broken, []byte("this is not audio"), 0o644); err != nil {
		t.Fatal(err)
	}
	database := NewDatabase(filepath.Join(t.TempDir(), "library.db"))
	if err := database.Initialize(); err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	firstOutcome, err := RunScan(database, root, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if firstOutcome.Discovered != 4 || firstOutcome.Failed != 1 || firstOutcome.Groups != 1 {
		t.Fatalf("unexpected first outcome %+v", firstOutcome)
	}
	failed, _ := database.FailedTracks()
	if len(failed) != 1 || failed[0].Filename != "broken.wav" || failed[0].Error == nil || *failed[0].Error == "" {
		t.Fatalf("unexpected failed list %+v", failed)
	}
	group := firstOutcome.Analysis.Groups[0]
	a, b := group.MemberIDs[0], group.MemberIDs[1]
	if _, err := database.AddFalsePositives([][2]int64{{a, b}}, testNowISO()); err != nil {
		t.Fatal(err)
	}
	secondOutcome, err := RunScan(database, root, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if secondOutcome.Failed != 1 || secondOutcome.Groups != 0 {
		t.Fatalf("unexpected second outcome %+v", secondOutcome)
	}
	if err := os.Remove(distinct); err != nil {
		t.Fatal(err)
	}
	writeToneWAV(t, second, 5.0, 44100, 900.0, 0)
	thirdOutcome, err := RunScan(database, root, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if thirdOutcome.Pruned != 1 || thirdOutcome.Changed != 1 || thirdOutcome.Groups != 0 {
		t.Fatalf("unexpected third outcome %+v", thirdOutcome)
	}
	pairs, _ := database.FalsePositivePairs()
	if len(pairs) != 0 {
		t.Fatalf("expected pair dropped on change, got %v", pairs)
	}
	all, _ := database.AllTracks()
	for _, tr := range all {
		if tr.Filename == "distinct.wav" {
			t.Fatal("distinct.wav should be pruned")
		}
	}
}

func TestRealFullLengthFingerprintsSeparateLongTails(t *testing.T) {
	useRealAudio(t)
	dir := t.TempDir()
	first := filepath.Join(dir, "long-a.wav")
	second := filepath.Join(dir, "long-b.wav")
	start := time.Now()
	writeSignatureWAV(t, first, 121.0, 35.0, 1, 22050)
	writeSignatureWAV(t, second, 121.0, 35.0, 2, 22050)
	fpA, durA, err := audio.FingerprintFile(first)
	if err != nil {
		t.Fatal(err)
	}
	fpB, durB, err := audio.FingerprintFile(second)
	if err != nil {
		t.Fatal(err)
	}
	if durA < 120 || durB < 120 {
		t.Fatalf("expected full durations >120, got %v %v", durA, durB)
	}
	if len(fpA) < 500 || len(fpB) < 500 {
		t.Fatalf("expected full-length fingerprints, got %d and %d", len(fpA), len(fpB))
	}
	if similarityDirect(fpA, durA, fpB, durB) {
		t.Fatalf("long files with different tails must not directly match")
	}
	// Scanning the same long files must not group them.
	root := filepath.Join(t.TempDir(), "music")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	firstCopy := filepath.Join(root, "long-a.wav")
	secondCopy := filepath.Join(root, "long-b.wav")
	dataA, _ := os.ReadFile(first)
	dataB, _ := os.ReadFile(second)
	if err := os.WriteFile(firstCopy, dataA, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secondCopy, dataB, 0o644); err != nil {
		t.Fatal(err)
	}
	database := NewDatabase(filepath.Join(t.TempDir(), "library.db"))
	if err := database.Initialize(); err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	outcome, err := RunScan(database, root, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Failed != 0 || outcome.Processed != 2 || outcome.Groups != 0 {
		t.Fatalf("long tail files must not group: %+v elapsed=%s", outcome, time.Since(start))
	}
	// A short duplicate pair still groups with real full-length fingerprints.
	shortRoot := filepath.Join(t.TempDir(), "short-music")
	if err := os.MkdirAll(shortRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	writeToneWAV(t, filepath.Join(shortRoot, "a.wav"), 4.0, 22050, 330.0, 0)
	data, _ := os.ReadFile(filepath.Join(shortRoot, "a.wav"))
	if err := os.WriteFile(filepath.Join(shortRoot, "b.wav"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	shortDB := NewDatabase(filepath.Join(t.TempDir(), "short.db"))
	if err := shortDB.Initialize(); err != nil {
		t.Fatal(err)
	}
	defer shortDB.Close()
	shortOutcome, err := RunScan(shortDB, shortRoot, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if shortOutcome.Groups != 1 || shortOutcome.Failed != 0 {
		t.Fatalf("short duplicate pair should group: %+v", shortOutcome)
	}
}

func similarityDirect(a []int64, durA float64, b []int64, durB float64) bool {
	return fingerprintsDirectMatch(a, durA, b, durB)
}

func TestScanKeepsTracksAndPairsWhenDiscoveryHasUnreadableFolder(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("chmod 000 folders are still readable as root")
	}
	useFakeAudio(t)
	manager, _ := testManager(t)
	root := filepath.Join(t.TempDir(), "music")
	service, ids := seedLibrary(t, manager, root, []seedSpec{
		{Relative: "keeper.flac", Fingerprint: testFP, Duration: 10, Codec: "flac"},
		{Relative: "locked/copy.flac", Fingerprint: testFP, Duration: 10, Codec: "flac"},
	})
	pair := [2]int64{ids["keeper.flac"], ids["locked/copy.flac"]}
	if _, err := service.db.AddFalsePositives([][2]int64{pair}, testNowISO()); err != nil {
		t.Fatal(err)
	}
	locked := filepath.Join(service.root, "locked")
	if err := os.Chmod(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

	outcome, err := RunScan(service.db, service.root, nil, &service.rootIdentity)
	if err != nil {
		t.Fatal(err)
	}
	if len(outcome.DiscoveryErrors) == 0 {
		t.Fatal("expected a discovery warning for the unreadable folder")
	}
	if outcome.Pruned != 0 {
		t.Fatalf("unreadable folder must not prune tracks, pruned = %d", outcome.Pruned)
	}
	tracks, err := service.db.AllTracks()
	if err != nil {
		t.Fatal(err)
	}
	foundLocked := false
	for _, track := range tracks {
		if track.Path == filepath.Join(service.root, "locked", "copy.flac") {
			foundLocked = true
		}
	}
	if !foundLocked {
		t.Fatalf("track under unreadable folder was pruned: %+v", tracks)
	}
	pairs, err := service.db.FalsePositivePairs()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := pairs[pair]; !ok {
		t.Fatalf("false positive pair under unreadable folder was pruned: %v", pairs)
	}
	if _, err := os.Stat(filepath.Join(service.root, "locked", "copy.flac")); err != nil {
		// The directory is unreadable even for stat, but verify via the root
		// before cleanup restores permissions.
		if os.Geteuid() != 0 {
			// Stat of the file requires execute permission on the folder, so a
			// permission error is expected and proves the file was not moved.
			if !os.IsPermission(err) {
				t.Fatalf("unexpected stat error for hidden file: %v", err)
			}
		}
	}
}
