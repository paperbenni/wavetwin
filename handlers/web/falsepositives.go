package web

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"go.laravel.com/inertia"
	fw "go.laravel.com/web"
)

// FalsePositivesIndex lists pairs excluded from duplicate detection.
func FalsePositivesIndex(r *fw.Request) *fw.Response {
	id := r.PathValue("id")
	ctx, stop := loadLibrary(r, id, "Library/FalsePositives")
	if stop != nil {
		return stop
	}

	records, err := ctx.service.ListFalsePositives()
	if err != nil {
		return renderLibraryLoadError(r, "Library/FalsePositives", &ctx.entry, err)
	}

	root := ctx.service.Root()
	pairs := make([]map[string]any, 0, len(records))
	for _, record := range records {
		first, second := record.First, record.Second
		if first.ID > second.ID {
			first, second = second, first
		}
		pairs = append(pairs, map[string]any{
			"pair":            fmt.Sprintf("%d-%d", first.ID, second.ID),
			"trackA":          first.ID,
			"trackB":          second.ID,
			"filenameA":       first.Filename,
			"filenameB":       second.Filename,
			"relativeDirA":    relativeDirFor(root, first.Path),
			"relativeDirB":    relativeDirFor(root, second.Path),
			"ratio":           record.Similarity,
			"durationDiffSec": record.DurationDiff,
			"markedAt":        record.CreatedAt,
		})
	}

	return inertia.Render("Library/FalsePositives", inertia.Props{
		"library":   libraryRef(ctx.entry),
		"scan":      scanState(ctx.service),
		"pairs":     pairs,
		"tabCounts": tabCounts(ctx.service),
	})
}

func parsePairParam(pair string) (int64, int64, bool) {
	parts := strings.Split(pair, "-")
	if len(parts) != 2 {
		return 0, 0, false
	}
	low, lowErr := strconv.ParseInt(parts[0], 10, 64)
	high, highErr := strconv.ParseInt(parts[1], 10, 64)
	if lowErr != nil || highErr != nil || low <= 0 || high <= 0 || low == high {
		return 0, 0, false
	}
	if low > high {
		low, high = high, low
	}
	return low, high, true
}

// EnableFalsePositive removes an excluded pair so it is compared again.
func EnableFalsePositive(r *fw.Request) *fw.Response {
	id := r.PathValue("id")
	pairParam := r.PathValue("pair")
	ctx, stop := loadLibrary(r, id, "Library/FalsePositives")
	if stop != nil {
		return stop
	}
	target := libraryPath(id) + "/false-positives"

	low, high, ok := parsePairParam(pairParam)
	if !ok {
		flashToast(r, "error", "That false positive pair is not valid.")
		return fw.Redirect(target).WithStatus(http.StatusSeeOther)
	}

	removed, err := ctx.service.UnmarkFalsePositive(low, high)
	if err != nil {
		flashToast(r, "error", plainMessage(err))
		return fw.Redirect(target).WithStatus(http.StatusSeeOther)
	}
	if !removed {
		flashToast(r, "error", "That false positive pair was not found.")
		return fw.Redirect(target).WithStatus(http.StatusSeeOther)
	}

	flashToast(r, "success", "This pair will be checked as duplicates again. If it still matches, it shows up under Duplicates.")
	return fw.Redirect(target).WithStatus(http.StatusSeeOther)
}
