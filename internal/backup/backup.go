// Package backup periodically snapshots every SQLite store a service owns,
// plus selected directories, config/*.yaml and .env, into a single
// timestamped tar.gz archive that is copied atomically into
// config.BackupConfig.Dir. It owns no scheduling of its own beyond Loop
// (loop.go), which cmd/<service> starts as one background goroutine.
//
// This package is the same in every Miranda service (auth, baby-terminal,
// diary; miranda and medical-card carry their older, store-specific
// variants of Run with the identical archive layout, config block and
// Loop). Only the import path of config and the service's Inputs differ.
//
// Everything is staged on local disk first (BackupConfig.TempDir,
// defaulting to os.TempDir()) and only ever reaches Dir as one finished,
// already-verified archive file, written as a ".part" and renamed into
// place. Dir is routinely a network mount (CIFS/SMB to the NAS, as in
// production) and SQLite's VACUUM INTO cannot take the lock it needs on a
// destination file that lives on such a filesystem ("database is locked
// (5) (SQLITE_BUSY)"). Nothing SQLite-shaped is ever written directly into
// Dir; a plain file copy has no such locking requirement.
package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite" // registers the "sqlite" database/sql driver

	"github.com/archer-developer/miranda-baby-terminal/internal/config"
)

// configSubdir is the directory inside the archive that config/*.yaml
// files are copied into.
const configSubdir = "config"

// archiveSuffix and partSuffix name the finished archive and the
// in-progress copy toward Dir (see uploadAtomic). The archive name is
// "<Inputs.App>-<UTC timestamp>.tar.gz"; the prefix doubles as the pattern
// prune matches, so a Dir may hold unrelated files untouched.
const (
	archiveSuffix = ".tar.gz"
	partSuffix    = ".part"
)

// stalePartAge is how old an orphaned "*.tar.gz.part" file (left behind by
// a run that crashed mid-upload) must be before prune deletes it.
const stalePartAge = 24 * time.Hour

// vacuumBusyTimeoutMS bounds how long the backup connection waits for the
// application's own connection to release its lock instead of failing
// immediately on "database is locked".
const vacuumBusyTimeoutMS = 5000

// timestampFormat names each archive so lexicographic order equals
// chronological order (prune and Loop rely on it).
const timestampFormat = "20060102-150405"

// Database is one SQLite store to snapshot: Label becomes its file name
// (Label + ".db") inside the archive.
type Database struct {
	Label string
	Path  string
}

// Dir is a directory copied recursively into <Name>/ inside the archive.
// "*.tmp" entries (in-flight atomic writes) are skipped.
type Dir struct {
	Name string
	Path string
}

// Inputs is everything one service wants in its archive. Anything that
// does not exist on disk (a store never created, a missing directory) is
// skipped rather than treated as an error.
type Inputs struct {
	// App is the archive file prefix and the manifest's app name,
	// e.g. "miranda-auth".
	App string
	// Databases are snapshotted with VACUUM INTO and integrity-checked.
	Databases []Database
	// Dirs are plain recursive copies (TLS pins, photo blobs, ...).
	Dirs []Dir
	// ConfigDir's files are copied into config/ and EnvPath next to it —
	// both are edited by hand, so a plain copy is enough.
	ConfigDir string
	EnvPath   string
}

// ArchivePrefix is the file-name prefix of this service's archives.
func (in Inputs) ArchivePrefix() string { return in.App + "-" }

// manifest is written as manifest.json at the root of every archive, so a
// restore (or a human with `tar tzf`) can see what is inside and verify it.
type manifest struct {
	GeneratedAt time.Time       `json:"generated_at"`
	App         string          `json:"app"`
	Version     string          `json:"version,omitempty"`
	Databases   []manifestEntry `json:"databases,omitempty"`
	Dirs        []string        `json:"dirs,omitempty"`
	Config      bool            `json:"config"`
	Env         bool            `json:"env"`
}

type manifestEntry struct {
	Name   string `json:"name"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

// Run performs one full backup cycle:
//
//  1. Stage on local disk: VACUUM INTO a copy of every existing database
//     (a transactionally consistent snapshot, safe while the application
//     has the file open and is mid-write, unlike a raw cp), then
//     PRAGMA integrity_check on each snapshot — anything but "ok" fails the
//     run rather than shipping a corrupt backup; copy every Dir, the config
//     dir and the .env file.
//  2. Write manifest.json and pack everything into
//     <TempDir>/<App>-<UTC timestamp>.tar.gz.
//  3. Copy that archive into Dir atomically: "<name>.part", fsync, verify
//     size and SHA-256 against the staged archive, then os.Rename.
//  4. Prune archives beyond RetentionCount and stale ".part" files.
//
// If nothing exists at all, Run returns nil without creating an archive.
func Run(ctx context.Context, cfg config.BackupConfig, in Inputs, logger *slog.Logger) error {
	var dbs []Database
	for _, d := range in.Databases {
		if isFile(d.Path) {
			dbs = append(dbs, d)
		}
	}
	var dirs []Dir
	for _, d := range in.Dirs {
		if isDir(d.Path) {
			dirs = append(dirs, d)
		}
	}
	haveConfigDir := isDir(in.ConfigDir)
	haveEnv := isFile(in.EnvPath)

	if len(dbs) == 0 && len(dirs) == 0 && !haveConfigDir && !haveEnv {
		return nil
	}

	stageDir, err := os.MkdirTemp(cfg.TempDir, in.App+"-backup-*")
	if err != nil {
		logger.Error("backup failed", "step", "stage", "error", err)
		return fmt.Errorf("backup: create staging dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(stageDir) }()

	contentDir := filepath.Join(stageDir, "content")
	if err := os.MkdirAll(contentDir, 0o700); err != nil {
		logger.Error("backup failed", "step", "stage", "error", err)
		return fmt.Errorf("backup: create content dir: %w", err)
	}

	m := manifest{
		GeneratedAt: time.Now().UTC(),
		App:         in.App,
		Version:     buildVersion(),
		Config:      haveConfigDir,
		Env:         haveEnv,
	}

	for _, d := range dbs {
		dst := filepath.Join(contentDir, d.Label+".db")
		if err := snapshot(ctx, d.Path, dst); err != nil {
			logger.Error("backup failed", "step", "snapshot", "source", d.Label, "error", err)
			return fmt.Errorf("backup: snapshot %s: %w", d.Label, err)
		}
		if err := integrityCheck(ctx, dst); err != nil {
			logger.Error("backup failed", "step", "verify", "source", d.Label, "error", err)
			return fmt.Errorf("backup: verify %s: %w", d.Label, err)
		}
		sum, size, err := hashFile(dst)
		if err != nil {
			logger.Error("backup failed", "step", "archive", "source", d.Label, "error", err)
			return fmt.Errorf("backup: hash %s: %w", d.Label, err)
		}
		m.Databases = append(m.Databases, manifestEntry{Name: d.Label + ".db", Bytes: size, SHA256: sum})
	}
	for _, d := range dirs {
		if err := copyDir(d.Path, filepath.Join(contentDir, d.Name)); err != nil {
			logger.Error("backup failed", "step", "stage", "source", d.Name, "error", err)
			return fmt.Errorf("backup: copy %s dir %s: %w", d.Name, d.Path, err)
		}
		m.Dirs = append(m.Dirs, d.Name)
	}
	if haveConfigDir {
		if err := copyDir(in.ConfigDir, filepath.Join(contentDir, configSubdir)); err != nil {
			logger.Error("backup failed", "step", "stage", "error", err)
			return fmt.Errorf("backup: copy config dir %s: %w", in.ConfigDir, err)
		}
	}
	if haveEnv {
		if err := copyFile(in.EnvPath, filepath.Join(contentDir, filepath.Base(in.EnvPath))); err != nil {
			logger.Error("backup failed", "step", "stage", "error", err)
			return fmt.Errorf("backup: copy %s: %w", in.EnvPath, err)
		}
	}

	archiveName := in.ArchivePrefix() + m.GeneratedAt.Format(timestampFormat) + archiveSuffix
	archivePath := filepath.Join(stageDir, archiveName)
	sum, size, err := writeArchive(contentDir, m, archivePath)
	if err != nil {
		logger.Error("backup failed", "step", "archive", "error", err)
		return fmt.Errorf("backup: build archive: %w", err)
	}

	if err := uploadAtomic(archivePath, cfg.Dir, archiveName, sum, size); err != nil {
		logger.Error("backup failed", "step", "upload", "error", err)
		return fmt.Errorf("backup: upload %s: %w", archiveName, err)
	}
	logger.Info("backup ok", "path", filepath.Join(cfg.Dir, archiveName), "bytes", size, "sha256", sum,
		"databases", len(dbs), "dirs", len(dirs), "config", haveConfigDir, "env", haveEnv)

	if err := prune(cfg.Dir, in.ArchivePrefix(), cfg.RetentionCount); err != nil {
		logger.Error("backup failed", "step", "prune", "error", err)
		return fmt.Errorf("backup: prune %s: %w", cfg.Dir, err)
	}
	return nil
}

// buildVersion returns the binary's VCS revision, best effort.
func buildVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, s := range info.Settings {
		if s.Key == "vcs.revision" {
			return s.Value
		}
	}
	return ""
}

func isDir(path string) bool {
	if path == "" {
		return false
	}
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

func isFile(path string) bool {
	if path == "" {
		return false
	}
	fi, err := os.Stat(path)
	return err == nil && !fi.IsDir()
}

// snapshot opens its own short-lived connection to src and runs
// VACUUM INTO dst (always a local path, see Run).
func snapshot(ctx context.Context, src, dst string) error {
	dsn := fmt.Sprintf("%s?_pragma=busy_timeout(%d)", src, vacuumBusyTimeoutMS)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return fmt.Errorf("open %s: %w", src, err)
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)

	if _, err := db.ExecContext(ctx, "VACUUM INTO ?", dst); err != nil {
		return fmt.Errorf("vacuum %s into %s: %w", src, dst, err)
	}
	return nil
}

// integrityCheck runs PRAGMA integrity_check on a fresh snapshot; a backup
// nobody can restore from is worse than none, since it hides that there is
// no good copy.
func integrityCheck(ctx context.Context, path string) error {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	defer func() { _ = db.Close() }()

	var result string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&result); err != nil {
		return fmt.Errorf("integrity_check %s: %w", path, err)
	}
	if result != "ok" {
		return fmt.Errorf("integrity_check %s: %s", path, result)
	}
	return nil
}

// hashFile returns path's size and lowercase-hex SHA-256 digest.
func hashFile(path string) (sum string, size int64, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, fmt.Errorf("open %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, fmt.Errorf("hash %s: %w", path, err)
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// writeArchive writes m as contentDir/manifest.json, then packs every file
// under contentDir into a gzip-compressed tar at archivePath (mode 0600:
// the archive carries keys and tokens). It returns the archive's own size
// and SHA-256, which uploadAtomic uses to verify the copy into Dir.
func writeArchive(contentDir string, m manifest, archivePath string) (sum string, size int64, err error) {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return "", 0, fmt.Errorf("marshal manifest: %w", err)
	}
	if err := os.WriteFile(filepath.Join(contentDir, "manifest.json"), data, 0o644); err != nil {
		return "", 0, fmt.Errorf("write manifest: %w", err)
	}

	out, err := os.OpenFile(archivePath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return "", 0, fmt.Errorf("create %s: %w", archivePath, err)
	}
	defer func() { _ = out.Close() }() // safety net for early returns; closed explicitly below

	gz := gzip.NewWriter(out)
	tw := tar.NewWriter(gz)

	walkErr := filepath.WalkDir(contentDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(contentDir, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		hdr, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		hdr.Name = filepath.ToSlash(rel)
		if d.IsDir() {
			hdr.Name += "/"
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		_, err = io.Copy(tw, f)
		return err
	})
	if walkErr != nil {
		return "", 0, fmt.Errorf("write tar entries: %w", walkErr)
	}
	if err := tw.Close(); err != nil {
		return "", 0, fmt.Errorf("close tar: %w", err)
	}
	if err := gz.Close(); err != nil {
		return "", 0, fmt.Errorf("close gzip: %w", err)
	}
	if err := out.Sync(); err != nil {
		return "", 0, fmt.Errorf("sync %s: %w", archivePath, err)
	}
	if err := out.Close(); err != nil {
		return "", 0, fmt.Errorf("close %s: %w", archivePath, err)
	}

	return hashFile(archivePath)
}

// uploadAtomic copies the finished archive into destDir/name through a
// "<name>.part" sibling, verifies the copy's size and SHA-256 (catching
// silent corruption from the network copy, not just a short write) and
// renames it into place. A rename within one directory is atomic even on
// CIFS/SMB, so Dir never shows a half-written archive.
func uploadAtomic(localArchive, destDir, name, wantSum string, wantSize int64) error {
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", destDir, err)
	}

	partPath := filepath.Join(destDir, name+partSuffix)
	finalPath := filepath.Join(destDir, name)

	in, err := os.Open(localArchive)
	if err != nil {
		return fmt.Errorf("open %s: %w", localArchive, err)
	}
	defer func() { _ = in.Close() }()

	out, err := os.OpenFile(partPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("create %s: %w", partPath, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(partPath)
		return fmt.Errorf("copy to %s: %w", partPath, err)
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		_ = os.Remove(partPath)
		return fmt.Errorf("sync %s: %w", partPath, err)
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(partPath)
		return fmt.Errorf("close %s: %w", partPath, err)
	}

	gotSum, gotSize, err := hashFile(partPath)
	if err != nil {
		_ = os.Remove(partPath)
		return fmt.Errorf("verify %s: %w", partPath, err)
	}
	if gotSize != wantSize || gotSum != wantSum {
		_ = os.Remove(partPath)
		return fmt.Errorf("verify %s: size/sha256 mismatch after copy (want %d/%s, got %d/%s)",
			partPath, wantSize, wantSum, gotSize, gotSum)
	}

	if err := os.Rename(partPath, finalPath); err != nil {
		_ = os.Remove(partPath)
		return fmt.Errorf("rename %s to %s: %w", partPath, finalPath, err)
	}
	return nil
}

// copyFile copies src to dst preserving src's file mode, so a
// restrictively-permissioned .env or key does not become world-readable.
func copyFile(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return fmt.Errorf("stat %s: %w", src, err)
	}

	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("open %s: %w", src, err)
	}
	defer func() { _ = in.Close() }()

	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		return fmt.Errorf("create %s: %w", dst, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return fmt.Errorf("copy %s to %s: %w", src, dst, err)
	}
	return out.Close()
}

// copyDir recursively copies every file under srcDir into dstDir, keeping
// the relative structure and each file's mode. A file whose name ends in
// ".tmp" is skipped: it is an in-flight atomic write and a backup racing it
// must never capture a half-written file.
func copyDir(srcDir, dstDir string) error {
	return filepath.WalkDir(srcDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(d.Name(), ".tmp") {
			return nil
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dstDir, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		return copyFile(path, target)
	})
}

// prune deletes the oldest archives named prefix*.tar.gz in dir beyond the
// most recent keep, and any "*.tar.gz.part" older than stalePartAge.
// keep <= 0 keeps every archive; stale-.part cleanup always runs.
func prune(dir, prefix string, keep int) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("read %s: %w", dir, err)
	}

	now := time.Now()
	var archives []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasPrefix(name, prefix) && strings.HasSuffix(name, partSuffix) {
			if info, err := e.Info(); err == nil && now.Sub(info.ModTime()) > stalePartAge {
				_ = os.Remove(filepath.Join(dir, name))
			}
			continue
		}
		if strings.HasPrefix(name, prefix) && strings.HasSuffix(name, archiveSuffix) {
			archives = append(archives, name)
		}
	}

	if keep <= 0 || len(archives) <= keep {
		return nil
	}

	sort.Strings(archives) // timestampFormat sorts lexicographically == chronologically
	for _, name := range archives[:len(archives)-keep] {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			return fmt.Errorf("remove %s: %w", name, err)
		}
	}
	return nil
}
