package web

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"go.laravel.com/inertia"
	fw "go.laravel.com/web"

	"app/library"
	"app/services"
	"app/similarity"
)

var audioMIMETypes = map[string]string{
	".mp3":  "audio/mpeg",
	".m4a":  "audio/mp4",
	".mp4":  "audio/mp4",
	".aac":  "audio/aac",
	".ogg":  "audio/ogg",
	".opus": "audio/ogg",
	".flac": "audio/flac",
	".wav":  "audio/wav",
	".aiff": "audio/aiff",
	".aif":  "audio/aiff",
	".wma":  "audio/x-ms-wma",
	".3gp":  "audio/3gpp",
	".webm": "audio/webm",
}

func mimeForPath(filePath string) string {
	suffix := strings.ToLower(filepath.Ext(filePath))
	if mime, ok := audioMIMETypes[suffix]; ok {
		return mime
	}
	return "application/octet-stream"
}

func formatForPath(filePath string, codec string) string {
	suffix := strings.TrimPrefix(strings.ToLower(filepath.Ext(filePath)), ".")
	if suffix != "" {
		return strings.ToUpper(suffix)
	}
	if codec = strings.TrimSpace(codec); codec != "" {
		return strings.ToUpper(codec)
	}
	return "Audio"
}

func bitrateKbps(bitrate int64) int64 {
	if bitrate <= 0 {
		return 0
	}
	return (bitrate + 500) / 1000
}

func relativeDirFor(root string, fullPath string) string {
	relative, err := library.RelativePathFor(root, fullPath)
	if err != nil {
		return ""
	}
	dir := path.Dir(relative)
	if dir == "." || dir == "/" {
		return ""
	}
	return dir
}

func relativeDirFromRelative(relative string) string {
	dir := path.Dir(relative)
	if dir == "." || dir == "/" {
		return ""
	}
	return dir
}

func idleScanState() map[string]any {
	return map[string]any{
		"phase":       "idle",
		"completed":   0,
		"total":       0,
		"currentFile": "",
		"message":     "",
	}
}

func scanState(service *library.Service) map[string]any {
	if service == nil {
		return idleScanState()
	}
	progress := service.ScanStatus()
	phase := string(progress.Phase)
	if phase == "" {
		phase = "idle"
	}
	return map[string]any{
		"phase":       phase,
		"completed":   progress.Completed,
		"total":       progress.Total,
		"currentFile": progress.CurrentFile,
		"message":     progress.Message,
	}
}

func libraryRef(entry library.RegistryEntry) map[string]any {
	return map[string]any{
		"id":         entry.ID,
		"name":       services.LibraryDisplayName(entry.Root),
		"root":       entry.Root,
		"lastScanAt": entry.LastScanAt,
	}
}

func plainMessage(err error) string {
	if err == nil {
		return ""
	}
	message := strings.TrimSpace(err.Error())
	if message == "" {
		return "Something went wrong. Try again."
	}
	return message
}

func renderErrorPage(r *fw.Request, status int, message string) *fw.Response {
	if message == "" {
		message = http.StatusText(status)
	}
	if r.ExpectsJSON() {
		return fw.JSON(map[string]string{"message": message}).WithStatus(status)
	}
	return inertia.Render("Error", inertia.Props{
		"error": map[string]any{
			"status":  status,
			"message": message,
		},
		"status":  status,
		"message": message,
	}).WithStatus(status)
}

func libraryNotFound(r *fw.Request) *fw.Response {
	return inertia.Render("Library/NotFound", inertia.Props{
		"library": nil,
	}).WithStatus(http.StatusNotFound)
}

func emptyTabCounts() map[string]any {
	return map[string]any{
		"duplicates":     0,
		"falsePositives": 0,
		"removed":        0,
	}
}

func renderLibraryLoadError(r *fw.Request, component string, entry *library.RegistryEntry, err error) *fw.Response {
	if entry == nil {
		return renderErrorPage(r, http.StatusInternalServerError, plainMessage(err))
	}

	message := plainMessage(err)
	props := inertia.Props{
		"library":      libraryRef(*entry),
		"scan":         idleScanState(),
		"libraryError": message,
	}
	switch component {
	case "Library/Index":
		props["overview"] = map[string]any{
			"audioFiles":       0,
			"groupCount":       0,
			"reclaimableBytes": int64(0),
		}
		props["groups"] = []any{}
		props["eligibility"] = map[string]any{
			"eligibleGroups": 0,
			"removalCount":   0,
			"skipped":        []any{},
		}
		props["failedFiles"] = []any{}
		props["warnings"] = []string{}
		props["recoveryWarnings"] = []string{}
		props["tabCounts"] = emptyTabCounts()
	case "Library/Group":
		props["group"] = nil
		props["tabCounts"] = emptyTabCounts()
	case "Library/Removed":
		props["trashRoot"] = library.TrashRootFor(entry.Root)
		props["batches"] = []any{}
		props["tabCounts"] = emptyTabCounts()
	case "Library/FalsePositives":
		props["pairs"] = []any{}
		props["tabCounts"] = emptyTabCounts()
	case "Library/Review":
		props["plan"] = nil
		props["unavailable"] = nil
		props["failure"] = nil
	}
	return inertia.Render(component, props)
}

type libraryContext struct {
	service *library.Service
	entry   library.RegistryEntry
}

func libraryRootAccessError(service *library.Service) error {
	identity := service.RootIdentity()
	if _, err := library.VerifyLibraryRoot(service.Root(), &identity); err != nil {
		return err
	}
	dir, err := os.Open(service.Root())
	if err != nil {
		return fmt.Errorf("The library folder could not be opened: %s", service.Root())
	}
	_ = dir.Close()
	return nil
}

func loadLibrary(r *fw.Request, id string, component string) (*libraryContext, *fw.Response) {
	service, entry, err := services.From(r).GetLibrary(id)
	if err != nil {
		if entry == nil {
			return nil, renderErrorPage(r, http.StatusInternalServerError, plainMessage(err))
		}
		return nil, renderLibraryLoadError(r, component, entry, err)
	}
	if service == nil {
		if entry == nil {
			return nil, libraryNotFound(r)
		}
		return nil, renderLibraryLoadError(r, component, entry, errors.New("Could not open this library."))
	}
	if err := libraryRootAccessError(service); err != nil {
		return nil, renderLibraryLoadError(r, component, entry, err)
	}
	return &libraryContext{service: service, entry: *entry}, nil
}

func redirectWithValidationErrors(r *fw.Request, location string, err error) *fw.Response {
	var invalid *fw.InputError
	if errors.As(err, &invalid) {
		return fw.Redirect(location).WithStatus(http.StatusSeeOther).WithErrors(invalid).WithInput()
	}
	return renderErrorPage(r, http.StatusInternalServerError, plainMessage(err))
}

func redirectBackWithValidationErrors(r *fw.Request, err error) *fw.Response {
	var invalid *fw.InputError
	if errors.As(err, &invalid) {
		return fw.Back().WithStatus(http.StatusSeeOther).WithErrors(invalid).WithInput()
	}
	return renderErrorPage(r, http.StatusInternalServerError, plainMessage(err))
}

func flashToast(r *fw.Request, kind string, message string) {
	inertia.Flash(r, "toast", map[string]string{
		"type":    kind,
		"message": message,
	})
}

func flashLibraryNotice(r *fw.Request, notice map[string]any) {
	inertia.Flash(r, "libraryNotice", notice)
}

func tabCounts(service *library.Service) map[string]any {
	duplicates := 0
	if analysis, err := service.Analysis(); err == nil {
		duplicates = len(analysis.Groups)
	}
	falsePositives := 0
	if records, err := service.ListFalsePositives(); err == nil {
		falsePositives = len(records)
	}
	removed := 0
	if batches, err := service.ListTrashBatches(); err == nil {
		for _, batch := range batches {
			if batch.State == "quarantined" {
				removed++
			}
		}
	}
	return map[string]any{
		"duplicates":     duplicates,
		"falsePositives": falsePositives,
		"removed":        removed,
	}
}

func scoreComponents(breakdown library.QualityBreakdown) []map[string]any {
	components := make([]map[string]any, 0, len(breakdown.Components))
	for _, component := range breakdown.Components {
		components = append(components, map[string]any{
			"label":  component.Label,
			"points": component.Points,
		})
	}
	return components
}

func scoreProp(track library.Track) map[string]any {
	breakdown := library.ComputeQualityBreakdown(track)
	return map[string]any{
		"total":      breakdown.Total,
		"components": scoreComponents(breakdown),
	}
}

func copySummary(track library.Track, root string, libraryID string) map[string]any {
	filename := track.Filename
	if filename == "" {
		filename = filepath.Base(track.Path)
	}
	return map[string]any{
		"trackId":      track.ID,
		"filename":     filename,
		"relativeDir":  relativeDirFor(root, track.Path),
		"format":       formatForPath(track.Path, track.Codec),
		"codec":        track.Codec,
		"bitrateKbps":  bitrateKbps(track.Bitrate),
		"sampleRateHz": track.SampleRate,
		"sizeBytes":    track.Size,
		"durationSec":  track.Duration,
		"title":        track.Title,
		"artist":       track.Artist,
		"album":        track.Album,
		"mime":         mimeForPath(track.Path),
		"audioUrl":     fmt.Sprintf("/libraries/%s/tracks/%d/audio", libraryID, track.ID),
	}
}

func groupKeeper(group library.DuplicateGroup) (library.Track, bool) {
	if keeper, ok := group.Keeper(); ok {
		return keeper, true
	}
	if len(group.Tracks) > 0 {
		return group.Tracks[0], false
	}
	return library.Track{}, false
}

func groupTitleAndTags(group library.DuplicateGroup) (title, artist, album, subtitle string) {
	keeper, ok := groupKeeper(group)
	if ok || len(group.Tracks) > 0 {
		title = strings.TrimSpace(keeper.Title)
		if title == "" {
			title = strings.TrimSpace(keeper.Filename)
		}
		artist = strings.TrimSpace(keeper.Artist)
		album = strings.TrimSpace(keeper.Album)
	}
	if title == "" {
		title = "Duplicate group"
	}
	parts := make([]string, 0, 2)
	if artist != "" {
		parts = append(parts, artist)
	}
	if album != "" {
		parts = append(parts, album)
	}
	subtitle = strings.Join(parts, " · ")
	return title, artist, album, subtitle
}

func groupRow(group library.DuplicateGroup) map[string]any {
	title, _, _, subtitle := groupTitleAndTags(group)
	keeper, _ := groupKeeper(group)
	score := library.QualityScore(keeper)
	return map[string]any{
		"id":                group.ID,
		"title":             title,
		"subtitle":          subtitle,
		"copyCount":         len(group.Tracks),
		"keeperFilename":    keeper.Filename,
		"keeperFormat":      formatForPath(keeper.Path, keeper.Codec),
		"keeperBitrateKbps": bitrateKbps(keeper.Bitrate),
		"keeperScore":       score,
		"reclaimableBytes":  group.ReclaimableBytes,
	}
}

type groupCopyEntry struct {
	track     library.Track
	score     library.QualityBreakdown
	prop      map[string]any
	recommend bool
}

func buildGroupDetail(service *library.Service, libraryID string, analysis library.AnalysisResult, group library.DuplicateGroup) map[string]any {
	title, artist, album, subtitle := groupTitleAndTags(group)
	root := service.Root()

	entries := make([]groupCopyEntry, 0, len(group.Tracks))
	for _, track := range group.Tracks {
		entry := groupCopyEntry{
			track:     track,
			score:     library.ComputeQualityBreakdown(track),
			recommend: track.ID == group.RecommendedKeeperID,
		}
		entry.prop = copySummary(track, root, libraryID)
		entry.prop["score"] = map[string]any{
			"total":      entry.score.Total,
			"components": scoreComponents(entry.score),
		}
		entry.prop["recommended"] = entry.recommend
		entries = append(entries, entry)
	}
	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if a.recommend != b.recommend {
			return a.recommend
		}
		if a.score.Total != b.score.Total {
			return a.score.Total > b.score.Total
		}
		return a.track.ID < b.track.ID
	})

	copies := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		copies = append(copies, entry.prop)
	}

	pairs := make([]map[string]any, 0, len(entries)*(len(entries)-1)/2)
	for i := 0; i < len(entries); i++ {
		for j := i + 1; j < len(entries); j++ {
			first, second := entries[i].track, entries[j].track
			ratio := 0.0
			durationDiff := math.Abs(first.Duration - second.Duration)
			direct := false
			excluded := false
			if metrics := analysis.PairFor(first.ID, second.ID); metrics != nil {
				ratio = metrics.Ratio
				durationDiff = metrics.DurationDiff
				direct = metrics.Direct && !metrics.Excluded
				excluded = metrics.Excluded
			} else if len(first.Fingerprint) > 0 && len(second.Fingerprint) > 0 {
				ratio = similarity.Ratio(first.Fingerprint, second.Fingerprint)
				direct = ratio > library.SimilarityThreshold && durationDiff <= library.DurationToleranceSeconds
			}
			pairs = append(pairs, map[string]any{
				"trackA":          first.ID,
				"trackB":          second.ID,
				"ratio":           ratio,
				"durationDiffSec": durationDiff,
				"direct":          direct,
				"excluded":        excluded,
			})
		}
	}

	return map[string]any{
		"id":               group.ID,
		"title":            title,
		"subtitle":         subtitle,
		"artist":           artist,
		"album":            album,
		"reclaimableBytes": group.ReclaimableBytes,
		"copies":           copies,
		"pairwise":         pairs,
	}
}

func timeFromSnapshot(snapshot library.FileSnapshot) time.Time {
	if snapshot.MtimeNs != 0 {
		return time.Unix(0, snapshot.MtimeNs).UTC()
	}
	return time.Unix(0, int64(snapshot.Mtime*1e9)).UTC()
}
