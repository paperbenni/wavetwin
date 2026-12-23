package feature_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.laravel.com/laraveltest"

	"app/library"
	"app/services"
	"app/tests"
)

func TestHomeBrowseOpenScanAndForget(t *testing.T) {
	client := newLoggedInClient(t)

	browseRoot := t.TempDir()
	for _, name := range []string{"beta", "Alpha", ".hidden"} {
		if err := os.MkdirAll(filepath.Join(browseRoot, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(browseRoot, "Alpha"), filepath.Join(browseRoot, "linked")); err != nil {
		t.Fatal(err)
	}
	resolvedBrowse, err := filepath.EvalSymlinks(browseRoot)
	if err != nil {
		t.Fatal(err)
	}

	home := client.Get("/")
	home.AssertOK().AssertInertia("Home")
	home.AssertPropCount("libraries", 0)
	if strings.Contains(home.Body, "\"browse\"") {
		t.Fatal("Home must not expose a folder browser")
	}

	addPage := client.Get("/libraries/new?browse=" + url.QueryEscape(browseRoot))
	addPage.AssertOK().AssertInertia("Library/Add")
	addPage.AssertProp("browse.path", resolvedBrowse)
	addPage.AssertProp("browse.displayPath", resolvedBrowse)
	addPage.AssertProp("browse.parent", filepath.Dir(resolvedBrowse))
	addPage.AssertProp("browse.error", nil)
	addPage.AssertPropCount("browse.directories", 2)
	addPage.AssertProp("browse.directories.0.name", "Alpha")
	addPage.AssertProp("browse.directories.1.name", "beta")
	addPage.AssertProp("browse.directories.0.path", filepath.Join(resolvedBrowse, "Alpha"))
	if got := addPage.Prop[string]("browse.home"); got == "" {
		t.Fatal("browse.home is empty")
	}

	defaultAdd := client.Get("/libraries/new")
	defaultAdd.AssertOK().AssertInertia("Library/Add")
	defaultAdd.AssertProp("browse.error", nil)
	if got := defaultAdd.Prop[string]("browse.path"); got == "" {
		t.Fatal("default browse.path is empty")
	}

	missingBrowse := filepath.Join(browseRoot, "missing")
	fallback := client.Get("/libraries/new?browse=" + url.QueryEscape(missingBrowse))
	fallback.AssertOK().AssertInertia("Library/Add")
	if message := fallback.Prop[string]("browse.error"); !strings.Contains(message, "does not exist") {
		t.Fatalf("browse.error = %q", message)
	}
	if fallbackPath := fallback.Prop[string]("browse.path"); fallbackPath == missingBrowse || fallbackPath == "" {
		t.Fatalf("browse fallback path = %q", fallbackPath)
	}

	invalidOpen := client.From("/libraries/new").Post("/libraries", url.Values{"path": {missingBrowse}})
	invalidOpen.AssertRedirect("/libraries/new").AssertOK().AssertInertia("Library/Add")
	if message := invalidOpen.Prop[string]("errors.path"); message == "" {
		t.Fatal("expected validation error on path")
	}

	emptyPath := client.From("/libraries/new").Post("/libraries", url.Values{"path": {""}})
	emptyPath.AssertRedirect("/libraries/new").AssertOK().AssertInertia("Library/Add")
	if message := emptyPath.Prop[string]("errors.path"); message == "" {
		t.Fatal("expected required validation error on path")
	}

	root := duplicateFixture(t)
	resolvedRoot, err := library.ResolveLibraryRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	libraryID := library.MakeLibraryID(resolvedRoot)

	opened := client.Post("/libraries", url.Values{"path": {root}})
	opened.AssertRedirect(libraryURL(libraryID)).AssertOK().AssertInertia("Library/Index")
	opened.AssertProp("library.id", libraryID)

	service, entry, err := services.From(client.Context()).GetLibrary(libraryID)
	if err != nil || service == nil || entry == nil {
		t.Fatalf("GetLibrary: service=%v entry=%v err=%v", service, entry, err)
	}
	if err := service.WaitForScan(60 * time.Second); err != nil {
		t.Fatal(err)
	}
	if status := service.ScanStatus(); status.Phase != library.ScanPhaseDone {
		t.Fatalf("scan phase = %s message=%s", status.Phase, status.Message)
	}

	overview := client.Get("/").AssertOK().AssertInertia("Home")
	overview.AssertPropCount("libraries", 1)
	overview.AssertProp("libraries.0.id", libraryID)
	overview.AssertProp("libraries.0.name", filepath.Base(resolvedRoot))
	overview.AssertProp("libraries.0.root", resolvedRoot)
	overview.AssertProp("libraries.0.trackCount", 3)
	overview.AssertProp("libraries.0.groupCount", 1)
	if overview.Prop[float64]("libraries.0.reclaimableBytes") <= 0 {
		t.Fatal("library reclaimableBytes should be positive")
	}
	if overview.Prop[string]("libraries.0.lastScanAt") == "" {
		t.Fatal("library lastScanAt should be set after scan")
	}

	index := client.Get(libraryURL(libraryID)).AssertOK().AssertInertia("Library/Index")
	index.AssertProp("overview.audioFiles", 3)
	index.AssertProp("overview.groupCount", 1)
	index.AssertProp("scan.phase", "done")
	index.AssertProp("tabCounts.duplicates", 1)
	index.AssertProp("tabCounts.falsePositives", 0)
	index.AssertProp("tabCounts.removed", 0)

	rescan := client.Post(libraryURL(libraryID)+"/scan", url.Values{})
	rescan.AssertRedirect(libraryURL(libraryID)).AssertOK().AssertInertia("Library/Index")
	if err := service.WaitForScan(60 * time.Second); err != nil {
		t.Fatal(err)
	}

	for _, relative := range []string{"originals/keeper.wav", "copies/duplicate.wav", "unique.wav"} {
		if _, err := os.Stat(filepath.Join(resolvedRoot, relative)); err != nil {
			t.Fatalf("library file changed during scan: %v", err)
		}
	}

	forgot := client.Post(libraryURL(libraryID)+"/forget", url.Values{})
	forgot.AssertRedirect("/").AssertOK().AssertInertia("Home")
	forgot.AssertFlash("toast.type", "success")
	forgot.AssertFlash("toast.message", "Removed from recent libraries. Your files were not changed.")
	forgot.AssertPropCount("libraries", 0)

	unknownForget := client.Post("/libraries/unknown/forget", url.Values{})
	unknownForget.AssertRedirect("/").AssertOK()
	unknownForget.AssertFlash("toast.type", "error")
}

func TestLibraryPagesGroupStaleAndFalsePositives(t *testing.T) {
	client := newLoggedInClient(t)
	root := duplicateFixture(t)
	service, analysis := openScannedLibrary(t, client, root)
	if len(analysis.Groups) != 1 {
		t.Fatalf("groups = %d, want 1", len(analysis.Groups))
	}
	libraryID := service.ID()
	group := analysis.Groups[0]
	groupID := group.ID
	keeperID := group.RecommendedKeeperID
	keeper, ok := group.Keeper()
	if !ok {
		t.Fatal("group has no keeper")
	}
	reclaimable := group.ReclaimableBytes

	index := client.Get(libraryURL(libraryID)).AssertOK().AssertInertia("Library/Index")
	index.AssertProp("library.id", libraryID)
	index.AssertProp("library.name", filepath.Base(service.Root()))
	index.AssertProp("library.root", service.Root())
	if index.Prop[string]("library.lastScanAt") == "" {
		t.Fatal("library.lastScanAt is empty")
	}
	index.AssertProp("scan.phase", "done")
	index.AssertProp("overview.audioFiles", 3)
	index.AssertProp("overview.groupCount", 1)
	index.AssertProp("overview.reclaimableBytes", reclaimable)
	index.AssertPropCount("groups", 1)
	index.AssertProp("groups.0.id", groupID)
	index.AssertProp("groups.0.title", keeper.Filename)
	index.AssertProp("groups.0.copyCount", 2)
	index.AssertProp("groups.0.keeperFilename", keeper.Filename)
	index.AssertProp("groups.0.reclaimableBytes", reclaimable)
	index.AssertProp("eligibility.eligibleGroups", 1)
	index.AssertProp("eligibility.removalCount", 1)
	index.AssertPropCount("eligibility.skipped", 0)
	index.AssertPropCount("failedFiles", 0)
	index.AssertPropCount("warnings", 0)
	index.AssertPropCount("recoveryWarnings", 0)
	index.AssertProp("tabCounts.duplicates", 1)
	index.AssertProp("tabCounts.falsePositives", 0)
	index.AssertProp("tabCounts.removed", 0)
	index.AssertProp("auth.enabled", true)

	groupPage := client.Get(groupURL(libraryID, groupID)).AssertOK().AssertInertia("Library/Group")
	groupPage.AssertProp("group.id", groupID)
	groupPage.AssertPropCount("group.copies", 2)
	groupPage.AssertProp("group.copies.0.trackId", keeperID)
	groupPage.AssertProp("group.copies.0.recommended", true)
	groupPage.AssertProp("group.copies.0.filename", keeper.Filename)
	groupPage.AssertProp("group.copies.0.audioUrl", fmt.Sprintf("/libraries/%s/tracks/%d/audio", libraryID, keeperID))
	if groupPage.Prop[float64]("group.copies.0.score.total") <= 0 {
		t.Fatal("copy score should be positive")
	}
	groupPage.AssertPropCount("group.copies.0.score.components", 4)
	groupPage.AssertPropCount("group.pairwise", 1)
	firstID := groupPage.Prop[float64]("group.copies.0.trackId")
	secondID := groupPage.Prop[float64]("group.copies.1.trackId")
	groupPage.AssertProp("group.pairwise.0.trackA", firstID)
	groupPage.AssertProp("group.pairwise.0.trackB", secondID)
	groupPage.AssertProp("group.pairwise.0.direct", true)
	if ratio := groupPage.Prop[float64]("group.pairwise.0.ratio"); ratio <= 0.8 {
		t.Fatalf("pairwise ratio = %v", ratio)
	}
	groupPage.AssertProp("tabCounts.duplicates", 1)

	stale := client.Get(groupURL(libraryID, "stale-group")).AssertOK().AssertInertia("Library/Group")
	stale.AssertProp("group", nil)
	stale.AssertProp("tabCounts.duplicates", 1)

	stalePlan := client.From(groupURL(libraryID, "stale-group")).
		Post(groupURL(libraryID, "stale-group")+"/plans", url.Values{"keeper_track_id": {"1"}})
	stalePlan.AssertRedirect(groupURL(libraryID, "stale-group")).AssertOK().AssertInertia("Library/Group")
	if message := stalePlan.Prop[string]("errors.keeper_track_id"); message == "" {
		t.Fatal("stale group plan should flash keeper_track_id error")
	}

	invalidKeeper := client.From(groupURL(libraryID, groupID)).
		Post(groupURL(libraryID, groupID)+"/plans", url.Values{"keeper_track_id": {"999999"}})
	invalidKeeper.AssertRedirect(groupURL(libraryID, groupID)).AssertOK().AssertInertia("Library/Group")
	if message := invalidKeeper.Prop[string]("errors.keeper_track_id"); message == "" {
		t.Fatal("invalid keeper should flash keeper_track_id error")
	}

	marked := client.Post(groupURL(libraryID, groupID)+"/false-positive", url.Values{})
	marked.AssertRedirect(libraryURL(libraryID)).AssertOK().AssertInertia("Library/Index")
	marked.AssertFlash("libraryNotice.type", "false_positive")
	marked.AssertPropCount("groups", 0)
	marked.AssertProp("overview.groupCount", 0)
	marked.AssertProp("tabCounts.duplicates", 0)
	marked.AssertProp("tabCounts.falsePositives", 1)

	falsePositives := client.Get(libraryURL(libraryID) + "/false-positives").AssertOK().AssertInertia("Library/FalsePositives")
	falsePositives.AssertPropCount("pairs", 1)
	pairName := falsePositives.Prop[string]("pairs.0.pair")
	parts := strings.Split(pairName, "-")
	if len(parts) != 2 {
		t.Fatalf("pair = %q", pairName)
	}
	low, _ := strconv.ParseInt(parts[0], 10, 64)
	high, _ := strconv.ParseInt(parts[1], 10, 64)
	if low >= high {
		t.Fatalf("pair not canonical: %q", pairName)
	}
	falsePositives.AssertProp("pairs.0.trackA", low)
	falsePositives.AssertProp("pairs.0.trackB", high)
	falsePositives.AssertProp("tabCounts.falsePositives", 1)
	if falsePositives.Prop[string]("pairs.0.markedAt") == "" {
		t.Fatal("false positive markedAt is empty")
	}

	invalidPair := client.Post(libraryURL(libraryID)+"/false-positives/not-a-pair/enable", url.Values{})
	invalidPair.AssertRedirect(libraryURL(libraryID) + "/false-positives").AssertOK().AssertInertia("Library/FalsePositives")
	invalidPair.AssertFlash("toast.type", "error")
	invalidPair.AssertPropCount("pairs", 1)

	enabled := client.Post(libraryURL(libraryID)+"/false-positives/"+url.PathEscape(pairName)+"/enable", url.Values{})
	enabled.AssertRedirect(libraryURL(libraryID) + "/false-positives").AssertOK().AssertInertia("Library/FalsePositives")
	enabled.AssertFlash("toast.type", "success")
	enabled.AssertFlash("toast.message", "This pair will be checked as duplicates again. If it still matches, it shows up under Duplicates.")
	enabled.AssertPropCount("pairs", 0)

	restoredGroups := client.Get(libraryURL(libraryID)).AssertOK().AssertInertia("Library/Index")
	restoredGroups.AssertPropCount("groups", 1)
	restoredGroups.AssertProp("groups.0.id", groupID)
	restoredGroups.AssertProp("tabCounts.duplicates", 1)
	restoredGroups.AssertProp("tabCounts.falsePositives", 0)
}

func TestLibraryOpenErrorPanel(t *testing.T) {
	client := newLoggedInClient(t)
	root := duplicateFixture(t)
	service, analysis := openScannedLibrary(t, client, root)
	libraryID := service.ID()
	groupID := analysis.Groups[0].ID

	if err := os.RemoveAll(service.Root()); err != nil {
		t.Fatal(err)
	}

	index := client.Get(libraryURL(libraryID)).AssertOK().AssertInertia("Library/Index")
	if message := index.Prop[string]("libraryError"); message == "" {
		t.Fatal("expected libraryError on missing root")
	}
	index.AssertProp("library.id", libraryID)

	groupPage := client.Get(groupURL(libraryID, groupID)).AssertOK().AssertInertia("Library/Group")
	if message := groupPage.Prop[string]("libraryError"); message == "" {
		t.Fatal("expected libraryError on missing root group page")
	}

	removedPage := client.Get(libraryURL(libraryID) + "/removed").AssertOK().AssertInertia("Library/Removed")
	if message := removedPage.Prop[string]("libraryError"); message == "" {
		t.Fatal("expected libraryError on missing root removed page")
	}
	falsePositives := client.Get(libraryURL(libraryID) + "/false-positives").AssertOK().AssertInertia("Library/FalsePositives")
	if message := falsePositives.Prop[string]("libraryError"); message == "" {
		t.Fatal("expected libraryError on missing root false positives page")
	}
	review := client.Get(libraryURL(libraryID) + "/removals/recommended").AssertOK().AssertInertia("Library/Review")
	if message := review.Prop[string]("libraryError"); message == "" {
		t.Fatal("expected libraryError on missing root review page")
	}
}

func TestPlanConfirmFailureRestoreAndNoticeFlows(t *testing.T) {
	client := newLoggedInClient(t)
	root := duplicateFixture(t)
	service, analysis := openScannedLibrary(t, client, root)
	libraryID := service.ID()
	group := analysis.Groups[0]
	groupID := group.ID
	keeperID := group.RecommendedKeeperID
	removalTrack, ok := func() (library.Track, bool) {
		for _, track := range group.Tracks {
			if track.ID != keeperID {
				return track, true
			}
		}
		return library.Track{}, false
	}()
	if !ok {
		t.Fatal("expected removable copy")
	}
	removalPath := removalTrack.Path
	relativeRemoval, err := library.RelativePathFor(service.Root(), removalPath)
	if err != nil {
		t.Fatal(err)
	}

	createPlan := func() (token string, phrase string) {
		t.Helper()
		res := client.Post(groupURL(libraryID, groupID)+"/plans", url.Values{"keeper_track_id": {strconv.FormatInt(keeperID, 10)}})
		res.AssertOK().AssertInertia("Library/Review")
		planToken := res.Prop[string]("plan.token")
		planPhrase := res.Prop[string]("plan.phrase")
		if planToken == "" || planPhrase == "" {
			t.Fatal("plan missing token or phrase")
		}
		return planToken, planPhrase
	}

	token, phrase := createPlan()
	review := client.Get(libraryURL(libraryID) + "/removals/" + token).AssertOK().AssertInertia("Library/Review")
	review.AssertProp("plan.token", token)
	review.AssertProp("plan.bulk", false)
	review.AssertProp("plan.phrase", "remove 1 file")
	review.AssertProp("plan.removalCount", 1)
	review.AssertProp("plan.totalBytes", removalTrack.Size)
	review.AssertProp("plan.trashRoot", filepath.Join(service.Root(), ".wavetwin", "trash"))
	if review.Prop[string]("plan.expiresAt") == "" {
		t.Fatal("plan expiresAt empty")
	}
	review.AssertPropCount("plan.groups", 1)
	review.AssertProp("plan.groups.0.title", analysis.Groups[0].Tracks[0].Filename)
	review.AssertProp("plan.groups.0.keeper.trackId", keeperID)
	review.AssertPropCount("plan.groups.0.removals", 1)
	review.AssertProp("plan.groups.0.removals.0.trackId", removalTrack.ID)
	review.AssertPropCount("plan.skipped", 0)
	review.AssertProp("unavailable", nil)
	review.AssertProp("failure", nil)

	wrong := client.Post(libraryURL(libraryID)+"/removals/"+token, url.Values{"phrase": {"not the phrase"}})
	wrong.AssertUnprocessable().AssertInertia("Library/Review")
	wrong.AssertProp("failure.code", "phrase_mismatch")
	if wrong.Prop[string]("failure.message") == "" {
		t.Fatal("failure message empty")
	}
	wrong.AssertProp("plan", nil)
	wrong.AssertProp("unavailable", nil)
	if _, err := os.Stat(removalPath); err != nil {
		t.Fatalf("rejected confirm must not move files: %v", err)
	}

	used := client.Get(libraryURL(libraryID) + "/removals/" + token).AssertOK().AssertInertia("Library/Review")
	used.AssertProp("plan", nil)
	used.AssertProp("unavailable.code", "plan_used")

	token, phrase = createPlan()
	confirmed := client.Post(libraryURL(libraryID)+"/removals/"+token, url.Values{"phrase": {phrase}})
	confirmed.AssertRedirect(libraryURL(libraryID)).AssertOK().AssertInertia("Library/Index")
	confirmed.AssertFlash("libraryNotice.type", "removed")
	confirmed.AssertFlash("libraryNotice.fileCount", 1)
	confirmed.AssertFlash("libraryNotice.totalBytes", removalTrack.Size)
	batchID := confirmed.Flash[string]("libraryNotice.batchId")
	if batchID == "" {
		t.Fatal("removed notice missing batchId")
	}
	confirmed.AssertPropCount("groups", 0)
	confirmed.AssertProp("overview.audioFiles", 2)
	confirmed.AssertProp("tabCounts.removed", 1)
	if _, err := os.Stat(removalPath); !os.IsNotExist(err) {
		t.Fatalf("removed file still exists: %v", err)
	}
	quarantinePath := filepath.Join(service.Root(), ".wavetwin", "trash", batchID, filepath.FromSlash(relativeRemoval))
	if _, err := os.Stat(quarantinePath); err != nil {
		t.Fatalf("quarantined file missing: %v", err)
	}

	removedPage := client.Get(libraryURL(libraryID) + "/removed").AssertOK().AssertInertia("Library/Removed")
	removedPage.AssertProp("trashRoot", filepath.Join(service.Root(), ".wavetwin", "trash"))
	removedPage.AssertPropCount("batches", 1)
	removedPage.AssertProp("batches.0.id", batchID)
	removedPage.AssertProp("batches.0.state", "quarantined")
	removedPage.AssertProp("batches.0.fileCount", 1)
	removedPage.AssertProp("batches.0.totalBytes", removalTrack.Size)
	keeper, _ := group.Keeper()
	removedPage.AssertProp("batches.0.keeperSummary", keeper.Filename)
	removedPage.AssertPropCount("batches.0.files", 1)
	removedPage.AssertProp("batches.0.files.0.filename", removalTrack.Filename)
	removedPage.AssertProp("tabCounts.removed", 1)

	if err := os.MkdirAll(filepath.Dir(removalPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(removalPath, []byte("conflict"), 0o644); err != nil {
		t.Fatal(err)
	}
	conflict := client.Post(libraryURL(libraryID)+"/batches/"+batchID+"/restore", url.Values{"from": {"removed"}})
	conflict.AssertRedirect(libraryURL(libraryID) + "/removed").AssertOK().AssertInertia("Library/Removed")
	conflict.AssertFlash("restoreResult.status", "conflict")
	conflict.AssertFlash("restoreResult.batchId", batchID)
	conflict.AssertFlash("restoreResult.conflicts.0", removalPath)
	if _, err := os.Stat(quarantinePath); err != nil {
		t.Fatalf("conflict moved quarantined file: %v", err)
	}
	if data, err := os.ReadFile(removalPath); err != nil || string(data) != "conflict" {
		t.Fatalf("conflict file changed: %q %v", data, err)
	}
	if err := os.Remove(removalPath); err != nil {
		t.Fatal(err)
	}

	restored := client.Post(libraryURL(libraryID)+"/batches/"+batchID+"/restore", url.Values{"from": {"removed"}})
	restored.AssertRedirect(libraryURL(libraryID) + "/removed").AssertOK().AssertInertia("Library/Removed")
	restored.AssertFlash("restoreResult.status", "restored")
	restored.AssertFlash("restoreResult.fileCount", 1)
	restored.AssertFlash("restoreResult.batchId", batchID)
	if _, err := os.Stat(removalPath); err != nil {
		t.Fatalf("restored file missing: %v", err)
	}
	removedAfter := client.Get(libraryURL(libraryID) + "/removed").AssertOK().AssertInertia("Library/Removed")
	removedAfter.AssertProp("batches.0.state", "restored")
	if removedAfter.Prop[string]("batches.0.restoredAt") == "" {
		t.Fatal("restoredAt empty")
	}
	removedAfter.AssertProp("tabCounts.removed", 0)

	// Restoring directly from the library success panel sets libraryNotice.
	currentAnalysis, err := service.Analysis()
	if err != nil || len(currentAnalysis.Groups) != 1 {
		t.Fatalf("analysis after restore: groups=%d err=%v", len(currentAnalysis.Groups), err)
	}
	nextGroup := currentAnalysis.Groups[0]
	nextKeeper := nextGroup.RecommendedKeeperID
	var nextRemovalPath string
	for _, track := range nextGroup.Tracks {
		if track.ID != nextKeeper {
			nextRemovalPath = track.Path
		}
	}
	planRes := client.Post(groupURL(libraryID, nextGroup.ID)+"/plans", url.Values{"keeper_track_id": {strconv.FormatInt(nextKeeper, 10)}})
	planRes.AssertOK().AssertInertia("Library/Review")
	nextToken := planRes.Prop[string]("plan.token")
	nextPhrase := planRes.Prop[string]("plan.phrase")
	nextConfirmed := client.Post(libraryURL(libraryID)+"/removals/"+nextToken, url.Values{"phrase": {nextPhrase}})
	nextConfirmed.AssertOK().AssertInertia("Library/Index")
	nextBatch := nextConfirmed.Flash[string]("libraryNotice.batchId")
	if nextBatch == "" {
		t.Fatal("second removal missing batchId")
	}
	if oldAudio := client.Get(fmt.Sprintf("/libraries/%s/tracks/%d/audio", libraryID, nextGroup.RecommendedKeeperID)); oldAudio.Status != http.StatusOK {
		t.Fatalf("keeper audio status = %d", oldAudio.Status)
	}

	if err := os.MkdirAll(filepath.Dir(nextRemovalPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nextRemovalPath, []byte("conflict"), 0o644); err != nil {
		t.Fatal(err)
	}
	fromLibraryConflict := client.Post(libraryURL(libraryID)+"/batches/"+nextBatch+"/restore", url.Values{"from": {"library"}})
	fromLibraryConflict.AssertRedirect(libraryURL(libraryID)).AssertOK().AssertInertia("Library/Index")
	fromLibraryConflict.AssertFlash("libraryNotice.type", "restored")
	fromLibraryConflict.AssertFlash("libraryNotice.status", "conflict")
	fromLibraryConflict.AssertFlash("libraryNotice.batchId", nextBatch)
	fromLibraryConflict.AssertFlash("libraryNotice.conflicts.0", nextRemovalPath)
	fromLibraryConflict.AssertFlash("libraryNotice.existingPaths.0", nextRemovalPath)
	if data, err := os.ReadFile(nextRemovalPath); err != nil || string(data) != "conflict" {
		t.Fatalf("conflict file changed on library restore: %q %v", data, err)
	}
	if err := os.Remove(nextRemovalPath); err != nil {
		t.Fatal(err)
	}

	fromLibrary := client.Post(libraryURL(libraryID)+"/batches/"+nextBatch+"/restore", url.Values{"from": {"library"}})
	fromLibrary.AssertRedirect(libraryURL(libraryID)).AssertOK().AssertInertia("Library/Index")
	fromLibrary.AssertFlash("libraryNotice.type", "restored")
	fromLibrary.AssertFlash("libraryNotice.status", "restored")
	fromLibrary.AssertFlash("libraryNotice.batchId", nextBatch)
	fromLibrary.AssertFlash("libraryNotice.fileCount", 1)
	if _, err := os.Stat(nextRemovalPath); err != nil {
		t.Fatalf("restored from library notice file missing: %v", err)
	}
}

func TestBulkRecommendedPlanReuseAndNoEligible(t *testing.T) {
	client := newLoggedInClient(t)
	root := twoGroupFixture(t)
	service, analysis := openScannedLibrary(t, client, root)
	if len(analysis.Groups) != 2 {
		t.Fatalf("groups = %d, want 2", len(analysis.Groups))
	}
	libraryID := service.ID()

	first := client.Get(libraryURL(libraryID) + "/removals/recommended").AssertOK().AssertInertia("Library/Review")
	first.AssertProp("plan.bulk", true)
	first.AssertPropCount("plan.groups", 2)
	first.AssertProp("plan.removalCount", 2)
	first.AssertProp("plan.phrase", "remove 2 files")
	first.AssertPropCount("plan.skipped", 0)
	token := first.Prop[string]("plan.token")
	if token == "" {
		t.Fatal("bulk plan token empty")
	}

	second := client.Get(libraryURL(libraryID) + "/removals/recommended").AssertOK().AssertInertia("Library/Review")
	second.AssertProp("plan.token", token)

	confirmed := client.Post(libraryURL(libraryID)+"/removals/"+token, url.Values{"phrase": {"remove 2 files"}})
	confirmed.AssertRedirect(libraryURL(libraryID)).AssertOK().AssertInertia("Library/Index")
	confirmed.AssertFlash("libraryNotice.type", "removed")
	confirmed.AssertFlash("libraryNotice.fileCount", 2)
	confirmed.AssertPropCount("groups", 0)
	confirmed.AssertProp("tabCounts.removed", 1)

	unavailable := client.Get(libraryURL(libraryID) + "/removals/recommended").AssertOK().AssertInertia("Library/Review")
	unavailable.AssertProp("plan", nil)
	unavailable.AssertProp("unavailable.code", "no_eligible")
	if unavailable.Prop[string]("unavailable.message") == "" {
		t.Fatal("no_eligible message empty")
	}
	unavailable.AssertProp("failure", nil)
}

func TestMissingPlanAndStaleRecoveryPage(t *testing.T) {
	client := newLoggedInClient(t)
	root := duplicateFixture(t)
	service, _ := openScannedLibrary(t, client, root)
	libraryID := service.ID()

	missing := client.Get(libraryURL(libraryID) + "/removals/missing-token").AssertOK().AssertInertia("Library/Review")
	missing.AssertProp("plan", nil)
	missing.AssertProp("unavailable.code", "plan_missing")

	// Confirm attempts on an unknown token also render a 422 failure state.
	unknownConfirm := client.Post(libraryURL(libraryID)+"/removals/missing-token", url.Values{"phrase": {"remove 1 file"}})
	unknownConfirm.AssertUnprocessable().AssertInertia("Library/Review")
	unknownConfirm.AssertProp("failure.code", "plan_missing")
	unknownConfirm.AssertProp("plan", nil)
	unknownConfirm.AssertProp("unavailable", nil)

	removed := client.Get(libraryURL(libraryID) + "/removed").AssertOK().AssertInertia("Library/Removed")
	removed.AssertPropCount("batches", 0)
}

func TestScanWhileRunningAndUnknownRestoreBatch(t *testing.T) {
	client := newLoggedInClient(t)
	root := filepath.Join(t.TempDir(), "music")
	for i := 0; i < 8; i++ {
		writeToneWAV(t, filepath.Join(root, fmt.Sprintf("copy-%02d.wav", i)), 4.0, 44100, 220.0)
	}
	manager, err := services.From(client.Context()).Libraries()
	if err != nil {
		t.Fatal(err)
	}
	service, _, err := manager.OpenLibrary(root)
	if err != nil {
		t.Fatal(err)
	}
	libraryID := service.ID()

	if err := service.StartScan(); err != nil {
		t.Fatal(err)
	}
	if !service.IsScanning() {
		t.Fatal("scan should be active before posting scan again")
	}
	res := client.Post(libraryURL(libraryID)+"/scan", url.Values{})
	res.AssertRedirect(libraryURL(libraryID)).AssertOK().AssertInertia("Library/Index")
	res.AssertFlash("toast.type", "info")
	res.AssertFlash("toast.message", "A scan is already running.")
	if err := service.WaitForScan(60 * time.Second); err != nil {
		t.Fatal(err)
	}

	unknownBatch := client.Post(libraryURL(libraryID)+"/batches/unknown-batch/restore", url.Values{"from": {"removed"}})
	unknownBatch.AssertRedirect(libraryURL(libraryID) + "/removed").AssertOK().AssertInertia("Library/Removed")
	unknownBatch.AssertFlash("restoreResult.status", "error")
	unknownBatch.AssertFlash("toast.type", "error")

	invalidBatch := client.Post(libraryURL(libraryID)+"/batches/bad..id/restore", url.Values{"from": {"library"}})
	invalidBatch.AssertRedirect(libraryURL(libraryID)).AssertOK().AssertInertia("Library/Index")
	invalidBatch.AssertFlash("libraryNotice.type", "restored")
	invalidBatch.AssertFlash("libraryNotice.status", "error")
}

var _ = time.Second
var _ = strings.TrimSpace

func TestConfirmCommitThenRaiseReturnsSuccessHTTP(t *testing.T) {
	cases := []struct {
		name string
		hook func() error
	}{
		{"error", func() error { return errors.New("commit raised after write") }},
		{"panic", func() error { panic("commit panic after write") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := newLoggedInClient(t)
			root := duplicateFixture(t)
			service, analysis := openScannedLibrary(t, client, root)
			libraryID := service.ID()
			group := analysis.Groups[0]
			keeperID := group.RecommendedKeeperID
			var removalTrack library.Track
			for _, track := range group.Tracks {
				if track.ID != keeperID {
					removalTrack = track
				}
			}
			if removalTrack.ID == 0 {
				t.Fatal("expected removable copy")
			}

			planRes := client.Post(groupURL(libraryID, group.ID)+"/plans", url.Values{
				"keeper_track_id": {strconv.FormatInt(keeperID, 10)},
			})
			planRes.AssertOK().AssertInertia("Library/Review")
			token := planRes.Prop[string]("plan.token")
			phrase := planRes.Prop[string]("plan.phrase")

			service.SetPostCommitHookForTests(tc.hook)
			confirmed := client.Post(libraryURL(libraryID)+"/removals/"+token, url.Values{"phrase": {phrase}})
			confirmed.AssertRedirect(libraryURL(libraryID)).AssertOK().AssertInertia("Library/Index")
			confirmed.AssertFlash("libraryNotice.type", "removed")
			confirmed.AssertFlash("libraryNotice.fileCount", 1)
			batchID := confirmed.Flash[string]("libraryNotice.batchId")
			if batchID == "" {
				t.Fatal("commit-then-raise success notice missing batchId")
			}
			if _, err := os.Stat(removalTrack.Path); !os.IsNotExist(err) {
				t.Fatalf("removed file still present after commit-then-raise: %v", err)
			}
			batch, err := service.GetTrashBatch(batchID)
			if err != nil || batch == nil || batch.State != "quarantined" {
				t.Fatalf("committed batch missing: batch=%+v err=%v", batch, err)
			}
		})
	}
}

func TestRestoreCommitThenRaiseReturnsSuccessHTTP(t *testing.T) {
	cases := []struct {
		name string
		hook func() error
	}{
		{"error", func() error { return errors.New("restore raised after write") }},
		{"panic", func() error { panic("restore panic after write") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := newLoggedInClient(t)
			root := duplicateFixture(t)
			service, analysis := openScannedLibrary(t, client, root)
			libraryID := service.ID()
			group := analysis.Groups[0]
			keeperID := group.RecommendedKeeperID
			var removalTrack library.Track
			for _, track := range group.Tracks {
				if track.ID != keeperID {
					removalTrack = track
				}
			}
			if removalTrack.ID == 0 {
				t.Fatal("expected removable copy")
			}

			planRes := client.Post(groupURL(libraryID, group.ID)+"/plans", url.Values{
				"keeper_track_id": {strconv.FormatInt(keeperID, 10)},
			})
			planRes.AssertOK().AssertInertia("Library/Review")
			token := planRes.Prop[string]("plan.token")
			phrase := planRes.Prop[string]("plan.phrase")
			confirmed := client.Post(libraryURL(libraryID)+"/removals/"+token, url.Values{"phrase": {phrase}})
			confirmed.AssertRedirect(libraryURL(libraryID))
			confirmed.AssertFlash("libraryNotice.type", "removed")
			batchID := confirmed.Flash[string]("libraryNotice.batchId")
			if batchID == "" {
				t.Fatal("removal notice missing batchId")
			}

			service.SetPostCommitHookForTests(tc.hook)
			restored := client.Post(libraryURL(libraryID)+"/batches/"+batchID+"/restore", url.Values{"from": {"removed"}})
			restored.AssertRedirect(libraryURL(libraryID) + "/removed").AssertOK().AssertInertia("Library/Removed")
			restored.AssertFlash("restoreResult.status", "restored")
			restored.AssertFlash("restoreResult.batchId", batchID)
			restored.AssertFlash("restoreResult.fileCount", 1)
			if _, err := os.Stat(removalTrack.Path); err != nil {
				t.Fatalf("restored file missing after commit-then-raise: %v", err)
			}
			batch, err := service.GetTrashBatch(batchID)
			if err != nil || batch == nil || batch.State != "restored" {
				t.Fatalf("committed restore batch state mismatch: batch=%+v err=%v", batch, err)
			}
		})
	}
}

func TestConfirmOnUnavailableRootConsumesTokenAndReturns422(t *testing.T) {
	client := newLoggedInClient(t)
	root := duplicateFixture(t)
	service, analysis := openScannedLibrary(t, client, root)
	libraryID := service.ID()
	group := analysis.Groups[0]
	keeperID := group.RecommendedKeeperID

	planRes := client.Post(groupURL(libraryID, group.ID)+"/plans", url.Values{
		"keeper_track_id": {strconv.FormatInt(keeperID, 10)},
	})
	planRes.AssertOK().AssertInertia("Library/Review")
	token := planRes.Prop[string]("plan.token")
	phrase := planRes.Prop[string]("plan.phrase")

	backup := service.Root() + "-unavailable"
	if err := os.Rename(service.Root(), backup); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Rename(backup, service.Root()) })

	failed := client.Post(libraryURL(libraryID)+"/removals/"+token, url.Values{"phrase": {phrase}})
	failed.AssertUnprocessable().AssertInertia("Library/Review")
	failed.AssertProp("plan", nil)
	failed.AssertProp("unavailable", nil)
	if code := failed.Prop[string]("failure.code"); code == "" {
		t.Fatal("confirm on unavailable root must return a mapped failure code")
	}
	if message := failed.Prop[string]("failure.message"); !strings.Contains(strings.ToLower(message), "moved") {
		t.Fatalf("confirm failure message should say files were not moved: %q", message)
	}
	if _, err := os.Stat(filepath.Join(backup, "originals", "keeper.wav")); err != nil {
		t.Fatalf("unavailable root check lost keeper file: %v", err)
	}

	if err := os.Rename(backup, service.Root()); err != nil {
		t.Fatal(err)
	}
	used := client.Get(libraryURL(libraryID) + "/removals/" + token).AssertOK().AssertInertia("Library/Review")
	used.AssertProp("plan", nil)
	used.AssertProp("unavailable.code", "plan_used")
	if message := strings.ToLower(used.Prop[string]("unavailable.message")); strings.Contains(message, "no files were moved") || strings.Contains(message, "nothing was moved") {
		t.Fatalf("plan_used unavailable message falsely claims files were not moved: %q", message)
	}
	again := client.Post(libraryURL(libraryID)+"/removals/"+token, url.Values{"phrase": {phrase}})
	again.AssertUnprocessable().AssertInertia("Library/Review")
	again.AssertProp("failure.code", "plan_used")
	if message := strings.ToLower(again.Prop[string]("failure.message")); strings.Contains(message, "no files were moved") || strings.Contains(message, "nothing was moved") {
		t.Fatalf("plan_used failure message falsely claims files were not moved: %q", message)
	}
}

func TestRestoreConflictPayloadSeparatesExistingPathsFromMissingFile(t *testing.T) {
	client := newLoggedInClient(t)
	root := duplicateFixture(t)
	service, analysis := openScannedLibrary(t, client, root)
	libraryID := service.ID()
	group := analysis.Groups[0]
	planRes := client.Post(groupURL(libraryID, group.ID)+"/plans", url.Values{
		"keeper_track_id": {strconv.FormatInt(group.RecommendedKeeperID, 10)},
	})
	planRes.AssertOK().AssertInertia("Library/Review")
	token := planRes.Prop[string]("plan.token")
	phrase := planRes.Prop[string]("plan.phrase")
	confirmed := client.Post(libraryURL(libraryID)+"/removals/"+token, url.Values{"phrase": {phrase}})
	confirmed.AssertRedirect(libraryURL(libraryID))
	batchID := confirmed.Flash[string]("libraryNotice.batchId")
	if batchID == "" {
		t.Fatal("missing batch id")
	}
	batch, err := service.GetTrashBatch(batchID)
	if err != nil || batch == nil || len(batch.Entries) != 1 {
		t.Fatalf("unexpected batch: %+v err=%v", batch, err)
	}
	entry := batch.Entries[0]
	removalPath := entry.OriginalPath
	if err := os.MkdirAll(filepath.Dir(removalPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(removalPath, []byte("existing"), 0o644); err != nil {
		t.Fatal(err)
	}

	conflict := client.Post(libraryURL(libraryID)+"/batches/"+batchID+"/restore", url.Values{"from": {"removed"}})
	conflict.AssertRedirect(libraryURL(libraryID) + "/removed").AssertOK().AssertInertia("Library/Removed")
	conflict.AssertFlash("restoreResult.status", "conflict")
	conflict.AssertFlash("restoreResult.existingPaths.0", removalPath)
	conflict.AssertFlash("restoreResult.conflicts.0", removalPath)
	conflict.AssertFlash("restoreResult.message", "Cannot restore this batch. Nothing was moved.")
	if err := os.Remove(removalPath); err != nil {
		t.Fatal(err)
	}

	quarantinePath := filepath.Join(service.Root(), ".wavetwin", "trash", batchID, filepath.FromSlash(entry.RelativePath))
	if err := os.Remove(quarantinePath); err != nil {
		t.Fatal(err)
	}
	missing := client.Post(libraryURL(libraryID)+"/batches/"+batchID+"/restore", url.Values{"from": {"removed"}})
	missing.AssertRedirect(libraryURL(libraryID) + "/removed").AssertOK().AssertInertia("Library/Removed")
	missing.AssertFlash("restoreResult.status", "conflict")
	missing.AssertFlashMissing("restoreResult.existingPaths.0")
	missing.AssertFlash("restoreResult.conflicts.0", "Quarantined file is missing: "+quarantinePath)
	missing.AssertFlash("restoreResult.message", "Cannot restore this batch. Nothing was moved.")
}

func TestQuarantinedMissingFileWarningReachesLibraryPage(t *testing.T) {
	dataDir := t.TempDir()
	client := tests.New(t, laraveltest.Env(map[string]string{"WAVETWIN_DATA_DIR": dataDir}))
	login(t, client)
	root := duplicateFixture(t)
	service, analysis := openScannedLibrary(t, client, root)
	libraryID := service.ID()
	group := analysis.Groups[0]
	keeperID := group.RecommendedKeeperID

	planRes := client.Post(groupURL(libraryID, group.ID)+"/plans", url.Values{
		"keeper_track_id": {strconv.FormatInt(keeperID, 10)},
	})
	planRes.AssertOK().AssertInertia("Library/Review")
	token := planRes.Prop[string]("plan.token")
	phrase := planRes.Prop[string]("plan.phrase")
	confirmed := client.Post(libraryURL(libraryID)+"/removals/"+token, url.Values{"phrase": {phrase}})
	confirmed.AssertRedirect(libraryURL(libraryID))
	batchID := confirmed.Flash[string]("libraryNotice.batchId")
	if batchID == "" {
		t.Fatal("removal notice missing batchId")
	}
	batchDir := filepath.Join(service.Root(), ".wavetwin", "trash", batchID)
	var quarantined string
	err := filepath.Walk(batchDir, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if info.IsDir() || info.Name() == "manifest.json" {
			return nil
		}
		quarantined = path
		return nil
	})
	if err != nil || quarantined == "" {
		t.Fatalf("could not locate quarantined file: %q %v", quarantined, err)
	}
	if err := os.Remove(quarantined); err != nil {
		t.Fatal(err)
	}

	fresh := tests.New(t, laraveltest.Env(map[string]string{"WAVETWIN_DATA_DIR": dataDir}))
	login(t, fresh)
	index := fresh.Get(libraryURL(libraryID)).AssertOK().AssertInertia("Library/Index")
	if !strings.Contains(index.Body, "Quarantined file is missing") {
		t.Fatalf("library page did not surface recovery warning: %s", index.Body)
	}
}
