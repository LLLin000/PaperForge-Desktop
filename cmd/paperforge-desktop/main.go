// PaperForge Desktop — Native MyGo 1.0 academic reading studio & Style A
// Floating Companion Notebook powered by AsterUI, AsterLink v1 UDS IPC,
// and PaperForge's 3-channel Rust engine stack.
package main

import (
	"context"
	"flag"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/tokens"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/LLLin000/PaperForge-Desktop/internal/companion"
	"github.com/LLLin000/PaperForge-Desktop/internal/engine"
	"github.com/LLLin000/PaperForge-Desktop/internal/floatbook"
	"github.com/LLLin000/PaperForge-Desktop/internal/fuzzy"
	"github.com/LLLin000/PaperForge-Desktop/internal/studio"
	"github.com/LLLin000/PaperForge-Desktop/internal/theme"
	"github.com/LLLin000/PaperForge-Desktop/internal/uikit"
	"github.com/LLLin000/PaperForge-Desktop/pkg/asterlink"
)

const appVersion = "0.1.0"

type mygoClipboard struct{}

func (mygoClipboard) WriteText(text string) error {
	mygo.Clipboard.WriteText(text)
	return nil
}

type desktopApp struct {
	ws         engine.WorkspacePaths
	daemon     *engine.DaemonClient
	embed      *engine.EmbedClient
	fetch      *engine.FetchClient
	compSrv    *companion.Server
	dispatcher *companion.Dispatcher

	mu      sync.RWMutex
	papers  []engine.PaperSummary
	cards   map[string]*engine.PaperCard
	basket  []engine.PaperCard
	project string

	floatWin   *mygo.Window
	studioWin  *mygo.Window
	floatState *floatbook.State
	studioView *studio.State
	tray       *mygo.Tray
}

func main() {
	var (
		vaultFlag      string
		backgroundFlag bool
		hotkeyFlag     string
	)
	flag.StringVar(&vaultFlag, "vault", "", "Path to standalone library directory or shared Obsidian/AsterLab vault")
	flag.BoolVar(&backgroundFlag, "background", false, "Start silently in the system tray without opening the Main Studio")
	flag.StringVar(&hotkeyFlag, "hotkey", "Alt+Shift+P", "Global shortcut to summon/hide the Floating Companion Notebook")
	flag.Parse()

	if !mygo.App.RequestSingleInstanceLock() {
		return
	}

	rootDir := strings.TrimSpace(vaultFlag)
	if rootDir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			rootDir = filepath.Join(home, "PaperForgeLibrary")
		} else {
			rootDir = "."
		}
	}

	app := &desktopApp{
		ws:         engine.ResolveWorkspacePaths(rootDir, engine.WorkspaceStandalone),
		dispatcher: companion.NewDispatcher(mygoClipboard{}),
		cards:      make(map[string]*engine.PaperCard),
		project:    "默认课题",
	}

	mygo.App.SetName("PaperForge Desktop")
	mygo.App.SetLanguages("zh-Hans")
	mygo.App.OnWindowAllClosed(func() {
		// Resident tray app: keep engines & AsterLink IPC alive with zero open windows.
	})
	mygo.App.OnSecondInstance(func(_ []string, _ string) {
		mygo.RunOnMain(func() {
			app.toggleFloatBook(true)
		})
	})

	_ = mygo.App.RegisterURLScheme("paperforge")
	mygo.App.OnOpenURL(func(rawURL string) {
		mygo.RunOnMain(func() {
			app.handleOpenURL(rawURL)
		})
	})

	mygo.App.WhenReady(func() {
		app.startCompanionServer()
		app.startEnginesAsync()
		app.initWindows(backgroundFlag)
		app.initTray()
		if err := mygo.GlobalShortcut.Register(hotkeyFlag, func() {
			mygo.RunOnMain(func() {
				app.toggleFloatBook(true)
			})
		}); err != nil {
			log.Printf("global shortcut %q unavailable: %v", hotkeyFlag, err)
		}
	})

	if err := mygo.App.Run(); err != nil {
		log.Fatalf("paperforge-desktop exited with error: %v", err)
	}
	app.shutdown()
}

func (a *desktopApp) startCompanionServer() {
	sockPath, _ := asterlink.DefaultSocketPath()
	hsPath, _ := companion.DefaultHandshakePath()
	srv, err := companion.StartServer(companion.ServerOptions{
		SocketPath:    sockPath,
		ListenAddr:    companion.DefaultHTTPAddr,
		HandshakePath: hsPath,
		AppVersion:    appVersion,
		MCPHTTPAddr:   engine.DefaultFetchMCPAddr,
		Backend:       a,
	})
	if err != nil {
		log.Printf("companion server start failed: %v", err)
		return
	}
	a.compSrv = srv
	log.Printf("companion ready (asterlink=%s, http=%s, inspector=%v)", srv.SocketPath(), srv.Addr(), inspectorEnabled)
}

func (a *desktopApp) startEnginesAsync() {
	go func() {
		// Channel 1: resident paperforge-daemon (single writer).
		if d, err := engine.StartDaemon(engine.DaemonOptions{
			VaultPath:  a.ws.RootDir,
			EnablePush: true,
			OnPush: func(ev engine.DaemonPushEvent) {
				if ev.Event == "state.changed" || ev.Event == "vault.delta" {
					a.refreshLibraryAsync()
				}
			},
		}); err == nil {
			a.daemon = d
			a.refreshLibraryAsync()
		}

		// Channel 2: warm paperforge-embed serve --stdio (sub-2ms hybrid retrieval).
		if _, err := os.Stat(a.ws.EmbedDB); err == nil {
			if e, err := engine.StartEmbed(engine.EmbedOptions{
				DBPath:   a.ws.EmbedDB,
				Provider: "model2vec",
			}); err == nil {
				a.embed = e
			}
		}

		// Channel 3: loopback paperforge-fetch HTTP/SSE bridge (:18738).
		if fc, err := engine.NewFetchClient(engine.DefaultFetchHTTPAddr); err == nil {
			a.fetch = fc
		}
	}()
}

func (a *desktopApp) refreshLibraryAsync() {
	if a.daemon == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		papers, err := a.daemon.ListPapers(ctx, "", 0, 500)
		if err != nil {
			return
		}
		a.mu.Lock()
		a.papers = papers
		for _, p := range papers {
			key := p.EffectiveCiteKey()
			if _, exists := a.cards[key]; !exists {
				a.cards[key] = &engine.PaperCard{
					CiteKey:          key,
					ZoteroKey:        p.ZoteroKey,
					Title:            p.Title,
					Authors:          p.Authors,
					Year:             p.Year,
					Venue:            p.Journal,
					DOI:              p.DOI,
					ImpactFactor:     p.ImpactFactor,
					JournalPartition: p.JournalPartition,
					Summary6D:        map[string]string{"overview": p.Abstract},
					PaperURI:         "paper://doc/" + key,
				}
			}
		}
		a.mu.Unlock()

		mygo.RunOnMain(func() {
			if a.studioView != nil {
				a.studioView.Papers.Set(papers)
			}
		})
	}()
}

func (a *desktopApp) initWindows(startHidden bool) {
	a.floatState = floatbook.NewState(floatbook.Actions{
		OnSearch:       a.runFloatSearch,
		OnQuickFetch:   a.runQuickFetch,
		OnSelectPaper:  a.openPaperInFloat,
		OnInsertCite:   a.insertCitationToHost,
		OnCopyCite:     a.copyCitationPlain,
		OnAddToBasket:  a.addToBasket,
		OnRemoveBasket: a.removeFromBasket,
		OnExportBasket: a.exportBasket,
		OnTogglePin: func(pinned bool) {
			if a.floatWin != nil {
				a.floatWin.SetAlwaysOnTop(pinned)
			}
		},
		OnExpandStudio: func(citeKey string) {
			a.OnExpand(companion.ExpandRequest{CiteKey: citeKey})
		},
		OnHide: func() {
			if a.floatWin != nil {
				a.floatWin.Hide()
			}
		},
	})

	// Pre-create hidden Floating Companion Notebook (Vibrancy MUST be set at creation on Windows).
	a.floatWin = mygo.NewWindow(mygo.WindowOptions{
		Title:        "PaperForge 悬浮文献笔记本",
		Panel:        true,
		Hidden:       true,
		Frameless:    true,
		Transparent:  true,
		Vibrancy:     mygo.VibrancyGlass,
		CornerRadius: tokens.LightTokens().DialogRadius,
		AlwaysOnTop:  true,
		SkipTaskbar:  true,
		Width:        companion.DefaultFloatWidth,
		Height:       companion.DefaultFloatHeight,
		MinWidth:     360,
		MinHeight:    480,
		StateKey:     "floating-notebook",
		Content: ui.View(func() {
			tokens.ApplyThemes(ui.Current())
			a.floatState.View()
		}),
	})
	a.floatWin.OnClose(func(e *mygo.CloseEvent) {
		if !e.Quitting {
			e.PreventDefault()
			a.floatWin.Hide()
		}
	})
	a.floatWin.OnBlur(func() {
		if a.floatState != nil && !a.floatState.Pinned.Get() {
			a.floatWin.Hide()
		}
	})

	if !startHidden {
		a.ensureStudioWindow()
		a.studioWin.Show()
	}
}

func (a *desktopApp) ensureStudioWindow() {
	if a.studioWin != nil {
		return
	}
	a.studioView = studio.NewState(studio.Actions{
		OnSelectPaper: func(citeKey string) {
			go func() {
				card, _ := a.GetPaperCard(context.Background(), citeKey)
				mygo.RunOnMain(func() {
					a.studioView.ActiveCard.Set(card)
				})
			}()
		},
		OnSummonFloatBook: func() {
			a.toggleFloatBook(true)
		},
		OnSyncZotero: func() {
			components.PushToast(ui.Toast{Title: "已请求同步 Zotero 文献库"})
			a.refreshLibraryAsync()
		},
	})
	if a.ws.Mode == engine.WorkspaceObsidianVault {
		a.studioView.WorkspaceLabel.Set("共享 Vault 文献库")
	}

	a.studioWin = mygo.NewWindow(mygo.WindowOptions{
		Title:     "PaperForge Desktop",
		Width:     1280,
		Height:    820,
		MinWidth:  900,
		MinHeight: 600,
		StateKey:  "main-studio",
		Content: ui.View(func() {
			tokens.ApplyThemes(ui.Current())
			a.studioView.View()
		}),
	})
	a.studioWin.OnClose(func(e *mygo.CloseEvent) {
		if !e.Quitting {
			e.PreventDefault()
			a.studioWin.Hide()
		}
	})
}

func (a *desktopApp) initTray() {
	tray, err := mygo.NewTray(mygo.TrayOptions{
		ToolTip: "PaperForge Desktop",
		Menu: mygo.NewMenu([]*mygo.MenuItem{
			{
				Label: "唤出悬浮文献笔记本 (Alt+Shift+P)",
				Click: func(*mygo.MenuItem, *mygo.Window) {
					a.toggleFloatBook(true)
				},
			},
			{
				Label: "打开精读工作台主窗口",
				Click: func(*mygo.MenuItem, *mygo.Window) {
					a.ensureStudioWindow()
					a.studioWin.Show()
					a.studioWin.Focus()
				},
			},
			mygo.Separator(),
			{Role: mygo.RoleQuit},
		}),
	})
	if err != nil {
		log.Printf("tray init skipped: %v", err)
		return
	}
	a.tray = tray
}

func (a *desktopApp) toggleFloatBook(focus bool) {
	if a.floatWin == nil {
		return
	}
	if a.floatWin.IsVisible() {
		a.floatWin.Hide()
		return
	}
	if focus {
		a.floatWin.Show()
	} else {
		a.floatWin.ShowInactive()
	}
}

func (a *desktopApp) handleOpenURL(rawURL string) {
	_, req, err := companion.ParsePaperForgeURL(rawURL)
	if err != nil {
		return
	}
	a.OnSummon(req, companion.DockSnapshot{State: companion.FloatDetached})
}

func (a *desktopApp) runFloatSearch(q string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		items, _, err := a.SuggestCitations(ctx, q, 12, "auto")
		if err != nil {
			mygo.RunOnMain(func() {
				components.PushToast(ui.Toast{Title: uikit.FriendlyError(err)})
			})
			return
		}
		mygo.RunOnMain(func() {
			a.floatState.Results.Set(items)
		})
	}()
}

func (a *desktopApp) runQuickFetch(_ engine.IdentifierKind, id string) {
	if a.fetch == nil {
		components.PushToast(ui.Toast{Title: "未连接到本地 paperforge-fetch 服务，请在设置中启动获取引擎"})
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := a.fetch.TriggerFetch(ctx, []string{id}, true)
		mygo.RunOnMain(func() {
			if err != nil {
				components.PushToast(ui.Toast{Title: uikit.FriendlyError(err)})
			} else {
				components.PushToast(ui.Toast{Title: "已提交获取任务 " + id})
			}
		})
	}()
}

func (a *desktopApp) openPaperInFloat(citeKey string) {
	go func() {
		card, _ := a.GetPaperCard(context.Background(), citeKey)
		mygo.RunOnMain(func() {
			a.floatState.ActiveCard.Set(card)
			a.floatState.ActiveTab.Set(companion.TabPaper)
		})
	}()
}

func (a *desktopApp) insertCitationToHost(citeKey string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		card, _ := a.GetPaperCard(ctx, citeKey)
		if card == nil {
			return
		}
		payload := companion.BuildCitationPayload(*card, companion.FormatMarkdown)
		var peer *asterlink.Session
		var cb *companion.InsertCallback
		if a.compSrv != nil {
			peer = a.compSrv.ActiveNativePeer()
			cb = a.compSrv.ActiveCallback()
		}
		out, err := a.dispatcher.DispatchWithPeer(ctx, peer, cb, payload)
		mygo.RunOnMain(func() {
			if err != nil {
				components.PushToast(ui.Toast{Title: uikit.FriendlyError(err)})
			} else {
				components.PushToast(ui.Toast{Title: out.Notice})
			}
		})
	}()
}

func (a *desktopApp) copyCitationPlain(citeKey string) {
	a.mu.RLock()
	card := a.cards[citeKey]
	a.mu.RUnlock()
	if card == nil {
		return
	}
	payload := companion.BuildCitationPayload(*card, companion.FormatMarkdown)
	mygo.Clipboard.WriteText(payload.Markdown)
	components.PushToast(ui.Toast{Title: "已复制引文 " + payload.Markdown})
}

func (a *desktopApp) addToBasket(citeKey string) {
	a.mu.Lock()
	card := a.cards[citeKey]
	if card == nil {
		a.mu.Unlock()
		return
	}
	for _, existing := range a.basket {
		if existing.CiteKey == citeKey {
			a.mu.Unlock()
			components.PushToast(ui.Toast{Title: "该文献已在当前引文篮中"})
			return
		}
	}
	a.basket = append(a.basket, *card)
	snapshot := append([]engine.PaperCard(nil), a.basket...)
	keys := make([]string, 0, len(snapshot))
	for _, c := range snapshot {
		keys = append(keys, c.CiteKey)
	}
	proj := a.project
	a.mu.Unlock()

	a.floatState.BasketItems.Set(snapshot)
	components.PushToast(ui.Toast{Title: "已加入引文篮"})
	if a.compSrv != nil {
		a.compSrv.BroadcastEvent("basket.updated", map[string]any{
			"project_hint": proj,
			"count":        len(keys),
			"cite_keys":    keys,
		})
	}
}

func (a *desktopApp) removeFromBasket(citeKey string) {
	a.mu.Lock()
	next := make([]engine.PaperCard, 0, len(a.basket))
	for _, c := range a.basket {
		if c.CiteKey != citeKey {
			next = append(next, c)
		}
	}
	a.basket = next
	a.mu.Unlock()
	a.floatState.BasketItems.Set(next)
}

func (a *desktopApp) exportBasket(style string) {
	a.mu.RLock()
	items := append([]engine.PaperCard(nil), a.basket...)
	a.mu.RUnlock()
	out := companion.ExportBibliography(items, style)
	mygo.Clipboard.WriteText(out)
	components.PushToast(ui.Toast{Title: "已复制当前课题参考文献表"})
}

func (a *desktopApp) shutdown() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if a.compSrv != nil {
		_ = a.compSrv.Close(ctx)
	}
	if a.embed != nil {
		_ = a.embed.Close()
	}
	if a.daemon != nil {
		_ = a.daemon.Close()
	}
}

// --- companion.Backend + ThemeSyncHandler + HostContextHandler implementations ---

func (a *desktopApp) WorkArea() companion.Bounds {
	d := mygo.Screen.DisplayNearestPoint(mygo.Screen.CursorScreenPoint())
	return companion.Bounds{
		X: d.WorkArea.X,
		Y: d.WorkArea.Y,
		W: d.WorkArea.Width,
		H: d.WorkArea.Height,
	}
}

func (a *desktopApp) SuggestCitations(ctx context.Context, query string, limit int, mode string) ([]engine.CiteSuggestion, string, error) {
	a.mu.RLock()
	papers := append([]engine.PaperSummary(nil), a.papers...)
	a.mu.RUnlock()

	ranked := fuzzy.Rank(papers, query, func(p engine.PaperSummary) ([]string, []int) {
		return []string{p.EffectiveCiteKey(), p.Title, p.FirstAuthor, p.Journal, p.DOI}, []int{4, 3, 2, 2, 1}
	}, nil, limit)

	out := make([]engine.CiteSuggestion, 0, len(ranked))
	seen := make(map[string]struct{}, len(ranked))
	for _, r := range ranked {
		p := r.Item
		key := p.EffectiveCiteKey()
		seen[key] = struct{}{}
		out = append(out, engine.CiteSuggestion{
			CiteKey:      key,
			ZoteroKey:    p.ZoteroKey,
			Title:        p.Title,
			AuthorsShort: p.AuthorsShort(),
			Year:         p.Year,
			Journal:      p.Journal,
			DOI:          p.DOI,
			Score:        float64(r.Score),
			HasPDF:       p.HasPDF,
			OCRReady:     strings.EqualFold(p.OCRStatus, "done"),
		})
	}

	// Augment with warm paperforge-embed hybrid semantic retrieval when available.
	if a.embed != nil && query != "" && mode != "fuzzy" && len(out) < limit {
		if sr, err := a.embed.Search(ctx, query, "hybrid", limit, true); err == nil {
			for _, h := range sr.Hits {
				if _, dup := seen[h.DocID]; dup {
					continue
				}
				seen[h.DocID] = struct{}{}
				out = append(out, engine.CiteSuggestion{
					CiteKey: h.DocID,
					Title:   h.DocID,
					Snippet: h.Text,
					Score:   h.Score,
				})
				if len(out) >= limit {
					break
				}
			}
			return out, "hybrid", nil
		}
	}
	return out, "fuzzy", nil
}

func (a *desktopApp) GetPaperCard(ctx context.Context, citeKey string) (*engine.PaperCard, error) {
	a.mu.RLock()
	card := a.cards[citeKey]
	a.mu.RUnlock()
	if card == nil {
		return nil, nil
	}
	cp := *card
	if a.daemon != nil && cp.ZoteroKey != "" {
		if facets, err := a.daemon.ReadMemoryCard(ctx, cp.ZoteroKey); err == nil && len(facets) > 0 {
			cp.Summary6D = facets
		}
	}
	return &cp, nil
}

func (a *desktopApp) OnSummon(req companion.SummonRequest, dock companion.DockSnapshot) {
	mygo.RunOnMain(func() {
		if a.floatWin == nil {
			return
		}
		if req.Pin != nil {
			a.floatState.Pinned.Set(*req.Pin)
			a.floatWin.SetAlwaysOnTop(*req.Pin)
		}
		a.floatState.Docked.Set(dock.State == companion.FloatDocked)
		if req.Host != nil && req.Host.App != "" {
			a.floatState.HostLabel.Set("插入 " + req.Host.App)
		}
		if req.Intent != nil {
			if req.Intent.ProjectHint != "" {
				a.mu.Lock()
				a.project = req.Intent.ProjectHint
				a.mu.Unlock()
				a.floatState.BasketProj.Set(req.Intent.ProjectHint)
			}
			if req.Intent.Tab != "" {
				a.floatState.ActiveTab.Set(req.Intent.Tab)
			}
			if req.Intent.Query != "" {
				a.floatState.Query.Set(req.Intent.Query)
				a.runFloatSearch(req.Intent.Query)
			}
			if req.Intent.CiteKey != "" {
				a.openPaperInFloat(req.Intent.CiteKey)
			}
		}
		if dock.FloatBounds.W > 0 && dock.FloatBounds.H > 0 {
			a.floatWin.SetPosition(dock.FloatBounds.X, dock.FloatBounds.Y)
		}
		if strings.EqualFold(req.Focus, "active") {
			a.floatWin.Show()
		} else {
			a.floatWin.ShowInactive()
		}
	})
}

func (a *desktopApp) OnAnchor(req companion.AnchorRequest, dock companion.DockSnapshot) {
	mygo.RunOnMain(func() {
		if a.floatWin == nil {
			return
		}
		switch dock.State {
		case companion.FloatHidden:
			a.floatWin.Hide()
		case companion.FloatDocked:
			a.floatState.Docked.Set(true)
			a.floatWin.SetPosition(dock.FloatBounds.X, dock.FloatBounds.Y)
			if !a.floatWin.IsVisible() && strings.EqualFold(req.State, "restored") {
				a.floatWin.ShowInactive()
			}
		}
	})
}

func (a *desktopApp) OnHide(_ companion.DockSnapshot) {
	mygo.RunOnMain(func() {
		if a.floatWin != nil {
			a.floatWin.Hide()
		}
	})
}

func (a *desktopApp) OnExpand(req companion.ExpandRequest) {
	mygo.RunOnMain(func() {
		a.ensureStudioWindow()
		if req.CiteKey != "" {
			a.studioView.SelectedKey.Set(req.CiteKey)
			go func() {
				card, _ := a.GetPaperCard(context.Background(), req.CiteKey)
				mygo.RunOnMain(func() {
					a.studioView.ActiveCard.Set(card)
				})
			}()
		}
		a.studioWin.Show()
		a.studioWin.Focus()
	})
}

func (a *desktopApp) BasketSnapshot() (string, []string) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	keys := make([]string, 0, len(a.basket))
	for _, c := range a.basket {
		keys = append(keys, c.CiteKey)
	}
	return a.project, keys
}

// OnThemeSync synchronizes AsterUI theme & text scale on the exact same frame when
// AsterLab switches appearance over AsterLink v1 (`host.theme`).
func (a *desktopApp) OnThemeSync(ev asterlink.ThemeSyncEvent) {
	mygo.RunOnMain(func() {
		theme.ApplyLook(ev.Preset, ev.LiquidGlass, ev.TextScale)
		if a.floatWin != nil {
			a.floatWin.Update(func() {})
		}
		if a.studioWin != nil {
			a.studioWin.Update(func() {})
		}
	})
}

// OnHostContext prewarms active project basket and paper metadata in RAM.
func (a *desktopApp) OnHostContext(ev asterlink.HostContextEvent) {
	if ev.ProjectHint != "" {
		a.mu.Lock()
		a.project = ev.ProjectHint
		a.mu.Unlock()
		mygo.RunOnMain(func() {
			if a.floatState != nil {
				a.floatState.BasketProj.Set(ev.ProjectHint)
			}
		})
	}
}
