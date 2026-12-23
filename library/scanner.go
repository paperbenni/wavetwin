package library

import (
	"fmt"
	"log"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// DiscoverAudioFiles walks root without following symlinks and finds audio
// files. Hidden names, .wavetwin, symlinks and non-regular files are skipped.
func DiscoverAudioFiles(root string, expectedRoot *RootIdentity) ([]DiscoveredFile, []string, error) {
	identity, err := VerifyLibraryRoot(root, expectedRoot)
	if err != nil {
		return nil, nil, err
	}
	handle, err := OpenVerifiedRoot(root, &identity)
	if err != nil {
		return nil, nil, err
	}
	discovered := make([]DiscoveredFile, 0)
	walkErrors := make([]string, 0)
	walkDirectory(handle.FD, root, &discovered, &walkErrors)
	handle.Close()
	if _, err := VerifyLibraryRoot(root, &identity); err != nil {
		return nil, nil, err
	}
	return discovered, walkErrors, nil
}

func walkDirectory(dirFD int, dirFullPath string, discovered *[]DiscoveredFile, walkErrors *[]string) {
	names, err := listDirNames(dirFD)
	if err != nil {
		*walkErrors = append(*walkErrors, fmt.Sprintf("Cannot read folder %s: %s", dirFullPath, err.Error()))
		return
	}
	dirs := make([]string, 0)
	for _, name := range names {
		if strings.HasPrefix(name, ".") {
			continue
		}
		info, err := StatChild(dirFD, name)
		if err != nil || info == nil {
			if err != nil {
				full := filepath.Join(dirFullPath, name)
				*walkErrors = append(*walkErrors, fmt.Sprintf("Cannot inspect %s: %s", full, err.Error()))
			}
			continue
		}
		if info.IsSymlink() {
			continue
		}
		if info.IsDir() {
			dirs = append(dirs, name)
			continue
		}
		if !info.IsRegular() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(name))
		if _, ok := AudioExtensions[ext]; !ok {
			continue
		}
		full := filepath.Join(dirFullPath, name)
		*discovered = append(*discovered, DiscoveredFile{
			Path:     full,
			Filename: name,
			Size:     info.Size,
			Mtime:    info.Mtime,
		})
	}
	sort.Strings(dirs)
	for _, name := range dirs {
		childFD, err := OpenChildDirFD(dirFD, name, false)
		if err != nil {
			full := filepath.Join(dirFullPath, name)
			*walkErrors = append(*walkErrors, fmt.Sprintf("Cannot read folder %s: %s", full, err.Error()))
			continue
		}
		walkDirectory(childFD, filepath.Join(dirFullPath, name), discovered, walkErrors)
		closeFD(childFD)
	}
}

func closeFD(fd int) {
	if fd >= 0 {
		_ = closeUnix(fd)
	}
}

// ProcessTrack fingerprints and probes one track, recording either success or
// a single-track error. Returns "" on success or a short error description.
func ProcessTrack(db ScanStore, root string, track Track, rootIdentity *RootIdentity) (result string) {
	message := ""
	success := false
	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				message = fmt.Sprintf("Unexpected processing error: %v", recovered)
				success = false
			}
		}()
		file, snapshot, err := OpenVerifiedFile(root, track.Path, rootIdentity)
		if err != nil {
			message = err.Error()
			return
		}
		defer file.Close()
		if snapshot.Size != track.Size || snapshot.Mtime != track.Mtime {
			message = "The file changed while it was being scanned; it will be retried next scan."
			return
		}
		fingerprint, fpcalcDuration, err := fingerprintOpenFile(file)
		if err != nil {
			message = err.Error()
			return
		}
		if _, err := VerifyOpenFileUnchanged(file, snapshot, track.Path); err != nil {
			message = err.Error()
			return
		}
		if _, err := VerifyPathMatchesSnapshot(root, track.Path, snapshot, rootIdentity); err != nil {
			message = err.Error()
			return
		}
		metadata, err := probeOpenFile(file)
		if err != nil {
			message = err.Error()
			return
		}
		if _, err := VerifyOpenFileUnchanged(file, snapshot, track.Path); err != nil {
			message = err.Error()
			return
		}
		afterSnapshot, err := VerifyPathMatchesSnapshot(root, track.Path, snapshot, rootIdentity)
		if err != nil {
			message = err.Error()
			return
		}
		if SnapshotIdentity(afterSnapshot) != SnapshotIdentity(snapshot) {
			message = "The file changed while it was being scanned; it will be retried next scan."
			return
		}
		duration := metadata.Duration
		if duration <= 0 {
			duration = fpcalcDuration
		}
		if err := db.MarkTrackProcessed(
			track.ID, fingerprint, track.Filename, duration,
			metadata.Bitrate, metadata.SampleRate, metadata.Codec,
			metadata.Title, metadata.Artist, metadata.Album,
		); err != nil {
			message = err.Error()
			return
		}
		success = true
	}()
	if success {
		return ""
	}
	if message == "" {
		message = "Unexpected processing error."
	}
	if err := db.MarkTrackFailed(track.ID, message); err != nil {
		log.Printf("Could not record processing error for %s: %v", track.Path, err)
		return fmt.Sprintf("%s (could not record error: %s)", message, err.Error())
	}
	return message
}

// AnalyzeDatabase analyzes all processed tracks using persisted false-positive pairs.
func AnalyzeDatabase(db AnalysisStore) (AnalysisResult, error) {
	tracks, err := db.ProcessedTracks()
	if err != nil {
		return AnalysisResult{}, err
	}
	rawExcluded, err := db.FalsePositivePairs()
	if err != nil {
		return AnalysisResult{}, err
	}
	excluded := make(map[[2]int64]struct{}, len(rawExcluded))
	for pair := range rawExcluded {
		excluded[pair] = struct{}{}
	}
	return AnalyzeTracks(tracks, excluded), nil
}

type scanResult struct {
	track Track
	err   string
}

// RunScan discovers files, synchronizes tracks, fingerprints and probes them
// with up to MaxWorkers workers, then analyzes duplicates.
func RunScan(db ScanStore, root string, progress func(ScanProgress), rootIdentity *RootIdentity) (ScanOutcome, error) {
	identity, err := VerifyLibraryRoot(root, rootIdentity)
	if err != nil {
		return ScanOutcome{}, err
	}
	emit := func(p ScanProgress) {
		if progress != nil {
			p.UpdatedAt = time.Now()
			progress(p)
		}
	}
	emit(ScanProgress{Phase: ScanPhaseDiscovering})
	files, discoveryErrors, err := DiscoverAudioFiles(root, &identity)
	if err != nil {
		return ScanOutcome{}, err
	}
	if _, err := VerifyLibraryRoot(root, &identity); err != nil {
		return ScanOutcome{}, err
	}
	// If any folder or entry could not be read, the walk is incomplete. Do not
	// prune tracks (or their false-positive pairs) that may live under the
	// unreadable folder; keep the discovery warnings instead.
	var syncResult SyncResult
	if aware, ok := db.(interface {
		SyncDiscoveredWithPrune([]DiscoveredFile, bool) (SyncResult, error)
	}); ok {
		syncResult, err = aware.SyncDiscoveredWithPrune(files, len(discoveryErrors) == 0)
	} else {
		syncResult, err = db.SyncDiscovered(files)
	}
	if err != nil {
		return ScanOutcome{}, err
	}
	pending, err := db.PendingTracks()
	if err != nil {
		return ScanOutcome{}, err
	}
	total := len(pending)
	emit(ScanProgress{Phase: ScanPhaseFingerprinting, Completed: 0, Total: total})
	failed := 0
	if total > 0 {
		workers := MaxWorkers
		if workers > total {
			workers = total
		}
		jobs := make(chan Track, total)
		results := make(chan scanResult, total)
		for _, track := range pending {
			jobs <- track
		}
		close(jobs)
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for track := range jobs {
					var message string
					func() {
						defer func() {
							if recovered := recover(); recovered != nil {
								message = fmt.Sprintf("Unexpected processing error: %v", recovered)
								_ = db.MarkTrackFailed(track.ID, message)
							}
						}()
						message = ProcessTrack(db, root, track, &identity)
					}()
					results <- scanResult{track: track, err: message}
				}
			}()
		}
		go func() {
			wg.Wait()
			close(results)
		}()
		completed := 0
		for res := range results {
			completed++
			if res.err != "" {
				failed++
			}
			emit(ScanProgress{
				Phase:       ScanPhaseFingerprinting,
				Completed:   completed,
				Total:       total,
				CurrentFile: res.track.Filename,
			})
		}
	}
	emit(ScanProgress{Phase: ScanPhaseAnalyzing, Completed: total, Total: total})
	if _, err := VerifyLibraryRoot(root, &identity); err != nil {
		return ScanOutcome{}, err
	}
	analysis, err := analyzeDatabase(db)
	if err != nil {
		return ScanOutcome{}, err
	}
	return ScanOutcome{
		Discovered:      len(files),
		Added:           syncResult.Added,
		Changed:         syncResult.Changed,
		Pruned:          syncResult.Pruned,
		Processed:       total - failed,
		Failed:          failed,
		Groups:          len(analysis.Groups),
		DiscoveryErrors: discoveryErrors,
		Analysis:        analysis,
	}, nil
}
