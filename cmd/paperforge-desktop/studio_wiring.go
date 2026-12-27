package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"time"

	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/tokens"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/LLLin000/PaperForge-Desktop/internal/companion"
	"github.com/LLLin000/PaperForge-Desktop/internal/engine"
	"github.com/LLLin000/PaperForge-Desktop/internal/library"
	"github.com/LLLin000/PaperForge-Desktop/internal/sdk"
	"github.com/LLLin000/PaperForge-Desktop/internal/studio"
	"github.com/LLLin000/PaperForge-Desktop/internal/theme"
	"github.com/LLLin000/PaperForge-Desktop/internal/uikit"
)

const maxCiteCacheEntries = 128

// bootstrapNativeCore starts and pings the resident Rust `paperforge-core`
// stdio NDJSON bridge, hydrates Studio & FloatBook with the native SQLite
// library, and auto-detects any local Zotero data directory for zero-friction migration.
func (a *desktopApp) bootstrapNativeCore() {
	if a.core == nil || !a.core.Available() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := a.core.Start(ctx); err != nil {
		log.Printf("paperforge-core start notice: %v", err)
		return
	}
	if ver, err := a.core.Ping(ctx); err != nil {
		log.Printf("paperforge-core ping notice: %v", err)
		return
	} else {
		log.Printf("paperforge-core ready (version=%s, vault=%s)", ver, a.ws.RootDir)
	}

	a.refreshNativeLibrary()

	discCtx, discCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer discCancel()
	if res, err := a.core.DiscoverZotero(discCtx); err == nil && res.IsOK() {
		if dir := extractDiscoveredZoteroDir(res); dir != "" {
			a.mu.Lock()
			a.detectedZoteroDir = dir
			a.mu.Unlock()
			a.runOnUI(func() {
				if a.studioView != nil && strings.TrimSpace(a.studioView.ImportZoteroDir.Peek()) == "" {
					a.studioView.ImportZoteroDir.Set(dir)
				}
			})
		}
	}
}

// refreshNativeLibrary queries Rust `paperforge-core` for papers, Organizer tree,
// duplicate candidates, and auto-sync .bib targets, then updates Studio v3,
// seeds engine.Manager so FloatBook searches SQLite papers instantaneously with
// zero external paperforge-daemon, and updates honest CapabilityPulse indicators.
func (a *desktopApp) refreshNativeLibrary() {
	if a.core == nil || !a.core.Available() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	papers, err := a.core.ListPapers(ctx, library.ListOptions{Limit: 2000})
	if err != nil {
		log.Printf("native library list failed: %v", err)
		return
	}
	orgTree, orgErr := a.core.OrgTree(ctx)
	dups, dupErr := a.core.FindDuplicates(ctx)
	bibExports, bibErr := a.core.ListBibExports(ctx)

	a.clearCiteCache()

	summaries := make([]engine.PaperSummary, len(papers))
	pdfCount := 0
	parsedCount := 0
	for i, p := range papers {
		summaries[i] = p.ToPaperSummary()
		if p.HasPDF || strings.TrimSpace(p.PDFPath) != "" {
			pdfCount++
		}
		if isParsedStatus(p.OCRStatus, p.DeepReadingStatus) {
			parsedCount++
		}
	}

	var health engine.EngineHealthSnapshot
	if a.mgr != nil {
		a.mgr.SeedPapers(summaries)
		health = a.mgr.Health()
	}

	floatStatus := buildNativeEngineStatus(health, len(summaries))
	semanticReady := health.EmbedOnline
	readerReady := parsedCount > 0

	a.runOnUI(func() {
		if a.studioView != nil {
			a.studioView.SetLibraryPapers(papers)
			pulse := a.studioView.Pulse.Peek()
			pulse.LibraryReady = true
			pulse.SemanticReady = semanticReady
			pulse.ReaderReady = readerReady
			pulse.PaperCount = len(papers)
			pulse.PDFCount = pdfCount
			pulse.ParsedCount = parsedCount
			a.studioView.Pulse.Set(pulse)

			if orgErr == nil {
				a.studioView.OrgTree.Set(orgTree)
			}
			if dupErr == nil {
				a.studioView.Duplicates.Set(dups)
			}
			if bibErr == nil {
				a.studioView.BibExports.Set(bibExports)
			}
		}
		if a.floatState != nil {
			a.floatState.EngineStatus.Set(floatStatus)
			q := strings.TrimSpace(a.floatState.Query.Peek())
			a.runFloatSearch(q)
		}
	})
}

func buildNativeEngineStatus(health engine.EngineHealthSnapshot, paperCount int) string {
	parts := []string{"本地文献库就绪"}
	if health.EmbedOnline {
		parts = append(parts, "语义检索就绪")
	}
	if health.FetchOnline {
		parts = append(parts, "获取引擎在线")
	}
	if paperCount > 0 {
		parts = append(parts, fmt.Sprintf("%d 篇", paperCount))
	}
	return strings.Join(parts, " · ")
}

func (a *desktopApp) studioActions() studio.Actions {
	return studio.Actions{
		OnSearch:            a.handleStudioSearch,
		OnSelectPaper:       a.handleStudioSelectPaper,
		OnOpenReader:        a.openStudioReader,
		OnSummonFloatBook:   func() { a.toggleFloatBook(true) },
		OnSyncZotero:        a.handleStudioSyncLibrary,
		OnImportPDF:         a.handleStudioImportPDF,
		OnImportBatch:       a.handleStudioImportBatch,
		OnPreviewZotero:     a.handleStudioPreviewZotero,
		OnMigrateZotero:     a.handleStudioMigrateZotero,
		OnCreateFolder:      a.handleStudioCreateFolder,
		OnDeleteFolder:      a.handleStudioDeleteFolder,
		OnAssignFolder:      a.handleStudioAssignFolder,
		OnMergeDuplicate:    a.handleStudioMergeDuplicate,
		OnIgnoreDuplicate:   a.handleStudioIgnoreDuplicate,
		OnPinCiteKey:        a.handleStudioPinCiteKey,
		OnEnrichPaper:       a.handleStudioEnrichPaper,
		OnFormatCitation:    a.handleStudioFormatCitation,
		OnCopyText:          a.handleStudioCopyText,
		OnExportBibTeX:      a.handleStudioExportBibTeX,
		OnRegisterBibExport: a.handleStudioRegisterBibExport,
		OnEvidenceSearch:    a.handleStudioEvidenceSearch,
		OnRunOCR:            a.handleStudioRunOCR,
		OnInsertCite:        a.insertCitationToHost,
		OnApplyPreset:       a.handleStudioApplyPreset,
		OnToggleDark:        a.handleStudioToggleDark,
	}
}

func (a *desktopApp) handleStudioSearch(query string, folderID string, smart studio.SmartView) {
	if a.core == nil || !a.core.Available() {
		// Studio filters local LibraryPapers/Papers reactively when offline.
		return
	}
	q := strings.TrimSpace(query)
	fid := strings.TrimSpace(folderID)

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		// Duplicate workbench needs full paper catalog + fresh dedup scan.
		if fid == "" && smart == studio.SmartDuplicates {
			dups, dupErr := a.core.FindDuplicates(ctx)
			papers, listErr := a.core.ListPapers(ctx, library.ListOptions{Query: q, Limit: 2000})
			a.runOnUI(func() {
				if a.studioView == nil {
					return
				}
				if dupErr == nil {
					a.studioView.Duplicates.Set(dups)
				}
				if listErr == nil {
					a.studioView.LibraryPapers.Set(papers)
				}
			})
			return
		}

		smartStr := string(smart)
		if smart == studio.SmartAll {
			smartStr = ""
		}
		papers, err := a.core.ListPapers(ctx, library.ListOptions{
			Query:     q,
			FolderID:  fid,
			SmartView: smartStr,
			Limit:     2000,
		})
		if err != nil {
			a.pushFriendlyErrorToast(err)
			return
		}
		unfiltered := q == "" && fid == "" && smartStr == ""
		a.runOnUI(func() {
			if a.studioView == nil {
				return
			}
			if unfiltered {
				a.studioView.SetLibraryPapers(papers)
			} else {
				a.studioView.LibraryPapers.Set(papers)
			}
		})
	}()
}

func (a *desktopApp) handleStudioSelectPaper(paperID string) {
	id := strings.TrimSpace(paperID)
	if id == "" {
		return
	}
	styleID := "gbt7714-2025"
	if a.studioView != nil {
		if s := strings.TrimSpace(a.studioView.CitationStyleID.Peek()); s != "" {
			styleID = s
		}
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		var hydrated *library.Paper
		var formatted studio.CitationPreview
		hasFormatted := false

		if a.core != nil && a.core.Available() {
			if p, err := a.core.GetPaper(ctx, id); err == nil && p != nil {
				hydrated = p
			} else if p, err := a.core.ResolvePaper(ctx, id); err == nil && p != nil {
				hydrated = p
			}
			targetID := id
			if hydrated != nil && hydrated.ID != "" {
				targetID = hydrated.ID
			}
			if fc, err := a.core.FormatCitation(ctx, []string{targetID}, styleID); err == nil {
				if strings.TrimSpace(fc.Plain) != "" || strings.TrimSpace(fc.Markdown) != "" {
					formatted = studio.CitationPreview{
						StyleID:  styleID,
						Plain:    fc.Plain,
						Markdown: fc.Markdown,
						HTML:     fc.HTML,
						RTF:      fc.RTF,
					}
					a.putCiteCache([]string{targetID}, styleID, formatted)
					hasFormatted = true
				}
			}
		}

		cardKey := id
		if hydrated != nil {
			cardKey = firstNonEmptyStr(hydrated.CiteKey, hydrated.ID, id)
		}
		card, _ := a.GetPaperCard(ctx, cardKey)
		if card == nil && hydrated != nil {
			card = hydrated.ToPaperCard()
			a.enrichCardFromBundle(card, *hydrated)
		}

		a.runOnUI(func() {
			if a.studioView == nil {
				return
			}
			// Guard against stale async completion after user switched selection.
			if cur := a.studioView.SelectedPaper.Peek(); cur != nil &&
				cur.ID != id && cur.CiteKey != id &&
				(hydrated == nil || (cur.ID != hydrated.ID && cur.CiteKey != hydrated.CiteKey)) {
				return
			}
			if hydrated != nil {
				pCopy := *hydrated
				a.studioView.SelectedPaper.Set(&pCopy)
				a.studioView.SelectedKey.Set(firstNonEmptyStr(pCopy.CiteKey, pCopy.ID))
			}
			if hasFormatted && a.studioView.CitationStyleID.Peek() == styleID {
				a.studioView.CitationPreview.Set(formatted)
			}
			if card != nil {
				a.studioView.ActiveCard.Set(card)
			}
		})
	}()
}

func (a *desktopApp) openStudioReader(paperID string) {
	id := strings.TrimSpace(paperID)
	if id == "" {
		return
	}
	var localSnapshot []library.Paper
	if a.studioView != nil {
		localSnapshot = append([]library.Paper(nil), a.studioView.LibraryPapers.Peek()...)
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		p := a.resolvePaperForUI(ctx, id, localSnapshot)
		var card *engine.PaperCard
		var bundle *studio.DocumentBundle

		if p != nil {
			card, _ = a.GetPaperCard(ctx, firstNonEmptyStr(p.CiteKey, p.ID))
			if card == nil {
				card = p.ToPaperCard()
			}
			var art engine.BundleArtifacts
			bundle, art = a.loadDocumentBundleForPaper(*p)
			if len(card.Figures) == 0 && len(art.Figures) > 0 {
				card.Figures = append([]engine.PaperFigure(nil), art.Figures...)
			}
			if len(card.MethodParams) == 0 {
				if mp := engine.ExtractMethodParams(card.Summary6D["methods_params"]); len(mp) > 0 {
					card.MethodParams = mp
				}
			}
		} else {
			card, _ = a.GetPaperCard(ctx, id)
			if card == nil {
				return
			}
			synth := paperFromCard(*card)
			p = &synth
			bundle, _ = a.loadDocumentBundleForPaper(*p)
		}

		paperCopy := *p
		a.runOnUI(func() {
			if a.studioView == nil {
				return
			}
			a.studioView.OpenPaperForReading(paperCopy, card, bundle)
		})
	}()
}

func (a *desktopApp) handleStudioSyncLibrary() {
	components.PushToast(ui.Toast{Title: "正在同步本地文献库…"})
	go func() {
		if a.core != nil && a.core.Available() {
			a.refreshNativeLibrary()
		}
		if a.mgr != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = a.mgr.RefreshLibrary(ctx)
		}
	}()
}

func (a *desktopApp) handleStudioImportPDF(pdfPath string, folderID string, mode library.ArchiveMode) {
	cleaned := strings.TrimSpace(pdfPath)
	if cleaned == "" {
		return
	}
	if a.core == nil || !a.core.Available() {
		a.setImportNotice("未检测到本地文献引擎组件，现有文献数据安全无损；请检查引擎安装状态。", true)
		return
	}
	if mode == "" {
		mode = library.ArchiveCopy
	}
	if a.studioView != nil {
		a.studioView.ImportBusy.Set(true)
		a.studioView.ImportStatus.Set("正在解析 PDF 元数据并规范归档…")
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()

		res, err := a.core.IngestPDF(ctx, cleaned, strings.TrimSpace(folderID), mode, false)
		if err != nil {
			msg := uikit.FriendlyError(err)
			a.runOnUI(func() {
				if a.studioView != nil {
					a.studioView.ImportBusy.Set(false)
					a.studioView.ImportStatus.Set(msg)
				}
				components.PushToast(ui.Toast{Title: msg})
			})
			return
		}

		a.refreshNativeLibrary()

		doneMsg := "PDF 文献已导入并完成归档"
		if metaBool(res.Metadata, "was_duplicate") {
			doneMsg = "该 PDF 已存在于文献库中，已自动去重关联"
		} else if title := extractPaperTitleFromMeta(res.Metadata); title != "" {
			doneMsg = "已导入：" + truncateRunes(title, 36)
		}

		a.runOnUI(func() {
			if a.studioView != nil {
				a.studioView.ImportBusy.Set(false)
				a.studioView.ImportStatus.Set(doneMsg)
				a.studioView.ImportPDFPath.Set("")
			}
			components.PushToast(ui.Toast{Title: doneMsg})
		})
	}()
}

func (a *desktopApp) handleStudioImportBatch(rawText string, folderID string) {
	cleaned := strings.TrimSpace(rawText)
	if cleaned == "" {
		return
	}
	if a.core == nil || !a.core.Available() {
		a.setImportNotice("未检测到本地文献引擎组件，现有文献数据安全无损；请检查引擎安装状态。", true)
		return
	}
	if a.studioView != nil {
		a.studioView.ImportBusy.Set(true)
		a.studioView.ImportStatus.Set("正在批量识别并解析文献条目…")
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		res, err := a.core.IngestBatch(ctx, cleaned, strings.TrimSpace(folderID), false)
		if err != nil {
			msg := uikit.FriendlyError(err)
			a.runOnUI(func() {
				if a.studioView != nil {
					a.studioView.ImportBusy.Set(false)
					a.studioView.ImportStatus.Set(msg)
				}
				components.PushToast(ui.Toast{Title: msg})
			})
			return
		}

		a.refreshNativeLibrary()

		imported := metaInt(res.Metadata, "imported")
		dups := metaInt(res.Metadata, "duplicates")
		doneMsg := fmt.Sprintf("批量导入完成：新增 %d 篇，跳过重复 %d 篇", imported, dups)
		if imported == 0 && dups == 0 {
			doneMsg = "批量文献解析完成"
		}

		a.runOnUI(func() {
			if a.studioView != nil {
				a.studioView.ImportBusy.Set(false)
				a.studioView.ImportStatus.Set(doneMsg)
				a.studioView.ImportBatchText.Set("")
			}
			components.PushToast(ui.Toast{Title: doneMsg})
		})
	}()
}

func (a *desktopApp) handleStudioPreviewZotero(dataDir string) {
	if a.core == nil || !a.core.Available() {
		a.setImportNotice("未检测到本地文献引擎组件，无法扫描 Zotero 目录；现有数据安全无损。", true)
		return
	}
	dir := strings.TrimSpace(dataDir)
	if a.studioView != nil {
		a.studioView.ImportBusy.Set(true)
		a.studioView.ImportStatus.Set("正在以只读快照方式扫描 Zotero 文献库…")
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		res, err := a.core.PreviewZotero(ctx, dir)
		if err != nil {
			msg := uikit.FriendlyError(err)
			a.runOnUI(func() {
				if a.studioView != nil {
					a.studioView.ImportBusy.Set(false)
					a.studioView.ImportStatus.Set(msg)
				}
				components.PushToast(ui.Toast{Title: msg})
			})
			return
		}

		info := decodeZoteroPreview(res, dir)
		statusMsg := fmt.Sprintf("已扫描 %d 篇文献 · %d 个集合 · %d 份附件", info.TotalItems, info.TotalCollections, info.TotalAttachments)

		a.runOnUI(func() {
			if a.studioView != nil {
				a.studioView.ImportBusy.Set(false)
				a.studioView.ZoteroPreview.Set(info)
				if info.DataDir != "" && strings.TrimSpace(a.studioView.ImportZoteroDir.Peek()) == "" {
					a.studioView.ImportZoteroDir.Set(info.DataDir)
				}
				a.studioView.ImportStatus.Set(statusMsg)
			}
		})
	}()
}

func (a *desktopApp) handleStudioMigrateZotero(dataDir string, mode library.ArchiveMode) {
	if a.core == nil || !a.core.Available() {
		a.setImportNotice("未检测到本地文献引擎组件，无法执行 Zotero 迁移；现有数据安全无损。", true)
		return
	}
	dir := strings.TrimSpace(dataDir)
	if mode == "" {
		mode = library.ArchiveCopy
	}
	if a.studioView != nil {
		a.studioView.ImportBusy.Set(true)
		a.studioView.ZoteroReport.Set(nil)
		a.studioView.ImportStatus.Set("正在创建只读快照并迁移 Zotero 文献库…")
	}
	a.setStudioPulseBusy("正在迁移 Zotero 文献库…", 0.1)

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()

		onEvent := func(ev sdk.Event) {
			label := formatZoteroStageLabel(ev)
			prog, hasProg := extractEventProgress(ev.Payload)
			a.runOnUI(func() {
				if a.studioView == nil {
					return
				}
				if label != "" {
					a.studioView.ImportStatus.Set(label)
				}
				pulse := a.studioView.Pulse.Peek()
				if label != "" {
					pulse.BusyLabel = label
				}
				if hasProg {
					pulse.BusyProgress = prog
				}
				a.studioView.Pulse.Set(pulse)
			})
		}

		res, err := a.core.MigrateZotero(ctx, dir, mode, onEvent)
		if err != nil {
			msg := uikit.FriendlyError(err)
			a.runOnUI(func() {
				if a.studioView != nil {
					a.studioView.ImportBusy.Set(false)
					a.studioView.ImportStatus.Set(msg)
					a.clearStudioPulseBusyLocked()
				}
				components.PushToast(ui.Toast{Title: msg})
			})
			return
		}

		report := decodeZoteroReport(res)
		a.refreshNativeLibrary()

		doneMsg := fmt.Sprintf("Zotero 迁移完成：新增 %d 篇，跳过已存在 %d 篇", report.Imported, report.SkippedExisting)
		a.runOnUI(func() {
			if a.studioView != nil {
				a.studioView.ImportBusy.Set(false)
				a.studioView.ZoteroReport.Set(report)
				a.studioView.ImportStatus.Set(doneMsg)
				a.clearStudioPulseBusyLocked()
			}
			components.PushToast(ui.Toast{Title: doneMsg})
		})
	}()
}

func (a *desktopApp) handleStudioCreateFolder(name, parentID string) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return
	}
	if !a.requireCoreAvailable() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := a.core.CreateFolder(ctx, trimmed, strings.TrimSpace(parentID), ""); err != nil {
			a.pushFriendlyErrorToast(err)
			return
		}
		a.refreshNativeLibrary()
		a.pushToast("已创建课题文件夹：" + trimmed)
	}()
}

func (a *desktopApp) handleStudioDeleteFolder(folderID string) {
	fid := strings.TrimSpace(folderID)
	if fid == "" {
		return
	}
	if !a.requireCoreAvailable() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := a.core.DeleteFolder(ctx, fid); err != nil {
			a.pushFriendlyErrorToast(err)
			return
		}
		a.refreshNativeLibrary()
		a.pushToast("已删除课题文件夹")
	}()
}

func (a *desktopApp) handleStudioAssignFolder(folderID string, paperIDs []string) {
	fid := strings.TrimSpace(folderID)
	if fid == "" || len(paperIDs) == 0 {
		return
	}
	if !a.requireCoreAvailable() {
		return
	}

	// Toggle off when a single paper already belongs to this folder.
	var addIDs, removeIDs []string
	if len(paperIDs) == 1 && a.studioView != nil {
		tree := a.studioView.OrgTree.Peek()
		pid := paperIDs[0]
		alreadyIn := false
		for _, existing := range tree.Memberships[pid] {
			if existing == fid {
				alreadyIn = true
				break
			}
		}
		if !alreadyIn {
			if sel := a.studioView.SelectedPaper.Peek(); sel != nil && sel.ID == pid {
				for _, existing := range sel.FolderIDs {
					if existing == fid {
						alreadyIn = true
						break
					}
				}
			}
		}
		if alreadyIn {
			removeIDs = []string{pid}
		} else {
			addIDs = []string{pid}
		}
	} else {
		addIDs = append([]string(nil), paperIDs...)
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := a.core.AssignPapers(ctx, fid, addIDs, removeIDs); err != nil {
			a.pushFriendlyErrorToast(err)
			return
		}
		a.refreshNativeLibrary()
		a.pushToast("已更新课题文件夹归属")
	}()
}

func (a *desktopApp) handleStudioMergeDuplicate(primaryID, secondaryID string) {
	if strings.TrimSpace(primaryID) == "" || strings.TrimSpace(secondaryID) == "" {
		return
	}
	if !a.requireCoreAvailable() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if _, err := a.core.MergePapers(ctx, primaryID, secondaryID); err != nil {
			a.pushFriendlyErrorToast(err)
			return
		}
		a.refreshNativeLibrary()
		a.pushToast("已完成无损合并，历史引文链接已完整保留")
	}()
}

func (a *desktopApp) handleStudioIgnoreDuplicate(primaryID, secondaryID string) {
	if strings.TrimSpace(primaryID) == "" || strings.TrimSpace(secondaryID) == "" {
		return
	}
	if !a.requireCoreAvailable() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := a.core.IgnoreDuplicate(ctx, primaryID, secondaryID, "user_dismissed"); err != nil {
			a.pushFriendlyErrorToast(err)
			return
		}
		a.refreshNativeLibrary()
		a.pushToast("已忽略该组疑似重复条目")
	}()
}

func (a *desktopApp) handleStudioPinCiteKey(paperID, citeKey string, pinned bool) {
	if strings.TrimSpace(paperID) == "" {
		return
	}
	if !a.requireCoreAvailable() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		updated, err := a.core.PinCiteKey(ctx, paperID, strings.TrimSpace(citeKey), pinned)
		if err != nil {
			a.pushFriendlyErrorToast(err)
			return
		}
		a.refreshNativeLibrary()
		notice := "已解除引用键锁定"
		if pinned {
			ck := strings.TrimSpace(citeKey)
			if updated != nil && strings.TrimSpace(updated.CiteKey) != "" {
				ck = updated.CiteKey
			}
			notice = "已锁定引用键 @" + ck
		}
		a.runOnUI(func() {
			if a.studioView != nil && updated != nil {
				if cur := a.studioView.SelectedPaper.Peek(); cur != nil && cur.ID == updated.ID {
					uCopy := *updated
					a.studioView.SelectedPaper.Set(&uCopy)
					a.studioView.SelectedKey.Set(firstNonEmptyStr(uCopy.CiteKey, uCopy.ID))
				}
			}
			components.PushToast(ui.Toast{Title: notice})
		})
	}()
}

func (a *desktopApp) handleStudioEnrichPaper(paperID string) {
	id := strings.TrimSpace(paperID)
	if id == "" {
		return
	}
	if !a.requireCoreAvailable() {
		return
	}
	components.PushToast(ui.Toast{Title: "正在补全文献题录与指标…"})
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		updated, err := a.core.EnrichPaper(ctx, id)
		if err != nil {
			a.pushFriendlyErrorToast(err)
			return
		}
		a.refreshNativeLibrary()
		a.runOnUI(func() {
			if a.studioView != nil && updated != nil {
				if cur := a.studioView.SelectedPaper.Peek(); cur != nil && cur.ID == updated.ID {
					uCopy := *updated
					a.studioView.SelectedPaper.Set(&uCopy)
				}
			}
			components.PushToast(ui.Toast{Title: "已完成文献元数据补全"})
		})
	}()
}

func (a *desktopApp) handleStudioRegisterBibExport(folderID, outputPath string) {
	outPath := strings.TrimSpace(outputPath)
	if outPath == "" {
		return
	}
	if !a.requireCoreAvailable() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := a.core.RegisterBibExport(ctx, strings.TrimSpace(folderID), outPath); err != nil {
			a.pushFriendlyErrorToast(err)
			return
		}
		a.refreshNativeLibrary()
		a.pushToast("已绑定自动 refs.bib 同步目标")
	}()
}

func (a *desktopApp) handleStudioFormatCitation(paperIDs []string, styleID string) studio.CitationPreview {
	ids := cleanStringList(paperIDs)
	style := strings.TrimSpace(styleID)
	if style == "" {
		style = "gbt7714-2025"
	}
	if len(ids) == 0 {
		return studio.CitationPreview{StyleID: style}
	}

	if cached, ok := a.getCiteCache(ids, style); ok {
		return cached
	}

	if a.core != nil && a.core.Available() {
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		defer cancel()
		if fc, err := a.core.FormatCitation(ctx, ids, style); err == nil {
			if strings.TrimSpace(fc.Plain) != "" || strings.TrimSpace(fc.Markdown) != "" {
				prev := studio.CitationPreview{
					StyleID:  style,
					Plain:    fc.Plain,
					Markdown: fc.Markdown,
					HTML:     fc.HTML,
					RTF:      fc.RTF,
				}
				a.putCiteCache(ids, style, prev)
				return prev
			}
		}
	}

	return a.formatCitationOfflineFallback(ids, style)
}

func (a *desktopApp) handleStudioCopyText(text string, label string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	mygo.Clipboard.WriteText(text)
	title := "已复制到剪贴板"
	if lbl := strings.TrimSpace(label); lbl != "" {
		title = "已复制" + lbl
	}
	components.PushToast(ui.Toast{Title: title})
}

func (a *desktopApp) handleStudioExportBibTeX(paperIDs []string) {
	ids := cleanStringList(paperIDs)
	if len(ids) == 0 {
		return
	}
	var localSnapshot []library.Paper
	if a.studioView != nil {
		localSnapshot = append([]library.Paper(nil), a.studioView.LibraryPapers.Peek()...)
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		var bib string
		if a.core != nil && a.core.Available() {
			if exported, err := a.core.ExportCitations(ctx, ids, "bib"); err == nil {
				bib = strings.TrimSpace(exported)
			}
		}
		if bib == "" {
			var entries []string
			for _, id := range ids {
				if p := findLocalPaper(localSnapshot, id); p != nil {
					entries = append(entries, companion.BuildBibTeX(*p.ToPaperCard()))
				}
			}
			bib = strings.Join(entries, "\n\n")
		}
		if bib == "" {
			a.pushToast("未找到可导出的 BibTeX 条目")
			return
		}
		a.runOnUI(func() {
			mygo.Clipboard.WriteText(bib)
			components.PushToast(ui.Toast{Title: fmt.Sprintf("已复制 %d 篇文献的 BibTeX 条目", len(ids))})
		})
	}()
}

func (a *desktopApp) handleStudioEvidenceSearch(query string) {
	q := strings.TrimSpace(query)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		var items []engine.EvidenceResult
		var searchErr error
		if a.mgr != nil {
			items, _, searchErr = a.mgr.SearchEvidence(ctx, q, 20, "auto")
		}

		if len(items) == 0 && a.core != nil && a.core.Available() {
			if papers, err := a.core.ListPapers(ctx, library.ListOptions{Query: q, Limit: 20}); err == nil {
				items = a.papersToEvidenceResults(papers, q)
				searchErr = nil
			} else if searchErr == nil {
				searchErr = err
			}
		}

		if searchErr != nil && len(items) == 0 {
			a.pushFriendlyErrorToast(searchErr)
			return
		}
		a.runOnUI(func() {
			if a.studioView != nil {
				a.studioView.EvidenceResults.Set(items)
			}
		})
	}()
}

func (a *desktopApp) handleStudioRunOCR(paperID string) {
	id := strings.TrimSpace(paperID)
	if id == "" {
		return
	}
	if a.sdkClient == nil {
		components.PushToast(ui.Toast{Title: "未检测到精读解析引擎，现有文献数据安全无损"})
		return
	}
	var localSnapshot []library.Paper
	if a.studioView != nil {
		localSnapshot = append([]library.Paper(nil), a.studioView.LibraryPapers.Peek()...)
	}

	go func() {
		lookupCtx, lookupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		p := a.resolvePaperForUI(lookupCtx, id, localSnapshot)
		lookupCancel()

		if p == nil {
			a.pushToast("未找到对应文献记录，无法启动精读解析")
			return
		}
		pdfPath := a.resolvePaperPDFPath(*p)
		if pdfPath == "" {
			a.pushToast("该文献尚未关联本地 PDF，请先导入或关联全文后再启动精读解析")
			return
		}

		bundleKey := firstNonEmptyStr(p.ID, p.CiteKey, id)
		bundleDir := filepath.Join(a.ws.OCRDir, bundleKey)

		a.setStudioPulseBusy("正在执行全文精读解析…", 0.15)
		a.pushToast("已启动全文精读解析")

		ocrCtx, ocrCancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer ocrCancel()

		res := a.sdkClient.Run(ocrCtx, sdk.OCRParse(pdfPath, bundleDir), sdk.RunOptions{
			Timeout: 5 * time.Minute,
			OnEvent: func(ev sdk.Event) {
				label := formatOCRStageLabel(ev)
				prog, hasProg := extractEventProgress(ev.Payload)
				a.runOnUI(func() {
					if a.studioView == nil {
						return
					}
					pulse := a.studioView.Pulse.Peek()
					if label != "" {
						pulse.BusyLabel = label
					}
					if hasProg {
						pulse.BusyProgress = prog
					}
					a.studioView.Pulse.Set(pulse)
				})
			},
		})

		if !res.IsOK() {
			a.runOnUI(func() {
				if a.studioView != nil {
					a.clearStudioPulseBusyLocked()
				}
				components.PushToast(ui.Toast{Title: uikit.FriendlyError(res.Err())})
			})
			return
		}

		p.OCRStatus = "done"
		if a.core != nil && a.core.Available() {
			uCtx, uCancel := context.WithTimeout(context.Background(), 5*time.Second)
			if saved, err := a.core.UpsertPaper(uCtx, *p); err == nil && saved != nil {
				p = saved
			}
			uCancel()
		}

		a.refreshNativeLibrary()

		bundle, art := a.loadDocumentBundleForPaper(*p)
		card := p.ToPaperCard()
		if len(art.Figures) > 0 {
			card.Figures = append([]engine.PaperFigure(nil), art.Figures...)
		}
		a.handleOCRReady(firstNonEmptyStr(p.CiteKey, p.ID), p.ID, len(art.Figures), art.HasTranslation)

		paperCopy := *p
		a.runOnUI(func() {
			if a.studioView != nil {
				a.clearStudioPulseBusyLocked()
				a.studioView.OpenPaperForReading(paperCopy, card, bundle)
			}
			components.PushToast(ui.Toast{Title: "精读解析已完成"})
		})
	}()
}

func (a *desktopApp) handleStudioApplyPreset(preset string) {
	p := strings.TrimSpace(preset)
	if p == "" {
		p = string(tokens.PresetPaper)
	}
	theme.ApplyLook(p, false, 0)
	if a.studioView != nil {
		a.studioView.PresetKey.Set(p)
		a.studioView.DarkMode.Set(strings.EqualFold(p, string(tokens.PresetDarkroom)))
	}
	a.refreshWindowThemes()
}

func (a *desktopApp) handleStudioToggleDark() {
	// Studio toggle buttons update DarkMode signal right before invoking OnToggleDark.
	dark := false
	if a.studioView != nil {
		dark = a.studioView.DarkMode.Peek()
	}
	preset := string(tokens.PresetPaper)
	if dark {
		preset = string(tokens.PresetDarkroom)
	}
	theme.ApplyLook(preset, false, 0)
	if a.studioView != nil {
		a.studioView.DarkMode.Set(dark)
		a.studioView.PresetKey.Set(preset)
	}
	a.refreshWindowThemes()
}

func (a *desktopApp) refreshWindowThemes() {
	if a.floatWin != nil {
		a.floatWin.Update(func() {})
	}
	if a.studioWin != nil {
		a.studioWin.Update(func() {})
	}
}

// --- Bundle hydration, citation cache & metadata decode helpers ---

func (a *desktopApp) loadDocumentBundleForPaper(p library.Paper) (*studio.DocumentBundle, engine.BundleArtifacts) {
	if strings.TrimSpace(a.ws.OCRDir) == "" {
		return nil, engine.BundleArtifacts{}
	}
	seen := make(map[string]bool, 3)
	for _, rawKey := range []string{p.ID, p.CiteKey, p.SourceExternalID} {
		key := strings.TrimSpace(rawKey)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true

		art := engine.LoadBundleArtifacts(a.ws.OCRDir, key)
		blocks, _ := engine.LoadStructuredBlocks(a.ws.OCRDir, key, 1000)
		if art.BundleDir != "" || len(blocks) > 0 || len(art.Figures) > 0 || len(art.BilingualUnits) > 0 {
			return studio.BuildDocumentBundle(key, blocks, art), art
		}
	}
	return nil, engine.BundleArtifacts{}
}

func (a *desktopApp) enrichCardFromBundle(card *engine.PaperCard, p library.Paper) {
	if card == nil || strings.TrimSpace(a.ws.OCRDir) == "" {
		return
	}
	for _, key := range []string{p.ID, p.CiteKey, p.SourceExternalID} {
		k := strings.TrimSpace(key)
		if k == "" {
			continue
		}
		art := engine.LoadBundleArtifacts(a.ws.OCRDir, k)
		if len(art.Figures) > 0 {
			card.Figures = append([]engine.PaperFigure(nil), art.Figures...)
			break
		}
	}
	if len(card.MethodParams) == 0 {
		if mp := engine.ExtractMethodParams(card.Summary6D["methods_params"]); len(mp) > 0 {
			card.MethodParams = mp
		}
	}
}

func (a *desktopApp) resolvePaperForUI(ctx context.Context, id string, localSnapshot []library.Paper) *library.Paper {
	if a.core != nil && a.core.Available() {
		if p, err := a.core.GetPaper(ctx, id); err == nil && p != nil {
			return p
		}
		if p, err := a.core.ResolvePaper(ctx, id); err == nil && p != nil {
			return p
		}
	}
	return findLocalPaper(localSnapshot, id)
}

func (a *desktopApp) resolvePaperPDFPath(p library.Paper) string {
	if path := strings.TrimSpace(p.PDFPath); path != "" {
		if filepath.IsAbs(path) {
			return path
		}
		return filepath.Join(a.ws.RootDir, path)
	}
	for _, att := range p.Attachments {
		if strings.EqualFold(att.Role, "main_pdf") || strings.HasSuffix(strings.ToLower(att.RelPath), ".pdf") {
			if abs := strings.TrimSpace(att.AbsPath); abs != "" {
				return abs
			}
			if rel := strings.TrimSpace(att.RelPath); rel != "" {
				if filepath.IsAbs(rel) {
					return rel
				}
				return filepath.Join(a.ws.RootDir, rel)
			}
		}
	}
	return ""
}

func (a *desktopApp) papersToEvidenceResults(papers []library.Paper, query string) []engine.EvidenceResult {
	out := make([]engine.EvidenceResult, 0, len(papers))
	for _, p := range papers {
		ck := firstNonEmptyStr(p.CiteKey, p.ID)
		ev := engine.EvidenceResult{
			CiteSuggestion: engine.CiteSuggestion{
				CiteKey:      ck,
				ZoteroKey:    p.ID,
				Title:        p.Title,
				AuthorsShort: p.AuthorsShort(),
				Year:         p.Year,
				Journal:      p.Journal,
				DOI:          p.DOI,
				Snippet:      truncateRunes(p.Abstract, 220),
				HasPDF:       p.HasPDF || strings.TrimSpace(p.PDFPath) != "",
				OCRReady:     isParsedStatus(p.OCRStatus, p.DeepReadingStatus),
			},
		}
		bundleKey := firstNonEmptyStr(p.ID, p.CiteKey)
		if bundleKey != "" && a.ws.OCRDir != "" {
			art := engine.LoadBundleArtifacts(a.ws.OCRDir, bundleKey)
			if len(art.Figures) > 0 {
				maxFigs := len(art.Figures)
				if maxFigs > 3 {
					maxFigs = 3
				}
				ev.MatchedFigures = art.Figures[:maxFigs]
			}
			if art.HasTranslation {
				if en, zh, sec, page, ok := art.MatchBilingualSnippet(query, ""); ok {
					if en != "" {
						ev.Snippet = truncateRunes(en, 180)
					}
					if zh != "" {
						ev.SnippetZH = truncateRunes(zh, 140)
					}
					ev.MatchedSection = sec
					ev.MatchedPage = page
				}
			}
		}
		out = append(out, ev)
	}
	return out
}

func (a *desktopApp) formatCitationOfflineFallback(paperIDs []string, styleID string) studio.CitationPreview {
	var papers []library.Paper
	if a.studioView != nil {
		papers = a.studioView.LibraryPapers.Peek()
	}
	cards := make([]engine.PaperCard, 0, len(paperIDs))
	for _, id := range paperIDs {
		if p := findLocalPaper(papers, id); p != nil {
			cards = append(cards, *p.ToPaperCard())
		}
	}
	if len(cards) == 0 {
		return studio.CitationPreview{StyleID: styleID}
	}
	plain := companion.ExportBibliography(cards, "nature")
	return studio.CitationPreview{
		StyleID:  styleID,
		Plain:    plain,
		Markdown: plain,
		HTML:     "<p>" + plain + "</p>",
		RTF:      `{\rtf1\ansi ` + strings.ReplaceAll(plain, `\`, `\\`) + `}`,
	}
}

func citeCacheKey(paperIDs []string, styleID string) string {
	return styleID + "\x00" + strings.Join(paperIDs, "\x00")
}

func (a *desktopApp) getCiteCache(paperIDs []string, styleID string) (studio.CitationPreview, bool) {
	key := citeCacheKey(paperIDs, styleID)
	a.mu.RLock()
	prev, ok := a.citeCache[key]
	a.mu.RUnlock()
	return prev, ok
}

func (a *desktopApp) putCiteCache(paperIDs []string, styleID string, prev studio.CitationPreview) {
	key := citeCacheKey(paperIDs, styleID)
	a.mu.Lock()
	if a.citeCache == nil || len(a.citeCache) >= maxCiteCacheEntries {
		a.citeCache = make(map[string]studio.CitationPreview, 32)
	}
	a.citeCache[key] = prev
	a.mu.Unlock()
}

func (a *desktopApp) clearCiteCache() {
	a.mu.Lock()
	clear(a.citeCache)
	a.mu.Unlock()
}

func (a *desktopApp) requireCoreAvailable() bool {
	if a.core != nil && a.core.Available() {
		return true
	}
	components.PushToast(ui.Toast{Title: "未检测到本地文献引擎组件，现有文献数据安全无损；请检查引擎路径。"})
	return false
}

func (a *desktopApp) setImportNotice(msg string, toast bool) {
	if a.studioView != nil {
		a.studioView.ImportBusy.Set(false)
		a.studioView.ImportStatus.Set(msg)
	}
	if toast {
		components.PushToast(ui.Toast{Title: msg})
	}
}

func (a *desktopApp) setStudioPulseBusy(label string, progress float32) {
	a.runOnUI(func() {
		if a.studioView == nil {
			return
		}
		pulse := a.studioView.Pulse.Peek()
		pulse.BusyLabel = label
		pulse.BusyProgress = progress
		a.studioView.Pulse.Set(pulse)
	})
}

func (a *desktopApp) clearStudioPulseBusyLocked() {
	if a.studioView == nil {
		return
	}
	pulse := a.studioView.Pulse.Peek()
	pulse.BusyLabel = ""
	pulse.BusyProgress = 0
	a.studioView.Pulse.Set(pulse)
}

func (a *desktopApp) pushToast(title string) {
	if strings.TrimSpace(title) == "" {
		return
	}
	a.runOnUI(func() {
		components.PushToast(ui.Toast{Title: title})
	})
}

func (a *desktopApp) pushFriendlyErrorToast(err error) {
	if err == nil {
		return
	}
	a.pushToast(uikit.FriendlyError(err))
}

func extractDiscoveredZoteroDir(res sdk.RunResult) string {
	if res.Metadata == nil {
		return ""
	}
	for _, key := range []string{"data_dir", "default_dir", "zotero_dir", "path"} {
		if s, ok := res.Metadata[key].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	for _, listKey := range []string{"directories", "candidates", "profiles"} {
		raw, ok := res.Metadata[listKey]
		if !ok || raw == nil {
			continue
		}
		if strs, ok := raw.([]string); ok {
			for _, s := range strs {
				if trimmed := strings.TrimSpace(s); trimmed != "" {
					return trimmed
				}
			}
		}
		if arr, ok := raw.([]any); ok {
			for _, item := range arr {
				switch v := item.(type) {
				case string:
					if trimmed := strings.TrimSpace(v); trimmed != "" {
						return trimmed
					}
				case map[string]any:
					for _, fk := range []string{"data_dir", "path", "dir"} {
						if s, ok := v[fk].(string); ok && strings.TrimSpace(s) != "" {
							return strings.TrimSpace(s)
						}
					}
				}
			}
		}
	}
	return ""
}

func decodeZoteroPreview(res sdk.RunResult, fallbackDir string) *studio.ZoteroPreviewInfo {
	var raw any = res.Metadata
	if res.Metadata != nil {
		if nested, ok := res.Metadata["preview"]; ok && nested != nil {
			raw = nested
		}
	}
	var wire struct {
		DataDir          string  `json:"data_dir"`
		TotalItems       int     `json:"total_items"`
		TotalCollections int     `json:"total_collections"`
		TotalAttachments int     `json:"total_attachments"`
		HasBBT           bool    `json:"has_bbt"`
		HasBetterBibTeX  bool    `json:"has_better_bibtex"`
		EstimatedSeconds float64 `json:"estimated_seconds"`
		Items            int     `json:"items"`
		Collections      int     `json:"collections"`
		Attachments      int     `json:"attachments"`
	}
	if b, err := json.Marshal(raw); err == nil {
		_ = json.Unmarshal(b, &wire)
	}
	out := &studio.ZoteroPreviewInfo{
		DataDir:          firstNonEmptyStr(wire.DataDir, fallbackDir),
		TotalItems:       wire.TotalItems,
		TotalCollections: wire.TotalCollections,
		TotalAttachments: wire.TotalAttachments,
		HasBBT:           wire.HasBBT || wire.HasBetterBibTeX,
		EstimatedSeconds: wire.EstimatedSeconds,
	}
	if out.TotalItems == 0 && wire.Items > 0 {
		out.TotalItems = wire.Items
	}
	if out.TotalCollections == 0 && wire.Collections > 0 {
		out.TotalCollections = wire.Collections
	}
	if out.TotalAttachments == 0 && wire.Attachments > 0 {
		out.TotalAttachments = wire.Attachments
	}
	return out
}

func decodeZoteroReport(res sdk.RunResult) *studio.ZoteroMigrateSummary {
	var raw any = res.Metadata
	if res.Metadata != nil {
		if nested, ok := res.Metadata["report"]; ok && nested != nil {
			raw = nested
		}
	}
	var wire struct {
		Imported          int      `json:"imported"`
		SkippedExisting   int      `json:"skipped_existing"`
		Skipped           int      `json:"skipped"`
		FoldersCreated    int      `json:"folders_created"`
		AttachmentsLinked int      `json:"attachments_linked"`
		CiteKeysPinned    int      `json:"cite_keys_pinned"`
		DurationMs        int64    `json:"duration_ms"`
		Warnings          []string `json:"warnings"`
	}
	if b, err := json.Marshal(raw); err == nil {
		_ = json.Unmarshal(b, &wire)
	}
	out := &studio.ZoteroMigrateSummary{
		Imported:          wire.Imported,
		SkippedExisting:   wire.SkippedExisting,
		FoldersCreated:    wire.FoldersCreated,
		AttachmentsLinked: wire.AttachmentsLinked,
		CiteKeysPinned:    wire.CiteKeysPinned,
		DurationMs:        wire.DurationMs,
		Warnings:          wire.Warnings,
	}
	if out.SkippedExisting == 0 && wire.Skipped > 0 {
		out.SkippedExisting = wire.Skipped
	}
	if out.DurationMs == 0 && res.Metrics != nil {
		out.DurationMs = int64(metaInt(res.Metrics, "duration_ms"))
	}
	if len(out.Warnings) == 0 && len(res.Warnings) > 0 {
		out.Warnings = append([]string(nil), res.Warnings...)
	}
	return out
}

func formatZoteroStageLabel(ev sdk.Event) string {
	stage := strings.ToLower(strings.TrimSpace(ev.Stage))
	var base string
	switch {
	case strings.Contains(stage, "snapshot"):
		base = "正在创建只读 Zotero 快照…"
	case strings.Contains(stage, "collection") || strings.Contains(stage, "folder"):
		base = "正在迁移课题集合结构…"
	case strings.Contains(stage, "attach") || strings.Contains(stage, "pdf"):
		base = "正在归档本地 PDF 附件…"
	case strings.Contains(stage, "item") || strings.Contains(stage, "paper"):
		base = "正在迁移文献条目与引用键…"
	case strings.Contains(stage, "finalize") || strings.Contains(stage, "sync"):
		base = "正在完成索引与 refs.bib 同步…"
	default:
		base = "正在迁移 Zotero 文献库…"
	}
	done := metaInt(ev.Payload, "done")
	if done == 0 {
		done = metaInt(ev.Payload, "processed")
	}
	total := metaInt(ev.Payload, "total")
	if total > 0 && done > 0 {
		return fmt.Sprintf("%s（%d / %d）", strings.TrimSuffix(base, "…"), done, total)
	}
	return base
}

func formatOCRStageLabel(ev sdk.Event) string {
	stage := strings.ToLower(strings.TrimSpace(ev.Stage))
	switch {
	case strings.Contains(stage, "extract") || strings.Contains(stage, "figure"):
		return "正在提取论文图表与表格…"
	case strings.Contains(stage, "layout") || strings.Contains(stage, "parse"):
		return "正在解析 PDF 版面结构…"
	case strings.Contains(stage, "render") || strings.Contains(stage, "write"):
		return "正在生成精读文档包…"
	default:
		return "正在执行全文精读解析…"
	}
}

func extractEventProgress(payload map[string]any) (float32, bool) {
	if payload == nil {
		return 0, false
	}
	if raw, ok := payload["progress"]; ok {
		if f, ok := asFloat64(raw); ok {
			if f > 1 {
				f = f / 100
			}
			if f < 0 {
				f = 0
			}
			if f > 1 {
				f = 1
			}
			return float32(f), true
		}
	}
	done := metaInt(payload, "done")
	if done == 0 {
		done = metaInt(payload, "processed")
	}
	total := metaInt(payload, "total")
	if total > 0 && done >= 0 {
		p := float32(done) / float32(total)
		if p > 1 {
			p = 1
		}
		return p, true
	}
	return 0, false
}

func findLocalPaper(papers []library.Paper, id string) *library.Paper {
	for i := range papers {
		if papers[i].ID == id || papers[i].CiteKey == id {
			p := papers[i]
			return &p
		}
	}
	return nil
}

func paperFromCard(card engine.PaperCard) library.Paper {
	creators := make([]library.Creator, 0, len(card.Authors))
	for _, a := range card.Authors {
		creators = append(creators, library.ParseCreatorString(a))
	}
	firstAuthor := ""
	if len(card.Authors) > 0 {
		firstAuthor = card.Authors[0]
	}
	return library.Paper{
		ID:               firstNonEmptyStr(card.ZoteroKey, card.CiteKey),
		CiteKey:          firstNonEmptyStr(card.CiteKey, card.ZoteroKey),
		ItemType:         library.ItemJournalArticle,
		Title:            card.Title,
		Creators:         creators,
		FirstAuthor:      firstAuthor,
		Year:             card.Year,
		Journal:          card.Venue,
		DOI:              card.DOI,
		Abstract:         card.Summary6D["overview"],
		ImpactFactor:     card.ImpactFactor,
		JournalPartition: card.JournalPartition,
	}
}

func isParsedStatus(ocrStatus, deepStatus string) bool {
	s := strings.ToLower(strings.TrimSpace(ocrStatus))
	d := strings.ToLower(strings.TrimSpace(deepStatus))
	return s == "done" || s == "ready" || s == "completed" ||
		d == "done" || d == "ready" || d == "completed"
}

func extractPaperTitleFromMeta(meta map[string]any) string {
	if meta == nil {
		return ""
	}
	if p, ok := meta["paper"].(map[string]any); ok {
		if t, ok := p["title"].(string); ok {
			return strings.TrimSpace(t)
		}
	}
	if t, ok := meta["title"].(string); ok {
		return strings.TrimSpace(t)
	}
	return ""
}

func metaBool(meta map[string]any, key string) bool {
	if meta == nil {
		return false
	}
	v, ok := meta[key].(bool)
	return ok && v
}

func metaInt(meta map[string]any, key string) int {
	if meta == nil {
		return 0
	}
	f, ok := asFloat64(meta[key])
	if !ok {
		return 0
	}
	return int(f)
}

func asFloat64(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func cleanStringList(vals []string) []string {
	out := make([]string, 0, len(vals))
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func truncateRunes(s string, maxLen int) string {
	rs := []rune(strings.TrimSpace(s))
	if maxLen <= 0 || len(rs) <= maxLen {
		return string(rs)
	}
	return string(rs[:maxLen]) + "…"
}
