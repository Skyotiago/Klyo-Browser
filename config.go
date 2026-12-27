package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const (
	defaultAppName       = "Klyo Browser"
	defaultHomeURL       = "https://duckduckgo.com/lite"
	defaultNewTabURL     = "https://lite.duckduckgo.com/lite"
	defaultSearchURLTmpl = "https://duckduckgo.com/lite/?q=%s"

	// TabModeLight uses a single WebView with logical in-memory tabs (lowest RAM).
	TabModeLight = "light"
	// TabModeReal uses one live WebKitWebView per tab inside a GtkStack (Linux/GTK3).
	TabModeReal = "real"

	// LangPT is Portuguese UI language.
	LangPT = "pt"
	// LangEN is English UI language.
	LangEN = "en"
)

// Config holds the runtime configuration for Klyo Browser.
// History is never persisted to disk. Settings are also kept in memory by default
// and only written to JSON if the user explicitly enables SaveSettings.
type Config struct {
	AppName           string
	HomeURL           string
	NewTabURL         string
	SearchURLTemplate string
	TabMode           string
	Language          string
	SaveSettings      bool
	PersistHistory    bool
	WindowWidth       int
	WindowHeight      int
	MinWidth          int
	MinHeight         int
	ToolbarHeight     int
	Debug             bool
}

type persistedSettings struct {
	TabMode      string `json:"tabMode"`
	Language     string `json:"language"`
	SaveSettings bool   `json:"saveSettings"`
}

// DefaultConfig returns the default privacy-first browser configuration.
func DefaultConfig() Config {
	debug := strings.EqualFold(os.Getenv("VELO_DEBUG"), "1") ||
		strings.EqualFold(os.Getenv("VELO_DEBUG"), "true")

	return Config{
		AppName:           defaultAppName,
		HomeURL:           defaultHomeURL,
		NewTabURL:         defaultNewTabURL,
		SearchURLTemplate: defaultSearchURLTmpl,
		TabMode:           TabModeLight,
		Language:          LangPT,
		SaveSettings:      false,
		PersistHistory:    false,
		WindowWidth:       1200,
		WindowHeight:      800,
		MinWidth:          480,
		MinHeight:         320,
		ToolbarHeight:     72,
		Debug:             debug,
	}
}

// NormalizeTabMode clamps arbitrary strings to a valid tab mode constant.
func NormalizeTabMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case TabModeReal:
		return TabModeReal
	default:
		return TabModeLight
	}
}

// NormalizeLanguage clamps arbitrary strings to "pt" or "en".
func NormalizeLanguage(lang string) string {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case LangEN:
		return LangEN
	default:
		return LangPT
	}
}

// SettingsPath returns the optional JSON settings file location.
func SettingsPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "klyo-browser", "settings.json"), nil
}

// LoadSettings reads optional settings from disk if present and enabled.
// Missing or invalid files are silently ignored so defaults stay intact.
func LoadSettings(cfg *Config) {
	if cfg == nil {
		return
	}
	path, err := SettingsPath()
	if err != nil {
		return
	}
	loadSettingsFromPath(cfg, path)
}

func loadSettingsFromPath(cfg *Config, path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var s persistedSettings
	if err := json.Unmarshal(data, &s); err != nil {
		return
	}
	if !s.SaveSettings {
		return
	}
	cfg.TabMode = NormalizeTabMode(s.TabMode)
	if s.Language != "" {
		cfg.Language = NormalizeLanguage(s.Language)
	}
	cfg.SaveSettings = true
}

// ApplySettingsPersistence writes settings to JSON when SaveSettings is enabled,
// or removes any previously saved file when SaveSettings is disabled.
func ApplySettingsPersistence(cfg Config) error {
	path, err := SettingsPath()
	if err != nil {
		return err
	}
	return applySettingsPersistenceAt(cfg, path)
}

func applySettingsPersistenceAt(cfg Config, path string) error {
	if !cfg.SaveSettings {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	payload, err := json.MarshalIndent(persistedSettings{
		TabMode:      NormalizeTabMode(cfg.TabMode),
		Language:     NormalizeLanguage(cfg.Language),
		SaveSettings: true,
	}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, payload, 0o600)
}
