package copier

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// stagingPrefix and stagingSuffix mark half-written files. Copies are
// written under such a name and only published under their final name once
// complete, so an interrupted run can never leave a truncated file where a
// real one is expected.
const (
	stagingPrefix = ".sortinel-"
	stagingSuffix = ".part"
)

// stagingFile is the part of *os.File that stage needs. It exists so tests
// can simulate a disk that accepts writes but fails to flush or close them,
// which a real temporary file never does on demand.
type stagingFile interface {
	io.Writer
	Sync() error
	Close() error
	Name() string
}

var createStaging = func(dir string) (stagingFile, error) {
	return os.CreateTemp(dir, stagingPrefix+"*"+stagingSuffix)
}

// stage streams r into a new staging file in dir, hashing it in the same
// pass, and returns its path and SHA-256. It fails unless exactly size
// bytes were copied (the source changed while being read). With flush set
// it also fsyncs the data before returning, which survives power loss but
// can make a run orders of magnitude slower on some filesystems (about 50ms
// per file on NTFS via FUSE). Permissions and modification time are
// carried over on a best-effort basis: they're metadata, not content, and
// some filesystems can't store them.
func stage(r io.Reader, dir string, info fs.FileInfo, flush bool) (path, hash string, err error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", "", fmt.Errorf("create category dir: %w", err)
	}

	out, err := createStaging(dir)
	if err != nil {
		return "", "", fmt.Errorf("create destination: %w", err)
	}
	defer func() {
		if err != nil {
			out.Close()
			os.Remove(out.Name())
		}
	}()

	h := sha256.New()
	written, err := io.Copy(io.MultiWriter(out, h), r)
	if err != nil {
		return "", "", fmt.Errorf("write destination: %w", err)
	}
	if written != info.Size() {
		return "", "", fmt.Errorf("source changed while copying: expected %d bytes, copied %d", info.Size(), written)
	}
	if flush {
		if err := out.Sync(); err != nil {
			return "", "", fmt.Errorf("flush destination: %w", err)
		}
	}
	if err := out.Close(); err != nil {
		return "", "", fmt.Errorf("close destination: %w", err)
	}

	_ = os.Chmod(out.Name(), info.Mode().Perm()|0o600)
	_ = os.Chtimes(out.Name(), time.Now(), info.ModTime())
	return out.Name(), hex.EncodeToString(h.Sum(nil)), nil
}

// RemoveStaleStaging deletes half-written staging files that an earlier,
// interrupted run left under outDir.
func RemoveStaleStaging(outDir string) {
	_ = filepath.WalkDir(outDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // unreadable entries are skipped, not fatal
		}
		name := d.Name()
		if !d.IsDir() && strings.HasPrefix(name, stagingPrefix) && strings.HasSuffix(name, stagingSuffix) {
			os.Remove(path)
		}
		return nil
	})
}
