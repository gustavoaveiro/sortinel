package copier

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/gustavoaveiro/sortinel/internal/model"
)

// maxCollisionAttempts bounds how many "name_N.ext" variants are tried
// before giving up on a destination slot for a file. Declared as a var
// (rather than const) so tests can shrink it to exercise the exhaustion path
// without creating thousands of files.
var maxCollisionAttempts = 10000

// linkFile publishes a fully written staging file under its final name. It
// fails with fs.ErrExist instead of replacing whatever is already there,
// which is what makes claiming a name safe between concurrent workers. It's
// a package variable so tests can simulate filesystems without hard links.
var linkFile = os.Link

// renameFile is os.Rename, a package variable so tests can simulate a move
// across filesystems, which fails with EXDEV.
var renameFile = os.Rename

// placement describes where a file ended up (or why it didn't move) after
// resolving name collisions against files already present in the
// destination directory.
type placement struct {
	path   string
	status model.Status
	reason string
}

// hashFunc returns the SHA-256 of the file being backed up. Callers pass a
// lazy implementation so the source is only read when a name collision
// makes the content hash necessary.
type hashFunc func() (string, error)

// windowsReserved are device names Windows refuses as a file's base name
// (CON, NUL, COM1, ...), whatever the extension.
var windowsReserved = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// portableName returns fileName in a form every common filesystem accepts.
// NTFS, FAT and exFAT (the usual formats of an external backup drive) reject
// names that Linux and Android allow: characters like : ? * " < > | and
// control characters, names ending in a dot or space, and device names such
// as CON or NUL. Such characters become "_", trailing dots and spaces are
// dropped and a reserved name gets a leading "_".
func portableName(fileName string) string {
	name := strings.Map(func(r rune) rune {
		if r < 0x20 || strings.ContainsRune(`<>:"\|?*`, r) {
			return '_'
		}
		return r
	}, fileName)
	name = strings.TrimRight(name, ". ")
	if name == "" {
		return "_"
	}
	if windowsReserved[strings.ToUpper(strings.SplitN(name, ".", 2)[0])] {
		name = "_" + name
	}
	return name
}

// splitName returns the parts of fileName that collision suffixes go
// between, e.g. "photo.jpg" -> ("photo", ".jpg").
func splitName(fileName string) (base, ext string) {
	ext = filepath.Ext(fileName)
	base = strings.TrimSuffix(fileName, ext)
	if base == "" {
		// A dotfile with no further dots (e.g. ".hidden"): filepath.Ext
		// treats the whole name as the "extension", which would otherwise
		// rename a collision to "_1.hidden" instead of ".hidden_1". Treat
		// the full name as the base instead, so the dotfile's identity is
		// preserved and the suffix lands where a human would expect it.
		return fileName, ""
	}
	return base, ext
}

func candidatePath(dir, fileName string, n int) string {
	if n == 0 {
		return filepath.Join(dir, fileName)
	}
	base, ext := splitName(fileName)
	return filepath.Join(dir, fmt.Sprintf("%s_%d%s", base, n, ext))
}

// sameContent reports whether the file at path (already stat'ed as info)
// is byte-identical to the source, comparing sizes first so differently
// sized files never get hashed.
func sameContent(path string, info fs.FileInfo, size int64, want hashFunc) (bool, error) {
	if info.Size() != size {
		return false, nil
	}
	existing, err := hashFile(path)
	if err != nil {
		return false, err
	}
	wantHash, err := want()
	if err != nil {
		return false, err
	}
	return existing == wantHash, nil
}

// findExisting looks through the collision candidates for fileName in dir
// without writing anything. It returns the path of an identical file that
// was already backed up in a previous run, if any, and otherwise the index
// of the first free candidate name.
func findExisting(dir, fileName string, size int64, hash hashFunc) (duplicate string, free int, err error) {
	for n := 0; n <= maxCollisionAttempts; n++ {
		candidate := candidatePath(dir, fileName, n)
		info, err := os.Stat(candidate)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return "", n, nil
		case err != nil:
			return "", 0, err
		}
		same, err := sameContent(candidate, info, size, hash)
		if err != nil {
			return "", 0, err
		}
		if same {
			return candidate, n, nil
		}
	}
	return "", 0, fmt.Errorf("could not find a free destination name after %d attempts", maxCollisionAttempts)
}

// publish moves the fully written staging file to candidate without ever
// replacing an existing file, returning fs.ErrExist if the name is taken.
// Hard links make that atomic; on filesystems that don't support them
// (FAT/exFAT) it falls back to a stat-then-rename, which leaves a tiny
// window for another process to take the name.
func publish(staged, candidate string) error {
	err := linkFile(staged, candidate)
	if err == nil || errors.Is(err, fs.ErrExist) {
		return err
	}
	if _, statErr := os.Lstat(candidate); statErr == nil {
		return fs.ErrExist
	} else if !errors.Is(statErr, fs.ErrNotExist) {
		return statErr
	}
	return renameFile(staged, candidate)
}

// claim publishes staged under the first free collision name at or after
// index start. A name that was taken since findExisting looked is skipped
// (or recognized as an identical duplicate), so concurrent workers copying
// same-named files can never overwrite each other.
func claim(staged, dir, fileName string, start int, size int64, hash string) (placement, error) {
	known := func() (string, error) { return hash, nil }
	for n := start; n <= maxCollisionAttempts; n++ {
		candidate := candidatePath(dir, fileName, n)
		err := publish(staged, candidate)
		switch {
		case err == nil && n == 0:
			return placement{path: candidate, status: model.StatusSuccess}, nil
		case err == nil:
			return placement{
				path:   candidate,
				status: model.StatusRenamed,
				reason: fmt.Sprintf("name collision with an existing, different file at %s", filepath.Join(dir, fileName)),
			}, nil
		case !errors.Is(err, fs.ErrExist):
			return placement{}, err
		}

		info, err := os.Stat(candidate)
		if err != nil {
			return placement{}, err
		}
		same, err := sameContent(candidate, info, size, known)
		if err != nil {
			return placement{}, err
		}
		if same {
			return placement{
				path:   candidate,
				status: model.StatusAlreadyBackedUp,
				reason: fmt.Sprintf("identical file already backed up at %s", candidate),
			}, nil
		}
	}
	return placement{}, fmt.Errorf("could not find a free destination name after %d attempts", maxCollisionAttempts)
}
