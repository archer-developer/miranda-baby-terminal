// Package config loads the terminal's YAML configuration and merges it over
// built-in defaults, following the family's skeleton pattern: Default()
// populates every field, Load() applies yaml.Unmarshal on top of it once per
// file for a cheap partial merge, validate() rejects values that Default()
// would never produce but a hand-edited file could.
//
// config/config.yaml.dist is the single source of truth for every available
// field, checked into git with a comment on each one. Real config/*.yaml
// files are gitignored overrides, applied in the order
// cmd/miranda-baby-terminal/main.go's configFilePaths discovers them
// (alphabetical, via os.ReadDir), later files overriding earlier ones
// field-by-field. children[] is a slice: it is replaced wholesale by
// whichever file last sets it, so it should live in exactly one file.
//
// Unlike the MCP-service skeleton, the terminal cannot run on defaults
// alone: public_origin and children[] are deployment facts with no safe
// default, so validate() rejects them when unset (spec §9).
package config

import (
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Config is the root of the terminal's configuration tree (spec §9).
type Config struct {
	HTTPAddr     string            `yaml:"http_addr"`
	TLS          TLSConfig         `yaml:"tls"`
	PublicOrigin string            `yaml:"public_origin"`
	Auth         AuthConfig        `yaml:"auth"`
	MedicalCard  MedicalCardConfig `yaml:"medical_card"`
	Children     []ChildConfig     `yaml:"children"`
	Logging      LoggingConfig     `yaml:"logging"`
	Push         PushConfig        `yaml:"push"`
	Album        AlbumConfig       `yaml:"album"`
	Banners      []BannerConfig    `yaml:"banners"`
	Backup       BackupConfig      `yaml:"backup"`
}

// TLSConfig controls the terminal's own HTTPS listener. In production the
// host's Nginx terminates TLS and this is disabled, as Miranda does.
type TLSConfig struct {
	Enabled bool   `yaml:"enabled"`
	CertDir string `yaml:"cert_dir"`
}

// AuthConfig points at miranda-auth. The terminal is a verify-only client
// (key_release: false): it relays logins and introspects sessions, never
// unlocks or reads keys (miranda-auth ADR 001).
type AuthConfig struct {
	URL                string        `yaml:"url"`
	TokenEnv           string        `yaml:"token_env"`
	CACert             string        `yaml:"ca_cert"`
	IntrospectCacheTTL time.Duration `yaml:"introspect_cache_ttl"`
}

// MedicalCardConfig points at the medical card's MCP endpoint. The terminal
// holds its own token, never shared with Miranda (spec §3.1).
type MedicalCardConfig struct {
	URL      string        `yaml:"url"`
	TokenEnv string        `yaml:"token_env"`
	CACert   string        `yaml:"ca_cert"`
	Timeout  time.Duration `yaml:"timeout"`
}

// ChildConfig is one configured child. ID is the medical card's user id for
// the child (sent as subjectId); Timezone must equal the card's
// users[].timezone for that child — both are deploy-time checks (spec §5.1).
type ChildConfig struct {
	ID          string `yaml:"id"`
	DisplayName string `yaml:"display_name"`
	BirthDate   string `yaml:"birth_date"`
	Timezone    string `yaml:"timezone"`
}

// LoggingConfig controls slog output: level, directory and optional
// lumberjack rotation (spec §5.8). Zero size/backups mean no rotation.
type LoggingConfig struct {
	Level      string `yaml:"level"`
	Dir        string `yaml:"dir"`
	MaxSizeMB  int    `yaml:"max_size_mb"`
	MaxBackups int    `yaml:"max_backups"`
}

// PushConfig is the Web Push section. Subscriptions are device config, not
// domain data (spec C3 exception, rev 5), so they get their own SQLite file.
// Both VAPID keys come from the environment (*_env); Subject is the VAPID
// contact claim (mailto: or https URL) push services may use to reach the
// operator.
type PushConfig struct {
	Enabled            bool   `yaml:"enabled"`
	DBPath             string `yaml:"db_path"`
	VAPIDPublicKeyEnv  string `yaml:"vapid_public_key_env"`
	VAPIDPrivateKeyEnv string `yaml:"vapid_private_key_env"`
	Subject            string `yaml:"subject"`
}

// AlbumConfig is the photo album (docs/prd/2026-12-19-photo-album.md): the
// index lives in its own SQLite file, the photo bytes in a local directory
// until the NAS backend replaces it. MaxUploadMB bounds one photo.
type AlbumConfig struct {
	Enabled     bool   `yaml:"enabled"`
	Dir         string `yaml:"dir"`
	DBPath      string `yaml:"db_path"`
	MaxUploadMB int    `yaml:"max_upload_mb"`
}

// Default returns the built-in configuration. public_origin and children
// have no safe default and must come from a real config file.
func Default() Config {
	return Config{
		HTTPAddr: "127.0.0.1:8796",
		TLS: TLSConfig{
			Enabled: true,
			CertDir: "data/tls",
		},
		Auth: AuthConfig{
			URL:                "https://127.0.0.1:8795",
			TokenEnv:           "MIRANDA_AUTH_CLIENT_TOKEN_BABY_TERMINAL",
			IntrospectCacheTTL: 60 * time.Second,
		},
		MedicalCard: MedicalCardConfig{
			URL:      "https://127.0.0.1:8791/mcp",
			TokenEnv: "MEDICAL_CARD_MCP_TOKEN_BABY_TERMINAL",
			Timeout:  10 * time.Second,
		},
		Logging: LoggingConfig{
			Level: "info",
			Dir:   "logs",
		},
		Push: PushConfig{
			DBPath:             "data/push.db",
			VAPIDPublicKeyEnv:  "BABY_TERMINAL_VAPID_PUBLIC_KEY",
			VAPIDPrivateKeyEnv: "BABY_TERMINAL_VAPID_PRIVATE_KEY",
		},
		Album: AlbumConfig{
			Enabled:     true,
			Dir:         "data/photos",
			DBPath:      "data/album.db",
			MaxUploadMB: 25,
		},
		Banners: defaultBanners(),
		// Disabled by default: Dir is deployment-specific (production: a
		// NAS mount), so there is no safe default to silently write to.
		Backup: BackupConfig{
			Enabled:         false,
			Dir:             "./data/backups",
			TempDir:         "",
			IncludeFiles:    false,
			IntervalMinutes: 24 * 60,
			RetentionCount:  7,
		},
	}
}

// Load reads each YAML file in paths, in order, and merges it over
// Default(). A missing file is not an error — it's simply skipped.
// yaml.Unmarshal only overwrites fields present in a given document, so
// starting from a fully-populated default struct and unmarshaling each file
// on top gives a cheap partial merge; later paths win field-by-field.
func Load(paths ...string) (Config, error) {
	cfg := Default()

	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return cfg, fmt.Errorf("config: read %s: %w", path, err)
		}

		if err := yaml.Unmarshal(data, &cfg); err != nil {
			return cfg, fmt.Errorf("config: parse %s: %w", path, err)
		}
	}

	if err := cfg.validate(); err != nil {
		return cfg, err
	}

	return cfg, nil
}

func (c Config) validate() error {
	if c.HTTPAddr == "" {
		return fmt.Errorf("config: http_addr must not be empty")
	}
	if err := validateHTTPSOrigin(c.PublicOrigin); err != nil {
		return fmt.Errorf("config: public_origin: %w", err)
	}
	if c.Auth.URL == "" {
		return fmt.Errorf("config: auth.url must not be empty")
	}
	if c.Auth.TokenEnv == "" {
		return fmt.Errorf("config: auth.token_env must not be empty")
	}
	if c.Auth.IntrospectCacheTTL <= 0 {
		return fmt.Errorf("config: auth.introspect_cache_ttl must be positive")
	}
	if c.MedicalCard.URL == "" {
		return fmt.Errorf("config: medical_card.url must not be empty")
	}
	if c.MedicalCard.TokenEnv == "" {
		return fmt.Errorf("config: medical_card.token_env must not be empty")
	}
	if c.MedicalCard.Timeout <= 0 {
		return fmt.Errorf("config: medical_card.timeout must be positive")
	}
	if len(c.Children) == 0 {
		return fmt.Errorf("config: children must not be empty")
	}
	seen := make(map[string]bool, len(c.Children))
	for _, child := range c.Children {
		if child.ID == "" {
			return fmt.Errorf("config: children[].id must not be empty")
		}
		if seen[child.ID] {
			return fmt.Errorf("config: duplicate children[].id %q", child.ID)
		}
		seen[child.ID] = true
		if child.DisplayName == "" {
			return fmt.Errorf("config: children[%s].display_name must not be empty", child.ID)
		}
		if _, err := time.Parse("2006-01-02", child.BirthDate); err != nil {
			return fmt.Errorf("config: children[%s].birth_date must be YYYY-MM-DD, got %q", child.ID, child.BirthDate)
		}
		if _, err := time.LoadLocation(child.Timezone); err != nil {
			return fmt.Errorf("config: children[%s].timezone %q is not a valid IANA timezone: %w", child.ID, child.Timezone, err)
		}
	}
	switch c.Logging.Level {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("config: logging.level must be one of debug|info|warn|error, got %q", c.Logging.Level)
	}
	if c.Logging.Dir == "" {
		return fmt.Errorf("config: logging.dir must not be empty")
	}
	if c.Logging.MaxSizeMB < 0 || c.Logging.MaxBackups < 0 {
		return fmt.Errorf("config: logging.max_size_mb and logging.max_backups must not be negative")
	}
	if c.Push.Enabled {
		if c.Push.DBPath == "" {
			return fmt.Errorf("config: push.db_path must not be empty when push is enabled")
		}
		if c.Push.VAPIDPublicKeyEnv == "" || c.Push.VAPIDPrivateKeyEnv == "" {
			return fmt.Errorf("config: push.vapid_public_key_env and push.vapid_private_key_env must not be empty when push is enabled")
		}
		if !strings.HasPrefix(c.Push.Subject, "mailto:") && !strings.HasPrefix(c.Push.Subject, "https://") {
			return fmt.Errorf("config: push.subject must be a mailto: or https:// contact when push is enabled, got %q", c.Push.Subject)
		}
	}
	if c.Album.Enabled {
		if c.Album.Dir == "" || c.Album.DBPath == "" {
			return fmt.Errorf("config: album.dir and album.db_path must not be empty when the album is enabled")
		}
		if c.Album.MaxUploadMB <= 0 || c.Album.MaxUploadMB > 100 {
			return fmt.Errorf("config: album.max_upload_mb must be between 1 and 100, got %d", c.Album.MaxUploadMB)
		}
	}
	if err := validateBanners(c.Banners); err != nil {
		return err
	}
	return c.Backup.validate()
}

// validateHTTPSOrigin requires an absolute https origin (scheme + host, no
// path): passkeys and PWA install need a trusted https origin (spec D2).
func validateHTTPSOrigin(raw string) error {
	if raw == "" {
		return fmt.Errorf("must be set (https://baby.<MIRANDA_HOST>)")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("not a valid URL: %w", err)
	}
	if u.Scheme != "https" || u.Host == "" {
		return fmt.Errorf("must be an absolute https origin, got %q", raw)
	}
	if u.Path != "" && u.Path != "/" {
		return fmt.Errorf("must be an origin without a path, got %q", raw)
	}
	return nil
}

// BackupConfig controls periodic backups (internal/backup): VACUUM INTO
// snapshots of the SQLite stores, plus config/*.yaml, .env and data/tls
// (pinned upstream CA certificates), packed into one timestamped tar.gz that is copied
// atomically into Dir. The same block, with the same fields and defaults,
// exists in every Miranda service.
//
// Opt-in (Enabled defaults false): Dir is deployment-specific, usually an
// absolute path on a separately mounted disk (production:
// /home/archer/.backups/<service>, a NAS mount), so backups survive losing
// the machine. Everything is staged on local disk (TempDir) and only a
// finished, verified archive is ever written to Dir, because SQLite cannot
// VACUUM INTO a file on a network mount.
type BackupConfig struct {
	Enabled bool `yaml:"enabled"`
	// Dir is where finished archives are written; created if missing.
	Dir string `yaml:"dir"`
	// TempDir is the local-disk staging area. Empty means os.TempDir().
	// Must not be a network mount.
	TempDir string `yaml:"temp_dir"`
	// IncludeFiles also packs album.dir (photo originals and thumbnails).
	// Off by default: they are not in the database, so turn it on when
	// the album is local-only and nothing else backs the photos up.
	IncludeFiles bool `yaml:"include_files"`
	// IntervalMinutes is the backup cadence. It is anchored on the newest
	// archive already in Dir, so restarts and deploys do not skip a run.
	IntervalMinutes int `yaml:"interval_minutes"`
	// RetentionCount is how many of the newest archives to keep; 0 keeps
	// all.
	RetentionCount int `yaml:"retention_count"`
}

func (b BackupConfig) validate() error {
	if !b.Enabled {
		return nil
	}
	if b.Dir == "" {
		return fmt.Errorf("config: backup.dir must not be empty when backup.enabled is true")
	}
	if b.IntervalMinutes < 1 {
		return fmt.Errorf("config: backup.interval_minutes must be at least 1 when backup.enabled is true")
	}
	if b.RetentionCount < 0 {
		return fmt.Errorf("config: backup.retention_count must not be negative")
	}
	return nil
}
