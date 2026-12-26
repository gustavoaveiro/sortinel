// Package copier classifies and copies files discovered by the scanner into
// per-category folders under an output directory, producing one model.Record
// per source file.
package copier

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/gustavoaveiro/sortinel/internal/classifier"
	"github.com/gustavoaveiro/sortinel/internal/model"
	"github.com/gustavoaveiro/sortinel/internal/progress"
	"github.com/gustavoaveiro/sortinel/internal/scanner"
)

// openSource opens path for reading. It's a package variable so tests can
// substitute a reader that fails partway through - simulating a real I/O
// error mid-read, which isn't practical to trigger deterministically
// against an actual filesystem.
var openSource = func(path string) (io.ReadCloser, error) {
	return os.Open(path)
}

// Options configures a copier Run.
type Options struct {
	OutDir  string
	Workers int
	// DryRun classifies and hashes every file but never writes to OutDir.
	DryRun bool
	// Sync fsyncs every copy before publishing it, so finished files
	// survive a power loss. Much slower on some filesystems.
	Sync bool
	// Move deletes each original once its content is confirmed safe at the
	// destination (see finishMove), so a tree can be organised in place
	// without room for a second copy. Copies are always re-read and
	// verified before their original is removed.
	Move bool
	// Verify re-reads every newly written file and checks it against the
	// hash of the source, catching write errors the filesystem didn't
	// report. It roughly doubles the I/O of a run.
	Verify bool
	// Progress, if non-nil, is notified once per entry as it finishes.
	Progress progress.Sink
}

// Run consumes entries until the channel is closed and returns one Record
// per entry. Order of the returned records is not guaranteed to match the
// scan order. Use Stream instead for very large trees, to avoid holding
// every record in memory.
func Run(entries <-chan scanner.Entry, opts Options) []model.Record {
	var records []model.Record
	Stream(entries, opts, func(r model.Record) { records = append(records, r) })
	return records
}

// Stream consumes entries until the channel is closed, processing them with
// a pool of opts.Workers goroutines and passing one Record per entry to
// emit. emit is always called from a single goroutine, so it needn't be
// safe for concurrent use.
func Stream(entries <-chan scanner.Entry, opts Options, emit func(model.Record)) {
	workers := opts.Workers
	if workers < 1 {
		workers = 1
	}

	results := make(chan model.Record)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for e := range entries {
				rec := process(e, opts)
				if opts.Progress != nil {
					opts.Progress.FileDone(rec.SizeBytes)
				}
				results <- rec
			}
		}()
	}
	go func() {
		wg.Wait()
		close(results)
	}()

	for r := range results {
		emit(r)
	}
}

func fail(rec model.Record, format string, args ...any) model.Record {
	rec.Status = model.StatusFailed
	rec.Reason = fmt.Sprintf(format, args...)
	return rec
}

func process(e scanner.Entry, opts Options) model.Record {
	rec := model.Record{
		SourcePath: e.Path,
		FileName:   filepath.Base(e.Path),
		Timestamp:  time.Now().UTC(),
	}

	switch e.Kind {
	case scanner.KindSkippedSymlink:
		rec.Status = model.StatusSkippedSymlink
		rec.Reason = "symbolic link - not followed"
		return rec
	case scanner.KindExcluded:
		rec.Status = model.StatusExcluded
		rec.Reason = fmt.Sprintf("matched exclude pattern %q", e.MatchedPattern)
		return rec
	case scanner.KindError:
		return fail(rec, "%v", e.Err)
	}

	rec.SizeBytes = e.Info.Size()

	src, err := openSource(e.Path)
	if err != nil {
		return fail(rec, "open source: %v", err)
	}
	defer src.Close()

	if opts.DryRun {
		if err := classifyAndHash(src, &rec); err != nil {
			return fail(rec, "%v", err)
		}
		rec.Status = model.StatusSuccess
		rec.Reason = "dry run - not copied"
		if opts.Move {
			rec.Reason = "dry run - not moved"
		}
		rec.DestPath = filepath.Join(opts.OutDir, string(rec.Category), portableName(rec.FileName))
		return rec
	}

	br, err := peekAndClassify(src, &rec)
	if err != nil {
		return fail(rec, "%v", err)
	}
	dir := filepath.Join(opts.OutDir, string(rec.Category))
	destName := portableName(rec.FileName)

	// The source is only hashed up front when a file of the same name
	// already exists at the destination - the only case where the content
	// hash is needed before copying, to tell a file backed up by an earlier
	// run apart from an unrelated name collision.
	var sourceHash string
	hash := func() (string, error) {
		if sourceHash != "" {
			return sourceHash, nil
		}
		again, err := openSource(e.Path)
		if err != nil {
			return "", err
		}
		defer again.Close()
		sourceHash, err = hashReader(again)
		return sourceHash, err
	}

	duplicate, free, err := findExisting(dir, destName, rec.SizeBytes, hash)
	if err != nil {
		return fail(rec, "resolve destination: %v", err)
	}
	if duplicate != "" {
		rec.SHA256 = sourceHash
		rec.DestPath = duplicate
		rec.Status = model.StatusAlreadyBackedUp
		rec.Reason = fmt.Sprintf("identical file already backed up at %s", duplicate)
		return finishMove(rec, e, opts)
	}

	copySource := io.Reader(br)
	if opts.Move {
		// Try to move the original in place first: on the same
		// filesystem that is a hard link plus a delete, with no data
		// copied and no extra space needed.
		h, err := hash()
		if err != nil {
			return fail(rec, "hash: %v", err)
		}
		src.Close() // an open file can't be deleted on Windows
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fail(rec, "create category dir: %v", err)
		}
		if place, err := claim(e.Path, dir, destName, free, rec.SizeBytes, h); err == nil {
			rec.SHA256 = h
			return finishMove(withPlacement(rec, place, destName), e, opts)
		}
		// Another filesystem, or no hard links: copy, verify, then delete.
		again, err := openSource(e.Path)
		if err != nil {
			return fail(rec, "open source: %v", err)
		}
		defer again.Close()
		copySource = again
	}

	staged, copiedHash, err := stage(copySource, dir, e.Info, opts.Sync)
	if err != nil {
		return fail(rec, "copy: %v", err)
	}
	defer os.Remove(staged)
	rec.SHA256 = copiedHash

	place, err := claim(staged, dir, destName, free, rec.SizeBytes, copiedHash)
	if err != nil {
		return fail(rec, "resolve destination: %v", err)
	}
	rec = withPlacement(rec, place, destName)

	if (opts.Verify || opts.Move) && place.status != model.StatusAlreadyBackedUp {
		if err := verify(place.path, copiedHash); err != nil {
			os.Remove(place.path)
			return fail(rec, "verify: %v", err)
		}
	}
	if c, ok := copySource.(io.Closer); ok && opts.Move {
		c.Close() // release the original before deleting it
	}
	return finishMove(rec, e, opts)
}

// withPlacement records where a file ended up, noting when its name had to
// be changed to be valid on Windows-style filesystems.
func withPlacement(rec model.Record, place placement, destName string) model.Record {
	rec.DestPath = place.path
	rec.Status = place.status
	rec.Reason = place.reason
	if destName != rec.FileName && place.status != model.StatusAlreadyBackedUp {
		rec.Status = model.StatusRenamed
		rec.Reason = appendNote(fmt.Sprintf("name is not valid on Windows/NTFS/FAT drives, saved as %q", destName), place.reason)
	}
	return rec
}

// verify is a package variable so tests can simulate a corrupted write,
// which can't be provoked on demand against a real filesystem.
var verify = verifyCopy

// verifyCopy re-reads the file at path and checks it hashes to want.
func verifyCopy(path, want string) error {
	got, err := hashFile(path)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("copy on disk does not match the source (SHA-256 %s, expected %s)", got, want)
	}
	return nil
}

// peekAndClassify reads enough of r to classify the file (without
// consuming those bytes from the returned reader) and fills in the
// record's DetectedType and Category.
func peekAndClassify(r io.Reader, rec *model.Record) (*bufio.Reader, error) {
	br := bufio.NewReaderSize(r, 4096)
	peeked, err := br.Peek(min(4096, int(rec.SizeBytes)))
	if err != nil && err != io.EOF {
		return nil, fmt.Errorf("read header: %w", err)
	}

	mimeType, category := classifier.ClassifyBytes(peeked, rec.FileName)
	rec.DetectedType = mimeType
	rec.Category = category
	return br, nil
}

// classifyAndHash reads r once, filling in the record's DetectedType,
// Category and SHA256 fields, without writing anything (used for -dry-run,
// where there's no destination to stream into).
func classifyAndHash(r io.Reader, rec *model.Record) error {
	br, err := peekAndClassify(r, rec)
	if err != nil {
		return err
	}

	hash, err := hashReader(br)
	if err != nil {
		return fmt.Errorf("hash: %w", err)
	}
	rec.SHA256 = hash
	return nil
}
