package library

import (
	"math"
	"testing"
)

func synthTrack(id int64, path string, fp []int64, duration float64, bitrate int64, sampleRate int64) Track {
	return Track{
		ID: id, Path: path, Filename: BaseName(path), Size: 1024, Mtime: 1.0,
		Duration: duration, Fingerprint: fp, Bitrate: bitrate, SampleRate: sampleRate,
		Codec: "flac", Processed: true,
	}
}

func TestQualityBreakdownWeightsAndComponents(t *testing.T) {
	hundredMB := int64(100 * 1024 * 1024)
	best := synthTrack(1, "/music/song.flac", testFP, 10, 320000, 96000)
	best.Size = hundredMB
	bd := ComputeQualityBreakdown(best)
	if bd.FormatPoints != 50 || bd.BitratePoints != 30 || bd.SampleRatePoints != 20 || bd.SizePoints != 1.0 || bd.Total != 101.0 {
		t.Fatalf("unexpected breakdown %+v", bd)
	}
	labels := []string{}
	points := []float64{}
	for _, c := range bd.Components {
		labels = append(labels, c.Label)
		points = append(points, c.Points)
	}
	wantLabels := []string{"Format (FLAC)", "Bitrate (320 kbps)", "Sample rate (96 kHz)", "File size (100.0 MB)"}
	for i := range wantLabels {
		if labels[i] != wantLabels[i] {
			t.Fatalf("label %d got %q want %q", i, labels[i], wantLabels[i])
		}
	}
	wantPoints := []float64{50, 30, 20, 1.0}
	for i := range wantPoints {
		if points[i] != wantPoints[i] {
			t.Fatalf("points %d got %v want %v", i, points[i], wantPoints[i])
		}
	}
}

func TestQualityBreakdownThresholds(t *testing.T) {
	cases := []struct {
		path        string
		bitrate     int64
		sampleRate  int64
		fmt, br, sr float64
	}{
		{"/a.opus", 256000, 48000, 35, 25, 15},
		{"/a.m4a", 192000, 44100, 35, 20, 10},
		{"/a.mp3", 128000, 22050, 30, 15, 5},
		{"/a.ogg", 64000, 0, 25, 5, 0},
		{"/a.wav", 0, 0, 50, 0, 0},
		{"/a.txt", 0, 0, 10, 0, 0},
	}
	for _, tc := range cases {
		track := synthTrack(1, tc.path, testFP, 10, tc.bitrate, tc.sampleRate)
		track.Size = 0
		result := ComputeQualityBreakdown(track)
		if result.FormatPoints != tc.fmt || result.BitratePoints != tc.br || result.SampleRatePoints != tc.sr || result.SizePoints != 0 {
			t.Errorf("case %s got %+v", tc.path, result)
		}
	}
	small := synthTrack(1, "/a.mp3", testFP, 10, 0, 0)
	small.Size = 10 * 1024 * 1024
	if ComputeQualityBreakdown(small).SizePoints != 0.1 {
		t.Fatalf("small size points %v", ComputeQualityBreakdown(small).SizePoints)
	}
	huge := synthTrack(1, "/a.mp3", testFP, 10, 0, 0)
	huge.Size = 5 * 1024 * 1024 * 1024
	if ComputeQualityBreakdown(huge).SizePoints != 50.0 {
		t.Fatalf("huge size points %v", ComputeQualityBreakdown(huge).SizePoints)
	}
}

func TestRecommendKeeperGroupIDAndFormatting(t *testing.T) {
	mp3 := synthTrack(1, "/a.mp3", testFP, 10, 128000, 44100)
	flac := synthTrack(2, "/b.flac", testFP, 10, 320000, 96000)
	keeper, err := RecommendKeeper([]Track{mp3, flac})
	if err != nil || keeper != 2 {
		t.Fatalf("keeper got %d %v", keeper, err)
	}
	tieA := synthTrack(5, "/a.flac", testFP, 10, 320000, 96000)
	tieB := synthTrack(3, "/b.flac", testFP, 10, 320000, 96000)
	keeper, _ = RecommendKeeper([]Track{tieA, tieB})
	if keeper != 3 {
		t.Fatalf("tie keeper got %d", keeper)
	}
	if ReclaimableBytes([]Track{tieA, tieB}, 3) != tieA.Size {
		t.Fatal("reclaimable bytes mismatch")
	}
	if MakeGroupID([]int64{3, 1, 2}) != MakeGroupID([]int64{1, 2, 3}) || len(MakeGroupID([]int64{1, 2, 3})) != 12 {
		t.Fatal("group id determinism failed")
	}
	if MakeGroupID([]int64{1, 2, 3}) == MakeGroupID([]int64{1, 2, 4}) {
		t.Fatal("group id collision")
	}
	if FormatSize(0) != "0 B" || FormatSize(1536) != "1.5 KB" || FormatSize(5*1024*1024) != "5.0 MB" {
		t.Fatal("format size mismatch")
	}
	if FormatBitrate(0) != "Unknown" || FormatBitrate(950400) != "950 kbps" {
		t.Fatal("format bitrate mismatch")
	}
	if FormatSampleRate(0) != "Unknown" || FormatSampleRate(44100) != "44.1 kHz" || FormatSampleRate(48000) != "48 kHz" {
		t.Fatal("format sample rate mismatch")
	}
	if FormatDuration(9.25) != "9.2 s" && FormatDuration(9.25) != "9.3 s" {
		t.Fatalf("format duration got %q", FormatDuration(9.25))
	}
	if FormatDuration(125) != "2:05" || FormatPoints(50) != "50" || FormatPoints(0.25) != "0.2" {
		t.Fatal("format helpers mismatch")
	}
	if PluralizeFiles(1) != "1 file" || PluralizeFiles(2) != "2 files" || RemovalPhrase(1) != "remove 1 file" || RemovalPhrase(3) != "remove 3 files" {
		t.Fatal("pluralization mismatch")
	}
}

func TestDirectMatchThresholds(t *testing.T) {
	fp := testFP
	if !fingerprintsDirectMatch(fp, 10.0, fp, 13.0) {
		t.Fatal("duration diff 3.0 should match")
	}
	if fingerprintsDirectMatch(fp, 10.0, fp, 13.01) {
		t.Fatal("duration diff 3.01 must not match")
	}
	if fingerprintsDirectMatch([]int64{1, 2, 3, 4, 5}, 10, []int64{1, 2, 3, 4, 6}, 10) {
		t.Fatal("ratio 0.8 exactly must not match")
	}
	if !fingerprintsDirectMatch([]int64{1, 2, 3, 4, 5}, 10, []int64{1, 2, 3, 4, 5, 6}, 10) {
		t.Fatal("ratio 10/11 should match")
	}
	if fingerprintsDirectMatch(nil, 10, fp, 10) || fingerprintsDirectMatch(fp, 10, nil, 10) {
		t.Fatal("empty fingerprints must not match")
	}
	if fingerprintSimilarity([]int64{1, 2, 3}, []int64{1, 2, 3}) != 1.0 || fingerprintSimilarity(nil, []int64{1}) != 0.0 {
		t.Fatal("fingerprint similarity mismatch")
	}
}

func TestAnalyzeTracksTransitiveGroupAndNonDirectPair(t *testing.T) {
	base := []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	a := synthTrack(1, "/a.mp3", base, 10.0, 320000, 44100)
	bFP := append(append([]int64{}, base[:9]...), 99)
	cFP := append([]int64{88}, append(append([]int64{}, base[1:9]...), 99)...)
	b := synthTrack(2, "/b.mp3", bFP, 10.5, 320000, 44100)
	c := synthTrack(3, "/c.mp3", cFP, 10.2, 320000, 44100)
	result := AnalyzeTracks([]Track{a, b, c}, nil)
	if len(result.Groups) != 1 {
		t.Fatalf("expected one group, got %d", len(result.Groups))
	}
	group := result.Groups[0]
	if len(group.MemberIDs) != 3 || group.ID != MakeGroupID(group.MemberIDs) {
		t.Fatalf("unexpected group %+v", group)
	}
	ab := result.PairFor(1, 2)
	bc := result.PairFor(2, 3)
	ac := result.PairFor(1, 3)
	if ab == nil || !ab.Direct || bc == nil || !bc.Direct || ac == nil || ac.Direct {
		t.Fatalf("unexpected pair direct flags: ab=%+v bc=%+v ac=%+v", ab, bc, ac)
	}
	if ac.Ratio > 0.8001 || ac.Ratio < 0.7999 {
		t.Fatalf("expected ratio near 0.8, got %v", ac.Ratio)
	}
	if removals, reason := KeeperRemovalMembers(result, group, 1); removals != nil || reason == "" {
		t.Fatalf("keeper 1 should be rejected: %v %v", removals, reason)
	}
	if removals, reason := KeeperRemovalMembers(result, group, 2); reason != "" || len(removals) != 2 {
		t.Fatalf("keeper 2 should allow two removals: %v %v", removals, reason)
	}
	if removals, reason := KeeperRemovalMembers(result, group, 99); removals != nil || reason == "" {
		t.Fatalf("unknown keeper should be rejected: %v %v", removals, reason)
	}
}

func TestAnalyzeTracksFalsePositiveExclusionAndBulkEligibility(t *testing.T) {
	tracks := []Track{
		synthTrack(1, "/a.flac", testFP, 10, 320000, 96000),
		synthTrack(2, "/b.mp3", testFP, 10, 128000, 44100),
		synthTrack(3, "/c.ogg", testFP, 10, 128000, 44100),
	}
	full := AnalyzeTracks(tracks, nil)
	if len(full.Groups) != 1 || full.Groups[0].RecommendedKeeperID != 1 {
		t.Fatalf("unexpected full groups %+v", full.Groups)
	}
	if eligible := BulkEligibleGroups(full); len(eligible) != 1 || eligible[0].Keeper.ID != 1 {
		t.Fatalf("unexpected bulk eligibility %+v", eligible)
	}
	excluded := map[[2]int64]struct{}{{1, 3}: {}, {2, 3}: {}}
	split := AnalyzeTracks(tracks, excluded)
	if len(split.Groups) != 1 || len(split.Groups[0].MemberIDs) != 2 {
		t.Fatalf("expected split group of 2, got %+v", split.Groups)
	}
	partial := AnalyzeTracks(tracks, map[[2]int64]struct{}{{1, 2}: {}})
	if len(partial.Groups) != 1 || len(partial.Groups[0].MemberIDs) != 3 {
		t.Fatalf("expected connected group of 3, got %+v", partial.Groups)
	}
	pair := partial.PairFor(1, 2)
	if pair == nil || !pair.Excluded || !pair.Direct {
		t.Fatalf("expected excluded direct pair, got %+v", pair)
	}
	if removals, reason := KeeperRemovalMembers(partial, partial.Groups[0], 1); removals != nil || reason == "" {
		t.Fatal("keeper with excluded pair must be rejected")
	}
}

func TestAnalyzeTracksBridgeKeeperRequiresAllDirect(t *testing.T) {
	base := []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	bridgeFP := append(append([]int64{}, base[:9]...), 99)
	cFP := append([]int64{88}, append(append([]int64{}, base[1:9]...), 99)...)
	lowA := synthTrack(1, "/a.mp3", base, 10.0, 128000, 44100)
	bridge := synthTrack(2, "/bridge.flac", bridgeFP, 10.0, 320000, 96000)
	lowC := synthTrack(3, "/c.ogg", cFP, 10.0, 128000, 44100)
	result := AnalyzeTracks([]Track{lowA, bridge, lowC}, nil)
	if len(result.Groups) != 1 || result.Groups[0].RecommendedKeeperID != 2 {
		t.Fatalf("expected keeper 2, got %+v", result.Groups)
	}
	if eligible := BulkEligibleGroups(result); len(eligible) != 1 || eligible[0].Keeper.ID != 2 {
		t.Fatalf("expected bridge eligible, got %+v", eligible)
	}
	group := result.Groups[0]
	forced := group
	forced.RecommendedKeeperID = 1
	forced.ReclaimableBytes = ReclaimableBytes(group.Tracks, 1)
	forcedAnalysis := AnalysisResult{Groups: []DuplicateGroup{forced}, PairMetrics: result.PairMetrics}
	if eligible := BulkEligibleGroups(forcedAnalysis); len(eligible) != 0 {
		t.Fatalf("forced non-direct keeper should be ineligible: %+v", eligible)
	}
}

func TestFormatPointsPrecision(t *testing.T) {
	if FormatPoints(0.25) != "0.2" || math.Abs(ConvertPointsForTest(0.25)-0.25) > 1e-12 {
		t.Fatal("format points sanity")
	}
}

func ConvertPointsForTest(value float64) float64 { return value }
