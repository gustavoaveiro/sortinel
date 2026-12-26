package copier

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gustavoaveiro/sortinel/internal/model"
	"github.com/gustavoaveiro/sortinel/internal/scanner"
)

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// crossFilesystem makes moving src look like a move to another filesystem:
// linking or renaming it fails with EXDEV, while every other file (the
// staged copy) behaves normally.
func crossFilesystem(t *testing.T, src string) {
	t.Helper()
	origLink, origRename := linkFile, renameFile
	linkFile = func(old, new string) error {
		if old == src {
			return syscall.EXDEV
		}
		return origLink(old, new)
	}
	renameFile = func(old, new string) error {
		if old == src {
			return syscall.EXDEV
		}
		return origRename(old, new)
	}
	t.Cleanup(func() { linkFile, renameFile = origLink, origRename })
}

func TestMove_SameFilesystemRenamesWithoutCopyingData(t *testing.T) {
	src := filepath.Join(t.TempDir(), "notes.txt")
	writeFile(t, src, "hello")
	before := statInfo(t, src)

	records := runOne(t, src, Options{OutDir: t.TempDir(), Workers: 1, Move: true})

	rec := records[0]
	if rec.Status != model.StatusSuccess || !rec.SourceRemoved {
		t.Fatalf("got %q removed=%v (reason: %s), want Success and the source removed", rec.Status, rec.SourceRemoved, rec.Reason)
	}
	if exists(src) {
		t.Error("the original is still in place")
	}
	if got := readDest(t, rec.DestPath); got != "hello" {
		t.Errorf("destination content = %q, want %q", got, "hello")
	}
	if !os.SameFile(before, statInfo(t, rec.DestPath)) {
		t.Error("destination is a different file: the data was copied instead of moved")
	}
	if rec.SHA256 == "" {
		t.Error("the moved file has no SHA-256 in its record")
	}
}

func TestMove_NameCollisionKeepsBothFilesAndRemovesOnlyTheOriginal(t *testing.T) {
	out := t.TempDir()
	dir := filepath.Join(out, string(model.CategoryText))
	writeFile(t, filepath.Join(dir, "notes.txt"), "someone else's content")
	src := filepath.Join(t.TempDir(), "notes.txt")
	writeFile(t, src, "mine")

	rec := runOne(t, src, Options{OutDir: out, Workers: 1, Move: true})[0]

	if rec.Status != model.StatusRenamed || rec.DestPath != filepath.Join(dir, "notes_1.txt") || !rec.SourceRemoved {
		t.Fatalf("got %q at %s removed=%v (%s)", rec.Status, rec.DestPath, rec.SourceRemoved, rec.Reason)
	}
	if got := readDest(t, filepath.Join(dir, "notes.txt")); got != "someone else's content" {
		t.Errorf("existing file was modified: %q", got)
	}
}

func TestMove_IdenticalFileAlreadyAtDestinationRemovesOnlyTheOriginal(t *testing.T) {
	out := t.TempDir()
	dest := filepath.Join(out, string(model.CategoryText), "notes.txt")
	writeFile(t, dest, "same content")
	src := filepath.Join(t.TempDir(), "notes.txt")
	writeFile(t, src, "same content")

	rec := runOne(t, src, Options{OutDir: out, Workers: 1, Move: true})[0]

	if rec.Status != model.StatusAlreadyBackedUp || !rec.SourceRemoved {
		t.Fatalf("got %q removed=%v (%s), want Already Backed Up and the source removed", rec.Status, rec.SourceRemoved, rec.Reason)
	}
	if exists(src) {
		t.Error("the duplicate original was not removed")
	}
	if got := readDest(t, dest); got != "same content" {
		t.Errorf("the backed up copy changed: %q", got)
	}
}

func TestMove_DifferentContentAtTheSameNameIsNeverTreatedAsADuplicate(t *testing.T) {
	out := t.TempDir()
	dir := filepath.Join(out, string(model.CategoryText))
	// Same size, different bytes: only a hash comparison tells them apart.
	writeFile(t, filepath.Join(dir, "notes.txt"), "AAAA")
	src := filepath.Join(t.TempDir(), "notes.txt")
	writeFile(t, src, "BBBB")

	rec := runOne(t, src, Options{OutDir: out, Workers: 1, Move: true})[0]

	if rec.Status != model.StatusRenamed || readDest(t, rec.DestPath) != "BBBB" {
		t.Errorf("got %q at %s, want the file kept under a new name", rec.Status, rec.DestPath)
	}
}

func TestMove_AcrossFilesystemsCopiesVerifiesThenRemoves(t *testing.T) {
	src := filepath.Join(t.TempDir(), "notes.txt")
	writeFile(t, src, "hello")
	crossFilesystem(t, src)

	rec := runOne(t, src, Options{OutDir: t.TempDir(), Workers: 1, Move: true})[0]

	if rec.Status != model.StatusSuccess || !rec.SourceRemoved {
		t.Fatalf("got %q removed=%v (%s)", rec.Status, rec.SourceRemoved, rec.Reason)
	}
	if exists(src) {
		t.Error("the original is still in place")
	}
	if got := readDest(t, rec.DestPath); got != "hello" {
		t.Errorf("destination content = %q, want %q", got, "hello")
	}
}

func TestMove_CorruptCopyKeepsTheOriginalAndRemovesTheBadCopy(t *testing.T) {
	src := filepath.Join(t.TempDir(), "notes.txt")
	writeFile(t, src, "hello")
	crossFilesystem(t, src)
	original := verify
	verify = func(string, string) error { return errors.New("simulated corruption") }
	defer func() { verify = original }()

	rec := runOne(t, src, Options{OutDir: t.TempDir(), Workers: 1, Move: true})[0]

	if rec.Status != model.StatusFailed || rec.SourceRemoved {
		t.Fatalf("got %q removed=%v, want Failed with the source kept", rec.Status, rec.SourceRemoved)
	}
	if got := readDest(t, src); got != "hello" {
		t.Errorf("the original was damaged: %q", got)
	}
	if exists(rec.DestPath) {
		t.Errorf("the bad copy was left at %s", rec.DestPath)
	}
}

func TestMove_SourceModifiedAfterTheScanIsKept(t *testing.T) {
	src := filepath.Join(t.TempDir(), "notes.txt")
	writeFile(t, src, "hello")
	entry := fileEntry(t, src) // the scan sees the file as it is now
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(src, later, later); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
	entries := make(chan scanner.Entry, 1)
	entries <- entry
	close(entries)

	rec := Run(entries, Options{OutDir: t.TempDir(), Workers: 1, Move: true})[0]

	if rec.SourceRemoved || !exists(src) {
		t.Fatalf("a file changed after the scan was removed (removed=%v)", rec.SourceRemoved)
	}
	if !strings.Contains(rec.Reason, "changed after the scan") {
		t.Errorf("reason %q should say why the source was kept", rec.Reason)
	}
}

func TestMove_FailedRemovalKeepsTheOriginalAndReportsIt(t *testing.T) {
	original := removeFile
	removeFile = func(string) error { return errors.New("permission denied") }
	defer func() { removeFile = original }()
	src := filepath.Join(t.TempDir(), "notes.txt")
	writeFile(t, src, "hello")

	rec := runOne(t, src, Options{OutDir: t.TempDir(), Workers: 1, Move: true})[0]

	if rec.SourceRemoved || !strings.Contains(rec.Reason, "could not remove it: permission denied") {
		t.Errorf("removed=%v reason=%q, want the failure reported", rec.SourceRemoved, rec.Reason)
	}
	if rec.Status != model.StatusSuccess || !exists(rec.DestPath) {
		t.Errorf("the copy itself should still be a success: %q at %s", rec.Status, rec.DestPath)
	}
}

func TestMove_OriginalAlreadyGoneCountsAsRemoved(t *testing.T) {
	original := removeFile
	removeFile = func(path string) error { return os.ErrNotExist }
	defer func() { removeFile = original }()
	src := filepath.Join(t.TempDir(), "notes.txt")
	writeFile(t, src, "hello")

	rec := runOne(t, src, Options{OutDir: t.TempDir(), Workers: 1, Move: true})[0]

	if !rec.SourceRemoved {
		t.Errorf("a source that vanished on its own should count as removed (reason %q)", rec.Reason)
	}
}

func TestMove_UnreadableSourceStateKeepsTheOriginal(t *testing.T) {
	original := lstatFile
	lstatFile = func(string) (os.FileInfo, error) { return nil, errors.New("simulated stat failure") }
	defer func() { lstatFile = original }()
	src := filepath.Join(t.TempDir(), "notes.txt")
	writeFile(t, src, "hello")

	rec := runOne(t, src, Options{OutDir: t.TempDir(), Workers: 1, Move: true})[0]

	if rec.SourceRemoved || !exists(src) || !strings.Contains(rec.Reason, "source kept: simulated stat failure") {
		t.Errorf("removed=%v exists=%v reason=%q", rec.SourceRemoved, exists(src), rec.Reason)
	}
}

func TestMove_WithoutHardLinksTheOriginalIsRenamedIntoPlace(t *testing.T) {
	original := linkFile
	linkFile = func(string, string) error { return errors.New("operation not supported") }
	defer func() { linkFile = original }()
	src := filepath.Join(t.TempDir(), "notes.txt")
	writeFile(t, src, "hello")

	rec := runOne(t, src, Options{OutDir: t.TempDir(), Workers: 1, Move: true})[0]

	if !rec.SourceRemoved || exists(src) || readDest(t, rec.DestPath) != "hello" {
		t.Errorf("removed=%v exists=%v reason=%q", rec.SourceRemoved, exists(src), rec.Reason)
	}
	if !strings.Contains(rec.Reason, "source moved") {
		t.Errorf("reason %q should say the source was moved", rec.Reason)
	}
}

func TestMove_HashFailureKeepsTheOriginal(t *testing.T) {
	src := filepath.Join(t.TempDir(), "notes.txt")
	writeFile(t, src, "hello")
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

	rec := runOne(t, src, Options{OutDir: t.TempDir(), Workers: 1, Move: true})[0]

	if rec.Status != model.StatusFailed || rec.SourceRemoved || !exists(src) {
		t.Errorf("got %q removed=%v exists=%v", rec.Status, rec.SourceRemoved, exists(src))
	}
}

func TestMove_ReopenFailureAfterAFailedMoveKeepsTheOriginal(t *testing.T) {
	src := filepath.Join(t.TempDir(), "notes.txt")
	writeFile(t, src, "hello")
	crossFilesystem(t, src)
	opens := 0
	original := openSource
	openSource = func(path string) (io.ReadCloser, error) {
		opens++
		if opens > 2 { // classify, hash, then the reopen for the copy
			return nil, errors.New("simulated reopen failure")
		}
		return original(path)
	}
	defer func() { openSource = original }()

	rec := runOne(t, src, Options{OutDir: t.TempDir(), Workers: 1, Move: true})[0]

	if rec.Status != model.StatusFailed || rec.SourceRemoved || !exists(src) {
		t.Errorf("got %q removed=%v exists=%v", rec.Status, rec.SourceRemoved, exists(src))
	}
}

func TestMove_StageFailureKeepsTheOriginal(t *testing.T) {
	src := filepath.Join(t.TempDir(), "notes.txt")
	writeFile(t, src, "hello")
	crossFilesystem(t, src)
	// The scan recorded a different size than what is there now.
	entries := make(chan scanner.Entry, 1)
	entries <- scanner.Entry{Path: src, Info: fakeFileInfo{name: "notes.txt", size: 500}, Kind: scanner.KindFile}
	close(entries)

	rec := Run(entries, Options{OutDir: t.TempDir(), Workers: 1, Move: true})[0]

	if rec.Status != model.StatusFailed || rec.SourceRemoved || !exists(src) {
		t.Errorf("got %q removed=%v exists=%v", rec.Status, rec.SourceRemoved, exists(src))
	}
}

func TestMove_ClaimFailureAfterCopyKeepsTheOriginal(t *testing.T) {
	src := filepath.Join(t.TempDir(), "notes.txt")
	writeFile(t, src, "hello")
	crossFilesystem(t, src)
	// A staging file that vanishes before it can be published.
	original := createStaging
	createStaging = func(dir string) (stagingFile, error) {
		return brokenStagingFile{name: filepath.Join(dir, "vanished.part")}, nil
	}
	defer func() { createStaging = original }()

	rec := runOne(t, src, Options{OutDir: t.TempDir(), Workers: 1, Move: true})[0]

	if rec.Status != model.StatusFailed || rec.SourceRemoved || !exists(src) {
		t.Errorf("got %q removed=%v exists=%v", rec.Status, rec.SourceRemoved, exists(src))
	}
}

func TestMove_DryRunNeverTouchesTheOriginal(t *testing.T) {
	src := filepath.Join(t.TempDir(), "notes.txt")
	writeFile(t, src, "hello")
	out := t.TempDir()

	rec := runOne(t, src, Options{OutDir: out, Workers: 1, Move: true, DryRun: true})[0]

	if rec.SourceRemoved || !exists(src) || exists(rec.DestPath) {
		t.Errorf("dry run changed something: removed=%v src=%v dest=%v", rec.SourceRemoved, exists(src), exists(rec.DestPath))
	}
	if rec.Reason != "dry run - not moved" {
		t.Errorf("reason = %q, want %q", rec.Reason, "dry run - not moved")
	}
}

func TestMove_NeverTouchesSymlinksExcludedFilesOrErrors(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real.txt")
	writeFile(t, target, "real")
	entries := make(chan scanner.Entry, 3)
	entries <- scanner.Entry{Path: target, Kind: scanner.KindSkippedSymlink}
	entries <- scanner.Entry{Path: target, Kind: scanner.KindExcluded, MatchedPattern: "*.txt"}
	entries <- scanner.Entry{Path: target, Kind: scanner.KindError, Err: errors.New("denied")}
	close(entries)

	for _, rec := range Run(entries, Options{OutDir: t.TempDir(), Workers: 1, Move: true}) {
		if rec.SourceRemoved {
			t.Errorf("%q entry reported its source as removed", rec.Status)
		}
	}
	if got := readDest(t, target); got != "real" {
		t.Errorf("a skipped file was modified: %q", got)
	}
}

func TestCopyMode_NeverRemovesTheOriginal(t *testing.T) {
	src := filepath.Join(t.TempDir(), "notes.txt")
	writeFile(t, src, "hello")

	rec := runOne(t, src, Options{OutDir: t.TempDir(), Workers: 1})[0]

	if rec.SourceRemoved || !exists(src) {
		t.Errorf("a plain copy removed its original (removed=%v)", rec.SourceRemoved)
	}
}

func TestMove_UncreatableCategoryFolderKeepsTheOriginal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits behave differently on windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("running as root ignores directory permissions")
	}
	src := filepath.Join(t.TempDir(), "notes.txt")
	writeFile(t, src, "hello")
	// Lookups inside out succeed, but creating the category folder is denied.
	out := t.TempDir()
	if err := os.Chmod(out, 0o555); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	defer os.Chmod(out, 0o755)

	rec := runOne(t, src, Options{OutDir: out, Workers: 1, Move: true})[0]

	if rec.Status != model.StatusFailed || rec.SourceRemoved || !exists(src) {
		t.Errorf("got %q removed=%v exists=%v", rec.Status, rec.SourceRemoved, exists(src))
	}
}
