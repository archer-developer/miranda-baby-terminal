package backup

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/archer-developer/miranda-baby-terminal/internal/config"
)

const (
	// startupDelay is how long Loop waits after process start before a
	// catch-up backup, so the backup never competes with startup work.
	startupDelay = 30 * time.Second
	// retryDelay caps the wait after a failed run (a NAS that was down at
	// the scheduled time) so a transient failure is not retried only
	// after a whole interval.
	retryDelay = time.Hour
)

// Loop runs run once the newest archive in cfg.Dir is older than
// cfg.IntervalMinutes, then every interval after that. It anchors the
// schedule on the archives already in Dir, not on process start: a plain
// ticker restarts from zero on every deploy or reboot and, with a daily
// interval and frequent restarts, silently skips days. If Dir has no
// archive yet (or cannot be read), the first run happens after
// startupDelay. A failed run is retried after at most retryDelay.
//
// prefix is the archive file prefix (Inputs.ArchivePrefix). Loop returns
// when ctx is cancelled, and immediately if cfg.Enabled is false.
func Loop(ctx context.Context, cfg config.BackupConfig, prefix string, run func(context.Context) error, logger *slog.Logger) {
	if !cfg.Enabled {
		return
	}
	interval := time.Duration(cfg.IntervalMinutes) * time.Minute

	wait := nextWait(cfg.Dir, prefix, interval, time.Now())
	logger.Info("backup scheduled", "dir", cfg.Dir, "first_run_in", wait.Round(time.Second), "interval", interval)
	timer := time.NewTimer(wait)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			next := interval
			if err := run(ctx); err != nil {
				logger.Error("backup failed", "error", err)
				next = min(interval, retryDelay)
			}
			timer.Reset(next)
		}
	}
}

// nextWait is how long until the next backup is due: the time left on the
// newest archive's interval, but never less than startupDelay.
func nextWait(dir, prefix string, interval time.Duration, now time.Time) time.Duration {
	newest, ok := newestArchive(dir, prefix)
	if !ok {
		return startupDelay
	}
	return max(interval-now.Sub(newest), startupDelay)
}

// newestArchive returns the creation time of dir's newest finished archive,
// read from the timestamp in its file name (a file's mtime on a CIFS mount
// is not trustworthy).
func newestArchive(dir, prefix string) (time.Time, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return time.Time{}, false
	}
	var newest time.Time
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, archiveSuffix) {
			continue
		}
		stamp := strings.TrimSuffix(strings.TrimPrefix(name, prefix), archiveSuffix)
		t, err := time.ParseInLocation(timestampFormat, stamp, time.UTC)
		if err != nil {
			continue
		}
		if t.After(newest) {
			newest = t
		}
	}
	return newest, !newest.IsZero()
}
