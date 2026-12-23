package web

import (
	"net/http"
	"net/url"
	"sort"
	"strings"

	"go.laravel.com/inertia"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	fw "go.laravel.com/web"

	"app/library"
)

type planForm struct {
	KeeperTrackID int64 `json:"keeper_track_id"`
}

func (f *planForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.KeeperTrackID, rule.Required, rule.Min[int64](1)),
	)
}

func libraryPath(id string) string {
	return "/libraries/" + url.PathEscape(id)
}

func groupPath(id string, groupID string) string {
	return libraryPath(id) + "/groups/" + url.PathEscape(groupID)
}

// LibraryIndex renders the duplicate overview for a library.
func LibraryIndex(r *fw.Request) *fw.Response {
	id := r.PathValue("id")
	ctx, stop := loadLibrary(r, id, "Library/Index")
	if stop != nil {
		return stop
	}
	service := ctx.service

	analysis, err := service.Analysis()
	if err != nil {
		return renderLibraryLoadError(r, "Library/Index", &ctx.entry, err)
	}
	trackCount, err := service.TrackCount()
	if err != nil {
		return renderLibraryLoadError(r, "Library/Index", &ctx.entry, err)
	}
	failedTracks, err := service.FailedTracks()
	if err != nil {
		return renderLibraryLoadError(r, "Library/Index", &ctx.entry, err)
	}
	eligibility, err := service.BulkEligibility()
	if err != nil {
		return renderLibraryLoadError(r, "Library/Index", &ctx.entry, err)
	}

	reclaimable := int64(0)
	groups := make([]map[string]any, 0, len(analysis.Groups))
	sortedGroups := append([]library.DuplicateGroup(nil), analysis.Groups...)
	sort.SliceStable(sortedGroups, func(i, j int) bool {
		if sortedGroups[i].ReclaimableBytes != sortedGroups[j].ReclaimableBytes {
			return sortedGroups[i].ReclaimableBytes > sortedGroups[j].ReclaimableBytes
		}
		return sortedGroups[i].ID < sortedGroups[j].ID
	})
	for _, group := range sortedGroups {
		reclaimable += group.ReclaimableBytes
		groups = append(groups, groupRow(group))
	}

	skipped := make([]map[string]any, 0)
	for _, item := range eligibility.Skipped() {
		title := "Duplicate group"
		if group := item.Group; len(group.Tracks) > 0 || group.ID != "" || len(group.MemberIDs) > 0 {
			title, _, _, _ = groupTitleAndTags(group)
		}
		reason := strings.TrimSpace(item.Reason)
		if reason == "" {
			reason = "Not eligible for one-step removal."
		}
		skipped = append(skipped, map[string]any{
			"groupId": item.Group.ID,
			"title":   title,
			"reason":  reason,
		})
	}

	failedFiles := make([]map[string]any, 0, len(failedTracks))
	for _, track := range failedTracks {
		message := ""
		if track.Error != nil {
			message = *track.Error
		}
		failedFiles = append(failedFiles, map[string]any{
			"id":       track.ID,
			"filename": track.Filename,
			"path":     track.Path,
			"error":    message,
		})
	}

	return inertia.Render("Library/Index", inertia.Props{
		"library": libraryRef(ctx.entry),
		"scan":    scanState(service),
		"overview": map[string]any{
			"audioFiles":       trackCount,
			"groupCount":       len(analysis.Groups),
			"reclaimableBytes": reclaimable,
		},
		"groups": groups,
		"eligibility": map[string]any{
			"eligibleGroups": len(eligibility.Eligible()),
			"removalCount":   eligibility.RemovalCount(),
			"skipped":        skipped,
		},
		"failedFiles":      failedFiles,
		"warnings":         nonNilStrings(service.ScanWarnings()),
		"recoveryWarnings": nonNilStrings(service.ReconcileWarnings()),
		"tabCounts":        tabCounts(service),
	})
}

func nonNilStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

// LibraryScan starts a background scan for a library.
func LibraryScan(r *fw.Request) *fw.Response {
	id := r.PathValue("id")
	ctx, stop := loadLibrary(r, id, "Library/Index")
	if stop != nil {
		return stop
	}
	target := libraryPath(id)
	if ctx.service.IsScanning() {
		flashToast(r, "info", "A scan is already running.")
		return fw.Redirect(target).WithStatus(http.StatusSeeOther)
	}
	if err := ctx.service.StartScan(); err != nil {
		if library.IsCode(err, library.CodeScanRunning) {
			flashToast(r, "info", "A scan is already running.")
		} else {
			flashToast(r, "error", plainMessage(err))
		}
		return fw.Redirect(target).WithStatus(http.StatusSeeOther)
	}
	return fw.Redirect(target).WithStatus(http.StatusSeeOther)
}

// LibraryGroup renders one duplicate group with copies and pairwise metrics.
func LibraryGroup(r *fw.Request) *fw.Response {
	id := r.PathValue("id")
	groupID := r.PathValue("group")
	ctx, stop := loadLibrary(r, id, "Library/Group")
	if stop != nil {
		return stop
	}

	analysis, err := ctx.service.Analysis()
	if err != nil {
		return renderLibraryLoadError(r, "Library/Group", &ctx.entry, err)
	}

	var groupProp any = nil
	if group := analysis.FindGroup(groupID); group != nil {
		groupProp = buildGroupDetail(ctx.service, id, analysis, *group)
	}

	return inertia.Render("Library/Group", inertia.Props{
		"library":   libraryRef(ctx.entry),
		"scan":      scanState(ctx.service),
		"group":     groupProp,
		"tabCounts": tabCounts(ctx.service),
	})
}

// LibraryCreatePlan snapshots a keeper choice into a single removal plan.
func LibraryCreatePlan(r *fw.Request) *fw.Response {
	id := r.PathValue("id")
	groupID := r.PathValue("group")
	ctx, stop := loadLibrary(r, id, "Library/Group")
	if stop != nil {
		return stop
	}
	target := groupPath(id, groupID)

	form, err := r.Validate[planForm]()
	if err != nil {
		return redirectWithValidationErrors(r, target, err)
	}

	plan, err := ctx.service.CreateGroupPlan(groupID, form.KeeperTrackID)
	if err != nil {
		return fw.Redirect(target).
			WithStatus(http.StatusSeeOther).
			WithError("keeper_track_id", plainMessage(err))
	}

	return fw.Redirect(libraryPath(id) + "/removals/" + url.PathEscape(plan.Token)).
		WithStatus(http.StatusSeeOther)
}

// LibraryMarkFalsePositive excludes every intra-group pair and returns to the library.
func LibraryMarkFalsePositive(r *fw.Request) *fw.Response {
	id := r.PathValue("id")
	groupID := r.PathValue("group")
	ctx, stop := loadLibrary(r, id, "Library/Group")
	if stop != nil {
		return stop
	}

	if _, err := ctx.service.MarkGroupFalsePositive(groupID); err != nil {
		return fw.Redirect(groupPath(id, groupID)).
			WithStatus(http.StatusSeeOther).
			WithError("group", plainMessage(err))
	}

	flashLibraryNotice(r, map[string]any{"type": "false_positive"})
	return fw.Redirect(libraryPath(id)).WithStatus(http.StatusSeeOther)
}
