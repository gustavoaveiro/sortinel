package copier

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/gustavoaveiro/sortinel/internal/model"
	"github.com/gustavoaveiro/sortinel/internal/scanner"
)

// removeFile and lstatFile are package variables so tests can simulate
// failures that can't be provoked on demand against a real filesystem.
var (
	removeFile = os.Remove
	lstatFile  = os.Lstat
)

func appendNote(reason, note string) string {
	if reason == "" {
		return note
	}
	return reason + "; " + note
}

// sameFile reports whether now still looks like the file the scan saw: a
// regular file of the same size and modification time.
func sameFile(now, scanned fs.FileInfo) bool {
	return now.Mode().IsRegular() && now.Size() == scanned.Size() && now.ModTime().Equal(scanned.ModTime())
}

// finishMove deletes the original of a file whose content is confirmed to
// be safe at its destination, when the run is a move. It is the only place
// a source file is ever removed, and it keeps the original (saying why in
// the report) unless every one of these holds:
//   - the caller only reaches it once the destination is verified: hashed
//     identical to the source, hard-linked to it, or re-read after copying;
//   - the original still has the size and modification time the scan saw,
//     so a file edited during the run is never deleted;
//   - the removal itself succeeds.
func finishMove(rec model.Record, e scanner.Entry, opts Options) model.Record {
	if !opts.Move {
		return rec
	}

	now, err := lstatFile(e.Path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		// The original is already gone: moving it on the same
		// filesystem renamed it to its destination.
		rec.SourceRemoved = true
		rec.Reason = appendNote(rec.Reason, "source moved")
		return rec
	case err != nil:
		rec.Reason = appendNote(rec.Reason, fmt.Sprintf("source kept: %v", err))
		return rec
	case !sameFile(now, e.Info):
		rec.Reason = appendNote(rec.Reason, "source kept: it changed after the scan")
		return rec
	}

	if err := removeFile(e.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		rec.Reason = appendNote(rec.Reason, fmt.Sprintf("source kept: could not remove it: %v", err))
		return rec
	}
	rec.SourceRemoved = true
	rec.Reason = appendNote(rec.Reason, "source removed (moved)")
	return rec
}
