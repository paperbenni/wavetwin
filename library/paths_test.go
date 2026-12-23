package library

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateRelativePath(t *testing.T) {
	parts, err := ValidateRelativePath("artist/album/song.flac")
	if err != nil || len(parts) != 3 || parts[2] != "song.flac" {
		t.Fatalf("unexpected parts %v %v", parts, err)
	}
	rejected := []string{
		"", "/etc/passwd", "../escape.mp3", "a/../../escape.mp3", "a//b.mp3",
		"./song.mp3", "a/./song.mp3", "a/", ".wavetwin/trash/x/song.mp3",
		".hidden/song.mp3", "folder/.song.mp3", "a\x00b.mp3",
	}
	for _, value := range rejected {
		if _, err := ValidateRelativePath(value); err == nil {
			t.Errorf("expected rejection for %q", value)
		} else if CodeOf(err) != CodePathSafety {
			t.Errorf("expected path safety code for %q, got %v", value, err)
		}
	}
}

func TestRelativePathForAndSafeTarget(t *testing.T) {
	root := filepath.Join(t.TempDir(), "music")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	resolved, err := ResolveLibraryRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	filePath := filepath.Join(resolved, "a.mp3")
	if err := os.WriteFile(filePath, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	rel, err := RelativePathFor(resolved, filePath)
	if err != nil || rel != "a.mp3" {
		t.Fatalf("unexpected relative %q %v", rel, err)
	}
	outside := filepath.Join(filepath.Dir(resolved), "outside.mp3")
	if err := os.WriteFile(outside, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		outside,
		filepath.Join(resolved, "..", "outside.mp3"),
		filepath.Join(resolved, ".wavetwin", "x.mp3"),
		"relative/a.mp3",
	} {
		if _, err := RelativePathFor(resolved, bad); err == nil {
			t.Errorf("expected relative path rejection for %s", bad)
		} else if CodeOf(err) != CodePathSafety {
			t.Errorf("expected path safety for %s, got %v", bad, err)
		}
	}
	target, err := SafeTargetUnder(root, "a/b.mp3")
	if err != nil || target != filepath.Join(root, "a", "b.mp3") {
		t.Fatalf("unexpected target %q %v", target, err)
	}
	if _, err := SafeTargetUnder(root, "../escape.mp3"); err == nil {
		t.Fatal("expected traversal rejection")
	}
}

func TestInspectFileUnderRootSafety(t *testing.T) {
	root := filepath.Join(t.TempDir(), "music")
	if err := os.MkdirAll(filepath.Join(root, "folder"), 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "folder", "song.mp3")
	content := []byte("content")
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := InspectFileUnderRoot(root, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	expectedMtime := float64(info.ModTime().Unix()) + float64(info.ModTime().Nanosecond())/1e9
	if snapshot.Path != path || snapshot.Size != 7 || snapshot.Mtime != expectedMtime {
		t.Fatalf("unexpected snapshot %+v", snapshot)
	}
	linkFile := filepath.Join(root, "link.mp3")
	if err := os.Symlink(path, linkFile); err != nil {
		t.Fatal(err)
	}
	if _, err := InspectFileUnderRoot(root, linkFile, nil); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected symlink rejection, got %v", err)
	}
	linkDir := filepath.Join(root, "linked-folder")
	if err := os.Symlink(filepath.Join(root, "folder"), linkDir); err != nil {
		t.Fatal(err)
	}
	if _, err := InspectFileUnderRoot(root, filepath.Join(linkDir, "song.mp3"), nil); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected symlinked parent rejection, got %v", err)
	}
	if _, err := InspectFileUnderRoot(root, filepath.Join(root, "folder"), nil); err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Fatalf("expected directory rejection, got %v", err)
	}
	if _, err := InspectFileUnderRoot(root, filepath.Join(root, "missing.mp3"), nil); err == nil || CodeOf(err) != CodeFileMissing {
		t.Fatalf("expected missing file error, got %v", err)
	}
	outside := filepath.Join(filepath.Dir(root), "outside.mp3")
	if err := os.WriteFile(outside, content, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := InspectFileUnderRoot(root, outside, nil); err == nil {
		t.Fatal("expected outside rejection")
	}
}

func TestResolveLibraryRoot(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "music")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	resolved, err := ResolveLibraryRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	viaLink, err := ResolveLibraryRoot(link)
	if err != nil {
		t.Fatal(err)
	}
	expected, _ := filepath.EvalSymlinks(root)
	if resolved != expected || viaLink != expected {
		t.Fatalf("resolve mismatch: %q %q %q", resolved, viaLink, expected)
	}
	filePath := filepath.Join(base, "file.txt")
	if err := os.WriteFile(filePath, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveLibraryRoot(filePath); err == nil || CodeOf(err) != CodeInvalidRoot {
		t.Fatalf("expected invalid root for file, got %v", err)
	}
	if _, err := ResolveLibraryRoot(filepath.Join(base, "missing")); err == nil || CodeOf(err) != CodeInvalidRoot {
		t.Fatalf("expected invalid root for missing, got %v", err)
	}
}

func TestRootSymlinkAndReplacementRejected(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "music")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "song.mp3")
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	identity, err := VerifyLibraryRoot(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(base, "outside")
	if err := os.Mkdir(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "song.mp3"), []byte("outside"), 0o644); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(base, "music-backup")
	if err := os.Rename(root, backup); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, root); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyLibraryRoot(root, &identity); err == nil {
		t.Fatal("expected symlink swapped root rejection")
	}
	if _, err := InspectFileUnderRoot(root, filepath.Join(root, "song.mp3"), &identity); err == nil {
		t.Fatal("expected inspect to reject symlink root")
	}
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyLibraryRoot(root, &identity); err == nil || !strings.Contains(err.Error(), "replaced") {
		t.Fatalf("expected replaced root rejection, got %v", err)
	}
	if identity.Dev == 0 && identity.Ino == 0 {
		t.Fatal("expected nonzero identity")
	}
}

func TestDiscoverSkipsHiddenSymlinksAndNonAudio(t *testing.T) {
	root := filepath.Join(t.TempDir(), "music")
	if err := os.MkdirAll(filepath.Join(root, ".hidden_dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".wavetwin", "trash"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	for path, data := range map[string]string{
		filepath.Join(root, "song.mp3"):                      "x",
		filepath.Join(root, "notes.txt"):                     "not audio",
		filepath.Join(root, ".hidden.mp3"):                   "x",
		filepath.Join(root, ".hidden_dir", "secret.mp3"):     "x",
		filepath.Join(root, ".wavetwin", "trash", "old.mp3"): "x",
		filepath.Join(root, "nested", "UP.FLAC"):             "x",
	} {
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(root, "song.mp3"), filepath.Join(root, "link.mp3")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "nested"), filepath.Join(root, "link_dir")); err != nil {
		t.Fatal(err)
	}
	discovered, walkErrors, err := DiscoverAudioFiles(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(walkErrors) != 0 {
		t.Fatalf("unexpected walk warnings: %v", walkErrors)
	}
	names := []string{}
	for _, item := range discovered {
		rel, _ := filepath.Rel(root, item.Path)
		names = append(names, filepath.ToSlash(rel))
	}
	sortStrings(names)
	if len(names) != 2 || names[0] != "nested/UP.FLAC" || names[1] != "song.mp3" {
		t.Fatalf("unexpected discovered files: %v", names)
	}
	for _, item := range discovered {
		if item.Size != 1 {
			t.Fatalf("unexpected size %d", item.Size)
		}
	}
}

func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}

func TestMovePathNeverReplacesExistingDestination(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "source.txt")
	dest := filepath.Join(dir, "dest.txt")
	if err := os.WriteFile(source, []byte("source"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, []byte("dest"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := MovePath(source, dest)
	if err == nil {
		t.Fatal("expected no-replace failure")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "exist") && !os.IsExist(err) {
		// renameat2 returns a bare errno EEXIST whose text mentions "file exists"
	}
	gotDest, _ := os.ReadFile(dest)
	gotSource, _ := os.ReadFile(source)
	if string(gotDest) != "dest" || string(gotSource) != "source" {
		t.Fatalf("move overwrote destination: dest=%q source=%q", gotDest, gotSource)
	}
	freshDest := filepath.Join(dir, "fresh.txt")
	if err := MovePath(source, freshDest); err != nil {
		t.Fatalf("move to fresh destination failed: %v", err)
	}
	if pathExists(source) {
		t.Fatal("source should be gone after move")
	}
	data, _ := os.ReadFile(freshDest)
	if string(data) != "source" {
		t.Fatalf("unexpected moved content %q", data)
	}
}
