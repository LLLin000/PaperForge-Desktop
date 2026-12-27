// PaperForge Desktop — Native MyGo 1.0 academic reading studio & Style A
// Floating Companion Notebook powered by AsterUI, AsterLink v1 UDS IPC,
// and PaperForge's 3-channel Rust engine stack.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	asterlink "github.com/LLLin000/AsterLink"
	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/tokens"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/LLLin000/PaperForge-Desktop/internal/companion"
	"github.com/LLLin000/PaperForge-Desktop/internal/engine"
	"github.com/LLLin000/PaperForge-Desktop/internal/floatbook"
	"github.com/LLLin000/PaperForge-Desktop/internal/studio"
	"github.com/LLLin000/PaperForge-Desktop/internal/theme"
	"github.com/LLLin000/PaperForge-Desktop/internal/uikit"
	"github.com/LLLin000/PaperForge-Desktop/internal/winprobe"
)

const appVersion = "0.1.0"

type mygoClipboard struct{}

func (mygoClipboard) WriteText(text string) error {
	mygo.Clipboard.WriteText(text)
	return nil
}

type desktopApp struct {
	ws         engine.WorkspacePaths
	mgr        *engine.Manager
	compSrv    *companion.Server
	dispatcher *companion.Dispatcher

	mu              sync.RWMutex
	basket          []engine.PaperCard
	project         string
	preferredFormat companion.InsertFormat
	nativeHostApp   string
	presetIdx       int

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

	ws, err := engine.EnsureStandaloneWorkspace(rootDir)
	if err != nil {
		log.Printf("workspace init notice: %v", err)
		ws = engine.ResolveWorkspacePaths(rootDir, engine.WorkspaceStandalone)
	}

	app := &desktopApp{
		ws:              ws,
		dispatcher:      companion.NewDispatcher(mygoClipboard{}),
		project:         "默认课题",
		preferredFormat: companion.FormatMarkdown,
	}

	app.mgr = engine.NewManager(engine.ManagerOptions{
		Workspace:        ws,
		OnLibraryUpdated: app.handleLibraryUpdated,
		OnFetchProgress:  app.handleFetchProgress,
		OnOCRReady:       app.handleOCRReady,
	})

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
		app.initWindows(backgroundFlag)
		app.initTray()
		app.mgr.StartAsync()
		app.syncEngineStatusStrip()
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
	sockPath, _ := asterlink.DefaultPaperForgeSocketPath()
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

func (a *desktopApp) handleLibraryUpdated(papers []engine.PaperSummary) {
	health := a.mgr.Health()
	mygo.RunOnMain(func() {
		if a.studioView != nil {
			a.studioView.Papers.Set(papers)
		}
		if a.floatState != nil {
			statusText := health.Summary
			if health.PaperCount > 0 {
				statusText = fmt.Sprintf("%s · %d 篇", health.Summary, health.PaperCount)
			}
			a.floatState.EngineStatus.Set(statusText)
			// Re-run current search quietly so newly synced papers surface immediately.
			q := strings.TrimSpace(a.floatState.Query.Peek())
			a.runFloatSearch(q)
		}
	})
}

func (a *desktopApp) handleFetchProgress(ev engine.FetchProgressEvent) {
	if a.compSrv != nil {
		a.compSrv.BroadcastEvent(asterlink.TopicFetchProgress, ev)
	}
	mygo.RunOnMain(func() {
		if a.floatState == nil {
			return
		}
		switch strings.ToLower(strings.TrimSpace(ev.Status)) {
		case "done", "completed", "failed", "error":
			a.floatState.FetchStatus.Set("")
			a.floatState.FetchProgress.Set(0)
			if strings.EqualFold(ev.Status, "done") || strings.EqualFold(ev.Status, "completed") {
				components.PushToast(ui.Toast{Title: "文献获取完成 " + ev.DOI})
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					_ = a.mgr.RefreshLibrary(ctx)
				}()
			}
		default:
			label := ev.Stage
			if label == "" {
				label = "正在获取文献"
			}
			if ev.DOI != "" {
				label = label + " · " + ev.DOI
			}
			a.floatState.FetchStatus.Set(label)
			a.floatState.FetchProgress.Set(ev.Progress)
		}
	})
}

func (a *desktopApp) handleOCRReady(citeKey, zoteroKey string, figCount int, hasTrans bool) {
	if a.compSrv != nil {
		a.compSrv.BroadcastEvent(asterlink.TopicOCRReady, map[string]any{
			"cite_key":        citeKey,
			"zotero_key":      zoteroKey,
			"figure_count":    figCount,
			"has_translation": hasTrans,
		})
	}
}

func (a *desktopApp) syncEngineStatusStrip() {
	if a.floatState == nil || a.mgr == nil {
		return
	}
	health := a.mgr.Health()
	statusText := health.Summary
	if health.PaperCount > 0 {
		statusText = fmt.Sprintf("%s · %d 篇", health.Summary, health.PaperCount)
	}
	a.floatState.EngineStatus.Set(statusText)
}

func (a *desktopApp) initWindows(startHidden bool) {
	a.floatState = floatbook.NewState(floatbook.Actions{
		OnSearch:       a.runFloatSearch,
		OnQuickFetch:   a.runQuickFetch,
		OnSelectPaper:  a.openPaperInFloat,
		OnInsertCite:   a.insertCitationToHost,
		OnCopyCite:     a.copyCitationWithFormat,
		OnCopyPaperURI: a.copyPaperURI,
		OnInsertFigure: a.insertFigureToHost,
		OnCopyFigure:   a.copyFigureProvenance,
		OnAddToBasket:  a.addToBasket,
		OnRemoveBasket: a.removeFromBasket,
		OnMoveBasket:   a.moveBasketItem,
		OnClearBasket:  a.clearBasket,
		OnExportBasket: a.exportBasket,
		OnTogglePin: func(pinned bool) {
			if a.floatWin != nil {
				a.floatWin.SetAlwaysOnTop(pinned)
			}
		},
		OnExpandStudio: func(citeKey string) {
			a.OnExpand(companion.ExpandRequest{CiteKey: citeKey})
		},
		OnCycleTheme: a.cycleThemePreset,
		OnHide:       a.hideFloatBook,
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
			a.hideFloatBook()
		}
	})
	a.floatWin.OnBlur(func() {
		if a.floatState != nil && !a.floatState.Pinned.Peek() {
			a.hideFloatBook()
		}
	})

	if !startHidden {
		a.ensureStudioWindow()
		a.studioWin.Show()
	}
}

func (a *desktopApp) hideFloatBook() {
	if a.floatWin != nil {
		a.floatWin.Hide()
	}
	if a.floatState != nil {
		a.floatState.ReleaseTransientCaches()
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
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				_ = a.mgr.RefreshLibrary(ctx)
			}()
		},
	})
	if a.ws.Mode == engine.WorkspaceObsidianVault {
		a.studioView.WorkspaceLabel.Set("共享 Vault 文献库")
	}
	if papers := a.mgr.Papers(); len(papers) > 0 {
		a.studioView.Papers.Set(papers)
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
		a.hideFloatBook()
		return
	}

	// Probe OS foreground window so non-plugin apps (Word/WPS/Overleaf/VS Code)
	// get automatic magnetic edge-docking and host-aware citation formatting.
	fg := winprobe.ProbeForeground()
	a.mu.Lock()
	nativeApp := a.nativeHostApp
	if nativeApp == "" {
		a.preferredFormat = fg.InferFormat()
	}
	a.mu.Unlock()

	if a.floatState != nil {
		a.floatState.HostLabel.Set(fg.HostLabel(nativeApp != "", nativeApp))
	}
	if fg.Supported && fg.Bounds.W > 0 && fg.Bounds.H > 0 && nativeApp == "" {
		dockBounds := companion.ComputeDockedBounds(
			fg.Bounds,
			companion.DefaultFloatWidth,
			companion.DefaultFloatHeight,
			companion.DockEdgeRight,
			companion.DockPolicyOutsideOrInner,
			a.WorkArea(),
		)
		a.floatWin.SetPosition(dockBounds.X, dockBounds.Y)
		if a.floatState != nil {
			a.floatState.Docked.Set(true)
		}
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
		items, _, err := a.mgr.SearchEvidence(ctx, q, 12, "auto")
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
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err := a.mgr.TriggerFetch(ctx, id)
		mygo.RunOnMain(func() {
			if err != nil {
				components.PushToast(ui.Toast{Title: uikit.FriendlyError(err)})
			} else {
				a.floatState.FetchStatus.Set("已提交获取 · " + id)
				components.PushToast(ui.Toast{Title: "已提交获取任务 " + id})
			}
		})
	}()
}

func (a *desktopApp) openPaperInFloat(citeKey string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		card, _ := a.mgr.GetPaperCard(ctx, citeKey)
		rels, _ := a.mgr.RelatedPapers(ctx, citeKey, 4)
		mygo.RunOnMain(func() {
			a.floatState.ActiveCard.Set(card)
			a.floatState.Related.Set(rels)
			a.floatState.ActiveTab.Set(companion.TabPaper)
		})
	}()
}

func (a *desktopApp) activeFormat() companion.InsertFormat {
	a.mu.RLock()
	f := a.preferredFormat
	a.mu.RUnlock()
	if f == "" {
		return companion.FormatMarkdown
	}
	return f
}

func (a *desktopApp) dispatchToHost(ctx context.Context, payload companion.InsertPayload) {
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
}

func (a *desktopApp) insertCitationToHost(citeKey string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		card, _ := a.mgr.GetPaperCard(ctx, citeKey)
		if card == nil {
			return
		}
		payload := companion.BuildCitationPayload(*card, a.activeFormat())
		a.dispatchToHost(ctx, payload)
	}()
}

func (a *desktopApp) copyCitationWithFormat(citeKey string, format companion.InsertFormat) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		card, _ := a.mgr.GetPaperCard(ctx, citeKey)
		if card == nil {
			return
		}
		payload := companion.BuildCitationPayload(*card, format)
		text := companion.TextForFormat(payload, format)
		mygo.RunOnMain(func() {
			mygo.Clipboard.WriteText(text)
			components.PushToast(ui.Toast{Title: "已复制引文 " + text})
		})
	}()
}

func (a *desktopApp) copyPaperURI(citeKey string) {
	uri := "paper://doc/" + strings.TrimSpace(citeKey)
	mygo.Clipboard.WriteText(uri)
	components.PushToast(ui.Toast{Title: "已复制溯源链接 " + uri})
}

func (a *desktopApp) insertFigureToHost(citeKey string, fig engine.PaperFigure) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		card, _ := a.mgr.GetPaperCard(ctx, citeKey)
		doi := ""
		if card != nil {
			doi = card.DOI
		}
		uri := fmt.Sprintf("paper://doc/%s/figure/%s", citeKey, fig.ID)
		lbl := fig.Label
		if lbl == "" {
			lbl = fig.ID
		}
		imgPath := fig.FullPath
		if imgPath == "" {
			imgPath = fig.ThumbPath
		}
		md := fmt.Sprintf("> **%s**（[@%s]，p.%d）：%s\n> 溯源：`%s`", lbl, citeKey, fig.Page, fig.Caption, uri)
		payload := companion.InsertPayload{
			Kind:            companion.InsertFigureCard,
			CiteKey:         citeKey,
			PreferredFormat: a.activeFormat(),
			Markdown:        md,
			LaTeX:           fmt.Sprintf("%% %s (%s, p.%d)\n%s", lbl, citeKey, fig.Page, fig.Caption),
			Plain:           fmt.Sprintf("%s (%s, p.%d): %s [%s]", lbl, citeKey, fig.Page, fig.Caption, uri),
			Figure: &companion.FigurePayload{
				ID:      fig.ID,
				Label:   lbl,
				Caption: fig.Caption,
				AbsPath: imgPath,
			},
			Provenance: &companion.ProvenancePayload{
				DOI:      doi,
				PaperURI: uri,
			},
		}
		a.dispatchToHost(ctx, payload)
	}()
}

func (a *desktopApp) copyFigureProvenance(citeKey string, fig engine.PaperFigure) {
	uri := fmt.Sprintf("paper://doc/%s/figure/%s", citeKey, fig.ID)
	lbl := fig.Label
	if lbl == "" {
		lbl = fig.ID
	}
	text := fmt.Sprintf("%s（[@%s]，p.%d）：%s\n%s", lbl, citeKey, fig.Page, fig.Caption, uri)
	mygo.Clipboard.WriteText(text)
	components.PushToast(ui.Toast{Title: "已复制图表溯源信息"})
}

func (a *desktopApp) addToBasket(citeKey string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		card, _ := a.mgr.GetPaperCard(ctx, citeKey)
		if card == nil {
			return
		}
		a.mu.Lock()
		for _, existing := range a.basket {
			if existing.CiteKey == card.CiteKey {
				a.mu.Unlock()
				mygo.RunOnMain(func() {
					components.PushToast(ui.Toast{Title: "该文献已在当前引文篮中"})
				})
				return
			}
		}
		a.basket = append(a.basket, *card)
		snapshot := append([]engine.PaperCard(nil), a.basket...)
		proj := a.project
		a.mu.Unlock()

		a.publishBasketUpdate(proj, snapshot, "已加入引文篮")
	}()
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
	proj := a.project
	a.mu.Unlock()
	a.publishBasketUpdate(proj, next, "")
}

func (a *desktopApp) moveBasketItem(citeKey string, delta int) {
	a.mu.Lock()
	idx := -1
	for i, c := range a.basket {
		if c.CiteKey == citeKey {
			idx = i
			break
		}
	}
	if idx < 0 {
		a.mu.Unlock()
		return
	}
	target := idx + delta
	if target < 0 || target >= len(a.basket) {
		a.mu.Unlock()
		return
	}
	a.basket[idx], a.basket[target] = a.basket[target], a.basket[idx]
	snapshot := append([]engine.PaperCard(nil), a.basket...)
	proj := a.project
	a.mu.Unlock()
	a.publishBasketUpdate(proj, snapshot, "")
}

func (a *desktopApp) clearBasket() {
	a.mu.Lock()
	a.basket = nil
	proj := a.project
	a.mu.Unlock()
	a.publishBasketUpdate(proj, nil, "已清空当前引文篮")
}

func (a *desktopApp) publishBasketUpdate(proj string, snapshot []engine.PaperCard, toast string) {
	keys := make([]string, 0, len(snapshot))
	for _, c := range snapshot {
		keys = append(keys, c.CiteKey)
	}
	mygo.RunOnMain(func() {
		if a.floatState != nil {
			a.floatState.BasketItems.Set(snapshot)
		}
		if toast != "" {
			components.PushToast(ui.Toast{Title: toast})
		}
	})
	if a.compSrv != nil {
		a.compSrv.BroadcastEvent(asterlink.TopicBasketUpdated, map[string]any{
			"project_hint": proj,
			"count":        len(keys),
			"cite_keys":    keys,
		})
	}
}

func (a *desktopApp) exportBasket(style string) {
	a.mu.RLock()
	items := append([]engine.PaperCard(nil), a.basket...)
	a.mu.RUnlock()
	if len(items) == 0 {
		return
	}
	out := companion.ExportBibliography(items, style)
	if a.compSrv != nil && a.compSrv.ActiveNativePeer() != nil {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			payload := companion.InsertPayload{
				Kind:            companion.InsertBibliography,
				PreferredFormat: a.activeFormat(),
				Markdown:        out,
				LaTeX:           out,
				Plain:           out,
				BibTeX:          out,
			}
			a.dispatchToHost(ctx, payload)
		}()
		return
	}
	mygo.Clipboard.WriteText(out)
	components.PushToast(ui.Toast{Title: "已复制当前课题参考文献表"})
}

func (a *desktopApp) cycleThemePreset() {
	presets := theme.PresetOptions()
	a.mu.Lock()
	a.presetIdx = (a.presetIdx + 1) % len(presets)
	next := presets[a.presetIdx]
	a.mu.Unlock()

	theme.ApplyLook(string(next.Key), false, 0)
	if a.floatWin != nil {
		a.floatWin.Update(func() {})
	}
	if a.studioWin != nil {
		a.studioWin.Update(func() {})
	}
	components.PushToast(ui.Toast{Title: "外观主题：" + next.Label})
}

func (a *desktopApp) shutdown() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if a.compSrv != nil {
		_ = a.compSrv.Close(ctx)
	}
	if a.mgr != nil {
		a.mgr.Close()
	}
}

// --- companion.Backend + ThemeSyncHandler + HostContextHandler + PeerPresenceHandler ---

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
	evs, eff, err := a.mgr.SearchEvidence(ctx, query, limit, mode)
	if err != nil {
		return nil, eff, err
	}
	out := make([]engine.CiteSuggestion, len(evs))
	for i, e := range evs {
		out[i] = e.CiteSuggestion
	}
	return out, eff, nil
}

func (a *desktopApp) GetPaperCard(ctx context.Context, citeKey string) (*engine.PaperCard, error) {
	return a.mgr.GetPaperCard(ctx, citeKey)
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
			a.hideFloatBook()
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
		a.hideFloatBook()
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

// OnPeerConnected updates the Floating Notebook's live AsterLink presence indicator.
func (a *desktopApp) OnPeerConnected(appName, _ string) {
	a.mu.Lock()
	a.nativeHostApp = appName
	a.mu.Unlock()
	mygo.RunOnMain(func() {
		if a.floatState == nil {
			return
		}
		a.floatState.HostConnected.Set(true)
		a.floatState.HostName.Set(appName)
		if appName != "" {
			a.floatState.HostLabel.Set("插入 " + appName)
		}
	})
}

// OnPeerDisconnected clears the live AsterLink host indicator when the peer exits.
func (a *desktopApp) OnPeerDisconnected(_, _ string) {
	a.mu.Lock()
	a.nativeHostApp = ""
	a.mu.Unlock()
	mygo.RunOnMain(func() {
		if a.floatState == nil {
			return
		}
		a.floatState.HostConnected.Set(false)
		a.floatState.HostName.Set("")
		a.floatState.HostLabel.Set("插入宿主")
	})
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
	if ev.CiteKey != "" {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_, _ = a.mgr.GetPaperCard(ctx, ev.CiteKey)
		}()
	}
}
