package feature_test

import (
	"bytes"
	"encoding/binary"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"go.laravel.com/laraveltest"
	"go.laravel.com/webtest"

	"app/access"
	"app/library"
	"app/services"
	"app/tests"
)

func writeToneWAV(t *testing.T, target string, seconds float64, rate int, freq float64) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	frames := int(seconds * float64(rate))
	data := new(bytes.Buffer)
	for i := 0; i < frames; i++ {
		tt := float64(i) / float64(rate)
		sweep := freq + 80.0*math.Sin(2*math.Pi*1.5*tt)
		mod := 0.6 + 0.4*math.Sin(2*math.Pi*0.7*tt)
		value := int16(12000.0 * mod * math.Sin(2*math.Pi*sweep*tt))
		_ = binary.Write(data, binary.LittleEndian, value)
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
	if err := os.WriteFile(target, out.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// duplicateFixture creates two matching audio files and one distinct file.
func duplicateFixture(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "music")
	writeToneWAV(t, filepath.Join(root, "originals", "keeper.wav"), 4.0, 44100, 220.0)
	writeToneWAV(t, filepath.Join(root, "copies", "duplicate.wav"), 4.0, 44100, 220.0)
	writeToneWAV(t, filepath.Join(root, "unique.wav"), 5.0, 44100, 900.0)
	return root
}

// twoGroupFixture creates two independent duplicate pairs.
func twoGroupFixture(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "music2")
	writeToneWAV(t, filepath.Join(root, "a", "first.wav"), 4.0, 44100, 220.0)
	writeToneWAV(t, filepath.Join(root, "a", "second.wav"), 4.0, 44100, 220.0)
	writeToneWAV(t, filepath.Join(root, "b", "first.wav"), 4.0, 44100, 620.0)
	writeToneWAV(t, filepath.Join(root, "b", "second.wav"), 4.0, 44100, 620.0)
	return root
}

func authKey(t testing.TB, client *laraveltest.Client) string {
	t.Helper()
	key, err := services.From(client.Context()).AccessKey()
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func login(t testing.TB, client *laraveltest.Client) *webtest.Response {
	t.Helper()
	return loginWithKey(t, client, authKey(t, client))
}

func loginWithKey(t testing.TB, browser *laraveltest.Client, key string) *webtest.Response {
	t.Helper()
	res := browser.Post("/login", url.Values{"key": {key}, "next": {"/"}})
	res.AssertRedirect("/")
	res.AssertOK()
	return res
}

func servicesSessionCount(t testing.TB, client *laraveltest.Client) int {
	t.Helper()
	return services.From(client.Context()).Sessions().Count()
}

func openScannedLibrary(t testing.TB, client *laraveltest.Client, root string) (*library.Service, library.AnalysisResult) {
	t.Helper()
	manager, err := services.From(client.Context()).Libraries()
	if err != nil {
		t.Fatal(err)
	}
	service, _, err := manager.OpenLibrary(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.StartScan(); err != nil {
		t.Fatal(err)
	}
	if err := service.WaitForScan(60 * time.Second); err != nil {
		t.Fatal(err)
	}
	status := service.ScanStatus()
	if status.Phase != library.ScanPhaseDone {
		t.Fatalf("scan failed: phase=%s message=%s", status.Phase, status.Message)
	}
	analysis, err := service.Analysis()
	if err != nil {
		t.Fatal(err)
	}
	return service, analysis
}

func newLoggedInClient(t testing.TB) *laraveltest.Client {
	t.Helper()
	client := tests.New(t)
	login(t, client)
	return client
}

func groupURL(libraryID string, groupID string) string {
	return "/libraries/" + libraryID + "/groups/" + groupID
}

func libraryURL(libraryID string) string {
	return "/libraries/" + libraryID
}

func firstSentStatus(res *webtest.Response) int {
	if len(res.Redirects) > 0 {
		return res.Redirects[0].Status
	}
	return res.Status
}

func assertCookieName(t testing.TB, res *webtest.Response, name string) {
	t.Helper()
	if res.Cookie(name) == nil {
		t.Fatalf("expected %s cookie in response, headers=%v", name, res.Header)
	}
}

var _ = access.CookieName
var _ = strconv.Itoa
