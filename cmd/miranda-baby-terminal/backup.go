package main

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/archer-developer/miranda-baby-terminal/internal/backup"
	"github.com/archer-developer/miranda-baby-terminal/internal/config"
)

// backupInputs lists what miranda-baby-terminal's archive holds: album.db
// and push.db (the photo index and the Web Push subscriptions), config/*.yaml,
// .env (tokens and the VAPID private key) and data/tls — which in production
// holds the pinned CA certificates of miranda-auth and the medical card, not
// a listener certificate. The photo blobs themselves are included only with
// backup.include_files.
func backupInputs(cfg config.Config, cfgDir string) backup.Inputs {
	in := backup.Inputs{
		App: "miranda-baby-terminal",
		Databases: []backup.Database{
			{Label: "album", Path: cfg.Album.DBPath},
			{Label: "push", Path: cfg.Push.DBPath},
		},
		Dirs:      []backup.Dir{{Name: "tls", Path: cfg.TLS.CertDir}},
		ConfigDir: cfgDir,
		EnvPath:   dotEnvPath,
	}
	if cfg.Backup.IncludeFiles && cfg.Album.Dir != "" {
		in.Dirs = append(in.Dirs, backup.Dir{Name: "photos", Path: cfg.Album.Dir})
	}
	return in
}

// startBackup launches the background backup loop when backup.enabled and
// returns a stop function that cancels it and waits for a run in flight to
// finish (a cancelled run aborts quickly and removes its staging files).
func startBackup(ctx context.Context, cfg config.Config, cfgDir string, logger *slog.Logger) (stop func()) {
	if !cfg.Backup.Enabled {
		return func() {}
	}
	in := backupInputs(cfg, cfgDir)
	loopCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		backup.Loop(loopCtx, cfg.Backup, in.ArchivePrefix(), func(ctx context.Context) error {
			return backup.Run(ctx, cfg.Backup, in, logger)
		}, logger)
	}()
	return func() {
		cancel()
		<-done
	}
}

// runBackupOnce is `miranda-baby-terminal backup`: one backup cycle with the configured
// settings, regardless of backup.enabled (which only gates the background
// loop), then exit.
func runBackupOnce(cfg config.Config, cfgDir string, logger *slog.Logger) error {
	if err := backup.Run(context.Background(), cfg.Backup, backupInputs(cfg, cfgDir), logger); err != nil {
		return fmt.Errorf("main: backup: %w", err)
	}
	return nil
}
