// Package app wires the scanner, copier and report packages into the single
// Run entry point shared by the CLI and the GUI.
package app

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/gustavoaveiro/sortinel/internal/copier"
	"github.com/gustavoaveiro/sortinel/internal/model"
	"github.com/gustavoaveiro/sortinel/internal/progress"
	"github.com/gustavoaveiro/sortinel/internal/report"
	"github.com/gustavoaveiro/sortinel/internal/scanner"
)

// reportWriter is the part of report.Writer that Run uses. It exists so
// tests can inject failures that a real workbook never produces with the
// fixed, valid arguments Run passes it.
type reportWriter interface {
	Add(model.Record) error
	Close() error
}

var createReport = func(path string) (reportWriter, error) {
	w, err := report.Create(path)
	if err != nil {
		return nil, err
	}
	return w, nil
}

// Config describes one backup run.
type Config struct {
	InDir  string
	OutDir string
	// Workers is the number of concurrent copy workers. Defaults to the
	// number of CPUs if < 1.
	Workers int
	// DryRun classifies and hashes files without copying them.
	DryRun bool
	// Verify re-reads every copied file and checks it against its source.
	Verify bool
	// Move deletes each original once its content is confirmed safe at the
	// destination, instead of leaving a second copy behind.
	Move bool
	// Sync fsyncs every copy before publishing it (slow on some disks).
	Sync bool
	// ReportPath is where the .xlsx report is written. If empty, a
	// timestamped file is created inside OutDir.
	ReportPath string
	// Progress, if non-nil, receives a SetTotal call after a metadata-only
	// pre-scan of InDir, then a FileDone call per entry as work proceeds.
	Progress progress.Sink
	// Excludes are additional glob patterns (matched against a file or
	// directory's base name) to skip, on top of scanner.DefaultExcludes
	// unless NoDefaultExcludes is set.
	Excludes []string
	// NoDefaultExcludes disables scanner.DefaultExcludes, using only
	// Excludes.
	NoDefaultExcludes bool
}

// ParseExcludePatterns splits a comma-separated list of glob patterns
// (as taken from a CLI flag or GUI text field) into a slice, trimming
// whitespace and dropping empty entries.
func ParseExcludePatterns(s string) []string {
	var patterns []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			patterns = append(patterns, p)
		}
	}
	return patterns
}

// absPath is filepath.Abs, a package variable so tests can simulate its
// failure (it only fails when the working directory can't be determined).
var absPath = filepath.Abs

// within reports whether path is dir itself or lies inside it. If a path
// can't be made absolute it is compared as given.
func within(path, dir string) bool {
	abs := func(p string) string {
		if a, err := absPath(p); err == nil {
			return a
		}
		return filepath.Clean(p)
	}
	rel, err := filepath.Rel(abs(dir), abs(path))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// Summary is returned after a run completes.
type Summary struct {
	ReportPath string
	Total      int
	Counts     map[model.Status]int
}

// Run scans cfg.InDir, copies/classifies every file into cfg.OutDir and
// writes the .xlsx report, returning a Summary of what happened.
func Run(cfg Config) (Summary, error) {
	if cfg.InDir == "" || cfg.OutDir == "" {
		return Summary{}, fmt.Errorf("both input and output directories are required")
	}
	info, err := os.Stat(cfg.InDir)
	if err != nil {
		return Summary{}, fmt.Errorf("input directory: %w", err)
	}
	if !info.IsDir() {
		return Summary{}, fmt.Errorf("input path %q is not a directory", cfg.InDir)
	}

	if within(cfg.OutDir, cfg.InDir) {
		return Summary{}, fmt.Errorf("output directory %q must not be inside the input directory %q", cfg.OutDir, cfg.InDir)
	}

	if err := os.MkdirAll(cfg.OutDir, 0o755); err != nil {
		return Summary{}, fmt.Errorf("create output directory: %w", err)
	}

	workers := cfg.Workers
	if workers < 1 {
		workers = runtime.NumCPU()
	}

	excludes := cfg.Excludes
	if !cfg.NoDefaultExcludes {
		excludes = append(append([]string{}, scanner.DefaultExcludes...), excludes...)
	}
	if err := scanner.ValidatePatterns(excludes); err != nil {
		return Summary{}, err
	}

	if cfg.Progress != nil {
		files, bytes := scanner.Count(cfg.InDir, excludes)
		cfg.Progress.SetTotal(files, bytes)
	}

	reportPath := cfg.ReportPath
	if reportPath == "" {
		reportPath = filepath.Join(cfg.OutDir, fmt.Sprintf("backup_report_%s.xlsx", time.Now().Format("20060102_150405")))
	}
	// Created before any copying starts, so a bad report path fails fast
	// instead of after hours of work.
	rep, err := createReport(reportPath)
	if err != nil {
		return Summary{}, fmt.Errorf("create report: %w", err)
	}

	if !cfg.DryRun {
		copier.RemoveStaleStaging(cfg.OutDir)
	}

	summary := Summary{ReportPath: reportPath, Counts: map[model.Status]int{}}
	var reportErr error
	entries := scanner.Walk(cfg.InDir, excludes)
	copier.Stream(entries, copier.Options{
		OutDir:   cfg.OutDir,
		Workers:  workers,
		DryRun:   cfg.DryRun,
		Verify:   cfg.Verify,
		Move:     cfg.Move,
		Sync:     cfg.Sync,
		Progress: cfg.Progress,
	}, func(r model.Record) {
		summary.Total++
		summary.Counts[r.Status]++
		if reportErr == nil {
			reportErr = rep.Add(r)
		}
	})

	if err := rep.Close(); err != nil && reportErr == nil {
		reportErr = err
	}
	if reportErr != nil {
		return Summary{}, fmt.Errorf("write report: %w", reportErr)
	}
	return summary, nil
}
