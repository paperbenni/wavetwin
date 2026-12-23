package library

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// RootIdentity is the device/inode pair captured when a library is opened.
type RootIdentity struct {
	Dev uint64
	Ino uint64
}

// FileIdentity is device, inode, size and nanosecond mtime of a file.
type FileIdentity struct {
	Dev     uint64
	Ino     uint64
	Size    int64
	MtimeNs int64
}

// StatInfo is lstat-like metadata from an open directory descriptor.
type StatInfo struct {
	Mode    uint32
	Dev     uint64
	Ino     uint64
	Size    int64
	MtimeNs int64
	Mtime   float64
}

func (s StatInfo) IsSymlink() bool { return s.Mode&unix.S_IFMT == unix.S_IFLNK }
func (s StatInfo) IsDir() bool     { return s.Mode&unix.S_IFMT == unix.S_IFDIR }
func (s StatInfo) IsRegular() bool { return s.Mode&unix.S_IFMT == unix.S_IFREG }

func statInfoFromUnix(st *unix.Stat_t) StatInfo {
	return StatInfo{
		Mode:    uint32(st.Mode),
		Dev:     uint64(st.Dev),
		Ino:     uint64(st.Ino),
		Size:    int64(st.Size),
		MtimeNs: int64(st.Mtim.Sec)*1_000_000_000 + int64(st.Mtim.Nsec),
		Mtime:   float64(st.Mtim.Sec) + float64(st.Mtim.Nsec)/1e9,
	}
}

const dirOpenFlags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC

// ResolveLibraryRoot resolves and validates a library folder.
func ResolveLibraryRoot(root string) (string, error) {
	candidate := expandHome(root)
	if !filepath.IsAbs(candidate) {
		if abs, err := filepath.Abs(candidate); err == nil {
			candidate = abs
		}
	}
	candidate = filepath.Clean(candidate)
	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", wrapError(CodeInvalidRoot, fmt.Sprintf("Library folder not found: %s", candidate), err)
	}
	if !filepath.IsAbs(resolved) {
		if abs, err := filepath.Abs(resolved); err == nil {
			resolved = abs
		}
	}
	resolved = filepath.Clean(resolved)
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", newError(CodeInvalidRoot, fmt.Sprintf("Not a folder: %s", resolved))
	}
	return resolved, nil
}

// ValidateRelativePath validates a path stored relative to the library root.
func ValidateRelativePath(relative string) ([]string, error) {
	if relative == "" || strings.ContainsRune(relative, 0) {
		return nil, pathSafetyError("Empty or invalid relative path.")
	}
	if strings.HasPrefix(relative, "/") {
		return nil, pathSafetyError(fmt.Sprintf("Absolute relative path is not allowed: %s", relative))
	}
	parts := strings.Split(relative, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return nil, pathSafetyError(fmt.Sprintf("Unsafe relative path: %s", relative))
		}
		if strings.HasPrefix(part, ".") {
			return nil, pathSafetyError(fmt.Sprintf("Hidden path component is not allowed: %s", relative))
		}
	}
	return parts, nil
}

// RelativePathFor returns the safe POSIX relative path for a path inside root.
func RelativePathFor(root string, path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", pathSafetyError(fmt.Sprintf("Path is not absolute: %s", path))
	}
	cleanedRoot := filepath.Clean(root)
	rel, err := filepath.Rel(cleanedRoot, filepath.Clean(path))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", pathSafetyError(fmt.Sprintf("Path is outside the library root: %s", path))
	}
	relativeText := filepath.ToSlash(rel)
	if _, err := ValidateRelativePath(relativeText); err != nil {
		return "", err
	}
	return relativeText, nil
}

// SafeTargetUnder joins a validated relative path onto the library root.
func SafeTargetUnder(root string, relative string) (string, error) {
	parts, err := ValidateRelativePath(relative)
	if err != nil {
		return "", err
	}
	all := append([]string{root}, parts...)
	return filepath.Join(all...), nil
}

// VerifyLibraryRoot validates that root is a real resolved directory whose
// identity matches expectedIdentity when provided.
func VerifyLibraryRoot(root string, expectedIdentity *RootIdentity) (RootIdentity, error) {
	var st unix.Stat_t
	if err := unix.Lstat(root, &st); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return RootIdentity{}, fileMissingError(fmt.Sprintf("Library folder is missing: %s", root))
		}
		return RootIdentity{}, pathSafetyError(fmt.Sprintf("Cannot inspect the library folder %s: %s", root, err.Error()))
	}
	info := statInfoFromUnix(&st)
	if info.IsSymlink() {
		return RootIdentity{}, pathSafetyError(fmt.Sprintf("Library folder is a symbolic link: %s", root))
	}
	if !info.IsDir() {
		return RootIdentity{}, pathSafetyError(fmt.Sprintf("Library folder is not a directory: %s", root))
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return RootIdentity{}, wrapError(CodePathSafety, fmt.Sprintf("Cannot resolve the library folder %s.", root), err)
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		abs = root
	}
	if filepath.Clean(resolved) != filepath.Clean(abs) {
		return RootIdentity{}, pathSafetyError(fmt.Sprintf("The library folder path no longer resolves to itself: %s", root))
	}
	identity := RootIdentity{Dev: info.Dev, Ino: info.Ino}
	if expectedIdentity != nil && identity != *expectedIdentity {
		return RootIdentity{}, pathSafetyError(fmt.Sprintf("The library folder was replaced after it was opened: %s", root))
	}
	return identity, nil
}

// RootHandle is an opened verified library root directory descriptor.
type RootHandle struct {
	FD       int
	Identity RootIdentity
	Root     string
}

// Close closes the root descriptor.
func (r *RootHandle) Close() {
	if r != nil && r.FD >= 0 {
		unix.Close(r.FD)
		r.FD = -1
	}
}

// OpenVerifiedRoot validates and opens the library root without following a
// final symlink, verifying the opened descriptor identity.
func OpenVerifiedRoot(root string, expectedIdentity *RootIdentity) (*RootHandle, error) {
	identity, err := VerifyLibraryRoot(root, expectedIdentity)
	if err != nil {
		return nil, err
	}
	fd, err := unix.Open(root, dirOpenFlags, 0)
	if err != nil {
		return nil, pathSafetyError(fmt.Sprintf("Cannot open the library folder %s: %s", root, err.Error()))
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return nil, pathSafetyError(fmt.Sprintf("Cannot open the library folder %s: %s", root, err.Error()))
	}
	info := statInfoFromUnix(&st)
	if !info.IsDir() || (RootIdentity{Dev: info.Dev, Ino: info.Ino}) != identity {
		unix.Close(fd)
		return nil, pathSafetyError(fmt.Sprintf("The library folder changed while it was opened: %s", root))
	}
	return &RootHandle{FD: fd, Identity: identity, Root: root}, nil
}

func validateComponent(component string) error {
	if component == "" || component == "." || component == ".." || strings.Contains(component, "/") || strings.ContainsRune(component, 0) {
		return pathSafetyError(fmt.Sprintf("Unsafe path component: %q", component))
	}
	return nil
}

// OpenSubdirFD opens a relative directory path under baseFD without following
// symlinks. Missing components are created when create is true and recorded in
// created (as relative component paths) for rollback cleanup.
func OpenSubdirFD(baseFD int, parts []string, create bool, created *[][]string, prefix []string) (int, error) {
	currentFD, err := unix.Dup(baseFD)
	if err != nil {
		return -1, pathSafetyError("Cannot duplicate directory descriptor: " + err.Error())
	}
	unix.CloseOnExec(currentFD)
	walked := make([]string, 0, len(parts))
	closeCurrent := func() {
		unix.Close(currentFD)
	}
	for _, component := range parts {
		if err := validateComponent(component); err != nil {
			closeCurrent()
			return -1, err
		}
		walked = append(walked, component)
		nextFD, err := unix.Openat(currentFD, component, dirOpenFlags, 0)
		if err != nil {
			if errors.Is(err, unix.ENOENT) {
				if !create {
					closeCurrent()
					return -1, fileMissingError(fmt.Sprintf("Folder is missing: %s", strings.Join(walked, "/")))
				}
				mkErr := unix.Mkdirat(currentFD, component, 0o755)
				if mkErr != nil && !errors.Is(mkErr, unix.EEXIST) {
					closeCurrent()
					return -1, pathSafetyError(fmt.Sprintf("Could not create folder %s: %s", strings.Join(walked, "/"), mkErr.Error()))
				}
				if mkErr == nil && created != nil {
					full := make([]string, 0, len(prefix)+len(walked))
					full = append(full, prefix...)
					full = append(full, walked...)
					*created = append(*created, full)
				}
				nextFD, err = unix.Openat(currentFD, component, dirOpenFlags, 0)
				if err != nil {
					closeCurrent()
					return -1, pathSafetyError(fmt.Sprintf("Could not open folder %s: %s", strings.Join(walked, "/"), err.Error()))
				}
			} else {
				labelParts := append(append([]string{}, prefix...), walked...)
				closeCurrent()
				return -1, pathSafetyError(fmt.Sprintf("Refusing symlink or non-folder %s: %s", strings.Join(labelParts, "/"), err.Error()))
			}
		}
		unix.Close(currentFD)
		currentFD = nextFD
	}
	return currentFD, nil
}

// OpenChildDirFD opens one child directory without following a symlink.
func OpenChildDirFD(parentFD int, name string, create bool) (int, error) {
	if err := validateComponent(name); err != nil {
		return -1, err
	}
	if create {
		if err := unix.Mkdirat(parentFD, name, 0o755); err != nil && !errors.Is(err, unix.EEXIST) {
			return -1, pathSafetyError(fmt.Sprintf("Could not create folder %s: %s", name, err.Error()))
		}
	}
	fd, err := unix.Openat(parentFD, name, dirOpenFlags, 0)
	if err != nil {
		if errors.Is(err, unix.ENOENT) {
			return -1, fileMissingError(fmt.Sprintf("Folder is missing: %s", name))
		}
		return -1, pathSafetyError(fmt.Sprintf("Refusing symlink or non-folder %s: %s", name, err.Error()))
	}
	return fd, nil
}

// ErrPathExists is returned when creating a fresh directory finds it exists.
var ErrPathExists = errors.New("folder already exists")

// CreateChildDirFD creates a fresh child directory and opens it, failing if
// it already exists.
func CreateChildDirFD(parentFD int, name string) (int, error) {
	if err := validateComponent(name); err != nil {
		return -1, err
	}
	if err := unix.Mkdirat(parentFD, name, 0o755); err != nil {
		if errors.Is(err, unix.EEXIST) {
			return -1, fmt.Errorf("%w: %s", ErrPathExists, name)
		}
		return -1, pathSafetyError(fmt.Sprintf("Could not create folder %s: %s", name, err.Error()))
	}
	fd, err := unix.Openat(parentFD, name, dirOpenFlags, 0)
	if err != nil {
		return -1, pathSafetyError(fmt.Sprintf("Could not open created folder %s: %s", name, err.Error()))
	}
	return fd, nil
}

// StatChild returns lstat-like status for one child without following links.
func StatChild(parentFD int, name string) (*StatInfo, error) {
	var st unix.Stat_t
	err := unix.Fstatat(parentFD, name, &st, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) {
		return nil, nil
	}
	if err != nil {
		return nil, pathSafetyError(fmt.Sprintf("Cannot inspect %s: %s", name, err.Error()))
	}
	info := statInfoFromUnix(&st)
	return &info, nil
}

// OpenParentAndNameFD opens the parent directory for a validated relative path.
func OpenParentAndNameFD(rootFD int, parts []string, create bool, created *[][]string) (int, string, error) {
	if len(parts) == 0 {
		return -1, "", pathSafetyError("Empty relative path.")
	}
	parentFD, err := OpenSubdirFD(rootFD, parts[:len(parts)-1], create, created, nil)
	if err != nil {
		return -1, "", err
	}
	return parentFD, parts[len(parts)-1], nil
}

// SnapshotFromStat builds a FileSnapshot from a stat result, rejecting
// symlinks and non-regular files.
func SnapshotFromStat(displayPath string, info *StatInfo) (FileSnapshot, error) {
	if info.IsSymlink() {
		return FileSnapshot{}, pathSafetyError(fmt.Sprintf("Refusing symlink: %s", displayPath))
	}
	if !info.IsRegular() {
		return FileSnapshot{}, pathSafetyError(fmt.Sprintf("Not a regular file: %s", displayPath))
	}
	return FileSnapshot{
		Path:    displayPath,
		Size:    info.Size,
		Mtime:   info.Mtime,
		Device:  info.Dev,
		Inode:   info.Ino,
		MtimeNs: info.MtimeNs,
	}, nil
}

// SnapshotIdentity returns device, inode, size and nanosecond mtime.
func SnapshotIdentity(snapshot FileSnapshot) FileIdentity {
	return FileIdentity{Dev: snapshot.Device, Ino: snapshot.Inode, Size: snapshot.Size, MtimeNs: snapshot.MtimeNs}
}

// SnapshotFromFD returns a regular-file snapshot for an open descriptor.
func SnapshotFromFD(fd int, displayPath string) (FileSnapshot, error) {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return FileSnapshot{}, pathSafetyError(fmt.Sprintf("Cannot inspect open file %s: %s", displayPath, err.Error()))
	}
	info := statInfoFromUnix(&st)
	return SnapshotFromStat(displayPath, &info)
}

// OpenRegularFileFD opens an existing regular non-symlink file beneath dirFD.
func OpenRegularFileFD(dirFD int, parts []string, displayPath string) (*os.File, error) {
	if len(parts) == 0 {
		return nil, pathSafetyError("Empty relative path.")
	}
	parentFD, name, err := OpenParentAndNameFD(dirFD, parts, false, nil)
	if err != nil {
		return nil, err
	}
	defer unix.Close(parentFD)
	fd, err := unix.Openat(parentFD, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, unix.ENOENT) {
			return nil, fileMissingError(fmt.Sprintf("File or folder is missing: %s", displayPath))
		}
		if errors.Is(err, unix.ELOOP) {
			return nil, pathSafetyError(fmt.Sprintf("Refusing symlink: %s", displayPath))
		}
		return nil, pathSafetyError(fmt.Sprintf("Cannot open %s: %s", displayPath, err.Error()))
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return nil, pathSafetyError(fmt.Sprintf("Cannot inspect open file %s: %s", displayPath, err.Error()))
	}
	info := statInfoFromUnix(&st)
	if info.IsSymlink() {
		unix.Close(fd)
		return nil, pathSafetyError(fmt.Sprintf("Refusing symlink: %s", displayPath))
	}
	if !info.IsRegular() {
		unix.Close(fd)
		return nil, pathSafetyError(fmt.Sprintf("Not a regular file: %s", displayPath))
	}
	return os.NewFile(uintptr(fd), displayPath), nil
}

// OpenVerifiedFile opens an existing regular file beneath the verified root.
func OpenVerifiedFile(root string, path string, expectedRoot *RootIdentity) (*os.File, FileSnapshot, error) {
	relative, err := RelativePathFor(root, path)
	if err != nil {
		return nil, FileSnapshot{}, err
	}
	parts, err := ValidateRelativePath(relative)
	if err != nil {
		return nil, FileSnapshot{}, err
	}
	display := filepath.Join(append([]string{root}, parts...)...)
	handle, err := OpenVerifiedRoot(root, expectedRoot)
	if err != nil {
		return nil, FileSnapshot{}, err
	}
	defer handle.Close()
	file, err := OpenRegularFileFD(handle.FD, parts, display)
	if err != nil {
		return nil, FileSnapshot{}, err
	}
	snapshot, err := SnapshotFromFD(int(file.Fd()), display)
	if err != nil {
		file.Close()
		return nil, FileSnapshot{}, err
	}
	return file, snapshot, nil
}

// VerifyOpenFileUnchanged verifies an open descriptor still matches snapshot.
func VerifyOpenFileUnchanged(file *os.File, expected FileSnapshot, displayPath string) (FileSnapshot, error) {
	label := expected.Path
	if label == "" {
		label = displayPath
	}
	current, err := SnapshotFromFD(int(file.Fd()), label)
	if err != nil {
		return FileSnapshot{}, err
	}
	if SnapshotIdentity(current) != SnapshotIdentity(expected) {
		return FileSnapshot{}, fileChangedError(fmt.Sprintf("The file changed while it was being verified: %s", label))
	}
	return current, nil
}

// InspectBeneathRootFD inspects a regular file beneath an open root fd.
func InspectBeneathRootFD(rootFD int, parts []string, displayPath string) (FileSnapshot, error) {
	if len(parts) == 0 {
		return FileSnapshot{}, pathSafetyError("Empty relative path.")
	}
	parentFD, name, err := OpenParentAndNameFD(rootFD, parts, false, nil)
	if err != nil {
		return FileSnapshot{}, err
	}
	info, statErr := StatChild(parentFD, name)
	unix.Close(parentFD)
	if statErr != nil {
		return FileSnapshot{}, statErr
	}
	if info == nil {
		return FileSnapshot{}, fileMissingError(fmt.Sprintf("File or folder is missing: %s", displayPath))
	}
	return SnapshotFromStat(displayPath, info)
}

// InspectFileUnderRoot validates an existing regular file under a verified root.
func InspectFileUnderRoot(root string, path string, expectedRoot *RootIdentity) (FileSnapshot, error) {
	relative, err := RelativePathFor(root, path)
	if err != nil {
		return FileSnapshot{}, err
	}
	parts, err := ValidateRelativePath(relative)
	if err != nil {
		return FileSnapshot{}, err
	}
	display := filepath.Join(append([]string{root}, parts...)...)
	handle, err := OpenVerifiedRoot(root, expectedRoot)
	if err != nil {
		return FileSnapshot{}, err
	}
	defer handle.Close()
	return InspectBeneathRootFD(handle.FD, parts, display)
}

// VerifyPathMatchesSnapshot verifies the pathname still resolves to the file.
func VerifyPathMatchesSnapshot(root string, path string, expected FileSnapshot, expectedRoot *RootIdentity) (FileSnapshot, error) {
	label := expected.Path
	if label == "" {
		label = path
	}
	current, err := InspectFileUnderRoot(root, path, expectedRoot)
	if err != nil {
		return FileSnapshot{}, err
	}
	if SnapshotIdentity(current) != SnapshotIdentity(expected) {
		return FileSnapshot{}, fileChangedError(fmt.Sprintf("The file changed while it was being verified: %s", label))
	}
	return current, nil
}

func listDirNames(dirFD int) ([]string, error) {
	var procFD int
	var err error
	procPath := "/proc/self/fd/" + strconv.Itoa(dirFD)
	procFD, err = unix.Open(procPath, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		dupFD, dupErr := unix.Dup(dirFD)
		if dupErr != nil {
			return nil, dupErr
		}
		unix.CloseOnExec(dupFD)
		if _, seekErr := unix.Seek(dupFD, 0, io.SeekStart); seekErr != nil {
			unix.Close(dupFD)
			return nil, seekErr
		}
		procFD = dupFD
	}
	file := os.NewFile(uintptr(procFD), procPath)
	names, err := file.Readdirnames(-1)
	file.Close()
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	return names, nil
}

func dirIsEmpty(dirFD int) bool {
	names, err := listDirNames(dirFD)
	return err == nil && len(names) == 0
}
