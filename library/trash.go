package library

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	manifestName          = "manifest.json"
	manifestVersion       = 2
	trashStatePending     = "pending_quarantine"
	trashStateQuarantined = "quarantined"
	trashStatePendingRest = "pending_restore"
	trashStateRestored    = "restored"
)

// Hooks used only by tests to inject filesystem/manifest failures.
var (
	movePathHook      func(sourcePath, destinationPath string) error
	writeManifestHook func(batchFD int, manifest map[string]any) error
)

// NewBatchName returns a timestamped batch folder name with a random suffix.
func NewBatchName(now time.Time) string {
	suffix := make([]byte, 4)
	_, _ = rand.Read(suffix)
	return now.UTC().Format("20060102T150405Z") + "-" + hex.EncodeToString(suffix)
}

func randomHex(nBytes int) string {
	buffer := make([]byte, nBytes)
	_, _ = rand.Read(buffer)
	return hex.EncodeToString(buffer)
}

// ValidateBatchID checks a batch identifier is a safe folder name.
func ValidateBatchID(batchID string) error {
	if batchID == "" || strings.Contains(batchID, "..") || strings.Contains(batchID, "/") || strings.Contains(batchID, "\\") {
		return pathSafetyError(fmt.Sprintf("Invalid batch id: %s", batchID))
	}
	for i, r := range batchID {
		valid := (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		if i > 0 {
			valid = valid || r == '.' || r == '_' || r == '-'
		}
		if !valid {
			return pathSafetyError(fmt.Sprintf("Invalid batch id: %s", batchID))
		}
	}
	return nil
}

// TrashRootFor returns the quarantine root under the resolved library root.
func TrashRootFor(root string) string {
	return filepath.Join(root, ".wavetwin", "trash")
}

func fsyncFD(fd int) {
	if fd >= 0 {
		_ = unix.Fsync(fd)
	}
}

func writeManifestAt(batchFD int, manifest map[string]any) error {
	if writeManifestHook != nil {
		return writeManifestHook(batchFD, manifest)
	}
	return writeManifestImpl(batchFD, manifest)
}

func writeManifestImpl(batchFD int, manifest map[string]any) error {
	payload, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	tempName := ".manifest." + randomHex(6) + ".tmp"
	fd, err := unix.Openat(batchFD, tempName, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(fd), tempName)
	writeErr := error(nil)
	if _, err := file.Write(payload); err != nil {
		writeErr = err
	} else if err := file.Sync(); err != nil {
		writeErr = err
	}
	closeErr := file.Close()
	if writeErr == nil {
		writeErr = closeErr
	}
	if writeErr != nil {
		_ = unix.Unlinkat(batchFD, tempName, 0)
		return writeErr
	}
	if err := unix.Renameat(batchFD, tempName, batchFD, manifestName); err != nil {
		_ = unix.Unlinkat(batchFD, tempName, 0)
		return err
	}
	fsyncFD(batchFD)
	return nil
}

func readManifestAt(batchFD int) map[string]any {
	fd, err := unix.Openat(batchFD, manifestName, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil
	}
	file := os.NewFile(uintptr(fd), manifestName)
	raw, readErr := io.ReadAll(file)
	file.Close()
	if readErr != nil {
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var payload any
	if err := decoder.Decode(&payload); err != nil {
		return nil
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil
	}
	result, ok := payload.(map[string]any)
	if !ok {
		return nil
	}
	return result
}

func entryManifestDict(entry TrashEntry) map[string]any {
	fp := make([]any, len(entry.Fingerprint))
	for i, value := range entry.Fingerprint {
		fp[i] = value
	}
	return map[string]any{
		"track_id":       entry.OriginalTrackID,
		"original_path":  entry.OriginalPath,
		"relative_path":  entry.RelativePath,
		"filename":       entry.Filename,
		"size":           entry.Size,
		"mtime":          entry.Mtime,
		"duration":       entry.Duration,
		"fingerprint":    fp,
		"bitrate":        entry.Bitrate,
		"sample_rate":    entry.SampleRate,
		"codec":          entry.Codec,
		"title":          entry.Title,
		"artist":         entry.Artist,
		"album":          entry.Album,
		"metadata_fresh": entry.MetadataFresh,
	}
}

// BuildManifest builds the JSON-serializable manifest stored in every batch folder.
func BuildManifest(batchID, createdAt, libraryRoot string, keepers []map[string]any, entries []TrashEntry) map[string]any {
	dicts := make([]any, len(entries))
	for i, entry := range entries {
		dicts[i] = entryManifestDict(entry)
	}
	keeperList := make([]any, len(keepers))
	for i, keeper := range keepers {
		keeperList[i] = keeper
	}
	return map[string]any{
		"version":      manifestVersion,
		"state":        trashStatePending,
		"batch_id":     batchID,
		"created_at":   createdAt,
		"library_root": libraryRoot,
		"keepers":      keeperList,
		"entries":      dicts,
	}
}

func cloneManifest(manifest map[string]any) map[string]any {
	copyMap := make(map[string]any, len(manifest))
	for k, v := range manifest {
		copyMap[k] = v
	}
	return copyMap
}

// MovePath moves one path with an atomic no-replace rename using pathname
// parents. Used by callers outside quarantine/restore contexts and tests.
func MovePath(source string, destination string) error {
	sourceParent, err := openDirPath(filepath.Dir(source))
	if err != nil {
		return err
	}
	defer closeFD(sourceParent)
	destParent, err := openDirPath(filepath.Dir(destination))
	if err != nil {
		return err
	}
	defer closeFD(destParent)
	return renameNoReplaceAt(sourceParent, filepath.Base(source), destParent, filepath.Base(destination))
}

func openDirPath(path string) (int, error) {
	fd, err := unix.Open(path, dirOpenFlags, 0)
	if err != nil {
		return -1, err
	}
	return fd, nil
}

type moveContext struct {
	sourceDirFD    int
	sourceName     string
	sourcePath     string
	destDirFD      int
	destName       string
	destPath       string
	expectedSource *FileIdentity
}

func verifyParentMatchesDir(dirFD int, parentPath string, label string, childPath string) error {
	var pathStat unix.Stat_t
	if err := unix.Lstat(parentPath, &pathStat); err != nil {
		return fileChangedError(fmt.Sprintf("Could not re-verify the %s folder for %s: %s", label, childPath, err.Error()))
	}
	pathInfo := statInfoFromUnix(&pathStat)
	if pathInfo.IsSymlink() || !pathInfo.IsDir() {
		return fileChangedError(fmt.Sprintf("The %s folder changed before moving %s", label, childPath))
	}
	var dirStat unix.Stat_t
	if err := unix.Fstat(dirFD, &dirStat); err != nil {
		return fileChangedError(fmt.Sprintf("Could not re-verify the %s folder for %s: %s", label, childPath, err.Error()))
	}
	dirInfo := statInfoFromUnix(&dirStat)
	if pathInfo.Dev != dirInfo.Dev || pathInfo.Ino != dirInfo.Ino {
		return fileChangedError(fmt.Sprintf("The %s folder changed before moving %s", label, childPath))
	}
	return nil
}

func performMove(ctx *moveContext) error {
	if err := verifyParentMatchesDir(ctx.sourceDirFD, filepath.Dir(ctx.sourcePath), "source", ctx.sourcePath); err != nil {
		return err
	}
	if err := verifyParentMatchesDir(ctx.destDirFD, filepath.Dir(ctx.destPath), "destination", ctx.destPath); err != nil {
		return err
	}
	if ctx.expectedSource != nil {
		info, err := StatChild(ctx.sourceDirFD, ctx.sourceName)
		if err != nil {
			return err
		}
		if info == nil {
			return fileChangedError(fmt.Sprintf("Source file disappeared before moving: %s", ctx.sourcePath))
		}
		if info.IsSymlink() || !info.IsRegular() {
			return fileChangedError(fmt.Sprintf("Source file is no longer a regular file: %s", ctx.sourcePath))
		}
		actual := FileIdentity{Dev: info.Dev, Ino: info.Ino, Size: info.Size, MtimeNs: info.MtimeNs}
		if actual != *ctx.expectedSource {
			return fileChangedError(fmt.Sprintf("Source file changed before moving: %s", ctx.sourcePath))
		}
	}
	if movePathHook != nil {
		if err := movePathHook(ctx.sourcePath, ctx.destPath); err != nil {
			return err
		}
	}
	return renameNoReplaceAt(ctx.sourceDirFD, ctx.sourceName, ctx.destDirFD, ctx.destName)
}

func removeCreatedDirs(baseFD int, created [][]string) {
	for i := len(created) - 1; i >= 0; i-- {
		relative := created[i]
		if len(relative) == 0 {
			continue
		}
		parentFD, err := OpenSubdirFD(baseFD, relative[:len(relative)-1], false, nil, nil)
		if err != nil {
			continue
		}
		_ = unix.Unlinkat(parentFD, relative[len(relative)-1], unix.AT_REMOVEDIR)
		closeFD(parentFD)
	}
}

func removeEmptySubdirsFD(dirFD int) {
	names, err := listDirNames(dirFD)
	if err != nil {
		return
	}
	for _, name := range names {
		info, err := StatChild(dirFD, name)
		if err != nil || info == nil || info.IsSymlink() || !info.IsDir() {
			continue
		}
		childFD, err := OpenChildDirFD(dirFD, name, false)
		if err != nil {
			continue
		}
		removeEmptySubdirsFD(childFD)
		closeFD(childFD)
		_ = unix.Unlinkat(dirFD, name, unix.AT_REMOVEDIR)
	}
}

func openOrCreateTrashDirs(rootFD int) (int, error) {
	dotFD, err := OpenSubdirFD(rootFD, []string{".wavetwin"}, true, nil, nil)
	if err != nil {
		return -1, err
	}
	defer closeFD(dotFD)
	return OpenSubdirFD(dotFD, []string{"trash"}, true, nil, nil)
}

func cleanupEmptyTrashParents(rootFD int) {
	dotFD, err := OpenSubdirFD(rootFD, []string{".wavetwin"}, false, nil, nil)
	if err == nil {
		_ = unix.Unlinkat(dotFD, "trash", unix.AT_REMOVEDIR)
		closeFD(dotFD)
	}
	_ = unix.Unlinkat(rootFD, ".wavetwin", unix.AT_REMOVEDIR)
}

type movedQuarantine struct {
	entry    TrashEntry
	parts    []string
	identity FileIdentity
}

type quarantineState struct {
	identity        RootIdentity
	root            string
	rootFD          int
	trashFD         int
	batchFD         int
	batchID         string
	batchDir        string
	createdDirs     [][]string
	moved           []movedQuarantine
	committed       bool
	passthroughErr  bool
	pendingManifest map[string]any
}

func (st *quarantineState) rollback() []string {
	errorsList := []string{}
	batchDir := st.batchDir
	if st.batchFD >= 0 {
		for i := len(st.moved) - 1; i >= 0; i-- {
			item := st.moved[i]
			destPath := filepath.Join(append([]string{batchDir}, item.parts...)...)
			destParentFD, destName, err := OpenParentAndNameFD(st.batchFD, item.parts, false, nil)
			if err != nil {
				continue
			}
			destInfo, statErr := StatChild(destParentFD, destName)
			if statErr != nil {
				closeFD(destParentFD)
				continue
			}
			if destInfo == nil {
				closeFD(destParentFD)
				continue
			}
			if destInfo.IsSymlink() || !destInfo.IsRegular() {
				errorsList = append(errorsList, fmt.Sprintf("Unexpected file in quarantine path: %s", destPath))
				closeFD(destParentFD)
				continue
			}
			destIdentity := FileIdentity{Dev: destInfo.Dev, Ino: destInfo.Ino, Size: destInfo.Size, MtimeNs: destInfo.MtimeNs}
			if destIdentity != item.identity {
				errorsList = append(errorsList, fmt.Sprintf("Unexpected file in quarantine path: %s", destPath))
				closeFD(destParentFD)
				continue
			}
			sourceParentFD, sourceName, srcErr := OpenParentAndNameFD(st.rootFD, item.parts, false, nil)
			if srcErr != nil {
				errorsList = append(errorsList, fmt.Sprintf("Could not move %s back to %s: %s", destPath, item.entry.OriginalPath, srcErr.Error()))
				closeFD(destParentFD)
				continue
			}
			existing, _ := StatChild(sourceParentFD, sourceName)
			if existing != nil {
				errorsList = append(errorsList, fmt.Sprintf("Could not move %s back to %s: destination exists", destPath, item.entry.OriginalPath))
				closeFD(sourceParentFD)
				closeFD(destParentFD)
				continue
			}
			expected := item.identity
			ctx := &moveContext{
				sourceDirFD:    destParentFD,
				sourceName:     destName,
				sourcePath:     destPath,
				destDirFD:      sourceParentFD,
				destName:       sourceName,
				destPath:       item.entry.OriginalPath,
				expectedSource: &expected,
			}
			if err := performMove(ctx); err != nil {
				errorsList = append(errorsList, fmt.Sprintf("Could not move %s back to %s: %s", destPath, item.entry.OriginalPath, err.Error()))
			}
			closeFD(sourceParentFD)
			closeFD(destParentFD)
		}
		if len(errorsList) == 0 {
			_ = unix.Unlinkat(st.batchFD, manifestName, 0)
			removeCreatedDirs(st.batchFD, st.createdDirs)
			removeEmptySubdirsFD(st.batchFD)
			closeFD(st.batchFD)
			st.batchFD = -1
		}
	}
	if len(errorsList) == 0 {
		if st.batchFD >= 0 {
			closeFD(st.batchFD)
			st.batchFD = -1
		}
		if st.trashFD >= 0 {
			_ = unix.Unlinkat(st.trashFD, st.batchID, unix.AT_REMOVEDIR)
			closeFD(st.trashFD)
			st.trashFD = -1
			cleanupEmptyTrashParents(st.rootFD)
		}
	} else {
		if st.batchFD >= 0 {
			closeFD(st.batchFD)
			st.batchFD = -1
		}
		if st.trashFD >= 0 {
			closeFD(st.trashFD)
			st.trashFD = -1
		}
	}
	return errorsList
}

func (st *quarantineState) closeFDs() {
	if st.batchFD >= 0 {
		closeFD(st.batchFD)
		st.batchFD = -1
	}
	if st.trashFD >= 0 {
		closeFD(st.trashFD)
		st.trashFD = -1
	}
}

// QuarantineOptions controls pre-move identity checks and commit verification.
type QuarantineOptions struct {
	ExpectedRoot  *RootIdentity
	ExpectedFiles map[string]FileIdentity
	VerifyCommit  func() (bool, error)
}

// QuarantineBatch moves entries into a fresh quarantine batch and commits the
// database change. Any failure or panic before a persisted commit rolls back
// moved files without overwriting anything; a persisted commit is never rolled
// back and leaves the batch folder in place for reconciliation.
func QuarantineBatch(root, batchID string, entries []TrashEntry, manifest map[string]any, commit func() error, opts QuarantineOptions) (batchPath string, retErr error) {
	if err := ValidateBatchID(batchID); err != nil {
		return "", err
	}
	if len(entries) == 0 {
		return "", trashError("There are no files to move to quarantine.")
	}
	for _, entry := range entries {
		if entry.BatchID != batchID {
			return "", trashError("Quarantine entries do not belong to this batch.")
		}
	}
	expectedMap := map[string]FileIdentity{}
	for k, v := range opts.ExpectedFiles {
		expectedMap[k] = v
	}
	rootHandle, err := OpenVerifiedRoot(root, opts.ExpectedRoot)
	if err != nil {
		return "", err
	}
	rootHandleClosed := false
	defer func() {
		if !rootHandleClosed {
			rootHandle.Close()
		}
	}()
	st := &quarantineState{
		identity: rootHandle.Identity,
		root:     root,
		rootFD:   rootHandle.FD,
		trashFD:  -1,
		batchFD:  -1,
		batchID:  batchID,
		batchDir: filepath.Join(TrashRootFor(root), batchID),
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			if !st.committed {
				rollbackErrors := st.rollback()
				if len(rollbackErrors) > 0 {
					log.Printf("Quarantine interrupted for %s with rollback errors: %s", batchID, strings.Join(rollbackErrors, "; "))
				}
			} else {
				st.closeFDs()
			}
			panic(recovered)
		}
	}()
	innerErr := quarantineInner(st, entries, manifest, commit, expectedMap, opts)
	if innerErr != nil {
		if st.committed {
			st.closeFDs()
			return "", innerErr
		}
		rollbackErrors := st.rollback()
		return "", st.wrapFailure(innerErr, rollbackErrors)
	}
	// On success the fds are already closed by rollback? No: success closes
	// them explicitly inside inner. Ensure closed here as safety.
	st.closeFDs()
	rootHandle.Close()
	rootHandleClosed = true
	return st.batchDir, nil
}

func (st *quarantineState) wrapFailure(err error, rollbackErrors []string) error {
	if st.passthroughErr {
		return err
	}
	code := CodeOf(err)
	var base *Error
	if code == CodeTrash {
		var existing *Error
		if errors.As(err, &existing) {
			base = existing
		}
	}
	if base == nil {
		base = trashError("Quarantine failed: " + err.Error())
		base.Err = err
	}
	if len(rollbackErrors) > 0 {
		msg := base.Message
		if !strings.Contains(msg, "Some files could not be moved back") {
			msg += " Some files could not be moved back: " + strings.Join(rollbackErrors, "; ")
		}
		return &Error{Code: CodeTrash, Message: msg, RollbackErrors: append([]string(nil), rollbackErrors...), Err: err}
	}
	return base
}

func quarantineInner(st *quarantineState, entries []TrashEntry, manifest map[string]any, commit func() error, expectedMap map[string]FileIdentity, opts QuarantineOptions) error {
	seenRelative := map[string]struct{}{}
	type preparedEntry struct {
		entry TrashEntry
		parts []string
	}
	prepared := make([]preparedEntry, 0, len(entries))
	for _, entry := range entries {
		relativeFromSource, err := RelativePathFor(st.root, entry.OriginalPath)
		if err != nil {
			return trashError(fmt.Sprintf("Cannot move %s: %s", entry.OriginalPath, err.Error()))
		}
		parts, err := ValidateRelativePath(entry.RelativePath)
		if err != nil {
			return trashError(fmt.Sprintf("Cannot move %s: %s", entry.OriginalPath, err.Error()))
		}
		if relativeFromSource != entry.RelativePath {
			return trashError(fmt.Sprintf("Cannot move %s: Relative path does not match the original path: %s", entry.OriginalPath, entry.OriginalPath))
		}
		if _, dup := seenRelative[entry.RelativePath]; dup {
			return trashError(fmt.Sprintf("Duplicate entry in removal batch: %s", entry.RelativePath))
		}
		seenRelative[entry.RelativePath] = struct{}{}
		snapshot, err := InspectBeneathRootFD(st.rootFD, parts, entry.OriginalPath)
		if err != nil {
			return trashError(fmt.Sprintf("Cannot move %s: %s", entry.OriginalPath, err.Error()))
		}
		if snapshot.Size != entry.Size || snapshot.Mtime != entry.Mtime {
			return trashError(fmt.Sprintf("Cannot move %s: the file changed after review.", entry.OriginalPath))
		}
		if expectedIdentity, ok := expectedMap[entry.RelativePath]; ok && SnapshotIdentity(snapshot) != expectedIdentity {
			return trashError(fmt.Sprintf("Cannot move %s: the file changed after review.", entry.OriginalPath))
		}
		prepared = append(prepared, preparedEntry{entry: entry, parts: parts})
	}
	trashFD, err := openOrCreateTrashDirs(st.rootFD)
	if err != nil {
		return trashError("Could not prepare quarantine folder: " + err.Error())
	}
	st.trashFD = trashFD
	batchFD, err := CreateChildDirFD(trashFD, st.batchID)
	if err != nil {
		if errors.Is(err, ErrPathExists) {
			return trashError("The quarantine batch folder already exists.")
		}
		return trashError("Could not prepare quarantine folder: " + err.Error())
	}
	st.batchFD = batchFD
	fsyncFD(trashFD)
	pending := cloneManifest(manifest)
	pending["version"] = manifestVersion
	pending["state"] = trashStatePending
	pending["batch_id"] = st.batchID
	pending["library_root"] = st.root
	st.pendingManifest = pending
	if err := writeManifestAt(st.batchFD, pending); err != nil {
		return trashError("Could not write quarantine manifest: " + err.Error())
	}
	for _, item := range prepared {
		entry := item.entry
		parts := item.parts
		if _, err := VerifyLibraryRoot(st.root, &st.identity); err != nil {
			return err
		}
		if err := quarantineMoveOne(st, entry, parts, expectedMap); err != nil {
			return err
		}
	}
	fsyncFD(st.batchFD)
	// Commit step with commit-then-raise handling.
	var commitErr error
	var commitPanic any
	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				commitPanic = recovered
			}
		}()
		commitErr = commit()
	}()
	if commitPanic != nil || commitErr != nil {
		persisted, known := verifyCommitOutcome(opts.VerifyCommit)
		if commitPanic != nil {
			if !known || persisted {
				st.committed = true
				if known && persisted {
					st.repairManifest(trashStateQuarantined)
					log.Printf("Quarantine commit for %s raised after the database commit; keeping the committed batch.", st.batchID)
					return nil
				}
				// The commit outcome is unknown: leave files in place for reconciliation.
				panic(commitPanic)
			}
			// Not persisted: panic after rollback.
			panic(commitPanic)
		}
		if !known {
			st.committed = true
			st.passthroughErr = true
			return commitErr
		}
		if persisted {
			st.committed = true
			st.repairManifest(trashStateQuarantined)
			log.Printf("Quarantine commit for %s returned an error after the database commit; keeping the committed batch: %v", st.batchID, commitErr)
			return nil
		}
		return &Error{Code: CodeTrash, Message: "Could not record the removal in the library database; all files were moved back.", Err: commitErr}
	}
	st.committed = true
	final := cloneManifest(pending)
	final["state"] = trashStateQuarantined
	if err := writeManifestAt(st.batchFD, final); err != nil {
		log.Printf("Could not finalize quarantine manifest for %s; startup reconciliation will finalize it: %v", st.batchID, err)
	}
	st.closeFDs()
	return nil
}

func (st *quarantineState) repairManifest(state string) {
	repaired := cloneManifest(st.pendingManifest)
	repaired["state"] = state
	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				log.Printf("Could not finalize committed quarantine manifest for %s; startup reconciliation will finalize it: %v", st.batchID, recovered)
			}
		}()
		if err := writeManifestAt(st.batchFD, repaired); err != nil {
			log.Printf("Could not finalize committed quarantine manifest for %s; startup reconciliation will finalize it: %v", st.batchID, err)
		}
	}()
}

func quarantineMoveOne(st *quarantineState, entry TrashEntry, parts []string, expectedMap map[string]FileIdentity) error {
	sourceParentFD, sourceName, err := OpenParentAndNameFD(st.rootFD, parts, false, nil)
	if err != nil {
		return trashError(fmt.Sprintf("Cannot move %s: %s", entry.OriginalPath, err.Error()))
	}
	defer closeFD(sourceParentFD)
	sourceInfo, err := StatChild(sourceParentFD, sourceName)
	if err != nil {
		return trashError(fmt.Sprintf("Cannot move %s: %s", entry.OriginalPath, err.Error()))
	}
	if sourceInfo == nil {
		return trashError(fmt.Sprintf("Cannot move %s: file is missing.", entry.OriginalPath))
	}
	snapshot, err := SnapshotFromStat(entry.OriginalPath, sourceInfo)
	if err != nil {
		return trashError(fmt.Sprintf("Cannot move %s: %s", entry.OriginalPath, err.Error()))
	}
	if snapshot.Size != entry.Size || snapshot.Mtime != entry.Mtime {
		return trashError(fmt.Sprintf("Cannot move %s: the file changed after review.", entry.OriginalPath))
	}
	if expectedIdentity, ok := expectedMap[entry.RelativePath]; ok && SnapshotIdentity(snapshot) != expectedIdentity {
		return trashError(fmt.Sprintf("Cannot move %s: the file changed after review.", entry.OriginalPath))
	}
	destParentFD, destName, err := OpenParentAndNameFD(st.batchFD, parts, true, &st.createdDirs)
	if err != nil {
		return trashError(fmt.Sprintf("Could not prepare quarantine target for %s: %s", entry.OriginalPath, err.Error()))
	}
	defer closeFD(destParentFD)
	existing, err := StatChild(destParentFD, destName)
	if err != nil {
		return err
	}
	if existing != nil {
		return trashError(fmt.Sprintf("Quarantine target already exists: %s", filepath.Join(append([]string{st.batchDir}, parts...)...)))
	}
	identity := SnapshotIdentity(snapshot)
	st.moved = append(st.moved, movedQuarantine{entry: entry, parts: parts, identity: identity})
	destPath := filepath.Join(append([]string{st.batchDir}, parts...)...)
	ctx := &moveContext{
		sourceDirFD:    sourceParentFD,
		sourceName:     sourceName,
		sourcePath:     entry.OriginalPath,
		destDirFD:      destParentFD,
		destName:       destName,
		destPath:       destPath,
		expectedSource: &identity,
	}
	return performMove(ctx)
}

func verifyCommitOutcome(verify func() (bool, error)) (persisted bool, known bool) {
	if verify == nil {
		return false, true
	}
	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				log.Printf("Could not verify whether a database commit persisted; leaving files in place for startup reconciliation: %v", recovered)
				known = false
			}
		}()
		value, err := verify()
		if err != nil {
			log.Printf("Could not verify whether a database commit persisted; leaving files in place for startup reconciliation: %v", err)
			known = false
			return
		}
		persisted = value
		known = true
	}()
	return persisted, known
}

type preflightEntry struct {
	entry    TrashEntry
	parts    []string
	identity FileIdentity
}

type restoreState struct {
	root           string
	identity       RootIdentity
	rootFD         int
	trashFD        int
	batchFD        int
	batchID        string
	batchDir       string
	createdDirs    [][]string
	moved          []movedQuarantine
	committed      bool
	rollbackArmed  bool
	manifest       map[string]any
	passthroughErr bool
}

func (st *restoreState) rollback() []string {
	errorsList := []string{}
	if st.batchFD >= 0 {
		for i := len(st.moved) - 1; i >= 0; i-- {
			item := st.moved[i]
			sourceParentFD, sourceName, err := OpenParentAndNameFD(st.rootFD, item.parts, false, nil)
			if err != nil {
				continue
			}
			sourceInfo, statErr := StatChild(sourceParentFD, sourceName)
			if statErr != nil || sourceInfo == nil || sourceInfo.IsSymlink() || !sourceInfo.IsRegular() {
				closeFD(sourceParentFD)
				continue
			}
			sourceIdentity := FileIdentity{Dev: sourceInfo.Dev, Ino: sourceInfo.Ino, Size: sourceInfo.Size, MtimeNs: sourceInfo.MtimeNs}
			if sourceIdentity != item.identity {
				closeFD(sourceParentFD)
				continue
			}
			destParentFD, destName, err := OpenParentAndNameFD(st.batchFD, item.parts, true, nil)
			if err != nil {
				errorsList = append(errorsList, fmt.Sprintf("Could not move %s back to quarantine: %s", item.entry.OriginalPath, err.Error()))
				closeFD(sourceParentFD)
				continue
			}
			existing, _ := StatChild(destParentFD, destName)
			if existing != nil {
				errorsList = append(errorsList, fmt.Sprintf("Could not move %s back to quarantine: destination exists in %s", item.entry.OriginalPath, st.batchDir))
				closeFD(sourceParentFD)
				closeFD(destParentFD)
				continue
			}
			expected := item.identity
			ctx := &moveContext{
				sourceDirFD:    sourceParentFD,
				sourceName:     sourceName,
				sourcePath:     item.entry.OriginalPath,
				destDirFD:      destParentFD,
				destName:       destName,
				destPath:       filepath.Join(append([]string{st.batchDir}, item.parts...)...),
				expectedSource: &expected,
			}
			if err := performMove(ctx); err != nil {
				errorsList = append(errorsList, fmt.Sprintf("Could not move %s back to quarantine: %s", item.entry.OriginalPath, err.Error()))
			}
			closeFD(sourceParentFD)
			closeFD(destParentFD)
		}
		if len(errorsList) == 0 {
			removeCreatedDirs(st.rootFD, st.createdDirs)
			_ = unix.Unlinkat(st.batchFD, manifestName, 0)
			if st.manifest != nil {
				quarantined := cloneManifest(st.manifest)
				quarantined["state"] = trashStateQuarantined
				func() {
					defer func() { _ = recover() }()
					if err := writeManifestAt(st.batchFD, quarantined); err != nil {
						log.Printf("Could not restore quarantined manifest state for %s: %v", st.batchID, err)
					}
				}()
			}
		}
	}
	st.closeFDs()
	return errorsList
}

func (st *restoreState) closeFDs() {
	if st.batchFD >= 0 {
		closeFD(st.batchFD)
		st.batchFD = -1
	}
	if st.trashFD >= 0 {
		closeFD(st.trashFD)
		st.trashFD = -1
	}
}

// RestoreBatchFiles restores every entry of a batch or none of them without
// overwriting. It writes a durable pending_restore journal before moving.
func RestoreBatchFiles(root string, batch TrashBatch, commit func() error, extraConflicts []string, expectedRoot *RootIdentity, verifyCommit func() (bool, error)) error {
	return restoreBatchFiles(root, batch, commit, extraConflicts, nil, expectedRoot, verifyCommit)
}

func restoreBatchFiles(root string, batch TrashBatch, commit func() error, extraConflicts []string, extraExistingPaths []string, expectedRoot *RootIdentity, verifyCommit func() (bool, error)) error {
	if err := ValidateBatchID(batch.BatchID); err != nil {
		return err
	}
	if batch.LibraryRoot != root {
		return restoreConflictError(
			"This quarantine batch belongs to a different library location.",
			[]string{fmt.Sprintf("Batch root: %s; current root: %s", batch.LibraryRoot, root)},
		)
	}
	if batch.State != trashStateQuarantined {
		return restoreConflictError("This quarantine batch has already been restored.", []string{})
	}
	if len(batch.Entries) == 0 {
		return restoreError("This quarantine batch has no recorded entries.")
	}
	rootHandle, err := OpenVerifiedRoot(root, expectedRoot)
	if err != nil {
		return err
	}
	defer rootHandle.Close()
	st := &restoreState{
		root:     root,
		identity: rootHandle.Identity,
		rootFD:   rootHandle.FD,
		trashFD:  -1,
		batchFD:  -1,
		batchID:  batch.BatchID,
		batchDir: filepath.Join(TrashRootFor(root), batch.BatchID),
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			if st.rollbackArmed && !st.committed {
				rollbackErrors := st.rollback()
				if len(rollbackErrors) > 0 {
					log.Printf("Restore interrupted for %s with rollback errors: %s", batch.BatchID, strings.Join(rollbackErrors, "; "))
				}
			} else {
				st.closeFDs()
			}
			panic(recovered)
		}
	}()
	innerErr := restoreInner(st, batch, commit, extraConflicts, extraExistingPaths, verifyCommit)
	if innerErr != nil {
		if st.committed {
			st.closeFDs()
			return innerErr
		}
		if st.rollbackArmed {
			rollbackErrors := st.rollback()
			return st.wrapFailure(innerErr, rollbackErrors)
		}
		st.closeFDs()
		return innerErr
	}
	st.closeFDs()
	return nil
}

func (st *restoreState) wrapFailure(err error, rollbackErrors []string) error {
	if st.passthroughErr {
		return err
	}
	code := CodeOf(err)
	suffix := ""
	if len(rollbackErrors) > 0 {
		suffix = " Some files could not be returned to quarantine: " + strings.Join(rollbackErrors, "; ")
	}
	if code == CodeRestoreConflict {
		if len(rollbackErrors) == 0 {
			return err
		}
		return &Error{Code: CodeRestore, Message: err.Error() + suffix, RollbackErrors: append([]string(nil), rollbackErrors...), Err: err}
	}
	if code == CodeRestore {
		if len(rollbackErrors) == 0 {
			return err
		}
		return &Error{Code: CodeRestore, Message: err.Error() + suffix, RollbackErrors: append([]string(nil), rollbackErrors...), Err: err}
	}
	msg := "Restore failed: " + err.Error()
	if len(rollbackErrors) > 0 {
		msg = "Restore failed: " + err.Error() + "." + suffix
	}
	return &Error{Code: CodeRestore, Message: msg, RollbackErrors: append([]string(nil), rollbackErrors...), Err: err}
}

type restoreConflictCollector struct {
	details       []string
	existingPaths []string
}

func (c *restoreConflictCollector) addMessage(message string) {
	c.details = append(c.details, message)
}

func (c *restoreConflictCollector) addMessages(messages []string) {
	c.details = append(c.details, messages...)
}

func (c *restoreConflictCollector) addExistingPath(path string) {
	c.details = append(c.details, path)
	c.existingPaths = append(c.existingPaths, path)
}

func (c *restoreConflictCollector) addExistingPaths(paths []string) {
	for _, path := range paths {
		c.addExistingPath(path)
	}
}

func (c *restoreConflictCollector) empty() bool {
	return len(c.details) == 0
}

func (c *restoreConflictCollector) error(message string) *Error {
	return restoreConflictDetailsError(message, c.details, c.existingPaths)
}

func preflightQuarantineFile(batchFD int, batchDir string, parts []string, entry TrashEntry, conflicts *restoreConflictCollector) *FileIdentity {
	if batchFD < 0 {
		return nil
	}
	display := filepath.Join(append([]string{batchDir}, parts...)...)
	parentFD, err := OpenSubdirFD(batchFD, parts[:len(parts)-1], false, nil, nil)
	if err != nil {
		if CodeOf(err) == CodeFileMissing {
			conflicts.addMessage("Quarantined file is missing: " + display)
		} else {
			conflicts.addMessage(fmt.Sprintf("Quarantine path is not a regular folder: %s (%s)", display, err.Error()))
		}
		return nil
	}
	defer closeFD(parentFD)
	info, err := StatChild(parentFD, parts[len(parts)-1])
	if err != nil {
		conflicts.addMessage(fmt.Sprintf("Cannot inspect quarantined file %s: %s", display, err.Error()))
		return nil
	}
	if info == nil {
		conflicts.addMessage("Quarantined file is missing: " + display)
		return nil
	}
	if info.IsSymlink() {
		conflicts.addMessage("Refusing symlink in quarantine: " + display)
		return nil
	}
	if !info.IsRegular() {
		conflicts.addMessage("Quarantined file is not a regular file: " + display)
		return nil
	}
	if info.Size != entry.Size {
		conflicts.addMessage("Quarantined file changed size: " + display)
		return nil
	}
	identity := FileIdentity{Dev: info.Dev, Ino: info.Ino, Size: info.Size, MtimeNs: info.MtimeNs}
	return &identity
}

func preflightRestoreTarget(rootFD int, root string, parts []string, conflicts *restoreConflictCollector) {
	target := filepath.Join(append([]string{root}, parts...)...)
	parentFD, err := OpenSubdirFD(rootFD, parts[:len(parts)-1], false, nil, nil)
	if err != nil {
		if CodeOf(err) == CodeFileMissing {
			return
		}
		conflicts.addMessage(fmt.Sprintf("Target folder is not safe for %s: %s", target, err.Error()))
		return
	}
	defer closeFD(parentFD)
	info, err := StatChild(parentFD, parts[len(parts)-1])
	if err == nil && info != nil {
		conflicts.addExistingPath(target)
	}
}

func restoreInner(st *restoreState, batch TrashBatch, commit func() error, extraConflicts []string, extraExistingPaths []string, verifyCommit func() (bool, error)) error {
	conflicts := &restoreConflictCollector{}
	conflicts.addMessages(extraConflicts)
	conflicts.addExistingPaths(extraExistingPaths)
	trashFD, err := OpenSubdirFD(st.rootFD, []string{".wavetwin", "trash"}, false, nil, nil)
	if err != nil {
		if CodeOf(err) == CodeFileMissing {
			conflicts.addMessage(fmt.Sprintf("Quarantine folder is missing or unsafe: %s", TrashRootFor(st.root)))
		} else {
			conflicts.addMessage(fmt.Sprintf("Quarantine folder is missing or unsafe: %s", err.Error()))
		}
	} else {
		st.trashFD = trashFD
	}
	batchFD := -1
	if st.trashFD >= 0 {
		opened, err := OpenChildDirFD(st.trashFD, batch.BatchID, false)
		if err != nil {
			if CodeOf(err) == CodeFileMissing {
				conflicts.addMessage(fmt.Sprintf("Quarantine batch folder is missing or unsafe: %s", st.batchDir))
			} else {
				conflicts.addMessage(fmt.Sprintf("Quarantine batch folder is missing or unsafe: %s", err.Error()))
			}
		} else {
			batchFD = opened
			st.batchFD = batchFD
		}
	}
	planned := make([]preflightEntry, 0, len(batch.Entries))
	for _, entry := range batch.Entries {
		parts, err := ValidateRelativePath(entry.RelativePath)
		targetOK := false
		if err != nil {
			conflicts.addMessage(err.Error())
			parts = nil
		} else {
			target := filepath.Join(append([]string{st.root}, parts...)...)
			if target != entry.OriginalPath {
				conflicts.addMessage("Recorded path does not match the library root: " + entry.OriginalPath)
			} else {
				targetOK = true
			}
		}
		var trashIdentity *FileIdentity
		if parts != nil {
			trashIdentity = preflightQuarantineFile(batchFD, st.batchDir, parts, entry, conflicts)
			preflightRestoreTarget(st.rootFD, st.root, parts, conflicts)
		}
		if parts != nil && trashIdentity != nil && targetOK {
			planned = append(planned, preflightEntry{entry: entry, parts: parts, identity: *trashIdentity})
		}
	}
	if !conflicts.empty() {
		return conflicts.error("Cannot restore this batch. Nothing was moved.")
	}
	if batchFD < 0 {
		return restoreConflictError("Cannot restore this batch. Nothing was moved.", []string{
			fmt.Sprintf("Quarantine batch folder is missing or unsafe: %s", st.batchDir),
		})
	}
	manifest := readManifestAt(batchFD)
	if manifest == nil {
		dicts := make([]any, len(batch.Entries))
		for i, entry := range batch.Entries {
			dicts[i] = entryManifestDict(entry)
		}
		manifest = map[string]any{
			"version":      manifestVersion,
			"batch_id":     batch.BatchID,
			"created_at":   batch.CreatedAt,
			"library_root": batch.LibraryRoot,
			"keepers":      []any{},
			"entries":      dicts,
		}
	}
	manifest["state"] = trashStatePendingRest
	st.manifest = manifest
	if err := writeManifestAt(batchFD, manifest); err != nil {
		return restoreError("Could not write restore journal: " + err.Error() + ". Nothing was moved.")
	}
	st.rollbackArmed = true
	for _, item := range planned {
		if _, err := VerifyLibraryRoot(st.root, &st.identity); err != nil {
			return err
		}
		if err := restoreMoveOne(st, item); err != nil {
			return err
		}
	}
	var commitErr error
	var commitPanic any
	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				commitPanic = recovered
			}
		}()
		commitErr = commit()
	}()
	if commitPanic != nil || commitErr != nil {
		persisted, known := verifyCommitOutcome(verifyCommit)
		if commitPanic != nil {
			if !known || persisted {
				st.committed = true
				if known && persisted {
					st.repairManifest(trashStateRestored)
					log.Printf("Restore commit for %s raised after the database commit; keeping the committed restore.", st.batchID)
					return nil
				}
				// The commit outcome is unknown: leave files in place for reconciliation.
				panic(commitPanic)
			}
			panic(commitPanic)
		}
		if !known {
			st.committed = true
			st.passthroughErr = true
			return commitErr
		}
		if persisted {
			st.committed = true
			st.repairManifest(trashStateRestored)
			log.Printf("Restore commit for %s returned an error after the database commit; keeping the committed restore: %v", st.batchID, commitErr)
			return nil
		}
		return &Error{Code: CodeRestore, Message: "Could not record the restore in the library database; all files were returned to quarantine.", Err: commitErr}
	}
	st.committed = true
	final := cloneManifest(manifest)
	final["state"] = trashStateRestored
	if err := writeManifestAt(batchFD, final); err != nil {
		log.Printf("Could not finalize restore manifest for %s; startup reconciliation will finalize it: %v", st.batchID, err)
	}
	st.closeFDs()
	return nil
}

func (st *restoreState) repairManifest(state string) {
	repaired := cloneManifest(st.manifest)
	repaired["state"] = state
	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				log.Printf("Could not finalize committed restore manifest for %s; startup reconciliation will finalize it: %v", st.batchID, recovered)
			}
		}()
		if err := writeManifestAt(st.batchFD, repaired); err != nil {
			log.Printf("Could not finalize restore manifest for %s; startup reconciliation will finalize it: %v", st.batchID, err)
		}
	}()
}

func restoreMoveOne(st *restoreState, item preflightEntry) error {
	entry := item.entry
	parts := item.parts
	sourceParentFD, sourceName, err := OpenParentAndNameFD(st.batchFD, parts, false, nil)
	if err != nil {
		if CodeOf(err) == CodePathSafety || CodeOf(err) == CodeFileMissing {
			return restoreError("Restore failed: " + err.Error())
		}
		return err
	}
	defer closeFD(sourceParentFD)
	info, err := StatChild(sourceParentFD, sourceName)
	if err != nil {
		return restoreError("Restore failed: " + err.Error())
	}
	if info == nil {
		return restoreConflictError("Cannot restore this batch. Nothing was moved.", []string{
			"Quarantined file is missing: " + filepath.Join(append([]string{st.batchDir}, parts...)...),
		})
	}
	current := FileIdentity{Dev: info.Dev, Ino: info.Ino, Size: info.Size, MtimeNs: info.MtimeNs}
	if info.IsSymlink() || !info.IsRegular() || current != item.identity {
		return restoreConflictError("Cannot restore this batch. Nothing was moved.", []string{
			"Quarantined file changed before restore: " + filepath.Join(append([]string{st.batchDir}, parts...)...),
		})
	}
	destParentFD, destName, err := OpenParentAndNameFD(st.rootFD, parts, true, &st.createdDirs)
	if err != nil {
		if CodeOf(err) == CodePathSafety || CodeOf(err) == CodeFileMissing {
			return restoreError("Restore failed: " + err.Error())
		}
		return err
	}
	defer closeFD(destParentFD)
	existing, err := StatChild(destParentFD, destName)
	if err != nil {
		return err
	}
	if existing != nil {
		return restoreExistingPathConflictError("Cannot restore this batch. Nothing was moved.", entry.OriginalPath)
	}
	expected := item.identity
	st.moved = append(st.moved, movedQuarantine{entry: entry, parts: parts, identity: expected})
	ctx := &moveContext{
		sourceDirFD:    sourceParentFD,
		sourceName:     sourceName,
		sourcePath:     filepath.Join(append([]string{st.batchDir}, parts...)...),
		destDirFD:      destParentFD,
		destName:       destName,
		destPath:       entry.OriginalPath,
		expectedSource: &expected,
	}
	err = performMove(ctx)
	if err != nil {
		if errors.Is(err, unix.EEXIST) {
			return restoreExistingPathConflictError("Cannot restore this batch. Nothing was moved.", entry.OriginalPath)
		}
		var linkErr *os.LinkError
		if errors.As(err, &linkErr) && errors.Is(linkErr.Err, unix.EEXIST) {
			return restoreExistingPathConflictError("Cannot restore this batch. Nothing was moved.", entry.OriginalPath)
		}
		return restoreError("Restore failed: " + err.Error())
	}
	return nil
}

// ---- Manifest/reconciliation helpers ----

type knownTrack struct {
	id          int64
	size        int64
	mtime       float64
	fingerprint []int64
}

func manifestString(m map[string]any, key string) (string, bool) {
	value, ok := m[key]
	if !ok {
		return "", false
	}
	text, ok := value.(string)
	return text, ok
}

func manifestNumber(m map[string]any, key string) (float64, bool) {
	value, ok := m[key]
	if !ok {
		return 0, false
	}
	switch typed := value.(type) {
	case json.Number:
		f, err := typed.Float64()
		return f, err == nil
	case float64:
		return typed, true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case int32:
		return float64(typed), true
	default:
		return 0, false
	}
}

func manifestStrictInt(m map[string]any, key string) (int64, bool) {
	value, ok := m[key]
	if !ok {
		return 0, false
	}
	switch typed := value.(type) {
	case json.Number:
		text := typed.String()
		if strings.ContainsAny(text, ".eE") {
			return 0, false
		}
		v, err := typed.Int64()
		return v, err == nil
	case int:
		return int64(typed), true
	case int64:
		return typed, true
	case int32:
		return int64(typed), true
	default:
		return 0, false
	}
}

func manifestRawList(m map[string]any, key string) ([]any, bool) {
	value, ok := m[key]
	if !ok {
		return nil, false
	}
	list, ok := value.([]any)
	return list, ok
}

func manifestState(m map[string]any) string {
	if state, ok := manifestString(m, "state"); ok {
		return state
	}
	return ""
}

func manifestBatchID(m map[string]any) (string, bool) {
	value, ok := m["batch_id"]
	if !ok || value == nil {
		return "", false
	}
	text, ok := value.(string)
	return text, ok
}

func manifestLibraryRoot(m map[string]any) (string, bool) {
	value, ok := m["library_root"]
	if !ok || value == nil {
		return "", false
	}
	text, ok := value.(string)
	return text, ok
}

func compareManifestEntries(manifest map[string]any, batch TrashBatch, root string) ([]string, bool) {
	warnings := []string{}
	mismatch := false
	batchName := batch.BatchID
	if batchValue, ok := manifestBatchID(manifest); ok && batchValue != batchName {
		warnings = append(warnings, fmt.Sprintf("Manifest for batch %s has a different batch id; repaired.", batchName))
		mismatch = true
	}
	if rootValue, ok := manifestLibraryRoot(manifest); ok && rootValue != batch.LibraryRoot && rootValue != root {
		warnings = append(warnings, fmt.Sprintf("Manifest for batch %s has a different library root; repaired.", batchName))
		mismatch = true
	}
	rawEntries, ok := manifest["entries"].([]any)
	dbEntries := map[string]TrashEntry{}
	for _, entry := range batch.Entries {
		dbEntries[entry.RelativePath] = entry
	}
	if !ok {
		warnings = append(warnings, fmt.Sprintf("Manifest for batch %s has no valid entries; the database entries are authoritative.", batchName))
		return warnings, true
	}
	seen := map[string]struct{}{}
	for _, raw := range rawEntries {
		entryMap, ok := raw.(map[string]any)
		if !ok {
			warnings = append(warnings, fmt.Sprintf("Manifest for batch %s contains an invalid entry; ignored.", batchName))
			mismatch = true
			continue
		}
		relative, relOK := manifestString(entryMap, "relative_path")
		originalPath, origOK := manifestString(entryMap, "original_path")
		if !relOK || !origOK {
			warnings = append(warnings, fmt.Sprintf("Manifest for batch %s contains an invalid entry; ignored.", batchName))
			mismatch = true
			continue
		}
		parts, err := ValidateRelativePath(relative)
		if err == nil {
			target := filepath.Join(append([]string{root}, parts...)...)
			if target != originalPath {
				err = pathSafetyError("entry path does not match root: " + originalPath)
			}
		}
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("Manifest for batch %s has an unsafe entry: %s", batchName, err.Error()))
			mismatch = true
			continue
		}
		entry, exists := dbEntries[relative]
		if !exists {
			warnings = append(warnings, fmt.Sprintf("Manifest for batch %s lists unexpected entry %s; ignored.", batchName, originalPath))
			mismatch = true
			continue
		}
		if originalPath != entry.OriginalPath {
			warnings = append(warnings, fmt.Sprintf("Manifest for batch %s entry %s has a different path than the database; ignored.", batchName, relative))
			mismatch = true
			continue
		}
		if _, hasTrack := entryMap["track_id"]; hasTrack && entryMap["track_id"] != nil {
			rawTrackID, isNum := manifestNumber(entryMap, "track_id")
			if !isNum || int64(rawTrackID) != entry.OriginalTrackID || rawTrackID != float64(int64(rawTrackID)) {
				warnings = append(warnings, fmt.Sprintf("Manifest for batch %s entry %s has a different track id than the database; ignored.", batchName, relative))
				mismatch = true
				continue
			}
		}
		if rawSize, hasSize := manifestNumber(entryMap, "size"); hasSize && rawSize != float64(entry.Size) {
			warnings = append(warnings, fmt.Sprintf("Manifest for batch %s entry %s has a different size than the database; repaired.", batchName, relative))
			mismatch = true
			continue
		}
		if rawMtime, hasMtime := manifestNumber(entryMap, "mtime"); hasMtime && rawMtime != entry.Mtime {
			warnings = append(warnings, fmt.Sprintf("Manifest for batch %s entry %s has a different modification time than the database; repaired.", batchName, relative))
			mismatch = true
			continue
		}
		if _, duplicate := seen[relative]; duplicate {
			warnings = append(warnings, fmt.Sprintf("Manifest for batch %s lists %s more than once; ignored.", batchName, relative))
			mismatch = true
			continue
		}
		seen[relative] = struct{}{}
	}
	var missing []string
	for relative := range dbEntries {
		if _, ok := seen[relative]; !ok {
			missing = append(missing, relative)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		warnings = append(warnings, fmt.Sprintf("Manifest for batch %s is missing database entries: %s; database entries are authoritative.", batchName, strings.Join(missing, ", ")))
		mismatch = true
	}
	return warnings, mismatch
}

func verifyQuarantinedBatchFiles(batchFD int, batch TrashBatch, root string) []string {
	warnings := []string{}
	batchDir := filepath.Join(TrashRootFor(root), batch.BatchID)
	for _, entry := range batch.Entries {
		parts, err := ValidateRelativePath(entry.RelativePath)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("Quarantined file path is unsafe for batch %s: %s", batch.BatchID, entry.RelativePath))
			continue
		}
		display := filepath.Join(append([]string{batchDir}, parts...)...)
		snapshot, err := InspectBeneathRootFD(batchFD, parts, display)
		if err != nil {
			if CodeOf(err) == CodeFileMissing {
				warnings = append(warnings, fmt.Sprintf("Quarantined file is missing for batch %s: %s", batch.BatchID, display))
			} else {
				warnings = append(warnings, fmt.Sprintf("Quarantined file cannot be verified for batch %s: %s", batch.BatchID, err.Error()))
			}
			continue
		}
		if snapshot.Size != entry.Size {
			warnings = append(warnings, fmt.Sprintf("Quarantined file changed size for batch %s: %s", batch.BatchID, display))
		}
		if snapshot.Mtime != entry.Mtime {
			warnings = append(warnings, fmt.Sprintf("Quarantined file changed modification time for batch %s: %s", batch.BatchID, display))
		}
	}
	return warnings
}

func collectBatchExtraPaths(batchFD int, expected map[string]struct{}) []string {
	extras := []string{}
	var visit func(dirFD int, prefix []string)
	visit = func(dirFD int, prefix []string) {
		names, err := listDirNames(dirFD)
		if err != nil {
			return
		}
		for _, name := range names {
			if len(prefix) == 0 && name == manifestName {
				continue
			}
			relative := strings.Join(append(append([]string{}, prefix...), name), "/")
			info, err := StatChild(dirFD, name)
			if err != nil {
				extras = append(extras, relative+" (unsafe)")
				continue
			}
			if info == nil {
				continue
			}
			if info.IsDir() && !info.IsSymlink() {
				childFD, err := OpenChildDirFD(dirFD, name, false)
				if err != nil {
					extras = append(extras, relative+"/ (unsafe folder)")
					continue
				}
				visit(childFD, append(append([]string{}, prefix...), name))
				closeFD(childFD)
			} else if _, ok := expected[relative]; !ok {
				extras = append(extras, relative)
			}
		}
	}
	visit(batchFD, nil)
	return extras
}

func canonicalManifest(manifest map[string]any, batch TrashBatch, state string) map[string]any {
	createdAt := batch.CreatedAt
	if value, ok := manifestString(manifest, "created_at"); ok {
		createdAt = value
	}
	keepers := []any{}
	if rawKeepers, ok := manifest["keepers"].([]any); ok {
		keepers = rawKeepers
	}
	dicts := make([]any, len(batch.Entries))
	for i, entry := range batch.Entries {
		dicts[i] = entryManifestDict(entry)
	}
	return map[string]any{
		"version":      manifestVersion,
		"state":        state,
		"batch_id":     batch.BatchID,
		"created_at":   createdAt,
		"library_root": batch.LibraryRoot,
		"keepers":      keepers,
		"entries":      dicts,
	}
}

func writeReconciledManifest(batchFD int, manifest map[string]any, batchName string) []string {
	if err := writeManifestAt(batchFD, manifest); err != nil {
		return []string{fmt.Sprintf("Could not finalize manifest for %s: %s", batchName, err.Error())}
	}
	return nil
}

func fingerprintFileAt(dirFD int, parts []string, displayPath string, expectedIdentity *FileIdentity) ([]int64, error) {
	file, err := OpenRegularFileFD(dirFD, parts, displayPath)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	snapshot, err := SnapshotFromFD(int(file.Fd()), displayPath)
	if err != nil {
		return nil, err
	}
	if expectedIdentity != nil && SnapshotIdentity(snapshot) != *expectedIdentity {
		return nil, errors.New("the file changed before fingerprinting")
	}
	fingerprint, _, err := fingerprintOpenFile(file)
	if err != nil {
		return nil, err
	}
	if len(fingerprint) == 0 {
		return nil, errors.New("fingerprinting returned an empty result")
	}
	if _, err := VerifyOpenFileUnchanged(file, snapshot, displayPath); err != nil {
		return nil, err
	}
	current, err := InspectBeneathRootFD(dirFD, parts, displayPath)
	if err != nil {
		return nil, err
	}
	if SnapshotIdentity(current) != SnapshotIdentity(snapshot) {
		return nil, errors.New("the file changed during fingerprinting")
	}
	return fingerprint, nil
}

func reconcilePendingRestoreDB(rootFD, batchFD int, batch TrashBatch, root string) ([]string, bool) {
	warnings := []string{}
	conflicts := false
	batchDir := filepath.Join(TrashRootFor(root), batch.BatchID)
	for _, entry := range batch.Entries {
		relative := entry.RelativePath
		originalPath := entry.OriginalPath
		parts, err := ValidateRelativePath(relative)
		if err == nil {
			target := filepath.Join(append([]string{root}, parts...)...)
			if target != originalPath {
				err = pathSafetyError("entry path does not match root: " + originalPath)
			}
		}
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("Cannot roll back pending restore %s entry %s: %s", batch.BatchID, originalPath, err.Error()))
			conflicts = true
			continue
		}
		rootSnapshot, rootErr := InspectBeneathRootFD(rootFD, parts, originalPath)
		if rootErr != nil && CodeOf(rootErr) != CodeFileMissing {
			warnings = append(warnings, fmt.Sprintf("Pending restore %s: %s", batch.BatchID, rootErr.Error()))
			conflicts = true
			continue
		}
		if rootErr != nil {
			rootSnapshot = FileSnapshot{}
			rootSnapshot.Path = ""
		}
		rootMissing := CodeOf(rootErr) == CodeFileMissing
		batchSnapshot, batchErr := InspectBeneathRootFD(batchFD, parts, filepath.Join(append([]string{batchDir}, parts...)...))
		if batchErr != nil && CodeOf(batchErr) != CodeFileMissing {
			warnings = append(warnings, fmt.Sprintf("Pending restore %s: %s", batch.BatchID, batchErr.Error()))
			conflicts = true
			continue
		}
		batchMissing := CodeOf(batchErr) == CodeFileMissing
		if rootMissing || rootSnapshot.Path == "" {
			if batchMissing || batchSnapshot.Path == "" {
				warnings = append(warnings, fmt.Sprintf("Pending restore %s file is missing from both the library and quarantine: %s", batch.BatchID, originalPath))
				conflicts = true
			}
			continue
		}
		if !batchMissing && batchSnapshot.Path != "" {
			warnings = append(warnings, fmt.Sprintf("Cannot roll back pending restore %s: both target and quarantine file exist for %s", batch.BatchID, originalPath))
			conflicts = true
			continue
		}
		if rootSnapshot.Size != entry.Size || rootSnapshot.Mtime != entry.Mtime {
			warnings = append(warnings, fmt.Sprintf("Pending restore %s target does not match the recorded file; left untouched: %s", batch.BatchID, originalPath))
			conflicts = true
			continue
		}
		if len(entry.Fingerprint) == 0 {
			warnings = append(warnings, fmt.Sprintf("Pending restore %s has no recorded fingerprint for %s; left untouched", batch.BatchID, originalPath))
			conflicts = true
			continue
		}
		identity := SnapshotIdentity(rootSnapshot)
		fingerprint, fpErr := fingerprintFileAt(rootFD, parts, originalPath, &identity)
		if fpErr != nil {
			warnings = append(warnings, fmt.Sprintf("Could not verify pending restore %s target %s: %s; left untouched", batch.BatchID, originalPath, fpErr.Error()))
			conflicts = true
			continue
		}
		if !int64SlicesEqual(fingerprint, entry.Fingerprint) {
			warnings = append(warnings, fmt.Sprintf("Pending restore %s target content does not match the recorded file; left untouched: %s", batch.BatchID, originalPath))
			conflicts = true
			continue
		}
		sourceParentFD, sourceName, srcErr := OpenParentAndNameFD(rootFD, parts, false, nil)
		if srcErr != nil {
			warnings = append(warnings, fmt.Sprintf("Could not roll back pending restore %s file %s: %s", batch.BatchID, originalPath, srcErr.Error()))
			conflicts = true
			continue
		}
		destParentFD, destName, destErr := OpenParentAndNameFD(batchFD, parts, true, nil)
		if destErr != nil {
			closeFD(sourceParentFD)
			warnings = append(warnings, fmt.Sprintf("Could not roll back pending restore %s file %s: %s", batch.BatchID, originalPath, destErr.Error()))
			conflicts = true
			continue
		}
		existing, _ := StatChild(destParentFD, destName)
		if existing != nil {
			closeFD(sourceParentFD)
			closeFD(destParentFD)
			warnings = append(warnings, fmt.Sprintf("Cannot roll back pending restore %s: quarantine destination exists for %s", batch.BatchID, originalPath))
			conflicts = true
			continue
		}
		ctx := &moveContext{
			sourceDirFD:    sourceParentFD,
			sourceName:     sourceName,
			sourcePath:     originalPath,
			destDirFD:      destParentFD,
			destName:       destName,
			destPath:       filepath.Join(append([]string{batchDir}, parts...)...),
			expectedSource: &identity,
		}
		if moveErr := performMove(ctx); moveErr != nil {
			warnings = append(warnings, fmt.Sprintf("Could not roll back pending restore %s file %s: %s", batch.BatchID, originalPath, moveErr.Error()))
			conflicts = true
		}
		closeFD(sourceParentFD)
		closeFD(destParentFD)
	}
	return warnings, conflicts
}

func int64SlicesEqual(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func reconcilePendingQuarantine(rootFD, batchFD int, manifest map[string]any, root, batchName string, knownTracks map[string]knownTrack) ([]string, bool) {
	warnings := []string{}
	clean := true
	if batchValue, ok := manifestBatchID(manifest); ok && batchValue != batchName {
		return []string{fmt.Sprintf("Pending quarantine %s manifest batch id does not match; left untouched.", batchName)}, false
	}
	rawEntries, ok := manifest["entries"].([]any)
	if !ok {
		return []string{fmt.Sprintf("Pending quarantine %s has no valid entries; left untouched.", batchName)}, false
	}
	batchDir := filepath.Join(TrashRootFor(root), batchName)
	expectedRelative := map[string]struct{}{}
	for _, raw := range rawEntries {
		entryMap, ok := raw.(map[string]any)
		if !ok {
			warnings = append(warnings, fmt.Sprintf("Pending quarantine %s has an invalid entry.", batchName))
			clean = false
			continue
		}
		relative, relOK := manifestString(entryMap, "relative_path")
		originalPath, origOK := manifestString(entryMap, "original_path")
		if !relOK || !origOK {
			warnings = append(warnings, fmt.Sprintf("Pending quarantine %s has an invalid entry.", batchName))
			clean = false
			continue
		}
		rawSize, sizeOK := manifestNumber(entryMap, "size")
		rawMtime, mtimeOK := manifestNumber(entryMap, "mtime")
		if !sizeOK || !mtimeOK {
			warnings = append(warnings, fmt.Sprintf("Pending quarantine %s has an invalid entry.", batchName))
			clean = false
			continue
		}
		parts, err := ValidateRelativePath(relative)
		if err == nil {
			target := filepath.Join(append([]string{root}, parts...)...)
			if target != originalPath {
				warnings = append(warnings, fmt.Sprintf("Pending quarantine %s entry path does not match root: %s", batchName, originalPath))
				clean = false
				continue
			}
		}
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("Pending quarantine %s: %s", batchName, err.Error()))
			clean = false
			continue
		}
		rawTrackID, trackIDOK := manifestStrictInt(entryMap, "track_id")
		if !trackIDOK {
			warnings = append(warnings, fmt.Sprintf("Pending quarantine %s entry track id does not match the library; left untouched: %s", batchName, originalPath))
			clean = false
			continue
		}
		track, trackOK := knownTracks[originalPath]
		if !trackOK {
			warnings = append(warnings, fmt.Sprintf("Pending quarantine %s entry does not match a library track; left untouched: %s", batchName, originalPath))
			clean = false
			continue
		}
		if rawTrackID != track.id {
			warnings = append(warnings, fmt.Sprintf("Pending quarantine %s entry track id does not match the library; left untouched: %s", batchName, originalPath))
			clean = false
			continue
		}
		if len(track.fingerprint) == 0 {
			warnings = append(warnings, fmt.Sprintf("Pending quarantine %s library track has no stored fingerprint; left untouched: %s", batchName, originalPath))
			clean = false
			continue
		}
		expectedRelative[relative] = struct{}{}
		batchDisplay := filepath.Join(append([]string{batchDir}, parts...)...)
		batchSnapshot, batchErr := InspectBeneathRootFD(batchFD, parts, batchDisplay)
		if batchErr != nil && CodeOf(batchErr) != CodeFileMissing {
			warnings = append(warnings, fmt.Sprintf("Pending quarantine %s: %s", batchName, batchErr.Error()))
			clean = false
			continue
		}
		batchMissing := CodeOf(batchErr) == CodeFileMissing
		rootSnapshot, rootErr := InspectBeneathRootFD(rootFD, parts, originalPath)
		if rootErr != nil && CodeOf(rootErr) != CodeFileMissing {
			warnings = append(warnings, fmt.Sprintf("Cannot roll back pending quarantine %s to %s: %s", batchName, originalPath, rootErr.Error()))
			clean = false
			continue
		}
		rootMissing := CodeOf(rootErr) == CodeFileMissing
		if batchMissing || batchSnapshot.Path == "" {
			if rootMissing || rootSnapshot.Path == "" {
				warnings = append(warnings, fmt.Sprintf("Pending quarantine %s lost file: %s", batchName, originalPath))
			} else {
				warnings = append(warnings, fmt.Sprintf("Pending quarantine %s file is missing from quarantine; left untouched: %s", batchName, originalPath))
			}
			clean = false
			continue
		}
		if float64(batchSnapshot.Size) != rawSize || batchSnapshot.Mtime != rawMtime {
			warnings = append(warnings, fmt.Sprintf("Pending quarantine %s entry does not match the quarantined file; left untouched: %s", batchName, originalPath))
			clean = false
			continue
		}
		if !rootMissing && rootSnapshot.Path != "" {
			warnings = append(warnings, fmt.Sprintf("Cannot roll back pending quarantine %s: destination already exists: %s", batchName, originalPath))
			clean = false
			continue
		}
		if rawSize != float64(track.size) || rawMtime != track.mtime || batchSnapshot.Size != track.size || batchSnapshot.Mtime != track.mtime {
			warnings = append(warnings, fmt.Sprintf("Pending quarantine %s entry does not match the library track; left untouched: %s", batchName, originalPath))
			clean = false
			continue
		}
		identity := SnapshotIdentity(batchSnapshot)
		fingerprint, fpErr := fingerprintFileAt(batchFD, parts, batchDisplay, &identity)
		if fpErr != nil {
			warnings = append(warnings, fmt.Sprintf("Could not verify pending quarantine %s file %s: %s; left untouched", batchName, originalPath, fpErr.Error()))
			clean = false
			continue
		}
		if !int64SlicesEqual(fingerprint, track.fingerprint) {
			warnings = append(warnings, fmt.Sprintf("Pending quarantine %s file content does not match the library track; left untouched: %s", batchName, originalPath))
			clean = false
			continue
		}
		sourceParentFD, sourceName, srcErr := OpenParentAndNameFD(batchFD, parts, false, nil)
		if srcErr != nil {
			warnings = append(warnings, fmt.Sprintf("Could not roll back pending quarantine %s file %s: %s", batchName, originalPath, srcErr.Error()))
			clean = false
			continue
		}
		destParentFD, destName, destErr := OpenParentAndNameFD(rootFD, parts, true, nil)
		if destErr != nil {
			closeFD(sourceParentFD)
			warnings = append(warnings, fmt.Sprintf("Could not roll back pending quarantine %s file %s: %s", batchName, originalPath, destErr.Error()))
			clean = false
			continue
		}
		existing, _ := StatChild(destParentFD, destName)
		if existing != nil {
			closeFD(sourceParentFD)
			closeFD(destParentFD)
			warnings = append(warnings, fmt.Sprintf("Cannot roll back pending quarantine %s: destination already exists: %s", batchName, originalPath))
			clean = false
			continue
		}
		ctx := &moveContext{
			sourceDirFD:    sourceParentFD,
			sourceName:     sourceName,
			sourcePath:     batchDisplay,
			destDirFD:      destParentFD,
			destName:       destName,
			destPath:       originalPath,
			expectedSource: &identity,
		}
		if moveErr := performMove(ctx); moveErr != nil {
			warnings = append(warnings, fmt.Sprintf("Could not roll back pending quarantine %s file %s: %s", batchName, originalPath, moveErr.Error()))
			clean = false
		}
		closeFD(sourceParentFD)
		closeFD(destParentFD)
	}
	if clean {
		extras := collectBatchExtraPaths(batchFD, expectedRelative)
		if len(extras) > 0 {
			warnings = append(warnings, fmt.Sprintf("Pending quarantine %s contains unexpected files; left in place: %s", batchName, strings.Join(extras, ", ")))
			clean = false
		}
	}
	if clean {
		_ = unix.Unlinkat(batchFD, manifestName, 0)
		removeEmptySubdirsFD(batchFD)
		if !dirIsEmpty(batchFD) {
			warnings = append(warnings, fmt.Sprintf("Pending quarantine %s still contains unexpected files; left in place.", batchName))
			clean = false
		}
	}
	return warnings, clean
}

// ReconcileTrashBatchesDetailed reconciles quarantine batches and reports
// unresolved pending recovery. Database rows are authoritative for recorded
// batches; manifests never move files for them. Orphan pending quarantine
// batches roll back only validated, fingerprint-verified moves from trash to
// their original root paths.
func ReconcileTrashBatchesDetailed(root string, db ReconcileStore, expectedRoot *RootIdentity) ([]string, bool, error) {
	warnings := []string{}
	rootHandle, err := OpenVerifiedRoot(root, expectedRoot)
	if err != nil {
		return nil, false, err
	}
	defer rootHandle.Close()
	rootFD := rootHandle.FD
	var allBatches []TrashBatch
	trackInspectionFailed := false
	if lister, ok := db.(interface {
		ListTrashBatches() ([]TrashBatch, error)
	}); ok {
		listed, batchListErr := lister.ListTrashBatches()
		if batchListErr != nil {
			trackInspectionFailed = true
			warnings = append(warnings, fmt.Sprintf("Could not list recorded quarantine batches: %s", batchListErr.Error()))
		} else {
			allBatches = listed
		}
	}
	missingBatchFolderWarnings := func(seen map[string]struct{}) {
		for _, batch := range allBatches {
			if batch.State != trashStateQuarantined {
				continue
			}
			if _, ok := seen[batch.BatchID]; ok {
				continue
			}
			warnings = append(warnings, fmt.Sprintf("Quarantine batch folder is missing for batch %s: %s", batch.BatchID, filepath.Join(TrashRootFor(root), batch.BatchID)))
		}
	}
	trashFD, err := OpenSubdirFD(rootFD, []string{".wavetwin", "trash"}, false, nil, nil)
	if err != nil {
		if CodeOf(err) == CodeFileMissing {
			missingBatchFolderWarnings(map[string]struct{}{})
			return warnings, trackInspectionFailed, nil
		}
		return []string{"Skipping quarantine reconciliation: " + err.Error()}, true, nil
	}
	defer func() {
		closeFD(trashFD)
		cleanupEmptyTrashParents(rootFD)
	}()
	names, err := listDirNames(trashFD)
	if err != nil {
		return []string{"Could not list quarantine folder: " + err.Error()}, true, nil
	}
	knownTracks := map[string]knownTrack{}
	if tracks, err := db.AllTracks(); err != nil {
		trackInspectionFailed = true
		warnings = append(warnings, fmt.Sprintf("Could not inspect library tracks for quarantine reconciliation: %s", err.Error()))
	} else {
		for _, track := range tracks {
			knownTracks[track.Path] = knownTrack{id: track.ID, size: track.Size, mtime: track.Mtime, fingerprint: append([]int64(nil), track.Fingerprint...)}
		}
	}
	batchStates := map[string]*string{}
	seenBatches := map[string]struct{}{}
	dbFailedNames := map[string]struct{}{}
	for _, name := range names {
		if ValidateBatchID(name) != nil {
			warnings = append(warnings, fmt.Sprintf("Unexpected entry in quarantine folder: %s", name))
			continue
		}
		batchFD, err := OpenChildDirFD(trashFD, name, false)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("Unexpected non-folder entry in quarantine: %s", name))
			continue
		}
		seenBatches[name] = struct{}{}
		batchClosed := false
		func() {
			defer func() {
				if !batchClosed {
					closeFD(batchFD)
				}
			}()
			manifest := readManifestAt(batchFD)
			batch, dbErr := db.GetTrashBatch(name)
			if dbErr != nil {
				warnings = append(warnings, fmt.Sprintf("Could not inspect database for quarantine %s: %s", name, dbErr.Error()))
				if manifest == nil {
					warnings = append(warnings, fmt.Sprintf("Quarantine folder %s has no readable manifest; left untouched.", name))
				} else {
					state := manifestState(manifest)
					if state != trashStatePending && state != trashStateQuarantined && state != trashStatePendingRest && state != trashStateRestored {
						warnings = append(warnings, fmt.Sprintf("Quarantine folder %s has unknown manifest state %s; left untouched.", name, formatState(state)))
					}
				}
				dbFailedNames[name] = struct{}{}
				return
			}
			if batch == nil {
				batchStates[name] = nil
			} else {
				state := batch.State
				batchStates[name] = &state
			}
			if manifest == nil {
				if batch == nil && dirIsEmpty(batchFD) {
					closeFD(batchFD)
					batchClosed = true
					_ = unix.Unlinkat(trashFD, name, unix.AT_REMOVEDIR)
					return
				}
				warnings = append(warnings, fmt.Sprintf("Quarantine folder %s has no readable manifest; left untouched.", name))
				return
			}
			if batch != nil {
				entryWarnings, mismatch := compareManifestEntries(manifest, *batch, root)
				warnings = append(warnings, entryWarnings...)
				state := manifestState(manifest)
				switch batch.State {
				case trashStateRestored:
					if state != trashStateRestored && state != trashStatePendingRest {
						warnings = append(warnings, fmt.Sprintf("Manifest state %s for restored batch %s does not match the database; repaired.", formatState(state), name))
					}
					if state != trashStateRestored || mismatch {
						canonical := canonicalManifest(manifest, *batch, trashStateRestored)
						warnings = append(warnings, writeReconciledManifest(batchFD, canonical, name)...)
					}
				case trashStateQuarantined:
					if state == trashStatePendingRest {
						restoreWarnings, conflicts := reconcilePendingRestoreDB(rootFD, batchFD, *batch, root)
						warnings = append(warnings, restoreWarnings...)
						if !conflicts {
							canonical := canonicalManifest(manifest, *batch, trashStateQuarantined)
							warnings = append(warnings, writeReconciledManifest(batchFD, canonical, name)...)
							warnings = append(warnings, verifyQuarantinedBatchFiles(batchFD, *batch, root)...)
						}
					} else {
						if state != trashStateQuarantined && state != trashStatePending {
							warnings = append(warnings, fmt.Sprintf("Manifest state %s for batch %s does not match the database state 'quarantined'; repaired.", formatState(state), name))
						}
						if state != trashStateQuarantined || mismatch {
							canonical := canonicalManifest(manifest, *batch, trashStateQuarantined)
							warnings = append(warnings, writeReconciledManifest(batchFD, canonical, name)...)
						}
						warnings = append(warnings, verifyQuarantinedBatchFiles(batchFD, *batch, root)...)
					}
				default:
					warnings = append(warnings, fmt.Sprintf("Batch %s has unexpected database state %s; left untouched.", name, formatState(batch.State)))
				}
				expected := map[string]struct{}{}
				for _, entry := range batch.Entries {
					expected[entry.RelativePath] = struct{}{}
				}
				extras := collectBatchExtraPaths(batchFD, expected)
				if len(extras) > 0 {
					warnings = append(warnings, fmt.Sprintf("Quarantine batch %s contains unexpected files; left in place: %s", name, strings.Join(extras, ", ")))
				}
			} else {
				state := manifestState(manifest)
				if state != trashStatePending {
					warnings = append(warnings, fmt.Sprintf("Orphan quarantine folder %s has unexpected state %s; left untouched.", name, formatState(state)))
					return
				}
				newWarnings, clean := reconcilePendingQuarantine(rootFD, batchFD, manifest, root, name, knownTracks)
				warnings = append(warnings, newWarnings...)
				if clean {
					closeFD(batchFD)
					batchClosed = true
					_ = unix.Unlinkat(trashFD, name, unix.AT_REMOVEDIR)
				}
			}
		}()
	}
	missingBatchFolderWarnings(seenBatches)
	unresolvedPending := trackInspectionFailed
	for _, name := range names {
		if ValidateBatchID(name) != nil {
			continue
		}
		checkFD, err := OpenChildDirFD(trashFD, name, false)
		if err != nil {
			continue
		}
		func() {
			defer closeFD(checkFD)
			if dirIsEmpty(checkFD) {
				return
			}
			if _, failed := dbFailedNames[name]; failed {
				unresolvedPending = true
				return
			}
			manifest := readManifestAt(checkFD)
			if manifest == nil {
				unresolvedPending = true
				return
			}
			state := manifestState(manifest)
			var batchState *string = nil
			if value, ok := batchStates[name]; ok {
				batchState = value
			}
			if (state != trashStateQuarantined && state != trashStateRestored) || batchState == nil || *batchState != state {
				unresolvedPending = true
			}
		}()
	}
	return warnings, unresolvedPending, nil
}

func isKnownBatchState(state string) bool {
	return state == trashStateQuarantined || state == trashStateRestored
}
