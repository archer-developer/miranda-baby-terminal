package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"database/sql"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"

	"github.com/archer-developer/miranda-baby-terminal/internal/config"
)

func testLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func seedSQLite(t *testing.T, path, value string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	_, err = db.Exec("CREATE TABLE t (v TEXT)")
	require.NoError(t, err)
	_, err = db.Exec("INSERT INTO t VALUES (?)", value)
	require.NoError(t, err)
}

func readSQLiteValue(t *testing.T, path string) string {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	var v string
	require.NoError(t, db.QueryRow("SELECT v FROM t").Scan(&v))
	return v
}

func soleArchive(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1, "exactly one finished archive")
	return filepath.Join(dir, entries[0].Name())
}

func extractArchive(t *testing.T, archivePath string) string {
	t.Helper()
	dst := t.TempDir()
	f, err := os.Open(archivePath)
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	require.NoError(t, err)
	defer func() { _ = gz.Close() }()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		target := filepath.Join(dst, hdr.Name)
		switch hdr.Typeflag {
		case tar.TypeDir:
			require.NoError(t, os.MkdirAll(target, 0o755))
		case tar.TypeReg:
			require.NoError(t, os.MkdirAll(filepath.Dir(target), 0o755))
			out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, os.FileMode(hdr.Mode))
			require.NoError(t, err)
			_, err = io.Copy(out, tr)
			require.NoError(t, out.Close())
			require.NoError(t, err)
		}
	}
	return dst
}

func TestRun_PacksDatabasesDirsConfigAndEnv(t *testing.T) {
	src := t.TempDir()
	backupDir := filepath.Join(t.TempDir(), "backups")

	dbA := filepath.Join(src, "a.db")
	dbB := filepath.Join(src, "b.db")
	seedSQLite(t, dbA, "alpha")
	seedSQLite(t, dbB, "beta")

	blobs := filepath.Join(src, "blobs")
	require.NoError(t, os.MkdirAll(blobs, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(blobs, "x.jpg"), []byte("jpg"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(blobs, "y.jpg.tmp"), []byte("partial"), 0o600))

	cfgDir := filepath.Join(src, "config")
	require.NoError(t, os.MkdirAll(cfgDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(cfgDir, "config.yaml"), []byte("a: 1\n"), 0o600))
	envPath := filepath.Join(src, ".env")
	require.NoError(t, os.WriteFile(envPath, []byte("TOKEN=secret\n"), 0o600))

	in := Inputs{
		App: "svc",
		Databases: []Database{
			{Label: "a", Path: dbA},
			{Label: "b", Path: dbB},
			{Label: "missing", Path: filepath.Join(src, "missing.db")},
		},
		Dirs:      []Dir{{Name: "photos", Path: blobs}, {Name: "absent", Path: filepath.Join(src, "absent")}},
		ConfigDir: cfgDir,
		EnvPath:   envPath,
	}
	cfg := config.BackupConfig{Dir: backupDir, TempDir: t.TempDir(), RetentionCount: 7}
	require.NoError(t, Run(context.Background(), cfg, in, testLogger()))

	archive := soleArchive(t, backupDir)
	require.Contains(t, filepath.Base(archive), "svc-")
	fi, err := os.Stat(archive)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), fi.Mode().Perm())

	out := extractArchive(t, archive)
	require.Equal(t, "alpha", readSQLiteValue(t, filepath.Join(out, "a.db")))
	require.Equal(t, "beta", readSQLiteValue(t, filepath.Join(out, "b.db")))
	require.NoFileExists(t, filepath.Join(out, "missing.db"))
	require.FileExists(t, filepath.Join(out, "photos", "x.jpg"))
	require.NoFileExists(t, filepath.Join(out, "photos", "y.jpg.tmp"))
	require.NoDirExists(t, filepath.Join(out, "absent"))
	require.FileExists(t, filepath.Join(out, "config", "config.yaml"))
	require.FileExists(t, filepath.Join(out, ".env"))
	require.FileExists(t, filepath.Join(out, "manifest.json"))
}

func TestRun_NothingToBackUpWritesNothing(t *testing.T) {
	backupDir := filepath.Join(t.TempDir(), "backups")
	in := Inputs{App: "svc", Databases: []Database{{Label: "a", Path: filepath.Join(t.TempDir(), "no.db")}}}
	require.NoError(t, Run(context.Background(), config.BackupConfig{Dir: backupDir, TempDir: t.TempDir()}, in, testLogger()))
	require.NoDirExists(t, backupDir)
}

func TestRun_CorruptDatabaseFailsWithoutWritingToDir(t *testing.T) {
	src := t.TempDir()
	bad := filepath.Join(src, "bad.db")
	require.NoError(t, os.WriteFile(bad, []byte("this is not a sqlite database at all, not even close"), 0o600))
	backupDir := filepath.Join(t.TempDir(), "backups")

	in := Inputs{App: "svc", Databases: []Database{{Label: "bad", Path: bad}}}
	err := Run(context.Background(), config.BackupConfig{Dir: backupDir, TempDir: t.TempDir()}, in, testLogger())
	require.Error(t, err)
	require.NoDirExists(t, backupDir)
}

func TestPrune_KeepsNewestAndOnlyOwnPrefix(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{
		"svc-20260101-000000.tar.gz", "svc-20260102-000000.tar.gz", "svc-20260103-000000.tar.gz",
		"other-20250101-000000.tar.gz", "notes.txt",
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, n), nil, 0o600))
	}
	stale := filepath.Join(dir, "svc-20260101-000000.tar.gz.part")
	require.NoError(t, os.WriteFile(stale, nil, 0o600))
	old := time.Now().Add(-48 * time.Hour)
	require.NoError(t, os.Chtimes(stale, old, old))

	require.NoError(t, prune(dir, "svc-", 2))

	require.NoFileExists(t, filepath.Join(dir, "svc-20260101-000000.tar.gz"))
	require.FileExists(t, filepath.Join(dir, "svc-20260102-000000.tar.gz"))
	require.FileExists(t, filepath.Join(dir, "svc-20260103-000000.tar.gz"))
	require.FileExists(t, filepath.Join(dir, "other-20250101-000000.tar.gz"))
	require.FileExists(t, filepath.Join(dir, "notes.txt"))
	require.NoFileExists(t, stale)
}

func TestNextWait(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	day := 24 * time.Hour

	// No archive yet: catch-up after the startup delay.
	require.Equal(t, startupDelay, nextWait(dir, "svc-", day, now))
	// Unreadable dir behaves the same.
	require.Equal(t, startupDelay, nextWait(filepath.Join(dir, "nope"), "svc-", day, now))

	// Newest archive is 10h old: due in the remaining 14h.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "svc-20261227-020000.tar.gz"), nil, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "svc-20261220-020000.tar.gz"), nil, 0o600))
	require.Equal(t, 14*time.Hour, nextWait(dir, "svc-", day, now))

	// Overdue: run after the startup delay, not immediately.
	later := now.Add(3 * day)
	require.Equal(t, startupDelay, nextWait(dir, "svc-", day, later))
}

func TestLoop_DisabledReturnsImmediately(t *testing.T) {
	done := make(chan struct{})
	go func() {
		Loop(context.Background(), config.BackupConfig{Enabled: false}, "svc-", func(context.Context) error {
			t.Error("run must not be called when disabled")
			return nil
		}, testLogger())
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Loop did not return for a disabled config")
	}
}
