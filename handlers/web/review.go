package web

import (
	"net/http"
	"path/filepath"
	"strings"

	"go.laravel.com/inertia"
	fw "go.laravel.com/web"

	"app/library"
	"app/services"
)

type confirmForm struct {
	Phrase string `json:"phrase"`
}

func reviewResponse(r *fw.Request, ctx *libraryContext, plan *library.RemovalPlan, unavailable map[string]any, failure map[string]any, status int) *fw.Response {
	var planValue any = nil
	if plan != nil {
		planValue = buildPlanProps(ctx.service, plan)
	}
	var unavailableValue any = nil
	if unavailable != nil {
		unavailableValue = unavailable
	}
	var failureValue any = nil
	if failure != nil {
		failureValue = failure
	}
	return inertia.Render("Library/Review", inertia.Props{
		"library":     libraryRef(ctx.entry),
		"scan":        scanState(ctx.service),
		"plan":        planValue,
		"unavailable": unavailableValue,
		"failure":     failureValue,
	}).WithStatus(status)
}

func trackForPlanItem(service *library.Service, trackID int64, fallbackPath string, fallbackFilename string, size int64, mtime float64) library.Track {
	track := library.Track{
		ID:       trackID,
		Path:     fallbackPath,
		Filename: fallbackFilename,
		Size:     size,
		Mtime:    mtime,
	}
	if current, err := service.GetTrack(trackID); err == nil && current != nil {
		copied := *current
		copied.ID = trackID
		if fallbackPath != "" {
			copied.Path = fallbackPath
		}
		if fallbackFilename != "" {
			copied.Filename = fallbackFilename
		}
		if size != 0 {
			copied.Size = size
		}
		if mtime != 0 {
			copied.Mtime = mtime
		}
		return copied
	}
	return track
}

func buildPlanProps(service *library.Service, plan *library.RemovalPlan) map[string]any {
	root := service.Root()
	libraryID := service.ID()
	analysis, _ := service.Analysis()

	groups := make([]map[string]any, 0, len(plan.Groups))
	for _, planGroup := range plan.Groups {
		keeperTrack := trackForPlanItem(service, planGroup.KeeperID, planGroup.KeeperPath, planGroup.KeeperFilename, planGroup.KeeperSize, planGroup.KeeperMtime)
		keeperCopy := copySummary(keeperTrack, root, libraryID)

		removals := make([]map[string]any, 0, len(planGroup.Removals))
		for _, snapshot := range planGroup.Removals {
			filename := filepath.Base(snapshot.Path)
			removalTrack := trackForPlanItem(service, snapshot.TrackID, snapshot.Path, filename, snapshot.Size, snapshot.Mtime)
			removals = append(removals, copySummary(removalTrack, root, libraryID))
		}

		title := strings.TrimSpace(planGroup.KeeperFilename)
		if group := analysis.FindGroup(planGroup.GroupID); group != nil {
			if groupTitle, _, _, _ := groupTitleAndTags(*group); strings.TrimSpace(groupTitle) != "" {
				title = groupTitle
			}
		}
		if title == "" {
			title = "Duplicate group"
		}

		groups = append(groups, map[string]any{
			"title":    title,
			"keeper":   keeperCopy,
			"removals": removals,
		})
	}

	skipped := make([]map[string]any, 0)
	if plan.Bulk {
		if eligibility, err := service.BulkEligibility(); err == nil {
			for _, item := range eligibility.Skipped() {
				title, _, _, _ := groupTitleAndTags(item.Group)
				reason := strings.TrimSpace(item.Reason)
				if reason == "" {
					reason = "Not eligible for one-step removal."
				}
				skipped = append(skipped, map[string]any{
					"title":  title,
					"reason": reason,
				})
			}
		}
	}

	return map[string]any{
		"token":        plan.Token,
		"bulk":         plan.Bulk,
		"phrase":       plan.Phrase,
		"removalCount": plan.RemovalCount(),
		"totalBytes":   plan.TotalBytes(),
		"trashRoot":    library.TrashRootFor(root),
		"expiresAt":    library.NowISO(plan.ExpiresAt),
		"groups":       groups,
		"skipped":      skipped,
	}
}

// ReviewRecommended creates or reuses a bulk removal plan for eligible groups.
func ReviewRecommended(r *fw.Request) *fw.Response {
	id := r.PathValue("id")
	ctx, stop := loadLibrary(r, id, "Library/Review")
	if stop != nil {
		return stop
	}

	plan, err := ctx.service.GetOrCreateBulkPlan()
	if err != nil {
		code := string(library.CodeOf(err))
		if code == "" {
			return renderErrorPage(r, http.StatusInternalServerError, plainMessage(err))
		}
		return reviewResponse(r, ctx, nil, map[string]any{
			"code":    code,
			"message": plainMessage(err),
		}, nil, http.StatusOK)
	}

	return reviewResponse(r, ctx, plan, nil, nil, http.StatusOK)
}

// ReviewShow renders a specific live removal plan or a friendly unavailable state.
func ReviewShow(r *fw.Request) *fw.Response {
	id := r.PathValue("id")
	token := r.PathValue("token")
	ctx, stop := loadLibrary(r, id, "Library/Review")
	if stop != nil {
		return stop
	}

	plan, err := ctx.service.GetPlan(token)
	if err != nil {
		code := string(library.CodeOf(err))
		if code == "" {
			code = "plan_missing"
		}
		return reviewResponse(r, ctx, nil, map[string]any{
			"code":    code,
			"message": plainMessage(err),
		}, nil, http.StatusOK)
	}

	return reviewResponse(r, ctx, plan, nil, nil, http.StatusOK)
}

// ReviewConfirm consumes the plan and moves the reviewed files to quarantine.
// It deliberately loads the library without checking root availability first:
// a confirmation attempt must consume the token even when the library folder
// is unavailable, then return a 422 failure state without moving files.
func ReviewConfirm(r *fw.Request) *fw.Response {
	id := r.PathValue("id")
	token := r.PathValue("token")
	service, entry, err := services.From(r).GetLibrary(id)
	if entry == nil && service == nil {
		if err != nil {
			return renderErrorPage(r, http.StatusInternalServerError, plainMessage(err))
		}
		return libraryNotFound(r)
	}

	ctx := &libraryContext{service: service}
	if entry != nil {
		ctx.entry = *entry
	}

	var form confirmForm
	if bindErr := r.BindInto(&form); bindErr != nil {
		// Any confirmation attempt consumes the token, even with unreadable input.
		form.Phrase = ""
	}

	if service == nil {
		code, message := confirmFailure(err)
		return reviewResponse(r, ctx, nil, nil, map[string]any{
			"code":    code,
			"message": ensureNotMovedMessage(message),
		}, http.StatusUnprocessableEntity)
	}

	result, err := service.ConfirmPlan(token, form.Phrase)
	if err == nil {
		flashLibraryNotice(r, map[string]any{
			"type":       "removed",
			"batchId":    result.BatchID,
			"fileCount":  result.MovedCount,
			"totalBytes": result.TotalBytes,
		})
		return fw.Redirect(libraryPath(id)).WithStatus(http.StatusSeeOther)
	}

	code, message := confirmFailure(err)
	return reviewResponse(r, ctx, nil, nil, map[string]any{
		"code":    code,
		"message": message,
	}, http.StatusUnprocessableEntity)
}

func ensureNotMovedMessage(message string) string {
	message = strings.TrimSpace(message)
	if message == "" {
		return "The removal could not be completed. No files were moved."
	}
	lower := strings.ToLower(message)
	if strings.Contains(lower, "no files were moved") || strings.Contains(lower, "nothing was moved") || strings.Contains(lower, "nothing more will move") || strings.Contains(lower, "files were not moved") {
		return message
	}
	return message + " No files were moved."
}

func confirmFailure(err error) (string, string) {
	message := ensureNotMovedMessage(plainMessage(err))
	switch library.CodeOf(err) {
	case library.CodePhraseMismatch:
		return "phrase_mismatch", message
	case library.CodeScanRunning:
		return "scan_running", message
	case library.CodeGroupChanged, library.CodeGroupNotFound, library.CodeRemovalNotAllowed, library.CodeInvalidKeeper:
		return "group_changed", message
	case library.CodeFileMissing:
		return "file_missing", message
	case library.CodeFileChanged:
		return "file_changed", message
	case library.CodeFingerprintChanged:
		return "fingerprint_changed", message
	case library.CodeIOError, library.CodePathSafety, library.CodeTrash, library.CodeDatabase:
		return "io_error", message
	case library.CodePlanExpired:
		return "plan_expired", message
	case library.CodePlanUsed:
		return "plan_used", message
	case library.CodePlanMissing:
		return "plan_missing", message
	default:
		return "io_error", message
	}
}
