# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- `-move` (and a GUI checkbox): delete each original once its content is
  confirmed safe at the destination, so a full disk can be organised in
  place. On one filesystem it is a hard link plus a delete (no extra space);
  across filesystems the copy is re-read and hash-checked first. Originals
  that changed after the scan, failed, or were skipped are never removed.
- A *Source Removed* column in the report.

### Fixed

- The output folder may no longer be inside the input folder (or the same
  folder): a run would have scanned its own output.

### Added

- Progress lines for runs without a terminal: when stderr isn't a TTY
  (systemd, `nohup`, a dropped ssh session) the CLI prints a timestamped
  line with percentage, speed and ETA every 30 seconds instead of nothing.
  Change the interval with `-progress-interval`.

### Fixed

- Files whose names are not valid on NTFS, FAT or exFAT (a `:`, `?`, `*`,
  `"`, `<`, `>` or `|` in the name, a trailing dot or space, or a Windows
  device name such as `CON`) failed to copy to such drives with "invalid
  argument". They are now saved under a portable name (`_` for forbidden
  characters, trailing dots and spaces dropped) and reported as
  `Success (Renamed)` with the new name in the reason.

### Changed

- The default exclude list now also skips cache and disposable folders:
  `.cache`, `.thumbnails`, `Code Cache`, `GPUCache`, `ShaderCache`,
  `GrShaderCache`, `CachedData`, `code_cache`, `.ruff_cache`,
  `.parcel-cache`, `.eslintcache`, trash folders (`.Trash`, `.Trash-*`,
  `$RECYCLE.BIN`, `System Volume Information`) and editor lock files
  (`.~lock.*#`, `~$*`). Runs on the same tree can therefore process fewer
  files than before; pass `-no-default-excludes` for the old behaviour.

### Added

- `-sync` flag (and a GUI checkbox) to fsync every copy before it is
  published, so finished files survive a power loss.

### Changed

- Copies are no longer fsynced one by one by default. On NTFS via FUSE that
  cost about 50 ms per file (a 5,574-file folder took 293 s instead of 6 s),
  which made large trees impractical. Use `-sync` to get the old behaviour,
  or `-verify` to re-read and compare every copy after the run.

## [0.3.0] - 2026-12-25

### Added

- `-verify` flag (and a GUI checkbox): re-reads every copied file and checks
  it against the SHA-256 of its source. A bad copy is deleted and reported
  as `Failed`.
- The report now continues on a new sheet (`Report 2`, ...) after 1,048,575
  rows, Excel's per-sheet limit.

### Changed

- CSV files are now sorted into `Documents/Text/` instead of
  `Documents/Excel/`: they are plain text, and `Excel/` now only holds real
  spreadsheet formats.
- Every report row is also appended to `<report>.xlsx.partial.csv` as it is
  produced, and that file is deleted once the workbook is saved. If a run
  crashes, the journal holds everything processed up to that point (an
  `.xlsx` can only be written in one go at the end).
- Files are written under a hidden `.sortinel-*.part` name, flushed to disk,
  size-checked, and only then published under their final name. A run killed
  mid-copy no longer leaves a truncated file at the real name (which the next
  run used to treat as a different file and duplicate as `name_1.ext`).
  Leftover `.part` files are removed at the start of the next run.
- A destination name is now claimed atomically (hard link, with a
  stat-then-rename fallback on FAT/exFAT), so workers copying same-named
  files from different folders can no longer overwrite each other.
- A file whose size changes while it is being copied is reported as `Failed`
  instead of being recorded as a success.
- Copies keep the source's modification time and permissions.
- The report is streamed to disk as files finish, so memory use no longer
  grows with the number of files, and an unusable report path is detected
  before copying starts rather than after.
- The library default for `Workers` is now the number of CPUs, matching the
  CLI (it was 4).

## [0.2.0] - 2026-10-20

### Added

- Live progress reporting with ETA: a fast metadata-only pre-scan sizes up
  the job, then the CLI renders a `\r`-updated progress bar (only when
  stderr is a terminal) and the GUI drives a determinate progress widget,
  both showing files/bytes done, throughput, and estimated time remaining.
- File/directory exclusion via `-exclude` (comma-separated glob patterns
  matched against base names) and `-no-default-excludes`. A directory
  match prunes the whole subtree without scanning it; a file match is
  recorded in the report as `Skipped - Excluded` along with which pattern
  matched. A built-in default list (`.git`, `node_modules`, `__pycache__`,
  `*.tmp`, `.DS_Store`, etc.) is applied unless disabled.

### Changed

- Reduced I/O for the common case (no filename collision at the
  destination): files are now hashed while they're copied, in a single
  read-and-write pass, instead of being read once to hash and read again
  to copy. Only files that collide with an existing destination name still
  need the second read, since that path must fully hash the source before
  it can tell a duplicate apart from an unrelated collision.
- The default-excludes list means a run can process fewer files than a
  prior version would have, for the same source tree. Pass
  `-no-default-excludes` to get the old include-everything behavior.

## [0.1.0] - 2026-10-20

### Added

- Initial implementation of Sortinel: a CLI (and Fyne-based GUI, built with
  `-tags gui`) that deep-scans a source directory, classifies every file by
  content (magic bytes, not extension), copies it into a type-organized
  output directory, and writes an `.xlsx` report of every file processed.
- Content-based classification into Images, Videos, Audio, Archives, Code,
  and Documents/{Word,PDF,Excel,PowerPoint,Text}, with an `Other` fallback.
- Symlinks are detected and skipped (never followed), and reported as such.
- Name-collision handling: conflicting destination names are auto-renamed,
  with the reason recorded in the report.
- Resumable runs: files already present at the destination with matching
  SHA-256 content are recognized as `Already Backed Up` and not re-copied.
- Parallel copying via a configurable worker pool, and a `-dry-run` mode
  that classifies and hashes without copying.
- GitHub Actions CI that runs `gofmt`, `go vet`, the full test suite with
  the race detector, and cross-compiles the CLI for linux/darwin/windows on
  every push and pull request.
- 100% unit test coverage across all internal packages, enforced as a CI
  gate that fails the build if coverage drops.
- MIT license.
- Release automation: pushing a `v*` tag builds CLI binaries for
  linux/darwin (amd64+arm64) and windows/amd64 via GoReleaser and publishes
  them as a GitHub Release with checksums and auto-generated notes.

[Unreleased]: https://github.com/gustavoaveiro/sortinel/compare/v0.3.0...HEAD
[0.3.0]: https://github.com/gustavoaveiro/sortinel/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/gustavoaveiro/sortinel/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/gustavoaveiro/sortinel/releases/tag/v0.1.0
