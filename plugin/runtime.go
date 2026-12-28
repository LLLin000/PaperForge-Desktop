package plugin

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/egoist/mygo"
)

// Runtime coordinates the standalone PaperForge vault, persistent PluginConfig,
// lazy CoreClient lifecycle, and host OS fallbacks. When Installed is false,
// Runtime stays completely dormant (zero goroutines, zero child processes).
type Runtime struct {
	VaultDir string
	Host     HostCallbacks

	mu     sync.Mutex
	cfg    PluginConfig
	client *CoreClient
}

// NewRuntime creates a dormant-by-default Runtime bound to vaultDir (defaults to `~/.paperforge`).
func NewRuntime(vaultDir string, host HostCallbacks) *Runtime {
	dir := strings.TrimSpace(vaultDir)
	if dir == "" {
		dir = DefaultVaultDir()
	}
	cfg, _ := LoadConfig(dir)
	return &Runtime{
		VaultDir: dir,
		Host:     host,
		cfg:      cfg.Normalize(),
	}
}

// Config returns a normalized snapshot of the current PluginConfig.
func (r *Runtime) Config() PluginConfig {
	if r == nil {
		return DefaultConfig()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cfg.Normalize()
}

// SaveConfig persists cfg atomically into `<VaultDir>/config/plugin.json`.
// Shuts down the child `paperforge-core` process when disabled OR when
// environment-injected credentials change so the next call transparently
// respawns `paperforge-core` with updated credentials.
func (r *Runtime) SaveConfig(cfg PluginConfig) error {
	if r == nil {
		return nil
	}
	norm := cfg.Normalize()
	if err := SaveConfig(r.VaultDir, norm); err != nil {
		return err
	}
	var toClose *CoreClient
	r.mu.Lock()
	prev := r.cfg
	r.cfg = norm
	if r.client != nil && (!norm.Installed || coreEnvChanged(prev, norm)) {
		toClose = r.client
		r.client = nil
	}
	r.mu.Unlock()
	if toClose != nil {
		_ = toClose.Close()
	}
	return nil
}

// RestartCore cleanly closes any running `paperforge-core` child process so the
// next Client() request respawns it with the latest config environment.
func (r *Runtime) RestartCore() error {
	return r.Close()
}

func coreEnvChanged(a, b PluginConfig) bool {
	return strings.TrimSpace(a.EasyScholarKey) != strings.TrimSpace(b.EasyScholarKey) ||
		strings.TrimSpace(a.UnpaywallEmail) != strings.TrimSpace(b.UnpaywallEmail) ||
		strings.TrimSpace(a.PaddleURL) != strings.TrimSpace(b.PaddleURL) ||
		strings.TrimSpace(a.PaddleToken) != strings.TrimSpace(b.PaddleToken) ||
		strings.TrimSpace(a.MineruToken) != strings.TrimSpace(b.MineruToken)
}

func buildCoreEnv(cfg PluginConfig) map[string]string {
	env := map[string]string{}
	if v := strings.TrimSpace(cfg.EasyScholarKey); v != "" {
		env["PAPERFORGE_EASYSCHOLAR_KEY"] = v
	}
	if v := strings.TrimSpace(cfg.UnpaywallEmail); v != "" {
		env["PAPERFORGE_UNPAYWALL_EMAIL"] = v
	}
	if v := strings.TrimSpace(cfg.PaddleURL); v != "" {
		env["PAPERFORGE_PADDLE_URL"] = v
		env["PADDLEOCR_JOB_URL"] = v
	}
	if v := strings.TrimSpace(cfg.PaddleToken); v != "" {
		env["PAPERFORGE_PADDLE_TOKEN"] = v
		env["PADDLEOCR_ACCESS_TOKEN"] = v
	}
	if v := strings.TrimSpace(cfg.MineruToken); v != "" {
		env["PAPERFORGE_MINERU_TOKEN"] = v
		env["MINERU_API_KEY"] = v
	}
	return env
}

// Client returns the lazy CoreClient ONLY when Installed is true; otherwise nil.
func (r *Runtime) Client() *CoreClient {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.cfg.Installed {
		return nil
	}
	if r.client == nil {
		r.client = NewCoreClient(CoreClientOptions{
			VaultDir: r.VaultDir,
			Env:      buildCoreEnv(r.cfg),
		})
	}
	return r.client
}

// Close shuts down any running `paperforge-core` child process cleanly.
func (r *Runtime) Close() error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	cl := r.client
	r.client = nil
	r.mu.Unlock()
	if cl != nil {
		return cl.Close()
	}
	return nil
}

// NotePathFor returns `<VaultDir>/notes/<citekey>.md`.
func (r *Runtime) NotePathFor(p Paper) string {
	dir := DefaultVaultDir()
	if r != nil && strings.TrimSpace(r.VaultDir) != "" {
		dir = r.VaultDir
	}
	return filepath.Join(NotesDir(dir), p.NoteFilename())
}

// ReadLocalNote reads `<VaultDir>/notes/<citekey>.md` when the backend isn't running.
func (r *Runtime) ReadLocalNote(p Paper) PaperNote {
	path := r.NotePathFor(p)
	raw, err := os.ReadFile(path)
	if err != nil {
		return PaperNote{
			PaperID: p.ID,
			CiteKey: p.EffectiveCiteKey(),
			Path:    path,
			Exists:  false,
		}
	}
	return PaperNote{
		PaperID: p.ID,
		CiteKey: p.EffectiveCiteKey(),
		Path:    path,
		Content: string(raw),
		Exists:  true,
	}
}

// WriteLocalNote atomically persists pure-Markdown note content to `<VaultDir>/notes/<citekey>.md`.
func (r *Runtime) WriteLocalNote(p Paper, content string) (PaperNote, error) {
	path := r.NotePathFor(p)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return PaperNote{}, err
	}
	tmp, err := os.CreateTemp(dir, ".note-*.tmp")
	if err != nil {
		return PaperNote{}, err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.WriteString(content); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return PaperNote{}, err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return PaperNote{}, err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return PaperNote{}, err
	}
	return PaperNote{
		PaperID: p.ID,
		CiteKey: p.EffectiveCiteKey(),
		Path:    path,
		Content: content,
		Exists:  true,
	}, nil
}

// OpenSystemPath opens a file path or URL via Host.OpenSystemPath or MyGo Shell fallback.
func (r *Runtime) OpenSystemPath(pathOrURL string) {
	target := strings.TrimSpace(pathOrURL)
	if target == "" {
		return
	}
	if r != nil && r.Host.OpenSystemPath != nil {
		r.Host.OpenSystemPath(target)
		return
	}
	if testing.Testing() {
		return
	}
	lower := strings.ToLower(target)
	if strings.HasPrefix(lower, "http://") ||
		strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "zotero://") ||
		strings.HasPrefix(lower, "paper://") {
		_ = mygo.Shell.OpenExternal(target)
		return
	}
	_ = mygo.Shell.OpenPath(target)
}

// CopyText copies text to the OS clipboard when running inside a live MyGo app
// (safely no-ops during headless unit tests).
func CopyText(text string) {
	if testing.Testing() {
		return
	}
	defer func() { _ = recover() }()
	mygo.Clipboard.WriteText(text)
}

// RenderPDFBytes fetches a PNG page via `pdf.render_page` when live `paperforge-core` is available.
func (r *Runtime) RenderPDFBytes(ctx context.Context, pdfPath string, page int, paperTheme string) ([]byte, int, error) {
	cl := r.Client()
	if cl == nil || !cl.Available() {
		return nil, 0, errors.New("paperforge-core unavailable")
	}
	res, err := cl.PDFRenderPage(ctx, pdfPath, page, 1200, paperTheme)
	if err != nil {
		return nil, 0, err
	}
	if strings.TrimSpace(res.PNGBase64) == "" {
		return nil, res.PageCount, nil
	}
	raw, err := base64.StdEncoding.DecodeString(res.PNGBase64)
	if err != nil {
		return nil, res.PageCount, err
	}
	return raw, res.PageCount, nil
}
