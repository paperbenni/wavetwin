package library

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultDataDir returns the default per-user Wave Twin data directory:
// $WAVETWIN_DATA_DIR, or $XDG_DATA_HOME/wavetwin, or ~/.local/share/wavetwin.
func DefaultDataDir() string {
	if value := strings.TrimSpace(os.Getenv("WAVETWIN_DATA_DIR")); value != "" {
		return expandHome(value)
	}
	if value := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); value != "" {
		return filepath.Join(expandHome(value), "wavetwin")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	return filepath.Join(home, ".local", "share", "wavetwin")
}

// Manager owns the library registry and creates one service per library.
type Manager struct {
	mu           sync.Mutex
	dataDir      string
	librariesDir string
	registryPath string
	services     map[string]*Service
}

// NewManager creates a manager rooted at dataDir (empty uses DefaultDataDir).
func NewManager(dataDir string) (*Manager, error) {
	if strings.TrimSpace(dataDir) == "" {
		dataDir = DefaultDataDir()
	}
	absolute, err := filepath.Abs(expandHome(dataDir))
	if err == nil {
		dataDir = absolute
	}
	dataDir = filepath.Clean(dataDir)
	librariesDir := filepath.Join(dataDir, "libraries")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, wrapError(CodeLibraryError, fmt.Sprintf("Could not create the data folder %s: %s", dataDir, err.Error()), err)
	}
	if err := os.MkdirAll(librariesDir, 0o755); err != nil {
		return nil, wrapError(CodeLibraryError, fmt.Sprintf("Could not create the data folder %s: %s", dataDir, err.Error()), err)
	}
	return &Manager{
		dataDir:      dataDir,
		librariesDir: librariesDir,
		registryPath: filepath.Join(dataDir, "libraries.json"),
		services:     map[string]*Service{},
	}, nil
}

// DataDir returns the manager data directory.
func (m *Manager) DataDir() string { return m.dataDir }

func (m *Manager) readRegistry() (map[string]any, error) {
	raw, err := os.ReadFile(m.registryPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]any{"version": int64(1), "libraries": map[string]any{}}, nil
		}
		return nil, wrapError(CodeLibraryError, fmt.Sprintf("Could not read the library list at %s: %s", m.registryPath, err.Error()), err)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var document any
	if err := decoder.Decode(&document); err != nil {
		return nil, wrapError(CodeLibraryError, fmt.Sprintf("Could not read the library list at %s: %s", m.registryPath, err.Error()), err)
	}
	var extra any
	if err := decoder.Decode(&extra); err == nil {
		return nil, libraryError(fmt.Sprintf("The library list at %s is damaged.", m.registryPath))
	}
	obj, ok := document.(map[string]any)
	if !ok {
		return nil, libraryError(fmt.Sprintf("The library list at %s is damaged.", m.registryPath))
	}
	if _, ok := obj["libraries"].(map[string]any); !ok {
		return nil, libraryError(fmt.Sprintf("The library list at %s is damaged.", m.registryPath))
	}
	return obj, nil
}

func (m *Manager) writeRegistry(document map[string]any) error {
	if err := os.MkdirAll(m.dataDir, 0o755); err != nil {
		return wrapError(CodeLibraryError, fmt.Sprintf("Could not save the library list at %s: %s", m.registryPath, err.Error()), err)
	}
	payload, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return wrapError(CodeLibraryError, fmt.Sprintf("Could not save the library list at %s: %s", m.registryPath, err.Error()), err)
	}
	payload = append(payload, '\n')
	temporary, err := os.CreateTemp(m.dataDir, "libraries.*.tmp")
	if err != nil {
		return wrapError(CodeLibraryError, fmt.Sprintf("Could not save the library list at %s: %s", m.registryPath, err.Error()), err)
	}
	tempName := temporary.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tempName)
		}
	}()
	if _, err := temporary.Write(payload); err != nil {
		temporary.Close()
		return wrapError(CodeLibraryError, fmt.Sprintf("Could not save the library list at %s: %s", m.registryPath, err.Error()), err)
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		return wrapError(CodeLibraryError, fmt.Sprintf("Could not save the library list at %s: %s", m.registryPath, err.Error()), err)
	}
	if err := temporary.Close(); err != nil {
		return wrapError(CodeLibraryError, fmt.Sprintf("Could not save the library list at %s: %s", m.registryPath, err.Error()), err)
	}
	if err := os.Rename(tempName, m.registryPath); err != nil {
		return wrapError(CodeLibraryError, fmt.Sprintf("Could not save the library list at %s: %s", m.registryPath, err.Error()), err)
	}
	cleanup = false
	return nil
}

func coerceNonNegativeInt(value any) int {
	switch typed := value.(type) {
	case nil:
		return 0
	case bool:
		if typed {
			return 1
		}
		return 0
	case json.Number:
		if v, err := typed.Int64(); err == nil {
			if v < 0 {
				return 0
			}
			if v > int64(math.MaxInt) {
				return 0
			}
			return int(v)
		}
		if f, err := typed.Float64(); err == nil {
			if math.IsNaN(f) || math.IsInf(f, 0) || f < 0 || f > float64(math.MaxInt) {
				return 0
			}
			return int(f)
		}
		return 0
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) || typed < 0 || typed > float64(math.MaxInt) {
			return 0
		}
		return int(typed)
	case int:
		if typed < 0 {
			return 0
		}
		return typed
	case int64:
		if typed < 0 || typed > int64(math.MaxInt) {
			return 0
		}
		return int(typed)
	case string:
		trimmed := strings.TrimSpace(typed)
		v, err := strconv.Atoi(trimmed)
		if err != nil || v < 0 {
			return 0
		}
		return v
	default:
		return 0
	}
}

func stringOrEmpty(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

func entryFromJSON(libraryID string, raw any) (RegistryEntry, error) {
	obj, ok := raw.(map[string]any)
	if !ok {
		return RegistryEntry{}, libraryError(fmt.Sprintf("The library entry %s in the registry is damaged.", libraryID))
	}
	root, ok := obj["root"].(string)
	if !ok || strings.TrimSpace(root) == "" {
		return RegistryEntry{}, libraryError(fmt.Sprintf("The library entry %s in the registry is damaged.", libraryID))
	}
	var lastScan *string
	if value, ok := obj["last_scan_at"].(string); ok {
		text := value
		lastScan = &text
	}
	return RegistryEntry{
		ID:           libraryID,
		Root:         root,
		CreatedAt:    stringOrEmpty(obj["created_at"]),
		LastOpenedAt: stringOrEmpty(obj["last_opened_at"]),
		LastScanAt:   lastScan,
		TrackCount:   coerceNonNegativeInt(obj["track_count"]),
		GroupCount:   coerceNonNegativeInt(obj["group_count"]),
	}, nil
}

// ListLibraries returns known libraries, most recently opened first. Damaged
// individual entries are skipped with a logged warning.
func (m *Manager) ListLibraries() ([]RegistryEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	document, err := m.readRegistry()
	if err != nil {
		return nil, err
	}
	libraries := document["libraries"].(map[string]any)
	entries := make([]RegistryEntry, 0, len(libraries))
	for id, raw := range libraries {
		entry, err := entryFromJSON(id, raw)
		if err != nil {
			log.Printf("Skipping damaged library registry entry %s: %v", id, err)
			continue
		}
		entries = append(entries, entry)
	}
	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if a.LastOpenedAt != b.LastOpenedAt {
			return a.LastOpenedAt > b.LastOpenedAt
		}
		scanA, scanB := "", ""
		if a.LastScanAt != nil {
			scanA = *a.LastScanAt
		}
		if b.LastScanAt != nil {
			scanB = *b.LastScanAt
		}
		if scanA != scanB {
			return scanA > scanB
		}
		return a.ID > b.ID
	})
	return entries, nil
}

// OpenLibrary registers and opens a folder as a library. The boolean reports
// whether the library was newly registered.
func (m *Manager) OpenLibrary(root string) (*Service, bool, error) {
	resolved, err := ResolveLibraryRoot(root)
	if err != nil {
		return nil, false, err
	}
	libraryID := MakeLibraryID(resolved)
	now := NowISO(time.Now())
	m.mu.Lock()
	defer m.mu.Unlock()
	document, err := m.readRegistry()
	if err != nil {
		return nil, false, err
	}
	libraries := document["libraries"].(map[string]any)
	rawExisting, exists := libraries[libraryID]
	isNew := !exists
	if exists {
		entry, err := entryFromJSON(libraryID, rawExisting)
		if err != nil {
			return nil, false, err
		}
		if entry.Root != resolved {
			return nil, false, libraryError("A different folder already uses this library id. Choose another folder or remove the old registry entry.")
		}
		obj, ok := rawExisting.(map[string]any)
		if !ok {
			return nil, false, libraryError("The library registry entry is damaged.")
		}
		obj["last_opened_at"] = now
	} else {
		libraries[libraryID] = map[string]any{
			"id":             libraryID,
			"root":           resolved,
			"created_at":     now,
			"last_opened_at": now,
			"last_scan_at":   nil,
			"track_count":    0,
			"group_count":    0,
		}
	}
	if err := m.writeRegistry(document); err != nil {
		return nil, false, err
	}
	if service, ok := m.services[libraryID]; ok {
		return service, isNew, nil
	}
	database := NewDatabase(filepath.Join(m.librariesDir, libraryID+".db"))
	if err := database.Initialize(); err != nil {
		return nil, false, err
	}
	service, err := newService(libraryID, resolved, database, m, time.Now)
	if err != nil {
		_ = database.Close()
		return nil, false, err
	}
	m.services[libraryID] = service
	return service, isNew, nil
}

// GetLibrary returns a registered library service, or nil for an unknown id.
func (m *Manager) GetLibrary(libraryID string) (*Service, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if cached, ok := m.services[libraryID]; ok {
		return cached, nil
	}
	document, err := m.readRegistry()
	if err != nil {
		return nil, err
	}
	libraries := document["libraries"].(map[string]any)
	raw, ok := libraries[libraryID]
	if !ok {
		return nil, nil
	}
	entry, err := entryFromJSON(libraryID, raw)
	if err != nil {
		return nil, err
	}
	database := NewDatabase(filepath.Join(m.librariesDir, libraryID+".db"))
	if err := database.Initialize(); err != nil {
		return nil, err
	}
	service, err := newService(libraryID, entry.Root, database, m, time.Now)
	if err != nil {
		_ = database.Close()
		return nil, err
	}
	m.services[libraryID] = service
	return service, nil
}

// ForgetLibrary removes a library from the recent list without touching its
// files, database or quarantine. It refuses while a scan or mutation is active.
func (m *Manager) ForgetLibrary(libraryID string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	service := m.services[libraryID]
	if service != nil {
		if err := service.beginForget(); err != nil {
			return false, err
		}
	}
	document, err := m.readRegistry()
	if err != nil {
		if service != nil {
			service.cancelForget()
		}
		return false, err
	}
	libraries := document["libraries"].(map[string]any)
	_, existed := libraries[libraryID]
	if existed {
		delete(libraries, libraryID)
		if err := m.writeRegistry(document); err != nil {
			if service != nil {
				service.cancelForget()
			}
			return false, err
		}
	}
	delete(m.services, libraryID)
	return existed, nil
}

func (m *Manager) updateSummary(libraryID string, trackCount int, groupCount int, lastScanAt *string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	document, err := m.readRegistry()
	if err != nil {
		log.Printf("Could not read registry while updating library summary: %v", err)
		return
	}
	libraries := document["libraries"].(map[string]any)
	raw, ok := libraries[libraryID].(map[string]any)
	if !ok {
		return
	}
	raw["track_count"] = coerceNonNegativeInt(trackCount)
	raw["group_count"] = coerceNonNegativeInt(groupCount)
	if lastScanAt != nil {
		raw["last_scan_at"] = *lastScanAt
	}
	if err := m.writeRegistry(document); err != nil {
		log.Printf("Could not write registry while updating library summary: %v", err)
	}
}

// Close closes all cached services and their databases.
func (m *Manager) Close() {
	m.mu.Lock()
	services := make([]*Service, 0, len(m.services))
	for _, service := range m.services {
		services = append(services, service)
	}
	m.services = map[string]*Service{}
	m.mu.Unlock()
	for _, service := range services {
		_ = service.Close()
	}
}
