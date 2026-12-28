package plugin

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/craft"
	"github.com/LLLin000/AsterUI/geo"
	"github.com/LLLin000/AsterUI/icons/lucide"
	"github.com/LLLin000/AsterUI/motion"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var paperURIMarkdownRe = regexp.MustCompile(`paper://[^\s)\]]+`)

// RenderSidebar renders the PaperForge literature workbench sidebar for either
// AsterLab's native 360px right drawer (`HostModeAsterLab`) or a floating
// Style-A companion notebook (`HostModeFloating`).
func RenderSidebar(st *Store, mode HostMode) {
	tok := PeekTokens()

	rootAttrs := []s.Attr{
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Overflow(s.Clip),
	}
	if mode == HostModeFloating {
		rootAttrs = append(rootAttrs, DynamicStyle(func(t Tokens) s.Attr {
			pal := ResolveSheetPalette(t)
			return s.Of(
				s.Background(pal.PageBg),
				s.Radius(float32(t.DialogRadius)),
				s.BorderWidth(1),
				s.BorderColor(pal.Border),
				s.Shadow(pal.Shadow1, pal.Shadow2),
			)
		}))
	} else {
		rootAttrs = append(rootAttrs, DynamicStyle(func(t Tokens) s.Attr {
			return s.Of(
				s.Background(t.SidebarBackground),
				s.BorderWidth(0, 0, 0, 1),
				s.BorderColor(t.BorderSubtle),
			)
		}))
	}

	ui.Column().Style(rootAttrs...).Children(func() {
		if mode == HostModeFloating {
			renderFloatingTopSpine(tok)
		}

		ui.Dynamic(func() {
			t := TrackedTokens()
			if !st.Installed.Get() {
				renderSidebarDormant(st, t)
				return
			}
			activeID := st.ActivePaperID.Get()
			if activeID != "" {
				if paper := st.FindPaperTracked(activeID); paper != nil {
					renderSidebarDetailWorkbench(st, t, *paper)
					return
				}
			}
			renderSidebarLibraryShell(st, t)
		})
	})
}

func renderFloatingTopSpine(tok Tokens) {
	const ringCount = 9
	// 1px specular architectural top rim
	ui.Box().Style(
		s.Position(s.Absolute),
		s.Top(0), s.Left(0), s.Right(0),
		s.Height(1),
		s.ZIndex(2),
		DynamicStyle(func(t Tokens) s.Attr {
			return s.Background(ResolveSheetPalette(t).RimTop)
		}),
	)

	ui.Row().DragWindow().Style(
		s.Width(s.Fill),
		s.Height(float32(tok.Spacing20)),
		s.Padding(0, float32(tok.Spacing20)),
		s.Align(s.End),
		s.Justify(s.SpaceBetween),
		s.NoShrink(true),
	).Children(func() {
		holeSize := float32(tok.Spacing8)
		for i := 0; i < ringCount; i++ {
			ui.Box().Style(
				s.Width(float32(tok.Spacing12)),
				s.Height(float32(tok.Spacing20)),
				s.Align(s.Center),
				s.Justify(s.End),
				s.Padding(0, 0, float32(tok.Spacing4), 0),
			).Children(func() {
				ui.Box().Style(
					s.Width(holeSize),
					s.Height(holeSize),
					s.BorderWidth(1),
					DynamicStyle(func(t Tokens) s.Attr {
						pal := ResolveSheetPalette(t)
						return s.Of(
							s.Radius(float32(t.PillRadius)),
							s.Background(pal.HoleBg),
							s.BorderColor(t.Line1),
						)
					}),
				)
				ui.Box().Style(
					s.Position(s.Absolute),
					s.Top(0),
					s.Width(2),
					s.Height(float32(tok.Spacing12)),
					DynamicStyle(func(t Tokens) s.Attr {
						pal := ResolveSheetPalette(t)
						return s.Of(
							s.Radius(float32(t.PillRadius)),
							s.Background(pal.WireColor),
						)
					}),
				)
			})
		}
	})
}

func renderSidebarDormant(st *Store, t Tokens) {
	ui.Column().Style(
		s.Width(s.Fill),
		s.Grow(1),
		s.Padding(float32(t.Spacing24), float32(t.Spacing16)),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Gap(float32(t.Spacing12)),
	).Children(func() {
		craft.IconBox(t.Tokens, lucide.BookOpen(), t.TextMuted)
		ui.Text("PaperForge 文献工作台未启用").Style(
			s.FontSize(float32(t.TextBody)),
			s.FontWeight(s.Semibold),
			s.TextColor(t.Text),
		)
		ui.Text("启用后即可管理本地文献合集、同步 Zotero 与弹窗精读批注。").Style(
			s.FontSize(float32(t.TextMeta)),
			s.TextColor(t.TextMuted),
		)
		components.ButtonWith("安装并启用", components.ButtonOptions{
			Variant:     components.ButtonPrimary,
			LeadingIcon: lucide.Download(),
		}).OnClick(func() {
			st.InstallAndEnable(nil)
		})
	})
}

func renderSidebarLibraryShell(st *Store, t Tokens) {
	// 1. Single 44px top bar: [全部 | 合集 | Zotero] + Search icon + Plus icon.
	renderSidebarTopBar(st, t)
	components.HairlineDivider()

	// 2. Optional lightweight local filter strip.
	ui.Show(st.LocalFilterOpen, func() {
		renderSidebarLocalFilter(st, t)
		components.HairlineDivider()
	})

	// 3. Optional universal import curtain (.pdf/.bib/.ris/.nbib + paste DOI/PMID/arXiv/BibTeX).
	ui.Show(st.CaptureOpen, func() {
		renderSidebarCaptureCurtain(st, t)
		components.HairlineDivider()
	})

	// 4. Live Breadcrumb + Current-Level Subfolders strip (in 合集 or Zotero mode).
	sourceMode := st.SourceMode.Get()
	if sourceMode == "local" || sourceMode == "zotero" {
		renderSidebarOrganizerStrip(st, t, sourceMode)
		components.HairlineDivider()
	}

	// 5. Scrollable paper list.
	ui.ScrollView().Style(
		s.Width(s.Fill),
		s.Grow(1),
		s.MinHeight(0),
	).Children(func() {
		ui.Dynamic(func() {
			tt := TrackedTokens()
			mode := st.SourceMode.Get()
			localCur := st.LocalCursor.Get()
			zotCur := st.ZoteroCursor.Get()
			smart := st.SmartFilter.Get()
			query := st.LocalFilterQuery.Get()
			papers := st.Papers.Get()
			folders := st.Folders.Get()
			memberships := st.Memberships.Get()
			basket := st.BasketIDs.Get()
			assignID := st.AssigningPaperID.Get()

			visible := filterVisiblePapers(papers, folders, memberships, mode, localCur, zotCur, smart, query)
			if len(visible) == 0 {
				ui.Column().Style(
					s.Width(s.Fill),
					s.Padding(float32(tt.Spacing24), float32(tt.Spacing16)),
					s.Align(s.Center),
					s.Gap(float32(tt.Spacing8)),
				).Children(func() {
					craft.IconBox(tt.Tokens, lucide.BookOpen(), tt.TextMuted)
					ui.Text("当前视图暂无文献").Style(
						s.FontSize(float32(tt.TextData)),
						s.TextColor(tt.TextMuted),
					)
				})
				return
			}

			localFolders := foldersForSource(folders, "local")
			ui.Column().Style(
				s.Width(s.Fill),
				s.Padding(float32(tt.Spacing4), float32(tt.Spacing8)),
				s.Gap(float32(tt.Spacing4)),
			).Children(func() {
				for _, item := range visible {
					p := item
					inBasket := slices.Contains(basket, p.ID)
					assignOpen := assignID == p.ID
					renderSidebarPaperRow(st, tt, p, mode, localCur, inBasket, assignOpen, localFolders, memberships)
				}
			})
		})
	})

	// 6. Optional Spring Citation Basket Sheet above the bottom dock.
	ui.Show(st.BasketOpen, func() {
		components.HairlineDivider()
		renderSidebarBasketSheet(st, t)
	})

	// 7. Quiet bottom dock (⌘O 全局检索 + 引文篮 N).
	components.HairlineDivider()
	renderSidebarBottomDock(st, t)
}

func renderSidebarTopBar(st *Store, t Tokens) {
	hasZotero := st.HasZoteroData()
	opts := []geo.SegmentIconOption[string]{
		{Value: "all", Icon: lucide.Layers(), Label: "全部", Short: "全部"},
		{Value: "local", Icon: lucide.Folder(), Label: "合集", Short: "合集"},
	}
	if hasZotero {
		opts = append(opts, geo.SegmentIconOption[string]{
			Value: "zotero", Icon: lucide.Library(), Label: "Zotero", Short: "Zotero",
		})
	} else if st.SourceMode.Peek() == "zotero" {
		st.SourceMode.Set("all")
	}

	ui.Row().Style(
		s.Width(s.Fill),
		s.MinHeight(t.Space(11)),
		s.Padding(float32(t.Spacing4), float32(t.Spacing8)),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Gap(float32(t.Spacing4)),
		s.NoShrink(true),
	).Children(func() {
		geo.SegmentIconBar(t.Tokens, st.SourceMode, opts,
			geo.WithSegmentLabel("文献来源视图"),
			geo.WithSegmentMode(geo.ModeAlwaysLabel),
		)

		ui.Row().Style(s.Align(s.Center), s.Gap(float32(t.Spacing4)), s.NoShrink(true)).Children(func() {
			filterVar := components.ButtonGhost
			if st.LocalFilterOpen.Get() {
				filterVar = components.ButtonSecondary
			}
			fBtn := components.IconButton(lucide.Search(), "当前列表筛选", filterVar).OnClick(func() {
				next := !st.LocalFilterOpen.Peek()
				st.LocalFilterOpen.Set(next)
				if !next {
					st.LocalFilterQuery.Set("")
					st.SmartFilter.Set("")
				}
			})
			components.Tooltip(fBtn, "当前列表筛选")

			capVar := components.ButtonGhost
			if st.CaptureOpen.Get() {
				capVar = components.ButtonSecondary
			}
			pBtn := components.IconButton(lucide.Plus(), "导入文献", capVar).OnClick(func() {
				st.CaptureOpen.Set(!st.CaptureOpen.Peek())
			})
			components.Tooltip(pBtn, "导入 PDF / DOI / BibTeX")
		})
	})
}

func renderSidebarLocalFilter(st *Store, t Tokens) {
	ui.Column().Style(
		motion.AccordionTransition(),
		s.Width(s.Fill),
		s.Padding(float32(t.Spacing8)),
		s.Gap(float32(t.Spacing8)),
		s.Background(t.Surface),
		s.NoShrink(true),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(float32(t.Spacing4))).Children(func() {
			tb := components.TextBox(st.LocalFilterQuery, components.TextBoxOptions{
				Placeholder: "筛选当前列表标题、作者或期刊…",
				Label:       "列表筛选",
			})
			tb.Style(s.Grow(1), s.MinWidth(0))

			components.ButtonWith("全局 ⌘O", components.ButtonOptions{
				Variant:     components.ButtonOutline,
				LeadingIcon: lucide.Globe(),
			}).OnClick(func() {
				q := st.LocalFilterQuery.Peek()
				st.CtrlOTab.Set("papers")
				st.CtrlOQuery.Set(q)
				if st.Host.OnOpenCtrlO != nil {
					st.Host.OnOpenCtrlO("papers", q)
				} else {
					st.Notify("已切换全局检索 ⌘O")
				}
			})
		})

		ui.Dynamic(func() {
			tt := TrackedTokens()
			cur := st.SmartFilter.Get()
			pills := []struct{ id, label string }{
				{"", "全部"},
				{"unread", "未读"},
				{"starred", "星标"},
				{"unparsed", "未解析"},
			}
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(float32(tt.Spacing4))).Children(func() {
				for _, pl := range pills {
					p := pl
					v := components.ButtonGhost
					if cur == p.id {
						v = components.ButtonSecondary
					}
					components.Button(p.label, v).OnClick(func() {
						st.SmartFilter.Set(p.id)
					})
				}
			})
		})
	})
}

func renderSidebarCaptureCurtain(st *Store, t Tokens) {
	ui.Column().Style(
		motion.AccordionTransition(),
		s.Width(s.Fill),
		s.Padding(float32(t.Spacing12)),
		s.Gap(float32(t.Spacing8)),
		s.Background(t.Surface),
		s.NoShrink(true),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
			ui.Text("快速导入文献").Style(
				s.FontSize(float32(t.TextMeta)),
				s.FontWeight(s.Semibold),
				s.TextColor(t.TextMuted),
			)
			components.ButtonWith("选择本地文件", components.ButtonOptions{
				Variant:     components.ButtonOutline,
				LeadingIcon: lucide.FileUp(),
			}).OnClick(func() {
				if testing.Testing() {
					return
				}
				go func() {
					paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
						Title:    "选择文献或题录文件",
						Multiple: true,
						Filters: []mygo.FileFilter{
							{Name: "文献与题录 (.pdf, .bib, .ris, .nbib)", Extensions: []string{"pdf", "bib", "ris", "nbib"}},
						},
					})
					if err == nil && len(paths) > 0 {
						picked := append([]string(nil), paths...)
						dispatchUI(func() {
							st.IngestLocalFiles(picked)
						})
					}
				}()
			})
		})

		ta := components.TextArea(st.CaptureText).
			Lines(3, 6).
			Placeholder("粘贴 DOI / PMID / arXiv / CSTR / BibTeX / RIS…")
		ta.Style(s.Width(s.Fill))

		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.End), s.Gap(float32(t.Spacing8))).Children(func() {
			components.Button("取消", components.ButtonGhost).OnClick(func() {
				st.CaptureOpen.Set(false)
			})
			components.ButtonWith("导入", components.ButtonOptions{
				Variant:     components.ButtonPrimary,
				LeadingIcon: lucide.Plus(),
			}).OnClick(func() {
				st.IngestCapturedText(st.CaptureText.Peek())
			})
		})
	})
}

func renderSidebarOrganizerStrip(st *Store, t Tokens, sourceMode string) {
	folders := st.Folders.Get()
	papers := st.Papers.Get()
	memberships := st.Memberships.Get()
	cfg := st.Config.Get()

	cursorID := st.LocalCursor.Get()
	rootLabel := "合集"
	if sourceMode == "zotero" {
		cursorID = st.ZoteroCursor.Get()
		rootLabel = "Zotero"
	}
	crumbs := folderBreadcrumb(folders, cursorID)
	children := childFolders(folders, sourceMode, cursorID)

	var currentFolder *Folder
	if sourceMode == "local" && cursorID != "" {
		for _, f := range folders {
			if f.ID == cursorID {
				cp := f
				currentFolder = &cp
				break
			}
		}
	}

	wsKey := st.CurrentWorkspaceKey()
	if wsKey == "" {
		wsKey = "default"
	}
	bm, hasBM := cfg.WorkspaceBookmarks[wsKey]
	isBookmarked := hasBM && bm.SourceMode == sourceMode && bm.FolderID == cursorID

	ui.Column().Style(
		s.Width(s.Fill),
		s.Padding(float32(t.Spacing8), float32(t.Spacing12)),
		s.Gap(float32(t.Spacing8)),
		s.Background(t.Surface),
		s.NoShrink(true),
	).Children(func() {
		// Breadcrumb line + right-hand contextual action.
		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(float32(t.Spacing4)),
		).Children(func() {
			// Left: clickable breadcrumb trail (no pogo-sticking dropdown).
			ui.Row().Style(s.Align(s.Center), s.Wrap(true), s.Gap(float32(t.Spacing4)), s.Grow(1), s.MinWidth(0)).Children(func() {
				if sourceMode == "zotero" {
					ui.Icon(lucide.Library()).Style(
						s.Width(float32(t.IconSm)),
						s.Height(float32(t.IconSm)),
						s.TextColor(t.TextMuted),
						s.NoShrink(true),
					)
				}
				ui.ButtonBase().Label(rootLabel).OnClick(func() {
					st.ManagingFolder.Set(false)
					st.ConfirmDeleteFolder.Set(false)
					if sourceMode == "local" {
						st.LocalCursor.Set("")
					} else {
						st.ZoteroCursor.Set("")
					}
				}).Style(
					s.Padding(0, float32(t.Spacing4)),
					s.Radius(float32(t.ControlRadius)),
					s.Hover(s.Background(t.GhostHover)),
				).Children(func() {
					fg := t.TextMuted
					if len(crumbs) == 0 {
						fg = t.Text
					}
					ui.Text(rootLabel).Style(
						s.FontSize(float32(t.TextMeta)),
						s.FontWeight(s.Semibold),
						s.TextColor(fg),
					)
				})

				for idx, c := range crumbs {
					crumb := c
					isLast := idx == len(crumbs)-1
					ui.Icon(lucide.ChevronRight()).Style(
						s.Width(float32(t.Spacing12)),
						s.Height(float32(t.Spacing12)),
						s.TextColor(t.TextMuted),
						s.NoShrink(true),
					)
					ui.ButtonBase().Label(crumb.Name).OnClick(func() {
						st.ManagingFolder.Set(false)
						st.ConfirmDeleteFolder.Set(false)
						if sourceMode == "local" {
							st.LocalCursor.Set(crumb.ID)
						} else {
							st.ZoteroCursor.Set(crumb.ID)
						}
					}).Style(
						s.Padding(0, float32(t.Spacing4)),
						s.Radius(float32(t.ControlRadius)),
						s.Hover(s.Background(t.GhostHover)),
					).Children(func() {
						fg := t.TextMuted
						if isLast {
							fg = t.Text
						}
						ui.Text(crumb.Name).Style(
							s.FontSize(float32(t.TextMeta)),
							s.FontWeight(s.Medium),
							s.TextColor(fg),
							s.SingleLine(true),
						)
					})
				}
			})

			// Right: Local (`+ 子合集` + `管理当前合集` + `记住为默认`) vs Zotero (`只读档案` pill).
			if sourceMode == "local" {
				ui.Row().Style(s.Align(s.Center), s.Gap(float32(t.Spacing4)), s.NoShrink(true)).Children(func() {
					pinIcon := lucide.Bookmark()
					pinTip := "记住为默认"
					pinVar := components.ButtonGhost
					if isBookmarked {
						pinTip = "已记住默认"
						pinVar = components.ButtonSecondary
					}
					bmBtn := components.IconButton(pinIcon, pinTip, pinVar).OnClick(func() {
						st.RememberCurrentViewAsBookmark()
					})
					components.Tooltip(bmBtn, pinTip)

					if currentFolder != nil {
						mgrVar := components.ButtonGhost
						if st.ManagingFolder.Get() {
							mgrVar = components.ButtonSecondary
						}
						mgrBtn := components.IconButton(lucide.SlidersHorizontal(), "管理当前合集", mgrVar).OnClick(func() {
							next := !st.ManagingFolder.Peek()
							st.ManagingFolder.Set(next)
							st.ConfirmDeleteFolder.Set(false)
							if next {
								st.AddingFolder.Set(false)
								st.EditFolderName.Set(currentFolder.Name)
								col := strings.TrimSpace(currentFolder.Color)
								if col == "" {
									col = "amber"
								}
								st.EditFolderColor.Set(col)
							}
						})
						components.Tooltip(mgrBtn, "管理当前合集")
					}

					components.ButtonWith("+ 子合集", components.ButtonOptions{
						Variant: components.ButtonGhost,
					}).OnClick(func() {
						st.ManagingFolder.Set(false)
						st.ConfirmDeleteFolder.Set(false)
						st.AddingFolder.Set(!st.AddingFolder.Peek())
					})
				})
			} else {
				ui.Row().Style(
					s.Padding(0, float32(t.Spacing8)),
					s.Height(float32(t.Spacing20)),
					s.Radius(float32(t.PillRadius)),
					s.Background(t.Fill1),
					s.BorderWidth(1),
					s.BorderColor(t.Line1),
					s.Align(s.Center),
					s.Gap(float32(t.Spacing4)),
					s.NoShrink(true),
				).Children(func() {
					ui.Icon(lucide.Lock()).Style(
						s.Width(float32(t.Spacing12)),
						s.Height(float32(t.Spacing12)),
						s.TextColor(t.TextMuted),
					)
					ui.Text("只读档案").Style(
						s.FontSize(float32(t.TextMeta)),
						s.TextColor(t.TextMuted),
					)
				})
			}
		})

		// Inline new subfolder creation form (local mode only).
		if sourceMode == "local" && st.AddingFolder.Get() {
			submitFolder := func() {
				name := strings.TrimSpace(st.NewFolderName.Peek())
				if name == "" {
					return
				}
				st.CreateLocalFolder(name, st.LocalCursor.Peek(), "")
				st.NewFolderName.Set("")
				st.AddingFolder.Set(false)
			}
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(float32(t.Spacing4))).Children(func() {
				tb := components.TextBox(st.NewFolderName, components.TextBoxOptions{
					Placeholder: "输入子合集名称…",
					Label:       "子合集名称",
				})
				tb.Style(s.Grow(1), s.MinWidth(0))
				tb.OnSubmit(submitFolder)
				components.Button("创建", components.ButtonPrimary).OnClick(submitFolder)
				components.IconButton(lucide.X(), "取消", components.ButtonGhost).OnClick(func() {
					st.AddingFolder.Set(false)
				})
			})
		}

		// Inline local collection management drawer (rename / color / safe delete).
		if sourceMode == "local" && currentFolder != nil && st.ManagingFolder.Get() {
			activeColor := st.EditFolderColor.Get()
			confirmDel := st.ConfirmDeleteFolder.Get()
			curID := currentFolder.ID
			submitRename := func() {
				st.RenameFolder(curID, st.EditFolderName.Peek(), st.EditFolderColor.Peek())
			}
			ui.Column().Style(
				motion.AccordionTransition(),
				s.Width(s.Fill),
				s.Padding(float32(t.Spacing8)),
				s.Radius(float32(t.ControlRadius)),
				s.Background(t.Canvas),
				s.BorderWidth(1),
				s.BorderColor(t.Line1),
				s.Gap(float32(t.Spacing8)),
			).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(float32(t.Spacing4))).Children(func() {
					tb := components.TextBox(st.EditFolderName, components.TextBoxOptions{
						Placeholder: "合集名称…",
						Label:       "重命名合集",
					})
					tb.Style(s.Grow(1), s.MinWidth(0))
					tb.OnSubmit(submitRename)
					components.Button("保存", components.ButtonPrimary).OnClick(submitRename)
					components.IconButton(lucide.X(), "关闭合集管理", components.ButtonGhost).OnClick(func() {
						st.ManagingFolder.Set(false)
						st.ConfirmDeleteFolder.Set(false)
					})
				})

				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(float32(t.Spacing8))).Children(func() {
					colors := []struct{ id, lbl string }{
						{"amber", "琥珀色"},
						{"sage", "苔绿色"},
						{"sky", "天蓝色"},
						{"rose", "朱砂色"},
						{"violet", "紫罗兰"},
						{"teal", "青绿色"},
					}
					ui.Row().Style(s.Align(s.Center), s.Gap(float32(t.Spacing4))).Children(func() {
						for _, cl := range colors {
							col := cl
							bd := s.Transparent
							if activeColor == col.id {
								bd = t.Text
							}
							ui.ButtonBase().Label("合集颜色 "+col.lbl).OnClick(func() {
								st.EditFolderColor.Set(col.id)
							}).Style(
								s.Width(float32(t.Spacing20)),
								s.Height(float32(t.Spacing20)),
								s.Radius(float32(t.PillRadius)),
								s.BorderWidth(2),
								s.BorderColor(bd),
								s.Align(s.Center),
								s.Justify(s.Center),
							).Children(func() {
								ui.Box().Style(
									s.Width(float32(t.Spacing12)),
									s.Height(float32(t.Spacing12)),
									s.Radius(float32(t.PillRadius)),
									s.Background(t.DotColor(col.id)),
								)
							})
						}
					})

					if !confirmDel {
						components.ButtonWith("删除合集", components.ButtonOptions{
							Variant:     components.ButtonGhost,
							LeadingIcon: lucide.Trash(),
						}).OnClick(func() {
							st.ConfirmDeleteFolder.Set(true)
						})
					}
				})

				if confirmDel {
					ui.Row().Style(
						s.Width(s.Fill),
						s.Wrap(true),
						s.Align(s.Center),
						s.Justify(s.SpaceBetween),
						s.Gap(float32(t.Spacing8)),
					).Children(func() {
						ui.Text("仅删除分类，文献完整保留在总库。").Style(
							s.FontSize(float32(t.TextMeta)),
							s.TextColor(t.TextMuted),
						)
						ui.Row().Style(s.Align(s.Center), s.Gap(float32(t.Spacing4))).Children(func() {
							components.Button("取消", components.ButtonGhost).OnClick(func() {
								st.ConfirmDeleteFolder.Set(false)
							})
							components.Button("确认删除合集", components.ButtonDanger).OnClick(func() {
								st.DeleteFolder(curID)
							})
						})
					})
				}
			})
		}

		// Current-level subfolder chips strip.
		if len(children) > 0 {
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(float32(t.Spacing4))).Children(func() {
				for _, ch := range children {
					sub := ch
					cnt := countPapersInFolder(papers, folders, memberships, sub.ID)
					ui.ButtonBase().Label(sub.Name).OnClick(func() {
						st.ManagingFolder.Set(false)
						st.ConfirmDeleteFolder.Set(false)
						if sourceMode == "local" {
							st.LocalCursor.Set(sub.ID)
						} else {
							st.ZoteroCursor.Set(sub.ID)
						}
					}).Style(
						motion.TactilePress(),
						s.Padding(float32(t.Spacing4), float32(t.Spacing8)),
						s.Radius(float32(t.ControlRadius)),
						s.Background(t.Fill1),
						s.BorderWidth(1),
						s.BorderColor(t.Line1),
						s.Direction(s.Horizontal),
						s.Align(s.Center),
						s.Gap(float32(t.Spacing4)),
						s.Hover(s.Background(t.GhostHover), s.BorderColor(t.BorderStrong)),
					).Children(func() {
						if sourceMode == "local" {
							ui.Box().Style(
								s.Width(float32(t.Spacing8)),
								s.Height(float32(t.Spacing8)),
								s.Radius(float32(t.PillRadius)),
								s.Background(t.DotColor(sub.Color)),
								s.NoShrink(true),
							)
						} else {
							ui.Icon(lucide.Folder()).Style(
								s.Width(float32(t.Spacing12)),
								s.Height(float32(t.Spacing12)),
								s.TextColor(t.TextMuted),
								s.NoShrink(true),
							)
						}
						ui.Text(sub.Name).Style(
							s.FontSize(float32(t.TextMeta)),
							s.FontWeight(s.Medium),
							s.TextColor(t.Text),
							s.SingleLine(true),
						)
						ui.Text(strconv.Itoa(cnt)).Style(
							s.FontSize(float32(t.TextMeta)),
							s.FontFeatures("tnum"),
							s.TextColor(t.TextMuted),
						)
					})
				}
			})
		}
	})
}

func renderSidebarPaperRow(
	st *Store,
	t Tokens,
	p Paper,
	sourceMode, localCursor string,
	inBasket, assignOpen bool,
	localFolders []Folder,
	memberships map[string][]string,
) {
	ui.Column().Style(
		s.Width(s.Fill),
		s.Padding(float32(t.Spacing8), float32(t.Spacing8)),
		s.Radius(float32(t.ControlRadius)),
		s.BorderWidth(0, 0, 1, 0),
		s.BorderColor(t.Line1),
		s.Gap(float32(t.Spacing4)),
		s.Hover(s.Background(t.Fill1)),
	).Children(func() {
		// Row 1: Unread dot + Title + Star toggle.
		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Start),
			s.Justify(s.SpaceBetween),
			s.Gap(float32(t.Spacing4)),
		).Children(func() {
			ui.ButtonBase().Label(p.Title).OnClick(func() {
				st.OpenPaperDetail(p.ID)
			}).Style(
				s.Grow(1),
				s.MinWidth(0),
				s.Direction(s.Horizontal),
				s.Align(s.Start),
				s.Gap(float32(t.Spacing4)),
			).Children(func() {
				if p.Unread {
					ui.Box().Style(
						s.Margin(float32(t.Spacing4), 0, 0, 0),
						s.Width(float32(t.Spacing8)),
						s.Height(float32(t.Spacing8)),
						s.Radius(float32(t.PillRadius)),
						s.Background(t.Accent),
						s.NoShrink(true),
					)
				}
				ui.Text(p.Title).Style(
					s.FontSize(float32(t.TextData)),
					s.FontWeight(s.Semibold),
					s.TextColor(t.Text),
				)
			})

			starColor := t.TextMuted
			starLabel := "加星标"
			if p.Starred {
				starColor = t.InkAmber
				starLabel = "取消星标"
			}
			ui.ButtonBase().Label(starLabel+" "+p.EffectiveCiteKey()).OnClick(func() {
				st.ToggleStar(p.ID)
			}).Style(
				s.Width(float32(t.Spacing24)),
				s.Height(float32(t.Spacing24)),
				s.Radius(float32(t.ControlRadius)),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.Hover(s.Background(t.GhostHover)),
				s.NoShrink(true),
			).Children(func() {
				ui.Icon(lucide.Star()).Style(
					s.Width(float32(t.IconSm)),
					s.Height(float32(t.IconSm)),
					s.TextColor(starColor),
				)
			})
		})

		// Row 2: Compact bibliographic meta line.
		meta := make([]string, 0, 5)
		if au := p.ShortAuthors(); au != "" {
			meta = append(meta, au)
		}
		if p.Year > 0 {
			meta = append(meta, strconv.Itoa(p.Year))
		}
		if p.Journal != "" {
			meta = append(meta, p.Journal)
		}
		if p.ImpactFactor > 0 {
			meta = append(meta, fmt.Sprintf("IF %.1f", p.ImpactFactor))
		}
		if p.AnnotationCount > 0 {
			meta = append(meta, fmt.Sprintf("%d 批注", p.AnnotationCount))
		}
		if !p.IsParsed() {
			meta = append(meta, "未解析")
		}
		ui.Text(strings.Join(meta, " · ")).Style(
			s.FontSize(float32(t.TextMeta)),
			s.FontFeatures("tnum"),
			s.TextColor(t.TextMuted),
			s.SingleLine(true),
			s.Ellipsis("…"),
		)

		// Row 3: Quiet inline actions.
		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(float32(t.Spacing4)),
		).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(float32(t.Spacing4))).Children(func() {
				components.Button("引用", components.ButtonGhost).OnClick(func() {
					cite := "[@" + p.EffectiveCiteKey() + "]"
					if st.Host.InsertCitation != nil {
						st.Host.InsertCitation(cite)
					} else {
						CopyText(cite)
					}
					st.Notify("已插入引文 " + cite)
				})

				bLbl := "+篮"
				bVar := components.ButtonGhost
				if inBasket {
					bLbl = "已在篮"
					bVar = components.ButtonSecondary
				}
				components.Button(bLbl, bVar).OnClick(func() {
					st.ToggleBasket(p.ID)
				})

				if sourceMode == "zotero" || sourceMode == "all" {
					assignVar := components.ButtonGhost
					if assignOpen {
						assignVar = components.ButtonSecondary
					}
					components.Button("+合集", assignVar).OnClick(func() {
						if st.AssigningPaperID.Peek() == p.ID {
							st.AssigningPaperID.Set("")
						} else {
							st.AssigningPaperID.Set(p.ID)
						}
					})
				}

				if sourceMode == "local" && localCursor != "" {
					components.Button("移出", components.ButtonGhost).OnClick(func() {
						st.UnassignPaperFromFolder(p.ID, localCursor)
					})
				}
			})

			ui.Text("@"+p.EffectiveCiteKey()).Style(
				s.FontSize(float32(t.TextMeta)),
				s.FontFeatures("tnum"),
				s.TextColor(t.TextMuted),
				s.SingleLine(true),
			)
		})

		// Inline `+合集` quick-assign drawer right inside the paper row.
		if assignOpen {
			ui.Column().Style(
				motion.AccordionTransition(),
				s.Width(s.Fill),
				s.Padding(float32(t.Spacing8)),
				s.Radius(float32(t.ControlRadius)),
				s.Background(t.Surface),
				s.BorderWidth(1),
				s.BorderColor(t.Line1),
				s.Gap(float32(t.Spacing4)),
			).Children(func() {
				ui.Text("收入本地合集（不影响 Zotero 只读档案）").Style(
					s.FontSize(float32(t.TextMeta)),
					s.TextColor(t.TextMuted),
				)
				ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(float32(t.Spacing4))).Children(func() {
					curFolders := memberships[p.ID]
					for _, lf := range localFolders {
						f := lf
						member := slices.Contains(curFolders, f.ID)
						bg := t.Fill1
						bd := t.Line1
						if member {
							bg = t.AccentSoftBg
							bd = t.BorderSelected
						}
						ui.ButtonBase().Label("加入合集 "+f.Name).OnClick(func() {
							if member {
								st.UnassignPaperFromFolder(p.ID, f.ID)
							} else {
								st.AssignPaperToFolder(p.ID, f.ID)
							}
						}).Style(
							s.Padding(float32(t.Spacing4), float32(t.Spacing8)),
							s.Radius(float32(t.ControlRadius)),
							s.Background(bg),
							s.BorderWidth(1),
							s.BorderColor(bd),
							s.Direction(s.Horizontal),
							s.Align(s.Center),
							s.Gap(float32(t.Spacing4)),
						).Children(func() {
							ui.Box().Style(
								s.Width(float32(t.Spacing8)),
								s.Height(float32(t.Spacing8)),
								s.Radius(float32(t.PillRadius)),
								s.Background(t.DotColor(f.Color)),
							)
							ui.Text(f.Name).Style(
								s.FontSize(float32(t.TextMeta)),
								s.TextColor(t.Text),
							)
							if member {
								ui.Icon(lucide.Check()).Style(
									s.Width(float32(t.Spacing12)),
									s.Height(float32(t.Spacing12)),
									s.TextColor(t.Accent),
								)
							}
						})
					}
				})
			})
		}
	})
}

func renderSidebarBasketSheet(st *Store, t Tokens) {
	ui.Column().Style(
		motion.FloatingBarTransition(),
		s.Width(s.Fill),
		s.Padding(float32(t.Spacing12)),
		s.Gap(float32(t.Spacing8)),
		s.Background(t.Surface),
		s.NoShrink(true),
	).Children(func() {
		ui.Dynamic(func() {
			tt := TrackedTokens()
			ids := st.BasketIDs.Get()
			styleID := st.CiteStyle.Get()

			ui.Row().Style(
				s.Width(s.Fill),
				s.Align(s.Center),
				s.Justify(s.SpaceBetween),
				s.Gap(float32(tt.Spacing8)),
			).Children(func() {
				ui.Text(fmt.Sprintf("引文篮 (%d)", len(ids))).Style(
					s.FontSize(float32(tt.TextData)),
					s.FontWeight(s.Semibold),
					s.FontFeatures("tnum"),
					s.TextColor(tt.Text),
				)
				components.Select(st.CiteStyle, []components.SelectOption[string]{
					{Value: "gbt7714", Label: "GB/T 7714-2025"},
					{Value: "nature", Label: "Nature"},
					{Value: "apa7", Label: "APA 7th"},
					{Value: "bibtex", Label: "BibTeX"},
				}, "引文格式")
			})

			if len(ids) == 0 {
				ui.Text("点选文献行的「+篮」收集本篇参考文献").Style(
					s.FontSize(float32(tt.TextMeta)),
					s.TextColor(tt.TextMuted),
				)
				return
			}

			for _, id := range ids {
				pid := id
				p := st.FindPaperTracked(pid)
				if p == nil {
					continue
				}
				ui.Row().Style(
					s.Width(s.Fill),
					s.Align(s.Center),
					s.Justify(s.SpaceBetween),
					s.Gap(float32(tt.Spacing4)),
				).Children(func() {
					ui.Text("@"+p.EffectiveCiteKey()+" · "+p.Title).Style(
						s.FontSize(float32(tt.TextMeta)),
						s.TextColor(tt.Text),
						s.Grow(1),
						s.MinWidth(0),
						s.SingleLine(true),
						s.Ellipsis("…"),
					)
					components.IconButton(lucide.X(), "移出引文篮", components.ButtonGhost).OnClick(func() {
						st.ToggleBasket(pid)
					})
				})
			}

			preview := st.FormatBasketBibliography(styleID)
			ui.Box().Style(
				s.Width(s.Fill),
				s.Padding(float32(tt.Spacing8)),
				s.Radius(float32(tt.ControlRadius)),
				s.Background(tt.RecessedWell),
				s.BorderWidth(1),
				s.BorderColor(tt.Line1),
			).Children(func() {
				ui.Text(preview).Style(
					s.FontSize(float32(tt.TextMeta)),
					s.TextColor(tt.TextMuted),
				)
			})

			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), s.Justify(s.End), s.Gap(float32(tt.Spacing8))).Children(func() {
				components.Button("清空", components.ButtonGhost).OnClick(func() {
					st.ClearBasket()
				})
				copyVar := components.ButtonPrimary
				if st.Host.InsertCitation != nil {
					copyVar = components.ButtonOutline
				}
				components.ButtonWith("复制全部", components.ButtonOptions{
					Variant:     copyVar,
					LeadingIcon: lucide.Copy(),
				}).OnClick(func() {
					text := st.FormatBasketBibliography(st.CiteStyle.Peek())
					CopyText(text)
					st.Notify("已复制全部参考文献")
				})
				if st.Host.InsertCitation != nil {
					components.ButtonWith("插入当前文档", components.ButtonOptions{
						Variant:     components.ButtonPrimary,
						LeadingIcon: lucide.Quote(),
					}).OnClick(func() {
						text := st.FormatBasketBibliography(st.CiteStyle.Peek())
						if strings.TrimSpace(text) == "" {
							return
						}
						st.Host.InsertCitation(text)
						st.Notify("已将引文篮插入当前文档")
					})
				}
			})
		})
	})
}

func renderSidebarBottomDock(st *Store, t Tokens) {
	ui.Row().Style(
		s.Width(s.Fill),
		s.MinHeight(t.Space(10)),
		s.Padding(float32(t.Spacing4), float32(t.Spacing8)),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Gap(float32(t.Spacing8)),
		s.NoShrink(true),
	).Children(func() {
		components.ButtonWith("⌘O 全局检索", components.ButtonOptions{
			Variant:     components.ButtonGhost,
			LeadingIcon: lucide.Search(),
		}).OnClick(func() {
			st.CtrlOTab.Set("papers")
			if st.Host.OnOpenCtrlO != nil {
				st.Host.OnOpenCtrlO("papers", "")
			} else {
				st.Notify("打开全局 ⌘O 检索")
			}
		})

		ui.Dynamic(func() {
			n := len(st.BasketIDs.Get())
			open := st.BasketOpen.Get()
			trail := lucide.ChevronUp()
			if open {
				trail = lucide.ChevronDown()
			}
			v := components.ButtonOutline
			if open {
				v = components.ButtonSecondary
			}
			components.ButtonWith(fmt.Sprintf("引文篮 %d", n), components.ButtonOptions{
				Variant:      v,
				LeadingIcon:  lucide.Quote(),
				TrailingIcon: trail,
			}).OnClick(func() {
				st.BasketOpen.Set(!st.BasketOpen.Peek())
			})
		})
	})
}

// --- Push-Slide Detail Workbench ---

func renderSidebarDetailWorkbench(st *Store, t Tokens, p Paper) {
	// Top bar: ← 返回 · @citekey · Star · [阅读批注].
	ui.Row().Style(
		s.Width(s.Fill),
		s.MinHeight(t.Space(11)),
		s.Padding(float32(t.Spacing4), float32(t.Spacing8)),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Gap(float32(t.Spacing4)),
		s.NoShrink(true),
	).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(float32(t.Spacing4)), s.Grow(1), s.MinWidth(0)).Children(func() {
			components.ButtonWith("返回", components.ButtonOptions{
				Variant:     components.ButtonGhost,
				LeadingIcon: lucide.ArrowLeft(),
			}).OnClick(func() {
				st.ActivePaperID.Set("")
			})
			ui.Text("@"+p.EffectiveCiteKey()).Style(
				s.FontSize(float32(t.TextMeta)),
				s.FontWeight(s.Medium),
				s.FontFeatures("tnum"),
				s.TextColor(t.TextMuted),
				s.SingleLine(true),
				s.Ellipsis("…"),
			)
		})

		ui.Row().Style(s.Align(s.Center), s.Gap(float32(t.Spacing4)), s.NoShrink(true)).Children(func() {
			starCol := t.TextMuted
			if p.Starred {
				starCol = t.InkAmber
			}
			ui.ButtonBase().Label("星标切换").OnClick(func() {
				st.ToggleStar(p.ID)
			}).Style(
				s.Width(float32(t.Spacing24)),
				s.Height(float32(t.Spacing24)),
				s.Radius(float32(t.ControlRadius)),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.Hover(s.Background(t.GhostHover)),
			).Children(func() {
				ui.Icon(lucide.Star()).Style(
					s.Width(float32(t.IconSm)),
					s.Height(float32(t.IconSm)),
					s.TextColor(starCol),
				)
			})

			components.ButtonWith("阅读批注", components.ButtonOptions{
				Variant:     components.ButtonPrimary,
				LeadingIcon: lucide.BookOpen(),
			}).OnClick(func() {
				OpenPDFReader(st, p.ID, ReaderOpenOptions{
					PaperTheme: st.Config.Peek().DefaultPaperTheme,
				})
			})
		})
	})

	components.HairlineDivider()

	// Compact paper masthead + 4-tab bar.
	ui.Column().Style(
		s.Width(s.Fill),
		s.Padding(float32(t.Spacing12), float32(t.Spacing12), float32(t.Spacing8), float32(t.Spacing12)),
		s.Gap(float32(t.Spacing8)),
		s.NoShrink(true),
	).Children(func() {
		ui.Text(p.Title).Style(
			s.FontSize(float32(t.TextBody)),
			s.FontWeight(s.Semibold),
			s.TextColor(t.Text),
		)
		meta := make([]string, 0, 4)
		if len(p.Authors) > 0 {
			meta = append(meta, strings.Join(p.Authors, ", "))
		}
		if p.Journal != "" {
			meta = append(meta, p.Journal)
		}
		if p.Year > 0 {
			meta = append(meta, strconv.Itoa(p.Year))
		}
		if p.ImpactFactor > 0 {
			meta = append(meta, fmt.Sprintf("IF %.1f", p.ImpactFactor))
		}
		ui.Text(strings.Join(meta, " · ")).Style(
			s.FontSize(float32(t.TextMeta)),
			s.FontFeatures("tnum"),
			s.TextColor(t.TextMuted),
		)

		geo.SegmentIconBar(t.Tokens, st.DetailTab, []geo.SegmentIconOption[int]{
			{Value: 0, Icon: lucide.FileText(), Label: "原文", Short: "原文"},
			{Value: 1, Icon: lucide.Image(), Label: "图表", Short: "图表"},
			{Value: 2, Icon: lucide.StickyNote(), Label: "笔记", Short: "笔记"},
			{Value: 3, Icon: lucide.Quote(), Label: "题录", Short: "题录"},
		}, geo.WithSegmentLabel("文献详情页签"), geo.WithSegmentMode(geo.ModeAlwaysLabel))
	})

	components.HairlineDivider()

	// Scrollable active tab body.
	ui.ScrollView().Style(
		s.Width(s.Fill),
		s.Grow(1),
		s.MinHeight(0),
	).Children(func() {
		ui.Column().Style(
			s.Width(s.Fill),
			s.Padding(float32(t.Spacing12)),
			s.Gap(float32(t.Spacing12)),
		).Children(func() {
			ui.Dynamic(func() {
				tt := TrackedTokens()
				switch st.DetailTab.Get() {
				case 1:
					renderDetailFiguresTab(st, tt, p)
				case 2:
					renderDetailNotesTab(st, tt, p)
				case 3:
					renderDetailBibTab(st, tt, p)
				default:
					renderDetailFullTextTab(st, tt, p)
				}
			})
		})
	})
}

func renderHonestOCRGateCard(st *Store, t Tokens, p Paper) {
	cfg := st.Config.Get()
	configured := cfg.OCRConfigured(st.Host.ResolveModelRole)
	running := st.ReaderOCRRunning.Get()
	statusMsg := strings.TrimSpace(st.ReaderOCRStatus.Get())

	craft.ElevationCard(t.Tokens).Style(
		s.Width(s.Fill),
		s.Padding(float32(t.Spacing12)),
		s.Gap(float32(t.Spacing8)),
	).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(float32(t.Spacing8))).Children(func() {
			geo.StatusGlyph(t.Tokens, geo.StatusPlanned, geo.WithStatusSize(float32(t.Spacing8)))
			ui.Text("尚未完成云端深度解析").Style(
				s.FontSize(float32(t.TextData)),
				s.FontWeight(s.Semibold),
				s.TextColor(t.Text),
			)
		})
		if !p.HasPDF {
			ui.Text("该文献尚未关联本地 PDF，请先关联 PDF 文件后再进行原文阅读或云端解析。").Style(
				s.FontSize(float32(t.TextMeta)),
				s.TextColor(t.TextMuted),
			)
			renderAttachLocalPDFButton(st, p, components.ButtonPrimary)
			return
		}
		if !configured {
			ui.Text("需先配置云端 PaddleOCR 或 MinerU 凭据，才可提取结构化双语正文与图表。原版 PDF 仍可直接打开批注。").Style(
				s.FontSize(float32(t.TextMeta)),
				s.TextColor(t.TextMuted),
			)
			components.ButtonWith("前往设置配置 OCR", components.ButtonOptions{
				Variant:     components.ButtonPrimary,
				LeadingIcon: lucide.Settings(),
			}).OnClick(func() {
				if st.OnOpenSettings != nil {
					st.OnOpenSettings()
				} else {
					st.Notify("请在「设置 -> 文档深度解析（OCR）」配置 PaddleOCR 或 MinerU")
				}
			})
		} else if running {
			msg := statusMsg
			if msg == "" {
				msg = "正在执行云端深度解析，完成后自动刷新正文与图表…"
			}
			ui.Text(msg).Style(
				s.FontSize(float32(t.TextMeta)),
				s.TextColor(t.TextMuted),
			)
			components.ButtonWith("解析中…", components.ButtonOptions{
				Variant:     components.ButtonSecondary,
				LeadingIcon: lucide.RefreshCw(),
			}).OnClick(func() {})
		} else {
			ui.Text("云端 OCR 凭据已就绪，可立即解析此 PDF。").Style(
				s.FontSize(float32(t.TextMeta)),
				s.TextColor(t.TextMuted),
			)
			components.ButtonWith("开始云端解析", components.ButtonOptions{
				Variant:     components.ButtonPrimary,
				LeadingIcon: lucide.Sparkles(),
			}).OnClick(func() {
				st.RunCloudOCR(p.ID)
			})
		}
	})
}

func renderAttachLocalPDFButton(st *Store, p Paper, variant components.ButtonVariant) {
	components.ButtonWith("关联本地 PDF", components.ButtonOptions{
		Variant:     variant,
		LeadingIcon: lucide.FileUp(),
	}).OnClick(func() {
		if testing.Testing() {
			return
		}
		paperID := p.ID
		go func() {
			paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
				Title:    "选择关联的本地 PDF 文件",
				Multiple: false,
				Filters: []mygo.FileFilter{
					{Name: "PDF 文献 (.pdf)", Extensions: []string{"pdf"}},
				},
			})
			if err == nil && len(paths) > 0 {
				picked := paths[0]
				dispatchUI(func() {
					st.AttachLocalPDF(paperID, picked)
				})
			}
		}()
	})
}

func renderDetailFullTextTab(st *Store, t Tokens, p Paper) {
	if !p.IsParsed() {
		renderHonestOCRGateCard(st, t, p)
		if strings.TrimSpace(p.Abstract) != "" {
			ui.Column().Style(s.Width(s.Fill), s.Gap(float32(t.Spacing4))).Children(func() {
				ui.Text("摘要").Style(
					s.FontSize(float32(t.TextMeta)),
					s.FontWeight(s.Semibold),
					s.TextColor(t.TextMuted),
				)
				ui.Text(p.Abstract).Style(
					s.FontSize(float32(t.TextData)),
					s.TextColor(t.Text),
				)
			})
		}
		return
	}

	lang := st.DetailLang.Get()
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
		geo.SegmentIconBar(t.Tokens, st.DetailLang, []geo.SegmentIconOption[string]{
			{Value: "bi", Icon: lucide.Columns2(), Label: "双语", Short: "双语"},
			{Value: "en", Icon: lucide.FileText(), Label: "原文", Short: "原文"},
			{Value: "zh", Icon: lucide.Languages(), Label: "译文", Short: "译文"},
		}, geo.WithSegmentLabel("显示语言"), geo.WithSegmentMode(geo.ModeAlwaysLabel))
	})

	blocks := st.BlocksForPaper(p.ID)
	for _, blk := range blocks {
		b := blk
		ui.Column().Style(
			s.Width(s.Fill),
			s.Padding(float32(t.Spacing8), 0),
			s.BorderWidth(0, 0, 1, 0),
			s.BorderColor(t.Line1),
			s.Gap(float32(t.Spacing4)),
		).Children(func() {
			if b.Heading != "" {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(float32(t.Spacing4))).Children(func() {
					ui.Text(b.Heading).Style(
						s.FontSize(float32(t.TextData)),
						s.FontWeight(s.Semibold),
						s.TextColor(t.Text),
						s.Grow(1),
						s.MinWidth(0),
					)
					components.Button(fmt.Sprintf("p.%d", b.Page), components.ButtonGhost).OnClick(func() {
						OpenPDFReader(st, p.ID, ReaderOpenOptions{Page: b.Page})
					})
				})
			}
			if lang == "bi" || lang == "en" {
				ui.Text(b.Source).Style(
					s.FontSize(float32(t.TextData)),
					s.TextColor(t.Text),
				)
			}
			if (lang == "bi" || lang == "zh") && strings.TrimSpace(b.Target) != "" {
				ui.Box().Style(
					s.Width(s.Fill),
					s.Padding(float32(t.Spacing4), float32(t.Spacing8)),
					s.BorderWidth(0, 0, 0, 2),
					s.BorderColor(t.Line3),
					s.Background(t.Fill1),
				).Children(func() {
					ui.Text(b.Target).Style(
						s.FontSize(float32(t.TextData)),
						s.TextColor(t.TextMuted),
					)
				})
			}
		})
	}
}

func renderDetailFiguresTab(st *Store, t Tokens, p Paper) {
	if !p.IsParsed() {
		renderHonestOCRGateCard(st, t, p)
		return
	}
	blocks := st.BlocksForPaper(p.ID)
	count := 0
	for _, blk := range blocks {
		if strings.TrimSpace(blk.FigureLabel) == "" {
			continue
		}
		count++
		b := blk
		craft.ElevationCard(t.Tokens).Style(
			s.Width(s.Fill),
			s.Padding(float32(t.Spacing12)),
			s.Gap(float32(t.Spacing8)),
		).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(float32(t.Spacing4))).Children(func() {
					ui.Icon(lucide.Image()).Style(
						s.Width(float32(t.IconSm)),
						s.Height(float32(t.IconSm)),
						s.TextColor(t.Accent),
					)
					ui.Text(b.FigureLabel).Style(
						s.FontSize(float32(t.TextData)),
						s.FontWeight(s.Semibold),
						s.FontFeatures("tnum"),
						s.TextColor(t.Text),
					)
				})
				components.Button("定位原页", components.ButtonOutline).OnClick(func() {
					OpenPDFReader(st, p.ID, ReaderOpenOptions{Page: b.Page})
				})
			})
			ui.Text(b.FigureCaption).Style(
				s.FontSize(float32(t.TextMeta)),
				s.TextColor(t.TextMuted),
			)
		})
	}
	if count == 0 {
		ui.Text("本文献暂无已提取图表").Style(
			s.FontSize(float32(t.TextMeta)),
			s.TextColor(t.TextMuted),
		)
	}
}

func renderDetailNotesTab(st *Store, t Tokens, p Paper) {
	notePath := st.NotePath.Get()
	if notePath == "" {
		notePath = filepath.Join("~/.paperforge/notes", p.NoteFilename())
	}
	preview := st.NotePreview.Get()

	// File path & actions bar.
	ui.Column().Style(s.Width(s.Fill), s.Gap(float32(t.Spacing8))).Children(func() {
		ui.Text(notePath).Style(
			s.FontSize(float32(t.TextMeta)),
			s.TextColor(t.TextMuted),
			s.SingleLine(true),
			s.Ellipsis("…"),
		)
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(float32(t.Spacing4))).Children(func() {
			toggleLbl := "预览"
			toggleIcon := lucide.Eye()
			if preview {
				toggleLbl = "编辑"
				toggleIcon = lucide.Pencil()
			}
			components.ButtonWith(toggleLbl, components.ButtonOptions{
				Variant:     components.ButtonSecondary,
				LeadingIcon: toggleIcon,
			}).OnClick(func() {
				st.NotePreview.Set(!st.NotePreview.Peek())
			})

			components.ButtonWith("主区打开", components.ButtonOptions{
				Variant:     components.ButtonOutline,
				LeadingIcon: lucide.ExternalLink(),
			}).OnClick(func() {
				st.SaveActiveNote(p.ID)
				if st.Host.OpenMarkdownFile != nil {
					st.Host.OpenMarkdownFile(st.NotePath.Peek())
				} else if st.Runtime != nil {
					st.Runtime.OpenSystemPath(st.NotePath.Peek())
				}
			})

			components.ButtonWith("存入工作区", components.ButtonOptions{
				Variant:     components.ButtonOutline,
				LeadingIcon: lucide.Copy(),
			}).OnClick(func() {
				st.SaveActiveNote(p.ID)
				if st.Host.CopyToWorkspace != nil {
					if err := st.Host.CopyToWorkspace(st.NotePath.Peek(), p.NoteFilename()); err != nil {
						st.Notify("存入工作区失败: " + err.Error())
					} else {
						st.Notify("已复制笔记副本至当前工作区")
					}
				} else {
					st.Notify("已准备复制 " + p.NoteFilename() + " 至工作区")
				}
			})
		})
	})

	if !preview {
		ta := components.TextArea(st.NoteContent).
			Lines(10, 20).
			Placeholder("# 精读笔记 (纯 Markdown)…")
		ta.Style(s.Width(s.Fill))
		ui.Row().Style(s.Width(s.Fill), s.Justify(s.End)).Children(func() {
			components.ButtonWith("保存笔记", components.ButtonOptions{
				Variant:     components.ButtonPrimary,
				LeadingIcon: lucide.Save(),
			}).OnClick(func() {
				st.SaveActiveNote(p.ID)
			})
		})
		return
	}

	// Markdown preview with clickable `paper://doc/<citekey>/page/<n>` and `paper://<citekey>?p=<n>&annot=<id>` back-anchors.
	renderMarkdownNotePreview(st, t, st.NoteContent.Get())
}

func renderMarkdownNotePreview(st *Store, t Tokens, md string) {
	lines := strings.Split(strings.TrimSpace(md), "\n")
	if len(lines) == 0 || (len(lines) == 1 && strings.TrimSpace(lines[0]) == "") {
		ui.Text("暂无笔记内容。点击「编辑」撰写，或在弹窗 PDF 阅读器中划词批注自动同步。").Style(
			s.FontSize(float32(t.TextMeta)),
			s.TextColor(t.TextMuted),
		)
		return
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(float32(t.Spacing8))).Children(func() {
		for _, rawLine := range lines {
			line := strings.TrimSpace(rawLine)
			if line == "" {
				continue
			}
			uris := paperURIMarkdownRe.FindAllString(line, -1)
			display := line
			isHeading := strings.HasPrefix(display, "#")
			isQuote := strings.HasPrefix(display, ">")
			if isHeading {
				display = strings.TrimSpace(strings.TrimLeft(display, "#"))
			}
			if isQuote {
				display = strings.TrimSpace(strings.TrimPrefix(display, ">"))
			}

			blockAttrs := []s.Attr{s.Width(s.Fill), s.Gap(float32(t.Spacing4))}
			if isQuote {
				blockAttrs = append(blockAttrs,
					s.Padding(float32(t.Spacing4), float32(t.Spacing8)),
					s.BorderWidth(0, 0, 0, 2),
					s.BorderColor(t.InkAmber),
					s.Background(t.Fill1),
				)
			}
			ui.Column().Style(blockAttrs...).Children(func() {
				txtSize := float32(t.TextData)
				weight := s.Regular
				if isHeading {
					txtSize = float32(t.TextBody)
					weight = s.Semibold
				}
				ui.Text(display).Style(
					s.FontSize(txtSize),
					s.FontWeight(weight),
					s.TextColor(t.Text),
				)
				if len(uris) > 0 {
					ui.Row().Style(s.Wrap(true), s.Gap(float32(t.Spacing4))).Children(func() {
						for _, u := range uris {
							targetURI := u
							components.ButtonWith("回跳原页 · "+shortAnchorLabel(targetURI), components.ButtonOptions{
								Variant:     components.ButtonGhost,
								LeadingIcon: lucide.Link(),
							}).OnClick(func() {
								if st.OpenPaperURI(targetURI) {
									OpenPDFReader(st, st.ReaderActiveID.Peek(), ReaderOpenOptions{
										Page:      st.ReaderPage.Peek(),
										AnnotID:   st.ReaderFocusedAnnotID.Peek(),
										OpenNotes: st.ReaderNoteOpen.Peek(),
									})
								}
							})
						}
					})
				}
			})
		}
	})
}

func shortAnchorLabel(rawURI string) string {
	if _, page, _, ok := parsePaperURI(rawURI); ok && page > 0 {
		return fmt.Sprintf("p.%d", page)
	}
	return rawURI
}

func renderDetailBibTab(st *Store, t Tokens, p Paper) {
	// CiteKey + Lock / LockOpen toggle.
	ui.Row().Style(
		s.Width(s.Fill),
		s.Padding(float32(t.Spacing8), float32(t.Spacing12)),
		s.Radius(float32(t.ControlRadius)),
		s.Background(t.Surface),
		s.BorderWidth(1),
		s.BorderColor(t.Line1),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Gap(float32(t.Spacing8)),
	).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
			ui.Text("CiteKey").Style(
				s.FontSize(float32(t.TextMeta)),
				s.TextColor(t.TextMuted),
			)
			ui.Text("@"+p.EffectiveCiteKey()).Style(
				s.FontSize(float32(t.TextData)),
				s.FontWeight(s.Semibold),
				s.FontFeatures("tnum"),
				s.TextColor(t.Text),
			)
		})
		lockIcon := lucide.LockOpen()
		lockTip := "锁定 CiteKey"
		lockVar := components.ButtonGhost
		if p.CiteKeyPinned {
			lockIcon = lucide.Lock()
			lockTip = "解锁 CiteKey"
			lockVar = components.ButtonSecondary
		}
		lBtn := components.IconButton(lockIcon, lockTip, lockVar).OnClick(func() {
			st.ToggleCiteKeyPin(p.ID)
		})
		components.Tooltip(lBtn, lockTip)
	})

	// Metadata fields list.
	fields := []struct{ k, v string }{
		{"期刊", p.Journal},
		{"年份", strconv.Itoa(p.Year)},
		{"卷 / 期 / 页", strings.TrimSpace(strings.Join(nonEmptyStrings(p.Volume, p.Issue, p.Pages), " / "))},
		{"DOI", p.DOI},
		{"CSTR", p.CSTR},
		{"分区", p.JournalPartition},
	}
	ui.Column().Style(
		s.Width(s.Fill),
		s.Radius(float32(t.ControlRadius)),
		s.Background(t.Surface),
		s.BorderWidth(1),
		s.BorderColor(t.Line1),
	).Children(func() {
		for _, f := range fields {
			if strings.TrimSpace(f.v) == "" || f.v == "0" {
				continue
			}
			ui.Row().Style(
				s.Width(s.Fill),
				s.Padding(float32(t.Spacing8), float32(t.Spacing12)),
				s.BorderWidth(0, 0, 1, 0),
				s.BorderColor(t.Line1),
				s.Align(s.Center),
				s.Justify(s.SpaceBetween),
				s.Gap(float32(t.Spacing8)),
			).Children(func() {
				ui.Text(f.k).Style(
					s.FontSize(float32(t.TextMeta)),
					s.TextColor(t.TextMuted),
					s.NoShrink(true),
				)
				ui.Text(f.v).Style(
					s.FontSize(float32(t.TextMeta)),
					s.FontFeatures("tnum"),
					s.TextColor(t.Text),
					s.SingleLine(true),
					s.Ellipsis("…"),
				)
			})
		}
	})

	// Live citation preview (GB/T 7714-2025 / Nature / APA 7th / BibTeX).
	styleID := st.CiteStyle.Get()
	ui.Column().Style(s.Width(s.Fill), s.Gap(float32(t.Spacing8))).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
			ui.Text("实时引文预览").Style(
				s.FontSize(float32(t.TextMeta)),
				s.FontWeight(s.Semibold),
				s.TextColor(t.TextMuted),
			)
			components.Select(st.CiteStyle, []components.SelectOption[string]{
				{Value: "gbt7714", Label: "GB/T 7714-2025"},
				{Value: "nature", Label: "Nature"},
				{Value: "apa7", Label: "APA 7th"},
				{Value: "bibtex", Label: "BibTeX"},
			}, "引文样式")
		})
		formatted := p.FormatBibliography(styleID)
		ui.Box().Style(
			s.Width(s.Fill),
			s.Padding(float32(t.Spacing8)),
			s.Radius(float32(t.ControlRadius)),
			s.Background(t.RecessedWell),
			s.BorderWidth(1),
			s.BorderColor(t.Line1),
		).Children(func() {
			ui.Text(formatted).Style(
				s.FontSize(float32(t.TextMeta)),
				s.TextColor(t.Text),
			)
		})
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(float32(t.Spacing8))).Children(func() {
			components.ButtonWith("复制引文", components.ButtonOptions{
				Variant:     components.ButtonSecondary,
				LeadingIcon: lucide.Copy(),
			}).OnClick(func() {
				CopyText(p.FormatBibliography(st.CiteStyle.Peek()))
				st.Notify("已复制格式化引文")
			})
			components.ButtonWith("插入宿主", components.ButtonOptions{
				Variant:     components.ButtonPrimary,
				LeadingIcon: lucide.Quote(),
			}).OnClick(func() {
				cite := "[@" + p.EffectiveCiteKey() + "]"
				if st.Host.InsertCitation != nil {
					st.Host.InsertCitation(cite)
				} else {
					CopyText(cite)
				}
				st.Notify("已插入 " + cite)
			})
			if !p.HasPDF {
				renderAttachLocalPDFButton(st, p, components.ButtonOutline)
			}
			if p.IsZotero() {
				components.ButtonWith("在 Zotero 中打开", components.ButtonOptions{
					Variant:     components.ButtonOutline,
					LeadingIcon: lucide.ExternalLink(),
				}).OnClick(func() {
					uri := "zotero://select/library/items/" + p.SourceExternalID
					if st.Runtime != nil {
						st.Runtime.OpenSystemPath(uri)
					} else if st.Host.OpenSystemPath != nil {
						st.Host.OpenSystemPath(uri)
					}
					st.Notify("正在唤起 Zotero 条目")
				})
			}
		})
	})

	// Calm bottom danger action (`library.delete`) with explicit 2-step confirmation.
	components.HairlineDivider()
	confirmID := st.ConfirmDeletePaperID.Get()
	if confirmID != p.ID {
		ui.Row().Style(s.Width(s.Fill), s.Justify(s.End)).Children(func() {
			components.ButtonWith("从文献库删除", components.ButtonOptions{
				Variant:     components.ButtonGhost,
				LeadingIcon: lucide.Trash(),
			}).OnClick(func() {
				st.ConfirmDeletePaperID.Set(p.ID)
			})
		})
		return
	}
	ui.Column().Style(
		s.Width(s.Fill),
		s.Padding(float32(t.Spacing8), float32(t.Spacing12)),
		s.Radius(float32(t.ControlRadius)),
		s.Background(t.Surface),
		s.BorderWidth(1),
		s.BorderColor(t.Line1),
		s.Gap(float32(t.Spacing8)),
	).Children(func() {
		note := "将从 PaperForge 文献库永久移除此条目与归档记录。"
		if p.IsZotero() {
			note = "仅从 PaperForge 文献库移除此条目，绝不会删除或修改 Zotero 原库及原文件。"
		}
		ui.Text(note).Style(
			s.FontSize(float32(t.TextMeta)),
			s.TextColor(t.TextMuted),
		)
		ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(float32(t.Spacing8))).Children(func() {
			components.Button("取消", components.ButtonGhost).OnClick(func() {
				st.ConfirmDeletePaperID.Set("")
			})
			components.Button("确认删除", components.ButtonDanger).OnClick(func() {
				st.DeletePaper(p.ID)
			})
		})
	})
}

func nonEmptyStrings(vals ...string) []string {
	var out []string
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
