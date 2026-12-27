package engine

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/LLLin000/PaperForge-Desktop/internal/fuzzy"
)

// BinaryInventory reports which PaperForge companion Rust binaries were located on disk.
type BinaryInventory struct {
	DaemonPath string `json:"daemon_path,omitempty"`
	EmbedPath  string `json:"embed_path,omitempty"`
	FetchPath  string `json:"fetch_path,omitempty"`
}

// EngineHealthSnapshot summarizes the live health of all 3 channels for UI display.
type EngineHealthSnapshot struct {
	DaemonOnline bool   `json:"daemon_online"`
	EmbedOnline  bool   `json:"embed_online"`
	FetchOnline  bool   `json:"fetch_online"`
	PaperCount   int    `json:"paper_count"`
	Summary      string `json:"summary"`
}

// EvidenceResult enriches CiteSuggestion with bilingual translation excerpts
// and matched extracted figures for the Floating Notebook's "速查" evidence cards.
type EvidenceResult struct {
	CiteSuggestion
	SnippetZH      string        `json:"snippet_zh,omitempty"`
	MatchedPage    int           `json:"matched_page,omitempty"`
	MatchedSection string        `json:"matched_section,omitempty"`
	MatchedFigures []PaperFigure `json:"matched_figures,omitempty"`
}

// FetchProgressEvent represents a normalized acquisition progress update from paperforge-fetch.
type FetchProgressEvent struct {
	JobID    string  `json:"job_id,omitempty"`
	DOI      string  `json:"doi,omitempty"`
	Stage    string  `json:"stage,omitempty"`
	Progress float32 `json:"progress,omitempty"`
	Status   string  `json:"status,omitempty"`
	Message  string  `json:"message,omitempty"`
}

// DiscoverBinaries searches env overrides -> ~/.paperforge/bin -> exe sibling dir -> PATH.
func DiscoverBinaries() BinaryInventory {
	return BinaryInventory{
		DaemonPath: findBinary("PAPERFORGE_DAEMON_BIN", "paperforge-daemon"),
		EmbedPath:  findBinary("PAPERFORGE_EMBED_BIN", "paperforge-embed"),
		FetchPath:  findBinary("PAPERFORGE_FETCH_BIN", "paperforge-fetch"),
	}
}

func findBinary(envKey, baseName string) string {
	if raw := strings.TrimSpace(os.Getenv(envKey)); raw != "" {
		if info, err := os.Stat(raw); err == nil && !info.IsDir() {
			return raw
		}
	}
	exeName := baseName
	if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(exeName), ".exe") {
		exeName += ".exe"
	}

	var candidates []string
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, filepath.Join(home, ".paperforge", "bin", exeName))
	}
	if selfExe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(selfExe), exeName))
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c
		}
	}
	if p, err := exec.LookPath(exeName); err == nil {
		return p
	}
	return ""
}

// EnsureStandaloneWorkspace initializes a minimal standalone PaperForge library
// directory (paperforge.json + .paperforge/indexes + .paperforge/ocr) without
// overwriting an existing Vault configuration.
func EnsureStandaloneWorkspace(rootDir string) (WorkspacePaths, error) {
	ws := ResolveWorkspacePaths(rootDir, WorkspaceStandalone)
	if err := os.MkdirAll(filepath.Join(ws.EngineDir, "indexes"), 0o755); err != nil {
		return ws, err
	}
	if err := os.MkdirAll(ws.OCRDir, 0o755); err != nil {
		return ws, err
	}
	if _, err := os.Stat(ws.ConfigFilePath); os.IsNotExist(err) {
		cfg := map[string]any{
			"schema_version": 2,
			"workspace_mode": string(WorkspaceStandalone),
			"vault_config": map[string]any{
				"system_dir": ".paperforge",
			},
		}
		if raw, merr := json.MarshalIndent(cfg, "", "  "); merr == nil {
			_ = os.WriteFile(ws.ConfigFilePath, append(raw, '\n'), 0o600)
		}
	}
	return ResolveWorkspacePaths(rootDir, WorkspaceStandalone), nil
}

const maxCachedCards = 128

// Manager coordinates the 3 Rust engine channels, bounded PaperCard LRU cache,
// OCR/Trans bundle hydration, hybrid search fusion, and fetch SSE forwarding.
type Manager struct {
	ws   WorkspacePaths
	bins BinaryInventory

	mu         sync.RWMutex
	daemon     *DaemonClient
	embed      *EmbedClient
	fetch      *FetchClient
	papers     []PaperSummary
	byCiteKey  map[string]PaperSummary
	byZotero   map[string]PaperSummary
	cardCache  map[string]*PaperCard
	cardOrder  []string // bounded LRU eviction order (<= maxCachedCards)
	fetchAlive bool

	onLibraryUpdated func([]PaperSummary)
	onFetchProgress  func(FetchProgressEvent)
	onOCRReady       func(citeKey, zoteroKey string, figCount int, hasTrans bool)

	stopCh   chan struct{}
	stopOnce sync.Once
}

// ManagerOptions configures Manager callbacks and workspace paths.
type ManagerOptions struct {
	Workspace        WorkspacePaths
	Binaries         *BinaryInventory
	OnLibraryUpdated func([]PaperSummary)
	OnFetchProgress  func(FetchProgressEvent)
	OnOCRReady       func(citeKey, zoteroKey string, figCount int, hasTrans bool)
}

// NewManager creates an engine Manager bound to opts.Workspace.
func NewManager(opts ManagerOptions) *Manager {
	bins := DiscoverBinaries()
	if opts.Binaries != nil {
		bins = *opts.Binaries
	}
	return &Manager{
		ws:               opts.Workspace,
		bins:             bins,
		byCiteKey:        make(map[string]PaperSummary),
		byZotero:         make(map[string]PaperSummary),
		cardCache:        make(map[string]*PaperCard),
		onLibraryUpdated: opts.OnLibraryUpdated,
		onFetchProgress:  opts.OnFetchProgress,
		onOCRReady:       opts.OnOCRReady,
		stopCh:           make(chan struct{}),
	}
}

// Workspace returns the active resolved workspace paths.
func (m *Manager) Workspace() WorkspacePaths { return m.ws }

// SetClients allows injecting pre-started or mocked clients (useful for testing).
func (m *Manager) SetClients(d *DaemonClient, e *EmbedClient, f *FetchClient) {
	m.mu.Lock()
	m.daemon = d
	m.embed = e
	m.fetch = f
	m.mu.Unlock()
}

// SeedPapers loads an initial in-memory catalog (used by tests or offline snapshots).
func (m *Manager) SeedPapers(papers []PaperSummary) {
	m.mu.Lock()
	m.papers = append([]PaperSummary(nil), papers...)
	m.byCiteKey = make(map[string]PaperSummary, len(papers))
	m.byZotero = make(map[string]PaperSummary, len(papers))
	for _, p := range papers {
		if ck := p.EffectiveCiteKey(); ck != "" {
			m.byCiteKey[ck] = p
		}
		if p.ZoteroKey != "" {
			m.byZotero[p.ZoteroKey] = p
		}
	}
	m.mu.Unlock()
}

// StartAsync launches all available local Rust companion engines in background goroutines
// so desktop cold start stays under 300 ms even when binaries are absent.
func (m *Manager) StartAsync() {
	go func() {
		if m.bins.DaemonPath != "" {
			if d, err := StartDaemon(DaemonOptions{
				BinaryPath: m.bins.DaemonPath,
				VaultPath:  m.ws.RootDir,
				EnablePush: true,
				OnPush:     m.handleDaemonPush,
			}); err == nil {
				m.mu.Lock()
				m.daemon = d
				m.mu.Unlock()
				_ = m.RefreshLibrary(context.Background())
			}
		}

		if m.bins.EmbedPath != "" {
			if _, err := os.Stat(m.ws.EmbedDB); err == nil {
				if e, err := StartEmbed(EmbedOptions{
					BinaryPath: m.bins.EmbedPath,
					DBPath:     m.ws.EmbedDB,
					Provider:   "model2vec",
				}); err == nil {
					m.mu.Lock()
					m.embed = e
					m.mu.Unlock()
				}
			}
		}

		if fc, err := NewFetchClient(DefaultFetchHTTPAddr); err == nil {
			m.mu.Lock()
			m.fetch = fc
			m.mu.Unlock()
			go m.watchFetchSSE(fc)
		}
	}()
}

func (m *Manager) handleDaemonPush(ev DaemonPushEvent) {
	switch ev.Event {
	case "state.changed", "vault.delta", "storage.updated":
		m.invalidateCardCache()
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = m.RefreshLibrary(ctx)
		}()
	case "activity.settled":
		m.invalidateCardCache()
	}
}

func (m *Manager) watchFetchSSE(fc *FetchClient) {
	backoff := 3 * time.Second
	for {
		select {
		case <-m.stopCh:
			return
		default:
		}
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		_, err := fc.Health(ctx)
		cancel()
		if err != nil {
			m.mu.Lock()
			m.fetchAlive = false
			m.mu.Unlock()
			select {
			case <-m.stopCh:
				return
			case <-time.After(backoff):
				if backoff < 30*time.Second {
					backoff *= 2
				}
				continue
			}
		}

		backoff = 3 * time.Second
		m.mu.Lock()
		m.fetchAlive = true
		m.mu.Unlock()

		streamCtx, streamCancel := context.WithCancel(context.Background())
		go func() {
			select {
			case <-m.stopCh:
				streamCancel()
			case <-streamCtx.Done():
			}
		}()

		_ = fc.SubscribeEvents(streamCtx, func(ev FetchSSEEvent) {
			if m.onFetchProgress == nil {
				return
			}
			var parsed struct {
				JobID    string  `json:"job_id"`
				DOI      string  `json:"doi"`
				Stage    string  `json:"stage"`
				Status   string  `json:"status"`
				Progress float32 `json:"progress"`
				Message  string  `json:"message"`
			}
			_ = json.Unmarshal(ev.Data, &parsed)
			m.onFetchProgress(FetchProgressEvent{
				JobID:    parsed.JobID,
				DOI:      parsed.DOI,
				Stage:    parsed.Stage,
				Progress: parsed.Progress,
				Status:   parsed.Status,
				Message:  parsed.Message,
			})
		})
		streamCancel()
	}
}

// RefreshLibrary pulls the latest paper metadata list from paperforge-daemon.
func (m *Manager) RefreshLibrary(ctx context.Context) error {
	m.mu.RLock()
	d := m.daemon
	m.mu.RUnlock()
	if d == nil {
		return nil
	}
	papers, err := d.ListPapers(ctx, "", 0, 2000)
	if err != nil {
		return err
	}
	m.SeedPapers(papers)
	if m.onLibraryUpdated != nil {
		m.onLibraryUpdated(papers)
	}
	return nil
}

// Health returns a concise snapshot of all 3 channels for status strip display.
func (m *Manager) Health() EngineHealthSnapshot {
	m.mu.RLock()
	d := m.daemon != nil
	e := m.embed != nil
	f := m.fetchAlive
	count := len(m.papers)
	m.mu.RUnlock()

	var parts []string
	if d {
		parts = append(parts, "核心库在线")
	} else {
		parts = append(parts, "离线缓存模式")
	}
	if e {
		parts = append(parts, "语义检索就绪")
	}
	if f {
		parts = append(parts, "获取引擎在线")
	}
	return EngineHealthSnapshot{
		DaemonOnline: d,
		EmbedOnline:  e,
		FetchOnline:  f,
		PaperCount:   count,
		Summary:      strings.Join(parts, " · "),
	}
}

// Papers returns a snapshot copy of all cached PaperSummary rows.
func (m *Manager) Papers() []PaperSummary {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return append([]PaperSummary(nil), m.papers...)
}

// SearchEvidence executes fused fuzzy + hybrid semantic search enriched with
// PaperForge-ocr figures and PaperForge-trans bilingual EN/ZH snippets.
func (m *Manager) SearchEvidence(ctx context.Context, query string, limit int, mode string) ([]EvidenceResult, string, error) {
	if limit <= 0 {
		limit = 10
	}
	q := strings.TrimSpace(query)

	m.mu.RLock()
	papers := append([]PaperSummary(nil), m.papers...)
	byZotero := make(map[string]PaperSummary, len(m.byZotero))
	for k, v := range m.byZotero {
		byZotero[k] = v
	}
	byCite := make(map[string]PaperSummary, len(m.byCiteKey))
	for k, v := range m.byCiteKey {
		byCite[k] = v
	}
	emb := m.embed
	m.mu.RUnlock()

	results := make([]EvidenceResult, 0, limit)
	seen := make(map[string]int, limit) // cite_key -> index in results

	// 1. Sub-millisecond local fuzzy search across cite_key, title, author, journal, doi.
	ranked := fuzzy.Rank(papers, q, func(p PaperSummary) ([]string, []int) {
		return []string{p.EffectiveCiteKey(), p.Title, p.FirstAuthor, p.Journal, p.DOI}, []int{4, 3, 2, 2, 1}
	}, nil, limit)
	for _, r := range ranked {
		p := r.Item
		ck := p.EffectiveCiteKey()
		ev := EvidenceResult{
			CiteSuggestion: CiteSuggestion{
				CiteKey:      ck,
				ZoteroKey:    p.ZoteroKey,
				Title:        p.Title,
				AuthorsShort: p.AuthorsShort(),
				Year:         p.Year,
				Journal:      p.Journal,
				DOI:          p.DOI,
				Snippet:      truncateRunes(p.Abstract, 180),
				Score:        float64(r.Score),
				HasPDF:       p.HasPDF,
				OCRReady:     strings.EqualFold(p.OCRStatus, "done"),
			},
		}
		m.enrichEvidenceFromBundle(&ev, q, "")
		seen[ck] = len(results)
		results = append(results, ev)
	}

	effectiveMode := "fuzzy"
	// 2. Fuse warm paperforge-embed hybrid semantic retrieval when available.
	if emb != nil && q != "" && mode != "fuzzy" {
		if sr, err := emb.Search(ctx, q, "hybrid", limit, true); err == nil {
			effectiveMode = "hybrid"
			for _, h := range sr.Hits {
				p, found := byZotero[h.DocID]
				if !found {
					p, found = byCite[h.DocID]
				}
				ck := h.DocID
				if found {
					ck = p.EffectiveCiteKey()
				}
				page := 0
				if h.Page != nil {
					page = *h.Page
				}
				if idx, exists := seen[ck]; exists {
					// Upgrade existing fuzzy hit with semantic evidence snippet!
					if strings.TrimSpace(h.Text) != "" {
						results[idx].Snippet = truncateRunes(h.Text, 220)
					}
					if page > 0 {
						results[idx].MatchedPage = page
					}
					if h.SectionPath != "" {
						results[idx].MatchedSection = h.SectionPath
					}
					m.enrichEvidenceFromBundle(&results[idx], q, h.BlockID)
					continue
				}
				if len(results) >= limit {
					continue
				}
				ev := EvidenceResult{
					CiteSuggestion: CiteSuggestion{
						CiteKey:      ck,
						ZoteroKey:    p.ZoteroKey,
						Title:        firstNonEmpty(p.Title, ck),
						AuthorsShort: p.AuthorsShort(),
						Year:         p.Year,
						Journal:      p.Journal,
						DOI:          p.DOI,
						Snippet:      truncateRunes(h.Text, 220),
						Score:        h.Score,
						HasPDF:       p.HasPDF,
						OCRReady:     strings.EqualFold(p.OCRStatus, "done"),
					},
					MatchedPage:    page,
					MatchedSection: h.SectionPath,
				}
				m.enrichEvidenceFromBundle(&ev, q, h.BlockID)
				seen[ck] = len(results)
				results = append(results, ev)
			}
		}
	}

	return results, effectiveMode, nil
}

func (m *Manager) enrichEvidenceFromBundle(ev *EvidenceResult, query, blockID string) {
	bundleKey := firstNonEmpty(ev.ZoteroKey, ev.CiteKey)
	if bundleKey == "" || m.ws.OCRDir == "" {
		return
	}
	art := LoadBundleArtifacts(m.ws.OCRDir, bundleKey)
	if len(art.Figures) > 0 {
		maxFigs := min(3, len(art.Figures))
		ev.MatchedFigures = art.Figures[:maxFigs]
	}
	if art.HasTranslation {
		if en, zh, sec, page, ok := art.MatchBilingualSnippet(query, blockID); ok {
			if en != "" {
				ev.Snippet = truncateRunes(en, 180)
			}
			if zh != "" {
				ev.SnippetZH = truncateRunes(zh, 140)
			}
			if sec != "" && ev.MatchedSection == "" {
				ev.MatchedSection = sec
			}
			if page > 0 && ev.MatchedPage == 0 {
				ev.MatchedPage = page
			}
		}
	}
}

// GetPaperCard returns a fully hydrated PaperCard (6D research memory + OCR figures
// + extracted quantitative method params) backed by a bounded LRU cache.
func (m *Manager) GetPaperCard(ctx context.Context, citeKey string) (*PaperCard, error) {
	key := strings.TrimSpace(citeKey)
	if key == "" {
		return nil, nil
	}

	m.mu.RLock()
	if cached, ok := m.cardCache[key]; ok {
		cp := *cached
		m.mu.RUnlock()
		return &cp, nil
	}
	p, ok := m.byCiteKey[key]
	if !ok {
		p, ok = m.byZotero[key]
	}
	d := m.daemon
	m.mu.RUnlock()
	if !ok {
		return nil, nil
	}

	ck := p.EffectiveCiteKey()
	card := &PaperCard{
		CiteKey:          ck,
		ZoteroKey:        p.ZoteroKey,
		Title:            p.Title,
		Authors:          append([]string(nil), p.Authors...),
		Year:             p.Year,
		Venue:            p.Journal,
		DOI:              p.DOI,
		ImpactFactor:     p.ImpactFactor,
		JournalPartition: p.JournalPartition,
		Summary6D:        map[string]string{},
		PaperURI:         "paper://doc/" + ck,
	}
	if p.Abstract != "" {
		card.Summary6D["overview"] = p.Abstract
	}

	// Hydrate 6D living memory from paperforge-daemon when connected.
	if d != nil && p.ZoteroKey != "" {
		if facets, err := d.ReadMemoryCard(ctx, p.ZoteroKey); err == nil && len(facets) > 0 {
			for k, v := range facets {
				if strings.TrimSpace(v) != "" {
					card.Summary6D[k] = v
				}
			}
		}
	}

	// Hydrate real extracted figures/tables from OCR DocumentBundle v2.0.
	bundleKey := firstNonEmpty(p.ZoteroKey, ck)
	art := LoadBundleArtifacts(m.ws.OCRDir, bundleKey)
	if len(art.Figures) > 0 {
		card.Figures = art.Figures
	}
	if mp := ExtractMethodParams(card.Summary6D["methods_params"]); len(mp) > 0 {
		card.MethodParams = mp
	}

	m.putCardCache(ck, card)
	cp := *card
	return &cp, nil
}

// RelatedPapers queries paperforge-embed for semantically related papers.
func (m *Manager) RelatedPapers(ctx context.Context, citeKey string, limit int) ([]PaperSummary, error) {
	m.mu.RLock()
	emb := m.embed
	p, ok := m.byCiteKey[citeKey]
	if !ok {
		p = m.byZotero[citeKey]
	}
	byZ := m.byZotero
	byC := m.byCiteKey
	m.mu.RUnlock()

	if emb == nil {
		return nil, nil
	}
	docID := firstNonEmpty(p.ZoteroKey, citeKey)
	rels, err := emb.Relations(ctx, docID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]PaperSummary, 0, len(rels))
	for _, r := range rels {
		if hit, found := byZ[r.DocID]; found {
			out = append(out, hit)
		} else if hit, found := byC[r.DocID]; found {
			out = append(out, hit)
		}
	}
	return out, nil
}

// TriggerFetch submits a DOI/PMID/arXiv identifier to paperforge-fetch (:18738).
func (m *Manager) TriggerFetch(ctx context.Context, id string) error {
	m.mu.RLock()
	fc := m.fetch
	m.mu.RUnlock()
	if fc == nil {
		var err error
		fc, err = NewFetchClient(DefaultFetchHTTPAddr)
		if err != nil {
			return err
		}
	}
	_, err := fc.TriggerFetch(ctx, []string{id}, true)
	return err
}

func (m *Manager) putCardCache(key string, card *PaperCard) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.cardCache[key]; !exists {
		m.cardOrder = append(m.cardOrder, key)
		if len(m.cardOrder) > maxCachedCards {
			evict := m.cardOrder[0]
			m.cardOrder = m.cardOrder[1:]
			delete(m.cardCache, evict)
		}
	}
	m.cardCache[key] = card
}

func (m *Manager) invalidateCardCache() {
	m.mu.Lock()
	m.cardCache = make(map[string]*PaperCard)
	m.cardOrder = m.cardOrder[:0]
	m.mu.Unlock()
}

// Close shuts down background watchers and child engine processes cleanly.
func (m *Manager) Close() {
	m.stopOnce.Do(func() { close(m.stopCh) })
	m.mu.Lock()
	d := m.daemon
	e := m.embed
	m.daemon = nil
	m.embed = nil
	m.mu.Unlock()
	if e != nil {
		_ = e.Close()
	}
	if d != nil {
		_ = d.Close()
	}
}

func truncateRunes(s string, maxR int) string {
	s = strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	r := []rune(s)
	if len(r) <= maxR || maxR <= 0 {
		return s
	}
	return string(r[:maxR]) + "…"
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
