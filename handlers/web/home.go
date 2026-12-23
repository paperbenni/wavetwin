package web

import (
	"errors"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"go.laravel.com/inertia"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	fw "go.laravel.com/web"

	"app/library"
	"app/services"
)

type pathForm struct {
	Path string `json:"path"`
}

func (f *pathForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Path, rule.Required, rule.Max(4096)),
	)
}

// Home renders the list of libraries.
func Home(r *fw.Request) *fw.Response {
	return inertia.Render("Home", inertia.Props{})
}

// AddLibrary renders the folder browser for adding a library.
func AddLibrary(r *fw.Request) *fw.Response {
	return inertia.Render("Library/Add", inertia.Props{
		"browse": browseState(r.URL.Query().Get("browse")),
	})
}

// StoreLibrary validates a folder, opens it as a library, and starts a scan
// when one is not already running.
func StoreLibrary(r *fw.Request) *fw.Response {
	form, err := r.Validate[pathForm]()
	if err != nil {
		return redirectBackWithValidationErrors(r, err)
	}

	svc := services.From(r)
	manager, err := svc.Libraries()
	if err != nil {
		return renderErrorPage(r, http.StatusInternalServerError, plainMessage(err))
	}

	opened, _, err := manager.OpenLibrary(form.Path)
	if err != nil {
		return fw.Back().
			WithStatus(http.StatusSeeOther).
			WithError("path", plainMessage(err)).
			WithInput()
	}

	if !opened.IsScanning() {
		if err := opened.StartScan(); err != nil && !library.IsCode(err, library.CodeScanRunning) {
			flashToast(r, "error", plainMessage(err))
		}
	}

	return fw.Redirect("/libraries/" + url.PathEscape(opened.ID())).WithStatus(http.StatusSeeOther)
}

// ForgetLibrary removes a library from the recent list without touching files.
func ForgetLibrary(r *fw.Request) *fw.Response {
	id := r.PathValue("id")
	svc := services.From(r)
	manager, err := svc.Libraries()
	if err != nil {
		flashToast(r, "error", plainMessage(err))
		return fw.Redirect("/").WithStatus(http.StatusSeeOther)
	}

	existed, err := manager.ForgetLibrary(id)
	if err != nil {
		flashToast(r, "error", plainMessage(err))
		return fw.Redirect("/").WithStatus(http.StatusSeeOther)
	}
	if !existed {
		flashToast(r, "error", "That library was not found.")
		return fw.Redirect("/").WithStatus(http.StatusSeeOther)
	}

	flashToast(r, "success", "Removed from recent libraries. Your files were not changed.")
	return fw.Redirect("/").WithStatus(http.StatusSeeOther)
}

func homeDirectory() string {
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return filepath.Clean(home)
	}
	if home := strings.TrimSpace(os.Getenv("HOME")); home != "" {
		return filepath.Clean(home)
	}
	return "."
}

func defaultBrowseDirectory(home string) string {
	candidates := []string{filepath.Join(home, "Music"), home, string(filepath.Separator)}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			return candidate
		}
	}
	return home
}

func expandBrowseTilde(raw string, home string) string {
	if raw == "~" {
		return home
	}
	if strings.HasPrefix(raw, "~/") {
		return filepath.Join(home, raw[2:])
	}
	return raw
}

func browseOpenError(err error, candidate string) string {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "That folder does not exist. Check the path and try again."
	case errors.Is(err, fs.ErrPermission):
		return "That folder could not be read. Check its permissions and try again."
	default:
		return "Could not open folder: " + candidate
	}
}

func listBrowseDirectories(dir string) ([]map[string]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	directories := make([]map[string]string, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		if entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.IsDir() {
			continue
		}
		directories = append(directories, map[string]string{
			"name": name,
			"path": filepath.Join(dir, name),
		})
	}
	sort.SliceStable(directories, func(i, j int) bool {
		left := strings.ToLower(directories[i]["name"])
		right := strings.ToLower(directories[j]["name"])
		if left == right {
			return directories[i]["name"] < directories[j]["name"]
		}
		return left < right
	})
	return directories, nil
}

func browseState(raw string) map[string]any {
	home := homeDirectory()
	fallback := defaultBrowseDirectory(home)
	current := fallback
	var browseErr any = nil
	directories := []map[string]string{}

	trimmed := strings.TrimSpace(raw)
	if trimmed != "" {
		candidate := expandBrowseTilde(trimmed, home)
		if !filepath.IsAbs(candidate) {
			browseErr = "Enter a full folder path, such as " + filepath.Join(home, "Music") + "."
		} else {
			cleaned := filepath.Clean(candidate)
			resolved, err := filepath.EvalSymlinks(cleaned)
			if err != nil {
				browseErr = browseOpenError(err, cleaned)
			} else if info, statErr := os.Stat(resolved); statErr != nil {
				browseErr = browseOpenError(statErr, resolved)
			} else if !info.IsDir() {
				browseErr = "That path is not a folder."
			} else if listed, listErr := listBrowseDirectories(resolved); listErr != nil {
				browseErr = "Could not list this folder. Check its permissions and try again."
			} else {
				current = resolved
				directories = listed
			}
		}
	}

	if len(directories) == 0 || browseErr != nil {
		if listed, err := listBrowseDirectories(current); err == nil {
			directories = listed
		} else if browseErr == nil {
			browseErr = "Could not list this folder. Check its permissions and try again."
		}
	}
	if browseErr != nil && current != fallback {
		current = fallback
		if listed, err := listBrowseDirectories(fallback); err == nil {
			directories = listed
		}
	}

	displayPath := current
	if current == home {
		displayPath = "~"
	} else if strings.HasPrefix(current, home+string(filepath.Separator)) {
		displayPath = filepath.Join("~", strings.TrimPrefix(current, home+string(filepath.Separator)))
	}

	parent := filepath.Dir(current)
	var parentValue any = parent
	if parent == current {
		parentValue = nil
	}

	return map[string]any{
		"path":        current,
		"displayPath": displayPath,
		"parent":      parentValue,
		"home":        home,
		"directories": directories,
		"error":       browseErr,
	}
}
