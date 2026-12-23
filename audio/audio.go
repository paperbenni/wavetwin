// Package audio wraps fpcalc and ffprobe. On Linux audio files are passed to
// external tools through an already validated open file descriptor exposed as
// /proc/self/fd/3 (Go ExtraFiles), never by trusting a pathname. The descriptor
// identity is checked before and after every tool call, and non-Linux systems
// fall back to the pathname with the same identity checks.
package audio

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	// ToolTimeout is the maximum runtime of one fpcalc or ffprobe invocation.
	ToolTimeout = 300 * time.Second
	// ProcFDArg is the argument passed to tools on Linux when the open file is
	// provided as child descriptor 3 via exec.Cmd.ExtraFiles.
	ProcFDArg = "/proc/self/fd/3"
)

var useProcFD = runtime.GOOS == "linux" && procFDDirectoryExists()

func procFDDirectoryExists() bool {
	info, err := os.Stat("/proc/self/fd")
	return err == nil && info.IsDir()
}

// ProcessingError describes a failed fingerprint or metadata extraction.
type ProcessingError struct {
	Message string
}

func (e *ProcessingError) Error() string { return e.Message }

// MissingToolsError lists missing external programs and install hints.
type MissingToolsError struct {
	Missing []string
}

func (e *MissingToolsError) Error() string {
	return "Required audio tools are missing: " + strings.Join(e.Missing, ", ") + "."
}

// Metadata is the audio metadata extracted with ffprobe.
type Metadata struct {
	Filename   string
	Duration   float64
	Bitrate    int64
	SampleRate int64
	Codec      string
	Title      string
	Artist     string
	Album      string
}

// UsesProcFD reports whether tools receive /proc/self/fd/3 instead of a path.
func UsesProcFD() bool { return useProcFD }

// ToolInputPath mirrors V1 tool_input_path for callers that pass an explicit
// descriptor through ExtraFiles. On Linux the child descriptor is always 3;
// other platforms use the fallback pathname.
func ToolInputPath(fallbackPath string) string {
	if useProcFD {
		return ProcFDArg
	}
	return fallbackPath
}

// MissingAudioTools returns display names for missing fpcalc or ffprobe.
func MissingAudioTools() []string {
	var missing []string
	for _, item := range []struct{ tool, pkg string }{
		{"fpcalc", "libchromaprint-tools"},
		{"ffprobe", "ffmpeg"},
	} {
		if _, err := exec.LookPath(item.tool); err != nil {
			missing = append(missing, fmt.Sprintf("%s (%s)", item.tool, item.pkg))
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		cmd := exec.CommandContext(ctx, item.tool, "-version")
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		err := cmd.Run()
		cancel()
		if err != nil {
			missing = append(missing, fmt.Sprintf("%s (%s)", item.tool, item.pkg))
		}
	}
	return missing
}

// EnsureAudioTools returns MissingToolsError when fpcalc or ffprobe is absent.
func EnsureAudioTools() error {
	missing := MissingAudioTools()
	if len(missing) > 0 {
		return &MissingToolsError{Missing: missing}
	}
	return nil
}

// InstallHintText returns plain install instructions for both tools.
func InstallHintText() string {
	return "Install fpcalc (libchromaprint-tools) and ffprobe (ffmpeg):\n" +
		"  Debian/Ubuntu: sudo apt install libchromaprint-tools ffmpeg\n" +
		"  macOS: brew install chromaprint ffmpeg"
}

type fileIdentity struct {
	info os.FileInfo
}

func captureIdentity(f *os.File) (fileIdentity, error) {
	info, err := f.Stat()
	if err != nil {
		return fileIdentity{}, &ProcessingError{Message: "Could not inspect audio file: " + err.Error()}
	}
	return fileIdentity{info: info}, nil
}

func sameIdentity(a, b fileIdentity) bool {
	if a.info == nil || b.info == nil {
		return false
	}
	if !a.info.Mode().IsRegular() || !b.info.Mode().IsRegular() {
		return false
	}
	if !os.SameFile(a.info, b.info) {
		return false
	}
	if a.info.Size() != b.info.Size() {
		return false
	}
	return a.info.ModTime().UnixNano() == b.info.ModTime().UnixNano()
}

func runTool(tool string, args []string, extra *os.File, description string) (string, error) {
	if _, err := exec.LookPath(tool); err != nil {
		return "", &ProcessingError{Message: tool + " is not installed."}
	}
	ctx, cancel := context.WithTimeout(context.Background(), ToolTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, tool, args...)
	if extra != nil {
		cmd.ExtraFiles = []*os.File{extra}
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return "", &ProcessingError{Message: description + " timed out."}
	}
	if err != nil {
		var execErr *exec.Error
		if errors.As(err, &execErr) {
			return "", &ProcessingError{Message: tool + " is not installed."}
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			detailText := strings.TrimSpace(stderr.String())
			if detailText == "" {
				detailText = strings.TrimSpace(stdout.String())
			}
			summary := fmt.Sprintf("exit code %d", exitErr.ExitCode())
			if detailText != "" {
				lines := strings.Split(detailText, "\n")
				last := strings.TrimSpace(lines[len(lines)-1])
				if len(last) > 300 {
					last = last[:300]
				}
				if last != "" {
					summary = last
				}
			}
			return "", &ProcessingError{Message: description + " failed: " + summary}
		}
		return "", &ProcessingError{Message: description + " could not run: " + err.Error()}
	}
	return stdout.String(), nil
}

// toolArgsWithInput builds arguments where inputPath is either ProcFDArg or
// the validated fallback path. It returns the extra file to pass when using fd 3.
func prepareOpenFile(f *os.File, argsFor func(input string) []string) ([]string, *os.File, fileIdentity, error) {
	if f == nil {
		return nil, nil, fileIdentity{}, &ProcessingError{Message: "No audio file was provided."}
	}
	before, err := captureIdentity(f)
	if err != nil {
		return nil, nil, fileIdentity{}, err
	}
	if useProcFD {
		return argsFor(ProcFDArg), f, before, nil
	}
	name := f.Name()
	if name == "" {
		return nil, nil, fileIdentity{}, &ProcessingError{Message: "Audio file has no pathname on this platform."}
	}
	return argsFor(name), nil, before, nil
}

func verifyAfter(f *os.File, before fileIdentity) error {
	after, err := captureIdentity(f)
	if err != nil {
		return err
	}
	if !sameIdentity(before, after) {
		return &ProcessingError{Message: "The file changed while it was being processed."}
	}
	return nil
}

func fpcalcArgs(input string) []string {
	return []string{"-length", "0", "-raw", "-json", input}
}

func ffprobeArgs(input string) []string {
	return []string{
		"-v", "quiet",
		"-show_format",
		"-show_streams",
		"-select_streams", "a:0",
		"-of", "json",
		input,
	}
}

// FingerprintOpenFile fingerprints an already validated open file using
// full-length fpcalc (-length 0), verifying descriptor identity before/after.
func FingerprintOpenFile(f *os.File) ([]int64, float64, error) {
	args, extra, before, err := prepareOpenFile(f, fpcalcArgs)
	if err != nil {
		return nil, 0, err
	}
	output, err := runTool("fpcalc", args, extra, "fpcalc")
	if err != nil {
		return nil, 0, err
	}
	if err := verifyAfter(f, before); err != nil {
		return nil, 0, err
	}
	return parseFpcalcOutput(output)
}

// ProbeOpenFile extracts ffprobe metadata from an open file, verifying the
// descriptor identity before and after the tool run.
func ProbeOpenFile(f *os.File) (Metadata, error) {
	args, extra, before, err := prepareOpenFile(f, ffprobeArgs)
	if err != nil {
		return Metadata{}, err
	}
	output, err := runTool("ffprobe", args, extra, "ffprobe")
	if err != nil {
		return Metadata{}, err
	}
	if err := verifyAfter(f, before); err != nil {
		return Metadata{}, err
	}
	return parseFfprobeOutput(output, f.Name())
}

func openNoFollow(path string) (*os.File, error) {
	return openFileNoFollow(path)
}

// FingerprintPath fingerprints a pathname by first opening a regular file (with
// O_NOFOLLOW on Linux) and passing the validated descriptor to fpcalc.
func FingerprintPath(path string) ([]int64, float64, error) {
	f, err := openNoFollow(path)
	if err != nil {
		return nil, 0, &ProcessingError{Message: "Cannot open audio file " + path + ": " + err.Error()}
	}
	defer f.Close()
	return FingerprintOpenFile(f)
}

// ProbePath probes a pathname through a validated open descriptor.
func ProbePath(path string) (Metadata, error) {
	f, err := openNoFollow(path)
	if err != nil {
		return Metadata{}, &ProcessingError{Message: "Cannot open audio file " + path + ": " + err.Error()}
	}
	defer f.Close()
	return ProbeOpenFile(f)
}

// FingerprintFile is an alias of FingerprintPath matching V1 naming.
func FingerprintFile(path string) ([]int64, float64, error) { return FingerprintPath(path) }

// ProbeFile is an alias of ProbePath matching V1 naming.
func ProbeFile(path string) (Metadata, error) { return ProbePath(path) }

func parseFpcalcOutput(output string) ([]int64, float64, error) {
	decoder := json.NewDecoder(strings.NewReader(output))
	decoder.UseNumber()
	var payload map[string]any
	if err := decoder.Decode(&payload); err != nil {
		return nil, 0, &ProcessingError{Message: "fpcalc returned unreadable output."}
	}
	raw, exists := payload["fingerprint"]
	if !exists || raw == nil {
		return nil, 0, &ProcessingError{Message: "fpcalc returned no fingerprint."}
	}
	values := []int64{}
	switch typed := raw.(type) {
	case []any:
		for _, item := range typed {
			value, ok := parseFingerprintElement(item)
			if !ok {
				return nil, 0, &ProcessingError{Message: "fpcalc returned an invalid fingerprint."}
			}
			values = append(values, value)
		}
	case string:
		for _, part := range strings.Split(typed, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			value, err := strconv.ParseInt(part, 10, 64)
			if err != nil {
				return nil, 0, &ProcessingError{Message: "fpcalc returned an invalid fingerprint."}
			}
			values = append(values, value)
		}
	default:
		return nil, 0, &ProcessingError{Message: "fpcalc returned no fingerprint."}
	}
	if len(values) == 0 {
		return nil, 0, &ProcessingError{Message: "fpcalc returned an empty fingerprint."}
	}
	duration := 0.0
	if d, ok := payload["duration"]; ok {
		if parsed, ok := parseFloatValue(d); ok {
			duration = parsed
		}
	}
	return values, duration, nil
}

func parseFingerprintElement(item any) (int64, bool) {
	switch typed := item.(type) {
	case json.Number:
		if value, err := typed.Int64(); err == nil {
			return value, true
		}
		if f, err := strconv.ParseFloat(typed.String(), 64); err == nil {
			return int64(f), true
		}
		return 0, false
	case string:
		value, err := strconv.ParseInt(strings.TrimSpace(typed), 10, 64)
		if err != nil {
			return 0, false
		}
		return value, true
	case float64:
		return int64(typed), true
	case int:
		return int64(typed), true
	case int64:
		return typed, true
	default:
		return 0, false
	}
}

func parseFloatValue(value any) (float64, bool) {
	switch typed := value.(type) {
	case json.Number:
		f, err := typed.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(typed), 64)
		return f, err == nil
	case float64:
		return typed, true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	default:
		return 0, false
	}
}

func parseIntValue(value any) (int64, bool) {
	switch typed := value.(type) {
	case json.Number:
		if v, err := typed.Int64(); err == nil {
			return v, true
		}
		if f, err := typed.Float64(); err == nil {
			return int64(f), true
		}
		return 0, false
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(typed), 64)
		if err != nil {
			return 0, false
		}
		return int64(f), true
	case float64:
		return int64(typed), true
	case int:
		return int64(typed), true
	case int64:
		return typed, true
	default:
		return 0, false
	}
}

func asMap(value any) map[string]any {
	if m, ok := value.(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

func tagValue(lowered map[string]any, names ...string) string {
	for _, name := range names {
		if value, ok := lowered[name]; ok {
			if text, ok := value.(string); ok {
				trimmed := strings.TrimSpace(text)
				if trimmed != "" {
					return trimmed
				}
			}
		}
	}
	return ""
}

func mergeLoweredTags(streamTags map[string]any, formatTags map[string]any) map[string]any {
	lowered := make(map[string]any, len(streamTags)+len(formatTags))
	apply := func(tags map[string]any) {
		keys := make([]string, 0, len(tags))
		for key := range tags {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			lowered[strings.ToLower(key)] = tags[key]
		}
	}
	apply(streamTags)
	apply(formatTags)
	return lowered
}

func parseFfprobeOutput(output string, inputPath string) (Metadata, error) {
	decoder := json.NewDecoder(strings.NewReader(output))
	decoder.UseNumber()
	var payload map[string]any
	if err := decoder.Decode(&payload); err != nil {
		return Metadata{}, &ProcessingError{Message: "ffprobe returned unreadable output."}
	}
	rawStreams, _ := payload["streams"].([]any)
	if len(rawStreams) == 0 {
		return Metadata{}, &ProcessingError{Message: "ffprobe found no audio stream."}
	}
	audioStream := asMap(rawStreams[0])
	formatInfo := asMap(payload["format"])
	streamTags := asMap(audioStream["tags"])
	formatTags := asMap(formatInfo["tags"])
	mergedTags := mergeLoweredTags(streamTags, formatTags)

	duration, _ := parseFloatValue(formatInfo["duration"])
	if duration <= 0 {
		duration, _ = parseFloatValue(audioStream["duration"])
	}
	bitrate, _ := parseIntValue(formatInfo["bit_rate"])
	if bitrate <= 0 {
		bitrate, _ = parseIntValue(audioStream["bit_rate"])
	}
	sampleRate, _ := parseIntValue(audioStream["sample_rate"])
	codec := "unknown"
	if value, ok := audioStream["codec_name"]; ok && value != nil {
		text := strings.TrimSpace(fmt.Sprint(value))
		if text != "" && text != "<nil>" {
			codec = text
		}
	}
	filename := ""
	if value, ok := formatInfo["filename"]; ok && value != nil {
		if text, ok := value.(string); ok {
			filename = text
		}
	}
	if filename == "" {
		filename = filepath.Base(inputPath)
	}
	return Metadata{
		Filename:   filename,
		Duration:   duration,
		Bitrate:    bitrate,
		SampleRate: sampleRate,
		Codec:      codec,
		Title:      tagValue(mergedTags, "title"),
		Artist:     tagValue(mergedTags, "artist"),
		Album:      tagValue(mergedTags, "album"),
	}, nil
}
