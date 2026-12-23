package library

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"app/audio"
)

// Service is the authoritative runtime service for one library. Short-lived
// locks guard in-memory state while a separate operation lock serializes
// destructive mutations and scan starts.
type Service struct {
	libraryID string
	root      string
	db        Store
	manager   *Manager
	clock     func() time.Time
	planTTL   time.Duration

	mu           sync.Mutex
	opMu         sync.Mutex
	rootIdentity RootIdentity

	plans        map[string]*RemovalPlan
	expiredPlans map[string]time.Time
	usedPlans    map[string]time.Time

	analysisCache *AnalysisResult

	scanActive   bool
	scanDone     chan struct{}
	scanProgress ScanProgress
	scanWarnings []string
	lastOutcome  *ScanOutcome

	mutationActive bool
	forgotten      bool

	reconcileWarnings []string

	// Test seams (nil in production).
	verifyRootFn       func() (RootIdentity, error)
	beforeValidatePlan func()
	postCommitHook     func() error
}

// SetPostCommitHookForTests installs a hook that runs immediately after a
// quarantine or restore database commit persists, so integration tests can
// simulate a commit-then-raise failure. Pass nil to clear it.
func (s *Service) SetPostCommitHookForTests(hook func() error) {
	s.mu.Lock()
	s.postCommitHook = hook
	s.mu.Unlock()
}

func defaultServiceClock() time.Time { return time.Now() }

func newService(libraryID string, root string, db Store, manager *Manager, clock func() time.Time) (*Service, error) {
	if clock == nil {
		clock = defaultServiceClock
	}
	identity, err := VerifyLibraryRoot(root, nil)
	if err != nil {
		return nil, err
	}
	service := &Service{
		libraryID:         libraryID,
		root:              root,
		db:                db,
		manager:           manager,
		clock:             clock,
		planTTL:           900 * time.Second,
		rootIdentity:      identity,
		plans:             map[string]*RemovalPlan{},
		expiredPlans:      map[string]time.Time{},
		usedPlans:         map[string]time.Time{},
		scanProgress:      ScanProgress{Phase: ScanPhaseIdle},
		scanWarnings:      []string{},
		reconcileWarnings: []string{},
	}
	_, reconcileErr := service.reconcileTrashState()
	if reconcileErr != nil {
		message := "Could not reconcile quarantine: " + reconcileErr.Error()
		service.mu.Lock()
		service.reconcileWarnings = []string{message}
		service.mu.Unlock()
		log.Printf("Could not reconcile quarantine for library %s: %v", libraryID, reconcileErr)
	}
	return service, nil
}

func (s *Service) now() time.Time {
	if s.clock == nil {
		return time.Now()
	}
	return s.clock()
}

// ID returns the library id.
func (s *Service) ID() string { return s.libraryID }

// LibraryID returns the library id (alias of ID).
func (s *Service) LibraryID() string { return s.libraryID }

// Root returns the resolved library root path.
func (s *Service) Root() string { return s.root }

// RootIdentity returns the captured root device/inode identity.
func (s *Service) RootIdentity() RootIdentity { return s.rootIdentity }

func (s *Service) verifyRoot() (RootIdentity, error) {
	if s.verifyRootFn != nil {
		return s.verifyRootFn()
	}
	return VerifyLibraryRoot(s.root, &s.rootIdentity)
}

func (s *Service) reconcileTrashState() (bool, error) {
	warnings, unresolved, err := ReconcileTrashBatchesDetailed(s.root, s.db, &s.rootIdentity)
	if err != nil {
		return false, err
	}
	s.mu.Lock()
	s.reconcileWarnings = append([]string{}, warnings...)
	s.mu.Unlock()
	for _, warning := range warnings {
		log.Printf("Quarantine reconciliation for %s: %s", s.libraryID, warning)
	}
	return unresolved, nil
}

// ReconcileWarnings returns reconciliation warnings from startup/scan.
func (s *Service) ReconcileWarnings() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.reconcileWarnings...)
}

func (s *Service) beginForget() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.scanActive {
		return scanInProgressError("Cannot forget a library while a scan is running.")
	}
	if s.mutationActive {
		return scanInProgressError("Cannot forget a library while a removal, restore or change is running.")
	}
	s.forgotten = true
	return nil
}

func (s *Service) cancelForget() {
	s.mu.Lock()
	s.forgotten = false
	s.mu.Unlock()
}

// --- Scanning ---

// IsScanning reports whether a scan is currently active.
func (s *Service) IsScanning() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.scanActive
}

// ScanStatus returns the latest progress snapshot.
func (s *Service) ScanStatus() ScanProgress {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.scanProgress
}

// ScanProgress is an alias of ScanStatus.
func (s *Service) ScanProgress() ScanProgress { return s.ScanStatus() }

// ScanWarnings returns discovery warnings from the latest completed scan.
func (s *Service) ScanWarnings() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.scanWarnings...)
}

// LastScanOutcome returns the outcome of the most recent successful scan.
func (s *Service) LastScanOutcome() *ScanOutcome {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastOutcome == nil {
		return nil
	}
	copyOutcome := *s.lastOutcome
	return &copyOutcome
}

// StartScan starts a background scan. Only one scan per library may run.
func (s *Service) StartScan() error {
	s.opMu.Lock()
	s.mu.Lock()
	if s.forgotten {
		s.mu.Unlock()
		s.opMu.Unlock()
		return libraryError("This library has been forgotten.")
	}
	if s.mutationActive {
		s.mu.Unlock()
		s.opMu.Unlock()
		return scanInProgressError("Another library operation is running. Wait for it to finish first.")
	}
	if s.scanActive {
		s.mu.Unlock()
		s.opMu.Unlock()
		return scanInProgressError("A scan is already running for this library.")
	}
	s.scanActive = true
	s.mu.Unlock()
	if _, err := s.verifyRoot(); err != nil {
		s.mu.Lock()
		s.scanActive = false
		s.scanDone = nil
		s.mu.Unlock()
		s.opMu.Unlock()
		return libraryError(err.Error())
	}
	s.mu.Lock()
	if s.forgotten {
		s.scanActive = false
		s.scanDone = nil
		s.mu.Unlock()
		s.opMu.Unlock()
		return libraryError("This library has been forgotten.")
	}
	s.scanProgress = ScanProgress{Phase: ScanPhaseDiscovering, UpdatedAt: s.now()}
	s.scanWarnings = []string{}
	done := make(chan struct{})
	s.scanDone = done
	s.mu.Unlock()
	s.opMu.Unlock()
	go func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				log.Printf("Scan goroutine panicked for library %s: %v", s.libraryID, recovered)
			}
		}()
		s.runScan()
	}()
	return nil
}

// WaitForScan waits for the active scan goroutine to finish.
func (s *Service) WaitForScan(timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 300 * time.Second
	}
	deadlineTimer := time.NewTimer(timeout)
	defer deadlineTimer.Stop()
	for {
		s.mu.Lock()
		done := s.scanDone
		active := s.scanActive
		s.mu.Unlock()
		if done == nil {
			if !active {
				return nil
			}
			select {
			case <-deadlineTimer.C:
				return libraryError("Timed out while waiting for the scan to finish.")
			case <-time.After(10 * time.Millisecond):
				continue
			}
		}
		select {
		case <-done:
			return nil
		case <-deadlineTimer.C:
			return libraryError("Timed out while waiting for the scan to finish.")
		}
	}
}

func (s *Service) setProgress(progress ScanProgress) {
	s.mu.Lock()
	if s.scanActive {
		s.scanProgress = progress
	}
	s.mu.Unlock()
}

func (s *Service) updateSummaryBestEffort(groupCount *int) {
	if s.manager == nil {
		return
	}
	trackCount, err := s.db.CountTracks()
	if err != nil {
		log.Printf("Could not count tracks for library summary: %v", err)
		return
	}
	groups := 0
	if groupCount == nil {
		analysis, err := s.Analysis()
		if err != nil {
			log.Printf("Could not count groups for library summary: %v", err)
			return
		}
		groups = len(analysis.Groups)
	} else {
		groups = *groupCount
	}
	s.manager.updateSummary(s.libraryID, trackCount, groups, nil)
}

func panicMessage(recovered any) string {
	if err, ok := recovered.(error); ok {
		text := err.Error()
		if text != "" {
			return text
		}
	}
	if text, ok := recovered.(string); ok {
		if text != "" {
			return text
		}
	}
	return fmt.Sprintf("%T", recovered)
}

func (s *Service) finishScanStateLocked() {
	if s.scanDone != nil {
		close(s.scanDone)
		s.scanDone = nil
	}
	s.scanActive = false
}

func (s *Service) runScan() {
	defer func() {
		if recovered := recover(); recovered != nil {
			message := panicMessage(recovered)
			s.mu.Lock()
			s.scanProgress = ScanProgress{Phase: ScanPhaseFailed, Message: message, UpdatedAt: s.now()}
			s.analysisCache = nil
			s.finishScanStateLocked()
			s.mu.Unlock()
			panic(recovered)
		}
	}()
	unresolved, err := s.reconcileTrashState()
	if err != nil {
		message := "Could not reconcile quarantine before scanning: " + err.Error()
		s.mu.Lock()
		s.reconcileWarnings = []string{message}
		s.mu.Unlock()
		s.failScan(message)
		return
	}
	if unresolved {
		s.mu.Lock()
		warnings := append([]string{}, s.reconcileWarnings...)
		s.mu.Unlock()
		detail := ""
		if len(warnings) > 0 {
			detail = " First warning: " + warnings[0]
		}
		message := "Scan aborted because quarantine recovery is still pending. Resolve the recovery warnings before scanning." + detail
		s.failScan(message)
		return
	}
	outcome, err := runScanHook(s.db, s.root, s.setProgress, &s.rootIdentity)
	if err != nil {
		s.failScan(err.Error())
		return
	}
	finishedAt := NowISO(s.now())
	analysisCopy := outcome.Analysis
	outcomeCopy := outcome
	s.mu.Lock()
	s.analysisCache = &analysisCopy
	s.lastOutcome = &outcomeCopy
	s.scanWarnings = append([]string{}, outcome.DiscoveryErrors...)
	s.scanProgress = ScanProgress{
		Phase:     ScanPhaseDone,
		Completed: outcome.Processed,
		Total:     outcome.Processed,
		UpdatedAt: s.now(),
	}
	s.mu.Unlock()
	trackCount, countErr := s.db.CountTracks()
	if countErr != nil {
		log.Printf("Could not count tracks after scan: %v", countErr)
		trackCount = 0
	}
	if s.manager != nil {
		s.manager.updateSummary(s.libraryID, trackCount, len(outcome.Analysis.Groups), &finishedAt)
	}
	s.mu.Lock()
	s.finishScanStateLocked()
	s.mu.Unlock()
}

func (s *Service) failScan(message string) {
	s.mu.Lock()
	s.scanProgress = ScanProgress{Phase: ScanPhaseFailed, Message: message, UpdatedAt: s.now()}
	s.analysisCache = nil
	s.mu.Unlock()
	log.Printf("Scan failed for library %s: %s", s.libraryID, message)
	refreshed, err := analyzeDatabase(s.db)
	if err == nil {
		s.mu.Lock()
		if s.analysisCache == nil {
			s.analysisCache = &refreshed
		}
		s.mu.Unlock()
		groupCount := len(refreshed.Groups)
		s.updateSummaryBestEffort(&groupCount)
	} else {
		log.Printf("Could not refresh analysis after failed scan for %s: %v", s.libraryID, err)
	}
	s.mu.Lock()
	s.finishScanStateLocked()
	s.mu.Unlock()
}

// --- Analysis and reads ---

// Analysis returns current duplicate analysis, reusing the cache until data changes.
func (s *Service) Analysis() (AnalysisResult, error) {
	s.mu.Lock()
	if s.analysisCache != nil {
		result := *s.analysisCache
		s.mu.Unlock()
		return result, nil
	}
	s.mu.Unlock()
	analysis, err := analyzeDatabase(s.db)
	if err != nil {
		return AnalysisResult{}, err
	}
	s.mu.Lock()
	if s.analysisCache == nil {
		copied := analysis
		s.analysisCache = &copied
	}
	result := *s.analysisCache
	s.mu.Unlock()
	return result, nil
}

func (s *Service) storeAnalysisCache(analysis AnalysisResult) {
	s.mu.Lock()
	copied := analysis
	s.analysisCache = &copied
	s.mu.Unlock()
}

func (s *Service) invalidateCache() {
	s.mu.Lock()
	s.analysisCache = nil
	s.mu.Unlock()
}

func (s *Service) refreshAnalysisAfterCommit() {
	s.invalidateCache()
	analysis, err := analyzeDatabase(s.db)
	if err != nil {
		log.Printf("Could not refresh analysis after commit for %s: %v", s.libraryID, err)
		return
	}
	s.storeAnalysisCache(analysis)
	groupCount := len(analysis.Groups)
	s.updateSummaryBestEffort(&groupCount)
}

// TrackCount returns the number of tracks recorded in the library.
func (s *Service) TrackCount() (int, error) { return s.db.CountTracks() }

// FailedTracks returns tracks whose processing failed.
func (s *Service) FailedTracks() ([]Track, error) { return s.db.FailedTracks() }

// GetTrack returns a current track by id, or nil.
func (s *Service) GetTrack(trackID int64) (*Track, error) { return s.db.GetTrack(trackID) }

// AudioFileFor returns the validated path of a current track for streaming.
func (s *Service) AudioFileFor(trackID int64) (string, error) {
	track, err := s.db.GetTrack(trackID)
	if err != nil {
		return "", err
	}
	if track == nil {
		return "", newError(CodeTrackNotFound, "Audio file not found.")
	}
	snapshot, err := InspectFileUnderRoot(s.root, track.Path, &s.rootIdentity)
	if err != nil {
		return "", err
	}
	return snapshot.Path, nil
}

// OpenAudioFile opens a validated regular non-symlink track file for streaming.
func (s *Service) OpenAudioFile(trackID int64) (*os.File, FileSnapshot, error) {
	track, err := s.db.GetTrack(trackID)
	if err != nil {
		return nil, FileSnapshot{}, err
	}
	if track == nil {
		return nil, FileSnapshot{}, newError(CodeTrackNotFound, "Audio file not found.")
	}
	return OpenVerifiedFile(s.root, track.Path, &s.rootIdentity)
}

// GetTrashBatch returns one quarantine batch, or nil.
func (s *Service) GetTrashBatch(batchID string) (*TrashBatch, error) {
	return s.db.GetTrashBatch(batchID)
}

// ListTrashBatches returns quarantine batches newest first.
func (s *Service) ListTrashBatches() ([]TrashBatch, error) {
	return s.db.ListTrashBatches()
}

// --- Mutation locking ---

func (s *Service) beginMutation(scanMessage string) error {
	s.opMu.Lock()
	s.mu.Lock()
	if s.forgotten {
		s.mu.Unlock()
		s.opMu.Unlock()
		return libraryError("This library has been forgotten.")
	}
	if s.scanActive {
		s.mu.Unlock()
		s.opMu.Unlock()
		return scanInProgressError(scanMessage)
	}
	s.mutationActive = true
	s.mu.Unlock()
	return nil
}

func (s *Service) endMutation() {
	s.mu.Lock()
	s.mutationActive = false
	s.mu.Unlock()
	s.opMu.Unlock()
}

// --- False positives ---

// MarkGroupFalsePositive marks every intra-group pair excluded.
func (s *Service) MarkGroupFalsePositive(groupID string) (int, error) {
	if err := s.beginMutation("A scan is running. Wait for it to finish before marking false positives."); err != nil {
		return 0, err
	}
	defer s.endMutation()
	analysis, err := analyzeDatabase(s.db)
	if err != nil {
		return 0, err
	}
	s.storeAnalysisCache(analysis)
	group := analysis.FindGroup(groupID)
	if group == nil {
		return 0, newError(CodeGroupNotFound, "This duplicate group is no longer current. Reload the library to see the latest duplicates.")
	}
	pairs := make([][2]int64, 0)
	for i := 0; i < len(group.MemberIDs); i++ {
		for j := i + 1; j < len(group.MemberIDs); j++ {
			pairs = append(pairs, [2]int64{group.MemberIDs[i], group.MemberIDs[j]})
		}
	}
	inserted, err := s.db.AddFalsePositives(pairs, NowISO(s.now()))
	if err != nil {
		return 0, err
	}
	s.refreshAnalysisAfterCommit()
	return inserted, nil
}

// UnmarkFalsePositive removes one excluded pair and reports whether it existed.
func (s *Service) UnmarkFalsePositive(trackA, trackB int64) (bool, error) {
	if err := s.beginMutation("A scan is running. Wait for it to finish before changing false positives."); err != nil {
		return false, err
	}
	defer s.endMutation()
	removed, err := s.db.RemoveFalsePositive(trackA, trackB)
	if err != nil {
		return false, err
	}
	if removed {
		s.refreshAnalysisAfterCommit()
	}
	return removed, nil
}

// ListFalsePositives returns excluded pairs with computed similarity.
func (s *Service) ListFalsePositives() ([]FalsePositiveRecord, error) {
	stored, err := s.db.ListFalsePositives()
	if err != nil {
		return nil, err
	}
	records := make([]FalsePositiveRecord, 0, len(stored))
	for _, record := range stored {
		records = append(records, FalsePositiveRecord{
			First:        record.First,
			Second:       record.Second,
			Similarity:   fingerprintSimilarity(record.First.Fingerprint, record.Second.Fingerprint),
			DurationDiff: absFloat(record.First.Duration - record.Second.Duration),
			CreatedAt:    record.CreatedAt,
		})
	}
	return records, nil
}

func absFloat(value float64) float64 {
	if value < 0 {
		return -value
	}
	return value
}

// --- Plans ---

type removalWork struct {
	snapshot RemovalSnapshot
	track    Track
	initial  FileSnapshot
}

type groupWork struct {
	planGroup PlanGroup
	keeper    Track
	removals  []removalWork
}

type verifiedRemoval struct {
	snapshot       RemovalSnapshot
	track          Track
	fingerprint    []int64
	fpcalcDuration float64
	metadata       *audio.Metadata
	fileSnapshot   FileSnapshot
}

type verifiedGroup struct {
	planGroup      PlanGroup
	keeper         Track
	keeperSnapshot FileSnapshot
	removals       []verifiedRemoval
}

func (s *Service) purgeExpiredPlansLocked(now time.Time) {
	for token, plan := range s.plans {
		if !now.Before(plan.ExpiresAt) {
			delete(s.plans, token)
			s.expiredPlans[token] = now
		}
	}
	for token, seen := range s.expiredPlans {
		if now.Sub(seen) > 24*time.Hour {
			delete(s.expiredPlans, token)
		}
	}
	for token, seen := range s.usedPlans {
		if now.Sub(seen) > 24*time.Hour {
			delete(s.usedPlans, token)
		}
	}
}

func (s *Service) invalidateBulkPlansLocked() {
	for token, plan := range s.plans {
		if plan.Bulk {
			delete(s.plans, token)
		}
	}
}

func (s *Service) newPlanTokenLocked() (string, error) {
	for attempts := 0; attempts < 100; attempts++ {
		buffer := make([]byte, 24)
		if _, err := rand.Read(buffer); err != nil {
			return "", wrapError(CodeIOError, "Could not create a removal review token.", err)
		}
		token := base64.RawURLEncoding.EncodeToString(buffer)
		if _, ok := s.plans[token]; ok {
			continue
		}
		if _, ok := s.usedPlans[token]; ok {
			continue
		}
		if _, ok := s.expiredPlans[token]; ok {
			continue
		}
		return token, nil
	}
	return "", newError(CodeIOError, "Could not create a removal review token.")
}

func (s *Service) snapshotPlanGroupLocked(analysis AnalysisResult, group DuplicateGroup, keeper Track) (PlanGroup, error) {
	removals, reason := KeeperRemovalMembers(analysis, group, keeper.ID)
	if removals == nil || reason != "" {
		if reason == "" {
			reason = "This group cannot be removed safely."
		}
		return PlanGroup{}, newError(CodeRemovalNotAllowed, reason)
	}
	keeperSnapshot, err := InspectFileUnderRoot(s.root, keeper.Path, &s.rootIdentity)
	if err != nil {
		return PlanGroup{}, wrapError(CodeRemovalNotAllowed, fmt.Sprintf("This group cannot be removed because a file is unavailable or unsafe: %s", err.Error()), err)
	}
	removalSnapshots := make([]RemovalSnapshot, 0, len(removals))
	for _, track := range removals {
		snapshot, err := InspectFileUnderRoot(s.root, track.Path, &s.rootIdentity)
		if err != nil {
			return PlanGroup{}, wrapError(CodeRemovalNotAllowed, fmt.Sprintf("This group cannot be removed because a file is unavailable or unsafe: %s", err.Error()), err)
		}
		removalSnapshots = append(removalSnapshots, RemovalSnapshot{
			TrackID: track.ID,
			Path:    track.Path,
			Size:    snapshot.Size,
			Mtime:   snapshot.Mtime,
		})
	}
	return PlanGroup{
		GroupID:        group.ID,
		MemberIDs:      append([]int64{}, group.MemberIDs...),
		KeeperID:       keeper.ID,
		KeeperPath:     keeper.Path,
		KeeperFilename: keeper.Filename,
		KeeperSize:     keeperSnapshot.Size,
		KeeperMtime:    keeperSnapshot.Mtime,
		Removals:       removalSnapshots,
	}, nil
}

func (s *Service) calculateBulkEligibility(analysis AnalysisResult) BulkEligibility {
	results := make([]BulkGroupEligibility, 0, len(analysis.Groups))
	for _, group := range analysis.Groups {
		keeper, ok := group.Keeper()
		if !ok {
			results = append(results, BulkGroupEligibility{
				Group:    group,
				Eligible: false,
				Reason:   "This group has no recommended keeper.",
			})
			continue
		}
		removals, reason := KeeperRemovalMembers(analysis, group, keeper.ID)
		if removals == nil || reason != "" {
			if reason == "" {
				reason = "This group cannot be removed safely."
			}
			results = append(results, BulkGroupEligibility{Group: group, Keeper: keeper, Eligible: false, Reason: reason})
			continue
		}
		planGroup, err := s.snapshotPlanGroupLocked(analysis, group, keeper)
		if err != nil {
			results = append(results, BulkGroupEligibility{Group: group, Keeper: keeper, Eligible: false, Reason: err.Error()})
			continue
		}
		groupCopy := planGroup
		results = append(results, BulkGroupEligibility{
			Group:     group,
			Keeper:    keeper,
			Eligible:  true,
			Reason:    "",
			PlanGroup: &groupCopy,
		})
	}
	return BulkEligibility{Groups: results}
}

// BulkEligibility returns snapshot-aware bulk eligibility for every current group.
func (s *Service) BulkEligibility() (BulkEligibility, error) {
	analysis, err := s.Analysis()
	if err != nil {
		return BulkEligibility{}, err
	}
	return s.calculateBulkEligibility(analysis), nil
}

// CreateGroupPlan creates a single-use plan to quarantine every other copy.
func (s *Service) CreateGroupPlan(groupID string, keeperTrackID int64) (*RemovalPlan, error) {
	if err := s.beginMutation("A scan is running. Wait for it to finish before removing files."); err != nil {
		return nil, err
	}
	defer s.endMutation()
	now := s.now()
	s.mu.Lock()
	s.purgeExpiredPlansLocked(now)
	s.mu.Unlock()
	analysis, err := analyzeDatabase(s.db)
	if err != nil {
		return nil, err
	}
	s.storeAnalysisCache(analysis)
	group := analysis.FindGroup(groupID)
	if group == nil {
		return nil, newError(CodeGroupNotFound, "This duplicate group is no longer current. Reload the library to see the latest duplicates.")
	}
	keeper := group.Track(keeperTrackID)
	if keeper == nil {
		return nil, newError(CodeRemovalNotAllowed, "Choose one of the copies in this group as the keeper.")
	}
	planGroup, err := s.snapshotPlanGroupLocked(analysis, *group, *keeper)
	if err != nil {
		return nil, err
	}
	count := len(planGroup.Removals)
	now = s.now()
	s.mu.Lock()
	token, err := s.newPlanTokenLocked()
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	plan := &RemovalPlan{
		Token:     token,
		LibraryID: s.libraryID,
		Groups:    []PlanGroup{planGroup},
		Phrase:    RemovalPhrase(count),
		CreatedAt: now,
		ExpiresAt: now.Add(s.planTTL),
		Bulk:      false,
	}
	s.plans[token] = plan
	copied := *plan
	s.mu.Unlock()
	return &copied, nil
}

// PlanGroupRemoval is an alias of CreateGroupPlan.
func (s *Service) PlanGroupRemoval(groupID string, keeperTrackID int64) (*RemovalPlan, error) {
	return s.CreateGroupPlan(groupID, keeperTrackID)
}

func (s *Service) noEligibleError(eligibility BulkEligibility) error {
	message := "No groups are eligible for one-step removal. Each group needs a recommended keeper that directly matches every other copy and all files must be available."
	skipped := eligibility.Skipped()
	if len(skipped) > 0 && skipped[0].Reason != "" {
		message += " Example: " + skipped[0].Reason
	}
	return newError(CodeNoEligible, message)
}

func (s *Service) buildBulkPlanLocked(eligibility BulkEligibility) (*RemovalPlan, error) {
	planGroups := make([]PlanGroup, 0)
	for _, item := range eligibility.Eligible() {
		if item.PlanGroup != nil {
			planGroups = append(planGroups, *item.PlanGroup)
		}
	}
	count := 0
	for _, group := range planGroups {
		count += len(group.Removals)
	}
	now := s.now()
	token, err := s.newPlanTokenLocked()
	if err != nil {
		return nil, err
	}
	plan := &RemovalPlan{
		Token:     token,
		LibraryID: s.libraryID,
		Groups:    planGroups,
		Phrase:    RemovalPhrase(count),
		CreatedAt: now,
		ExpiresAt: now.Add(s.planTTL),
		Bulk:      true,
	}
	s.plans[token] = plan
	copied := *plan
	return &copied, nil
}

// CreateBulkPlan creates a plan for all currently eligible groups and
// invalidates any prior bulk plans.
func (s *Service) CreateBulkPlan() (*RemovalPlan, error) {
	if err := s.beginMutation("A scan is running. Wait for it to finish before removing files."); err != nil {
		return nil, err
	}
	defer s.endMutation()
	now := s.now()
	s.mu.Lock()
	s.purgeExpiredPlansLocked(now)
	s.mu.Unlock()
	analysis, err := analyzeDatabase(s.db)
	if err != nil {
		return nil, err
	}
	s.storeAnalysisCache(analysis)
	eligibility := s.calculateBulkEligibility(analysis)
	if len(eligibility.Eligible()) == 0 {
		return nil, s.noEligibleError(eligibility)
	}
	s.mu.Lock()
	s.invalidateBulkPlansLocked()
	plan, err := s.buildBulkPlanLocked(eligibility)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return plan, nil
}

func planGroupsEqual(first, second []PlanGroup) bool {
	if len(first) != len(second) {
		return false
	}
	for i := range first {
		a, b := first[i], second[i]
		if a.GroupID != b.GroupID || a.KeeperID != b.KeeperID || a.KeeperPath != b.KeeperPath ||
			a.KeeperFilename != b.KeeperFilename || a.KeeperSize != b.KeeperSize || a.KeeperMtime != b.KeeperMtime {
			return false
		}
		if len(a.MemberIDs) != len(b.MemberIDs) {
			return false
		}
		for j := range a.MemberIDs {
			if a.MemberIDs[j] != b.MemberIDs[j] {
				return false
			}
		}
		if len(a.Removals) != len(b.Removals) {
			return false
		}
		for j := range a.Removals {
			if a.Removals[j] != b.Removals[j] {
				return false
			}
		}
	}
	return true
}

// GetOrCreateBulkPlan returns an active matching bulk plan without
// accumulating tokens. Prior bulk plans are invalidated before creating one.
func (s *Service) GetOrCreateBulkPlan() (*RemovalPlan, error) {
	if err := s.beginMutation("A scan is running. Wait for it to finish before removing files."); err != nil {
		return nil, err
	}
	defer s.endMutation()
	now := s.now()
	s.mu.Lock()
	s.purgeExpiredPlansLocked(now)
	s.mu.Unlock()
	analysis, err := analyzeDatabase(s.db)
	if err != nil {
		return nil, err
	}
	s.storeAnalysisCache(analysis)
	eligibility := s.calculateBulkEligibility(analysis)
	if len(eligibility.Eligible()) == 0 {
		return nil, s.noEligibleError(eligibility)
	}
	planGroups := make([]PlanGroup, 0)
	for _, item := range eligibility.Eligible() {
		if item.PlanGroup != nil {
			planGroups = append(planGroups, *item.PlanGroup)
		}
	}
	now = s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, plan := range s.plans {
		if plan.Bulk && now.Before(plan.ExpiresAt) && planGroupsEqual(plan.Groups, planGroups) {
			copied := *plan
			return &copied, nil
		}
	}
	s.invalidateBulkPlansLocked()
	return s.buildBulkPlanLocked(eligibility)
}

// GetPlan returns a live plan or a typed plan_expired/plan_used/plan_missing error.
func (s *Service) GetPlan(token string) (*RemovalPlan, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.purgeExpiredPlansLocked(now)
	if plan, ok := s.plans[token]; ok {
		if !now.Before(plan.ExpiresAt) {
			return nil, newError(CodePlanExpired, "This removal review has expired. No files were moved.")
		}
		copied := *plan
		return &copied, nil
	}
	if _, ok := s.expiredPlans[token]; ok {
		return nil, newError(CodePlanExpired, "This removal review has expired. No files were moved.")
	}
	if _, ok := s.usedPlans[token]; ok {
		return nil, newError(CodePlanUsed, "This removal review is no longer available. It may have expired, already been confirmed, or the server restarted. No files were moved.")
	}
	return nil, newError(CodePlanMissing, "This removal review is no longer available. It may have expired, already been confirmed, or the server restarted. No files were moved.")
}

func confirmPathCode(err error) ErrorCode {
	switch CodeOf(err) {
	case CodeFileMissing:
		return CodeFileMissing
	case CodeFileChanged:
		return CodeFileChanged
	default:
		return CodeIOError
	}
}

func confirmPathError(message string, err error) error {
	return &Error{Code: confirmPathCode(err), Message: message, Err: err}
}

func (s *Service) validatePlanAgainstAnalysis(plan *RemovalPlan) ([]groupWork, error) {
	if s.beforeValidatePlan != nil {
		s.beforeValidatePlan()
	}
	analysis, err := analyzeDatabase(s.db)
	if err != nil {
		return nil, err
	}
	s.storeAnalysisCache(analysis)
	work := make([]groupWork, 0, len(plan.Groups))
	for _, planGroup := range plan.Groups {
		group := analysis.FindGroup(planGroup.GroupID)
		if group == nil || !int64SetEqual(group.MemberIDs, planGroup.MemberIDs) {
			return nil, confirmRejected(CodeGroupChanged, "The duplicate group has changed since you reviewed it. No files were moved. Return to the library to review the current duplicates.")
		}
		keeper := group.Track(planGroup.KeeperID)
		if keeper == nil || keeper.Path != planGroup.KeeperPath {
			return nil, confirmRejected(CodeGroupChanged, "The keeper file has changed since you reviewed it. No files were moved.")
		}
		expectedIDs := make([]int64, 0)
		for _, id := range group.MemberIDs {
			if id != planGroup.KeeperID {
				expectedIDs = append(expectedIDs, id)
			}
		}
		actualIDs := make([]int64, 0, len(planGroup.Removals))
		for _, snapshot := range planGroup.Removals {
			actualIDs = append(actualIDs, snapshot.TrackID)
		}
		sort.Slice(expectedIDs, func(i, j int) bool { return expectedIDs[i] < expectedIDs[j] })
		sort.Slice(actualIDs, func(i, j int) bool { return actualIDs[i] < actualIDs[j] })
		if !int64SlicesEqual(expectedIDs, actualIDs) {
			return nil, confirmRejected(CodeGroupChanged, "The group contents changed since you reviewed it. No files were moved.")
		}
		keeperCurrent, err := InspectFileUnderRoot(s.root, keeper.Path, &s.rootIdentity)
		if err != nil {
			return nil, confirmPathError(fmt.Sprintf("The keeper file cannot be verified: %s. No files were moved.", err.Error()), err)
		}
		if keeperCurrent.Size != planGroup.KeeperSize || keeperCurrent.Mtime != planGroup.KeeperMtime {
			return nil, confirmRejected(CodeFileChanged, "The keeper file changed since you reviewed it. No files were moved.")
		}
		removalWorkList := make([]removalWork, 0, len(planGroup.Removals))
		for _, snapshot := range planGroup.Removals {
			track := group.Track(snapshot.TrackID)
			if track == nil || track.Path != snapshot.Path {
				return nil, confirmRejected(CodeGroupChanged, "A file path changed since you reviewed it. No files were moved.")
			}
			metrics := analysis.PairFor(planGroup.KeeperID, snapshot.TrackID)
			if metrics == nil || !metrics.Direct || metrics.Excluded {
				return nil, confirmRejected(CodeGroupChanged, fmt.Sprintf("%q no longer directly matches the keeper. No files were moved.", track.Filename))
			}
			current, err := InspectFileUnderRoot(s.root, snapshot.Path, &s.rootIdentity)
			if err != nil {
				return nil, confirmPathError(fmt.Sprintf("A file cannot be verified: %s. No files were moved.", err.Error()), err)
			}
			if current.Size != snapshot.Size || current.Mtime != snapshot.Mtime {
				return nil, confirmRejected(CodeFileChanged, fmt.Sprintf("The file changed since you reviewed it: %s. No files were moved.", snapshot.Path))
			}
			removalWorkList = append(removalWorkList, removalWork{snapshot: snapshot, track: *track, initial: current})
		}
		work = append(work, groupWork{planGroup: planGroup, keeper: *keeper, removals: removalWorkList})
	}
	return work, nil
}

func int64SetEqual(first, second []int64) bool {
	setFirst := map[int64]struct{}{}
	for _, v := range first {
		setFirst[v] = struct{}{}
	}
	setSecond := map[int64]struct{}{}
	for _, v := range second {
		setSecond[v] = struct{}{}
	}
	if len(setFirst) != len(setSecond) {
		return false
	}
	for v := range setFirst {
		if _, ok := setSecond[v]; !ok {
			return false
		}
	}
	return true
}

func (s *Service) verifyFreshFiles(work []groupWork) ([]verifiedGroup, error) {
	verifiedGroups := make([]verifiedGroup, 0, len(work))
	for _, item := range work {
		planGroup := item.planGroup
		keeper := item.keeper
		verified, err := s.verifyFreshGroup(item)
		if err != nil {
			return nil, err
		}
		verifiedGroups = append(verifiedGroups, verified)
		_ = planGroup
		_ = keeper
	}
	return verifiedGroups, nil
}

func (s *Service) verifyFreshGroup(item groupWork) (verifiedGroup, error) {
	planGroup := item.planGroup
	keeper := item.keeper
	keeperFile, keeperInitial, err := OpenVerifiedFile(s.root, keeper.Path, &s.rootIdentity)
	if err != nil {
		return verifiedGroup{}, confirmPathError(fmt.Sprintf("The keeper file cannot be verified: %s. No files were moved.", err.Error()), err)
	}
	defer keeperFile.Close()
	if keeperInitial.Size != planGroup.KeeperSize || keeperInitial.Mtime != planGroup.KeeperMtime {
		return verifiedGroup{}, confirmRejected(CodeFileChanged, "The keeper file changed while it was being verified. No files were moved.")
	}
	keeperFingerprint, keeperDuration, err := fingerprintOpenFile(keeperFile)
	if err != nil {
		return verifiedGroup{}, confirmRejected(CodeFingerprintChanged, fmt.Sprintf("Could not verify the keeper file %s: %s. No files were moved.", keeper.Path, err.Error()))
	}
	if _, err := VerifyOpenFileUnchanged(keeperFile, keeperInitial, keeper.Path); err != nil {
		return verifiedGroup{}, confirmPathError("The keeper file changed while it was being verified. No files were moved.", err)
	}
	keeperAfter, err := VerifyPathMatchesSnapshot(s.root, keeper.Path, keeperInitial, &s.rootIdentity)
	if err != nil {
		return verifiedGroup{}, confirmPathError("The keeper file changed while it was being verified. No files were moved.", err)
	}
	if SnapshotIdentity(keeperAfter) != SnapshotIdentity(keeperInitial) {
		return verifiedGroup{}, confirmRejected(CodeFileChanged, "The keeper file changed while it was being verified. No files were moved.")
	}
	verifiedRemovals := make([]verifiedRemoval, 0, len(item.removals))
	for _, workItem := range item.removals {
		removalFile, openedSnapshot, err := OpenVerifiedFile(s.root, workItem.snapshot.Path, &s.rootIdentity)
		if err != nil {
			return verifiedGroup{}, confirmPathError(fmt.Sprintf("A file cannot be verified: %s. No files were moved.", err.Error()), err)
		}
		if SnapshotIdentity(openedSnapshot) != SnapshotIdentity(workItem.initial) {
			removalFile.Close()
			return verifiedGroup{}, confirmRejected(CodeFileChanged, fmt.Sprintf("The file changed while it was being verified: %s. No files were moved.", workItem.snapshot.Path))
		}
		removalFingerprint, removalDuration, fpErr := fingerprintOpenFile(removalFile)
		if fpErr != nil {
			removalFile.Close()
			return verifiedGroup{}, confirmRejected(CodeFingerprintChanged, fmt.Sprintf("Could not verify %s: %s. No files were moved.", workItem.snapshot.Path, fpErr.Error()))
		}
		if _, err := VerifyOpenFileUnchanged(removalFile, openedSnapshot, workItem.snapshot.Path); err != nil {
			removalFile.Close()
			return verifiedGroup{}, confirmPathError(fmt.Sprintf("The file changed while it was being verified: %s. No files were moved.", workItem.snapshot.Path), err)
		}
		if _, err := VerifyPathMatchesSnapshot(s.root, workItem.snapshot.Path, openedSnapshot, &s.rootIdentity); err != nil {
			removalFile.Close()
			return verifiedGroup{}, confirmPathError(fmt.Sprintf("The file changed while it was being verified: %s. No files were moved.", workItem.snapshot.Path), err)
		}
		var metadata *audio.Metadata
		if probed, probeErr := probeOpenFile(removalFile); probeErr == nil {
			metadata = &probed
		}
		if _, err := VerifyOpenFileUnchanged(removalFile, openedSnapshot, workItem.snapshot.Path); err != nil {
			removalFile.Close()
			return verifiedGroup{}, confirmPathError(fmt.Sprintf("The file changed while it was being verified: %s. No files were moved.", workItem.snapshot.Path), err)
		}
		afterSnapshot, err := VerifyPathMatchesSnapshot(s.root, workItem.snapshot.Path, openedSnapshot, &s.rootIdentity)
		if err != nil {
			removalFile.Close()
			return verifiedGroup{}, confirmPathError(fmt.Sprintf("The file changed while it was being verified: %s. No files were moved.", workItem.snapshot.Path), err)
		}
		if SnapshotIdentity(afterSnapshot) != SnapshotIdentity(openedSnapshot) {
			removalFile.Close()
			return verifiedGroup{}, confirmRejected(CodeFileChanged, fmt.Sprintf("The file changed while it was being verified: %s. No files were moved.", workItem.snapshot.Path))
		}
		if !fingerprintsDirectMatch(keeperFingerprint, keeperDuration, removalFingerprint, removalDuration) {
			removalFile.Close()
			return verifiedGroup{}, confirmRejected(CodeFingerprintChanged, fmt.Sprintf("Fresh fingerprint check failed: %s no longer directly matches the keeper. No files were moved.", workItem.snapshot.Path))
		}
		removalFile.Close()
		verifiedRemovals = append(verifiedRemovals, verifiedRemoval{
			snapshot:       workItem.snapshot,
			track:          workItem.track,
			fingerprint:    removalFingerprint,
			fpcalcDuration: removalDuration,
			metadata:       metadata,
			fileSnapshot:   afterSnapshot,
		})
	}
	if _, err := VerifyOpenFileUnchanged(keeperFile, keeperInitial, keeper.Path); err != nil {
		return verifiedGroup{}, confirmPathError("The keeper file changed while its copies were verified. No files were moved.", err)
	}
	keeperFinal, err := VerifyPathMatchesSnapshot(s.root, keeper.Path, keeperInitial, &s.rootIdentity)
	if err != nil {
		return verifiedGroup{}, confirmPathError("The keeper file changed while its copies were verified. No files were moved.", err)
	}
	if SnapshotIdentity(keeperFinal) != SnapshotIdentity(keeperInitial) {
		return verifiedGroup{}, confirmRejected(CodeFileChanged, "The keeper file changed while its copies were verified. No files were moved.")
	}
	return verifiedGroup{planGroup: planGroup, keeper: keeper, keeperSnapshot: keeperInitial, removals: verifiedRemovals}, nil
}

func (s *Service) reserveBatchName(now time.Time) (string, error) {
	trashRoot := TrashRootFor(s.root)
	for attempt := 0; attempt < 20; attempt++ {
		candidate := NewBatchName(now)
		if _, err := os.Lstat(joinPath(trashRoot, candidate)); err == nil {
			continue
		}
		exists, err := s.db.TrashBatchExists(candidate)
		if err != nil {
			return "", err
		}
		if !exists {
			return candidate, nil
		}
	}
	return "", trashError("Could not choose a fresh quarantine folder name.")
}

func joinPath(elem ...string) string {
	result := ""
	for i, part := range elem {
		if i == 0 {
			result = strings.TrimRight(part, "/")
			continue
		}
		result += "/" + strings.Trim(part, "/")
	}
	if result == "" {
		return "/"
	}
	return result
}

func asConfirmError(err error) error {
	if err == nil {
		return nil
	}
	if CodeOf(err) != "" {
		code := CodeOf(err)
		if code == CodeTrash || code == CodePathSafety || code == CodeDatabase || code == CodeRestore || code == CodeLibraryError {
			var existing *Error
			if errors.As(err, &existing) {
				mapped := &Error{Code: CodeIOError, Message: existing.Message, RollbackErrors: existing.RollbackErrors, Err: err}
				return mapped
			}
		}
		return err
	}
	return &Error{Code: CodeIOError, Message: err.Error(), Err: err}
}

// ConfirmPlan revalidates and executes a removal plan. Any attempt consumes
// the token; every safety check runs before any file is moved.
func (s *Service) ConfirmPlan(token string, typedPhrase string) (RemovalResult, error) {
	s.opMu.Lock()
	released := false
	releaseOp := func() {
		if !released {
			released = true
			s.opMu.Unlock()
		}
	}
	defer releaseOp()
	now := s.now()
	s.mu.Lock()
	plan, exists := s.plans[token]
	if !exists {
		if _, expired := s.expiredPlans[token]; expired {
			delete(s.expiredPlans, token)
			s.usedPlans[token] = now
			s.mu.Unlock()
			return RemovalResult{}, newError(CodePlanExpired, "This removal review has expired. No files were moved.")
		}
		if _, used := s.usedPlans[token]; used {
			s.mu.Unlock()
			return RemovalResult{}, newError(CodePlanUsed, "This removal review is no longer available. It may have expired, already been confirmed, or the server restarted. No files were moved.")
		}
		s.mu.Unlock()
		return RemovalResult{}, newError(CodePlanMissing, "This removal review is no longer available. It may have expired, already been confirmed, or the server restarted. No files were moved.")
	}
	delete(s.plans, token)
	s.usedPlans[token] = now
	if !now.Before(plan.ExpiresAt) {
		s.mu.Unlock()
		return RemovalResult{}, newError(CodePlanExpired, "This removal review has expired. No files were moved.")
	}
	if s.forgotten {
		s.mu.Unlock()
		return RemovalResult{}, libraryError("This library has been forgotten.")
	}
	if s.scanActive {
		s.mu.Unlock()
		return RemovalResult{}, confirmRejected(CodeScanRunning, "A scan is running. Wait for it to finish, then create a new removal review. No files were moved.")
	}
	s.mutationActive = true
	s.mu.Unlock()
	mutating := true
	defer func() {
		if mutating {
			s.mu.Lock()
			s.mutationActive = false
			s.mu.Unlock()
			releaseOp()
		}
	}()
	var result RemovalResult
	var coreErr error
	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				s.invalidateCache()
				panic(recovered)
			}
		}()
		if typedPhrase != plan.Phrase {
			coreErr = confirmRejected(CodePhraseMismatch, fmt.Sprintf("The confirmation text did not match. Type \"%s\" exactly. No files were moved.", plan.Phrase))
			return
		}
		work, err := s.validatePlanAgainstAnalysis(plan)
		if err != nil {
			coreErr = err
			return
		}
		verifiedGroups, err := s.verifyFreshFiles(work)
		if err != nil {
			coreErr = err
			return
		}
		now = s.now()
		createdAt := NowISO(now)
		batchID, err := s.reserveBatchName(now)
		if err != nil {
			coreErr = err
			return
		}
		entries := make([]TrashEntry, 0)
		keepersManifest := make([]map[string]any, 0, len(verifiedGroups))
		expectedFiles := map[string]FileIdentity{}
		for _, verified := range verifiedGroups {
			keepersManifest = append(keepersManifest, map[string]any{
				"track_id": verified.keeper.ID,
				"path":     verified.keeper.Path,
				"filename": verified.keeper.Filename,
			})
			for _, removal := range verified.removals {
				relative, err := RelativePathFor(s.root, removal.snapshot.Path)
				if err != nil {
					coreErr = confirmRejected(confirmPathCode(err), fmt.Sprintf("A path changed since you reviewed it: %s. No files were moved.", err.Error()))
					return
				}
				metadata := removal.metadata
				duration := removal.track.Duration
				if metadata != nil && metadata.Duration > 0 {
					duration = metadata.Duration
				} else if removal.fpcalcDuration > 0 {
					duration = removal.fpcalcDuration
				}
				bitrate := removal.track.Bitrate
				sampleRate := removal.track.SampleRate
				codec := removal.track.Codec
				title := removal.track.Title
				artist := removal.track.Artist
				album := removal.track.Album
				if metadata != nil {
					bitrate = metadata.Bitrate
					sampleRate = metadata.SampleRate
					codec = metadata.Codec
					title = metadata.Title
					artist = metadata.Artist
					album = metadata.Album
				}
				entries = append(entries, TrashEntry{
					BatchID:         batchID,
					OriginalTrackID: removal.track.ID,
					OriginalPath:    removal.snapshot.Path,
					RelativePath:    relative,
					Filename:        removal.track.Filename,
					Size:            removal.fileSnapshot.Size,
					Mtime:           removal.fileSnapshot.Mtime,
					Duration:        duration,
					Fingerprint:     append([]int64{}, removal.fingerprint...),
					Bitrate:         bitrate,
					SampleRate:      sampleRate,
					Codec:           codec,
					Title:           title,
					Artist:          artist,
					Album:           album,
					MetadataFresh:   metadata != nil,
				})
				expectedFiles[relative] = SnapshotIdentity(removal.fileSnapshot)
			}
		}
		seenPaths := map[string]struct{}{}
		for _, entry := range entries {
			if _, dup := seenPaths[entry.OriginalPath]; dup {
				coreErr = confirmRejected(CodeIOError, "The removal plan listed the same file more than once. No files were moved.")
				return
			}
			seenPaths[entry.OriginalPath] = struct{}{}
		}
		var totalBytes int64
		for _, entry := range entries {
			totalBytes += entry.Size
		}
		keeperSummary := ""
		if len(verifiedGroups) == 1 {
			keeperSummary = verifiedGroups[0].keeper.Filename
		} else {
			keeperSummary = fmt.Sprintf("%d groups kept (recommended keepers)", len(verifiedGroups))
		}
		batch := TrashBatch{
			BatchID:       batchID,
			CreatedAt:     createdAt,
			State:         trashStateQuarantined,
			LibraryRoot:   s.root,
			TotalBytes:    totalBytes,
			KeeperSummary: keeperSummary,
			RestoredAt:    nil,
			Entries:       entries,
		}
		manifest := BuildManifest(batchID, createdAt, s.root, keepersManifest, entries)
		commitRemovals := func() error {
			for _, verified := range verifiedGroups {
				currentKeeper, err := InspectFileUnderRoot(s.root, verified.keeper.Path, &s.rootIdentity)
				if err != nil {
					return trashError(fmt.Sprintf("The keeper file changed or became unavailable before the removal was recorded: %s. All files were moved back.", err.Error()))
				}
				if SnapshotIdentity(currentKeeper) != SnapshotIdentity(verified.keeperSnapshot) {
					return trashError("The keeper file changed while files were being moved. All files were moved back.")
				}
			}
			if err := s.db.RecordTrashBatch(batch); err != nil {
				return err
			}
			s.mu.Lock()
			hook := s.postCommitHook
			s.mu.Unlock()
			if hook != nil {
				return hook()
			}
			return nil
		}
		removalsCommitted := func() (bool, error) {
			recorded, err := s.db.GetTrashBatch(batchID)
			if err != nil {
				return false, err
			}
			if recorded == nil || recorded.State != trashStateQuarantined {
				return false, nil
			}
			if len(recorded.Entries) != len(entries) {
				return false, nil
			}
			recordedRelatives := make([]string, 0, len(recorded.Entries))
			recordedIDs := make([]int64, 0, len(recorded.Entries))
			for _, entry := range recorded.Entries {
				recordedRelatives = append(recordedRelatives, entry.RelativePath)
				recordedIDs = append(recordedIDs, entry.OriginalTrackID)
			}
			expectedRelatives := make([]string, 0, len(entries))
			expectedIDs := make([]int64, 0, len(entries))
			for _, entry := range entries {
				expectedRelatives = append(expectedRelatives, entry.RelativePath)
				expectedIDs = append(expectedIDs, entry.OriginalTrackID)
			}
			sort.Strings(recordedRelatives)
			sort.Strings(expectedRelatives)
			sort.Slice(recordedIDs, func(i, j int) bool { return recordedIDs[i] < recordedIDs[j] })
			sort.Slice(expectedIDs, func(i, j int) bool { return expectedIDs[i] < expectedIDs[j] })
			if !stringSlicesEqual(recordedRelatives, expectedRelatives) || !int64SlicesEqual(recordedIDs, expectedIDs) {
				return false, nil
			}
			for _, entry := range entries {
				track, err := s.db.GetTrack(entry.OriginalTrackID)
				if err != nil {
					return false, err
				}
				if track != nil {
					return false, nil
				}
			}
			return true, nil
		}
		_, err = QuarantineBatch(s.root, batchID, entries, manifest, commitRemovals, QuarantineOptions{
			ExpectedRoot:  &s.rootIdentity,
			ExpectedFiles: expectedFiles,
			VerifyCommit:  removalsCommitted,
		})
		if err != nil {
			coreErr = asConfirmError(err)
			return
		}
		result = RemovalResult{BatchID: batchID, MovedCount: len(entries), TotalBytes: totalBytes}
	}()
	s.mu.Lock()
	s.mutationActive = false
	s.mu.Unlock()
	mutating = false
	releaseOp()
	if coreErr != nil {
		s.invalidateCache()
		return RemovalResult{}, coreErr
	}
	s.refreshAnalysisAfterCommit()
	return result, nil
}

func stringSlicesEqual(first, second []string) bool {
	if len(first) != len(second) {
		return false
	}
	for i := range first {
		if first[i] != second[i] {
			return false
		}
	}
	return true
}

// --- Restore ---

// RestoreBatch restores a quarantine batch all-or-nothing without overwriting.
func (s *Service) RestoreBatch(batchID string) (RestoreResult, error) {
	if err := s.beginMutation("A scan is running. Wait for it to finish before restoring files."); err != nil {
		return RestoreResult{}, err
	}
	released := false
	defer func() {
		if !released {
			s.endMutation()
		}
	}()
	batch, err := s.db.GetTrashBatch(batchID)
	if err != nil {
		return RestoreResult{}, err
	}
	if batch == nil {
		return RestoreResult{}, restoreError("That removal batch was not found in this library.")
	}
	if batch.State != trashStateQuarantined {
		return RestoreResult{}, restoreError("This removal batch has already been restored.")
	}
	if _, err := s.verifyRoot(); err != nil {
		return RestoreResult{}, restoreError("The library folder is not safe to restore into: " + err.Error())
	}
	targetPaths := make([]string, 0, len(batch.Entries))
	pathConflicts := make([]string, 0)
	for _, entry := range batch.Entries {
		if _, err := ValidateRelativePath(entry.RelativePath); err != nil {
			pathConflicts = append(pathConflicts, err.Error())
			continue
		}
		target, err := SafeTargetUnder(s.root, entry.RelativePath)
		if err != nil {
			pathConflicts = append(pathConflicts, err.Error())
			continue
		}
		if target != entry.OriginalPath {
			pathConflicts = append(pathConflicts, "Recorded path does not match the library root: "+entry.OriginalPath)
			continue
		}
		targetPaths = append(targetPaths, target)
	}
	existing, err := s.db.PathsExistingInTracks(targetPaths)
	if err != nil {
		return RestoreResult{}, err
	}
	for _, path := range existing {
		pathConflicts = append(pathConflicts, path)
	}
	restoredAt := NowISO(s.now())
	restoreRecorded := func() (bool, error) {
		recorded, err := s.db.GetTrashBatch(batchID)
		if err != nil {
			return false, err
		}
		if recorded == nil || recorded.State != trashStateRestored {
			return false, nil
		}
		if len(recorded.Entries) != len(batch.Entries) {
			return false, nil
		}
		recordedRelatives := make([]string, 0, len(recorded.Entries))
		for _, entry := range recorded.Entries {
			recordedRelatives = append(recordedRelatives, entry.RelativePath)
		}
		expectedRelatives := make([]string, 0, len(batch.Entries))
		expectedPaths := make([]string, 0, len(batch.Entries))
		for _, entry := range batch.Entries {
			expectedRelatives = append(expectedRelatives, entry.RelativePath)
			expectedPaths = append(expectedPaths, entry.OriginalPath)
		}
		sort.Strings(recordedRelatives)
		sort.Strings(expectedRelatives)
		if !stringSlicesEqual(recordedRelatives, expectedRelatives) {
			return false, nil
		}
		existingPaths, err := s.db.PathsExistingInTracks(expectedPaths)
		if err != nil {
			return false, err
		}
		if len(existingPaths) != len(expectedPaths) {
			return false, nil
		}
		expectedSet := map[string]struct{}{}
		for _, path := range expectedPaths {
			expectedSet[path] = struct{}{}
		}
		for _, path := range existingPaths {
			if _, ok := expectedSet[path]; !ok {
				return false, nil
			}
		}
		return true, nil
	}
	var coreErr error
	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				s.invalidateCache()
				panic(recovered)
			}
		}()
		coreErr = RestoreBatchFiles(
			s.root,
			*batch,
			func() error {
				if err := s.db.MarkBatchRestored(batch.BatchID, batch.Entries, restoredAt); err != nil {
					return err
				}
				s.mu.Lock()
				hook := s.postCommitHook
				s.mu.Unlock()
				if hook != nil {
					return hook()
				}
				return nil
			},
			pathConflicts,
			&s.rootIdentity,
			restoreRecorded,
		)
		if coreErr != nil {
			if CodeOf(coreErr) == CodeRestoreConflict {
				// keep typed conflict
			} else if CodeOf(coreErr) == CodePathSafety || CodeOf(coreErr) == CodeFileMissing || CodeOf(coreErr) == CodeFileChanged {
				coreErr = restoreError("The library folder is not safe to restore into: " + coreErr.Error())
			} else if CodeOf(coreErr) == "" {
				coreErr = &Error{Code: CodeRestore, Message: "Restore failed: " + coreErr.Error(), Err: coreErr}
			}
		}
	}()
	s.endMutation()
	released = true
	if coreErr != nil {
		s.invalidateCache()
		return RestoreResult{}, coreErr
	}
	s.refreshAnalysisAfterCommit()
	return RestoreResult{BatchID: batch.BatchID, RestoredCount: len(batch.Entries), TargetPaths: targetPaths}, nil
}

// Close waits for any active scan and closes the underlying database if owned.
func (s *Service) Close() error {
	s.mu.Lock()
	active := s.scanActive
	s.mu.Unlock()
	if active {
		_ = s.WaitForScan(30 * time.Second)
	}
	if database, ok := s.db.(*Database); ok {
		return database.Close()
	}
	return nil
}
