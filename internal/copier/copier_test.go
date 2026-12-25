package copier

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gustavoaveiro/sortinel/internal/model"
	"github.com/gustavoaveiro/sortinel/internal/scanner"
)

func statInfo(t *testing.T, path string) os.FileInfo {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat(%q): %v", path, err)
	}
	return info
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

func fileEntry(t *testing.T, path string) scanner.Entry {
	t.Helper()
	return scanner.Entry{Path: path, Info: statInfo(t, path), Kind: scanner.KindFile}
}

func readDest(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%q): %v", path, err)
	}
	return string(b)
}

func TestRun_CopiesClassifiedFile(t *testing.T) {
	in := t.TempDir()
	out := t.TempDir()
	src := filepath.Join(in, "notes.txt")
	writeFile(t, src, "hello world")

	entries := make(chan scanner.Entry, 1)
	entries <- fileEntry(t, src)
	close(entries)

	records := Run(entries, Options{OutDir: out, Workers: 2})

	if len(records) != 1 {
		t.Fatalf("got %d records, want 1", len(records))
	}
	rec := records[0]
	if rec.Status != model.StatusSuccess {
		t.Errorf("status = %q, want Success (reason: %s)", rec.Status, rec.Reason)
	}
	if rec.Category != model.CategoryText {
		t.Errorf("category = %q, want Text", rec.Category)
	}
	wantDest := filepath.Join(out, string(model.CategoryText), "notes.txt")
	if rec.DestPath != wantDest {
		t.Errorf("destPath = %q, want %q", rec.DestPath, wantDest)
	}
	if got := readDest(t, wantDest); got != "hello world" {
		t.Errorf("copied content = %q, want %q", got, "hello world")
	}
	if rec.SHA256 == "" {
		t.Error("expected a non-empty SHA256")
	}
}

func TestRun_DryRunDoesNotCopy(t *testing.T) {
	in := t.TempDir()
	out := t.TempDir()
	src := filepath.Join(in, "notes.txt")
	writeFile(t, src, "hello world")

	entries := make(chan scanner.Entry, 1)
	entries <- fileEntry(t, src)
	close(entries)

	records := Run(entries, Options{OutDir: out, Workers: 1, DryRun: true})

	if len(records) != 1 {
		t.Fatalf("got %d records, want 1", len(records))
	}
	if records[0].Status != model.StatusSuccess {
		t.Errorf("status = %q, want Success", records[0].Status)
	}
	if _, err := os.Stat(records[0].DestPath); !os.IsNotExist(err) {
		t.Errorf("expected dest %q not to exist in dry-run mode", records[0].DestPath)
	}
}

func TestRun_NameCollisionIsRenamedWithReason(t *testing.T) {
	in := t.TempDir()
	out := t.TempDir()

	src1 := filepath.Join(in, "a", "notes.txt")
	writeFile(t, src1, "content A")
	src2 := filepath.Join(in, "b", "notes.txt")
	writeFile(t, src2, "content B - different")

	entries := make(chan scanner.Entry, 2)
	entries <- fileEntry(t, src1)
	entries <- fileEntry(t, src2)
	close(entries)

	records := Run(entries, Options{OutDir: out, Workers: 1})
	if len(records) != 2 {
		t.Fatalf("got %d records, want 2", len(records))
	}

	byDest := map[string]model.Record{}
	for _, r := range records {
		byDest[r.DestPath] = r
	}

	wantOriginal := filepath.Join(out, string(model.CategoryText), "notes.txt")
	wantRenamed := filepath.Join(out, string(model.CategoryText), "notes_1.txt")

	original, ok := byDest[wantOriginal]
	if !ok {
		t.Fatalf("expected a record with dest %q, got %+v", wantOriginal, records)
	}
	if original.Status != model.StatusSuccess {
		t.Errorf("original status = %q, want Success", original.Status)
	}

	renamed, ok := byDest[wantRenamed]
	if !ok {
		t.Fatalf("expected a record with dest %q, got %+v", wantRenamed, records)
	}
	if renamed.Status != model.StatusRenamed {
		t.Errorf("renamed status = %q, want Renamed", renamed.Status)
	}
	if renamed.Reason == "" {
		t.Error("expected a non-empty reason for the renamed file")
	}
}

func TestRun_IdenticalFileIsRecognizedAsAlreadyBackedUp(t *testing.T) {
	in := t.TempDir()
	out := t.TempDir()
	src := filepath.Join(in, "notes.txt")
	writeFile(t, src, "same content twice")

	destDir := filepath.Join(out, string(model.CategoryText))
	writeFile(t, filepath.Join(destDir, "notes.txt"), "same content twice")

	entries := make(chan scanner.Entry, 1)
	entries <- fileEntry(t, src)
	close(entries)

	records := Run(entries, Options{OutDir: out, Workers: 1})
	if len(records) != 1 {
		t.Fatalf("got %d records, want 1", len(records))
	}
	if records[0].Status != model.StatusAlreadyBackedUp {
		t.Errorf("status = %q, want Already Backed Up (reason: %s)", records[0].Status, records[0].Reason)
	}
}

func TestRun_SkippedSymlinkProducesSkippedRecord(t *testing.T) {
	entries := make(chan scanner.Entry, 1)
	entries <- scanner.Entry{Path: "/some/link.txt", Kind: scanner.KindSkippedSymlink}
	close(entries)

	records := Run(entries, Options{OutDir: t.TempDir(), Workers: 1})
	if len(records) != 1 {
		t.Fatalf("got %d records, want 1", len(records))
	}
	if records[0].Status != model.StatusSkippedSymlink {
		t.Errorf("status = %q, want Skipped - Symlink", records[0].Status)
	}
}

func TestRun_ExcludedEntryProducesExcludedRecord(t *testing.T) {
	entries := make(chan scanner.Entry, 1)
	entries <- scanner.Entry{Path: "/some/chat.crypt14", Kind: scanner.KindExcluded, MatchedPattern: "*.crypt14"}
	close(entries)

	records := Run(entries, Options{OutDir: t.TempDir(), Workers: 1})
	if len(records) != 1 {
		t.Fatalf("got %d records, want 1", len(records))
	}
	if records[0].Status != model.StatusExcluded {
		t.Errorf("status = %q, want %q", records[0].Status, model.StatusExcluded)
	}
	if records[0].Reason != `matched exclude pattern "*.crypt14"` {
		t.Errorf("reason = %q", records[0].Reason)
	}
}

func TestRun_ScanErrorEntryProducesFailedRecord(t *testing.T) {
	entries := make(chan scanner.Entry, 1)
	entries <- scanner.Entry{Path: "/no/such/path", Kind: scanner.KindError, Err: errors.New("permission denied")}
	close(entries)

	records := Run(entries, Options{OutDir: t.TempDir(), Workers: 1})
	if len(records) != 1 {
		t.Fatalf("got %d records, want 1", len(records))
	}
	if records[0].Status != model.StatusFailed {
		t.Errorf("status = %q, want Failed", records[0].Status)
	}
	if records[0].Reason != "permission denied" {
		t.Errorf("reason = %q, want %q", records[0].Reason, "permission denied")
	}
}

func TestRun_UnreadableSourceProducesFailedRecord(t *testing.T) {
	in := t.TempDir()
	missing := filepath.Join(in, "gone.txt")

	entry := scanner.Entry{Path: missing, Info: nil, Kind: scanner.KindFile}
	// Give it a fake Info since classifyAndHash only needs a size; use the
	// parent dir's info as a stand-in so Entry construction stays simple.
	entry.Info = statInfo(t, in)

	entries := make(chan scanner.Entry, 1)
	entries <- entry
	close(entries)

	records := Run(entries, Options{OutDir: t.TempDir(), Workers: 1})
	if len(records) != 1 {
		t.Fatalf("got %d records, want 1", len(records))
	}
	if records[0].Status != model.StatusFailed {
		t.Errorf("status = %q, want Failed", records[0].Status)
	}
}

func TestRun_EmptyFileIsHandled(t *testing.T) {
	in := t.TempDir()
	out := t.TempDir()
	src := filepath.Join(in, "empty.txt")
	writeFile(t, src, "")

	entries := make(chan scanner.Entry, 1)
	entries <- fileEntry(t, src)
	close(entries)

	records := Run(entries, Options{OutDir: out, Workers: 1})
	if len(records) != 1 {
		t.Fatalf("got %d records, want 1", len(records))
	}
	if records[0].Status != model.StatusSuccess {
		t.Errorf("status = %q, want Success", records[0].Status)
	}
}

func TestRun_FastPathCopyAndHashErrorProducesFailedRecord(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits behave differently on windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("running as root ignores directory permissions")
	}

	in := t.TempDir()
	out := t.TempDir()
	src := filepath.Join(in, "notes.txt")
	writeFile(t, src, "hello")

	// Lookups inside out still succeed (execute bit set), but creating the
	// category subdirectory is denied (no write bit) - the natural
	// destination doesn't exist (fast path), so stage's own MkdirAll is
	// what fails.
	if err := os.Chmod(out, 0o555); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	defer os.Chmod(out, 0o755)

	entries := make(chan scanner.Entry, 1)
	entries <- fileEntry(t, src)
	close(entries)

	records := Run(entries, Options{OutDir: out, Workers: 1})
	if len(records) != 1 {
		t.Fatalf("got %d records, want 1", len(records))
	}
	if records[0].Status != model.StatusFailed {
		t.Errorf("status = %q, want Failed (reason: %s)", records[0].Status, records[0].Reason)
	}
}

func TestRun_NaturalDestinationStatErrorProducesFailedRecord(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits behave differently on windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("running as root ignores directory permissions")
	}

	in := t.TempDir()
	out := t.TempDir()
	src := filepath.Join(in, "notes.txt")
	writeFile(t, src, "hello")

	categoryDir := filepath.Join(out, string(model.CategoryText))
	if err := os.MkdirAll(categoryDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.Chmod(categoryDir, 0o000); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	defer os.Chmod(categoryDir, 0o755)

	entries := make(chan scanner.Entry, 1)
	entries <- fileEntry(t, src)
	close(entries)

	records := Run(entries, Options{OutDir: out, Workers: 1})
	if len(records) != 1 {
		t.Fatalf("got %d records, want 1", len(records))
	}
	if records[0].Status != model.StatusFailed {
		t.Errorf("status = %q, want Failed (reason: %s)", records[0].Status, records[0].Reason)
	}
}

func TestRun_ExistingFileUnreadableErrorProducesFailedRecord(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits behave differently on windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("running as root ignores file permissions")
	}

	in := t.TempDir()
	out := t.TempDir()
	content := "same size, unreadable existing file"
	src := filepath.Join(in, "notes.txt")
	writeFile(t, src, content)

	// An existing file of the same name and size, so findExisting's
	// size check passes and it tries to hash the existing file to compare
	// - which fails because that file isn't readable.
	existing := filepath.Join(out, string(model.CategoryText), "notes.txt")
	writeFile(t, existing, content)
	if err := os.Chmod(existing, 0o000); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	defer os.Chmod(existing, 0o644)

	entries := make(chan scanner.Entry, 1)
	entries <- fileEntry(t, src)
	close(entries)

	records := Run(entries, Options{OutDir: out, Workers: 1})
	if len(records) != 1 {
		t.Fatalf("got %d records, want 1", len(records))
	}
	if records[0].Status != model.StatusFailed {
		t.Errorf("status = %q, want Failed (reason: %s)", records[0].Status, records[0].Reason)
	}
}

func TestRun_StageErrorOnRenamedFileProducesFailedRecord(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits behave differently on windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("running as root ignores directory permissions")
	}

	in := t.TempDir()
	out := t.TempDir()
	src := filepath.Join(in, "notes.txt")
	writeFile(t, src, "new content, different from what's already there")

	categoryDir := filepath.Join(out, string(model.CategoryText))
	// A same-named file with different content, forcing a rename to
	// notes_1.txt - which stage then can't create once the directory
	// is made read-only.
	writeFile(t, filepath.Join(categoryDir, "notes.txt"), "old content")
	if err := os.Chmod(categoryDir, 0o555); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	defer os.Chmod(categoryDir, 0o755)

	entries := make(chan scanner.Entry, 1)
	entries <- fileEntry(t, src)
	close(entries)

	records := Run(entries, Options{OutDir: out, Workers: 1})
	if len(records) != 1 {
		t.Fatalf("got %d records, want 1", len(records))
	}
	if records[0].Status != model.StatusFailed {
		t.Errorf("status = %q, want Failed (reason: %s)", records[0].Status, records[0].Reason)
	}
}

func TestRun_DryRunSourceBecameADirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("opening a directory as a file behaves differently on windows")
	}

	in := t.TempDir()
	out := t.TempDir()
	srcDir := filepath.Join(in, "imasrcdir")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	entries := make(chan scanner.Entry, 1)
	entries <- fileEntry(t, srcDir)
	close(entries)

	records := Run(entries, Options{OutDir: out, Workers: 1, DryRun: true})
	if len(records) != 1 {
		t.Fatalf("got %d records, want 1", len(records))
	}
	if records[0].Status != model.StatusFailed {
		t.Errorf("status = %q, want Failed (reason: %s)", records[0].Status, records[0].Reason)
	}
}

func TestClassifyAndHash_PeekErrorPropagates(t *testing.T) {
	rec := model.Record{SizeBytes: 10}
	err := classifyAndHash(erroringReader{}, &rec)
	if err == nil {
		t.Fatal("expected an error, got nil")
	}
}

// headerThenErrorReader serves a fixed header successfully, then fails on
// every subsequent read - used to make Peek succeed while the later full
// read (used for hashing) fails.
type headerThenErrorReader struct {
	header []byte
	err    error
}

func (r *headerThenErrorReader) Read(p []byte) (int, error) {
	if len(r.header) > 0 {
		n := copy(p, r.header)
		r.header = r.header[n:]
		return n, nil
	}
	return 0, r.err
}

func (r *headerThenErrorReader) Close() error { return nil }

func TestRun_SlowPathHashErrorProducesFailedRecord(t *testing.T) {
	out := t.TempDir()
	// Something already at the natural destination, so process() takes
	// the slow path and needs to fully hash the "source" before deciding
	// whether it's a duplicate or a real collision.
	writeFile(t, filepath.Join(out, string(model.CategoryText), "notes.txt"), "existing")

	// Plain ASCII header so ClassifyBytes lands this in Documents/Text,
	// matching the existing file set up above.
	header := make([]byte, 4096)
	for i := range header {
		header[i] = 'a'
	}

	original := openSource
	openSource = func(string) (io.ReadCloser, error) {
		return &headerThenErrorReader{
			header: header,
			err:    errors.New("simulated read failure"),
		}, nil
	}
	defer func() { openSource = original }()

	entries := make(chan scanner.Entry, 1)
	entries <- scanner.Entry{
		Path: "/irrelevant/notes.txt",
		Info: fakeFileInfo{name: "notes.txt", size: 4096 + 10},
		Kind: scanner.KindFile,
	}
	close(entries)

	records := Run(entries, Options{OutDir: out, Workers: 1})
	if len(records) != 1 {
		t.Fatalf("got %d records, want 1", len(records))
	}
	if records[0].Status != model.StatusFailed {
		t.Errorf("status = %q, want Failed (reason: %s)", records[0].Status, records[0].Reason)
	}
}

// fakeFileInfo is a minimal os.FileInfo for entries whose Path doesn't
// correspond to anything openSource actually reads from disk.
type fakeFileInfo struct {
	name string
	size int64
}

func (f fakeFileInfo) Name() string       { return f.name }
func (f fakeFileInfo) Size() int64        { return f.size }
func (f fakeFileInfo) Mode() os.FileMode  { return 0o644 }
func (f fakeFileInfo) ModTime() time.Time { return time.Time{} }
func (f fakeFileInfo) IsDir() bool        { return false }
func (f fakeFileInfo) Sys() interface{}   { return nil }

func TestClassifyAndHash_HashErrorAfterSuccessfulPeek(t *testing.T) {
	header := make([]byte, 4096)
	r := &headerThenErrorReader{header: header, err: errors.New("simulated read failure")}
	rec := model.Record{SizeBytes: int64(len(header) + 10)}

	err := classifyAndHash(r, &rec)
	if err == nil {
		t.Fatal("expected an error, got nil")
	}
}

func TestClassifyAndHash_SourceBecameADirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("opening a directory as a file behaves differently on windows")
	}

	in := t.TempDir()
	out := t.TempDir()
	srcDir := filepath.Join(in, "imasrcdir")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	entries := make(chan scanner.Entry, 1)
	entries <- fileEntry(t, srcDir)
	close(entries)

	records := Run(entries, Options{OutDir: out, Workers: 1})
	if len(records) != 1 {
		t.Fatalf("got %d records, want 1", len(records))
	}
	if records[0].Status != model.StatusFailed {
		t.Errorf("status = %q, want Failed (reason: %s)", records[0].Status, records[0].Reason)
	}
}

// fakeProgressSink records calls made to it, safe for concurrent use since
// Run's workers call FileDone from multiple goroutines.
type fakeProgressSink struct {
	mu            sync.Mutex
	totalFiles    int
	totalBytes    int64
	fileDoneCalls int
	bytesDone     int64
}

func (f *fakeProgressSink) SetTotal(files int, bytes int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.totalFiles, f.totalBytes = files, bytes
}

func (f *fakeProgressSink) FileDone(size int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fileDoneCalls++
	f.bytesDone += size
}

func TestRun_ReportsProgressForEveryEntry(t *testing.T) {
	in := t.TempDir()
	out := t.TempDir()
	writeFile(t, filepath.Join(in, "a.txt"), "hello")
	writeFile(t, filepath.Join(in, "b.txt"), "world!")

	sink := &fakeProgressSink{}
	entries := make(chan scanner.Entry, 2)
	entries <- fileEntry(t, filepath.Join(in, "a.txt"))
	entries <- fileEntry(t, filepath.Join(in, "b.txt"))
	close(entries)

	records := Run(entries, Options{OutDir: out, Workers: 2, Progress: sink})

	if sink.fileDoneCalls != len(records) {
		t.Errorf("fileDoneCalls = %d, want %d", sink.fileDoneCalls, len(records))
	}
	var wantBytes int64
	for _, r := range records {
		wantBytes += r.SizeBytes
	}
	if sink.bytesDone != wantBytes {
		t.Errorf("bytesDone = %d, want %d", sink.bytesDone, wantBytes)
	}
}

func TestRun_DefaultsToOneWorkerWhenUnset(t *testing.T) {
	in := t.TempDir()
	out := t.TempDir()
	src := filepath.Join(in, "notes.txt")
	writeFile(t, src, "hello")

	entries := make(chan scanner.Entry, 1)
	entries <- fileEntry(t, src)
	close(entries)

	records := Run(entries, Options{OutDir: out, Workers: 0})
	if len(records) != 1 {
		t.Fatalf("got %d records, want 1", len(records))
	}
}

func runOne(t *testing.T, src string, opts Options) []model.Record {
	t.Helper()
	entries := make(chan scanner.Entry, 1)
	entries <- fileEntry(t, src)
	close(entries)
	return Run(entries, opts)
}

func TestRun_VerifyAcceptsGoodCopy(t *testing.T) {
	in := t.TempDir()
	src := filepath.Join(in, "notes.txt")
	writeFile(t, src, "hello")

	records := runOne(t, src, Options{OutDir: t.TempDir(), Workers: 1, Verify: true})

	if records[0].Status != model.StatusSuccess {
		t.Errorf("status = %q, want Success (reason: %s)", records[0].Status, records[0].Reason)
	}
}

func TestRun_VerifyFailureRemovesBadCopyAndReportsIt(t *testing.T) {
	original := verify
	verify = func(string, string) error { return errors.New("simulated corruption") }
	defer func() { verify = original }()

	src := filepath.Join(t.TempDir(), "notes.txt")
	writeFile(t, src, "hello")
	out := t.TempDir()

	records := runOne(t, src, Options{OutDir: out, Workers: 1, Verify: true})

	if records[0].Status != model.StatusFailed || !strings.Contains(records[0].Reason, "simulated corruption") {
		t.Errorf("got %q / %q, want Failed with the verify error", records[0].Status, records[0].Reason)
	}
	if _, err := os.Stat(records[0].DestPath); !os.IsNotExist(err) {
		t.Errorf("corrupt copy was left at %s (err: %v)", records[0].DestPath, err)
	}
}

func TestRun_WithoutVerifyDoesNotReReadTheCopy(t *testing.T) {
	original := verify
	verify = func(string, string) error { return errors.New("must not be called") }
	defer func() { verify = original }()

	src := filepath.Join(t.TempDir(), "notes.txt")
	writeFile(t, src, "hello")

	records := runOne(t, src, Options{OutDir: t.TempDir(), Workers: 1})

	if records[0].Status != model.StatusSuccess {
		t.Errorf("status = %q, want Success (reason: %s)", records[0].Status, records[0].Reason)
	}
}

func TestVerifyCopy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f.txt")
	writeFile(t, path, "content")
	good, _ := hashFile(path)

	if err := verifyCopy(path, good); err != nil {
		t.Errorf("matching hash: %v", err)
	}
	if err := verifyCopy(path, "deadbeef"); err == nil {
		t.Error("mismatching hash: expected an error, got nil")
	}
	if err := verifyCopy(filepath.Join(t.TempDir(), "missing"), good); err == nil {
		t.Error("missing file: expected an error, got nil")
	}
}

func TestRun_SourceChangedWhileCopyingFailsAndLeavesNoPartialFile(t *testing.T) {
	src := filepath.Join(t.TempDir(), "notes.txt")
	writeFile(t, src, "short")
	out := t.TempDir()

	// The scan recorded a bigger file than what is read back now.
	entries := make(chan scanner.Entry, 1)
	entries <- scanner.Entry{Path: src, Info: fakeFileInfo{name: "notes.txt", size: 500}, Kind: scanner.KindFile}
	close(entries)

	records := Run(entries, Options{OutDir: out, Workers: 1})

	if records[0].Status != model.StatusFailed {
		t.Fatalf("status = %q, want Failed", records[0].Status)
	}
	assertEmptyDir(t, filepath.Join(out, string(model.CategoryText)))
}

func TestRun_PublishedFilesNeverLeaveStagingFilesBehind(t *testing.T) {
	in := t.TempDir()
	out := t.TempDir()
	src := filepath.Join(in, "notes.txt")
	writeFile(t, src, "hello")

	runOne(t, src, Options{OutDir: out, Workers: 1})

	entries, err := os.ReadDir(filepath.Join(out, string(model.CategoryText)))
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "notes.txt" {
		t.Errorf("category dir has %d entries, want only notes.txt: %v", len(entries), entries)
	}
}

func TestRun_CopyPreservesModTime(t *testing.T) {
	src := filepath.Join(t.TempDir(), "notes.txt")
	writeFile(t, src, "hello")
	modTime := time.Date(2019, 3, 4, 5, 6, 7, 0, time.UTC)
	if err := os.Chtimes(src, modTime, modTime); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}

	records := runOne(t, src, Options{OutDir: t.TempDir(), Workers: 1})

	if got := statInfo(t, records[0].DestPath).ModTime(); !got.Equal(modTime) {
		t.Errorf("mtime = %v, want %v", got, modTime)
	}
}

// Many workers copying same-named files with different content must each
// get their own destination: none may overwrite another.
func TestRun_ConcurrentSameNameFilesNeverOverwriteEachOther(t *testing.T) {
	const files = 40
	in := t.TempDir()
	out := t.TempDir()

	entries := make(chan scanner.Entry, files)
	for i := 0; i < files; i++ {
		src := filepath.Join(in, fmt.Sprintf("dir%d", i), "notes.txt")
		writeFile(t, src, fmt.Sprintf("distinct content #%d", i))
		entries <- fileEntry(t, src)
	}
	close(entries)

	records := Run(entries, Options{OutDir: out, Workers: 16})

	if len(records) != files {
		t.Fatalf("got %d records, want %d", len(records), files)
	}
	seen := map[string]bool{}
	for _, r := range records {
		if r.Status != model.StatusSuccess && r.Status != model.StatusRenamed {
			t.Errorf("%s: status %q (reason: %s)", r.SourcePath, r.Status, r.Reason)
		}
		if seen[r.DestPath] {
			t.Errorf("two files were written to %s", r.DestPath)
		}
		seen[r.DestPath] = true
		if got, want := readDest(t, r.DestPath), readDest(t, r.SourcePath); got != want {
			t.Errorf("%s holds %q, want %q", r.DestPath, got, want)
		}
	}
}

// Identical files racing for the same name must end up as one copy plus
// "already backed up" records, not as duplicates.
func TestRun_ConcurrentIdenticalFilesAreDeduplicated(t *testing.T) {
	const files = 20
	in := t.TempDir()
	out := t.TempDir()

	entries := make(chan scanner.Entry, files)
	for i := 0; i < files; i++ {
		src := filepath.Join(in, fmt.Sprintf("dir%d", i), "notes.txt")
		writeFile(t, src, "identical content")
		entries <- fileEntry(t, src)
	}
	close(entries)

	records := Run(entries, Options{OutDir: out, Workers: 16})

	var copied int
	for _, r := range records {
		if r.Status == model.StatusSuccess {
			copied++
		}
		if r.DestPath != filepath.Join(out, string(model.CategoryText), "notes.txt") {
			t.Errorf("%s ended up at %s, want the single shared copy", r.SourcePath, r.DestPath)
		}
	}
	if copied != 1 {
		t.Errorf("%d files were reported as freshly copied, want exactly 1", copied)
	}
}

func TestRun_SecondRunSkipsEverythingAlreadyBackedUp(t *testing.T) {
	in := t.TempDir()
	out := t.TempDir()
	a := filepath.Join(in, "a", "notes.txt")
	b := filepath.Join(in, "b", "notes.txt")
	writeFile(t, a, "content A")
	writeFile(t, b, "content B")

	for run, want := range []model.Status{model.StatusSuccess, model.StatusAlreadyBackedUp} {
		entries := make(chan scanner.Entry, 2)
		entries <- fileEntry(t, a)
		entries <- fileEntry(t, b)
		close(entries)

		for _, r := range Run(entries, Options{OutDir: out, Workers: 1}) {
			if run == 1 && r.Status != want {
				t.Errorf("run %d: %s has status %q, want %q", run+1, r.SourcePath, r.Status, want)
			}
		}
	}
}

func TestRun_SourceHashIsComputedOnceForSeveralCollisions(t *testing.T) {
	out := t.TempDir()
	dir := filepath.Join(out, string(model.CategoryText))
	// Two same-sized existing files, so findExisting asks for the source
	// hash twice.
	writeFile(t, filepath.Join(dir, "notes.txt"), "AAAAA")
	writeFile(t, filepath.Join(dir, "notes_1.txt"), "BBBBB")
	src := filepath.Join(t.TempDir(), "notes.txt")
	writeFile(t, src, "CCCCC")

	opens := 0
	original := openSource
	openSource = func(path string) (io.ReadCloser, error) {
		opens++
		return original(path)
	}
	defer func() { openSource = original }()

	records := runOne(t, src, Options{OutDir: out, Workers: 1})

	if records[0].Status != model.StatusRenamed {
		t.Fatalf("status = %q, want Renamed (reason: %s)", records[0].Status, records[0].Reason)
	}
	// One open to classify and copy, one to hash for the comparisons.
	if opens != 2 {
		t.Errorf("source opened %d times, want 2", opens)
	}
}

func TestRun_SourceReopenFailureWhileHashingFails(t *testing.T) {
	out := t.TempDir()
	writeFile(t, filepath.Join(out, string(model.CategoryText), "notes.txt"), "AAAAA")
	src := filepath.Join(t.TempDir(), "notes.txt")
	writeFile(t, src, "CCCCC")

	opens := 0
	original := openSource
	openSource = func(path string) (io.ReadCloser, error) {
		opens++
		if opens > 1 {
			return nil, errors.New("simulated reopen failure")
		}
		return original(path)
	}
	defer func() { openSource = original }()

	records := runOne(t, src, Options{OutDir: out, Workers: 1})

	if records[0].Status != model.StatusFailed {
		t.Errorf("status = %q, want Failed (reason: %s)", records[0].Status, records[0].Reason)
	}
}

func TestStream_EmitsEveryRecordWithoutBuffering(t *testing.T) {
	in := t.TempDir()
	out := t.TempDir()
	entries := make(chan scanner.Entry, 3)
	for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
		src := filepath.Join(in, name)
		writeFile(t, src, "x"+name)
		entries <- fileEntry(t, src)
	}
	close(entries)

	var got int
	Stream(entries, Options{OutDir: out, Workers: 2}, func(model.Record) { got++ })

	if got != 3 {
		t.Errorf("emit called %d times, want 3", got)
	}
}

func TestRun_PublishFailureProducesFailedRecord(t *testing.T) {
	// A staging file that vanishes before it can be published.
	original := createStaging
	createStaging = func(dir string) (stagingFile, error) {
		return brokenStagingFile{name: filepath.Join(dir, "vanished.part")}, nil
	}
	defer func() { createStaging = original }()

	src := filepath.Join(t.TempDir(), "notes.txt")
	writeFile(t, src, "hello")

	records := runOne(t, src, Options{OutDir: t.TempDir(), Workers: 1})

	if records[0].Status != model.StatusFailed {
		t.Errorf("status = %q, want Failed (reason: %s)", records[0].Status, records[0].Reason)
	}
}

func TestRun_SyncOptionStillCopiesCorrectly(t *testing.T) {
	src := filepath.Join(t.TempDir(), "notes.txt")
	writeFile(t, src, "hello")

	records := runOne(t, src, Options{OutDir: t.TempDir(), Workers: 1, Sync: true})

	if records[0].Status != model.StatusSuccess || readDest(t, records[0].DestPath) != "hello" {
		t.Errorf("got %q (%s), want a successful copy", records[0].Status, records[0].Reason)
	}
}

func TestRun_InvalidWindowsNameIsSavedUnderAPortableName(t *testing.T) {
	in := t.TempDir()
	out := t.TempDir()
	src := filepath.Join(in, "voice note: 1.")
	writeFile(t, src, "audio bytes")

	records := runOne(t, src, Options{OutDir: out, Workers: 1})

	rec := records[0]
	want := filepath.Join(out, string(rec.Category), "voice note_ 1")
	if rec.DestPath != want {
		t.Fatalf("destPath = %q, want %q (status %q, reason %s)", rec.DestPath, want, rec.Status, rec.Reason)
	}
	if rec.Status != model.StatusRenamed || !strings.Contains(rec.Reason, "voice note_ 1") {
		t.Errorf("got %q / %q, want Renamed with the new name in the reason", rec.Status, rec.Reason)
	}
	if got := readDest(t, want); got != "audio bytes" {
		t.Errorf("content = %q, want %q", got, "audio bytes")
	}
}

func TestRun_SanitizedNameIsRecognizedAsAlreadyBackedUpOnRerun(t *testing.T) {
	in := t.TempDir()
	out := t.TempDir()
	a := filepath.Join(in, "a", "note?.txt")
	b := filepath.Join(in, "b", "note_.txt")
	writeFile(t, a, "first")
	writeFile(t, b, "second, different")

	for _, src := range []string{a, b} {
		runOne(t, src, Options{OutDir: out, Workers: 1})
	}
	records := runOne(t, a, Options{OutDir: out, Workers: 1}) // second pass

	if records[0].Status != model.StatusAlreadyBackedUp {
		t.Errorf("rerun status = %q, want Already Backed Up (reason: %s)", records[0].Status, records[0].Reason)
	}
}

func TestRun_DryRunReportsThePortableDestination(t *testing.T) {
	src := filepath.Join(t.TempDir(), "a:b.txt")
	writeFile(t, src, "hello")
	out := t.TempDir()

	records := runOne(t, src, Options{OutDir: out, Workers: 1, DryRun: true})

	if want := filepath.Join(out, string(model.CategoryText), "a_b.txt"); records[0].DestPath != want {
		t.Errorf("destPath = %q, want %q", records[0].DestPath, want)
	}
}

func TestRun_InvalidNameCollidingWithADifferentFileKeepsBothReasons(t *testing.T) {
	in := t.TempDir()
	out := t.TempDir()
	dir := filepath.Join(out, string(model.CategoryText))
	writeFile(t, filepath.Join(dir, "a_b.txt"), "someone else's content")
	src := filepath.Join(in, "a:b.txt")
	writeFile(t, src, "mine")

	records := runOne(t, src, Options{OutDir: out, Workers: 1})

	rec := records[0]
	if rec.DestPath != filepath.Join(dir, "a_b_1.txt") {
		t.Errorf("destPath = %q, want a_b_1.txt", rec.DestPath)
	}
	if !strings.Contains(rec.Reason, "not valid on Windows") || !strings.Contains(rec.Reason, "name collision") {
		t.Errorf("reason %q should mention both the invalid name and the collision", rec.Reason)
	}
}
