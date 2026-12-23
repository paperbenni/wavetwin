package feature_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"app/services"
	"app/tests"
)

func TestCLICommandsScanReportAndHelp(t *testing.T) {
	client := tests.New(t)

	help := client.Command("web --help")
	help.AssertSuccessful().
		AssertOutputContains("Start the Wave Twin web server").
		AssertOutputContains("--host").
		AssertOutputContains("--port").
		AssertOutputContains("--data-dir").
		AssertOutputContains("--no-auth")

	list := client.Command("list")
	list.AssertSuccessful().
		AssertOutputContains("web").
		AssertOutputContains("scan")

	root := duplicateFixture(t)
	report := filepath.Join(t.TempDir(), "reports", "duplicates.md")
	result := client.CommandArgs([]string{"scan", root, "--report", report})
	result.AssertSuccessful().
		AssertOutputContains("Found 1 duplicate group").
		AssertOutputContains("Report written to")

	reportText, err := os.ReadFile(report)
	if err != nil {
		t.Fatal(err)
	}
	text := string(reportText)
	for _, expected := range []string{
		"# Wave Twin duplicate report",
		"Library: `" + root + "`",
		"## Group 1:",
		"| Keep | Filename | Format | Bitrate | Sample rate | Size | Duration | Score | Path |",
		"Recommended keeper:",
		"Quality score:",
	} {
		if !strings.Contains(text, expected) {
			t.Fatalf("report missing %q:\n%s", expected, text)
		}
	}

	summaries := services.From(client.Context()).LibrarySummaries()
	if len(summaries) != 1 {
		t.Fatalf("summaries after scan command = %d, want 1", len(summaries))
	}

	missing := client.CommandArgs([]string{"scan", filepath.Join(t.TempDir(), "missing")})
	missing.AssertFailed().AssertErrorOutputContains("Library folder not found")

	emptyPath := t.TempDir()
	t.Setenv("PATH", emptyPath)
	missingTools := client.CommandArgs([]string{"scan", root})
	missingTools.AssertFailed().
		AssertErrorOutputContains("Wave Twin needs fpcalc and ffprobe").
		AssertErrorOutputContains("libchromaprint-tools")
}
