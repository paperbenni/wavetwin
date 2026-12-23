package services

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"

	laravel "go.laravel.com"
	"go.laravel.com/config"

	"app/access"
	"app/library"
)

// Services holds the shared application services built once at startup.
// Accessors are safe for concurrent use by HTTP handlers, commands, and
// background scans.
type Services struct {
	app       *laravel.App
	sessions  *access.SessionStore
	accessKey string
	keyErr    error

	mu            sync.Mutex
	dataDir       string
	manager       *library.Manager
	managerErr    error
	authEnabled   bool
	managerClosed bool
}

// New builds the application services from configuration. The library manager
// is created lazily so a command can override the data directory before any
// libraries are opened.
func New(env *config.Env, app *laravel.App) Services {
	dataDir := env.String("WAVETWIN_DATA_DIR", "")
	if strings.TrimSpace(dataDir) == "" {
		dataDir = library.DefaultDataDir()
	}

	key := env.String("WAVETWIN_ACCESS_KEY", "")
	var keyErr error
	if key == "" {
		key, keyErr = access.GenerateAccessKey()
	}

	return Services{
		app:         app,
		sessions:    access.NewDefaultSessionStore(),
		accessKey:   key,
		keyErr:      keyErr,
		dataDir:     dataDir,
		authEnabled: !env.Bool("WAVETWIN_NO_AUTH", false),
	}
}

// From returns the application services attached to ctx.
func From(ctx context.Context) *Services {
	return laravel.ServicesOf[*Services](ctx)
}

// App returns the Laravel application that owns these services.
func (s *Services) App() *laravel.App { return s.app }

// Sessions returns the server-side access session store.
func (s *Services) Sessions() *access.SessionStore { return s.sessions }

// AccessKey returns the random access key generated for this process.
func (s *Services) AccessKey() (string, error) {
	if s.keyErr != nil {
		return "", s.keyErr
	}
	if s.accessKey == "" {
		return "", errors.New("access key is not available")
	}
	return s.accessKey, nil
}

// AuthEnabled reports whether the access key gate is active.
func (s *Services) AuthEnabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.authEnabled
}

// SetAuthEnabled enables or disables the access key gate for this process.
func (s *Services) SetAuthEnabled(enabled bool) {
	s.mu.Lock()
	s.authEnabled = enabled
	s.mu.Unlock()
}

// DataDir returns the configured library data directory.
func (s *Services) DataDir() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.manager != nil {
		return s.manager.DataDir()
	}
	return s.dataDir
}

// SetDataDir overrides the data directory before the manager is created.
func (s *Services) SetDataDir(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return errors.New("data directory path is required")
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.manager != nil || s.managerClosed {
		return errors.New("the data directory cannot change after libraries are opened")
	}
	s.dataDir = path
	s.managerErr = nil
	return nil
}

// Libraries returns the library manager, creating it on first use.
func (s *Services) Libraries() (*library.Manager, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.manager != nil {
		return s.manager, nil
	}
	if s.managerClosed {
		return nil, errors.New("the library manager has been closed")
	}
	if s.managerErr != nil {
		return nil, s.managerErr
	}

	manager, err := library.NewManager(s.dataDir)
	if err != nil {
		s.managerErr = err
		return nil, err
	}
	s.manager = manager
	return manager, nil
}

// GetLibrary returns the service and registry entry for a library id. It
// returns (nil, nil, nil) when the id is unknown. When a known library cannot
// be opened, the entry is still returned with the error so pages can render a
// calm error state.
func (s *Services) GetLibrary(id string) (*library.Service, *library.RegistryEntry, error) {
	if strings.TrimSpace(id) == "" {
		return nil, nil, nil
	}

	manager, err := s.Libraries()
	if err != nil {
		return nil, nil, err
	}

	entries, listErr := manager.ListLibraries()
	var entry *library.RegistryEntry
	if listErr == nil {
		for i := range entries {
			if entries[i].ID == id {
				copied := entries[i]
				entry = &copied
				break
			}
		}
	} else {
		return nil, nil, listErr
	}
	if entry == nil {
		return nil, nil, nil
	}

	service, err := manager.GetLibrary(id)
	if err != nil {
		return nil, entry, err
	}
	return service, entry, nil
}

// LibrarySummaries returns recent library summaries ordered newest first.
func (s *Services) LibrarySummaries() []map[string]any {
	manager, err := s.Libraries()
	if err != nil {
		return []map[string]any{}
	}
	entries, err := manager.ListLibraries()
	if err != nil {
		return []map[string]any{}
	}

	summaries := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		trackCount := entry.TrackCount
		groupCount := entry.GroupCount
		reclaimable := int64(0)
		if service, err := manager.GetLibrary(entry.ID); err == nil && service != nil {
			if analysis, analysisErr := service.Analysis(); analysisErr == nil {
				groupCount = len(analysis.Groups)
				for _, group := range analysis.Groups {
					reclaimable += group.ReclaimableBytes
				}
			}
			if count, countErr := service.TrackCount(); countErr == nil {
				trackCount = count
			}
		}
		summaries = append(summaries, map[string]any{
			"id":               entry.ID,
			"name":             LibraryDisplayName(entry.Root),
			"root":             entry.Root,
			"trackCount":       trackCount,
			"groupCount":       groupCount,
			"reclaimableBytes": reclaimable,
			"lastScanAt":       entry.LastScanAt,
		})
	}
	return summaries
}

// LibraryDisplayName returns the folder basename used as a library name.
func LibraryDisplayName(root string) string {
	clean := filepath.Clean(root)
	name := filepath.Base(clean)
	if name == "" || name == "." || name == string(filepath.Separator) {
		return "Library"
	}
	return name
}

// Close waits for active scans and closes all library databases.
func (s *Services) Close() error {
	s.mu.Lock()
	manager := s.manager
	s.manager = nil
	s.managerClosed = true
	s.mu.Unlock()
	if manager != nil {
		manager.Close()
	}
	return nil
}
