package report

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"

	"github.com/gustavoaveiro/sortinel/internal/model"
)

func sampleRecords() []model.Record {
	ts := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	return []model.Record{
		{
			SourcePath: "/in/a.pdf", DestPath: "/out/Documents/PDF/a.pdf", FileName: "a.pdf",
			DetectedType: "application/pdf", Category: model.CategoryPDF, Status: model.StatusSuccess,
			SizeBytes: 123, SHA256: "abc123", Timestamp: ts, SourceRemoved: true,
		},
		{
			SourcePath: "/in/b.bin", DestPath: "", FileName: "b.bin",
			Status: model.StatusFailed, Reason: "permission denied", Timestamp: ts,
		},
	}
}

func writeReport(t *testing.T, path string, records []model.Record) {
	t.Helper()
	w, err := Create(path)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	for _, r := range records {
		if err := w.Add(r); err != nil {
			t.Fatalf("Add: %v", err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func readRows(t *testing.T, path, sheet string) [][]string {
	t.Helper()
	f, err := excelize.OpenFile(path)
	if err != nil {
		t.Fatalf("OpenFile: %v", err)
	}
	defer f.Close()
	rows, err := f.GetRows(sheet)
	if err != nil {
		t.Fatalf("GetRows(%q): %v", sheet, err)
	}
	return rows
}

func TestWriter_ProducesReadableWorkbook(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.xlsx")

	writeReport(t, path, sampleRecords())

	rows := readRows(t, path, sheetName)
	if len(rows) != 3 { // 1 header + 2 data rows
		t.Fatalf("got %d rows, want 3: %+v", len(rows), rows)
	}
	if rows[0][0] != "Source Path" {
		t.Errorf("header[0] = %q, want %q", rows[0][0], "Source Path")
	}
	if rows[1][2] != "a.pdf" {
		t.Errorf("row 1 FileName = %q, want %q", rows[1][2], "a.pdf")
	}
	if rows[2][5] != string(model.StatusFailed) {
		t.Errorf("row 2 Status = %q, want %q", rows[2][5], model.StatusFailed)
	}
	if rows[1][9] != "2026-01-02 15:04:05" {
		t.Errorf("row 1 Timestamp = %q, want 2026-01-02 15:04:05", rows[1][9])
	}
	if rows[0][10] != "Source Removed" || rows[1][10] != "Yes" || rows[2][10] != "No" {
		t.Errorf("Source Removed column = %q / %q / %q, want header, Yes, No", rows[0][10], rows[1][10], rows[2][10])
	}
}

func TestWriter_HighlightsOnlyFailedRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.xlsx")
	writeReport(t, path, sampleRecords())

	f, err := excelize.OpenFile(path)
	if err != nil {
		t.Fatalf("OpenFile: %v", err)
	}
	defer f.Close()

	okStyle, _ := f.GetCellStyle(sheetName, "A2")
	failedStyle, _ := f.GetCellStyle(sheetName, "A3")
	if okStyle == failedStyle {
		t.Errorf("failed row has the same style (%d) as a successful one", failedStyle)
	}
}

func TestWriter_EmptyReportHasHeaderOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.xlsx")

	writeReport(t, path, nil)

	if rows := readRows(t, path, sheetName); len(rows) != 1 {
		t.Errorf("got %d rows, want 1 (header only)", len(rows))
	}
}

func TestWriter_ContinuesOnNewSheetWhenFull(t *testing.T) {
	original := maxRowsPerSheet
	maxRowsPerSheet = 2
	defer func() { maxRowsPerSheet = original }()

	records := make([]model.Record, 5)
	for i := range records {
		records[i] = model.Record{FileName: fmt.Sprintf("f%d", i), Status: model.StatusSuccess}
	}
	path := filepath.Join(t.TempDir(), "big.xlsx")

	writeReport(t, path, records)

	for sheet, wantFiles := range map[string][]string{
		"Report":   {"f0", "f1"},
		"Report 2": {"f2", "f3"},
		"Report 3": {"f4"},
	} {
		rows := readRows(t, path, sheet)
		if len(rows) != len(wantFiles)+1 {
			t.Fatalf("sheet %q has %d rows, want %d", sheet, len(rows), len(wantFiles)+1)
		}
		if rows[0][0] != "Source Path" {
			t.Errorf("sheet %q is missing its header row", sheet)
		}
		for i, name := range wantFiles {
			if got := rows[i+1][2]; got != name {
				t.Errorf("sheet %q row %d file = %q, want %q", sheet, i+1, got, name)
			}
		}
	}
}

func TestCreate_NothingWrittenUntilClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.xlsx")
	if _, err := Create(path); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := excelize.OpenFile(path); err == nil {
		t.Error("report file exists before Close was called")
	}
}

func TestCreate_FailsFastWhenPathIsADirectory(t *testing.T) {
	if _, err := Create(t.TempDir()); err == nil {
		t.Fatal("expected an error for a directory path, got nil")
	}
}

func TestCreate_FailsFastWhenDirectoryDoesNotExist(t *testing.T) {
	if _, err := Create(filepath.Join(t.TempDir(), "missing", "report.xlsx")); err == nil {
		t.Fatal("expected an error for a missing directory, got nil")
	}
}

func TestCreate_LeavesExistingReportUntouchedUntilClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.xlsx")
	writeReport(t, path, sampleRecords())

	if _, err := Create(path); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if rows := readRows(t, path, sheetName); len(rows) != 3 {
		t.Errorf("existing report has %d rows after Create, want its original 3", len(rows))
	}
}

type fakeStream struct{ file *fakeExcelFile }

func (s fakeStream) SetRow(cell string, values []interface{}, opts ...excelize.RowOpts) error {
	if s.file.failOn == "SetRow" || (s.file.failOn == "SetRowData" && cell != "A1") {
		return fmt.Errorf("simulated SetRow failure")
	}
	return nil
}

func (s fakeStream) Flush() error {
	if s.file.failOn == "Flush" {
		return fmt.Errorf("simulated Flush failure")
	}
	return nil
}

// fakeExcelFile implements excelFile and fails exactly the one call named
// by failOn, succeeding at everything else. It exercises the
// error-propagation branches, which can't be triggered through the real
// *excelize.File with the fixed, always-valid arguments the Writer passes.
type fakeExcelFile struct {
	failOn string
	closed bool
}

func (f *fakeExcelFile) fail(method string) error {
	if f.failOn == method {
		return fmt.Errorf("simulated %s failure", method)
	}
	return nil
}

func (f *fakeExcelFile) SetSheetName(source, target string) error { return f.fail("SetSheetName") }
func (f *fakeExcelFile) NewSheet(name string) (int, error)        { return 2, f.fail("NewSheet") }
func (f *fakeExcelFile) NewStyle(style *excelize.Style) (int, error) {
	return 1, f.fail("NewStyle")
}
func (f *fakeExcelFile) NewStreamWriter(sheet string) (streamWriter, error) {
	if err := f.fail("NewStreamWriter"); err != nil {
		return nil, err
	}
	return fakeStream{file: f}, nil
}
func (f *fakeExcelFile) AutoFilter(sheet, rangeRef string, opts []excelize.AutoFilterOptions) error {
	return f.fail("AutoFilter")
}
func (f *fakeExcelFile) SaveAs(name string, opts ...excelize.Options) error { return f.fail("SaveAs") }
func (f *fakeExcelFile) Close() error                                       { f.closed = true; return nil }

func TestNewWriter_PropagatesEachUnderlyingError(t *testing.T) {
	for _, method := range []string{"NewStyle", "SetSheetName", "NewStreamWriter", "SetRow"} {
		t.Run(method, func(t *testing.T) {
			f := &fakeExcelFile{failOn: method}
			if _, err := newWriter(f, "ignored.xlsx", &memJournal{}); err == nil {
				t.Fatalf("expected an error when %s fails, got nil", method)
			}
			if !f.closed {
				t.Error("workbook was not closed after the failure")
			}
		})
	}
}

func TestWriter_AddPropagatesRowError(t *testing.T) {
	w, err := newWriter(&fakeExcelFile{failOn: "SetRowData"}, "ignored.xlsx", &memJournal{})
	if err != nil {
		t.Fatalf("newWriter: %v", err)
	}
	if err := w.Add(model.Record{}); err == nil {
		t.Fatal("expected an error when SetRow fails, got nil")
	}
}

func TestWriter_AddPropagatesSheetRolloverErrors(t *testing.T) {
	original := maxRowsPerSheet
	maxRowsPerSheet = 1
	defer func() { maxRowsPerSheet = original }()

	// The first row fits; the second forces finishing the sheet and
	// starting the next one.
	for _, method := range []string{"Flush", "AutoFilter", "NewSheet"} {
		t.Run(method, func(t *testing.T) {
			f := &fakeExcelFile{}
			w, err := newWriter(f, "ignored.xlsx", &memJournal{})
			if err != nil {
				t.Fatalf("newWriter: %v", err)
			}
			if err := w.Add(model.Record{}); err != nil {
				t.Fatalf("Add: %v", err)
			}
			f.failOn = method
			if err := w.Add(model.Record{}); err == nil {
				t.Fatalf("expected an error when %s fails, got nil", method)
			}
		})
	}
}

func TestWriter_CloseFinishesSheetAndSaves(t *testing.T) {
	for _, method := range []string{"Flush", "AutoFilter", "SaveAs"} {
		t.Run(method, func(t *testing.T) {
			f := &fakeExcelFile{}
			w, err := newWriter(f, "ignored.xlsx", &memJournal{})
			if err != nil {
				t.Fatalf("newWriter: %v", err)
			}
			f.failOn = method
			if err := w.Close(); err == nil {
				t.Fatalf("expected an error when %s fails, got nil", method)
			}
			if !f.closed {
				t.Error("workbook was not closed after the failure")
			}
		})
	}
}

// memJournal is an in-memory journal that can be told to fail writes.
type memJournal struct {
	bytes.Buffer
	failWrites bool
	closed     bool
}

func (j *memJournal) Write(p []byte) (int, error) {
	if j.failWrites {
		return 0, errors.New("simulated journal failure")
	}
	return j.Buffer.Write(p)
}

func (j *memJournal) Close() error { j.closed = true; return nil }

func TestNewWriter_JournalHeaderFailureAborts(t *testing.T) {
	f := &fakeExcelFile{}
	j := &memJournal{failWrites: true}

	if _, err := newWriter(f, "ignored.xlsx", j); err == nil {
		t.Fatal("expected an error, got nil")
	}
	if !f.closed || !j.closed {
		t.Errorf("workbook closed = %v, journal closed = %v; want both closed", f.closed, j.closed)
	}
}

func TestWriter_AddFailsWhenJournalCannotBeWritten(t *testing.T) {
	j := &memJournal{}
	w, err := newWriter(&fakeExcelFile{}, "ignored.xlsx", j)
	if err != nil {
		t.Fatalf("newWriter: %v", err)
	}
	j.failWrites = true

	if err := w.Add(sampleRecords()[0]); err == nil {
		t.Fatal("expected an error, got nil")
	}
}

func TestWriter_JournalHoldsEveryRowBeforeClose(t *testing.T) {
	j := &memJournal{}
	w, err := newWriter(&fakeExcelFile{}, "ignored.xlsx", j)
	if err != nil {
		t.Fatalf("newWriter: %v", err)
	}
	for _, r := range sampleRecords() {
		if err := w.Add(r); err != nil {
			t.Fatalf("Add: %v", err)
		}
	}

	rows, err := csv.NewReader(bytes.NewReader(j.Bytes())).ReadAll()
	if err != nil {
		t.Fatalf("journal is not valid CSV: %v", err)
	}
	if len(rows) != 3 || rows[0][0] != "Source Path" || rows[1][2] != "a.pdf" || rows[1][7] != "123" ||
		rows[2][6] != "permission denied" {
		t.Errorf("unexpected journal contents: %v", rows)
	}
}

func TestCreate_JournalExistsDuringRunAndIsRemovedAfterSave(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.xlsx")
	w, err := Create(path)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := w.Add(sampleRecords()[0]); err != nil {
		t.Fatalf("Add: %v", err)
	}

	journal, err := os.ReadFile(path + journalSuffix)
	if err != nil || !strings.Contains(string(journal), "a.pdf") {
		t.Fatalf("journal missing the row while the run is in progress (err: %v, content: %q)", err, journal)
	}

	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := os.Stat(path + journalSuffix); !os.IsNotExist(err) {
		t.Errorf("journal still exists after a successful save (err: %v)", err)
	}
}

func TestWriter_JournalKeptWhenSaveFails(t *testing.T) {
	// A directory sits where the workbook should go, so SaveAs fails and
	// the journal is the only record left.
	dir := t.TempDir()
	path := filepath.Join(dir, "report.xlsx")
	w, err := Create(path)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := w.Add(sampleRecords()[0]); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}

	if err := w.Close(); err == nil {
		t.Fatal("expected SaveAs to fail, got nil")
	}
	if _, err := os.Stat(path + journalSuffix); err != nil {
		t.Errorf("journal was removed although the workbook was not saved: %v", err)
	}
}

func TestMustCol(t *testing.T) {
	if got := mustCol(1); got != "A" {
		t.Errorf("mustCol(1) = %q, want %q", got, "A")
	}
	if got := mustCol(27); got != "AA" {
		t.Errorf("mustCol(27) = %q, want %q", got, "AA")
	}
}
