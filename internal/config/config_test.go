package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// validYAML is the smallest document that turns Default() into a valid
// config: the two deployment facts with no safe default.
const validYAML = `
public_origin: "https://baby.example.com"
children:
  - id: "kid"
    display_name: "Малыш"
    birth_date: "2026-01-01"
    timezone: "Europe/Minsk"
`

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	return path
}

func TestLoad_NoFiles_RejectsMissingDeploymentFacts(t *testing.T) {
	_, err := Load()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "public_origin")
}

func TestLoad_MinimalFile_KeepsDefaults(t *testing.T) {
	cfg, err := Load(writeConfig(t, validYAML))
	require.NoError(t, err)

	assert.Equal(t, "127.0.0.1:8796", cfg.HTTPAddr)
	assert.True(t, cfg.TLS.Enabled)
	assert.Equal(t, "data/tls", cfg.TLS.CertDir)
	assert.Equal(t, "https://127.0.0.1:8795", cfg.Auth.URL)
	assert.Equal(t, "MIRANDA_AUTH_CLIENT_TOKEN_BABY_TERMINAL", cfg.Auth.TokenEnv)
	assert.Equal(t, 60*time.Second, cfg.Auth.IntrospectCacheTTL)
	assert.Equal(t, "https://127.0.0.1:8791/mcp", cfg.MedicalCard.URL)
	assert.Equal(t, 10*time.Second, cfg.MedicalCard.Timeout)
	assert.Equal(t, "info", cfg.Logging.Level)
	assert.Equal(t, "logs", cfg.Logging.Dir)
	require.Len(t, cfg.Children, 1)
	assert.Equal(t, "kid", cfg.Children[0].ID)
	assert.Equal(t, "Europe/Minsk", cfg.Children[0].Timezone)
}

func TestLoad_Banners_DefaultVitaminD(t *testing.T) {
	cfg, err := Load(writeConfig(t, validYAML))
	require.NoError(t, err)
	require.Len(t, cfg.Banners, 1)
	b := cfg.Banners[0]
	assert.Equal(t, "vitamin_d", b.ID)
	assert.True(t, b.Enabled)
	assert.Equal(t, FreqDaily, b.Frequency.Mode)
	assert.Equal(t, "08:00", b.Frequency.At)
}

func TestLoad_Banners_FileReplacesList(t *testing.T) {
	cfg, err := Load(writeConfig(t, validYAML+`
banners:
  - id: vitamin_d
    enabled: false
    type: reminder
    message: {ru: "x"}
    frequency: {mode: once}
  - id: iron
    enabled: true
    type: warning
    message: {en: "Iron drops"}
    frequency: {mode: interval, every: 6h}
`))
	require.NoError(t, err)
	require.Len(t, cfg.Banners, 2)
	assert.False(t, cfg.Banners[0].Enabled)
	assert.Equal(t, 6*time.Hour, cfg.Banners[1].Frequency.Every)

	cfg, err = Load(writeConfig(t, validYAML+"\nbanners: []\n"))
	require.NoError(t, err)
	assert.Empty(t, cfg.Banners)
}

func TestValidate_BannerRejections(t *testing.T) {
	good := BannerConfig{
		ID: "b", Enabled: true, Type: BannerInfo,
		Message:   map[string]string{"ru": "x"},
		Frequency: BannerFrequency{Mode: FreqOnce},
	}
	tests := []struct {
		name   string
		mutate func(*BannerConfig)
		want   string
	}{
		{"empty id", func(b *BannerConfig) { b.ID = "" }, "id"},
		{"bad type", func(b *BannerConfig) { b.Type = "loud" }, "type"},
		{"no message", func(b *BannerConfig) { b.Message = nil }, "message"},
		{"bad language", func(b *BannerConfig) { b.Message = map[string]string{"de": "x"} }, "language"},
		{"bad mode", func(b *BannerConfig) { b.Frequency.Mode = "weekly" }, "mode"},
		{"daily bad time", func(b *BannerConfig) { b.Frequency = BannerFrequency{Mode: FreqDaily, At: "8am"} }, "HH:MM"},
		{"interval zero", func(b *BannerConfig) { b.Frequency = BannerFrequency{Mode: FreqInterval} }, "every"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b := good
			tc.mutate(&b)
			err := validateBanners([]BannerConfig{b})
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
	assert.NoError(t, validateBanners([]BannerConfig{good}))
	assert.Error(t, validateBanners([]BannerConfig{good, good}), "duplicate id")
}

func TestLoad_LaterFileOverridesEarlier(t *testing.T) {
	first := writeConfig(t, validYAML+`
http_addr: "127.0.0.1:9000"
auth:
  introspect_cache_ttl: 30s
`)
	second := writeConfig(t, `
http_addr: "127.0.0.1:9001"
`)
	cfg, err := Load(first, second)
	require.NoError(t, err)

	assert.Equal(t, "127.0.0.1:9001", cfg.HTTPAddr)
	// A field the later file does not mention keeps the earlier file's value.
	assert.Equal(t, 30*time.Second, cfg.Auth.IntrospectCacheTTL)
}

func TestLoad_MissingFileIsSkipped(t *testing.T) {
	cfg, err := Load(filepath.Join(t.TempDir(), "absent.yaml"), writeConfig(t, validYAML))
	require.NoError(t, err)
	assert.Equal(t, "https://baby.example.com", cfg.PublicOrigin)
}

func TestLoad_ChildrenReplacedWholesale(t *testing.T) {
	first := writeConfig(t, validYAML)
	second := writeConfig(t, `
children:
  - id: "other"
    display_name: "Другой"
    birth_date: "2025-05-05"
    timezone: "UTC"
`)
	cfg, err := Load(first, second)
	require.NoError(t, err)
	require.Len(t, cfg.Children, 1)
	assert.Equal(t, "other", cfg.Children[0].ID)
}

func TestLoad_ParseError(t *testing.T) {
	_, err := Load(writeConfig(t, "children: [unclosed"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "parse")
}

func TestValidate_Rejections(t *testing.T) {
	cases := []struct {
		name    string
		yaml    string
		wantErr string
	}{
		{
			name:    "empty children",
			yaml:    `public_origin: "https://baby.example.com"`,
			wantErr: "children must not be empty",
		},
		{
			name: "empty child id",
			yaml: `
public_origin: "https://baby.example.com"
children:
  - display_name: "Малыш"
    birth_date: "2026-01-01"
    timezone: "UTC"
`,
			wantErr: "children[].id must not be empty",
		},
		{
			name: "duplicate child id",
			yaml: `
public_origin: "https://baby.example.com"
children:
  - id: "kid"
    display_name: "A"
    birth_date: "2026-01-01"
    timezone: "UTC"
  - id: "kid"
    display_name: "B"
    birth_date: "2026-01-01"
    timezone: "UTC"
`,
			wantErr: `duplicate children[].id "kid"`,
		},
		{
			name: "invalid timezone",
			yaml: `
public_origin: "https://baby.example.com"
children:
  - id: "kid"
    display_name: "Малыш"
    birth_date: "2026-01-01"
    timezone: "Mars/Olympus"
`,
			wantErr: "not a valid IANA timezone",
		},
		{
			name: "invalid birth_date",
			yaml: `
public_origin: "https://baby.example.com"
children:
  - id: "kid"
    display_name: "Малыш"
    birth_date: "01.01.2026"
    timezone: "UTC"
`,
			wantErr: "birth_date must be YYYY-MM-DD",
		},
		{
			name: "http public_origin",
			yaml: `
public_origin: "http://baby.example.com"
children:
  - id: "kid"
    display_name: "Малыш"
    birth_date: "2026-01-01"
    timezone: "UTC"
`,
			wantErr: "must be an absolute https origin",
		},
		{
			name: "public_origin with path",
			yaml: `
public_origin: "https://baby.example.com/app"
children:
  - id: "kid"
    display_name: "Малыш"
    birth_date: "2026-01-01"
    timezone: "UTC"
`,
			wantErr: "without a path",
		},
		{
			name: "bad logging level",
			yaml: validYAML + `
logging:
  level: "trace"
`,
			wantErr: "logging.level must be one of",
		},
		{
			name: "non-positive introspect ttl",
			yaml: validYAML + `
auth:
  introspect_cache_ttl: 0s
`,
			wantErr: "auth.introspect_cache_ttl must be positive",
		},
		{
			name: "non-positive card timeout",
			yaml: validYAML + `
medical_card:
  timeout: 0s
`,
			wantErr: "medical_card.timeout must be positive",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeConfig(t, tc.yaml))
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestLoad_PushDisabledByDefault(t *testing.T) {
	cfg, err := Load(writeConfig(t, validYAML))
	require.NoError(t, err)

	assert.False(t, cfg.Push.Enabled)
	assert.Equal(t, "data/push.db", cfg.Push.DBPath)
}

func TestLoad_PushEnabledNeedsSubject(t *testing.T) {
	_, err := Load(writeConfig(t, validYAML+"push:\n  enabled: true\n"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "push.subject")

	cfg, err := Load(writeConfig(t, validYAML+"push:\n  enabled: true\n  subject: \"mailto:me@example.com\"\n"))
	require.NoError(t, err)
	assert.True(t, cfg.Push.Enabled)
}

func TestLoad_AlbumDefaultsAndValidation(t *testing.T) {
	cfg, err := Load(writeConfig(t, validYAML))
	require.NoError(t, err)
	assert.True(t, cfg.Album.Enabled)
	assert.Equal(t, "data/photos", cfg.Album.Dir)
	assert.Equal(t, "data/album.db", cfg.Album.DBPath)
	assert.Equal(t, 25, cfg.Album.MaxUploadMB)

	for _, bad := range []string{"album:\n  max_upload_mb: 0\n", "album:\n  max_upload_mb: 500\n", "album:\n  dir: \"\"\n"} {
		_, err := Load(writeConfig(t, validYAML+bad))
		require.Error(t, err, bad)
		assert.Contains(t, err.Error(), "album.")
	}

	cfg, err = Load(writeConfig(t, validYAML+"album:\n  enabled: false\n  max_upload_mb: 0\n"))
	require.NoError(t, err, "a disabled album is not validated")
	assert.False(t, cfg.Album.Enabled)
}
