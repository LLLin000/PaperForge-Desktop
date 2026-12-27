package studio

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/craft"
	"github.com/LLLin000/AsterUI/geo"
	"github.com/LLLin000/AsterUI/icons/lucide"
	"github.com/LLLin000/AsterUI/motion"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/LLLin000/PaperForge-Desktop/internal/library"
	"github.com/LLLin000/PaperForge-Desktop/internal/theme"
)

func (st *State) renderLibraryWorkspace(tok theme.Tokens) {
	st.renderOrganizerIsland(tok)
	st.renderLibraryIsland(tok)
}

func (st *State) renderOrganizerIsland(tok theme.Tokens) {
	navWidth := float32(tok.Spacing48)*4 + float32(tok.Spacing32) // 224px
	ui.Column().Style(
		s.Width(navWidth),
		s.Height(s.Fill),
		s.NoShrink(true),
		s.Overflow(s.Clip),
		theme.DynamicStyle(func(t theme.Tokens) s.Attr {
			return s.Of(
				s.Background(t.SidebarBackground),
				s.Radius(float32(t.PanelRadius)),
				s.BorderWidth(1),
				s.BorderColor(t.BorderSubtle),
			)
		}),
	).Children(func() {
		// Workspace title + live total count.
		ui.Row().Style(
			s.Width(s.Fill),
			s.Padding(float32(tok.Spacing12), float32(tok.Spacing12)),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(float32(tok.Spacing8)),
			s.NoShrink(true),
		).Children(func() {
			ui.Text(st.WorkspaceLabel).Style(
				s.SingleLine(true),
				s.Ellipsis("…"),
				s.MinWidth(0),
				s.Grow(1),
				theme.DynamicStyle(func(t theme.Tokens) s.Attr {
					return s.Of(
						s.FontSize(float32(t.TextSection)),
						s.FontWeight(s.Semibold),
						s.TextColor(t.Text),
					)
				}),
			)
			ui.Dynamic(func() {
				t := theme.TrackedTokens()
				total := len(st.reactivePapers())
				ui.Text(strconv.Itoa(total)).Style(
					s.FontSize(float32(t.TextMeta)),
					s.FontFeatures("tnum"),
					s.TextColor(t.TextMuted),
					s.NoShrink(true),
				)
			})
		})

		components.HairlineDivider()

		// Scrollable Smart Views + Project Folders tree.
		ui.ScrollView().Style(
			s.Width(s.Fill),
			s.Grow(1),
			s.MinHeight(0),
		).Children(func() {
			ui.Column().Style(
				s.Width(s.Fill),
				s.Padding(float32(tok.Spacing8)),
				s.Gap(float32(tok.Spacing4)),
			).Children(func() {
				ui.Dynamic(func() {
					t := theme.TrackedTokens()
					allPapers := st.reactivePapers()
					tree := st.OrgTree.Get()
					dups := st.Duplicates.Get()
					activeFolder := st.SelectedFolderID.Get()
					activeSmart := st.SmartView.Get()

					// Compute live smart view counters cleanly.
					totalCount := len(allPapers)
					uncatCount := 0
					missingPDFCount := 0
					for _, p := range allPapers {
						if !paperHasAnyFolder(p, tree) {
							uncatCount++
						}
						if !p.HasPDF && strings.TrimSpace(p.PDFPath) == "" {
							missingPDFCount++
						}
					}
					dupCount := len(dups)
					if dupCount == 0 && tree.Counts.Duplicates > 0 {
						dupCount = tree.Counts.Duplicates
					}

					// Smart views header.
					ui.Text("智能视图").Style(
						s.Padding(float32(t.Spacing4), float32(t.Spacing8)),
						s.FontSize(float32(t.TextMeta)),
						s.FontWeight(s.Semibold),
						s.TextColor(t.TextMuted),
					)

					type smartSpec struct {
						view  SmartView
						label string
						icon  *ui.SVG
						count int
						warn  bool
					}
					smartItems := []smartSpec{
						{SmartAll, "全部文献", lucide.Library(), totalCount, false},
						{SmartUncategorized, "未归类", lucide.Inbox(), uncatCount, false},
						{SmartMissingPDF, "缺全文", lucide.FileX(), missingPDFCount, false},
						{SmartDuplicates, "疑似重复", lucide.GitMerge(), dupCount, dupCount > 0},
					}
					for _, it := range smartItems {
						item := it
						selected := activeFolder == "" && activeSmart == item.view
						craft.ListItem(t.Tokens, craft.ListItemOptions{
							Title:    item.label,
							Compact:  true,
							Selected: selected,
							StartSlot: func() {
								col := t.TextMuted
								if selected {
									col = t.Accent
								}
								ui.Icon(item.icon).Style(
									s.Width(float32(t.IconSm)),
									s.Height(float32(t.IconSm)),
									s.TextColor(col),
								)
							},
							EndSlot: func() {
								if item.warn {
									components.Badge(strconv.Itoa(item.count), components.BadgeWarning)
									return
								}
								ui.Text(strconv.Itoa(item.count)).Style(
									s.FontSize(float32(t.TextMeta)),
									s.FontFeatures("tnum"),
									s.TextColor(t.TextMuted),
								)
							},
							OnClick: func() {
								st.SelectedFolderID.Set("")
								st.SmartView.Set(item.view)
								st.triggerSearch()
							},
						})
					}

					ui.Box().Style(s.Height(float32(t.Spacing8)))
					components.HairlineDivider()
					ui.Box().Style(s.Height(float32(t.Spacing4)))

					// User Project Folders header + "+ 新建".
					ui.Row().Style(
						s.Width(s.Fill),
						s.Padding(float32(t.Spacing4), float32(t.Spacing8)),
						s.Align(s.Center),
						s.Justify(s.SpaceBetween),
					).Children(func() {
						ui.Text("课题文件夹").Style(
							s.FontSize(float32(t.TextMeta)),
							s.FontWeight(s.Semibold),
							s.TextColor(t.TextMuted),
						)
						components.ButtonWith("新建", components.ButtonOptions{
							Variant:     components.ButtonGhost,
							LeadingIcon: lucide.Plus(),
						}).OnClick(func() {
							st.NewFolderName.Set("")
							st.NewFolderOpen.Set(true)
						})
					})

					if len(tree.Folders) == 0 {
						ui.Text("点击“新建”按课题归类文献").Style(
							s.Padding(float32(t.Spacing8)),
							s.FontSize(float32(t.TextMeta)),
							s.TextColor(t.TextMuted),
						)
					} else {
						for _, f := range tree.Folders {
							folder := f
							cnt := folder.Count
							if cnt == 0 && len(allPapers) > 0 {
								for _, p := range allPapers {
									if paperInFolder(p, folder.ID, tree) {
										cnt++
									}
								}
							}
							indent := 0
							if strings.TrimSpace(folder.ParentID) != "" {
								indent = 1
							}
							sel := activeFolder == folder.ID
							craft.ListItem(t.Tokens, craft.ListItemOptions{
								Title:       folder.Name,
								Compact:     true,
								IndentLevel: indent,
								Selected:    sel,
								StartSlot: func() {
									ico := lucide.Folder()
									col := t.TextMuted
									if sel {
										ico = lucide.FolderOpen()
										col = t.Accent
									}
									ui.Icon(ico).Style(
										s.Width(float32(t.IconSm)),
										s.Height(float32(t.IconSm)),
										s.TextColor(col),
									)
								},
								EndSlot: func() {
									ui.Text(strconv.Itoa(cnt)).Style(
										s.FontSize(float32(t.TextMeta)),
										s.FontFeatures("tnum"),
										s.TextColor(t.TextMuted),
									)
								},
								HoverEndSlot: func() {
									components.IconButton(lucide.Trash(), "删除文件夹", components.ButtonGhost).OnClick(func() {
										if st.SelectedFolderID.Peek() == folder.ID {
											st.SelectedFolderID.Set("")
										}
										if st.Actions.OnDeleteFolder != nil {
											st.Actions.OnDeleteFolder(folder.ID)
										}
									})
								},
								OnClick: func() {
									st.SelectedFolderID.Set(folder.ID)
									st.SmartView.Set(SmartAll)
									st.triggerSearch()
								},
							})
						}
					}
				})
			})
		})

		components.HairlineDivider()

		// Bottom geometric library coverage card (zero jargon).
		ui.Dynamic(func() {
			t := theme.TrackedTokens()
			papers := st.reactivePapers()
			total := len(papers)
			pdfCount := 0
			parsedCount := 0
			for _, p := range papers {
				if p.HasPDF || strings.TrimSpace(p.PDFPath) != "" {
					pdfCount++
				}
				if isPaperParsed(p) {
					parsedCount++
				}
			}
			var parsedFrac, pdfOnlyFrac, metaFrac float32
			if total > 0 {
				parsedFrac = float32(parsedCount) / float32(total)
				pdfOnly := pdfCount - parsedCount
				if pdfOnly < 0 {
					pdfOnly = 0
				}
				pdfOnlyFrac = float32(pdfOnly) / float32(total)
				metaFrac = 1 - parsedFrac - pdfOnlyFrac
				if metaFrac < 0 {
					metaFrac = 0
				}
			} else {
				metaFrac = 1
			}

			ui.Column().Style(
				s.Width(s.Fill),
				s.Padding(float32(t.Spacing12)),
				s.Gap(float32(t.Spacing8)),
				s.NoShrink(true),
			).Children(func() {
				ui.Row().Style(
					s.Width(s.Fill),
					s.Align(s.Center),
					s.Justify(s.SpaceBetween),
				).Children(func() {
					ui.Text("全文与精读覆盖").Style(
						s.FontSize(float32(t.TextMeta)),
						s.FontWeight(s.Semibold),
						s.TextColor(t.TextMuted),
					)
					ui.Text(fmt.Sprintf("%d/%d", parsedCount, total)).Style(
						s.FontSize(float32(t.TextMeta)),
						s.FontFeatures("tnum"),
						s.TextColor(t.Text),
					)
				})

				geo.RatioBar(t.Tokens, []geo.RatioSegment{
					{Fraction: parsedFrac, Color: t.Accent, Label: "已精读解析"},
					{Fraction: pdfOnlyFrac, Color: t.TextMuted, Label: "仅关联 PDF"},
					{Fraction: metaFrac, Color: t.Line2, Label: "仅题录元数据"},
				}, geo.WithRatioLabel("文献库全文与精读覆盖比例"))

				ui.Row().Style(
					s.Width(s.Fill),
					s.Align(s.Center),
					s.Justify(s.SpaceBetween),
				).Children(func() {
					ui.Text(fmt.Sprintf("PDF %d 篇", pdfCount)).Style(
						s.FontSize(float32(t.TextMeta)),
						s.FontFeatures("tnum"),
						s.TextColor(t.TextMuted),
					)
					ui.Text(fmt.Sprintf("已精读 %d 篇", parsedCount)).Style(
						s.FontSize(float32(t.TextMeta)),
						s.FontFeatures("tnum"),
						s.TextColor(t.TextMuted),
					)
				})
			})
		})
	})
}

func (st *State) renderLibraryIsland(tok theme.Tokens) {
	ui.Column().Style(
		s.Grow(1),
		s.MinWidth(0),
		s.Height(s.Fill),
		s.Overflow(s.Clip),
		theme.DynamicStyle(func(t theme.Tokens) s.Attr {
			return s.Of(
				s.Background(t.Canvas),
				s.Radius(float32(t.PanelRadius)),
				s.BorderWidth(1),
				s.BorderColor(t.BorderSubtle),
			)
		}),
	).Children(func() {
		// 44px Toolbar: search + [表格 | 卡片] + citation style + [+ 导入文献].
		toolbarH := float32(tok.Spacing32) + float32(tok.Spacing12) // 44px
		ui.Row().Style(
			s.Width(s.Fill),
			s.MinHeight(toolbarH),
			s.Padding(float32(tok.Spacing8), float32(tok.Spacing16)),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(float32(tok.Spacing12)),
			s.NoShrink(true),
		).Children(func() {
			searchBox := components.TextBox(st.SearchQuery, components.TextBoxOptions{
				Placeholder: "检索题名、作者、期刊、DOI、CSTR 或 CiteKey…",
				Label:       "检索文献库",
			})
			searchBox.Style(s.Grow(1), s.MinWidth(0))
			searchBox.OnSubmit(func() {
				st.triggerSearch()
			})

			ui.Row().Style(
				s.Align(s.Center),
				s.Gap(float32(tok.Spacing8)),
				s.NoShrink(true),
			).Children(func() {
				ui.Dynamic(func() {
					t := theme.TrackedTokens()
					geo.SegmentIconBar(t.Tokens, st.ViewMode, []geo.SegmentIconOption[LibraryViewMode]{
						{Value: ViewTable, Icon: lucide.Table(), Label: "表格视图", Short: "表格"},
						{Value: ViewCards, Icon: lucide.LayoutGrid(), Label: "卡片视图", Short: "卡片"},
					}, geo.WithSegmentLabel("切换表格或卡片视图"), geo.WithSegmentMode(geo.ModeAlwaysLabel))
				})

				components.SelectQuietString(st.CitationStyleID, citationStyleOptions(), "引用格式")

				components.ButtonWith("导入文献", components.ButtonOptions{
					Variant:     components.ButtonPrimary,
					LeadingIcon: lucide.Plus(),
				}).OnClick(func() {
					st.ImportOpen.Set(true)
				})
			})
		})

		components.HairlineDivider()

		// Main scrollable content area + bottom floating selection dock anchor.
		ui.Box().Style(
			s.Width(s.Fill),
			s.Grow(1),
			s.MinHeight(0),
			s.Overflow(s.Clip),
		).Children(func() {
			ui.ScrollView().Style(
				s.Width(s.Fill),
				s.Height(s.Fill),
			).Children(func() {
				ui.Dynamic(func() {
					t := theme.TrackedTokens()
					if st.SelectedFolderID.Get() == "" && st.SmartView.Get() == SmartDuplicates {
						st.renderDuplicatesWorkbench(t)
						return
					}
					papers := st.reactiveFilteredPapers()
					if len(papers) == 0 {
						st.renderLibraryEmptyState(t)
						return
					}
					if st.ViewMode.Get() == ViewCards {
						st.renderLibraryCards(t, papers)
					} else {
						st.renderLibraryTable(t, papers)
					}
				})
			})

			// Bottom Floating Selection Dock (appears smoothly when 1+ papers checked).
			st.renderSelectionDock(tok)
		})
	})
}

func (st *State) renderLibraryEmptyState(t theme.Tokens) {
	ui.Column().Style(
		s.Width(s.Fill),
		s.Padding(float32(t.Spacing32), float32(t.Spacing24)),
		s.Align(s.Center),
	).Children(func() {
		craft.EmptyBanner(t.Tokens, craft.EmptyBannerOptions{
			Icon:        lucide.Library(),
			Title:       "当前视图暂无匹配文献",
			Subtitle:    "可拖入 PDF、批量粘贴 DOI / BibTeX / GB/T 7714 参考文献，或从 Zotero 10 秒无损迁移",
			ActionLabel: "打开导入中心",
			OnAction: func() {
				st.ImportOpen.Set(true)
			},
		})
	})
}

func (st *State) renderLibraryTable(t theme.Tokens, papers []library.Paper) {
	checked := st.CheckedIDs.Get()
	selID := ""
	if cur := st.SelectedPaper.Get(); cur != nil {
		selID = cur.ID
	}
	allChecked := len(papers) > 0
	for _, p := range papers {
		if !checked[p.ID] {
			allChecked = false
			break
		}
	}

	ui.Column().Style(
		s.Width(s.Fill),
		s.Padding(0, 0, float32(t.Spacing48)+float32(t.Spacing24), 0),
	).Children(func() {
		// Table header row.
		ui.Row().Style(
			s.Width(s.Fill),
			s.Padding(float32(t.Spacing8), float32(t.Spacing16)),
			s.Align(s.Center),
			s.Gap(float32(t.Spacing12)),
			s.Background(t.Surface),
			s.BorderWidth(0, 0, 1, 0),
			s.BorderColor(t.HairlineDivider),
		).Children(func() {
			st.renderMiniCheckbox(t, allChecked, "全选当前文献", func() {
				if allChecked {
					st.ClearChecked()
					return
				}
				next := make(map[string]bool, len(papers))
				for _, p := range papers {
					next[p.ID] = true
				}
				st.CheckedIDs.Set(next)
			})
			ui.Text("题名 · 作者 · 引用键").Style(
				s.Grow(1),
				s.MinWidth(0),
				s.FontSize(float32(t.TextMeta)),
				s.FontWeight(s.Semibold),
				s.TextColor(t.TextMuted),
			)
			ui.Text("期刊与分区").Style(
				s.Width(float32(t.Spacing48)*4),
				s.NoShrink(true),
				s.FontSize(float32(t.TextMeta)),
				s.FontWeight(s.Semibold),
				s.TextColor(t.TextMuted),
			)
			ui.Text("年份").Style(
				s.Width(float32(t.Spacing48)),
				s.NoShrink(true),
				s.FontSize(float32(t.TextMeta)),
				s.FontWeight(s.Semibold),
				s.TextColor(t.TextMuted),
				s.TextAlign(s.End),
			)
			ui.Text("状态").Style(
				s.Width(float32(t.Spacing48)*2),
				s.NoShrink(true),
				s.FontSize(float32(t.TextMeta)),
				s.FontWeight(s.Semibold),
				s.TextColor(t.TextMuted),
				s.TextAlign(s.End),
			)
		})

		for idx, p := range papers {
			paper := p
			isChecked := checked[paper.ID]
			isSelected := selID != "" && selID == paper.ID
			bg := s.Transparent
			if isSelected {
				bg = t.SelectedRow
			} else if idx%2 == 1 {
				bg = t.TableStripe
			}

			rowEl := ui.Row().Style(
				s.Width(s.Fill),
				s.Padding(float32(t.Spacing8), float32(t.Spacing16)),
				s.Align(s.Center),
				s.Gap(float32(t.Spacing12)),
				s.Background(bg),
				s.Hover(s.Background(t.GhostHover)),
				s.BorderWidth(0, 0, 1, 0),
				s.BorderColor(t.Line1),
			)

			st.attachPaperContextMenu(t, rowEl, paper)

			rowEl.Children(func() {
				st.renderMiniCheckbox(t, isChecked, "勾选 "+paper.Title, func() {
					st.ToggleChecked(paper.ID)
				})

				// Main clickable bibliographic body.
				ui.ButtonBase().Label(paper.Title).OnClick(func() {
					st.SelectPaper(paper)
				}).Style(
					s.Grow(1),
					s.MinWidth(0),
					s.Align(s.Center),
					s.Gap(float32(t.Spacing12)),
				).Children(func() {
					// Column 1: Title + Authors + CiteKey chip.
					ui.Column().Style(
						s.Grow(1),
						s.MinWidth(0),
						s.Gap(float32(t.Spacing4)),
					).Children(func() {
						ui.Text(paper.Title).Style(
							s.FontSize(float32(t.TextBody)),
							s.FontWeight(s.Medium),
							s.TextColor(t.Text),
							s.SingleLine(true),
							s.Ellipsis("…"),
						)
						ui.Row().Style(
							s.Width(s.Fill),
							s.Align(s.Center),
							s.Gap(float32(t.Spacing8)),
							s.MinWidth(0),
						).Children(func() {
							if auth := paper.AuthorsShort(); auth != "" {
								ui.Text(auth).Style(
									s.FontSize(float32(t.TextMeta)),
									s.TextColor(t.TextMuted),
									s.SingleLine(true),
									s.Ellipsis("…"),
								)
							}
							if ck := effectivePaperKey(paper); ck != "" {
								st.renderCiteKeyChip(t, ck, paper.CiteKeyPinned)
							}
						})
					})

					// Column 2: Journal + IF/partition.
					ui.Column().Style(
						s.Width(float32(t.Spacing48)*4),
						s.NoShrink(true),
						s.Gap(float32(t.Spacing4)),
					).Children(func() {
						venue := firstNonEmpty(paper.Journal, paper.Publisher, "—")
						ui.Text(venue).Style(
							s.FontSize(float32(t.TextData)),
							s.TextColor(t.Text),
							s.SingleLine(true),
							s.Ellipsis("…"),
						)
						if metrics := formatVenueMetrics(paper); metrics != "" {
							ui.Text(metrics).Style(
								s.FontSize(float32(t.TextMeta)),
								s.FontFeatures("tnum"),
								s.TextColor(t.TextMuted),
								s.SingleLine(true),
								s.Ellipsis("…"),
							)
						}
					})

					// Column 3: Year (tabular-nums).
					yearTxt := "—"
					if paper.Year > 0 {
						yearTxt = strconv.Itoa(paper.Year)
					}
					ui.Text(yearTxt).Style(
						s.Width(float32(t.Spacing48)),
						s.NoShrink(true),
						s.FontSize(float32(t.TextData)),
						s.FontFeatures("tnum"),
						s.TextColor(t.TextMuted),
						s.TextAlign(s.End),
					)

					// Column 4: Geometric status glyph + completeness density meter.
					ui.Row().Style(
						s.Width(float32(t.Spacing48)*2),
						s.NoShrink(true),
						s.Align(s.Center),
						s.Justify(s.End),
						s.Gap(float32(t.Spacing8)),
					).Children(func() {
						st.renderPaperStatusCluster(t, paper)
					})
				})
			})
		}
	})
}

func (st *State) renderLibraryCards(t theme.Tokens, papers []library.Paper) {
	checked := st.CheckedIDs.Get()
	selID := ""
	if cur := st.SelectedPaper.Get(); cur != nil {
		selID = cur.ID
	}

	ui.Column().Style(
		s.Width(s.Fill),
		s.Padding(float32(t.Spacing16), float32(t.Spacing16), float32(t.Spacing48)+float32(t.Spacing24), float32(t.Spacing16)),
		s.Gap(float32(t.Spacing12)),
	).Children(func() {
		for i := 0; i < len(papers); i += 2 {
			ui.Row().Style(
				s.Width(s.Fill),
				s.Gap(float32(t.Spacing12)),
				s.Align(s.Stretch),
			).Children(func() {
				for col := 0; col < 2; col++ {
					idx := i + col
					if idx >= len(papers) {
						ui.Box().Style(s.Grow(1), s.Basis(0), s.MinWidth(0))
						continue
					}
					paper := papers[idx]
					isChecked := checked[paper.ID]
					isSelected := selID != "" && selID == paper.ID

					card := craft.ElevationCard(t.Tokens).Style(
						s.Grow(1),
						s.Basis(0),
						s.MinWidth(0),
						s.Padding(float32(t.Spacing16)),
						s.Gap(float32(t.Spacing8)),
					)
					if isSelected {
						card.Style(s.BorderColor(t.BorderSelected), s.Background(t.SelectedRow))
					}
					st.attachPaperContextMenu(t, card, paper)

					card.Children(func() {
						// Top row: checkbox + CiteKey chip + Year + geometric status.
						ui.Row().Style(
							s.Width(s.Fill),
							s.Align(s.Center),
							s.Justify(s.SpaceBetween),
							s.Gap(float32(t.Spacing8)),
						).Children(func() {
							ui.Row().Style(s.Align(s.Center), s.Gap(float32(t.Spacing8)), s.MinWidth(0)).Children(func() {
								st.renderMiniCheckbox(t, isChecked, "勾选 "+paper.Title, func() {
									st.ToggleChecked(paper.ID)
								})
								if ck := effectivePaperKey(paper); ck != "" {
									st.renderCiteKeyChip(t, ck, paper.CiteKeyPinned)
								}
							})
							ui.Row().Style(s.Align(s.Center), s.Gap(float32(t.Spacing8)), s.NoShrink(true)).Children(func() {
								if paper.Year > 0 {
									ui.Text(strconv.Itoa(paper.Year)).Style(
										s.FontSize(float32(t.TextMeta)),
										s.FontFeatures("tnum"),
										s.TextColor(t.TextMuted),
									)
								}
								st.renderPaperStatusCluster(t, paper)
							})
						})

						// Clickable title & venue block.
						ui.ButtonBase().Label(paper.Title).OnClick(func() {
							st.SelectPaper(paper)
						}).Style(
							s.Width(s.Fill),
							s.Direction(s.Vertical),
							s.Align(s.Start),
							s.Gap(float32(t.Spacing4)),
						).Children(func() {
							ui.Text(paper.Title).Style(
								s.FontSize(float32(t.TextBody)),
								s.FontWeight(s.Semibold),
								s.TextColor(t.Text),
							)
							meta := make([]string, 0, 3)
							if a := paper.AuthorsShort(); a != "" {
								meta = append(meta, a)
							}
							if paper.Journal != "" {
								meta = append(meta, paper.Journal)
							}
							if m := formatVenueMetrics(paper); m != "" {
								meta = append(meta, m)
							}
							if len(meta) > 0 {
								ui.Text(strings.Join(meta, " · ")).Style(
									s.FontSize(float32(t.TextMeta)),
									s.FontFeatures("tnum"),
									s.TextColor(t.TextMuted),
									s.SingleLine(true),
									s.Ellipsis("…"),
								)
							}
						})

						if abs := strings.TrimSpace(paper.Abstract); abs != "" {
							ui.Text(truncateRunes(abs, 110)).Style(
								s.FontSize(float32(t.TextMeta)),
								s.TextColor(t.TextMuted),
							)
						}

						// Card footer actions.
						ui.Row().Style(
							s.Width(s.Fill),
							s.Align(s.Center),
							s.Justify(s.End),
							s.Gap(float32(t.Spacing8)),
						).Children(func() {
							components.Button("速览", components.ButtonGhost).OnClick(func() {
								st.SelectPaper(paper)
							})
							components.ButtonWith("精读", components.ButtonOptions{
								Variant:     components.ButtonOutline,
								LeadingIcon: lucide.BookOpen(),
							}).OnClick(func() {
								st.OpenPaperForReading(paper, paper.ToPaperCard(), nil)
								if st.Actions.OnOpenReader != nil {
									st.Actions.OnOpenReader(paper.ID)
								}
							})
						})
					})
				}
			})
		}
	})
}

func (st *State) renderDuplicatesWorkbench(t theme.Tokens) {
	dups := st.Duplicates.Get()
	papers := st.reactivePapers()

	ui.Column().Style(
		s.Width(s.Fill),
		s.Padding(float32(t.Spacing16), float32(t.Spacing20)),
		s.Gap(float32(t.Spacing12)),
	).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
		).Children(func() {
			ui.Column().Style(s.Gap(float32(t.Spacing4))).Children(func() {
				ui.Text("四级查重与无损合并工作台").Style(
					s.FontSize(float32(t.TextSection)),
					s.FontWeight(s.Semibold),
					s.TextColor(t.Text),
				)
				ui.Text(fmt.Sprintf("共检测到 %d 组疑似重复文献（L1 文件指纹 · L2 权威标识 · L3 预印本升级 · L4 标题相似）", len(dups))).Style(
					s.FontSize(float32(t.TextMeta)),
					s.FontFeatures("tnum"),
					s.TextColor(t.TextMuted),
				)
			})
		})

		craft.InlineBanner(t.Tokens, craft.InlineBannerOptions{
			Icon:    lucide.ShieldCheck(),
			Tone:    craft.BannerInfo,
			Message: "无损合并将完整保留双方的 PDF 附件、课题文件夹归属、历史 CiteKey 别名与精读数据，不丢失任何引文链接。",
		})

		if len(dups) == 0 {
			craft.EmptyBanner(t.Tokens, craft.EmptyBannerOptions{
				Icon:     lucide.CheckCheck(),
				Title:    "当前文献库未发现重复条目",
				Subtitle: "导入新 PDF 或批量题录时会自动执行四级查重比对",
			})
			return
		}

		for _, c := range dups {
			cand := c
			p1 := findPaperByID(papers, cand.PrimaryID)
			p2 := findPaperByID(papers, cand.SecondaryID)

			lvlLabel, lvlVariant := dedupLevelBadge(cand.Level, cand.IsPreprintUpgrade)
			scorePct := int(cand.Score * 100)
			if scorePct <= 0 {
				scorePct = 100
			}

			craft.ElevationCard(t.Tokens).Style(
				s.Width(s.Fill),
				s.Padding(float32(t.Spacing16)),
				s.Gap(float32(t.Spacing12)),
			).Children(func() {
				// Pair header: level badge + reason + score.
				ui.Row().Style(
					s.Width(s.Fill),
					s.Align(s.Center),
					s.Justify(s.SpaceBetween),
					s.Gap(float32(t.Spacing8)),
				).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(float32(t.Spacing8)), s.MinWidth(0)).Children(func() {
						components.Badge(lvlLabel, lvlVariant)
						if strings.TrimSpace(cand.Reason) != "" {
							ui.Text(cand.Reason).Style(
								s.FontSize(float32(t.TextMeta)),
								s.TextColor(t.TextMuted),
								s.SingleLine(true),
								s.Ellipsis("…"),
							)
						}
					})
					ui.Text(fmt.Sprintf("置信度 %d%%", scorePct)).Style(
						s.FontSize(float32(t.TextMeta)),
						s.FontFeatures("tnum"),
						s.TextColor(t.TextMuted),
						s.NoShrink(true),
					)
				})

				// Side-by-side comparison cards.
				ui.Row().Style(
					s.Width(s.Fill),
					s.Gap(float32(t.Spacing12)),
					s.Align(s.Stretch),
				).Children(func() {
					st.renderDupPaperCard(t, "主条目（保留）", cand.PrimaryID, p1, true)
					st.renderDupPaperCard(t, "重复条目（并入）", cand.SecondaryID, p2, false)
				})

				// Action row: Lossless merge + Ignore.
				ui.Row().Style(
					s.Width(s.Fill),
					s.Align(s.Center),
					s.Justify(s.End),
					s.Gap(float32(t.Spacing8)),
				).Children(func() {
					components.Button("忽略", components.ButtonGhost).OnClick(func() {
						if st.Actions.OnIgnoreDuplicate != nil {
							st.Actions.OnIgnoreDuplicate(cand.PrimaryID, cand.SecondaryID)
						}
					})
					components.ButtonWith("无损合并", components.ButtonOptions{
						Variant:     components.ButtonPrimary,
						LeadingIcon: lucide.GitMerge(),
					}).OnClick(func() {
						if st.Actions.OnMergeDuplicate != nil {
							st.Actions.OnMergeDuplicate(cand.PrimaryID, cand.SecondaryID)
						}
					})
				})
			})
		}
	})
}

func (st *State) renderDupPaperCard(t theme.Tokens, roleLabel, fallbackID string, p *library.Paper, primary bool) {
	borderCol := t.Line2
	if primary {
		borderCol = t.BorderSelected
	}
	ui.Column().Style(
		s.Grow(1),
		s.Basis(0),
		s.MinWidth(0),
		s.Padding(float32(t.Spacing12)),
		s.Gap(float32(t.Spacing8)),
		s.Radius(float32(t.ControlRadius)),
		s.Background(t.RecessedWell),
		s.BorderWidth(1),
		s.BorderColor(borderCol),
	).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
		).Children(func() {
			ui.Text(roleLabel).Style(
				s.FontSize(float32(t.TextMeta)),
				s.FontWeight(s.Semibold),
				s.TextColor(t.TextMuted),
			)
			if p != nil {
				if p.HasPDF || strings.TrimSpace(p.PDFPath) != "" {
					components.Badge("含全文 PDF", components.BadgeSuccess)
				} else {
					components.Badge("缺全文", components.BadgeNeutral)
				}
			}
		})

		if p == nil {
			ui.Text("条目 "+fallbackID).Style(
				s.FontSize(float32(t.TextData)),
				s.TextColor(t.TextMuted),
			)
			return
		}

		ui.Text(p.Title).Style(
			s.FontSize(float32(t.TextData)),
			s.FontWeight(s.Semibold),
			s.TextColor(t.Text),
		)

		meta := make([]string, 0, 3)
		if a := p.AuthorsShort(); a != "" {
			meta = append(meta, a)
		}
		if p.Journal != "" {
			meta = append(meta, p.Journal)
		}
		if p.Year > 0 {
			meta = append(meta, strconv.Itoa(p.Year))
		}
		if len(meta) > 0 {
			ui.Text(strings.Join(meta, " · ")).Style(
				s.FontSize(float32(t.TextMeta)),
				s.FontFeatures("tnum"),
				s.TextColor(t.TextMuted),
			)
		}

		ui.Row().Style(s.Align(s.Center), s.Gap(float32(t.Spacing8)), s.Wrap(true)).Children(func() {
			if ck := effectivePaperKey(*p); ck != "" {
				st.renderCiteKeyChip(t, ck, p.CiteKeyPinned)
			}
			if p.DOI != "" {
				ui.Text("DOI "+p.DOI).Style(
					s.FontSize(float32(t.TextMeta)),
					s.FontFeatures("tnum"),
					s.TextColor(t.TextMuted),
				)
			} else if p.ArXivID != "" {
				ui.Text("arXiv:"+p.ArXivID).Style(
					s.FontSize(float32(t.TextMeta)),
					s.FontFeatures("tnum"),
					s.TextColor(t.TextMuted),
				)
			}
		})
	})
}

func (st *State) renderSelectionDock(tok theme.Tokens) {
	ui.Dynamic(func() {
		checked := st.CheckedIDs.Get()
		if len(checked) == 0 {
			return
		}
		t := theme.TrackedTokens()
		ids := st.CheckedPaperIDs()
		count := len(ids)
		if count == 0 {
			return
		}

		ui.Row().Style(
			s.Position(s.Absolute),
			s.Bottom(float32(t.Spacing16)),
			s.Left(float32(t.Spacing16)),
			s.Right(float32(t.Spacing16)),
			s.Justify(s.Center),
			s.ZIndex(4),
		).Children(func() {
			ui.Row().Style(
				motion.FloatingBarTransition(),
				craft.ElevationStyle(t.Tokens, craft.LevelFloating),
				s.Padding(float32(t.Spacing8), float32(t.Spacing12)),
				s.Radius(float32(t.DialogRadius)),
				s.Align(s.Center),
				s.Gap(float32(t.Spacing8)),
			).Children(func() {
				ui.Text(fmt.Sprintf("已选 %d 篇", count)).Style(
					s.Padding(0, float32(t.Spacing4)),
					s.FontSize(float32(t.TextData)),
					s.FontWeight(s.Semibold),
					s.FontFeatures("tnum"),
					s.TextColor(t.Text),
					s.NoShrink(true),
				)

				components.ButtonWith("复制引用", components.ButtonOptions{
					Variant:     components.ButtonOutline,
					LeadingIcon: lucide.Copy(),
				}).OnClick(func() {
					selIDs := st.CheckedPaperIDs()
					if len(selIDs) == 0 {
						return
					}
					styleID := st.CitationStyleID.Peek()
					var text string
					if st.Actions.OnFormatCitation != nil {
						prev := st.Actions.OnFormatCitation(selIDs, styleID)
						text = firstNonEmpty(prev.Plain, prev.Markdown)
					}
					if text == "" {
						all := st.LibraryPapers.Peek()
						lines := make([]string, 0, len(selIDs))
						for _, id := range selIDs {
							if p := findPaperByID(all, id); p != nil {
								lines = append(lines, fallbackCitationPreview(*p, styleID).Plain)
							}
						}
						text = strings.Join(lines, "\n")
					}
					if st.Actions.OnCopyText != nil && text != "" {
						st.Actions.OnCopyText(text, citationStyleLabel(styleID))
					}
				})

				components.ButtonWith("导出 BibTeX", components.ButtonOptions{
					Variant:     components.ButtonOutline,
					LeadingIcon: lucide.Download(),
				}).OnClick(func() {
					if st.Actions.OnExportBibTeX != nil {
						st.Actions.OnExportBibTeX(st.CheckedPaperIDs())
					}
				})

				components.ButtonWith("深度精读", components.ButtonOptions{
					Variant:     components.ButtonPrimary,
					LeadingIcon: lucide.BookOpen(),
				}).OnClick(func() {
					selIDs := st.CheckedPaperIDs()
					if len(selIDs) == 0 {
						return
					}
					firstID := selIDs[0]
					if p := findPaperByID(st.LibraryPapers.Peek(), firstID); p != nil {
						st.OpenPaperForReading(*p, p.ToPaperCard(), nil)
					}
					if st.Actions.OnOpenReader != nil {
						st.Actions.OnOpenReader(firstID)
					}
				})

				components.ButtonWith("清空勾选", components.ButtonOptions{
					Variant:     components.ButtonGhost,
					LeadingIcon: lucide.X(),
				}).OnClick(func() {
					st.ClearChecked()
				})
			})
		})
	})
}

func (st *State) renderScreeningSidePeek(tok theme.Tokens) {
	sideW := float32(tok.Spacing48)*10 + float32(tok.Spacing16)
	ui.Dynamic(func() {
		t := theme.TrackedTokens()
		craft.SidePeek(t.Tokens, st.ScreeningOpen, craft.SidePeekOptions{
			Title:    "文献速览与引文",
			Subtitle: "元数据核验 · 引用键锁定 · 即时引文",
			Icon:     lucide.FileText(),
			Width:    sideW,
			Footer: func() {
				ui.Dynamic(func() {
					p := st.SelectedPaper.Get()
					if p == nil {
						return
					}
					paper := *p
					ui.Row().Style(
						s.Width(s.Fill),
						s.Align(s.Center),
						s.Justify(s.SpaceBetween),
						s.Gap(float32(t.Spacing8)),
					).Children(func() {
						components.ButtonWith("补全元数据", components.ButtonOptions{
							Variant:     components.ButtonOutline,
							LeadingIcon: lucide.Sparkles(),
						}).OnClick(func() {
							if st.Actions.OnEnrichPaper != nil {
								st.Actions.OnEnrichPaper(paper.ID)
							}
						})
						components.ButtonWith("进入沉浸精读", components.ButtonOptions{
							Variant:     components.ButtonPrimary,
							LeadingIcon: lucide.BookOpen(),
						}).OnClick(func() {
							st.OpenPaperForReading(paper, paper.ToPaperCard(), nil)
							if st.Actions.OnOpenReader != nil {
								st.Actions.OnOpenReader(paper.ID)
							}
						})
					})
				})
			},
		}, func() {
			st.renderScreeningDrawerBody()
		})
	})
}

func (st *State) renderScreeningDrawerBody() {
	ui.Dynamic(func() {
		t := theme.TrackedTokens()
		p := st.SelectedPaper.Get()
		if p == nil {
			ui.Text("从文献库选择一篇论文查看完整题录、引文预览与附件状态").Style(
				s.FontSize(float32(t.TextData)),
				s.TextColor(t.TextMuted),
			)
			return
		}
		paper := *p
		styleID := st.CitationStyleID.Get()
		preview := st.resolveCitationPreview(paper, styleID)

		// Title + full authors + venue/vol/issue/pages.
		ui.Column().Style(s.Width(s.Fill), s.Gap(float32(t.Spacing8))).Children(func() {
			ui.Text(paper.Title).Style(
				s.FontSize(float32(t.TextSection)),
				s.FontWeight(s.Bold),
				s.TextColor(t.Text),
			)
			if authors := paper.AuthorsList(); len(authors) > 0 {
				ui.Text(strings.Join(authors, ", ")).Style(
					s.FontSize(float32(t.TextData)),
					s.TextColor(t.TextMuted),
				)
			}
			bibParts := make([]string, 0, 4)
			if paper.Journal != "" {
				bibParts = append(bibParts, paper.Journal)
			}
			if paper.Year > 0 {
				bibParts = append(bibParts, strconv.Itoa(paper.Year))
			}
			if vp := formatVolIssuePages(paper); vp != "" {
				bibParts = append(bibParts, vp)
			}
			if m := formatVenueMetrics(paper); m != "" {
				bibParts = append(bibParts, m)
			}
			if len(bibParts) > 0 {
				ui.Text(strings.Join(bibParts, " · ")).Style(
					s.FontSize(float32(t.TextMeta)),
					s.FontFeatures("tnum"),
					s.TextColor(t.TextMuted),
				)
			}

			// Identifier chips: DOI / PMID / arXiv / CSTR.
			ids := make([]string, 0, 4)
			if paper.DOI != "" {
				ids = append(ids, "DOI "+paper.DOI)
			}
			if paper.PMID != "" {
				ids = append(ids, "PMID "+paper.PMID)
			}
			if paper.ArXivID != "" {
				ids = append(ids, "arXiv "+paper.ArXivID)
			}
			if paper.CSTR != "" {
				ids = append(ids, "CSTR "+paper.CSTR)
			}
			if len(ids) > 0 {
				ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(float32(t.Spacing4))).Children(func() {
					for _, idStr := range ids {
						ui.Text(idStr).Style(
							s.Padding(float32(t.Spacing4), float32(t.Spacing8)),
							s.Radius(float32(t.ControlRadius)),
							s.Background(t.RecessedWell),
							s.FontSize(float32(t.TextMeta)),
							s.FontFeatures("tnum"),
							s.TextColor(t.TextMuted),
						)
					}
				})
			}
		})

		components.HairlineDivider()

		// CiteKey editor + Pin button.
		ui.Column().Style(s.Width(s.Fill), s.Gap(float32(t.Spacing8))).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				ui.Text("引用键 (CiteKey)").Style(
					s.FontSize(float32(t.TextMeta)),
					s.FontWeight(s.Semibold),
					s.TextColor(t.TextMuted),
				)
				if paper.CiteKeyPinned {
					components.Badge("已固定", components.BadgeAccent)
				} else {
					components.Badge("自动生成", components.BadgeNeutral)
				}
			})

			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(float32(t.Spacing8))).Children(func() {
				ckInput := components.TextBox(st.citeKeyDraft, components.TextBoxOptions{
					Placeholder: "例如 smith2025gel",
					Label:       "编辑引用键",
				})
				ckInput.Style(s.Grow(1), s.MinWidth(0))

				pinLbl := "固定"
				pinIcon := lucide.Lock()
				pinVariant := components.ButtonOutline
				if paper.CiteKeyPinned {
					pinLbl = "已固定"
					pinVariant = components.ButtonSecondary
				}
				components.ButtonWith(pinLbl, components.ButtonOptions{
					Variant:     pinVariant,
					LeadingIcon: pinIcon,
				}).OnClick(func() {
					draft := strings.TrimSpace(st.citeKeyDraft.Peek())
					if draft == "" {
						draft = effectivePaperKey(paper)
					}
					nextPinned := true
					if paper.CiteKeyPinned && draft == paper.CiteKey {
						nextPinned = false
					}
					updated := paper
					updated.CiteKey = draft
					updated.CiteKeyPinned = nextPinned
					st.SelectedPaper.Set(&updated)
					if st.Actions.OnPinCiteKey != nil {
						st.Actions.OnPinCiteKey(paper.ID, draft, nextPinned)
					}
				})
			})
		})

		// Folder quick assignment (when user has project folders).
		tree := st.OrgTree.Get()
		if len(tree.Folders) > 0 {
			components.HairlineDivider()
			ui.Column().Style(s.Width(s.Fill), s.Gap(float32(t.Spacing8))).Children(func() {
				ui.Text("课题归属").Style(
					s.FontSize(float32(t.TextMeta)),
					s.FontWeight(s.Semibold),
					s.TextColor(t.TextMuted),
				)
				ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(float32(t.Spacing4))).Children(func() {
					for _, f := range tree.Folders {
						folder := f
						in := paperInFolder(paper, folder.ID, tree)
						variant := components.ButtonGhost
						if in {
							variant = components.ButtonSecondary
						}
						components.ButtonWith(folder.Name, components.ButtonOptions{
							Variant:     variant,
							LeadingIcon: lucide.Folder(),
						}).OnClick(func() {
							if st.Actions.OnAssignFolder != nil {
								st.Actions.OnAssignFolder(folder.ID, []string{paper.ID})
							}
						})
					}
				})
			})
		}

		components.HairlineDivider()

		// Full Abstract.
		ui.Column().Style(s.Width(s.Fill), s.Gap(float32(t.Spacing4))).Children(func() {
			ui.Text("摘要").Style(
				s.FontSize(float32(t.TextMeta)),
				s.FontWeight(s.Semibold),
				s.TextColor(t.TextMuted),
			)
			abs := strings.TrimSpace(paper.Abstract)
			if abs == "" {
				ui.Text("暂无摘要，点击下方“补全元数据”可按 DOI / 标题拉取摘要。").Style(
					s.FontSize(float32(t.TextData)),
					s.TextColor(t.TextMuted),
				)
			} else {
				ui.Text(abs).Style(
					s.FontSize(float32(t.TextData)),
					s.TextColor(t.Text),
				)
			}
		})

		components.HairlineDivider()

		// Live Citation Preview block (Plain / Markdown / RTF copy buttons).
		ui.Column().Style(s.Width(s.Fill), s.Gap(float32(t.Spacing8))).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				ui.Text("实时引用预览").Style(
					s.FontSize(float32(t.TextMeta)),
					s.FontWeight(s.Semibold),
					s.TextColor(t.TextMuted),
				)
				components.Badge(citationStyleLabel(styleID), components.BadgeNeutral)
			})

			ui.Column().Style(
				s.Width(s.Fill),
				s.Padding(float32(t.Spacing12)),
				s.Radius(float32(t.ControlRadius)),
				s.Background(t.RecessedWell),
				s.BorderWidth(1),
				s.BorderColor(t.Line1),
			).Children(func() {
				ui.Text(preview.Plain).Style(
					s.FontSize(float32(t.TextData)),
					s.FontFeatures("tnum"),
					s.TextColor(t.Text),
				)
			})

			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(float32(t.Spacing8))).Children(func() {
				craft.CopyMorphButton(t.Tokens, "copy-plain-"+paper.ID, st.copyPlainDone, "复制纯文本", "已复制", func() {
					if st.Actions.OnCopyText != nil {
						st.Actions.OnCopyText(preview.Plain, "纯文本引文")
					}
				})
				craft.CopyMorphButton(t.Tokens, "copy-md-"+paper.ID, st.copyMarkdownDone, "复制 Markdown", "已复制", func() {
					if st.Actions.OnCopyText != nil {
						st.Actions.OnCopyText(firstNonEmpty(preview.Markdown, preview.Plain), "Markdown 引文")
					}
				})
				craft.CopyMorphButton(t.Tokens, "copy-rtf-"+paper.ID, st.copyRTFDone, "复制 RTF", "已复制", func() {
					if st.Actions.OnCopyText != nil {
						st.Actions.OnCopyText(firstNonEmpty(preview.RTF, preview.Plain), "RTF 引文")
					}
				})
			})
		})

		components.HairlineDivider()

		// Attachments list.
		ui.Column().Style(s.Width(s.Fill), s.Gap(float32(t.Spacing8))).Children(func() {
			ui.Text("全文与附件").Style(
				s.FontSize(float32(t.TextMeta)),
				s.FontWeight(s.Semibold),
				s.TextColor(t.TextMuted),
			)
			atts := paper.Attachments
			if len(atts) == 0 && (paper.HasPDF || strings.TrimSpace(paper.PDFPath) != "") {
				atts = []library.Attachment{{
					ID:      "main_pdf",
					Role:    "main_pdf",
					RelPath: paper.PDFPath,
					AbsPath: paper.PDFPath,
					Label:   filepath.Base(paper.PDFPath),
				}}
			}
			if len(atts) == 0 {
				ui.Text("尚未关联本地全文 PDF").Style(
					s.FontSize(float32(t.TextData)),
					s.TextColor(t.TextMuted),
				)
			} else {
				for _, att := range atts {
					name := firstNonEmpty(att.Label, filepath.Base(firstNonEmpty(att.RelPath, att.AbsPath)), "全文文件.pdf")
					roleLbl := attachmentRoleLabel(att.Role)
					sizeStr := formatByteSize(att.Bytes)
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
						ui.Row().Style(s.Align(s.Center), s.Gap(float32(t.Spacing8)), s.Grow(1), s.MinWidth(0)).Children(func() {
							ui.Icon(lucide.Paperclip()).Style(
								s.Width(float32(t.IconSm)),
								s.Height(float32(t.IconSm)),
								s.TextColor(t.TextMuted),
								s.NoShrink(true),
							)
							ui.Text(name).Style(
								s.FontSize(float32(t.TextData)),
								s.TextColor(t.Text),
								s.SingleLine(true),
								s.Ellipsis("…"),
							)
						})
						ui.Row().Style(s.Align(s.Center), s.Gap(float32(t.Spacing8)), s.NoShrink(true)).Children(func() {
							if sizeStr != "" {
								ui.Text(sizeStr).Style(
									s.FontSize(float32(t.TextMeta)),
									s.FontFeatures("tnum"),
									s.TextColor(t.TextMuted),
								)
							}
							components.Badge(roleLbl, components.BadgeNeutral)
						})
					})
				}
			}
		})
	})
}

func (st *State) attachPaperContextMenu(t theme.Tokens, target ui.Element, paper library.Paper) {
	craft.ContextMenu(t.Tokens, target, func(m *craft.Menu) {
		m.Item("进入沉浸精读").Icon(lucide.BookOpen()).OnClick(func() {
			st.OpenPaperForReading(paper, paper.ToPaperCard(), nil)
			if st.Actions.OnOpenReader != nil {
				st.Actions.OnOpenReader(paper.ID)
			}
		})
		m.Item("复制当前格式引文").Icon(lucide.Copy()).OnClick(func() {
			styleID := st.CitationStyleID.Peek()
			prev := st.resolveCitationPreview(paper, styleID)
			if st.Actions.OnCopyText != nil {
				st.Actions.OnCopyText(prev.Plain, citationStyleLabel(styleID))
			}
		})
		m.Item("复制 CiteKey").Icon(lucide.Quote()).OnClick(func() {
			if st.Actions.OnCopyText != nil {
				st.Actions.OnCopyText("@"+effectivePaperKey(paper), "CiteKey")
			}
		})
		m.Separator()
		m.Item("补全元数据").Icon(lucide.Sparkles()).OnClick(func() {
			if st.Actions.OnEnrichPaper != nil {
				st.Actions.OnEnrichPaper(paper.ID)
			}
		})
	})
}

func (st *State) renderMiniCheckbox(t theme.Tokens, checked bool, label string, onToggle func()) {
	bg := t.Surface
	bd := t.BorderStrong
	if checked {
		bg = t.Accent
		bd = t.Accent
	}
	btn := ui.ButtonBase().Label(label).OnClick(onToggle).Style(
		motion.TactilePress(),
		s.Width(float32(t.Spacing16)),
		s.Height(float32(t.Spacing16)),
		s.Radius(float32(t.Spacing4)),
		s.Background(bg),
		s.BorderWidth(1),
		s.BorderColor(bd),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.NoShrink(true),
	)
	btn.Children(func() {
		if checked {
			ui.Icon(lucide.Check()).Style(
				s.Width(float32(t.Spacing12)),
				s.Height(float32(t.Spacing12)),
				s.TextColor(t.AccentText),
			)
		}
	})
}

func (st *State) renderCiteKeyChip(t theme.Tokens, citeKey string, pinned bool) {
	ui.Row().Style(
		s.Padding(0, float32(t.Spacing4)),
		s.Radius(float32(t.ControlRadius)),
		s.Background(t.Fill1),
		s.Align(s.Center),
		s.Gap(float32(t.Spacing4)),
		s.NoShrink(true),
	).Children(func() {
		if pinned {
			ui.Icon(lucide.Lock()).Style(
				s.Width(float32(t.Spacing12)),
				s.Height(float32(t.Spacing12)),
				s.TextColor(t.Accent),
			)
		}
		ui.Text("@"+citeKey).Style(
			s.FontSize(float32(t.TextMeta)),
			s.FontFeatures("tnum"),
			s.TextColor(t.TextMuted),
			s.SingleLine(true),
		)
	})
}

func (st *State) renderPaperStatusCluster(t theme.Tokens, p library.Paper) {
	state := geo.StatusDraft
	tip := "仅题录元数据"
	if isPaperParsed(p) {
		state = geo.StatusDone
		tip = "已完成精读解析"
	} else if p.HasPDF || strings.TrimSpace(p.PDFPath) != "" {
		state = geo.StatusActive
		tip = "已关联全文 PDF，待精读解析"
	}
	el := ui.Row().Style(
		s.Align(s.Center),
		s.Gap(float32(t.Spacing8)),
		s.NoShrink(true),
	).Children(func() {
		geo.StatusGlyph(t.Tokens, state, geo.WithStatusSize(float32(t.Spacing8)), geo.WithStatusLabel(tip))
		geo.DensityMeter(
			t.Tokens,
			paperCompletenessFraction(p),
			geo.WithDensityStyle(geo.DensityDiscrete),
			geo.WithDensityBars(4),
			geo.WithDensityWidth(float32(t.Spacing32)),
			geo.WithDensityLabel("文献完整度"),
		)
	})
	components.Tooltip(el, tip)
}

func formatVenueMetrics(p library.Paper) string {
	parts := make([]string, 0, 2)
	if p.ImpactFactor > 0 {
		parts = append(parts, fmt.Sprintf("IF %.1f", p.ImpactFactor))
	}
	if part := strings.TrimSpace(p.JournalPartition); part != "" {
		parts = append(parts, part)
	}
	return strings.Join(parts, " · ")
}

func dedupLevelBadge(level int, isPreprint bool) (string, components.BadgeVariant) {
	if isPreprint || level == 3 {
		return "L3 预印本升级", components.BadgeAccent
	}
	switch level {
	case 1:
		return "L1 文件指纹", components.BadgeDanger
	case 2:
		return "L2 权威标识", components.BadgeWarning
	default:
		return "L4 标题相似", components.BadgeNeutral
	}
}

func attachmentRoleLabel(role string) string {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "main_pdf":
		return "主全文 PDF"
	case "supplementary":
		return "补充材料"
	case "preprint":
		return "预印本"
	case "jats_xml":
		return "结构化 XML"
	default:
		return "附件"
	}
}

func formatByteSize(n int64) string {
	if n <= 0 {
		return ""
	}
	const mb = 1024 * 1024
	if n >= mb {
		return fmt.Sprintf("%.1f MB", float64(n)/float64(mb))
	}
	const kb = 1024
	if n >= kb {
		return fmt.Sprintf("%.0f KB", float64(n)/float64(kb))
	}
	return fmt.Sprintf("%d B", n)
}

func truncateRunes(s string, maxLen int) string {
	rs := []rune(strings.TrimSpace(s))
	if len(rs) <= maxLen {
		return string(rs)
	}
	return string(rs[:maxLen]) + "…"
}
