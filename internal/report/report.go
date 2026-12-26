// Package report writes model.Records as a .xlsx spreadsheet that opens in
// Excel, Google Sheets and LibreOffice. Rows are streamed to the workbook as
// they arrive, so memory use stays flat however many files a run covers.
package report

import (
	"encoding/csv"
	"fmt"
	"io"
	"os"

	"github.com/xuri/excelize/v2"

	"github.com/gustavoaveiro/sortinel/internal/model"
)

const sheetName = "Report"

// maxRowsPerSheet is how many data rows go on one sheet before the report
// continues on a new one. A worksheet holds at most 1,048,576 rows in total,
// and the header takes one. It's a var so tests can shrink it.
var maxRowsPerSheet = 1_048_575

var columns = []string{
	"Source Path", "Destination Path", "File Name", "Detected Type",
	"Category", "Status", "Reason", "Size (bytes)", "SHA-256", "Timestamp", "Source Removed",
}

// streamWriter is the subset of *excelize.StreamWriter used to append rows.
type streamWriter interface {
	SetRow(cell string, values []interface{}, opts ...excelize.RowOpts) error
	Flush() error
}

// excelFile is the subset of *excelize.File used to build the report. It
// exists so tests can inject a fake that fails on demand: every call is
// made with fixed, valid arguments (a computed sheet name, cell coordinates
// derived from bounded counters, a fixed style), so none of them can
// actually fail in production - the real library only returns an error here
// in response to programmer mistakes, which this interface lets tests
// simulate directly instead of leaving the check untested.
type excelFile interface {
	SetSheetName(source, target string) error
	NewSheet(name string) (int, error)
	NewStyle(style *excelize.Style) (int, error)
	NewStreamWriter(sheet string) (streamWriter, error)
	AutoFilter(sheet, rangeRef string, opts []excelize.AutoFilterOptions) error
	SaveAs(name string, opts ...excelize.Options) error
	Close() error
}

// realFile adapts *excelize.File to excelFile; its NewStreamWriter returns
// the concrete *excelize.StreamWriter, which the interface can't express.
type realFile struct{ *excelize.File }

func (f realFile) NewStreamWriter(sheet string) (streamWriter, error) {
	return f.File.NewStreamWriter(sheet)
}

// journalSuffix names the crash-recovery copy of a report: every row is
// also appended to <report path>.partial.csv as it arrives, and the file is
// deleted once the workbook has been saved. If a run dies before that, the
// journal holds everything processed up to that point (an .xlsx is a zip
// and can only be written in one go at the end).
const journalSuffix = ".partial.csv"

// Writer builds one report workbook, a row at a time.
type Writer struct {
	f           excelFile
	path        string
	journal     io.WriteCloser
	journalCSV  *csv.Writer
	failedStyle int
	sheet       string
	sheets      int
	rows        int // data rows written to the current sheet
	stream      streamWriter
}

// Create starts a report that Close will save at path. It also opens the
// crash-recovery journal next to it, which doubles as a check that the
// report can be saved there, so a bad path fails before a long run rather
// than after it. The workbook itself is written at Close.
func Create(path string) (*Writer, error) {
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		return nil, fmt.Errorf("%s is a directory", path)
	}
	journal, err := os.Create(path + journalSuffix)
	if err != nil {
		return nil, fmt.Errorf("cannot write the report: %w", err)
	}
	return newWriter(realFile{excelize.NewFile()}, path, journal)
}

func newWriter(f excelFile, path string, journal io.WriteCloser) (*Writer, error) {
	w := &Writer{f: f, path: path, journal: journal, journalCSV: csv.NewWriter(journal)}

	if err := w.journalRow(columns); err != nil {
		return nil, w.abort(err)
	}

	failedStyle, err := f.NewStyle(&excelize.Style{
		Fill: excelize.Fill{Type: "pattern", Color: []string{"#F8CBAD"}, Pattern: 1},
	})
	if err != nil {
		return nil, w.abort(err)
	}
	w.failedStyle = failedStyle

	if err := f.SetSheetName("Sheet1", sheetName); err != nil {
		return nil, w.abort(err)
	}
	if err := w.startSheet(sheetName); err != nil {
		return nil, w.abort(err)
	}
	return w, nil
}

// journalRow appends one row to the journal and flushes it, so a crash
// loses at most the row in flight.
func (w *Writer) journalRow(fields []string) error {
	_ = w.journalCSV.Write(fields) // buffered; failures surface at Flush
	w.journalCSV.Flush()
	return w.journalCSV.Error()
}

// abort releases everything after a failure during setup. The journal is
// left on disk: it may already hold rows worth keeping.
func (w *Writer) abort(err error) error {
	w.journal.Close()
	w.f.Close()
	return err
}

// Add appends one row, highlighting failures in red.
func (w *Writer) Add(rec model.Record) error {
	if w.rows >= maxRowsPerSheet {
		if err := w.finishSheet(); err != nil {
			return err
		}
		if err := w.startSheet(fmt.Sprintf("%s %d", sheetName, w.sheets+1)); err != nil {
			return err
		}
	}

	if err := w.journalRow(rowFields(rec)); err != nil {
		return err
	}

	var style int
	if rec.Status == model.StatusFailed {
		style = w.failedStyle
	}
	cells := make([]interface{}, len(columns))
	for i, v := range rowValues(rec) {
		cells[i] = excelize.Cell{StyleID: style, Value: v}
	}

	cell, _ := excelize.CoordinatesToCellName(1, w.rows+2) // row 1 is the header
	if err := w.stream.SetRow(cell, cells); err != nil {
		return err
	}
	w.rows++
	return nil
}

// rowValues lists a record's cells in column order.
func rowValues(rec model.Record) []interface{} {
	return []interface{}{
		rec.SourcePath, rec.DestPath, rec.FileName, rec.DetectedType,
		string(rec.Category), string(rec.Status), rec.Reason, rec.SizeBytes,
		rec.SHA256, rec.Timestamp.Format("2006-01-02 15:04:05"), yesNo(rec.SourceRemoved),
	}
}

func yesNo(b bool) string {
	if b {
		return "Yes"
	}
	return "No"
}

func rowFields(rec model.Record) []string {
	values := rowValues(rec)
	fields := make([]string, len(values))
	for i, v := range values {
		fields[i] = fmt.Sprint(v)
	}
	return fields
}

// Close finishes the last sheet and saves the workbook. The journal is
// deleted only once the workbook is safely on disk; if saving fails it is
// kept, since it is then the only copy of the report.
func (w *Writer) Close() error {
	defer w.f.Close()
	w.journal.Close() // before removing it below: Windows can't delete open files
	if err := w.finishSheet(); err != nil {
		return err
	}
	if err := w.f.SaveAs(w.path); err != nil {
		return err
	}
	os.Remove(w.path + journalSuffix)
	return nil
}

func (w *Writer) startSheet(name string) error {
	if w.sheets > 0 {
		if _, err := w.f.NewSheet(name); err != nil {
			return err
		}
	}
	stream, err := w.f.NewStreamWriter(name)
	if err != nil {
		return err
	}
	header := make([]interface{}, len(columns))
	for i, col := range columns {
		header[i] = col
	}
	if err := stream.SetRow("A1", header); err != nil {
		return err
	}
	w.sheet, w.stream, w.rows = name, stream, 0
	w.sheets++
	return nil
}

func (w *Writer) finishSheet() error {
	if err := w.stream.Flush(); err != nil {
		return err
	}
	return w.f.AutoFilter(w.sheet, fmt.Sprintf("A1:%s1", mustCol(len(columns))), nil)
}

func mustCol(n int) string {
	col, _ := excelize.ColumnNumberToName(n)
	return col
}
