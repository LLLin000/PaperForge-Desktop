package plugin

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// PluginConfig is persisted atomically at `<VaultDir>/config/plugin.json`
// (default `~/.paperforge/config/plugin.json`) with 0600 permissions.
// Zero configuration files are ever written into the AsterLab workspace.
type PluginConfig struct {
	Installed          bool                    `json:"installed"`
	OCRBackend         string                  `json:"ocr_backend"` // "paddleocr" | "mineru" | "vlm_role"
	PaddleURL          string                  `json:"paddle_url,omitempty"`
	PaddleToken        string                  `json:"paddle_token,omitempty"`
	MineruToken        string                  `json:"mineru_token,omitempty"`
	OCRTrigger         string                  `json:"ocr_trigger"` // "demand" | "starred"
	ZoteroDir          string                  `json:"zotero_dir,omitempty"`
	ZoteroPDFMode      string                  `json:"zotero_pdf_mode"`     // "link" | "copy"
	DefaultPaperTheme  string                  `json:"default_paper_theme"` // "dark" | "sepia" | "light"
	AnnotWriteback     string                  `json:"annot_writeback"`     // "db_md" | "db_md_pdf"
	EasyScholarKey     string                  `json:"easyscholar_key,omitempty"`
	UnpaywallEmail     string                  `json:"unpaywall_email,omitempty"`
	BibExportPath      string                  `json:"bib_export_path,omitempty"`
	WorkspaceBookmarks map[string]ViewBookmark `json:"workspace_bookmarks,omitempty"`
}

// DefaultVaultDir returns the canonical standalone PaperForge vault root
// (`PAPERFORGE_VAULT_DIR` or `~/.paperforge`).
func DefaultVaultDir() string {
	if raw := strings.TrimSpace(os.Getenv("PAPERFORGE_VAULT_DIR")); raw != "" {
		return raw
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return filepath.Join(home, ".paperforge")
	}
	return ".paperforge"
}

// ConfigPath returns `<vaultDir>/config/plugin.json`.
func ConfigPath(vaultDir string) string {
	base := strings.TrimSpace(vaultDir)
	if base == "" {
		base = DefaultVaultDir()
	}
	return filepath.Join(base, "config", "plugin.json")
}

// NotesDir returns `<vaultDir>/notes`.
func NotesDir(vaultDir string) string {
	base := strings.TrimSpace(vaultDir)
	if base == "" {
		base = DefaultVaultDir()
	}
	return filepath.Join(base, "notes")
}

// DefaultConfig returns sensible, calm defaults (dormant until explicitly enabled).
func DefaultConfig() PluginConfig {
	return PluginConfig{
		Installed:          false,
		OCRBackend:         "paddleocr",
		OCRTrigger:         "demand",
		ZoteroPDFMode:      "link",
		DefaultPaperTheme:  "dark",
		AnnotWriteback:     "db_md",
		WorkspaceBookmarks: map[string]ViewBookmark{},
	}
}

// Normalize fills empty fields with canonical defaults and clones mutable maps.
func (c PluginConfig) Normalize() PluginConfig {
	out := c
	switch strings.ToLower(strings.TrimSpace(out.OCRBackend)) {
	case "mineru":
		out.OCRBackend = "mineru"
	case "vlm_role":
		out.OCRBackend = "vlm_role"
	default:
		out.OCRBackend = "paddleocr"
	}
	switch strings.ToLower(strings.TrimSpace(out.OCRTrigger)) {
	case "starred":
		out.OCRTrigger = "starred"
	default:
		out.OCRTrigger = "demand"
	}
	switch strings.ToLower(strings.TrimSpace(out.ZoteroPDFMode)) {
	case "copy":
		out.ZoteroPDFMode = "copy"
	default:
		out.ZoteroPDFMode = "link"
	}
	switch strings.ToLower(strings.TrimSpace(out.DefaultPaperTheme)) {
	case "light":
		out.DefaultPaperTheme = "light"
	case "sepia":
		out.DefaultPaperTheme = "sepia"
	default:
		out.DefaultPaperTheme = "dark"
	}
	switch strings.ToLower(strings.TrimSpace(out.AnnotWriteback)) {
	case "db_md_pdf":
		out.AnnotWriteback = "db_md_pdf"
	default:
		out.AnnotWriteback = "db_md"
	}
	if out.WorkspaceBookmarks == nil {
		out.WorkspaceBookmarks = map[string]ViewBookmark{}
	} else {
		cloned := make(map[string]ViewBookmark, len(out.WorkspaceBookmarks))
		for k, v := range out.WorkspaceBookmarks {
			cloned[k] = v
		}
		out.WorkspaceBookmarks = cloned
	}
	return out
}

// OCRConfigured honestly reports whether the active OCR backend has credentials
// or a bound host OMP `ocr` role. Never reports fake-green.
func (c PluginConfig) OCRConfigured(resolveRole func(role string) string) bool {
	switch strings.ToLower(strings.TrimSpace(c.OCRBackend)) {
	case "mineru":
		return strings.TrimSpace(c.MineruToken) != "" ||
			strings.TrimSpace(os.Getenv("PAPERFORGE_MINERU_TOKEN")) != ""
	case "vlm_role":
		if resolveRole != nil && strings.TrimSpace(resolveRole("ocr")) != "" {
			return true
		}
		return false
	default: // paddleocr
		hasURL := strings.TrimSpace(c.PaddleURL) != "" || strings.TrimSpace(os.Getenv("PAPERFORGE_PADDLE_URL")) != ""
		hasTok := strings.TrimSpace(c.PaddleToken) != "" || strings.TrimSpace(os.Getenv("PAPERFORGE_PADDLE_TOKEN")) != ""
		return hasURL && hasTok
	}
}

// RedactedCopy masks secret fields before logging or diagnostics.
func (c PluginConfig) RedactedCopy() PluginConfig {
	out := c.Normalize()
	if out.PaddleToken != "" {
		out.PaddleToken = "[REDACTED]"
	}
	if out.MineruToken != "" {
		out.MineruToken = "[REDACTED]"
	}
	if out.EasyScholarKey != "" {
		out.EasyScholarKey = "[REDACTED]"
	}
	return out
}

// LoadConfig reads `<vaultDir>/config/plugin.json` without creating any files.
// Missing config cleanly returns DefaultConfig().
func LoadConfig(vaultDir string) (PluginConfig, error) {
	path := ConfigPath(vaultDir)
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return DefaultConfig(), nil
		}
		return DefaultConfig(), err
	}
	cfg := DefaultConfig()
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return DefaultConfig(), err
	}
	return cfg.Normalize(), nil
}

// SaveConfig writes `<vaultDir>/config/plugin.json` atomically with mode 0600
// so API tokens never leak to group/other users or AsterLab workspaces.
func SaveConfig(vaultDir string, cfg PluginConfig) error {
	norm := cfg.Normalize()
	path := ConfigPath(vaultDir)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(norm, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	tmpFile, err := os.CreateTemp(dir, "plugin.json.*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmpFile.Chmod(0o600); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
