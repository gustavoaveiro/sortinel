# Sortinel

[![test](https://github.com/gustavoaveiro/sortinel/actions/workflows/test.yml/badge.svg)](https://github.com/gustavoaveiro/sortinel/actions/workflows/test.yml)
[![release](https://img.shields.io/github/v/release/gustavoaveiro/sortinel)](https://github.com/gustavoaveiro/sortinel/releases)
[![Go Reference](https://pkg.go.dev/badge/github.com/gustavoaveiro/sortinel.svg)](https://pkg.go.dev/github.com/gustavoaveiro/sortinel)
[![license](https://img.shields.io/github/license/gustavoaveiro/sortinel)](LICENSE)

**Sortinel** deep-scans a directory tree, identifies every file by its actual
content (not its extension), and copies it into a tidy, type-organized
backup — producing a spreadsheet report of exactly what happened to every
single file along the way.

Point it at a messy folder (an old hard drive, a Downloads directory, a
decade of "Backup (2) (final) (copy)" folders) and get back:

```
backup_out/
├── Images/
├── Videos/
├── Audio/
├── Archives/
├── Code/
├── Documents/
│   ├── Word/
│   ├── PDF/
│   ├── Excel/
│   ├── PowerPoint/
│   └── Text/
├── Other/
└── backup_report_20260101_120000.xlsx
```

## Features

- **Deep recursive scan** of the entire source tree, arbitrarily nested.
- **Content-based classification** — files are identified by magic
  bytes/MIME sniffing, so a `.jpg` that's secretly a PNG still ends up in
  `Images/`, and a mislabeled `report.doc` that's actually a PDF ends up in
  `Documents/PDF/`.
- **Names that work on any drive.** External drives are usually NTFS, FAT
  or exFAT, which reject names Linux and Android allow. Characters such as
  `: ? * " < > |` become `_`, trailing dots and spaces are dropped (WhatsApp
  voice notes are named like `AUD-2026-WA0001.`) and device names such as
  `CON` get a leading `_`. Such files are reported as `Success (Renamed)`
  with the new name in the reason.
- **Never overwrites, never loses a file.** Name collisions are
  auto-renamed (`photo.jpg` → `photo_1.jpg`), and the report records *why*.
- **Crash-safe copies.** Each file is written under a temporary name,
  size-checked, and only then renamed into place, so an interrupted run
  never leaves a half-written file under a real name. `-verify` re-reads
  every copy and compares its SHA-256; `-sync` also fsyncs each file so it
  survives power loss (slow on some drives, e.g. NTFS via FUSE).
- **Resumable.** If a run is interrupted, re-running it recognizes files
  that were already copied (by SHA-256 content hash, not just name) and
  skips them instead of duplicating work.
- **Symlinks are never followed** — they're reported as skipped, so you
  can't accidentally loop forever or copy things from outside the source
  tree.
- **Excludes noise by default.** `.git`, `node_modules`, `__pycache__` and
  similar build/VCS directories, and cache and thumbnail folders (`.cache`,
  `.thumbnails`, ...) are pruned entirely (never scanned), and junk files
  (`*.tmp`, `.DS_Store`, `Thumbs.db`, ...) are skipped - both
  configurable, see [Excluding files](#excluding-files).
- **Parallel copying** with a configurable worker pool.
- **Progress you can follow anywhere.** In a terminal, a live bar; when
  output isn't a terminal (a systemd service, `nohup`, a dropped ssh
  session) a plain line with percentage, speed and ETA is printed to stderr
  every 30 seconds (`-progress-interval`).
- **Live progress with ETA.** A metadata-only pre-scan sizes up the whole
  job first, then a progress bar (CLI) or progress widget (GUI) tracks
  bytes/files done and an estimated time to completion based on observed
  throughput.
- **One spreadsheet report per run** (`.xlsx`, opens natively in Excel,
  Google Sheets and LibreOffice) with one row per source file: where it
  came from, where it went, its detected type, its status, and — for
  anything that wasn't a plain success — why.
- **CLI and GUI in the same binary.** Script it, or point-and-click it.
- Single static binary, no runtime dependencies, builds for Windows, macOS
  and Linux.

## Installation

Download a prebuilt binary for Linux, macOS or Windows from the
[Releases page](https://github.com/gustavoaveiro/sortinel/releases) —
each release has a `.tar.gz`/`.zip` per OS/arch plus a `checksums.txt`.

Or, with Go installed:

```sh
go install github.com/gustavoaveiro/sortinel/cmd/sortinel@latest
```

Or build from source:

```sh
git clone https://github.com/gustavoaveiro/sortinel.git
cd sortinel
go build -o sortinel ./cmd/sortinel
```

This builds the **CLI only**. See [Building the GUI](#building-the-gui)
below for the desktop interface.

## Usage

```sh
sortinel -in /path/to/messy/folder -out /path/to/organized/backup
```

```
Usage of sortinel:
  -dry-run
        scan and classify files without copying them
  -exclude string
        comma-separated glob patterns (matched against file/directory names) to skip, e.g. "*.tmp,.git"
  -gui
        launch the graphical interface instead of running from flags
  -in string
        source directory to scan (required unless -gui)
  -no-default-excludes
        disable the built-in excludes (.git, node_modules, __pycache__, *.tmp, etc.)
  -out string
        destination directory for the organized backup (required unless -gui)
  -progress-interval duration
        how often to print a progress line when stderr is not a terminal (default 30s)
  -report string
        path for the .xlsx report (default: <out>/backup_report_<timestamp>.xlsx)
  -version
        print the version and exit
  -sync
        fsync every copy before publishing it, so it survives power loss (can be much slower, e.g. on NTFS/FUSE disks)
  -move
        DELETE each original once its copy is verified, instead of keeping both (try -dry-run first)
  -verify
        re-read every copied file and check it against its source (slower)
  -workers int
        number of concurrent copy workers (default: number of CPUs)
```

### Examples

Back up and organize a folder, using 8 parallel workers:

```sh
sortinel -in ~/old-hard-drive -out ~/sorted-backup -workers 8
```

Preview what *would* happen — classify and hash every file, write the
report, but copy nothing:

```sh
sortinel -in ~/old-hard-drive -out ~/sorted-backup -dry-run
```

Re-run after an interruption — already-backed-up files (same content,
verified by checksum) are skipped automatically:

```sh
sortinel -in ~/old-hard-drive -out ~/sorted-backup
```

## Moving instead of copying

By default sortinel copies, so you need room for a second copy. With
`-move` it **deletes each original once its content is confirmed safe at the
destination**, so a full disk can be organised in place:

```sh
sortinel -in ~/Downloads -out ~/Downloads-sorted -dry-run -move   # look first
sortinel -in ~/Downloads -out ~/Downloads-sorted -move
```

On the same filesystem a move is a hard link plus a delete: no data is
copied and no extra space is used. On another filesystem the file is copied,
re-read and compared by SHA-256, and only then deleted.

An original is deleted only if **all** of these hold, and kept (with the
reason in the report) otherwise:

- the destination is confirmed identical: hard-linked to it, or hashed equal
  to it, or an identical file was already there from an earlier run;
- the original still has the size and modification time the scan saw, so a
  file edited during the run is never deleted;
- the removal itself succeeds.

Symlinks, excluded files, unreadable files and anything that failed are
never touched, and `-dry-run` never deletes. The report's *Source Removed*
column says, per file, whether the original was deleted. Folders that end up
empty are left in place.

The output folder must not be inside the input folder (this is checked for
every mode, not just `-move`).

## Excluding files

Every run skips a built-in list of common noise by default
(`scanner.DefaultExcludes`):

```
Version control   .git  .svn  .hg
Tool caches       node_modules  __pycache__  .pytest_cache  .mypy_cache
                  .ruff_cache  .tox  .parcel-cache  .eslintcache
System caches     .cache  .thumbnails  Code Cache  GPUCache  ShaderCache
                  GrShaderCache  CachedData  code_cache
Trash / OS        .Trash  .Trash-*  $RECYCLE.BIN  System Volume Information
                  .DS_Store  Thumbs.db  desktop.ini
Temp and locks    *.tmp  *.temp  *.part  *.crdownload  .~lock.*#  ~$*
```

These are things that are rebuilt automatically or are disposable, and they
often account for most of the files in a tree (a phone backup, for example,
can hold tens of thousands of thumbnails and app caches). Only names that
are unmistakably caches are on the list; app-specific folders such as
`com.spotify.music` (an Android app's offline cache) are not, since the same
name can't be assumed to be disposable for everyone - add those with
`-exclude`.

A pattern matching a **directory's** name prunes that whole subtree (it's
never scanned at all); a pattern matching a **file's** name skips just that
file, recorded in the report as `Skipped - Excluded` with which pattern
matched. A pruned **directory** is not listed in the report, only excluded
files are. Patterns are matched against the file/directory's base name only
(e.g. `*.tmp`, not a full path like `foo/*.tmp`).

Add your own patterns on top of the defaults:

```sh
sortinel -in ~/phone-backup -out ~/sorted -exclude "*.crypt14,*.ldb,*.db"
```

Or turn the built-in defaults off entirely and use only your own list:

```sh
sortinel -in ~/data -out ~/sorted -no-default-excludes -exclude "*.bak"
```

## The report

Every run produces an `.xlsx` file with one row per file encountered in the
source tree:

| Column | Meaning |
|---|---|
| Source Path | Where the file was found |
| Destination Path | Where it was copied to (blank if it wasn't) |
| File Name | Original file name |
| Detected Type | MIME type detected from content |
| Category | The folder it was sorted into |
| Status | `Success`, `Success (Renamed)`, `Already Backed Up`, `Skipped - Symlink`, `Skipped - Excluded`, or `Failed` |
| Reason | Why, for anything other than a plain `Success` |
| Size (bytes) | File size |
| SHA-256 | Content checksum |
| Timestamp | When it was processed |
| Source Removed | `Yes` if `-move` deleted the original, otherwise `No` |

While a run is in progress, every row is also appended to
`<report>.xlsx.partial.csv`, which is deleted once the workbook is saved. If
the run crashes or the workbook can't be saved, that CSV is the report.

Rows with `Status = Failed` are highlighted so problems are easy to spot at
a glance.

## Building the GUI

The desktop GUI is built with [Fyne](https://fyne.io) and is gated behind a
build tag so the CLI never pulls in a graphics toolchain:

```sh
go build -tags gui -o sortinel ./cmd/sortinel
./sortinel -gui
```

On Linux, Fyne needs OpenGL and X11/Wayland development headers installed
first, e.g. on Debian/Ubuntu:

```sh
sudo apt install libgl1-mesa-dev libxkbcommon-dev libwayland-dev wayland-protocols \
  libxrandr-dev libxinerama-dev libxcursor-dev libxi-dev libxxf86vm-dev
```

Windows and macOS builds generally work out of the box with a standard C
toolchain installed (MSVC/MinGW on Windows, Xcode command line tools on
macOS).

## How classification works

Files are identified by [gabriel-vasile/mimetype](https://github.com/gabriel-vasile/mimetype),
which inspects the actual bytes of each file (magic numbers, container
structure) rather than trusting its extension. This correctly tells apart
look-alike formats — e.g. `.docx`/`.xlsx`/`.pptx` are all ZIP containers
under the hood, but Sortinel reads far enough into each one to know which
Office format it actually is.

Source code files (`.go`, `.py`, `.ts`, etc.) and plain text are both
reported as `text/*` by content sniffing alone, so those are split by
extension into `Code/` vs `Documents/Text/`.

## Development

```sh
go test ./internal/...  # run the test suite (100% coverage, enforced in CI)
go build ./cmd/sortinel # build the CLI
gofmt -l .              # check formatting
```

`./...` isn't used above on purpose: it would also try to build/test the
`gui` package, which needs the system libraries from
[Building the GUI](#building-the-gui) to even compile.

See [CHANGELOG.md](CHANGELOG.md) for release history.

## License

[MIT](LICENSE)
