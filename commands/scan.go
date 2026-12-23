package commands

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/console"

	"app/audio"
	"app/library"
	"app/services"
)

// Scan scans a folder synchronously and optionally writes a Markdown report.
type Scan struct {
	reportPath string
}

func (*Scan) Name() string        { return "scan" }
func (*Scan) Description() string { return "Scan a folder for duplicate audio files" }

func (*Scan) Arguments() []laravel.Argument {
	return []laravel.Argument{
		{Name: "FOLDER", Description: "Folder to scan", Required: true},
	}
}

func (s *Scan) Flags(flags *flag.FlagSet) {
	flags.StringVar(&s.reportPath, "report", "", "Write a Markdown duplicate report to this path")
}

func (s *Scan) Run(ctx context.Context, c *console.Console) error {
	if len(c.Args) == 0 {
		return errors.New("a folder to scan is required")
	}
	folder := c.Args[0]

	if err := audio.EnsureAudioTools(); err != nil {
		return fmt.Errorf("Wave Twin needs fpcalc and ffprobe: %w\n%s", err, audio.InstallHintText())
	}

	svc := services.From(ctx)
	manager, err := svc.Libraries()
	if err != nil {
		return err
	}

	service, _, err := manager.OpenLibrary(folder)
	if err != nil {
		return err
	}
	if service.IsScanning() {
		return errors.New("a scan is already running for this library")
	}

	c.Linef("Scanning %s", service.Root())
	if err := service.StartScan(); err != nil {
		return err
	}

	lastPhase := ""
	for service.IsScanning() {
		progress := service.ScanStatus()
		phase := string(progress.Phase)
		if phase != lastPhase {
			switch phase {
			case string(library.ScanPhaseDiscovering):
				c.Line("Looking for audio files...")
			case string(library.ScanPhaseFingerprinting):
				c.Linef("Reading acoustic fingerprints (%d files)...", progress.Total)
			case string(library.ScanPhaseAnalyzing):
				c.Line("Comparing fingerprints...")
			}
			lastPhase = phase
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}

	progress := service.ScanStatus()
	if progress.Phase == library.ScanPhaseFailed {
		if strings.TrimSpace(progress.Message) == "" {
			return errors.New("the scan failed")
		}
		return errors.New(progress.Message)
	}
	outcome := service.LastScanOutcome()
	if outcome == nil {
		return errors.New("the scan did not produce a result")
	}

	var reclaimable int64
	for _, group := range outcome.Analysis.Groups {
		reclaimable += group.ReclaimableBytes
	}
	groupWord := "groups"
	if len(outcome.Analysis.Groups) == 1 {
		groupWord = "group"
	}
	fileWord := "files"
	if outcome.Discovered == 1 {
		fileWord = "file"
	}
	c.Linef("Scanned %d audio %s in %s", outcome.Discovered, fileWord, service.Root())
	c.Linef("Processed %d, failed %d", outcome.Processed, outcome.Failed)
	c.Linef("Found %d duplicate %s (%s reclaimable)", len(outcome.Analysis.Groups), groupWord, library.FormatSize(reclaimable))
	for index, group := range outcome.Analysis.Groups {
		title, _, _, _ := commandGroupTitleAndTags(group)
		keeper, _ := group.Keeper()
		c.Linef("  %d. %s: %d copies, keep %s, reclaim %s", index+1, title, len(group.Tracks), keeper.Filename, library.FormatSize(group.ReclaimableBytes))
	}
	if outcome.Failed > 0 {
		c.Linef("%d files could not be read; open the library in the web app for details.", outcome.Failed)
	}

	if strings.TrimSpace(s.reportPath) != "" {
		reportPath := expandHomePath(strings.TrimSpace(s.reportPath))
		if err := writeMarkdownReport(reportPath, service.Root(), outcome.Analysis); err != nil {
			return fmt.Errorf("could not write report: %w", err)
		}
		c.Linef("Report written to %s", reportPath)
	}
	return nil
}

func expandHomePath(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			if path == "~" {
				return home
			}
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

func commandGroupTitleAndTags(group library.DuplicateGroup) (title, artist, album, subtitle string) {
	keeper, ok := group.Keeper()
	if !ok && len(group.Tracks) > 0 {
		keeper = group.Tracks[0]
	}
	title = strings.TrimSpace(keeper.Title)
	if title == "" {
		title = strings.TrimSpace(keeper.Filename)
	}
	if title == "" {
		title = "Duplicate group"
	}
	artist = strings.TrimSpace(keeper.Artist)
	album = strings.TrimSpace(keeper.Album)
	parts := make([]string, 0, 2)
	if artist != "" {
		parts = append(parts, artist)
	}
	if album != "" {
		parts = append(parts, album)
	}
	subtitle = strings.Join(parts, " · ")
	return title, artist, album, subtitle
}

func commandFormatFamily(filePath string, codec string) string {
	suffix := strings.TrimPrefix(strings.ToLower(filepath.Ext(filePath)), ".")
	if suffix != "" {
		return strings.ToUpper(suffix)
	}
	if strings.TrimSpace(codec) != "" {
		return strings.ToUpper(codec)
	}
	return "Audio"
}

func markdownCell(value string) string {
	replaced := strings.ReplaceAll(value, "|", "\\|")
	replaced = strings.ReplaceAll(replaced, "\n", " ")
	return strings.TrimSpace(replaced)
}

func renderMarkdownReport(root string, analysis library.AnalysisResult) string {
	var b strings.Builder
	b.WriteString("# Wave Twin duplicate report\n\n")
	b.WriteString("Generated on: " + library.UtcNowISO() + "\n")
	b.WriteString("Library: `" + root + "`\n\n")

	var totalReclaimable int64
	for _, group := range analysis.Groups {
		totalReclaimable += group.ReclaimableBytes
	}
	groupWord := "groups"
	if len(analysis.Groups) == 1 {
		groupWord = "group"
	}
	b.WriteString(fmt.Sprintf("Found %d duplicate %s.\n", len(analysis.Groups), groupWord))
	b.WriteString(fmt.Sprintf("Potential space saving: %s\n\n", library.FormatSize(totalReclaimable)))

	if len(analysis.Groups) == 0 {
		b.WriteString("No duplicate groups were found.\n")
		return b.String()
	}

	for index, group := range analysis.Groups {
		keeper, ok := group.Keeper()
		if !ok && len(group.Tracks) > 0 {
			keeper = group.Tracks[0]
		}
		title, artist, album, _ := commandGroupTitleAndTags(group)
		breakdown := library.ComputeQualityBreakdown(keeper)
		components := make([]string, 0, len(breakdown.Components))
		for _, component := range breakdown.Components {
			components = append(components, fmt.Sprintf("%s +%s", component.Label, library.FormatPoints(component.Points)))
		}
		b.WriteString(fmt.Sprintf("## Group %d: %s\n\n", index+1, title))
		if strings.TrimSpace(artist+album) != "" {
			b.WriteString("- Tags: " + strings.TrimSpace(strings.Join(nonEmptyParts(artist, album), " · ")) + "\n")
		}
		b.WriteString(fmt.Sprintf("- Group id: `%s`\n", group.ID))
		b.WriteString(fmt.Sprintf("- Recommended keeper: `%s`\n", keeper.Path))
		b.WriteString(fmt.Sprintf("- Quality score: %.1f (%s)\n", breakdown.Total, strings.Join(components, ", ")))
		b.WriteString(fmt.Sprintf("- Reclaimable space: %s\n\n", library.FormatSize(group.ReclaimableBytes)))
		b.WriteString("| Keep | Filename | Format | Bitrate | Sample rate | Size | Duration | Score | Path |\n")
		b.WriteString("| --- | --- | --- | --- | --- | --- | --- | --- | --- |\n")
		for _, track := range group.Tracks {
			score := library.ComputeQualityBreakdown(track).Total
			keep := "No"
			if track.ID == keeper.ID {
				keep = "Yes"
			}
			cells := []string{
				keep,
				markdownCell(track.Filename),
				markdownCell(commandFormatFamily(track.Path, track.Codec)),
				markdownCell(library.FormatBitrate(track.Bitrate)),
				markdownCell(library.FormatSampleRate(track.SampleRate)),
				markdownCell(library.FormatSize(track.Size)),
				markdownCell(library.FormatDuration(track.Duration)),
				fmt.Sprintf("%.1f", score),
				markdownCell("`" + track.Path + "`"),
			}
			b.WriteString("| " + strings.Join(cells, " | ") + " |\n")
		}
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n") + "\n"
}

func nonEmptyParts(values ...string) []string {
	parts := make([]string, 0, len(values))
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			parts = append(parts, trimmed)
		}
	}
	return parts
}

func writeMarkdownReport(reportPath string, root string, analysis library.AnalysisResult) error {
	if dir := filepath.Dir(reportPath); dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return os.WriteFile(reportPath, []byte(renderMarkdownReport(root, analysis)), 0o644)
}
