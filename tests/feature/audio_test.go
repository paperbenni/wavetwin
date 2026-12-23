package feature_test

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"testing"

	"app/library"
)

func TestAudioStreamingRangesHeadAuthAndTrashed(t *testing.T) {
	client := newLoggedInClient(t)
	root := duplicateFixture(t)
	service, analysis := openScannedLibrary(t, client, root)
	libraryID := service.ID()
	group := analysis.Groups[0]
	keeperID := group.RecommendedKeeperID

	var keeper, removable library.Track
	for _, track := range group.Tracks {
		if track.ID == keeperID {
			keeper = track
		} else {
			removable = track
		}
	}
	if keeper.ID == 0 || removable.ID == 0 {
		t.Fatal("expected keeper and removable tracks")
	}

	audioURL := fmt.Sprintf("/libraries/%s/tracks/%d/audio", libraryID, keeper.ID)
	full := client.Get(audioURL)
	full.AssertOK()
	if got := full.Header.Get("Content-Type"); got != "audio/wav" {
		t.Fatalf("Content-Type = %q", got)
	}
	if got := full.Header.Get("Accept-Ranges"); got != "bytes" {
		t.Fatalf("Accept-Ranges = %q", got)
	}
	if got := full.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q", got)
	}
	if got := full.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q", got)
	}
	if len(full.Body) != int(keeper.Size) {
		t.Fatalf("audio body length = %d, want %d", len(full.Body), keeper.Size)
	}
	if full.Body[:4] != "RIFF" {
		t.Fatalf("audio body does not start with RIFF: %q", full.Body[:4])
	}

	ranged := client.WithHeader("Range", "bytes=0-3").Get(audioURL)
	ranged.AssertStatus(http.StatusPartialContent)
	if got := ranged.Header.Get("Content-Range"); got != fmt.Sprintf("bytes 0-3/%d", keeper.Size) {
		t.Fatalf("Content-Range = %q", got)
	}
	if got := ranged.Header.Get("Content-Length"); got != "4" {
		t.Fatalf("range Content-Length = %q", got)
	}
	if ranged.Body != "RIFF" {
		t.Fatalf("range body = %q", ranged.Body)
	}

	head := client.Head(audioURL)
	head.AssertStatus(http.StatusOK)
	if head.Body != "" {
		t.Fatalf("HEAD body = %q", head.Body)
	}
	if got := head.Header.Get("Content-Type"); got != "audio/wav" {
		t.Fatalf("HEAD Content-Type = %q", got)
	}
	if got := head.Header.Get("Content-Length"); got != strconv.FormatInt(keeper.Size, 10) {
		t.Fatalf("HEAD Content-Length = %q, want %d", got, keeper.Size)
	}

	badRange := client.WithHeader("Range", "bytes=999999999-1000000000").Get(audioURL)
	badRange.AssertStatus(http.StatusRequestedRangeNotSatisfiable)

	client.Get(fmt.Sprintf("/libraries/%s/tracks/999999/audio", libraryID)).AssertNotFound()
	client.Get(fmt.Sprintf("/libraries/unknown/tracks/%d/audio", keeper.ID)).AssertNotFound()

	anon := client.NewBrowser()
	unauth := anon.Get(audioURL)
	unauth.AssertUnauthorized()
	if unauth.Body != "{\"message\":\"Unauthorized\"}" {
		t.Fatalf("unauth audio body = %q", unauth.Body)
	}
	unauthHead := anon.Head(audioURL)
	unauthHead.AssertUnauthorized()

	planRes := client.Post(groupURL(libraryID, group.ID)+"/plans", url.Values{
		"keeper_track_id": {strconv.FormatInt(keeperID, 10)},
	})
	planRes.AssertOK().AssertInertia("Library/Review")
	token := planRes.Prop[string]("plan.token")
	phrase := planRes.Prop[string]("plan.phrase")
	confirm := client.Post(libraryURL(libraryID)+"/removals/"+token, url.Values{"phrase": {phrase}})
	confirm.AssertOK().AssertInertia("Library/Index")

	client.Get(fmt.Sprintf("/libraries/%s/tracks/%d/audio", libraryID, removable.ID)).AssertNotFound()
	client.Get(audioURL).AssertOK()
}
