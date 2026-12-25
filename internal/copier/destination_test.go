package copier

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/gustavoaveiro/sortinel/internal/model"
)

func hashFileContent(t *testing.T, content string) (hash string, size int64) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "src.tmp")
	writeFile(t, path, content)
	h, err := hashFile(path)
	if err != nil {
		t.Fatalf("hashFile: %v", err)
	}
	return h, int64(len(content))
}

func constHash(hash string) hashFunc {
	return func() (string, error) { return hash, nil }
}

func failingHash() hashFunc {
	return func() (string, error) { return "", errors.New("simulated hash failure") }
}

func TestCandidatePath(t *testing.T) {
	dir := filepath.Join("out", "Text")
	for _, tc := range []struct {
		name string
		file string
		n    int
		want string
	}{
		{"first try keeps the name", "notes.txt", 0, filepath.Join(dir, "notes.txt")},
		{"suffix goes before the extension", "notes.txt", 2, filepath.Join(dir, "notes_2.txt")},
		{"no extension", "README", 1, filepath.Join(dir, "README_1")},
		{"dotfile keeps its identity", ".hidden", 1, filepath.Join(dir, ".hidden_1")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := candidatePath(dir, tc.file, tc.n); got != tc.want {
				t.Errorf("candidatePath = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestFindExisting_FreshDirectory(t *testing.T) {
	dup, free, err := findExisting(t.TempDir(), "notes.txt", 5, failingHash())
	if err != nil {
		t.Fatalf("findExisting: %v", err)
	}
	if dup != "" || free != 0 {
		t.Errorf("got duplicate %q, free %d; want none and 0", dup, free)
	}
}

func TestFindExisting_SkipsDifferentFilesAndFindsDuplicate(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "notes.txt"), "different content")
	writeFile(t, filepath.Join(dir, "notes_1.txt"), "target content")
	hash, size := hashFileContent(t, "target content")

	dup, _, err := findExisting(dir, "notes.txt", size, constHash(hash))
	if err != nil {
		t.Fatalf("findExisting: %v", err)
	}
	if dup != filepath.Join(dir, "notes_1.txt") {
		t.Errorf("duplicate = %q, want notes_1.txt", dup)
	}
}

func TestFindExisting_ReturnsFirstFreeSlot(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "notes.txt"), "AAAA")
	writeFile(t, filepath.Join(dir, "notes_1.txt"), "BBBB")

	dup, free, err := findExisting(dir, "notes.txt", 5, constHash("deadbeef"))
	if err != nil {
		t.Fatalf("findExisting: %v", err)
	}
	if dup != "" || free != 2 {
		t.Errorf("got duplicate %q, free %d; want none and 2", dup, free)
	}
}

func TestFindExisting_StatErrorPropagates(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits behave differently on windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("running as root ignores directory permissions")
	}

	dir := filepath.Join(t.TempDir(), "locked")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.Chmod(dir, 0o000); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	defer os.Chmod(dir, 0o755)

	if _, _, err := findExisting(dir, "notes.txt", 5, constHash("x")); err == nil {
		t.Fatal("expected a stat error, got nil")
	}
}

func TestFindExisting_UnreadableExistingFileErrors(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits behave differently on windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("running as root ignores file permissions")
	}

	dir := t.TempDir()
	existing := filepath.Join(dir, "notes.txt")
	writeFile(t, existing, "same size!")
	if err := os.Chmod(existing, 0o000); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	defer os.Chmod(existing, 0o644)

	if _, _, err := findExisting(dir, "notes.txt", int64(len("same size!")), constHash("x")); err == nil {
		t.Fatal("expected a hashFile error, got nil")
	}
}

func TestFindExisting_SourceHashErrorPropagates(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "notes.txt"), "same size!")

	if _, _, err := findExisting(dir, "notes.txt", int64(len("same size!")), failingHash()); err == nil {
		t.Fatal("expected the source hash error, got nil")
	}
}

func TestFindExisting_ExhaustsCollisionAttempts(t *testing.T) {
	original := maxCollisionAttempts
	maxCollisionAttempts = 2
	defer func() { maxCollisionAttempts = original }()

	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "notes.txt"), "AAAA")
	writeFile(t, filepath.Join(dir, "notes_1.txt"), "BBBB")
	writeFile(t, filepath.Join(dir, "notes_2.txt"), "CCCC")

	if _, _, err := findExisting(dir, "notes.txt", 5, constHash("x")); err == nil {
		t.Fatal("expected an exhausted-collisions error, got nil")
	}
}

func stagedFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "staged.part")
	writeFile(t, path, content)
	return path
}

func TestClaim_FreshNameIsSuccess(t *testing.T) {
	dir := t.TempDir()
	hash, size := hashFileContent(t, "content")

	place, err := claim(stagedFile(t, "content"), dir, "notes.txt", 0, size, hash)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if place.status != model.StatusSuccess || place.path != filepath.Join(dir, "notes.txt") {
		t.Errorf("got %+v, want Success at notes.txt", place)
	}
	if got := readDest(t, place.path); got != "content" {
		t.Errorf("published content = %q, want %q", got, "content")
	}
}

func TestClaim_TakenNameIsRenamed(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "notes.txt"), "someone else")
	hash, size := hashFileContent(t, "content")

	place, err := claim(stagedFile(t, "content"), dir, "notes.txt", 0, size, hash)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if place.status != model.StatusRenamed || place.path != filepath.Join(dir, "notes_1.txt") {
		t.Errorf("got %+v, want Renamed to notes_1.txt", place)
	}
	if place.reason == "" {
		t.Error("expected a non-empty reason for the renamed file")
	}
	if got := readDest(t, filepath.Join(dir, "notes.txt")); got != "someone else" {
		t.Errorf("existing file was overwritten: %q", got)
	}
}

func TestClaim_DotfileCollisionPreservesName(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".hidden"), "different content")
	hash, size := hashFileContent(t, "target content")

	place, err := claim(stagedFile(t, "target content"), dir, ".hidden", 0, size, hash)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if want := filepath.Join(dir, ".hidden_1"); place.path != want {
		t.Errorf("path = %q, want %q (not _1.hidden)", place.path, want)
	}
}

func TestClaim_IdenticalFileTakingTheNameIsAlreadyBackedUp(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "notes.txt"), "content")
	hash, size := hashFileContent(t, "content")

	place, err := claim(stagedFile(t, "content"), dir, "notes.txt", 0, size, hash)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if place.status != model.StatusAlreadyBackedUp || place.path != filepath.Join(dir, "notes.txt") {
		t.Errorf("got %+v, want Already Backed Up at notes.txt", place)
	}
}

func TestClaim_ExistingFileUnreadableErrors(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits behave differently on windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("running as root ignores file permissions")
	}

	dir := t.TempDir()
	existing := filepath.Join(dir, "notes.txt")
	writeFile(t, existing, "content")
	if err := os.Chmod(existing, 0o000); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	defer os.Chmod(existing, 0o644)
	hash, size := hashFileContent(t, "content")

	if _, err := claim(stagedFile(t, "content"), dir, "notes.txt", 0, size, hash); err == nil {
		t.Fatal("expected a hashFile error, got nil")
	}
}

func TestClaim_ExistingFileVanishingErrors(t *testing.T) {
	// linkFile reports the name as taken, but nothing is there to compare
	// against - as if the other file were deleted in between.
	original := linkFile
	linkFile = func(string, string) error { return fs.ErrExist }
	defer func() { linkFile = original }()

	if _, err := claim(stagedFile(t, "content"), t.TempDir(), "notes.txt", 0, 7, "x"); err == nil {
		t.Fatal("expected a stat error, got nil")
	}
}

func TestClaim_PublishErrorPropagates(t *testing.T) {
	// The staged file doesn't exist, so neither linking nor the rename
	// fallback can work.
	_, err := claim(filepath.Join(t.TempDir(), "missing.part"), t.TempDir(), "notes.txt", 0, 7, "x")
	if err == nil {
		t.Fatal("expected a publish error, got nil")
	}
}

func TestClaim_ExhaustsCollisionAttempts(t *testing.T) {
	original := maxCollisionAttempts
	maxCollisionAttempts = 1
	defer func() { maxCollisionAttempts = original }()

	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "notes.txt"), "AAAA")
	writeFile(t, filepath.Join(dir, "notes_1.txt"), "BBBB")

	if _, err := claim(stagedFile(t, "content"), dir, "notes.txt", 0, 7, "x"); err == nil {
		t.Fatal("expected an exhausted-collisions error, got nil")
	}
}

func TestPublish_FallsBackToRenameWithoutHardLinks(t *testing.T) {
	original := linkFile
	linkFile = func(string, string) error { return errors.New("operation not supported") }
	defer func() { linkFile = original }()

	dir := t.TempDir()
	staged := stagedFile(t, "content")
	dst := filepath.Join(dir, "notes.txt")

	if err := publish(staged, dst); err != nil {
		t.Fatalf("publish: %v", err)
	}
	if got := readDest(t, dst); got != "content" {
		t.Errorf("published content = %q, want %q", got, "content")
	}
}

func TestPublish_FallbackNeverReplacesExistingFile(t *testing.T) {
	original := linkFile
	linkFile = func(string, string) error { return errors.New("operation not supported") }
	defer func() { linkFile = original }()

	dst := filepath.Join(t.TempDir(), "notes.txt")
	writeFile(t, dst, "existing")

	err := publish(stagedFile(t, "content"), dst)
	if !errors.Is(err, fs.ErrExist) {
		t.Fatalf("publish error = %v, want fs.ErrExist", err)
	}
	if got := readDest(t, dst); got != "existing" {
		t.Errorf("existing file was replaced: %q", got)
	}
}

func TestPublish_FallbackLstatErrorPropagates(t *testing.T) {
	original := linkFile
	linkFile = func(string, string) error { return errors.New("operation not supported") }
	defer func() { linkFile = original }()

	// A path component that's a regular file makes Lstat fail with
	// something other than "not exist".
	blocker := filepath.Join(t.TempDir(), "blocker")
	writeFile(t, blocker, "file")

	err := publish(stagedFile(t, "content"), filepath.Join(blocker, "notes.txt"))
	if err == nil || errors.Is(err, fs.ErrExist) {
		t.Fatalf("publish error = %v, want a non-ErrExist error", err)
	}
}

func TestPortableName(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"ordinary names are untouched", "photo 1 (copy).jpg", "photo 1 (copy).jpg"},
		{"keeps dots and unicode", "relatório.v2.final.pdf", "relatório.v2.final.pdf"},
		{"colon", "com.app:channel_2026.tlog", "com.app_channel_2026.tlog"},
		{"every forbidden character", `a<b>c:d"e\f|g?h*i.txt`, "a_b_c_d_e_f_g_h_i.txt"},
		{"control character", "a\x01b.txt", "a_b.txt"},
		{"trailing dot (WhatsApp voice notes)", "AUD-20260411-WA0001.", "AUD-20260411-WA0001"},
		{"trailing spaces and dots", "name. . ", "name"},
		{"only dots", "...", "_"},
		{"reserved device name", "CON", "_CON"},
		{"reserved name with extension, any case", "nul.txt", "_nul.txt"},
		{"reserved name as a prefix is fine", "console.txt", "console.txt"},
		{"dotfile is kept", ".hidden", ".hidden"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := portableName(tc.in); got != tc.want {
				t.Errorf("portableName(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
