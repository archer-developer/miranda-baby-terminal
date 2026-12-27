// Command miranda-baby-terminal is the backend (BFF) of the baby terminal:
// a phone-first PWA for logging feedings, diapers and sleep against the
// Miranda medical card, with login through miranda-auth. It stores no
// domain data and calls no LLM (spec C3, C9).
//
// Bootstrap: envfile.Load(.env) -> list config/*.yaml (configFilePaths) ->
// config.Load(paths...) -> build the real logger -> check both upstream
// tokens are set -> construct the auth client, the medical-card MCP client
// and the browser-facing HTTP server -> serve until SIGINT/SIGTERM, then
// shut down gracefully.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"gopkg.in/natefinch/lumberjack.v2"

	"github.com/archer-developer/miranda-baby-terminal/internal/album"
	"github.com/archer-developer/miranda-baby-terminal/internal/authclient"
	"github.com/archer-developer/miranda-baby-terminal/internal/cardstream"
	"github.com/archer-developer/miranda-baby-terminal/internal/config"
	"github.com/archer-developer/miranda-baby-terminal/internal/envfile"
	"github.com/archer-developer/miranda-baby-terminal/internal/httpserver"
	"github.com/archer-developer/miranda-baby-terminal/internal/journal"
	"github.com/archer-developer/miranda-baby-terminal/internal/mcpclient"
	"github.com/archer-developer/miranda-baby-terminal/internal/push"
)

const (
	dotEnvPath       = ".env"
	defaultConfigDir = "config"
	configDirEnv     = "BABY_TERMINAL_CONFIG_DIR"
	shutdownTimeout  = 10 * time.Second
	logFileName      = "miranda-baby-terminal.log"
)

func main() {
	genVAPID := flag.Bool("gen-vapid", false, "print a fresh VAPID key pair as .env lines and exit")
	flag.Parse()
	if *genVAPID {
		if err := printVAPID(os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))

	if err := envfile.Load(dotEnvPath); err != nil {
		logger.Warn("failed to load .env, continuing with process environment", "error", err)
	}

	cfgDir := defaultConfigDir
	if v := os.Getenv(configDirEnv); v != "" {
		cfgDir = v
	}

	configPaths, err := configFilePaths(cfgDir, logger)
	if err != nil {
		logger.Error("fatal", "error", err)
		os.Exit(1)
	}

	cfg, err := config.Load(configPaths...)
	if err != nil {
		logger.Error("fatal", "error", err)
		os.Exit(1)
	}

	realLogger, closeLogger, err := buildLogger(cfg.Logging)
	if err != nil {
		logger.Error("fatal", "error", err)
		os.Exit(1)
	}
	defer closeLogger()
	logger = realLogger

	if len(os.Args) > 1 && os.Args[1] == "backup" {
		if err := runBackupOnce(cfg, cfgDir, logger); err != nil {
			logger.Error("fatal", "error", err)
			os.Exit(1)
		}
		return
	}

	if err := run(cfg, cfgDir, logger); err != nil {
		logger.Error("fatal", "error", err)
		os.Exit(1)
	}
}

// configFilePaths lists the real config override files: every regular file
// directly under cfgDir whose name ends in ".yaml", sorted by name
// (os.ReadDir guarantees this) so the merge order is deterministic.
// config.yaml.dist is deliberately excluded — it doesn't end in plain
// ".yaml".
//
// os.ReadDir is used instead of filepath.Glob deliberately: Glob treats
// cfgDir as pattern syntax and reports "no matches, no error" for a
// directory that doesn't exist or can't be read — indistinguishable from
// "no overrides" even when it's a real misconfiguration. A missing cfgDir
// is logged so a typo'd BABY_TERMINAL_CONFIG_DIR is visible.
func configFilePaths(cfgDir string, logger *slog.Logger) ([]string, error) {
	entries, err := os.ReadDir(cfgDir)
	if err != nil {
		if os.IsNotExist(err) {
			logger.Warn("config directory not found, using built-in defaults", "dir", cfgDir)
			return nil, nil
		}
		return nil, fmt.Errorf("main: read config dir %s: %w", cfgDir, err)
	}

	var paths []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".yaml") {
			continue
		}
		paths = append(paths, filepath.Join(cfgDir, entry.Name()))
	}

	logger.Info("config files discovered", "dir", cfgDir, "paths", paths)
	return paths, nil
}

func run(cfg config.Config, cfgDir string, logger *slog.Logger) error {
	// Both upstreams authenticate with static tokens named by config; an
	// empty token must fail closed at startup, never at the first request.
	authToken := os.Getenv(cfg.Auth.TokenEnv)
	if authToken == "" {
		return fmt.Errorf("main: environment variable %s is not set — refusing to start without an upstream token", cfg.Auth.TokenEnv)
	}
	cardToken := os.Getenv(cfg.MedicalCard.TokenEnv)
	if cardToken == "" {
		return fmt.Errorf("main: environment variable %s is not set — refusing to start without an upstream token", cfg.MedicalCard.TokenEnv)
	}

	auth, err := authclient.New(authclient.Config{
		URL:      cfg.Auth.URL,
		Token:    authToken,
		CACert:   cfg.Auth.CACert,
		CacheTTL: cfg.Auth.IntrospectCacheTTL,
	}, logger)
	if err != nil {
		return err
	}
	card, err := mcpclient.New(mcpclient.Config{
		URL:     cfg.MedicalCard.URL,
		Token:   cardToken,
		CACert:  cfg.MedicalCard.CACert,
		Timeout: cfg.MedicalCard.Timeout,
	}, logger)
	if err != nil {
		return err
	}
	defer func() { _ = card.Close() }()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	defer startBackup(ctx, cfg, cfgDir, logger)()

	// Live journal-change subscription to the card (card ADR 015): the
	// same token and pinned CA as the MCP client, feeding /ws/state so the
	// PWA updates without a manual refresh even for voice-logged entries.
	children := make([]string, 0, len(cfg.Children))
	for _, ch := range cfg.Children {
		children = append(children, ch.ID)
	}
	stream, err := cardstream.New(cardstream.Config{
		URL:      cfg.MedicalCard.URL,
		Token:    cardToken,
		CACert:   cfg.MedicalCard.CACert,
		Children: children,
	}, logger)
	if err != nil {
		return err
	}
	go stream.Run(ctx)

	var opts []httpserver.Option
	var notifier *push.Notifier
	if cfg.Push.Enabled {
		var closePush func()
		var pusher httpserver.Pusher
		pusher, notifier, closePush, err = buildPush(cfg, card, logger)
		if err != nil {
			return err
		}
		defer closePush()
		opts = append(opts, httpserver.WithPusher(pusher))
	}

	if cfg.Album.Enabled {
		var closeAlbum func()
		var albumOpt httpserver.Option
		albumOpt, closeAlbum, err = buildAlbum(cfg.Album, logger)
		if err != nil {
			return err
		}
		defer closeAlbum()
		opts = append(opts, albumOpt)
	}

	server := httpserver.NewServer(cfg, auth, card, stream, logger, opts...)
	if notifier != nil {
		notifier.Visible = server.VisibleChildrenFor
		go notifier.Run(ctx, stream)
	}
	httpServer := &http.Server{Addr: cfg.HTTPAddr, Handler: server.Handler()}

	logger.Info("baby-terminal ready", "addr", cfg.HTTPAddr, "public_origin", cfg.PublicOrigin)

	return serveUntilInterrupted(ctx, httpServer, logger)
}

// buildPush opens the subscription store and wires the Web Push service and
// notifier. The notifier's access probe (Visible) is the HTTP server's, so
// the caller sets it once the server exists. Both VAPID keys must be
// present: an enabled feature with a missing key fails at startup, not at
// the first notification.
func buildPush(cfg config.Config, card *mcpclient.Client, logger *slog.Logger) (*push.Service, *push.Notifier, func(), error) {
	pub := os.Getenv(cfg.Push.VAPIDPublicKeyEnv)
	priv := os.Getenv(cfg.Push.VAPIDPrivateKeyEnv)
	if pub == "" || priv == "" {
		return nil, nil, nil, fmt.Errorf("main: push is enabled but %s / %s are not both set — generate them with -gen-vapid", cfg.Push.VAPIDPublicKeyEnv, cfg.Push.VAPIDPrivateKeyEnv)
	}
	store, err := push.OpenStore(cfg.Push.DBPath)
	if err != nil {
		return nil, nil, nil, err
	}
	origins := push.NewOrigins()
	notifier := push.NewNotifier(push.Deps{
		Store:    store,
		Sender:   push.NewSender(push.VAPID{PublicKey: pub, PrivateKey: priv, Subject: cfg.Push.Subject}),
		Origins:  origins,
		Children: cfg.Children,
		State: func(ctx context.Context, userID string, child config.ChildConfig) (journal.State, error) {
			return journal.FetchState(ctx, card, userID, child, time.Now())
		},
		Logger: logger,
	})
	return push.NewService(store, origins, pub), notifier, func() { _ = store.Close() }, nil
}

// buildAlbum opens the photo index and the blob directory. The blobs sit
// behind album.Blobs so a NAS implementation can replace the local one here
// without touching anything else.
func buildAlbum(cfg config.AlbumConfig, logger *slog.Logger) (httpserver.Option, func(), error) {
	store, err := album.OpenStore(cfg.DBPath)
	if err != nil {
		return nil, nil, err
	}
	blobs, err := album.NewFSBlobs(cfg.Dir)
	if err != nil {
		_ = store.Close()
		return nil, nil, err
	}
	svc := album.NewService(store, blobs, logger)
	return httpserver.WithAlbum(svc, int64(cfg.MaxUploadMB)<<20), func() { _ = store.Close() }, nil
}

// printVAPID writes a fresh key pair as ready-to-paste .env lines.
func printVAPID(w io.Writer) error {
	priv, pub, err := push.GenerateVAPID()
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "BABY_TERMINAL_VAPID_PUBLIC_KEY=%s\nBABY_TERMINAL_VAPID_PRIVATE_KEY=%s\n", pub, priv)
	return err
}

func serveUntilInterrupted(ctx context.Context, httpServer *http.Server, logger *slog.Logger) error {
	errCh := make(chan error, 1)
	go func() {
		logger.Info("listening", "addr", httpServer.Addr)
		errCh <- httpServer.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-ctx.Done():
		logger.Info("shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		return httpServer.Shutdown(shutdownCtx)
	}
}

// buildLogger writes every record to stdout (what systemd/journalctl sees)
// and to logs/miranda-baby-terminal.log (spec §5.8). Rotation is optional:
// with max_size_mb > 0 the file goes through lumberjack, otherwise it is a
// plain append-only file — "no rotation" must not silently become
// lumberjack's built-in 100 MB default.
func buildLogger(cfg config.LoggingConfig) (*slog.Logger, func(), error) {
	noop := func() {}

	var level slog.Level
	if err := level.UnmarshalText([]byte(cfg.Level)); err != nil {
		return nil, noop, fmt.Errorf("main: invalid logging.level %q: %w", cfg.Level, err)
	}

	if err := os.MkdirAll(cfg.Dir, 0o755); err != nil {
		return nil, noop, fmt.Errorf("main: create log dir: %w", err)
	}
	logPath := filepath.Join(cfg.Dir, logFileName)

	var fileWriter io.Writer
	var closeFile func()
	if cfg.MaxSizeMB > 0 {
		lj := &lumberjack.Logger{
			Filename:   logPath,
			MaxSize:    cfg.MaxSizeMB,
			MaxBackups: cfg.MaxBackups,
		}
		fileWriter = lj
		closeFile = func() { _ = lj.Close() }
	} else {
		f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return nil, noop, fmt.Errorf("main: open log %s: %w", logPath, err)
		}
		fileWriter = f
		closeFile = func() { _ = f.Close() }
	}

	handler := slog.NewTextHandler(io.MultiWriter(os.Stdout, fileWriter), &slog.HandlerOptions{Level: level})
	return slog.New(handler), closeFile, nil
}
