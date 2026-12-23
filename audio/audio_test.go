package audio

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeWAV(t *testing.T, path string, seconds float64, rate int, freq float64, tags map[string]string) {
	t.Helper()
	frames := int(seconds * float64(rate))
	data := new(bytes.Buffer)
	for i := 0; i < frames; i++ {
		tt := float64(i) / float64(rate)
		sweep := freq + 80.0*math.Sin(2*math.Pi*1.5*tt)
		mod := 0.6 + 0.4*math.Sin(2*math.Pi*0.7*tt)
		val := int16(12000.0 * mod * math.Sin(2*math.Pi*sweep*tt))
		binary.Write(data, binary.LittleEndian, val)
	}
	var out bytes.Buffer
	out.WriteString("RIFF")
	riffSizePlaceholder := out.Len()
	binary.Write(&out, binary.LittleEndian, uint32(0))
	out.WriteString("WAVE")
	out.WriteString("fmt ")
	binary.Write(&out, binary.LittleEndian, uint32(16))
	binary.Write(&out, binary.LittleEndian, uint16(1))
	binary.Write(&out, binary.LittleEndian, uint16(1))
	binary.Write(&out, binary.LittleEndian, uint32(rate))
	binary.Write(&out, binary.LittleEndian, uint32(rate*2))
	binary.Write(&out, binary.LittleEndian, uint16(2))
	binary.Write(&out, binary.LittleEndian, uint16(16))
	out.WriteString("data")
	binary.Write(&out, binary.LittleEndian, uint32(data.Len()))
	out.Write(data.Bytes())
	if len(tags) > 0 {
		order := []struct{ key, id string }{{"title", "INAM"}, {"artist", "IART"}, {"album", "IPRD"}}
		info := new(bytes.Buffer)
		info.WriteString("INFO")
		for _, item := range order {
			value, ok := tags[item.key]
			if !ok || value == "" {
				continue
			}
			info.WriteString(item.id)
			payload := append([]byte(value), 0)
			binary.Write(info, binary.LittleEndian, uint32(len(payload)))
			info.Write(payload)
			if len(payload)%2 == 1 {
				info.WriteByte(0)
			}
		}
		out.WriteString("LIST")
		binary.Write(&out, binary.LittleEndian, uint32(info.Len()))
		out.Write(info.Bytes())
	}
	raw := out.Bytes()
	binary.LittleEndian.PutUint32(raw[riffSizePlaceholder:riffSizePlaceholder+4], uint32(len(raw)-8))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func requireTools(t *testing.T) {
	t.Helper()
	if err := EnsureAudioTools(); err != nil {
		t.Skipf("audio tools missing: %v", err)
	}
}

func TestRealToolsViaOpenDescriptor(t *testing.T) {
	requireTools(t)
	if !UsesProcFD() {
		t.Skip("Linux /proc/self/fd is not available")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "tone.wav")
	writeWAV(t, path, 4.0, 22050, 220.0, map[string]string{
		"title":  "Test Title",
		"artist": "Test Artist",
		"album":  "Test Album",
	})
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	start := time.Now()
	fp, dur, err := FingerprintOpenFile(f)
	if err != nil {
		t.Fatalf("fingerprint open file: %v", err)
	}
	if len(fp) == 0 {
		t.Fatalf("expected a real fingerprint, got none")
	}
	if dur < 3.5 || dur > 4.5 {
		t.Fatalf("unexpected fpcalc duration %v", dur)
	}
	meta, err := ProbeOpenFile(f)
	if err != nil {
		t.Fatalf("probe open file: %v", err)
	}
	if meta.Duration < 3.5 || meta.Duration > 4.5 {
		t.Fatalf("unexpected ffprobe duration %v", meta.Duration)
	}
	if meta.SampleRate != 22050 {
		t.Fatalf("sample rate got %d want 22050", meta.SampleRate)
	}
	if meta.Codec != "pcm_s16le" {
		t.Fatalf("codec got %q", meta.Codec)
	}
	if meta.Bitrate <= 0 {
		t.Fatalf("expected positive bitrate, got %d", meta.Bitrate)
	}
	if meta.Title != "Test Title" || meta.Artist != "Test Artist" || meta.Album != "Test Album" {
		t.Fatalf("tags got title=%q artist=%q album=%q", meta.Title, meta.Artist, meta.Album)
	}
	if time.Since(start) > 60*time.Second {
		t.Fatalf("tools were unexpectedly slow: %s", time.Since(start))
	}
	if ToolInputPath(path) != ProcFDArg {
		t.Fatalf("expected proc fd argument, got %q", ToolInputPath(path))
	}
}

func TestPathConvenienceAndDeterminism(t *testing.T) {
	requireTools(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "tone.wav")
	writeWAV(t, path, 3.0, 22050, 330.0, nil)
	fp1, dur1, err := FingerprintFile(path)
	if err != nil {
		t.Fatal(err)
	}
	fp2, dur2, err := FingerprintFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(fp1) == 0 || len(fp1) != len(fp2) {
		t.Fatalf("fingerprint lengths differ: %d vs %d", len(fp1), len(fp2))
	}
	for i := range fp1 {
		if fp1[i] != fp2[i] {
			t.Fatalf("fingerprint deterministic mismatch at %d", i)
		}
	}
	if math.Abs(dur1-dur2) > 0.001 || dur1 < 2.5 {
		t.Fatalf("unexpected durations %v %v", dur1, dur2)
	}
	meta, err := ProbeFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if meta.SampleRate != 22050 || meta.Duration < 2.5 {
		t.Fatalf("unexpected metadata %+v", meta)
	}
}

func TestIdentityChangeDetected(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tone.wav")
	writeWAV(t, path, 1.0, 8000, 220.0, nil)
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	before, err := captureIdentity(f)
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyAfter(f, before); err != nil {
		t.Fatalf("unchanged file rejected: %v", err)
	}
	// Rewriting the file changes identity and must be caught.
	writeWAV(t, path, 2.0, 8000, 220.0, nil)
	if err := verifyAfter(f, before); err == nil {
		t.Fatal("expected identity change error")
	}
}

func TestInvalidAudioProducesProcessingError(t *testing.T) {
	requireTools(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "broken.wav")
	if err := os.WriteFile(path, []byte("this is not audio"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := FingerprintFile(path); err == nil {
		t.Fatal("expected fpcalc error for broken audio")
	} else {
		var procErr *ProcessingError
		if !errors.As(err, &procErr) {
			t.Fatalf("expected ProcessingError, got %T", err)
		}
	}
	if _, err := ProbeFile(path); err == nil {
		t.Fatal("expected ffprobe error for broken audio")
	}
}

func TestParseFpcalcOutputVariants(t *testing.T) {
	fp, dur, err := parseFpcalcOutput(`{"fingerprint":[1,2,3],"duration":12.5}`)
	if err != nil || len(fp) != 3 || fp[2] != 3 || dur != 12.5 {
		t.Fatalf("list fingerprint parse: %v %v %v", fp, dur, err)
	}
	fp, _, err = parseFpcalcOutput(`{"fingerprint":" 4, 5 ,6,","duration":"7"}`)
	if err != nil || len(fp) != 3 || fp[0] != 4 || fp[2] != 6 {
		t.Fatalf("string fingerprint parse: %v %v", fp, err)
	}
	for _, bad := range []string{`not json`, `{}`, `{"fingerprint":[]}`, `{"fingerprint":"1,x"}`, `{"fingerprint":[1,"x"]}`} {
		if _, _, err := parseFpcalcOutput(bad); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}
}

func TestParseFfprobeOutputVariants(t *testing.T) {
	payload := `{"streams":[{"codec_name":"flac","sample_rate":"44100","bit_rate":"700000","duration":"0","tags":{"title":"Stream Title","artist":"Stream Artist"}}],"format":{"filename":"/music/song.flac","duration":"42.5","bit_rate":"900000","tags":{"TITLE":"Format Title","ALBUM":" Format Album "}}}`
	meta, err := parseFfprobeOutput(payload, "/proc/self/fd/3")
	if err != nil {
		t.Fatal(err)
	}
	if meta.Filename != "/music/song.flac" || meta.Duration != 42.5 || meta.Bitrate != 900000 {
		t.Fatalf("unexpected format metadata %+v", meta)
	}
	if meta.SampleRate != 44100 || meta.Codec != "flac" {
		t.Fatalf("unexpected stream metadata %+v", meta)
	}
	if meta.Title != "Format Title" || meta.Artist != "Stream Artist" || meta.Album != "Format Album" {
		t.Fatalf("unexpected tags %+v", meta)
	}
	fallback, err := parseFfprobeOutput(`{"streams":[{"codec_name":"mp3"}],"format":{"duration":"0"}}`, "/music/fallback.mp3")
	if err != nil {
		t.Fatal(err)
	}
	if fallback.Filename != "fallback.mp3" || fallback.Duration != 0 {
		t.Fatalf("unexpected fallback %+v", fallback)
	}
	if _, err := parseFfprobeOutput(`bad`, "x"); err == nil {
		t.Fatal("expected unreadable output error")
	}
	if _, err := parseFfprobeOutput(`{"streams":[],"format":{}}`, "x"); err == nil || !strings.Contains(err.Error(), "no audio stream") {
		t.Fatalf("expected no audio stream error, got %v", err)
	}
}

func TestMissingToolsHints(t *testing.T) {
	hint := InstallHintText()
	for _, part := range []string{"libchromaprint-tools", "ffmpeg", "apt install", "brew install"} {
		if !strings.Contains(hint, part) {
			t.Fatalf("install hint missing %q: %s", part, hint)
		}
	}
	oldPath := os.Getenv("PATH")
	t.Setenv("PATH", t.TempDir())
	missing := MissingAudioTools()
	if len(missing) != 2 {
		t.Fatalf("expected two missing tools, got %v", missing)
	}
	err := EnsureAudioTools()
	var missingErr *MissingToolsError
	if !errors.As(err, &missingErr) || len(missingErr.Missing) != 2 {
		t.Fatalf("expected MissingToolsError, got %v", err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "tone.wav")
	writeWAV(t, path, 1.0, 8000, 220.0, nil)
	if _, _, err := FingerprintFile(path); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("expected not installed error, got %v", err)
	}
	t.Setenv("PATH", oldPath)
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}
