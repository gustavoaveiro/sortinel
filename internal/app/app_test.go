package app

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/xuri/excelize/v2"

	"github.com/gustavoaveiro/sortinel/internal/model"
)

// fakeProgressSink records calls made to it for assertions. It must be
// concurrency-safe: Run's copier workers call FileDone from multiple
// goroutines.
type fakeProgressSink struct {
	mu         sync.Mutex
	totalFiles int
	totalBytes int64
	fileDones  int
	bytesDone  int64
}

func (f *fakeProgressSink) SetTotal(files int, bytes int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.totalFiles, f.totalBytes = files, bytes
}

func (f *fakeProgressSink) FileDone(size int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fileDones++
	f.bytesDone += size
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
}

func TestRun_EndToEnd(t *testing.T) {
	in := t.TempDir()
	out := t.TempDir()

	writeFile(t, filepath.Join(in, "notes.txt"), "hello")
	writeFile(t, filepath.Join(in, "sub", "report.pdf"), "%PDF-1.4 fake pdf bytes for detection")

	summary, err := Run(Config{InDir: in, OutDir: out})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	if summary.Total != 2 {
		t.Errorf("Total = %d, want 2", summary.Total)
	}
	if summary.Counts[model.StatusSuccess] != 2 {
		t.Errorf("Success count = %d, want 2", summary.Counts[model.StatusSuccess])
	}
	if _, err := os.Stat(summary.ReportPath); err != nil {
		t.Errorf("expected report at %q: %v", summary.ReportPath, err)
	}

	f, err := excelize.OpenFile(summary.ReportPath)
	if err != nil {
		t.Fatalf("OpenFile(%q): %v", summary.ReportPath, err)
	}
	defer f.Close()
}

func TestRun_UsesExplicitReportPath(t *testing.T) {
	in := t.TempDir()
	out := t.TempDir()
	writeFile(t, filepath.Join(in, "notes.txt"), "hello")

	reportPath := filepath.Join(t.TempDir(), "custom.xlsx")
	summary, err := Run(Config{InDir: in, OutDir: out, ReportPath: reportPath})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if summary.ReportPath != reportPath {
		t.Errorf("ReportPath = %q, want %q", summary.ReportPath, reportPath)
	}
}

func TestRun_DryRunDoesNotCreateFiles(t *testing.T) {
	in := t.TempDir()
	out := t.TempDir()
	writeFile(t, filepath.Join(in, "notes.txt"), "hello")

	summary, err := Run(Config{InDir: in, OutDir: out, DryRun: true})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if summary.Counts[model.StatusSuccess] != 1 {
		t.Errorf("Success count = %d, want 1", summary.Counts[model.StatusSuccess])
	}
	textDir := filepath.Join(out, string(model.CategoryText))
	if _, err := os.Stat(textDir); !os.IsNotExist(err) {
		t.Errorf("expected %q not to exist in dry-run mode", textDir)
	}
}

func TestRun_MissingInOrOutIsRejected(t *testing.T) {
	if _, err := Run(Config{InDir: "", OutDir: "x"}); err == nil {
		t.Error("expected an error when InDir is empty")
	}
	if _, err := Run(Config{InDir: "x", OutDir: ""}); err == nil {
		t.Error("expected an error when OutDir is empty")
	}
}

func TestRun_NonExistentInDirIsRejected(t *testing.T) {
	_, err := Run(Config{InDir: filepath.Join(t.TempDir(), "does-not-exist"), OutDir: t.TempDir()})
	if err == nil {
		t.Fatal("expected an error, got nil")
	}
}

func TestRun_InDirThatIsAFileIsRejected(t *testing.T) {
	in := t.TempDir()
	filePath := filepath.Join(in, "notafile.txt")
	writeFile(t, filePath, "x")

	_, err := Run(Config{InDir: filePath, OutDir: t.TempDir()})
	if err == nil {
		t.Fatal("expected an error, got nil")
	}
}

func TestRun_CannotCreateOutDir(t *testing.T) {
	in := t.TempDir()
	writeFile(t, filepath.Join(in, "notes.txt"), "hello")

	// OutDir's parent is a file, so MkdirAll must fail.
	parent := t.TempDir()
	blocker := filepath.Join(parent, "blocker")
	writeFile(t, blocker, "I am a file")

	_, err := Run(Config{InDir: in, OutDir: filepath.Join(blocker, "sub")})
	if err == nil {
		t.Fatal("expected an error, got nil")
	}
}

func TestRun_ReportWriteFailure(t *testing.T) {
	in := t.TempDir()
	out := t.TempDir()
	writeFile(t, filepath.Join(in, "notes.txt"), "hello")

	// A directory can't be overwritten by the report writer's SaveAs.
	badReportPath := t.TempDir()

	_, err := Run(Config{InDir: in, OutDir: out, ReportPath: badReportPath})
	if err == nil {
		t.Fatal("expected an error, got nil")
	}
}

func TestRun_DefaultWorkerCount(t *testing.T) {
	in := t.TempDir()
	out := t.TempDir()
	writeFile(t, filepath.Join(in, "notes.txt"), "hello")

	// Workers left at zero should fall back to a sane default rather than
	// deadlocking or erroring.
	summary, err := Run(Config{InDir: in, OutDir: out, Workers: 0})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if summary.Total != 1 {
		t.Errorf("Total = %d, want 1", summary.Total)
	}
}

func TestRun_ReportsProgressWhenSinkProvided(t *testing.T) {
	in := t.TempDir()
	out := t.TempDir()
	writeFile(t, filepath.Join(in, "a.txt"), "hello")
	writeFile(t, filepath.Join(in, "b.txt"), "world!")

	sink := &fakeProgressSink{}
	summary, err := Run(Config{InDir: in, OutDir: out, Progress: sink})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	if sink.totalFiles != 2 {
		t.Errorf("totalFiles = %d, want 2", sink.totalFiles)
	}
	if sink.totalBytes != 11 { // "hello" (5) + "world!" (6)
		t.Errorf("totalBytes = %d, want 11", sink.totalBytes)
	}
	if sink.fileDones != summary.Total {
		t.Errorf("fileDones = %d, want %d", sink.fileDones, summary.Total)
	}
	if sink.bytesDone != sink.totalBytes {
		t.Errorf("bytesDone = %d, want %d", sink.bytesDone, sink.totalBytes)
	}
}

func TestRun_DefaultExcludesPruneNoiseDirectories(t *testing.T) {
	in := t.TempDir()
	out := t.TempDir()
	writeFile(t, filepath.Join(in, "keep.txt"), "keep")
	writeFile(t, filepath.Join(in, "node_modules", "pkg", "index.js"), "noise")

	summary, err := Run(Config{InDir: in, OutDir: out})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if summary.Total != 1 {
		t.Errorf("Total = %d, want 1 (node_modules pruned by default)", summary.Total)
	}
}

func TestRun_NoDefaultExcludesIncludesNoiseDirectories(t *testing.T) {
	in := t.TempDir()
	out := t.TempDir()
	writeFile(t, filepath.Join(in, "keep.txt"), "keep")
	writeFile(t, filepath.Join(in, "node_modules", "pkg", "index.js"), "noise")

	summary, err := Run(Config{InDir: in, OutDir: out, NoDefaultExcludes: true})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if summary.Total != 2 {
		t.Errorf("Total = %d, want 2 (defaults disabled)", summary.Total)
	}
}

func TestRun_CustomExcludesAreAppliedOnTopOfDefaults(t *testing.T) {
	in := t.TempDir()
	out := t.TempDir()
	writeFile(t, filepath.Join(in, "keep.txt"), "keep")
	writeFile(t, filepath.Join(in, "chat.crypt14"), "app-internal junk")

	summary, err := Run(Config{InDir: in, OutDir: out, Excludes: []string{"*.crypt14"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if summary.Counts[model.StatusExcluded] != 1 {
		t.Errorf("Excluded count = %d, want 1", summary.Counts[model.StatusExcluded])
	}
	if summary.Counts[model.StatusSuccess] != 1 {
		t.Errorf("Success count = %d, want 1", summary.Counts[model.StatusSuccess])
	}
}

func TestRun_InvalidExcludePatternIsRejected(t *testing.T) {
	in := t.TempDir()
	writeFile(t, filepath.Join(in, "keep.txt"), "keep")

	_, err := Run(Config{InDir: in, OutDir: t.TempDir(), Excludes: []string{"["}})
	if err == nil {
		t.Fatal("expected an error for a malformed exclude pattern, got nil")
	}
}

func TestParseExcludePatterns(t *testing.T) {
	tests := []struct {
		in   string
		want []string
	}{
		{"", nil},
		{"*.tmp", []string{"*.tmp"}},
		{"*.tmp,.git", []string{"*.tmp", ".git"}},
		{" *.tmp , .git ,", []string{"*.tmp", ".git"}},
		{",,", nil},
	}
	for _, tc := range tests {
		got := ParseExcludePatterns(tc.in)
		if len(got) != len(tc.want) {
			t.Errorf("ParseExcludePatterns(%q) = %v, want %v", tc.in, got, tc.want)
			continue
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("ParseExcludePatterns(%q) = %v, want %v", tc.in, got, tc.want)
				break
			}
		}
	}
}

// fakeReport lets a test fail the report at a chosen step.
type fakeReport struct {
	failAdd, failClose bool
	added              int
}

func (f *fakeReport) Add(model.Record) error {
	f.added++
	if f.failAdd {
		return errors.New("simulated add failure")
	}
	return nil
}

func (f *fakeReport) Close() error {
	if f.failClose {
		return errors.New("simulated close failure")
	}
	return nil
}

func useFakeReport(t *testing.T, f *fakeReport, createErr error) {
	t.Helper()
	original := createReport
	createReport = func(string) (reportWriter, error) {
		if createErr != nil {
			return nil, createErr
		}
		return f, nil
	}
	t.Cleanup(func() { createReport = original })
}

func TestRun_ReportCreationFailureStopsBeforeCopying(t *testing.T) {
	in := t.TempDir()
	out := t.TempDir()
	writeFile(t, filepath.Join(in, "notes.txt"), "hello")
	useFakeReport(t, nil, errors.New("simulated create failure"))

	_, err := Run(Config{InDir: in, OutDir: out})

	if err == nil {
		t.Fatal("expected an error, got nil")
	}
	if _, statErr := os.Stat(filepath.Join(out, string(model.CategoryText))); !os.IsNotExist(statErr) {
		t.Error("files were copied although the report could not be created")
	}
}

func TestRun_ReportAddFailureIsReportedAfterTheRunCompletes(t *testing.T) {
	in := t.TempDir()
	out := t.TempDir()
	writeFile(t, filepath.Join(in, "a.txt"), "aaa")
	writeFile(t, filepath.Join(in, "b.txt"), "bbb")
	rep := &fakeReport{failAdd: true}
	useFakeReport(t, rep, nil)

	_, err := Run(Config{InDir: in, OutDir: out})

	if err == nil {
		t.Fatal("expected an error, got nil")
	}
	// The copies are never abandoned because the report broke, and the
	// writer isn't hammered with rows after its first failure.
	for _, name := range []string{"a.txt", "b.txt"} {
		if _, statErr := os.Stat(filepath.Join(out, string(model.CategoryText), name)); statErr != nil {
			t.Errorf("%s was not copied: %v", name, statErr)
		}
	}
	if rep.added != 1 {
		t.Errorf("Add called %d times after failing, want 1", rep.added)
	}
}

func TestRun_ReportCloseFailureIsReturned(t *testing.T) {
	in := t.TempDir()
	writeFile(t, filepath.Join(in, "notes.txt"), "hello")
	useFakeReport(t, &fakeReport{failClose: true}, nil)

	if _, err := Run(Config{InDir: in, OutDir: t.TempDir()}); err == nil {
		t.Fatal("expected an error, got nil")
	}
}

func TestRun_UnwritableReportPathFailsBeforeCopying(t *testing.T) {
	in := t.TempDir()
	out := t.TempDir()
	writeFile(t, filepath.Join(in, "notes.txt"), "hello")

	_, err := Run(Config{InDir: in, OutDir: out, ReportPath: filepath.Join(t.TempDir(), "missing", "r.xlsx")})

	if err == nil {
		t.Fatal("expected an error, got nil")
	}
	if _, statErr := os.Stat(filepath.Join(out, string(model.CategoryText))); !os.IsNotExist(statErr) {
		t.Error("files were copied although the report path is unusable")
	}
}

func TestRun_VerifyOptionIsPassedToTheCopier(t *testing.T) {
	in := t.TempDir()
	writeFile(t, filepath.Join(in, "notes.txt"), "hello")

	summary, err := Run(Config{InDir: in, OutDir: t.TempDir(), Verify: true})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if summary.Counts[model.StatusSuccess] != 1 {
		t.Errorf("Success count = %d, want 1", summary.Counts[model.StatusSuccess])
	}
}

func TestRun_RemovesStaleStagingFilesFromAnInterruptedRun(t *testing.T) {
	in := t.TempDir()
	out := t.TempDir()
	writeFile(t, filepath.Join(in, "notes.txt"), "hello")
	stale := filepath.Join(out, string(model.CategoryText), ".sortinel-123.part")
	writeFile(t, stale, "half written")

	if _, err := Run(Config{InDir: in, OutDir: out}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("stale staging file survived the run (err: %v)", err)
	}
}

func TestRun_DryRunLeavesStagingFilesAlone(t *testing.T) {
	in := t.TempDir()
	out := t.TempDir()
	writeFile(t, filepath.Join(in, "notes.txt"), "hello")
	stale := filepath.Join(out, ".sortinel-123.part")
	writeFile(t, stale, "half written")

	if _, err := Run(Config{InDir: in, OutDir: out, DryRun: true}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if _, err := os.Stat(stale); err != nil {
		t.Errorf("dry run removed a file: %v", err)
	}
}

func TestRun_DefaultsWorkersToCPUCount(t *testing.T) {
	in := t.TempDir()
	writeFile(t, filepath.Join(in, "notes.txt"), "hello")

	// Observable only through not deadlocking on a machine of any size;
	// the value itself is runtime.NumCPU(), matching the CLI default.
	if _, err := Run(Config{InDir: in, OutDir: t.TempDir(), Workers: -1}); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestRun_MoveDeletesOriginalsAndSaysSoInTheReport(t *testing.T) {
	in := t.TempDir()
	out := t.TempDir()
	writeFile(t, filepath.Join(in, "a.txt"), "aaa")
	writeFile(t, filepath.Join(in, "sub", "b.txt"), "bbb")
	reportPath := filepath.Join(t.TempDir(), "r.xlsx")

	summary, err := Run(Config{InDir: in, OutDir: out, ReportPath: reportPath, Move: true})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	if summary.Counts[model.StatusSuccess] != 2 {
		t.Errorf("Success count = %d, want 2", summary.Counts[model.StatusSuccess])
	}
	for _, name := range []string{"a.txt", filepath.Join("sub", "b.txt")} {
		if _, err := os.Stat(filepath.Join(in, name)); !os.IsNotExist(err) {
			t.Errorf("%s was not moved out of the input folder (err: %v)", name, err)
		}
	}
	f, err := excelize.OpenFile(reportPath)
	if err != nil {
		t.Fatalf("OpenFile: %v", err)
	}
	defer f.Close()
	rows, _ := f.GetRows("Report")
	if len(rows) != 3 || rows[1][10] != "Yes" || rows[2][10] != "Yes" {
		t.Errorf("report rows = %v, want two moved files marked Yes", rows)
	}
}

func TestRun_CopyKeepsOriginalsAndSaysNoInTheReport(t *testing.T) {
	in := t.TempDir()
	writeFile(t, filepath.Join(in, "a.txt"), "aaa")
	reportPath := filepath.Join(t.TempDir(), "r.xlsx")

	if _, err := Run(Config{InDir: in, OutDir: t.TempDir(), ReportPath: reportPath}); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if _, err := os.Stat(filepath.Join(in, "a.txt")); err != nil {
		t.Errorf("a copy run removed its original: %v", err)
	}
	f, _ := excelize.OpenFile(reportPath)
	defer f.Close()
	if rows, _ := f.GetRows("Report"); rows[1][10] != "No" {
		t.Errorf("Source Removed = %q, want No", rows[1][10])
	}
}

func TestRun_OutputInsideInputIsRejected(t *testing.T) {
	in := t.TempDir()
	writeFile(t, filepath.Join(in, "a.txt"), "aaa")

	for name, out := range map[string]string{
		"same folder": in,
		"subfolder":   filepath.Join(in, "backup"),
		"deeper":      filepath.Join(in, "x", "y", "backup"),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Run(Config{InDir: in, OutDir: out, Move: true}); err == nil {
				t.Fatal("expected an error, got nil")
			}
			if _, err := os.Stat(filepath.Join(in, "a.txt")); err != nil {
				t.Errorf("the input was touched: %v", err)
			}
		})
	}
}

func TestWithin(t *testing.T) {
	sep := string(filepath.Separator)
	for _, tc := range []struct {
		name, path, dir string
		want            bool
	}{
		{"same", sep + "data" + sep + "in", sep + "data" + sep + "in", true},
		{"inside", sep + "data" + sep + "in" + sep + "out", sep + "data" + sep + "in", true},
		{"sibling with a shared prefix", sep + "data" + sep + "in2", sep + "data" + sep + "in", false},
		{"parent", sep + "data", sep + "data" + sep + "in", false},
		{"unrelated", sep + "other", sep + "data" + sep + "in", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := within(tc.path, tc.dir); got != tc.want {
				t.Errorf("within(%q, %q) = %v, want %v", tc.path, tc.dir, got, tc.want)
			}
		})
	}
}

func TestWithin_FallsBackToTheGivenPathWhenAbsFails(t *testing.T) {
	original := absPath
	absPath = func(string) (string, error) { return "", errors.New("no working directory") }
	defer func() { absPath = original }()

	if !within("in/out", "in") {
		t.Error("within(in/out, in) = false, want true using the paths as given")
	}
	if within("other", "in") {
		t.Error("within(other, in) = true, want false")
	}
}
