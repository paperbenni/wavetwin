package web

import (
	"net/http"

	"go.laravel.com/inertia"
	fw "go.laravel.com/web"

	"app/library"
)

type restoreForm struct {
	From string `json:"from"`
}

// RemovedIndex lists quarantine batches for a library.
func RemovedIndex(r *fw.Request) *fw.Response {
	id := r.PathValue("id")
	ctx, stop := loadLibrary(r, id, "Library/Removed")
	if stop != nil {
		return stop
	}

	batches, err := ctx.service.ListTrashBatches()
	if err != nil {
		return renderLibraryLoadError(r, "Library/Removed", &ctx.entry, err)
	}

	batchProps := make([]map[string]any, 0, len(batches))
	for _, batch := range batches {
		files := make([]map[string]any, 0, len(batch.Entries))
		for _, entry := range batch.Entries {
			files = append(files, map[string]any{
				"filename":    entry.Filename,
				"relativeDir": relativeDirFromRelative(entry.RelativePath),
				"sizeBytes":   entry.Size,
			})
		}
		batchProps = append(batchProps, map[string]any{
			"id":            batch.BatchID,
			"state":         batch.State,
			"createdAt":     batch.CreatedAt,
			"restoredAt":    batch.RestoredAt,
			"fileCount":     len(batch.Entries),
			"totalBytes":    batch.TotalBytes,
			"keeperSummary": batch.KeeperSummary,
			"files":         files,
		})
	}

	return inertia.Render("Library/Removed", inertia.Props{
		"library":   libraryRef(ctx.entry),
		"scan":      scanState(ctx.service),
		"trashRoot": library.TrashRootFor(ctx.service.Root()),
		"batches":   batchProps,
		"tabCounts": tabCounts(ctx.service),
	})
}

// RestoreBatch restores a quarantine batch all-or-nothing.
func RestoreBatch(r *fw.Request) *fw.Response {
	id := r.PathValue("id")
	batchID := r.PathValue("batch")
	ctx, stop := loadLibrary(r, id, "Library/Removed")
	if stop != nil {
		return stop
	}

	var form restoreForm
	if err := r.BindInto(&form); err != nil {
		form.From = ""
	}
	fromLibrary := form.From == "library"

	payload := map[string]any{
		"batchId":       batchID,
		"status":        "error",
		"fileCount":     0,
		"totalBytes":    int64(0),
		"message":       "",
		"conflicts":     []string{},
		"existingPaths": []string{},
	}
	toastOnError := false

	var batchBefore *library.TrashBatch
	if err := library.ValidateBatchID(batchID); err != nil {
		payload["message"] = "That removal batch is not valid."
		payload["code"] = "restore_failed"
		toastOnError = true
	} else {
		if existing, err := ctx.service.GetTrashBatch(batchID); err == nil && existing != nil {
			batchBefore = existing
			payload["fileCount"] = len(existing.Entries)
			payload["totalBytes"] = existing.TotalBytes
		}

		result, err := ctx.service.RestoreBatch(batchID)
		if err == nil {
			payload["status"] = "restored"
			payload["fileCount"] = result.RestoredCount
			payload["message"] = ""
			payload["conflicts"] = []string{}
			payload["existingPaths"] = []string{}
			delete(payload, "code")
			if batchBefore == nil {
				if restoredBatch, err := ctx.service.GetTrashBatch(batchID); err == nil && restoredBatch != nil {
					payload["totalBytes"] = restoredBatch.TotalBytes
				}
			}
		} else {
			code := library.CodeOf(err)
			status := "error"
			if code == library.CodeRestoreConflict {
				status = "conflict"
				payload["code"] = "restore_conflict"
			} else {
				payload["code"] = "restore_failed"
			}
			conflicts := library.ConflictsOf(err)
			if conflicts == nil {
				conflicts = []string{}
			}
			existingPaths := library.ExistingPathsOf(err)
			if existingPaths == nil {
				existingPaths = []string{}
			}
			payload["status"] = status
			payload["message"] = plainMessage(err)
			payload["conflicts"] = conflicts
			payload["existingPaths"] = existingPaths
			if batchBefore == nil {
				toastOnError = true
			}
		}
	}

	if fromLibrary {
		notice := map[string]any{
			"type":          "restored",
			"status":        payload["status"],
			"batchId":       payload["batchId"],
			"fileCount":     payload["fileCount"],
			"totalBytes":    payload["totalBytes"],
			"message":       payload["message"],
			"conflicts":     payload["conflicts"],
			"existingPaths": payload["existingPaths"],
		}
		if code, ok := payload["code"]; ok {
			notice["code"] = code
		}
		flashLibraryNotice(r, notice)
		return fw.Redirect(libraryPath(id)).WithStatus(http.StatusSeeOther)
	}

	inertia.Flash(r, "restoreResult", payload)
	if toastOnError {
		if message, ok := payload["message"].(string); ok && message != "" {
			flashToast(r, "error", message)
		}
	}
	return fw.Redirect(libraryPath(id) + "/removed").WithStatus(http.StatusSeeOther)
}
