package copier

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func sizedInfo(t *testing.T, content string) os.FileInfo {
	t.Helper()
	path := filepath.Join(t.TempDir(), "src")
	writeFile(t, path, content)
	return statInfo(t, path)
}

func TestStage_WritesHashesAndPreservesMetadata(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sub")
	src := filepath.Join(t.TempDir(), "src.txt")
	writeFile(t, src, "hello world")
	modTime := time.Date(2020, 5, 6, 7, 8, 9, 0, time.UTC)
	if err := os.Chtimes(src, modTime, modTime); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
	info := statInfo(t, src)

	path, hash, err := stage(strings.NewReader("hello world"), dir, info, true)
	if err != nil {
		t.Fatalf("stage: %v", err)
	}

	if filepath.Dir(path) != dir || !strings.HasPrefix(filepath.Base(path), stagingPrefix) ||
		!strings.HasSuffix(path, stagingSuffix) {
		t.Errorf("staged at %q, want a %s*%s file in %s", path, stagingPrefix, stagingSuffix, dir)
	}
	if got := readDest(t, path); got != "hello world" {
		t.Errorf("staged content = %q, want %q", got, "hello world")
	}
	if want, _ := hashFile(path); hash != want {
		t.Errorf("hash = %q, want %q", hash, want)
	}
	if got := statInfo(t, path).ModTime(); !got.Equal(modTime) {
		t.Errorf("mtime = %v, want %v", got, modTime)
	}
}

func TestStage_MkdirAllFailsWhenAncestorIsAFile(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "blocker")
	writeFile(t, blocker, "I am a file, not a directory")

	_, _, err := stage(strings.NewReader("content"), filepath.Join(blocker, "sub"), sizedInfo(t, "content"), true)
	if err == nil {
		t.Fatal("expected an error, got nil")
	}
}

func TestStage_CreateFailsWhenDirNotWritable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits behave differently on windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("running as root ignores directory permissions")
	}

	dir := filepath.Join(t.TempDir(), "readonly")
	if err := os.MkdirAll(dir, 0o555); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	defer os.Chmod(dir, 0o755)

	if _, _, err := stage(strings.NewReader("content"), dir, sizedInfo(t, "content"), true); err == nil {
		t.Fatal("expected an error, got nil")
	}
}

func TestStage_ReadErrorLeavesNothingBehind(t *testing.T) {
	dir := t.TempDir()

	if _, _, err := stage(erroringReader{}, dir, sizedInfo(t, "content"), true); err == nil {
		t.Fatal("expected an error, got nil")
	}
	assertEmptyDir(t, dir)
}

func TestStage_SizeMismatchFailsAndLeavesNothingBehind(t *testing.T) {
	dir := t.TempDir()

	// The scan saw 7 bytes but the file now yields 3: it changed (or was
	// truncated) while being read.
	_, _, err := stage(strings.NewReader("abc"), dir, sizedInfo(t, "content"), true)
	if err == nil || !strings.Contains(err.Error(), "changed while copying") {
		t.Fatalf("error = %v, want a 'changed while copying' error", err)
	}
	assertEmptyDir(t, dir)
}

func TestRemoveStaleStaging_RemovesOnlyStagingFiles(t *testing.T) {
	out := t.TempDir()
	stale := filepath.Join(out, "Images", stagingPrefix+"123"+stagingSuffix)
	keep := []string{
		filepath.Join(out, "Images", "photo.jpg"),
		filepath.Join(out, "Images", "notes.part"),
		filepath.Join(out, stagingPrefix+"dir"+stagingSuffix, "inside.txt"),
	}
	writeFile(t, stale, "half written")
	for _, k := range keep {
		writeFile(t, k, "keep me")
	}

	RemoveStaleStaging(out)

	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("stale staging file still exists (err: %v)", err)
	}
	for _, k := range keep {
		if _, err := os.Stat(k); err != nil {
			t.Errorf("%s was removed: %v", k, err)
		}
	}
}

func TestRemoveStaleStaging_MissingDirIsIgnored(t *testing.T) {
	RemoveStaleStaging(filepath.Join(t.TempDir(), "does-not-exist"))
}

func TestRemoveStaleStaging_UnreadableSubdirIsSkipped(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits behave differently on windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("running as root ignores directory permissions")
	}

	out := t.TempDir()
	locked := filepath.Join(out, "locked")
	if err := os.MkdirAll(locked, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.Chmod(locked, 0o000); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	defer os.Chmod(locked, 0o755)
	stale := filepath.Join(out, stagingPrefix+"1"+stagingSuffix)
	writeFile(t, stale, "half written")

	RemoveStaleStaging(out)

	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("stale file next to the unreadable directory still exists (err: %v)", err)
	}
}

func assertEmptyDir(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("%s should be empty, found %d entries (first: %s)", dir, len(entries), entries[0].Name())
	}
}

// brokenStagingFile accepts writes but fails the named step.
type brokenStagingFile struct {
	name   string
	failOn string
}

func (f brokenStagingFile) Write(p []byte) (int, error) { return len(p), nil }
func (f brokenStagingFile) Name() string                { return f.name }
func (f brokenStagingFile) Sync() error {
	if f.failOn == "Sync" {
		return errors.New("simulated sync failure")
	}
	return nil
}
func (f brokenStagingFile) Close() error {
	if f.failOn == "Close" {
		return errors.New("simulated close failure")
	}
	return nil
}

func TestStage_FlushAndCloseErrorsPropagate(t *testing.T) {
	for _, step := range []string{"Sync", "Close"} {
		t.Run(step, func(t *testing.T) {
			original := createStaging
			createStaging = func(dir string) (stagingFile, error) {
				return brokenStagingFile{name: filepath.Join(dir, "x.part"), failOn: step}, nil
			}
			defer func() { createStaging = original }()

			_, _, err := stage(strings.NewReader("content"), t.TempDir(), sizedInfo(t, "content"), true)
			if err == nil || !strings.Contains(err.Error(), "simulated") {
				t.Fatalf("error = %v, want the simulated %s failure", err, step)
			}
		})
	}
}

func TestStage_OnlyFlushesWhenAsked(t *testing.T) {
	original := createStaging
	createStaging = func(dir string) (stagingFile, error) {
		return brokenStagingFile{name: filepath.Join(dir, "x.part"), failOn: "Sync"}, nil
	}
	defer func() { createStaging = original }()

	if _, _, err := stage(strings.NewReader("content"), t.TempDir(), sizedInfo(t, "content"), false); err != nil {
		t.Errorf("stage without flush touched Sync: %v", err)
	}
}
