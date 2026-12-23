package library

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"app/similarity"
)

// AudioExtensions lists file suffixes discovered as audio.
var AudioExtensions = map[string]struct{}{
	".mp3": {}, ".m4a": {}, ".aac": {}, ".ogg": {}, ".opus": {}, ".flac": {},
	".wav": {}, ".aiff": {}, ".aif": {}, ".wma": {}, ".mp4": {}, ".3gp": {}, ".webm": {},
}

const (
	SimilarityThreshold      = 0.80
	SimilarityQuickThreshold = 0.60
	DurationToleranceSeconds = 3.0
	FingerprintMode          = "full-length-v1"
	MaxWorkers               = 2
	PlanTTLSeconds           = 900.0
	GroupIDLength            = 12
	LibraryIDLength          = 12
)

// Track mirrors the V1 tracks table row.
type Track struct {
	ID          int64   `json:"id"`
	Path        string  `json:"path"`
	Filename    string  `json:"filename"`
	Size        int64   `json:"size"`
	Mtime       float64 `json:"mtime"`
	Duration    float64 `json:"duration"`
	Fingerprint []int64 `json:"-"`
	Bitrate     int64   `json:"bitrate"`
	SampleRate  int64   `json:"sampleRate"`
	Codec       string  `json:"codec"`
	Title       string  `json:"title"`
	Artist      string  `json:"artist"`
	Album       string  `json:"album"`
	Processed   bool    `json:"processed"`
	Error       *string `json:"error"`
}

// DiscoveredFile is one regular audio file found by the directory walk.
type DiscoveredFile struct {
	Path     string
	Filename string
	Size     int64
	Mtime    float64
}

// SyncResult counts changes from synchronizing discovery with the database.
type SyncResult struct {
	Added   int
	Changed int
	Pruned  int
}

// ScoreComponent is one visible contribution to a quality score.
type ScoreComponent struct {
	Label  string  `json:"label"`
	Points float64 `json:"points"`
}

// QualityBreakdown is the total quality score with every component exposed.
type QualityBreakdown struct {
	Total            float64          `json:"total"`
	FormatPoints     float64          `json:"formatPoints"`
	BitratePoints    float64          `json:"bitratePoints"`
	SampleRatePoints float64          `json:"sampleRatePoints"`
	SizePoints       float64          `json:"sizePoints"`
	Components       []ScoreComponent `json:"components"`
}

// PairMetrics is the acoustic comparison for a pair of tracks in one group.
type PairMetrics struct {
	TrackA       int64   `json:"trackA"`
	TrackB       int64   `json:"trackB"`
	Ratio        float64 `json:"ratio"`
	DurationDiff float64 `json:"durationDiffSec"`
	Direct       bool    `json:"direct"`
	Excluded     bool    `json:"excluded"`
}

// Key returns the canonical ordered track id pair.
func (p PairMetrics) Key() [2]int64 {
	if p.TrackA <= p.TrackB {
		return [2]int64{p.TrackA, p.TrackB}
	}
	return [2]int64{p.TrackB, p.TrackA}
}

// DuplicateGroup is a connected component of duplicate tracks.
type DuplicateGroup struct {
	ID                  string  `json:"id"`
	MemberIDs           []int64 `json:"memberIds"`
	Tracks              []Track `json:"tracks"`
	RecommendedKeeperID int64   `json:"recommendedKeeperId"`
	ReclaimableBytes    int64   `json:"reclaimableBytes"`
}

// Track returns the group member with trackID, or nil.
func (g DuplicateGroup) Track(trackID int64) *Track {
	for i := range g.Tracks {
		if g.Tracks[i].ID == trackID {
			return &g.Tracks[i]
		}
	}
	return nil
}

// Keeper returns the recommended keeper member.
func (g DuplicateGroup) Keeper() (Track, bool) {
	track := g.Track(g.RecommendedKeeperID)
	if track == nil {
		return Track{}, false
	}
	return *track, true
}

// AnalysisResult is the current duplicate analysis: groups plus pair metrics.
type AnalysisResult struct {
	Groups      []DuplicateGroup `json:"groups"`
	PairMetrics []PairMetrics    `json:"pairMetrics"`
}

// FindGroup returns the group with groupID or nil.
func (a AnalysisResult) FindGroup(groupID string) *DuplicateGroup {
	for i := range a.Groups {
		if a.Groups[i].ID == groupID {
			return &a.Groups[i]
		}
	}
	return nil
}

// PairFor returns metrics for a track pair, if compared.
func (a AnalysisResult) PairFor(trackA, trackB int64) *PairMetrics {
	low, high := trackA, trackB
	if low > high {
		low, high = high, low
	}
	for i := range a.PairMetrics {
		if a.PairMetrics[i].TrackA == low && a.PairMetrics[i].TrackB == high {
			return &a.PairMetrics[i]
		}
	}
	return nil
}

// StoredFalsePositive is a persisted excluded pair with track rows.
type StoredFalsePositive struct {
	First     Track
	Second    Track
	CreatedAt string
}

// FalsePositiveRecord is a persisted pair with computed similarity.
type FalsePositiveRecord struct {
	First        Track   `json:"-"`
	Second       Track   `json:"-"`
	Similarity   float64 `json:"ratio"`
	DurationDiff float64 `json:"durationDiffSec"`
	CreatedAt    string  `json:"createdAt"`
}

// TrashEntry is one quarantined file with everything needed to restore it.
type TrashEntry struct {
	BatchID         string
	OriginalTrackID int64
	OriginalPath    string
	RelativePath    string
	Filename        string
	Size            int64
	Mtime           float64
	Duration        float64
	Fingerprint     []int64
	Bitrate         int64
	SampleRate      int64
	Codec           string
	Title           string
	Artist          string
	Album           string
	MetadataFresh   bool
}

// TrashBatch is a quarantine batch and its entries.
type TrashBatch struct {
	BatchID       string
	CreatedAt     string
	State         string
	LibraryRoot   string
	TotalBytes    int64
	KeeperSummary string
	RestoredAt    *string
	Entries       []TrashEntry
}

// FileSnapshot validates filesystem state for a file under the library root.
type FileSnapshot struct {
	Path    string
	Size    int64
	Mtime   float64
	Device  uint64
	Inode   uint64
	MtimeNs int64
}

// RemovalSnapshot captures state of one file selected for removal.
type RemovalSnapshot struct {
	TrackID int64
	Path    string
	Size    int64
	Mtime   float64
}

// PlanGroup is one group and keeper captured by a removal plan.
type PlanGroup struct {
	GroupID        string
	MemberIDs      []int64
	KeeperID       int64
	KeeperPath     string
	KeeperFilename string
	KeeperSize     int64
	KeeperMtime    float64
	Removals       []RemovalSnapshot
}

// BulkGroupEligibility is snapshot-aware eligibility of one group.
type BulkGroupEligibility struct {
	Group     DuplicateGroup
	Keeper    Track
	Eligible  bool
	Reason    string
	PlanGroup *PlanGroup
}

// RemovalCount returns the number of files a plan group would remove.
func (b BulkGroupEligibility) RemovalCount() int {
	if b.PlanGroup == nil {
		return 0
	}
	return len(b.PlanGroup.Removals)
}

// BulkEligibility reports every current group including skipped groups.
type BulkEligibility struct {
	Groups []BulkGroupEligibility
}

// Eligible returns eligible group entries.
func (b BulkEligibility) Eligible() []BulkGroupEligibility {
	var out []BulkGroupEligibility
	for _, item := range b.Groups {
		if item.Eligible {
			out = append(out, item)
		}
	}
	return out
}

// Skipped returns ineligible group entries.
func (b BulkEligibility) Skipped() []BulkGroupEligibility {
	var out []BulkGroupEligibility
	for _, item := range b.Groups {
		if !item.Eligible {
			out = append(out, item)
		}
	}
	return out
}

// EligibleGroupCount returns the number of eligible groups.
func (b BulkEligibility) EligibleGroupCount() int {
	return len(b.Eligible())
}

// RemovalCount returns the number of files eligible groups would remove.
func (b BulkEligibility) RemovalCount() int {
	total := 0
	for _, item := range b.Groups {
		if item.Eligible {
			total += item.RemovalCount()
		}
	}
	return total
}

// RemovalPlan is a short-lived single-use removal plan stored in memory.
type RemovalPlan struct {
	Token     string
	LibraryID string
	Groups    []PlanGroup
	Phrase    string
	CreatedAt time.Time
	ExpiresAt time.Time
	Bulk      bool
}

// RemovalCount returns the number of files the plan would remove.
func (p RemovalPlan) RemovalCount() int {
	total := 0
	for _, group := range p.Groups {
		total += len(group.Removals)
	}
	return total
}

// TotalBytes returns the total size of files the plan would remove.
func (p RemovalPlan) TotalBytes() int64 {
	var total int64
	for _, group := range p.Groups {
		for _, removal := range group.Removals {
			total += removal.Size
		}
	}
	return total
}

// RemovalResult is the result of a completed quarantine batch.
type RemovalResult struct {
	BatchID    string
	MovedCount int
	TotalBytes int64
}

// RestoreResult is the result of a completed restore.
type RestoreResult struct {
	BatchID       string
	RestoredCount int
	TargetPaths   []string
}

// RegistryEntry is one known library in the registry file.
type RegistryEntry struct {
	ID           string  `json:"id"`
	Root         string  `json:"root"`
	CreatedAt    string  `json:"createdAt"`
	LastOpenedAt string  `json:"lastOpenedAt"`
	LastScanAt   *string `json:"lastScanAt"`
	TrackCount   int     `json:"trackCount"`
	GroupCount   int     `json:"groupCount"`
}

// ScanPhase names a scan lifecycle phase.
type ScanPhase string

const (
	ScanPhaseIdle           ScanPhase = "idle"
	ScanPhaseDiscovering    ScanPhase = "discovering"
	ScanPhaseFingerprinting ScanPhase = "fingerprinting"
	ScanPhaseAnalyzing      ScanPhase = "analyzing"
	ScanPhaseDone           ScanPhase = "done"
	ScanPhaseFailed         ScanPhase = "failed"
)

// ScanProgress is an immutable snapshot polled by the UI.
type ScanProgress struct {
	Phase       ScanPhase `json:"phase"`
	Completed   int       `json:"completed"`
	Total       int       `json:"total"`
	CurrentFile string    `json:"currentFile"`
	Message     string    `json:"message"`
	UpdatedAt   time.Time `json:"-"`
}

// ActiveScanPhase reports whether the progress phase is active.
func ActiveScanPhase(progress ScanProgress) bool {
	return progress.Phase == ScanPhaseDiscovering ||
		progress.Phase == ScanPhaseFingerprinting ||
		progress.Phase == ScanPhaseAnalyzing
}

// ScanOutcome summarizes one successful scan.
type ScanOutcome struct {
	Discovered      int
	Added           int
	Changed         int
	Pruned          int
	Processed       int
	Failed          int
	Groups          int
	DiscoveryErrors []string
	Analysis        AnalysisResult
}

// FormatSize formats a byte count in binary units with one decimal place.
func FormatSize(sizeBytes int64) string {
	value := float64(sizeBytes)
	sign := ""
	if value < 0 {
		sign = "-"
		value = -value
	}
	units := []string{"B", "KB", "MB", "GB"}
	for _, unit := range units {
		if value < 1024.0 {
			if unit == "B" {
				return fmt.Sprintf("%s%d B", sign, int64(value))
			}
			return fmt.Sprintf("%s%.1f %s", sign, value, unit)
		}
		value /= 1024.0
	}
	return fmt.Sprintf("%s%.1f TB", sign, value)
}

// FormatBitrate formats bits per second using Python-style half-even rounding.
func FormatBitrate(bitrateBps int64) string {
	if bitrateBps <= 0 {
		return "Unknown"
	}
	rounded := math.RoundToEven(float64(bitrateBps) / 1000.0)
	return fmt.Sprintf("%d kbps", int64(rounded))
}

// FormatSampleRate formats a sample rate in Hz.
func FormatSampleRate(sampleRateHz int64) string {
	if sampleRateHz <= 0 {
		return "Unknown"
	}
	if sampleRateHz%1000 == 0 {
		return fmt.Sprintf("%d kHz", sampleRateHz/1000)
	}
	value := strconv.FormatFloat(float64(sampleRateHz)/1000.0, 'g', -1, 64)
	return value + " kHz"
}

// FormatDuration formats a duration in seconds.
func FormatDuration(seconds float64) string {
	if seconds < 0 {
		seconds = 0
	}
	if seconds < 60 {
		return fmt.Sprintf("%.1f s", seconds)
	}
	total := int64(math.RoundToEven(seconds))
	minutes := total / 60
	remainder := total % 60
	return fmt.Sprintf("%d:%02d", minutes, remainder)
}

// FormatPoints formats a score contribution without trailing zeros.
func FormatPoints(points float64) string {
	if points == math.Trunc(points) {
		return fmt.Sprintf("%.0f", points)
	}
	return fmt.Sprintf("%.1f", points)
}

// PluralizeFiles returns "1 file" or "N files".
func PluralizeFiles(count int) string {
	if count == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", count)
}

// RemovalPhrase returns the exact typed confirmation phrase.
func RemovalPhrase(count int) string {
	return fmt.Sprintf("remove %d %s", count, map[bool]string{true: "file", false: "files"}[count == 1])
}

// NowISO formats a time as UTC ISO-8601 with seconds precision and +00:00.
func NowISO(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05+00:00")
}

// UtcNowISO returns the current UTC timestamp in storage format.
func UtcNowISO() string { return NowISO(time.Now()) }

// MakeLibraryID returns the deterministic short SHA-256 hash of a root path.
func MakeLibraryID(root string) string {
	sum := sha256.Sum256([]byte(root))
	return hex.EncodeToString(sum[:])[:LibraryIDLength]
}

// MakeGroupID returns the deterministic short hash of sorted track ids.
func MakeGroupID(trackIDs []int64) string {
	seen := make(map[int64]struct{}, len(trackIDs))
	unique := make([]int64, 0, len(trackIDs))
	for _, id := range trackIDs {
		if _, ok := seen[id]; !ok {
			seen[id] = struct{}{}
			unique = append(unique, id)
		}
	}
	sort.Slice(unique, func(i, j int) bool { return unique[i] < unique[j] })
	parts := make([]string, len(unique))
	for i, id := range unique {
		parts[i] = strconv.FormatInt(id, 10)
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, ",")))
	return hex.EncodeToString(sum[:])[:GroupIDLength]
}

var losslessSuffixes = map[string]struct{}{
	".flac": {}, ".wav": {}, ".aiff": {}, ".aif": {}, ".alac": {},
}
var formatPoints = map[string]float64{
	"lossless": 50, "opus": 35, "aac": 35, "mp3": 30, "ogg": 25, "other": 10,
}

func formatFamily(path string) (string, string) {
	suffix := ""
	if idx := strings.LastIndex(path, "."); idx >= 0 {
		suffix = strings.ToLower(path[idx:])
	}
	if _, ok := losslessSuffixes[suffix]; ok {
		return "lossless", strings.ToUpper(strings.TrimPrefix(suffix, "."))
	}
	switch suffix {
	case ".opus":
		return "opus", "OPUS"
	case ".aac", ".m4a":
		return "aac", strings.ToUpper(strings.TrimPrefix(suffix, "."))
	case ".mp3":
		return "mp3", "MP3"
	case ".ogg":
		return "ogg", "OGG"
	}
	label := "unknown"
	if suffix != "" {
		label = strings.ToUpper(strings.TrimPrefix(suffix, "."))
	}
	return "other", label
}

// ComputeQualityBreakdown computes the quality score with every component exposed.
func ComputeQualityBreakdown(track Track) QualityBreakdown {
	family, label := formatFamily(track.Path)
	formatScore := formatPoints[family]

	var bitratePoints float64
	bitrateLabel := "Unknown"
	if track.Bitrate > 0 {
		switch {
		case track.Bitrate >= 320000:
			bitratePoints = 30
		case track.Bitrate >= 256000:
			bitratePoints = 25
		case track.Bitrate >= 192000:
			bitratePoints = 20
		case track.Bitrate >= 128000:
			bitratePoints = 15
		default:
			bitratePoints = 5
		}
		bitrateLabel = FormatBitrate(track.Bitrate)
	}

	var sampleRatePoints float64
	sampleRateLabel := "Unknown"
	if track.SampleRate > 0 {
		switch {
		case track.SampleRate >= 96000:
			sampleRatePoints = 20
		case track.SampleRate >= 48000:
			sampleRatePoints = 15
		case track.SampleRate >= 44100:
			sampleRatePoints = 10
		default:
			sampleRatePoints = 5
		}
		sampleRateLabel = FormatSampleRate(track.SampleRate)
	}

	sizePoints := math.Min(float64(track.Size)/(100*1024*1024), 50.0)
	total := formatScore + bitratePoints + sampleRatePoints + sizePoints
	components := []ScoreComponent{
		{Label: fmt.Sprintf("Format (%s)", label), Points: formatScore},
		{Label: fmt.Sprintf("Bitrate (%s)", bitrateLabel), Points: bitratePoints},
		{Label: fmt.Sprintf("Sample rate (%s)", sampleRateLabel), Points: sampleRatePoints},
		{Label: fmt.Sprintf("File size (%s)", FormatSize(track.Size)), Points: sizePoints},
	}
	return QualityBreakdown{
		Total:            total,
		FormatPoints:     formatScore,
		BitratePoints:    bitratePoints,
		SampleRatePoints: sampleRatePoints,
		SizePoints:       sizePoints,
		Components:       components,
	}
}

// QualityScore returns just the total quality score for a track.
func QualityScore(track Track) float64 {
	return ComputeQualityBreakdown(track).Total
}

// RecommendKeeper chooses the highest quality track, ties by lowest track id.
func RecommendKeeper(tracks []Track) (int64, error) {
	if len(tracks) == 0 {
		return 0, fmt.Errorf("Cannot recommend a keeper for an empty group.")
	}
	best := tracks[0]
	bestScore := QualityScore(best)
	for _, track := range tracks[1:] {
		score := QualityScore(track)
		if score > bestScore || (score == bestScore && track.ID < best.ID) {
			best = track
			bestScore = score
		}
	}
	return best.ID, nil
}

// ReclaimableBytes returns bytes recovered by keeping only keeperID.
func ReclaimableBytes(tracks []Track, keeperID int64) int64 {
	var total int64
	for _, track := range tracks {
		if track.ID != keeperID {
			total += track.Size
		}
	}
	return total
}

func fingerprintSimilarity(first, second []int64) float64 {
	if len(first) == 0 || len(second) == 0 {
		return 0.0
	}
	return similarity.Ratio(first, second)
}

func fingerprintsDirectMatch(first []int64, firstDuration float64, second []int64, secondDuration float64) bool {
	return similarity.DirectMatch(first, firstDuration, second, secondDuration)
}

// AnalyzeTracks builds duplicate groups with union-find over non-excluded
// direct matches and retains pair metrics for every intra-group pair.
func AnalyzeTracks(tracks []Track, excluded map[[2]int64]struct{}) AnalysisResult {
	if excluded == nil {
		excluded = map[[2]int64]struct{}{}
	}
	ordered := make([]Track, 0, len(tracks))
	for _, track := range tracks {
		if track.Processed && len(track.Fingerprint) > 0 {
			ordered = append(ordered, track)
		}
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].Duration != ordered[j].Duration {
			return ordered[i].Duration < ordered[j].Duration
		}
		return ordered[i].ID < ordered[j].ID
	})
	count := len(ordered)
	parent := make([]int, count)
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(index int) int {
		for parent[index] != index {
			parent[index] = parent[parent[index]]
			index = parent[index]
		}
		return index
	}
	union := func(left, right int) {
		leftRoot := find(left)
		rightRoot := find(right)
		if leftRoot != rightRoot {
			parent[rightRoot] = leftRoot
		}
	}
	for i := 0; i < count; i++ {
		first := ordered[i]
		for j := i + 1; j < count; j++ {
			second := ordered[j]
			if second.Duration-first.Duration > DurationToleranceSeconds {
				break
			}
			low, high := first.ID, second.ID
			if low > high {
				low, high = high, low
			}
			if _, skip := excluded[[2]int64{low, high}]; skip {
				continue
			}
			matcher := similarity.NewMatcher(first.Fingerprint, second.Fingerprint)
			if matcher.QuickRatio() < SimilarityQuickThreshold {
				continue
			}
			if matcher.Ratio() > SimilarityThreshold {
				union(i, j)
			}
		}
	}
	components := map[int][]Track{}
	orderRoots := make([]int, 0)
	for index, track := range ordered {
		root := find(index)
		if _, ok := components[root]; !ok {
			orderRoots = append(orderRoots, root)
		}
		components[root] = append(components[root], track)
	}
	groups := make([]DuplicateGroup, 0)
	pairMetrics := make([]PairMetrics, 0)
	for _, root := range orderRoots {
		members := components[root]
		if len(members) < 2 {
			continue
		}
		sort.Slice(members, func(i, j int) bool { return members[i].ID < members[j].ID })
		memberIDs := make([]int64, len(members))
		for i, member := range members {
			memberIDs[i] = member.ID
		}
		for firstIndex, first := range members {
			for _, second := range members[firstIndex+1:] {
				keyLow, keyHigh := first.ID, second.ID
				if keyLow > keyHigh {
					keyLow, keyHigh = keyHigh, keyLow
				}
				ratio := fingerprintSimilarity(first.Fingerprint, second.Fingerprint)
				durationDiff := math.Abs(first.Duration - second.Duration)
				direct := ratio > SimilarityThreshold &&
					durationDiff <= DurationToleranceSeconds &&
					len(first.Fingerprint) > 0 && len(second.Fingerprint) > 0
				_, isExcluded := excluded[[2]int64{keyLow, keyHigh}]
				pairMetrics = append(pairMetrics, PairMetrics{
					TrackA:       keyLow,
					TrackB:       keyHigh,
					Ratio:        ratio,
					DurationDiff: durationDiff,
					Direct:       direct,
					Excluded:     isExcluded,
				})
			}
		}
		keeperID, _ := RecommendKeeper(members)
		groups = append(groups, DuplicateGroup{
			ID:                  MakeGroupID(memberIDs),
			MemberIDs:           memberIDs,
			Tracks:              members,
			RecommendedKeeperID: keeperID,
			ReclaimableBytes:    ReclaimableBytes(members, keeperID),
		})
	}
	sort.SliceStable(groups, func(i, j int) bool {
		if groups[i].ReclaimableBytes != groups[j].ReclaimableBytes {
			return groups[i].ReclaimableBytes > groups[j].ReclaimableBytes
		}
		return groups[i].ID < groups[j].ID
	})
	sort.SliceStable(pairMetrics, func(i, j int) bool {
		if pairMetrics[i].TrackA != pairMetrics[j].TrackA {
			return pairMetrics[i].TrackA < pairMetrics[j].TrackA
		}
		return pairMetrics[i].TrackB < pairMetrics[j].TrackB
	})
	return AnalysisResult{Groups: groups, PairMetrics: pairMetrics}
}

// KeeperRemovalMembers returns removable copies for a keeper, or a reason why
// that keeper cannot be used. Every other member must directly match the
// keeper and must not be an excluded false-positive pair.
func KeeperRemovalMembers(analysis AnalysisResult, group DuplicateGroup, keeperID int64) ([]Track, string) {
	if group.Track(keeperID) == nil {
		return nil, "That copy is not part of this group."
	}
	var removals []Track
	for _, track := range group.Tracks {
		if track.ID == keeperID {
			continue
		}
		metrics := analysis.PairFor(keeperID, track.ID)
		if metrics == nil {
			return nil, fmt.Sprintf("%s has not been compared with this copy.", track.Filename)
		}
		if metrics.Excluded {
			return nil, fmt.Sprintf("%s is marked as a false positive with this copy.", track.Filename)
		}
		if !metrics.Direct {
			return nil, fmt.Sprintf("%s does not directly match this copy (%.1f%% similarity, %.1f s duration difference).",
				track.Filename, metrics.Ratio*100, metrics.DurationDiff)
		}
		removals = append(removals, track)
	}
	return removals, ""
}

// EligibleGroup pairs a group with its recommended keeper for bulk removal.
type EligibleGroup struct {
	Group  DuplicateGroup
	Keeper Track
}

// BulkEligibleGroups returns groups whose recommended keeper directly matches
// every other member.
func BulkEligibleGroups(analysis AnalysisResult) []EligibleGroup {
	var eligible []EligibleGroup
	for _, group := range analysis.Groups {
		keeper, ok := group.Keeper()
		if !ok {
			continue
		}
		removals, reason := KeeperRemovalMembers(analysis, group, keeper.ID)
		if removals != nil && reason == "" && len(removals) == len(group.Tracks)-1 {
			eligible = append(eligible, EligibleGroup{Group: group, Keeper: keeper})
		}
	}
	return eligible
}

// CopyTrack returns a deep-ish copy of a track value including fingerprint.
func CopyTrack(track Track) Track {
	if track.Fingerprint != nil {
		track.Fingerprint = append([]int64(nil), track.Fingerprint...)
	}
	return track
}

// SortedUniqueInt64 returns sorted unique ids.
func SortedUniqueInt64(values []int64) []int64 {
	seen := map[int64]struct{}{}
	out := make([]int64, 0, len(values))
	for _, v := range values {
		if _, ok := seen[v]; !ok {
			seen[v] = struct{}{}
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// BaseName returns the final path component.
func BaseName(path string) string { return filepath.Base(path) }
