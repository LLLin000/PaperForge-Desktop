package plugin

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"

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

// SaveConfig persists cfg atomically into `<VaultDir>/config/plugin.json` and
// shuts down the child `paperforge-core` process if the plugin is disabled.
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
	r.cfg = norm
	if !norm.Installed && r.client != nil {
		toClose = r.client
		r.client = nil
	}
	r.mu.Unlock()
	if toClose != nil {
		_ = toClose.Close()
	}
	return nil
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
		env := map[string]string{}
		if r.cfg.EasyScholarKey != "" {
			env["PAPERFORGE_EASYSCHOLAR_KEY"] = r.cfg.EasyScholarKey
		}
		if r.cfg.UnpaywallEmail != "" {
			env["PAPERFORGE_UNPAYWALL_EMAIL"] = r.cfg.UnpaywallEmail
		}
		r.client = NewCoreClient(CoreClientOptions{
			VaultDir: r.VaultDir,
			Env:      env,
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
