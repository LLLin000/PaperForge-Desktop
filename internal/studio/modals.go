package studio

import (
	"fmt"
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

func (st *State) renderImportModal(tok theme.Tokens) {
	ui.Show(st.ImportOpen, func() {
		ui.Overlay(func() {
			ui.Shortcut(0, ui.KeyEscape, func() {
				if !st.Layers.DismissTop() {
					st.ImportOpen.Set(false)
				}
			})

			// Modal backdrop + centered dialog container.
			ui.Box().Modal().Role(ui.RoleDialog).Label("统一文献导入中心").Style(
				motion.MobileOverlayFadeTransition(),
				s.Position(s.Absolute),
				s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
				s.Width(s.Fill),
				s.Height(s.Fill),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.Padding(float32(tok.Spacing24)),
				theme.DynamicStyle(func(t theme.Tokens) s.Attr {
					return s.Background(t.Scrim)
				}),
			).Children(func() {
				// Clickable scrim layer behind dialog card.
				ui.ButtonBase().Label("关闭导入中心背景").OnClick(func() {
					st.ImportOpen.Set(false)
				}).Style(
					s.Position(s.Absolute),
					s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
				)

				// Centered modal card.
				ui.Column().Style(
					motion.ModalDialogTransition(),
					s.Width(s.Percent(92)),
					s.MaxWidth(float32(tok.Spacing48)*14),
					s.MaxHeight(s.Percent(88)),
					s.Overflow(s.Clip),
					s.ZIndex(2),
					theme.DynamicStyle(func(t theme.Tokens) s.Attr {
						return s.Of(
							craft.ElevationStyle(t.Tokens, craft.LevelModal),
							s.Radius(float32(t.DialogRadius)),
						)
					}),
				).Children(func() {
					// Dialog header (zero filler subtitle).
					ui.Row().Style(
						s.Width(s.Fill),
						s.Padding(float32(tok.Spacing16), float32(tok.Spacing20)),
						s.Align(s.Center),
						s.Justify(s.SpaceBetween),
						s.Gap(float32(tok.Spacing12)),
						s.NoShrink(true),
					).Children(func() {
						ui.Text("导入文献").Style(
							theme.DynamicStyle(func(t theme.Tokens) s.Attr {
								return s.Of(
									s.FontSize(float32(t.TextSection)),
									s.FontWeight(s.Bold),
									s.TextColor(t.Text),
								)
							}),
						)
						components.IconButton(lucide.X(), "关闭", components.ButtonGhost).OnClick(func() {
							st.ImportOpen.Set(false)
						})
					})

					// 3-tab bar.
					ui.Row().Style(
						s.Width(s.Fill),
						s.Padding(0, float32(tok.Spacing20), float32(tok.Spacing12), float32(tok.Spacing20)),
						s.Align(s.Center),
						s.NoShrink(true),
					).Children(func() {
						ui.Dynamic(func() {
							t := theme.TrackedTokens()
							geo.SegmentIconBar(t.Tokens, st.ImportTab, []geo.SegmentIconOption[ImportTab]{
								{Value: ImportPDF, Icon: lucide.FileText(), Label: "本地 PDF", Short: "本地 PDF"},
								{Value: ImportBatch, Icon: lucide.Files(), Label: "批量文本", Short: "批量文本"},
								{Value: ImportZotero, Icon: lucide.Database(), Label: "Zotero 迁移", Short: "Zotero 迁移"},
							}, geo.WithSegmentLabel("导入方式"), geo.WithSegmentMode(geo.ModeAlwaysLabel))
						})
					})

					components.HairlineDivider()

					// Scrollable tab content body.
					ui.ScrollView().Style(
						s.Width(s.Fill),
						s.Grow(1),
						s.MinHeight(0),
					).Children(func() {
						ui.Column().Style(
							s.Width(s.Fill),
							s.Padding(float32(tok.Spacing20)),
							s.Gap(float32(tok.Spacing16)),
						).Children(func() {
							// Live import status strip when busy or status message present.
							ui.Dynamic(func() {
								busy := st.ImportBusy.Get()
								msg := strings.TrimSpace(st.ImportStatus.Get())
								if !busy && msg == "" {
									return
								}
								t := theme.TrackedTokens()
								ui.Row().Style(
									s.Width(s.Fill),
									s.Padding(float32(t.Spacing8), float32(t.Spacing12)),
									s.Radius(float32(t.ControlRadius)),
									s.Background(t.Surface),
									s.BorderWidth(1),
									s.BorderColor(t.BorderSubtle),
									s.Align(s.Center),
									s.Gap(float32(t.Spacing8)),
								).Children(func() {
									if busy {
										geo.ProgressRing(t.Tokens, 0.45, geo.WithProgressSize(float32(t.IconMd)))
									} else {
										geo.StatusGlyph(t.Tokens, geo.StatusDone, geo.WithStatusSize(float32(t.Spacing8)))
									}
									lbl := msg
									if lbl == "" {
										lbl = "处理中…"
									}
									ui.Text(lbl).Style(
										s.FontSize(float32(t.TextData)),
										s.FontFeatures("tnum"),
										s.TextColor(t.Text),
									)
								})
							})

							ui.Dynamic(func() {
								switch st.ImportTab.Get() {
								case ImportBatch:
									st.renderImportBatchTab(tok)
								case ImportZotero:
									st.renderImportZoteroTab(tok)
								default:
									st.renderImportPDFTab(tok)
								}
							})
						})
					})
				})
			})
		})
	})
}

func (st *State) renderImportPDFTab(tok theme.Tokens) {
	ui.Column().Style(s.Width(s.Fill), s.Align(s.Start), s.Gap(float32(tok.Spacing12))).Children(func() {
		ui.Text("PDF 路径").Style(
			theme.DynamicStyle(func(t theme.Tokens) s.Attr {
				return s.Of(
					s.FontSize(float32(t.TextMeta)),
					s.FontWeight(s.Semibold),
					s.TextColor(t.TextMuted),
				)
			}),
		)

		pathInput := components.TextBox(st.ImportPDFPath, components.TextBoxOptions{
			Placeholder: "/path/to/paper.pdf",
			Label:       "PDF 路径",
		})
		pathInput.Style(s.Width(s.Fill))

		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(float32(tok.Spacing8)),
		).Children(func() {
			st.renderArchiveModeSelector()
			ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing8))).Children(func() {
				components.Button("取消", components.ButtonGhost).OnClick(func() {
					st.ImportOpen.Set(false)
				})
				components.ButtonWith("导入", components.ButtonOptions{
					Variant:     components.ButtonPrimary,
					LeadingIcon: lucide.Upload(),
				}).OnClick(func() {
					pdfPath := strings.TrimSpace(st.ImportPDFPath.Peek())
					if pdfPath == "" {
						st.ImportStatus.Set("请填写 PDF 路径")
						return
					}
					if st.Actions.OnImportPDF != nil {
						st.Actions.OnImportPDF(pdfPath, st.SelectedFolderID.Peek(), st.ImportArchiveMode.Peek())
					}
				})
			})
		})
	})
}

func (st *State) renderImportBatchTab(tok theme.Tokens) {
	ui.Column().Style(s.Width(s.Fill), s.Align(s.Start), s.Gap(float32(tok.Spacing12))).Children(func() {
		ta := components.TextArea(st.ImportBatchText).
			Lines(6, 12).
			Placeholder("粘贴 DOI / PMID / arXiv / CSTR / BibTeX / RIS / 参考文献列表…")
		ta.Style(s.Width(s.Fill))

		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.End),
			s.Gap(float32(tok.Spacing8)),
		).Children(func() {
			components.Button("清空", components.ButtonGhost).OnClick(func() {
				st.ImportBatchText.Set("")
			})
			components.ButtonWith("导入", components.ButtonOptions{
				Variant:     components.ButtonPrimary,
				LeadingIcon: lucide.Sparkles(),
			}).OnClick(func() {
				raw := strings.TrimSpace(st.ImportBatchText.Peek())
				if raw == "" {
					st.ImportStatus.Set("请先粘贴文献内容")
					return
				}
				if st.Actions.OnImportBatch != nil {
					st.Actions.OnImportBatch(raw, st.SelectedFolderID.Peek())
				}
			})
		})
	})
}

func (st *State) renderImportZoteroTab(tok theme.Tokens) {
	ui.Column().Style(s.Width(s.Fill), s.Align(s.Start), s.Gap(float32(tok.Spacing12))).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
		).Children(func() {
			ui.Text("Zotero 目录").Style(
				theme.DynamicStyle(func(t theme.Tokens) s.Attr {
					return s.Of(
						s.FontSize(float32(t.TextMeta)),
						s.FontWeight(s.Semibold),
						s.TextColor(t.TextMuted),
					)
				}),
			)
			ui.Text("只读快照，不修改原库").Style(
				theme.DynamicStyle(func(t theme.Tokens) s.Attr {
					return s.Of(
						s.FontSize(float32(t.TextMeta)),
						s.TextColor(t.TextMuted),
					)
				}),
			)
		})

		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Gap(float32(tok.Spacing8)),
		).Children(func() {
			dirInput := components.TextBox(st.ImportZoteroDir, components.TextBoxOptions{
				Placeholder: "~/Zotero",
				Label:       "Zotero 目录",
			})
			dirInput.Style(s.Grow(1), s.MinWidth(0))

			components.ButtonWith("预览", components.ButtonOptions{
				Variant:     components.ButtonOutline,
				LeadingIcon: lucide.Search(),
			}).OnClick(func() {
				if st.Actions.OnPreviewZotero != nil {
					st.Actions.OnPreviewZotero(strings.TrimSpace(st.ImportZoteroDir.Peek()))
				}
			})
		})

		// Flat 4-column hairline stat strip (no box-in-box).
		ui.Dynamic(func() {
			t := theme.TrackedTokens()
			prev := st.ZoteroPreview.Get()
			if prev == nil {
				return
			}
			bbtLabel := "无"
			if prev.HasBBT {
				bbtLabel = "已识别"
			}
			ui.Row().Style(
				s.Width(s.Fill),
				s.Radius(float32(t.ControlRadius)),
				s.Background(t.Surface),
				s.BorderWidth(1),
				s.BorderColor(t.Line1),
				s.Align(s.Stretch),
			).Children(func() {
				st.renderStatCell(t, "文献", strconv.Itoa(prev.TotalItems), false)
				st.renderStatCell(t, "集合", strconv.Itoa(prev.TotalCollections), true)
				st.renderStatCell(t, "附件", strconv.Itoa(prev.TotalAttachments), true)
				st.renderStatCell(t, "BBT", bbtLabel, true)
			})
		})

		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(float32(tok.Spacing8)),
		).Children(func() {
			st.renderArchiveModeSelector()
			ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing8))).Children(func() {
				components.Button("取消", components.ButtonGhost).OnClick(func() {
					st.ImportOpen.Set(false)
				})
				components.ButtonWith("开始迁移", components.ButtonOptions{
					Variant:     components.ButtonPrimary,
					LeadingIcon: lucide.Database(),
				}).OnClick(func() {
					if st.Actions.OnMigrateZotero != nil {
						st.Actions.OnMigrateZotero(strings.TrimSpace(st.ImportZoteroDir.Peek()), st.ImportArchiveMode.Peek())
					}
				})
			})
		})

		// Compact single-line migration report strip.
		ui.Dynamic(func() {
			t := theme.TrackedTokens()
			rep := st.ZoteroReport.Get()
			if rep == nil {
				return
			}
			ui.Column().Style(
				s.Width(s.Fill),
				s.Padding(float32(t.Spacing8), float32(t.Spacing12)),
				s.Radius(float32(t.ControlRadius)),
				s.Background(t.Surface),
				s.BorderWidth(1),
				s.BorderColor(t.Line1),
				s.Gap(float32(t.Spacing4)),
			).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(float32(t.Spacing8))).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(float32(t.Spacing8)), s.MinWidth(0), s.Grow(1)).Children(func() {
						geo.StatusGlyph(t.Tokens, geo.StatusDone, geo.WithStatusSize(float32(t.Spacing8)))
						ui.Text(fmt.Sprintf(
							"已导入 %d · 跳过 %d · 课题 %d · 附件 %d",
							rep.Imported, rep.SkippedExisting, rep.FoldersCreated, rep.AttachmentsLinked,
						)).Style(
							s.FontSize(float32(t.TextMeta)),
							s.FontFeatures("tnum"),
							s.TextColor(t.Text),
							s.SingleLine(true),
							s.Ellipsis("…"),
						)
					})
					ui.Text(fmt.Sprintf("%.1fs", float64(rep.DurationMs)/1000.0)).Style(
						s.FontSize(float32(t.TextMeta)),
						s.FontFeatures("tnum"),
						s.TextColor(t.TextMuted),
						s.NoShrink(true),
					)
				})
				for _, w := range rep.Warnings {
					if strings.TrimSpace(w) == "" {
						continue
					}
					ui.Text(w).Style(
						s.FontSize(float32(t.TextMeta)),
						s.TextColor(t.WarningText),
					)
				}
			})
		})
	})
}

func (st *State) renderArchiveModeSelector() {
	ui.Dynamic(func() {
		t := theme.TrackedTokens()
		geo.SegmentIconBar(t.Tokens, st.ImportArchiveMode, []geo.SegmentIconOption[library.ArchiveMode]{
			{Value: library.ArchiveCopy, Icon: lucide.Archive(), Label: "复制归档", Short: "复制归档"},
			{Value: library.ArchiveLink, Icon: lucide.Link(), Label: "原位链接", Short: "原位链接"},
		}, geo.WithSegmentLabel("PDF 归档"), geo.WithSegmentMode(geo.ModeAlwaysLabel))
	})
}

func (st *State) renderStatCell(t theme.Tokens, label, value string, dividerLeft bool) {
	if dividerLeft {
		ui.Box().Style(
			s.Width(1),
			s.Background(t.Line1),
			s.NoShrink(true),
		)
	}
	ui.Column().Style(
		s.Grow(1),
		s.Basis(0),
		s.MinWidth(0),
		s.Padding(float32(t.Spacing8), float32(t.Spacing12)),
		s.Gap(float32(t.Spacing4)),
	).Children(func() {
		ui.Text(label).Style(
			s.FontSize(float32(t.TextMeta)),
			s.TextColor(t.TextMuted),
			s.SingleLine(true),
		)
		ui.Text(value).Style(
			s.FontSize(float32(t.TextSection)),
			s.FontWeight(s.Semibold),
			s.FontFeatures("tnum"),
			s.TextColor(t.Text),
			s.SingleLine(true),
		)
	})
}

func (st *State) renderSettingsSidePeek(tok theme.Tokens) {
	sideW := float32(tok.Spacing48)*9 + float32(tok.Spacing32)
	ui.Dynamic(func() {
		t := theme.TrackedTokens()
		craft.SidePeek(t.Tokens, st.SettingsOpen, craft.SidePeekOptions{
			Title: "设置",
			Icon:  lucide.Settings(),
			Width: sideW,
		}, func() {
			st.renderSettingsBody(tok)
		})
	})
}

func (st *State) renderSettingsBody(tok theme.Tokens) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(float32(tok.Spacing16))).Children(func() {
		// Section 1: Paper theme presets + inline light/dark toggle.
		ui.Dynamic(func() {
			t := theme.TrackedTokens()
			curPreset := st.PresetKey.Get()
			isDark := st.DarkMode.Get()

			ui.Column().Style(s.Width(s.Fill), s.Gap(float32(t.Spacing8))).Children(func() {
				ui.Row().Style(
					s.Width(s.Fill),
					s.Align(s.Center),
					s.Justify(s.SpaceBetween),
				).Children(func() {
					ui.Text("外观").Style(
						s.FontSize(float32(t.TextMeta)),
						s.FontWeight(s.Semibold),
						s.TextColor(t.TextMuted),
					)
					btnLabel := "深色"
					btnIcon := lucide.Moon()
					if isDark || t.Dark {
						btnLabel = "浅色"
						btnIcon = lucide.Sun()
					}
					components.ButtonWith(btnLabel, components.ButtonOptions{
						Variant:     components.ButtonGhost,
						LeadingIcon: btnIcon,
					}).OnClick(func() {
						st.DarkMode.Set(!st.DarkMode.Peek())
						if st.Actions.OnToggleDark != nil {
							st.Actions.OnToggleDark()
						}
					})
				})

				ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(float32(t.Spacing8))).Children(func() {
					for _, opt := range theme.PresetOptions() {
						preset := opt
						variant := components.ButtonOutline
						if curPreset == string(preset.Key) {
							variant = components.ButtonPrimary
						}
						components.Button(preset.Label, variant).OnClick(func() {
							keyStr := string(preset.Key)
							st.PresetKey.Set(keyStr)
							theme.ApplyLook(keyStr, false, 0)
							if st.Actions.OnApplyPreset != nil {
								st.Actions.OnApplyPreset(keyStr)
							}
						})
					}
				})
			})
		})

		components.HairlineDivider()

		// Section 2: PDF archive mode (single balanced row, zero filler explanation).
		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(float32(tok.Spacing12)),
		).Children(func() {
			ui.Text("PDF 归档").Style(
				theme.DynamicStyle(func(t theme.Tokens) s.Attr {
					return s.Of(
						s.FontSize(float32(t.TextMeta)),
						s.FontWeight(s.Semibold),
						s.TextColor(t.TextMuted),
					)
				}),
			)
			st.renderArchiveModeSelector()
		})

		components.HairlineDivider()

		// Section 3: refs.bib auto sync targets.
		ui.Column().Style(s.Width(s.Fill), s.Gap(float32(tok.Spacing8))).Children(func() {
			ui.Text("refs.bib 同步").Style(
				theme.DynamicStyle(func(t theme.Tokens) s.Attr {
					return s.Of(
						s.FontSize(float32(t.TextMeta)),
						s.FontWeight(s.Semibold),
						s.TextColor(t.TextMuted),
					)
				}),
			)

			ui.Dynamic(func() {
				t := theme.TrackedTokens()
				targets := st.BibExports.Get()
				if len(targets) == 0 {
					ui.Text("暂未绑定").Style(
						s.FontSize(float32(t.TextMeta)),
						s.TextColor(t.TextMuted),
					)
					return
				}
				tree := st.OrgTree.Get()
				ui.Column().Style(
					s.Width(s.Fill),
					s.Radius(float32(t.ControlRadius)),
					s.Background(t.Surface),
					s.BorderWidth(1),
					s.BorderColor(t.Line1),
					s.Overflow(s.Clip),
				).Children(func() {
					for i, tgt := range targets {
						scopeLbl := "全部"
						if tgt.FolderID != "" {
							scopeLbl = tgt.FolderID
							for _, f := range tree.Folders {
								if f.ID == tgt.FolderID {
									scopeLbl = f.Name
									break
								}
							}
						}
						state := geo.StatusPlanned
						if tgt.Enabled {
							state = geo.StatusDone
						}
						rowStyle := []s.Attr{
							s.Width(s.Fill),
							s.Padding(float32(t.Spacing8), float32(t.Spacing12)),
							s.Align(s.Center),
							s.Gap(float32(t.Spacing8)),
						}
						if i < len(targets)-1 {
							rowStyle = append(rowStyle, s.BorderWidth(0, 0, 1, 0), s.BorderColor(t.Line1))
						}
						ui.Row().Style(rowStyle...).Children(func() {
							geo.StatusGlyph(t.Tokens, state, geo.WithStatusSize(float32(t.Spacing8)))
							ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
								ui.Text(scopeLbl).Style(
									s.FontSize(float32(t.TextData)),
									s.FontWeight(s.Medium),
									s.TextColor(t.Text),
									s.SingleLine(true),
								)
								ui.Text(tgt.OutputPath).Style(
									s.FontSize(float32(t.TextMeta)),
									s.TextColor(t.TextMuted),
									s.SingleLine(true),
									s.Ellipsis("…"),
								)
							})
						})
					}
				})
			})

			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(float32(tok.Spacing8))).Children(func() {
				bibIn := components.TextBox(st.BibExportPath, components.TextBoxOptions{
					Placeholder: "/path/to/refs.bib",
					Label:       "refs.bib 路径",
				})
				bibIn.Style(s.Grow(1), s.MinWidth(0))

				components.ButtonWith("添加", components.ButtonOptions{
					Variant:     components.ButtonOutline,
					LeadingIcon: lucide.Plus(),
				}).OnClick(func() {
					outPath := strings.TrimSpace(st.BibExportPath.Peek())
					if outPath == "" {
						return
					}
					if st.Actions.OnRegisterBibExport != nil {
						st.Actions.OnRegisterBibExport(st.SelectedFolderID.Peek(), outPath)
					}
					st.BibExportPath.Set("")
				})
			})
		})

		components.HairlineDivider()

		// Section 4: Progressive disclosure for local status (collapsed by default).
		ui.Dynamic(func() {
			t := theme.TrackedTokens()
			p := st.Pulse.Get()
			open := st.SettingsAdvancedOpen.Get()
			chevron := lucide.ChevronRight()
			if open {
				chevron = lucide.ChevronDown()
			}
			summaryState := geo.StatusPlanned
			summaryTxt := "初始化中"
			if p.LibraryReady && p.SemanticReady {
				summaryState = geo.StatusDone
				summaryTxt = "就绪"
			} else if p.LibraryReady {
				summaryState = geo.StatusActive
				summaryTxt = "部分就绪"
			}

			ui.Column().Style(s.Width(s.Fill), s.Gap(float32(t.Spacing8))).Children(func() {
				ui.ButtonBase().Label("高级状态").OnClick(func() {
					st.SettingsAdvancedOpen.Set(!st.SettingsAdvancedOpen.Peek())
				}).Style(
					s.Width(s.Fill),
					s.Padding(float32(t.Spacing4), 0),
					s.Align(s.Center),
					s.Justify(s.SpaceBetween),
					s.Radius(float32(t.ControlRadius)),
					s.Hover(s.Background(t.GhostHover)),
				).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(float32(t.Spacing4))).Children(func() {
						ui.Icon(chevron).Style(
							s.Width(float32(t.IconSm)),
							s.Height(float32(t.IconSm)),
							s.TextColor(t.TextMuted),
						)
						ui.Text("高级状态").Style(
							s.FontSize(float32(t.TextMeta)),
							s.FontWeight(s.Semibold),
							s.TextColor(t.TextMuted),
						)
					})
					ui.Row().Style(s.Align(s.Center), s.Gap(float32(t.Spacing8))).Children(func() {
						geo.StatusGlyph(t.Tokens, summaryState, geo.WithStatusSize(float32(t.Spacing8)))
						ui.Text(summaryTxt).Style(
							s.FontSize(float32(t.TextMeta)),
							s.TextColor(t.TextMuted),
						)
					})
				})

				if open {
					ui.Column().Style(
						s.Width(s.Fill),
						s.Radius(float32(t.ControlRadius)),
						s.Background(t.Surface),
						s.BorderWidth(1),
						s.BorderColor(t.Line1),
						s.Overflow(s.Clip),
					).Children(func() {
						st.renderCapabilityRow(t, "文献库", p.LibraryReady,
							fmt.Sprintf("%d 篇 · PDF %d", p.PaperCount, p.PDFCount),
							"未初始化", true,
						)
						st.renderCapabilityRow(t, "语义检索", p.SemanticReady,
							"就绪",
							"全文检索", true,
						)
						st.renderCapabilityRow(t, "精读解析", p.ReaderReady,
							fmt.Sprintf("%d/%d 篇", p.ParsedCount, p.PaperCount),
							"待解析", false,
						)
					})
				}
			})
		})
	})
}

func (st *State) renderCapabilityRow(t theme.Tokens, title string, ready bool, readyText, pendingText string, dividerBottom bool) {
	state := geo.StatusPlanned
	detail := pendingText
	if ready {
		state = geo.StatusDone
		detail = readyText
	}
	rowStyle := []s.Attr{
		s.Width(s.Fill),
		s.Padding(float32(t.Spacing8), float32(t.Spacing12)),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Gap(float32(t.Spacing8)),
	}
	if dividerBottom {
		rowStyle = append(rowStyle, s.BorderWidth(0, 0, 1, 0), s.BorderColor(t.Line1))
	}
	ui.Row().Style(rowStyle...).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(float32(t.Spacing8))).Children(func() {
			geo.StatusGlyph(t.Tokens, state, geo.WithStatusSize(float32(t.Spacing8)))
			ui.Text(title).Style(
				s.FontSize(float32(t.TextData)),
				s.FontWeight(s.Medium),
				s.TextColor(t.Text),
			)
		})
		ui.Text(detail).Style(
			s.FontSize(float32(t.TextMeta)),
			s.FontFeatures("tnum"),
			s.TextColor(t.TextMuted),
			s.SingleLine(true),
			s.Ellipsis("…"),
		)
	})
}

func (st *State) renderNewFolderModal(tok theme.Tokens) {
	ui.Show(st.NewFolderOpen, func() {
		ui.Overlay(func() {
			ui.Shortcut(0, ui.KeyEscape, func() {
				if !st.Layers.DismissTop() {
					st.NewFolderOpen.Set(false)
				}
			})

			ui.Box().Modal().Role(ui.RoleDialog).Label("新建课题").Style(
				motion.MobileOverlayFadeTransition(),
				s.Position(s.Absolute),
				s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
				s.Width(s.Fill),
				s.Height(s.Fill),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.Padding(float32(tok.Spacing24)),
				theme.DynamicStyle(func(t theme.Tokens) s.Attr {
					return s.Background(t.Scrim)
				}),
			).Children(func() {
				ui.ButtonBase().Label("关闭新建课题背景").OnClick(func() {
					st.NewFolderOpen.Set(false)
				}).Style(
					s.Position(s.Absolute),
					s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
				)

				ui.Column().Style(
					motion.ModalDialogTransition(),
					s.Width(s.Percent(90)),
					s.MaxWidth(float32(tok.Spacing48)*9),
					s.Padding(float32(tok.Spacing20)),
					s.Gap(float32(tok.Spacing16)),
					s.ZIndex(2),
					theme.DynamicStyle(func(t theme.Tokens) s.Attr {
						return s.Of(
							craft.ElevationStyle(t.Tokens, craft.LevelModal),
							s.Radius(float32(t.DialogRadius)),
						)
					}),
				).Children(func() {
					ui.Row().Style(
						s.Width(s.Fill),
						s.Align(s.Center),
						s.Justify(s.SpaceBetween),
					).Children(func() {
						ui.Text("新建课题").Style(
							theme.DynamicStyle(func(t theme.Tokens) s.Attr {
								return s.Of(
									s.FontSize(float32(t.TextSection)),
									s.FontWeight(s.Semibold),
									s.TextColor(t.Text),
								)
							}),
						)
						components.IconButton(lucide.X(), "关闭", components.ButtonGhost).OnClick(func() {
							st.NewFolderOpen.Set(false)
						})
					})

					submit := func() {
						name := strings.TrimSpace(st.NewFolderName.Peek())
						if name == "" {
							return
						}
						if st.Actions.OnCreateFolder != nil {
							st.Actions.OnCreateFolder(name, "")
						}
						st.NewFolderName.Set("")
						st.NewFolderOpen.Set(false)
					}

					nameIn := components.TextBox(st.NewFolderName, components.TextBoxOptions{
						Placeholder: "课题名称",
						Label:       "课题名称",
					})
					nameIn.Style(s.Width(s.Fill))
					nameIn.OnSubmit(submit)

					ui.Row().Style(
						s.Width(s.Fill),
						s.Align(s.Center),
						s.Justify(s.End),
						s.Gap(float32(tok.Spacing8)),
					).Children(func() {
						components.Button("取消", components.ButtonGhost).OnClick(func() {
							st.NewFolderOpen.Set(false)
						})
						components.ButtonWith("创建", components.ButtonOptions{
							Variant:     components.ButtonPrimary,
							LeadingIcon: lucide.FolderPlus(),
						}).OnClick(submit)
					})
				})
			})
		})
	})
}
