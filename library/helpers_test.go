package library

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"app/audio"
)

var (
	testFP      = []int64{1, 2, 3, 4, 5}
	testOtherFP = []int64{9, 8, 7, 6, 5}
)

type fakeClock struct {
	now time.Time
}

func (c *fakeClock) Now() time.Time          { return c.now }
func (c *fakeClock) Advance(d time.Duration) { c.now = c.now.Add(d) }

func fingerprintCSV(fp []int64) []byte {
	parts := make([]string, len(fp))
	for i, value := range fp {
		parts[i] = strconv.FormatInt(value, 10)
	}
	return []byte(strings.Join(parts, ","))
}

func parseFingerprintCSV(data []byte) ([]int64, error) {
	var values []int64
	for _, part := range strings.Split(string(data), ",") {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}
		value, err := strconv.ParseInt(trimmed, 10, 64)
		if err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	if len(values) == 0 {
		return nil, errors.New("empty fingerprint")
	}
	return values, nil
}

func readOpenFile(f *os.File) ([]byte, error) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	_, _ = f.Seek(0, io.SeekStart)
	return data, nil
}

func useFakeAudio(t *testing.T) {
	t.Helper()
	origFP := fingerprintOpenFile
	origProbe := probeOpenFile
	fingerprintOpenFile = func(f *os.File) ([]int64, float64, error) {
		data, err := readOpenFile(f)
		if err != nil {
			return nil, 0, err
		}
		fp, err := parseFingerprintCSV(data)
		if err != nil {
			return nil, 0, &audio.ProcessingError{Message: "fpcalc returned an invalid fingerprint."}
		}
		return fp, 10.0, nil
	}
	probeOpenFile = func(f *os.File) (audio.Metadata, error) {
		name := f.Name()
		if link, err := os.Readlink(fmt.Sprintf("/proc/self/fd/%d", f.Fd())); err == nil {
			name = link
		}
		return audio.Metadata{
			Filename:   filepath.Base(name),
			Duration:   10.0,
			Bitrate:    128000,
			SampleRate: 44100,
			Codec:      "mp3",
		}, nil
	}
	t.Cleanup(func() {
		fingerprintOpenFile = origFP
		probeOpenFile = origProbe
	})
}

func useRealAudio(t *testing.T) {
	t.Helper()
	if err := audio.EnsureAudioTools(); err != nil {
		t.Skipf("audio tools missing: %v", err)
	}
	origFP := fingerprintOpenFile
	origProbe := probeOpenFile
	fingerprintOpenFile = audio.FingerprintOpenFile
	probeOpenFile = audio.ProbeOpenFile
	t.Cleanup(func() {
		fingerprintOpenFile = origFP
		probeOpenFile = origProbe
	})
}

type seedSpec struct {
	Relative    string
	Fingerprint []int64
	Duration    float64
	Content     []byte
	Bitrate     int64
	SampleRate  int64
	Codec       string
	Title       string
	Artist      string
	Album       string
}

func defaultSpecs() []seedSpec {
	return []seedSpec{
		{Relative: "keeper.flac", Fingerprint: testFP, Duration: 10.0, Bitrate: 320000, SampleRate: 96000, Codec: "flac"},
		{Relative: "low/copy1.mp3", Fingerprint: testFP, Duration: 10.0, Bitrate: 128000, SampleRate: 44100, Codec: "mp3"},
		{Relative: "copy2.ogg", Fingerprint: testFP, Duration: 10.0, Bitrate: 128000, SampleRate: 44100, Codec: "ogg"},
	}
}

func testManager(t *testing.T) (*Manager, string) {
	t.Helper()
	dataDir := filepath.Join(t.TempDir(), "data")
	manager, err := NewManager(dataDir)
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	t.Cleanup(manager.Close)
	return manager, dataDir
}

func seedLibrary(t *testing.T, manager *Manager, root string, specs []seedSpec) (*Service, map[string]int64) {
	t.Helper()
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	resolved, err := ResolveLibraryRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	discovered := make([]DiscoveredFile, 0, len(specs))
	for _, spec := range specs {
		path := filepath.Join(resolved, filepath.FromSlash(spec.Relative))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		content := spec.Content
		if content == nil {
			content = fingerprintCSV(spec.Fingerprint)
		}
		if err := os.WriteFile(path, content, 0o644); err != nil {
			t.Fatal(err)
		}
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		discovered = append(discovered, DiscoveredFile{
			Path:     path,
			Filename: filepath.Base(path),
			Size:     info.Size(),
			Mtime:    float64(info.ModTime().Unix()) + float64(info.ModTime().Nanosecond())/1e9,
		})
	}
	service, _, err := manager.OpenLibrary(resolved)
	if err != nil {
		t.Fatalf("open library: %v", err)
	}
	if _, err := service.db.SyncDiscovered(discovered); err != nil {
		t.Fatalf("sync discovered: %v", err)
	}
	pending, err := service.db.PendingTracks()
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]Track{}
	for _, track := range pending {
		byPath[track.Path] = track
	}
	ids := map[string]int64{}
	for _, spec := range specs {
		path := filepath.Join(resolved, filepath.FromSlash(spec.Relative))
		track, ok := byPath[path]
		if !ok {
			t.Fatalf("pending track not found for %s", path)
		}
		duration := spec.Duration
		if duration == 0 {
			duration = 10.0
		}
		codec := spec.Codec
		if codec == "" {
			codec = "mp3"
		}
		if err := service.db.MarkTrackProcessed(
			track.ID, spec.Fingerprint, filepath.Base(path), duration,
			spec.Bitrate, spec.SampleRate, codec, spec.Title, spec.Artist, spec.Album,
		); err != nil {
			t.Fatalf("mark processed: %v", err)
		}
		ids[spec.Relative] = track.ID
	}
	service.invalidateCache()
	return service, ids
}

func makeLibrary(t *testing.T, specs []seedSpec) (*Manager, *Service, map[string]int64) {
	t.Helper()
	useFakeAudio(t)
	manager, _ := testManager(t)
	if specs == nil {
		specs = defaultSpecs()
	}
	root := filepath.Join(t.TempDir(), "music")
	service, ids := seedLibrary(t, manager, root, specs)
	return manager, service, ids
}

func fileMap(root string) map[string][]byte {
	result := map[string][]byte{}
	var walk func(dir string)
	walk = func(dir string) {
		entries, _ := os.ReadDir(dir)
		for _, entry := range entries {
			if entry.Name() == ".wavetwin" {
				continue
			}
			full := filepath.Join(dir, entry.Name())
			if entry.IsDir() {
				walk(full)
				continue
			}
			data, err := os.ReadFile(full)
			if err == nil {
				rel, _ := filepath.Rel(root, full)
				result[filepath.ToSlash(rel)] = data
			}
		}
	}
	walk(root)
	return result
}

func writeToneWAV(t *testing.T, path string, seconds float64, rate int, freq float64, seed int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	frames := int(seconds * float64(rate))
	data := new(bytes.Buffer)
	if seed != 0 {
		state := uint64(seed)*2862933555777941757 + 3037000493
		for i := 0; i < frames; i++ {
			state = state*6364136223846793005 + 1442695040888963407
			value := int16(int64(state>>33)%24000 - 12000)
			_ = binary.Write(data, binary.LittleEndian, value)
		}
	} else {
		for i := 0; i < frames; i++ {
			tt := float64(i) / float64(rate)
			sweep := freq + 80.0*math.Sin(2*math.Pi*1.5*tt)
			mod := 0.6 + 0.4*math.Sin(2*math.Pi*0.7*tt)
			val := int16(12000.0 * mod * math.Sin(2*math.Pi*sweep*tt))
			_ = binary.Write(data, binary.LittleEndian, val)
		}
	}
	out := new(bytes.Buffer)
	out.WriteString("RIFF")
	_ = binary.Write(out, binary.LittleEndian, uint32(36+data.Len()))
	out.WriteString("WAVEfmt ")
	_ = binary.Write(out, binary.LittleEndian, uint32(16))
	_ = binary.Write(out, binary.LittleEndian, uint16(1))
	_ = binary.Write(out, binary.LittleEndian, uint16(1))
	_ = binary.Write(out, binary.LittleEndian, uint32(rate))
	_ = binary.Write(out, binary.LittleEndian, uint32(rate*2))
	_ = binary.Write(out, binary.LittleEndian, uint16(2))
	_ = binary.Write(out, binary.LittleEndian, uint16(16))
	out.WriteString("data")
	_ = binary.Write(out, binary.LittleEndian, uint32(data.Len()))
	out.Write(data.Bytes())
	if err := os.WriteFile(path, out.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeSignatureWAV(t *testing.T, path string, prefixSeconds, tailSeconds float64, seed int, rate int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	oneSecond := make([]int16, rate)
	for i := 0; i < rate; i++ {
		val := 12000 * math.Sin(2*math.Pi*(220+80*math.Sin(2*math.Pi*1.5*float64(i)/float64(rate)))*float64(i)/float64(rate))
		oneSecond[i] = int16(val)
	}
	totalPrefix := int(float64(rate) * prefixSeconds)
	data := new(bytes.Buffer)
	for i := 0; i < totalPrefix; i++ {
		_ = binary.Write(data, binary.LittleEndian, oneSecond[i%rate])
	}
	state := uint64(seed)*2862933555777941757 + 3037000499
	totalTail := int(float64(rate) * tailSeconds)
	for i := 0; i < totalTail; i++ {
		state = state*6364136223846793005 + 1442695040888963407
		val := int16(int64(state>>33)%12000 - 6000)
		_ = binary.Write(data, binary.LittleEndian, val)
	}
	out := new(bytes.Buffer)
	out.WriteString("RIFF")
	_ = binary.Write(out, binary.LittleEndian, uint32(36+data.Len()))
	out.WriteString("WAVEfmt ")
	_ = binary.Write(out, binary.LittleEndian, uint32(16))
	_ = binary.Write(out, binary.LittleEndian, uint16(1))
	_ = binary.Write(out, binary.LittleEndian, uint16(1))
	_ = binary.Write(out, binary.LittleEndian, uint32(rate))
	_ = binary.Write(out, binary.LittleEndian, uint32(rate*2))
	_ = binary.Write(out, binary.LittleEndian, uint16(2))
	_ = binary.Write(out, binary.LittleEndian, uint16(16))
	out.WriteString("data")
	_ = binary.Write(out, binary.LittleEndian, uint32(data.Len()))
	out.Write(data.Bytes())
	if err := os.WriteFile(path, out.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func findTrack(t *testing.T, service *Service, relative string) Track {
	t.Helper()
	tracks, err := service.db.AllTracks()
	if err != nil {
		t.Fatal(err)
	}
	for _, track := range tracks {
		if track.Path == filepath.Join(service.root, filepath.FromSlash(relative)) {
			return track
		}
	}
	t.Fatalf("track not found: %s", relative)
	return Track{}
}

func requireCode(t *testing.T, err error, code ErrorCode) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error code %s, got nil", code)
	}
	if CodeOf(err) != code {
		t.Fatalf("expected code %s, got %q (%v)", code, CodeOf(err), err)
	}
}

func sortedFileNames(root string) []string {
	files := fileMap(root)
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func pathExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func testNowISO() string { return "2026-01-01T00:00:00+00:00" }

func jsonMarshalIndent(value any) ([]byte, error) {
	payload, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(payload, '\n'), nil
}

func jsonNewDecoderBytes(data []byte) *json.Decoder {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	return decoder
}
