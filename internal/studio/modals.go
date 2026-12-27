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
					// Dialog header.
					ui.Row().Style(
						s.Width(s.Fill),
						s.Padding(float32(tok.Spacing16), float32(tok.Spacing20)),
						s.Align(s.Center),
						s.Justify(s.SpaceBetween),
						s.Gap(float32(tok.Spacing12)),
						s.NoShrink(true),
					).Children(func() {
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(float32(tok.Spacing4))).Children(func() {
							ui.Text("文献导入与迁移中心").Style(
								theme.DynamicStyle(func(t theme.Tokens) s.Attr {
									return s.Of(
										s.FontSize(float32(t.TextSection)),
										s.FontWeight(s.Bold),
										s.TextColor(t.Text),
									)
								}),
							)
							ui.Text("支持本地 PDF 归档、多格式参考文献批量解析，以及 Zotero 只读无锁迁移").Style(
								theme.DynamicStyle(func(t theme.Tokens) s.Attr {
									return s.Of(
										s.FontSize(float32(t.TextMeta)),
										s.TextColor(t.TextMuted),
									)
								}),
							)
						})
						components.IconButton(lucide.X(), "关闭导入中心", components.ButtonGhost).OnClick(func() {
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
								{Value: ImportPDF, Icon: lucide.FileText(), Label: "PDF 导入", Short: "PDF 导入"},
								{Value: ImportBatch, Icon: lucide.Files(), Label: "DOI / 批量文献", Short: "DOI / 批量文献"},
								{Value: ImportZotero, Icon: lucide.Database(), Label: "Zotero 10 秒迁移", Short: "Zotero 10 秒迁移"},
							}, geo.WithSegmentLabel("导入方式切换"), geo.WithSegmentMode(geo.ModeAlwaysLabel))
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
							// Live import status banner when busy or status message present.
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
									s.Background(t.InfoBg),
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
										lbl = "正在解析并归档文献…"
									}
									ui.Text(lbl).Style(
										s.FontSize(float32(t.TextData)),
										s.FontFeatures("tnum"),
										s.TextColor(t.InfoText),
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
		ui.Text("本地 PDF 文件路径").Style(
			theme.DynamicStyle(func(t theme.Tokens) s.Attr {
				return s.Of(
					s.FontSize(float32(t.TextMeta)),
					s.FontWeight(s.Semibold),
					s.TextColor(t.TextMuted),
				)
			}),
		)

		pathInput := components.TextBox(st.ImportPDFPath, components.TextBoxOptions{
			Placeholder: "输入或粘贴本地 PDF 文件绝对路径，例如 /path/to/paper.pdf",
			Label:       "本地 PDF 路径",
		})
		pathInput.Style(s.Width(s.Fill))

		ui.Text("文件归档方式").Style(
			theme.DynamicStyle(func(t theme.Tokens) s.Attr {
				return s.Of(
					s.FontSize(float32(t.TextMeta)),
					s.FontWeight(s.Semibold),
					s.TextColor(t.TextMuted),
				)
			}),
		)

		st.renderArchiveModeSelector()

		ui.Text("自动从 PDF 首页与内嵌元数据提取 DOI、标题、作者与发表年份，并按 Author_Year_Title 规范重命名。").Style(
			theme.DynamicStyle(func(t theme.Tokens) s.Attr {
				return s.Of(
					s.FontSize(float32(t.TextMeta)),
					s.TextColor(t.TextMuted),
				)
			}),
		)

		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.End),
			s.Gap(float32(tok.Spacing8)),
		).Children(func() {
			components.Button("取消", components.ButtonGhost).OnClick(func() {
				st.ImportOpen.Set(false)
			})
			components.ButtonWith("解析并入库", components.ButtonOptions{
				Variant:     components.ButtonPrimary,
				LeadingIcon: lucide.Upload(),
			}).OnClick(func() {
				pdfPath := strings.TrimSpace(st.ImportPDFPath.Peek())
				if pdfPath == "" {
					st.ImportStatus.Set("请先填写有效的本地 PDF 路径")
					return
				}
				if st.Actions.OnImportPDF != nil {
					st.Actions.OnImportPDF(pdfPath, st.SelectedFolderID.Peek(), st.ImportArchiveMode.Peek())
				}
			})
		})
	})
}

func (st *State) renderImportBatchTab(tok theme.Tokens) {
	ui.Column().Style(s.Width(s.Fill), s.Align(s.Start), s.Gap(float32(tok.Spacing12))).Children(func() {
		ui.Text("支持 DOI / PMID / arXiv / CSTR / BibTeX / RIS / CSL-JSON / EndNote / GB/T 7714 参考文献列表").Style(
			theme.DynamicStyle(func(t theme.Tokens) s.Attr {
				return s.Of(
					s.FontSize(float32(t.TextMeta)),
					s.FontWeight(s.Medium),
					s.TextColor(t.TextMuted),
				)
			}),
		)

		ta := components.TextArea(st.ImportBatchText).
			Lines(6, 12).
			Placeholder("每行一条 DOI / arXiv / PMID / CSTR，或直接粘贴整段 BibTeX / RIS / 参考文献列表…")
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
			components.ButtonWith("一键识别入库", components.ButtonOptions{
				Variant:     components.ButtonPrimary,
				LeadingIcon: lucide.Sparkles(),
			}).OnClick(func() {
				raw := strings.TrimSpace(st.ImportBatchText.Peek())
				if raw == "" {
					st.ImportStatus.Set("请粘贴至少一条标识符或参考文献条目")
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
		// Lock-free safety guarantee banner.
		ui.Dynamic(func() {
			t := theme.TrackedTokens()
			craft.InlineBanner(t.Tokens, craft.InlineBannerOptions{
				Icon:    lucide.ShieldCheck(),
				Tone:    craft.BannerSuccess,
				Message: "只读快照无锁迁移：绝不修改原 Zotero 库，无需关闭即可完整迁移目录、PDF 与 BBT 引用键。",
			})
		})

		ui.Text("Zotero 数据目录").Style(
			theme.DynamicStyle(func(t theme.Tokens) s.Attr {
				return s.Of(
					s.FontSize(float32(t.TextMeta)),
					s.FontWeight(s.Semibold),
					s.TextColor(t.TextMuted),
				)
			}),
		)

		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Gap(float32(tok.Spacing8)),
		).Children(func() {
			dirInput := components.TextBox(st.ImportZoteroDir, components.TextBoxOptions{
				Placeholder: "例如 ~/Zotero（包含 zotero.sqlite 的数据目录）",
				Label:       "Zotero 数据目录",
			})
			dirInput.Style(s.Grow(1), s.MinWidth(0))

			components.ButtonWith("扫描预览", components.ButtonOptions{
				Variant:     components.ButtonOutline,
				LeadingIcon: lucide.Search(),
			}).OnClick(func() {
				if st.Actions.OnPreviewZotero != nil {
					st.Actions.OnPreviewZotero(strings.TrimSpace(st.ImportZoteroDir.Peek()))
				}
			})
		})

		// Preview stat strip + migration trigger.
		ui.Dynamic(func() {
			t := theme.TrackedTokens()
			prev := st.ZoteroPreview.Get()
			if prev != nil {
				bbtLabel := "未检测到"
				if prev.HasBBT {
					bbtLabel = "已识别"
				}
				craft.ElevationCard(t.Tokens).Style(
					s.Width(s.Fill),
					s.Padding(float32(t.Spacing12)),
					s.Gap(float32(t.Spacing12)),
				).Children(func() {
					ui.Row().Style(
						s.Width(s.Fill),
						s.Align(s.Center),
						s.Justify(s.SpaceBetween),
					).Children(func() {
						ui.Text("扫描预览结果").Style(
							s.FontSize(float32(t.TextData)),
							s.FontWeight(s.Semibold),
							s.TextColor(t.Text),
						)
						if prev.EstimatedSeconds > 0 {
							ui.Text(fmt.Sprintf("预计耗时 %.1f 秒", prev.EstimatedSeconds)).Style(
								s.FontSize(float32(t.TextMeta)),
								s.FontFeatures("tnum"),
								s.TextColor(t.TextMuted),
							)
						}
					})

					ui.Row().Style(s.Width(s.Fill), s.Gap(float32(t.Spacing8))).Children(func() {
						st.renderStatTile(t, "文献条目", strconv.Itoa(prev.TotalItems))
						st.renderStatTile(t, "课题集合", strconv.Itoa(prev.TotalCollections))
						st.renderStatTile(t, "本地附件", strconv.Itoa(prev.TotalAttachments))
						st.renderStatTile(t, "BBT 引用键", bbtLabel)
					})
				})
			}
		})

		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(float32(tok.Spacing8)),
		).Children(func() {
			st.renderArchiveModeSelector()
			ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing8))).Children(func() {
				components.Button("关闭", components.ButtonGhost).OnClick(func() {
					st.ImportOpen.Set(false)
				})
				components.ButtonWith("开始无损迁移", components.ButtonOptions{
					Variant:     components.ButtonPrimary,
					LeadingIcon: lucide.Database(),
				}).OnClick(func() {
					if st.Actions.OnMigrateZotero != nil {
						st.Actions.OnMigrateZotero(strings.TrimSpace(st.ImportZoteroDir.Peek()), st.ImportArchiveMode.Peek())
					}
				})
			})
		})

		// Migration report summary card.
		ui.Dynamic(func() {
			t := theme.TrackedTokens()
			rep := st.ZoteroReport.Get()
			if rep == nil {
				return
			}
			craft.ElevationCard(t.Tokens).Style(
				s.Width(s.Fill),
				s.Padding(float32(t.Spacing12)),
				s.Gap(float32(t.Spacing8)),
			).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(float32(t.Spacing8))).Children(func() {
						geo.StatusGlyph(t.Tokens, geo.StatusDone, geo.WithStatusSize(float32(t.Spacing8)))
						ui.Text("无损迁移完成").Style(
							s.FontSize(float32(t.TextData)),
							s.FontWeight(s.Semibold),
							s.TextColor(t.Text),
						)
					})
					ui.Text(fmt.Sprintf("%d ms", rep.DurationMs)).Style(
						s.FontSize(float32(t.TextMeta)),
						s.FontFeatures("tnum"),
						s.TextColor(t.TextMuted),
					)
				})

				ui.Text(fmt.Sprintf(
					"新增导入 %d 篇 · 跳过已存在 %d 篇 · 创建文件夹 %d 个 · 关联附件 %d 份 · 固定引用键 %d 条",
					rep.Imported, rep.SkippedExisting, rep.FoldersCreated, rep.AttachmentsLinked, rep.CiteKeysPinned,
				)).Style(
					s.FontSize(float32(t.TextMeta)),
					s.FontFeatures("tnum"),
					s.TextColor(t.TextMuted),
				)

				for _, w := range rep.Warnings {
					if strings.TrimSpace(w) == "" {
						continue
					}
					ui.Text("提示："+w).Style(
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
			{Value: library.ArchiveCopy, Icon: lucide.Archive(), Label: "复制并规范重命名", Short: "复制并规范重命名"},
			{Value: library.ArchiveLink, Icon: lucide.Link(), Label: "原位链接", Short: "原位链接"},
		}, geo.WithSegmentLabel("PDF 归档策略"), geo.WithSegmentMode(geo.ModeAlwaysLabel))
	})
}

func (st *State) renderStatTile(t theme.Tokens, label, value string) {
	ui.Column().Style(
		s.Grow(1),
		s.Basis(0),
		s.MinWidth(0),
		s.Padding(float32(t.Spacing8), float32(t.Spacing12)),
		s.Radius(float32(t.ControlRadius)),
		s.Background(t.RecessedWell),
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
			Title:    "外观与文献库设置",
			Subtitle: "纸面配色 · 归档策略 · refs.bib 自动同步",
			Icon:     lucide.Settings(),
			Width:    sideW,
		}, func() {
			st.renderSettingsBody(tok)
		})
	})
}

func (st *State) renderSettingsBody(tok theme.Tokens) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(float32(tok.Spacing16))).Children(func() {
		// Section 1: Paper theme presets & light/dark toggle.
		ui.Dynamic(func() {
			t := theme.TrackedTokens()
			curPreset := st.PresetKey.Get()
			isDark := st.DarkMode.Get()

			ui.Column().Style(s.Width(s.Fill), s.Gap(float32(t.Spacing8))).Children(func() {
				ui.Text("纸面外观预设").Style(
					s.FontSize(float32(t.TextMeta)),
					s.FontWeight(s.Semibold),
					s.TextColor(t.TextMuted),
				)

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

				ui.Row().Style(
					s.Width(s.Fill),
					s.Padding(float32(t.Spacing8), float32(t.Spacing12)),
					s.Radius(float32(t.ControlRadius)),
					s.Background(t.RecessedWell),
					s.Align(s.Center),
					s.Justify(s.SpaceBetween),
				).Children(func() {
					ui.Text("明暗模式").Style(
						s.FontSize(float32(t.TextData)),
						s.TextColor(t.Text),
					)
					btnLabel := "切换至深色模式"
					btnIcon := lucide.Moon()
					if isDark || t.Dark {
						btnLabel = "切换至浅色模式"
						btnIcon = lucide.Sun()
					}
					components.ButtonWith(btnLabel, components.ButtonOptions{
						Variant:     components.ButtonOutline,
						LeadingIcon: btnIcon,
					}).OnClick(func() {
						st.DarkMode.Set(!st.DarkMode.Peek())
						if st.Actions.OnToggleDark != nil {
							st.Actions.OnToggleDark()
						}
					})
				})
			})
		})

		components.HairlineDivider()

		// Section 2: Library file archive policy.
		ui.Column().Style(s.Width(s.Fill), s.Align(s.Start), s.Gap(float32(tok.Spacing8))).Children(func() {
			ui.Text("全文归档策略").Style(
				theme.DynamicStyle(func(t theme.Tokens) s.Attr {
					return s.Of(
						s.FontSize(float32(t.TextMeta)),
						s.FontWeight(s.Semibold),
						s.TextColor(t.TextMuted),
					)
				}),
			)
			ui.Text("选择导入 PDF 时是复制并按 Author_Year_Title 规范重命名，还是保留原位链接。").Style(
				theme.DynamicStyle(func(t theme.Tokens) s.Attr {
					return s.Of(
						s.FontSize(float32(t.TextMeta)),
						s.TextColor(t.TextMuted),
					)
				}),
			)
			st.renderArchiveModeSelector()
		})

		components.HairlineDivider()

		// Section 3: Project-level automatic refs.bib sync targets.
		ui.Column().Style(s.Width(s.Fill), s.Gap(float32(tok.Spacing8))).Children(func() {
			ui.Text("课题自动 refs.bib 同步").Style(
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
					ui.Text("尚未绑定自动同步目标。添加后每次文献变动将自动更新目标 refs.bib。").Style(
						s.FontSize(float32(t.TextMeta)),
						s.TextColor(t.TextMuted),
					)
					return
				}
				tree := st.OrgTree.Get()
				for _, tgt := range targets {
					scopeLbl := "全部文献"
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
					ui.Row().Style(
						s.Width(s.Fill),
						s.Padding(float32(t.Spacing8), float32(t.Spacing12)),
						s.Radius(float32(t.ControlRadius)),
						s.Background(t.Surface),
						s.BorderWidth(1),
						s.BorderColor(t.Line1),
						s.Align(s.Center),
						s.Gap(float32(t.Spacing8)),
					).Children(func() {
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

			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(float32(tok.Spacing8))).Children(func() {
				bibIn := components.TextBox(st.BibExportPath, components.TextBoxOptions{
					Placeholder: "/path/to/manuscript/refs.bib",
					Label:       "自动导出 refs.bib 路径",
				})
				bibIn.Style(s.Grow(1), s.MinWidth(0))

				components.ButtonWith("添加同步", components.ButtonOptions{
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

		// Section 4: Honest local capability status (zero engine jargon).
		ui.Dynamic(func() {
			t := theme.TrackedTokens()
			p := st.Pulse.Get()
			ui.Column().Style(s.Width(s.Fill), s.Gap(float32(t.Spacing8))).Children(func() {
				ui.Text("本地文献能力状态").Style(
					s.FontSize(float32(t.TextMeta)),
					s.FontWeight(s.Semibold),
					s.TextColor(t.TextMuted),
				)

				st.renderCapabilityRow(t, "本地文献库", p.LibraryReady,
					fmt.Sprintf("已载入 %d 篇（含 PDF %d 篇）", p.PaperCount, p.PDFCount),
					"等待初始化本地目录",
				)
				st.renderCapabilityRow(t, "跨篇语义检索", p.SemanticReady,
					"语义索引就绪",
					"当前使用标题与摘要全文检索",
				)
				st.renderCapabilityRow(t, "精读解析", p.ReaderReady,
					fmt.Sprintf("已完成精读解析 %d / %d 篇", p.ParsedCount, p.PaperCount),
					"待触发首篇全文精读解析",
				)
			})
		})
	})
}

func (st *State) renderCapabilityRow(t theme.Tokens, title string, ready bool, readyText, pendingText string) {
	state := geo.StatusPlanned
	detail := pendingText
	if ready {
		state = geo.StatusDone
		detail = readyText
	}
	ui.Row().Style(
		s.Width(s.Fill),
		s.Padding(float32(t.Spacing8), float32(t.Spacing12)),
		s.Radius(float32(t.ControlRadius)),
		s.Background(t.RecessedWell),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Gap(float32(t.Spacing8)),
	).Children(func() {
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

			ui.Box().Modal().Role(ui.RoleDialog).Label("新建课题文件夹").Style(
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
				ui.ButtonBase().Label("关闭新建文件夹背景").OnClick(func() {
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
						ui.Text("新建课题文件夹").Style(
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
						Placeholder: "例如：骨再生水凝胶、2026 综述草稿",
						Label:       "课题文件夹名称",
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
