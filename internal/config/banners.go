package config

import (
	"fmt"
	"time"
)

// Banner types: they only change how the PWA draws the banner.
const (
	BannerReminder = "reminder"
	BannerInfo     = "info"
	BannerWarning  = "warning"
)

// Banner frequency modes: when a dismissed banner comes back.
const (
	// FreqOnce: never again after the first tap on this device.
	FreqOnce = "once"
	// FreqDaily: after the next At (local HH:MM) following the tap.
	FreqDaily = "daily"
	// FreqInterval: Every after the tap.
	FreqInterval = "interval"
)

// BannerConfig is one banner on the main screen. Banners are pure UI hints:
// the server only publishes the definitions (GET /api/session); dismissal is
// stored per device in the browser, so no baby data or state lives here (C3).
// Message maps a language (en|be|ru) to the text; the PWA picks the active
// language and falls back to ru, then en, then be.
type BannerConfig struct {
	ID        string            `yaml:"id"`
	Enabled   bool              `yaml:"enabled"`
	Type      string            `yaml:"type"`
	Icon      string            `yaml:"icon"`
	Message   map[string]string `yaml:"message"`
	Frequency BannerFrequency   `yaml:"frequency"`
}

// BannerFrequency says when a dismissed banner reappears. At is "HH:MM" in
// the viewer's local time (daily only); Every is a duration (interval only).
type BannerFrequency struct {
	Mode  string        `yaml:"mode"`
	At    string        `yaml:"at"`
	Every time.Duration `yaml:"every"`
}

// defaultBanners is the list used when no file sets banners: the daily
// vitamin D reminder. A file that sets banners replaces the list wholesale
// (yaml slices are replaced, not merged), so `banners: []` switches all off.
func defaultBanners() []BannerConfig {
	return []BannerConfig{{
		ID:      "vitamin_d",
		Enabled: true,
		Type:    BannerReminder,
		Icon:    "💧",
		Message: map[string]string{
			"ru": "Дать малышу капельку витамина D",
			"be": "Даць малому кропельку вітаміна D",
			"en": "Give the baby a drop of vitamin D",
		},
		Frequency: BannerFrequency{Mode: FreqDaily, At: "08:00"},
	}}
}

func validateBanners(banners []BannerConfig) error {
	seen := make(map[string]bool, len(banners))
	for i, b := range banners {
		if b.ID == "" {
			return fmt.Errorf("config: banners[%d].id must not be empty", i)
		}
		if seen[b.ID] {
			return fmt.Errorf("config: duplicate banners[].id %q", b.ID)
		}
		seen[b.ID] = true
		switch b.Type {
		case BannerReminder, BannerInfo, BannerWarning:
		default:
			return fmt.Errorf("config: banners[%s].type must be one of reminder|info|warning, got %q", b.ID, b.Type)
		}
		for lang, text := range b.Message {
			switch lang {
			case "en", "be", "ru":
			default:
				return fmt.Errorf("config: banners[%s].message language must be en|be|ru, got %q", b.ID, lang)
			}
			if text == "" {
				return fmt.Errorf("config: banners[%s].message.%s must not be empty", b.ID, lang)
			}
		}
		if len(b.Message) == 0 {
			return fmt.Errorf("config: banners[%s].message must have at least one language", b.ID)
		}
		switch b.Frequency.Mode {
		case FreqOnce:
		case FreqDaily:
			if _, err := time.Parse("15:04", b.Frequency.At); err != nil {
				return fmt.Errorf("config: banners[%s].frequency.at must be HH:MM, got %q", b.ID, b.Frequency.At)
			}
		case FreqInterval:
			if b.Frequency.Every <= 0 {
				return fmt.Errorf("config: banners[%s].frequency.every must be positive for mode interval", b.ID)
			}
		default:
			return fmt.Errorf("config: banners[%s].frequency.mode must be one of once|daily|interval, got %q", b.ID, b.Frequency.Mode)
		}
	}
	return nil
}
