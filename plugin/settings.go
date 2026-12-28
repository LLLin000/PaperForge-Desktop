package plugin

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/craft"
	"github.com/LLLin000/AsterUI/geo"
	"github.com/LLLin000/AsterUI/icons/lucide"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// RenderSettings renders the AsterLab-native PaperForge plugin settings view,
// matching `AsterNous/ui.RenderSettings` signature 1:1.
//
// When `!st.Installed`, renders a crisp Install & Enable card (zero background
// workers). When installed, renders a calm 3-section form with progressive
// disclosure for advanced items and strict zero fake-green status reporting.
func RenderSettings(st *Store, isMobile bool, onSave func(PluginConfig)) {
	tok := PeekTokens()
	pad := float32(tok.Spacing24)
	if isMobile {
		pad = float32(tok.Spacing12)
	}

	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Overflow(s.Clip),
		DynamicStyle(func(t Tokens) s.Attr {
			return s.Background(t.Canvas)
		}),
	).Children(func() {
		ui.ScrollView().Style(
			s.Width(s.Fill),
			s.Grow(1),
			s.MinHeight(0),
		).Children(func() {
			ui.Column().Style(
				s.Width(s.Fill),
				s.MaxWidth(tok.Space(190)),
				s.Padding(pad),
				s.Gap(float32(tok.Spacing20)),
			).Children(func() {
				ui.Dynamic(func() {
					t := TrackedTokens()
					if !st.Installed.Get() {
						renderSettingsInstallCard(st, t, onSave)
						return
					}
					renderSettingsInstalledForm(st, t, isMobile, onSave)
				})
			})
		})

		ui.Show(st.Installed, func() {
			components.HairlineDivider()
			ui.Row().Style(
				s.Width(s.Fill),
				s.Wrap(true),
				s.Padding(float32(tok.Spacing12), pad),
				s.Align(s.Center),
				s.Justify(s.SpaceBetween),
				s.Gap(float32(tok.Spacing8)),
				s.NoShrink(true),
				DynamicStyle(func(t Tokens) s.Attr {
					return s.Background(t.Surface)
				}),
			).Children(func() {
				ui.Text("配置保存于 ~/.paperforge/config/plugin.json（0600 权限）").Style(
					s.Grow(1),
					s.MinWidth(0),
					DynamicStyle(func(t Tokens) s.Attr {
						return s.Of(
							s.FontSize(float32(t.TextMeta)),
							s.TextColor(t.TextMuted),
						)
					}),
				)
				components.ButtonWith("保存设置", components.ButtonOptions{
					Variant:     components.ButtonPrimary,
					LeadingIcon: lucide.Save(),
				}).OnClick(func() {
					st.SaveSettings(onSave)
				})
			})
		})
	})
}

func renderSettingsInstallCard(st *Store, t Tokens, onSave func(PluginConfig)) {
	craft.ElevationCard(t.Tokens).Style(
		s.Width(s.Fill),
		s.Padding(float32(t.Spacing24)),
		s.Gap(float32(t.Spacing16)),
	).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill),
			s.Wrap(true),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(float32(t.Spacing16)),
		).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(float32(t.Spacing12)), s.Grow(1), s.MinWidth(0)).Children(func() {
				craft.IconBox(t.Tokens, lucide.BookOpen(), t.Accent)
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(float32(t.Spacing4))).Children(func() {
					ui.Text("PaperForge 文献工作台").Style(
						s.FontSize(float32(t.TextSection)),
						s.FontWeight(s.Semibold),
						s.TextColor(t.Text),
					)
					ui.Text("本地文献库、Zotero 只读同步、Darkline 独立 PDF 阅读批注与全局 ⌘O 检索。独立存储于 ~/.paperforge，不写入当前工作区。").Style(
						s.FontSize(float32(t.TextData)),
						s.TextColor(t.TextMuted),
					)
				})
			})
			components.ButtonWith("安装并启用", components.ButtonOptions{
				Variant:     components.ButtonPrimary,
				LeadingIcon: lucide.Download(),
			}).OnClick(func() {
				st.InstallAndEnable(onSave)
			})
		})
	})
}

func renderSettingsInstalledForm(st *Store, t Tokens, isMobile bool, onSave func(PluginConfig)) {
	// Section 1: 文档深度解析（OCR）
	components.SettingsGroup("文档深度解析（OCR）", func() {
		// Backend + honest readiness indicator (zero fake-green).
		components.SettingsRow("解析服务", func() {
			ui.Row().Style(s.Wrap(true), s.Align(s.Center), s.Gap(float32(t.Spacing8))).Children(func() {
				ui.Dynamic(func() {
					tt := TrackedTokens()
					curCfg := PluginConfig{
						OCRBackend:  st.SettingsOCRBackend.Get(),
						PaddleURL:   st.SettingsPaddleURL.Get(),
						PaddleToken: st.SettingsPaddleToken.Get(),
						MineruToken: st.SettingsMineruToken.Get(),
					}
					ready := curCfg.OCRConfigured(st.Host.ResolveModelRole)
					glyphState := geo.StatusPlanned
					statusLbl := "待配置"
					if ready {
						glyphState = geo.StatusDone
						statusLbl = "已配置"
					}
					ui.Row().Style(s.Align(s.Center), s.Gap(float32(tt.Spacing4))).Children(func() {
						geo.StatusGlyph(tt.Tokens, glyphState, geo.WithStatusSize(float32(tt.Spacing8)))
						ui.Text(statusLbl).Style(
							s.FontSize(float32(tt.TextMeta)),
							s.TextColor(tt.TextMuted),
						)
					})
				})

				components.Select(st.SettingsOCRBackend, []components.SelectOption[string]{
					{Value: "paddleocr", Label: "PaddleOCR 云端"},
					{Value: "mineru", Label: "MinerU 云端"},
					{Value: "vlm_role", Label: "视觉模型 (Role: ocr)"},
				}, "OCR 解析服务")
			})
		}, components.SettingsRowOptions{
			Subtitle: "未配置云端 OCR 时仍可阅读原版 PDF，仅双语重排与图表提取受限",
			Icon:     lucide.Sparkles(),
		})

		// Conditional credential inputs for the selected OCR backend.
		ui.Dynamic(func() {
			tt := TrackedTokens()
			backend := st.SettingsOCRBackend.Get()
			inputW := tt.Space(68)
			if isMobile {
				inputW = tt.Space(44)
			}
			switch backend {
			case "mineru":
				components.SettingsRow("MinerU Token", func() {
					tb := components.TextBox(st.SettingsMineruToken, components.TextBoxOptions{
						Placeholder: "输入 MinerU API Token",
						Label:       "MinerU Token",
						Password:    true,
					})
					tb.Style(s.Width(inputW))
				}, components.SettingsRowOptions{
					Subtitle: "仅以 0600 权限保存在 ~/.paperforge/config/plugin.json",
					Icon:     lucide.Key(),
				})
			case "vlm_role":
				roleLabel := "未绑定"
				if st.Host.ResolveModelRole != nil {
					if r := strings.TrimSpace(st.Host.ResolveModelRole("ocr")); r != "" {
						roleLabel = r
					}
				}
				components.SettingsRow("视觉解析角色 (ocr)", func() {
					ui.Row().Style(s.Wrap(true), s.Align(s.Center), s.Gap(float32(tt.Spacing8))).Children(func() {
						ui.Text(roleLabel).Style(
							s.FontSize(float32(tt.TextMeta)),
							s.TextColor(tt.TextMuted),
						)
						components.ButtonWith("模型与角色", components.ButtonOptions{
							Variant:     components.ButtonOutline,
							LeadingIcon: lucide.SlidersHorizontal(),
						}).OnClick(func() {
							if st.Host.OpenModelRolesSettings != nil {
								st.Host.OpenModelRolesSettings()
							} else {
								st.Notify("请在 AsterLab「模型与角色」中绑定 ocr 角色")
							}
						})
					})
				}, components.SettingsRowOptions{
					Subtitle: "复用 AsterLab OMP 模型角色池，无需重复填写密钥",
					Icon:     lucide.Eye(),
				})
			default: // paddleocr
				components.SettingsRow("PaddleOCR API 地址", func() {
					tb := components.TextBox(st.SettingsPaddleURL, components.TextBoxOptions{
						Placeholder: "https://.../layout-parsing",
						Label:       "PaddleOCR URL",
					})
					tb.Style(s.Width(inputW))
				}, components.SettingsRowOptions{
					Icon: lucide.Link(),
				})
				components.SettingsRow("PaddleOCR Token", func() {
					tb := components.TextBox(st.SettingsPaddleToken, components.TextBoxOptions{
						Placeholder: "输入访问令牌",
						Label:       "PaddleOCR Token",
						Password:    true,
					})
					tb.Style(s.Width(inputW))
				}, components.SettingsRowOptions{
					Subtitle: "仅以 0600 权限保存在本地配置，从不写入日志",
					Icon:     lucide.Key(),
				})
			}
		})

		// Trigger policy.
		components.SettingsSelect("解析触发策略", st.SettingsOCRTrigger, []components.SelectOption[string]{
			{Value: "demand", Label: "按需手动"},
			{Value: "starred", Label: "加星标自动"},
		}, components.SettingsRowOptions{
			Subtitle: "控制新入库 PDF 何时提交云端深度解析",
			Icon:     lucide.RefreshCw(),
		})
	})

	// Section 2: 文献库与阅读批注
	components.SettingsGroup("文献库与阅读批注", func() {
		inputW := t.Space(56)
		if isMobile {
			inputW = t.Space(44)
		}

		renderZoteroControls := func() {
			if isMobile {
				ui.Column().Style(s.Width(s.Fill), s.Gap(float32(t.Spacing8))).Children(func() {
					tb := components.TextBox(st.SettingsZoteroDir, components.TextBoxOptions{
						Placeholder: "~/Zotero",
						Label:       "Zotero 目录",
					})
					tb.Style(s.Width(s.Fill))
					ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), s.Gap(float32(t.Spacing8))).Children(func() {
						renderZoteroActionButtons(st)
					})
				})
				return
			}
			ui.Row().Style(s.Wrap(true), s.Align(s.Center), s.Gap(float32(t.Spacing8))).Children(func() {
				tb := components.TextBox(st.SettingsZoteroDir, components.TextBoxOptions{
					Placeholder: "~/Zotero",
					Label:       "Zotero 目录",
				})
				tb.Style(s.Width(inputW))
				renderZoteroActionButtons(st)
			})
		}
		if isMobile {
			renderStackedSettingsRow(
				"Zotero 数据目录",
				"只读镜像同步，绝不写入 Zotero 原数据库",
				lucide.Library(),
				renderZoteroControls,
			)
		} else {
			components.SettingsRow("Zotero 数据目录", renderZoteroControls, components.SettingsRowOptions{
				Subtitle: "只读镜像同步，绝不写入 Zotero 原数据库",
				Icon:     lucide.Library(),
			})
		}

		components.SettingsSelect("PDF 存储策略", st.SettingsZoteroPDFMode, []components.SelectOption[string]{
			{Value: "link", Label: "仅链接原文件"},
			{Value: "copy", Label: "复制归档"},
		}, components.SettingsRowOptions{
			Subtitle: "默认零重复占用磁盘空间",
			Icon:     lucide.HardDrive(),
		})

		components.SettingsSelect("弹窗阅读器默认纸色", st.SettingsPaperTheme, []components.SelectOption[string]{
			{Value: "dark", Label: "暗纸护眼"},
			{Value: "sepia", Label: "羊皮纸"},
			{Value: "light", Label: "亮白纸"},
		}, components.SettingsRowOptions{
			Icon: lucide.BookOpen(),
		})

		components.SettingsSelect("批注落盘方式", st.SettingsAnnotWriteback, []components.SelectOption[string]{
			{Value: "db_md", Label: "本地库 + .md"},
			{Value: "db_md_pdf", Label: "同步写回 PDF"},
		}, components.SettingsRowOptions{
			Subtitle: "批注始终自动生成纯 Markdown 笔记 ~/.paperforge/notes/<citekey>.md",
			Icon:     lucide.StickyNote(),
		})

		// Honest libpdfium page-render readiness probe (`pdf.doctor`, zero fake-green).
		renderPDFDoctorControls := func() {
			ui.Row().Style(s.Wrap(true), s.Align(s.Center), s.Gap(float32(t.Spacing8))).Children(func() {
				ui.Dynamic(func() {
					tt := TrackedTokens()
					checked := st.PDFDoctorChecked.Get()
					rep := st.PDFDoctorReport.Get()
					glyph := geo.StatusPlanned
					lbl := "点击检测"
					if checked {
						if rep.Available {
							glyph = geo.StatusDone
							lbl = "已就绪 (libpdfium)"
						} else {
							glyph = geo.StatusPlanned
							lbl = "回退结构化/双语模式"
						}
					}
					ui.Row().Style(s.Align(s.Center), s.Gap(float32(tt.Spacing4))).Children(func() {
						geo.StatusGlyph(tt.Tokens, glyph, geo.WithStatusSize(float32(tt.Spacing8)))
						ui.Text(lbl).Style(
							s.FontSize(float32(tt.TextMeta)),
							s.TextColor(tt.TextMuted),
						)
					})
				})
				components.Button("检测", components.ButtonOutline).OnClick(func() {
					rep := st.RefreshPDFDoctor()
					if rep.Available {
						st.Notify("原版 PDF 渲染就绪：" + rep.LibraryPath)
					} else {
						st.Notify("未检测到 libpdfium，已回退结构化/双语阅读模式（可将动态库置于 ~/.paperforge/lib/ 或设置 PAPERFORGE_PDFIUM_LIB）")
					}
				})
			})
		}
		if isMobile {
			renderStackedSettingsRow(
				"原版 PDF 页面渲染",
				"缺失 libpdfium 时自动回退结构化/双语模式；可将动态库置于 ~/.paperforge/lib/ 或设置 PAPERFORGE_PDFIUM_LIB",
				lucide.FileText(),
				renderPDFDoctorControls,
			)
		} else {
			components.SettingsRow("原版 PDF 页面渲染", renderPDFDoctorControls, components.SettingsRowOptions{
				Subtitle: "缺失 libpdfium 时自动回退结构化/双语模式；可将动态库置于 ~/.paperforge/lib/ 或设置 PAPERFORGE_PDFIUM_LIB",
				Icon:     lucide.FileText(),
			})
		}

		// Read-only OMP `translate` role row with jump button.
		translateRole := "未绑定"
		if st.Host.ResolveModelRole != nil {
			if r := strings.TrimSpace(st.Host.ResolveModelRole("translate")); r != "" {
				translateRole = r
			}
		}
		renderTranslateControls := func() {
			ui.Row().Style(s.Wrap(true), s.Align(s.Center), s.Gap(float32(t.Spacing8))).Children(func() {
				ui.Text(translateRole).Style(
					s.FontSize(float32(t.TextMeta)),
					s.TextColor(t.TextMuted),
				)
				components.ButtonWith("模型与角色", components.ButtonOptions{
					Variant:     components.ButtonOutline,
					LeadingIcon: lucide.SlidersHorizontal(),
				}).OnClick(func() {
					if st.Host.OpenModelRolesSettings != nil {
						st.Host.OpenModelRolesSettings()
					} else {
						st.Notify("请在 AsterLab「模型与角色」中配置 translate 角色")
					}
				})
			})
		}
		if isMobile {
			renderStackedSettingsRow(
				"划词翻译模型角色 (translate)",
				"弹窗阅读器划词翻译直接路由至 AsterLab OMP 模型池",
				lucide.Languages(),
				renderTranslateControls,
			)
		} else {
			components.SettingsRow("划词翻译模型角色 (translate)", renderTranslateControls, components.SettingsRowOptions{
				Subtitle: "弹窗阅读器划词翻译直接路由至 AsterLab OMP 模型池",
				Icon:     lucide.Languages(),
			})
		}
	})

	// Section 3: 学术站点 API
	components.SettingsGroup("学术站点 API", func() {
		inputW := t.Space(64)
		if isMobile {
			inputW = t.Space(44)
		}
		components.SettingsRow("EasyScholar Secret Key", func() {
			tb := components.TextBox(st.SettingsEasyScholarKey, components.TextBoxOptions{
				Placeholder: "用于查询期刊影响因子与中科院分区",
				Label:       "EasyScholar Key",
				Password:    true,
			})
			tb.Style(s.Width(inputW))
		}, components.SettingsRowOptions{
			Subtitle: "启用 90 天命中 / 7 天未命中本地缓存与限流保护",
			Icon:     lucide.Key(),
		})

		components.SettingsRow("Unpaywall 联系邮箱", func() {
			tb := components.TextBox(st.SettingsUnpaywallEmail, components.TextBoxOptions{
				Placeholder: "name@university.edu",
				Label:       "Unpaywall Email",
			})
			tb.Style(s.Width(inputW))
		}, components.SettingsRowOptions{
			Subtitle: "用于合规查询开放获取 PDF 链接",
			Icon:     lucide.Globe(),
		})
	})

	// Section 4: 高级 (collapsed by default)
	ui.Column().Style(s.Width(s.Fill), s.Gap(float32(t.Spacing8))).Children(func() {
		ui.Dynamic(func() {
			tt := TrackedTokens()
			open := st.SettingsAdvancedOpen.Get()
			chev := lucide.ChevronRight()
			if open {
				chev = lucide.ChevronDown()
			}
			ui.ButtonBase().Label("高级").OnClick(func() {
				st.SettingsAdvancedOpen.Set(!st.SettingsAdvancedOpen.Peek())
			}).Style(
				s.Width(s.Fill),
				s.Padding(float32(tt.Spacing8), float32(tt.Spacing4)),
				s.Radius(float32(tt.ControlRadius)),
				s.Direction(s.Horizontal),
				s.Align(s.Center),
				s.Justify(s.SpaceBetween),
				s.Hover(s.Background(tt.GhostHover)),
			).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(float32(tt.Spacing4))).Children(func() {
					ui.Icon(chev).Style(
						s.Width(float32(tt.IconSm)),
						s.Height(float32(tt.IconSm)),
						s.TextColor(tt.TextMuted),
					)
					ui.Text("高级").Style(
						s.FontSize(float32(tt.TextMeta)),
						s.FontWeight(s.Semibold),
						s.TextColor(tt.TextMuted),
					)
				})
				ui.Text("LaTeX refs.bib · 查重合并 · 缓存与停用").Style(
					s.FontSize(float32(tt.TextMeta)),
					s.TextColor(tt.TextMuted),
				)
			})

			if open {
				inputW := tt.Space(64)
				if isMobile {
					inputW = tt.Space(44)
				}
				components.SettingsGroup("", func() {
					components.SettingsRow("LaTeX refs.bib 路径", func() {
						tb := components.TextBox(st.SettingsBibExportPath, components.TextBoxOptions{
							Placeholder: "/path/to/manuscript/refs.bib",
							Label:       "refs.bib 路径",
						})
						tb.Style(s.Width(inputW))
					}, components.SettingsRowOptions{
						Subtitle: "保存设置后自动注册并随文献变动同步导出 BibTeX",
						Icon:     lucide.FileCode(),
					})

					// Duplicate scan & lossless merge (`library.find_duplicates` / `ignore_duplicate` / `merge`).
					components.SettingsRow("重复文献整理", func() {
						components.ButtonWith("扫描重复", components.ButtonOptions{
							Variant:     components.ButtonOutline,
							LeadingIcon: lucide.Layers(),
						}).OnClick(func() {
							st.ScanDuplicates()
						})
					}, components.SettingsRowOptions{
						Subtitle: "按 SHA-256、DOI 与标题查重，支持忽略或无损合并保留全部附件与引文别名",
						Icon:     lucide.Layers(),
					})

					ui.Dynamic(func() {
						dt := TrackedTokens()
						if !st.DuplicatesChecked.Get() {
							return
						}
						dups := st.Duplicates.Get()
						if len(dups) == 0 {
							ui.Box().Style(
								s.Width(s.Fill),
								s.Padding(float32(dt.Spacing8), float32(dt.Spacing12)),
							).Children(func() {
								ui.Text("当前文献库未发现重复条目。").Style(
									s.FontSize(float32(dt.TextMeta)),
									s.TextColor(dt.TextMuted),
								)
							})
							return
						}
						ui.Column().Style(
							s.Width(s.Fill),
							s.Padding(float32(dt.Spacing8), float32(dt.Spacing12)),
							s.Gap(float32(dt.Spacing8)),
						).Children(func() {
							for _, item := range dups {
								cand := item
								pA := st.FindPaperTracked(cand.PrimaryID)
								pB := st.FindPaperTracked(cand.SecondaryID)
								titleA := cand.PrimaryID
								if pA != nil {
									titleA = "@" + pA.EffectiveCiteKey() + " · " + pA.Title
								}
								titleB := cand.SecondaryID
								if pB != nil {
									titleB = "@" + pB.EffectiveCiteKey() + " · " + pB.Title
								}
								ui.Column().Style(
									s.Width(s.Fill),
									s.Padding(float32(dt.Spacing8), float32(dt.Spacing12)),
									s.Radius(float32(dt.ControlRadius)),
									s.Background(dt.RecessedWell),
									s.BorderWidth(1),
									s.BorderColor(dt.Line1),
									s.Gap(float32(dt.Spacing4)),
								).Children(func() {
									ui.Text(titleA).Style(
										s.FontSize(float32(dt.TextData)),
										s.FontWeight(s.Semibold),
										s.TextColor(dt.Text),
										s.SingleLine(true),
										s.Ellipsis("…"),
									)
									ui.Text("疑似重复："+titleB).Style(
										s.FontSize(float32(dt.TextMeta)),
										s.TextColor(dt.TextMuted),
										s.SingleLine(true),
										s.Ellipsis("…"),
									)
									ui.Row().Style(
										s.Width(s.Fill),
										s.Wrap(true),
										s.Align(s.Center),
										s.Justify(s.SpaceBetween),
										s.Gap(float32(dt.Spacing8)),
									).Children(func() {
										ui.Text(cand.Reason).Style(
											s.FontSize(float32(dt.TextMeta)),
											s.TextColor(dt.TextMuted),
										)
										ui.Row().Style(s.Align(s.Center), s.Gap(float32(dt.Spacing8))).Children(func() {
											components.Button("忽略", components.ButtonGhost).OnClick(func() {
												st.IgnoreDuplicate(cand.PrimaryID, cand.SecondaryID, cand.Reason)
											})
											components.Button("无损合并", components.ButtonPrimary).OnClick(func() {
												st.MergeDuplicate(cand.PrimaryID, cand.SecondaryID)
											})
										})
									})
								})
							}
						})
					})

					components.SettingsAction("清理本地缓存", "清理缓存", func() {
						st.ReaderRenderedPNG.Set(nil)
						st.Notify("已清理 PDF 页面渲染缓存")
					}, components.SettingsRowOptions{
						Subtitle: "仅释放可重新生成的页面图像缓存，不影响文献与 .md 笔记",
						Icon:     lucide.RotateCcw(),
					})

					components.SettingsRow("停用 PaperForge 插件", func() {
						components.Button("停用插件", components.ButtonDanger).OnClick(func() {
							st.DisablePlugin(onSave)
						})
					}, components.SettingsRowOptions{
						Subtitle: "立即停止后台核心进程并隐藏侧边栏，本地 ~/.paperforge 数据完整保留",
						Icon:     lucide.Trash(),
					})
				})
			}
		})
	})
}

func renderStackedSettingsRow(title, subtitle string, icon *ui.SVG, control func()) {
	t := PeekTokens()
	ui.Column().Style(
		s.Width(s.Fill),
		s.Padding(float32(t.Spacing12), float32(t.Spacing16)),
		s.Gap(float32(t.Spacing8)),
	).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Gap(float32(t.Spacing12)),
		).Children(func() {
			if icon != nil {
				components.IconBox(icon, s.Palette.TextMuted)
			}
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(float32(t.Spacing4))).Children(func() {
				ui.Text(title).Style(DynamicStyle(func(tok Tokens) s.Attr {
					return s.Of(
						s.FontSize(float32(tok.TextBody)),
						s.FontWeight(s.Medium),
						s.TextColor(tok.Text),
					)
				}))
				if subtitle != "" {
					ui.Text(subtitle).Style(DynamicStyle(func(tok Tokens) s.Attr {
						return s.Of(
							s.FontSize(float32(tok.TextMeta)),
							s.TextColor(tok.TextMuted),
						)
					}))
				}
			})
		})
		if control != nil {
			ui.Box().Style(s.Width(s.Fill)).Children(control)
		}
	})
}

func renderZoteroActionButtons(st *Store) {
	components.Button("自动检测", components.ButtonOutline).OnClick(func() {
		st.AutoDetectZoteroDir()
	})
	components.Button("选择目录", components.ButtonOutline).OnClick(func() {
		if testing.Testing() {
			return
		}
		go func() {
			paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
				Title:     "选择 Zotero 数据目录",
				Directory: true,
			})
			if err == nil && len(paths) > 0 {
				picked := paths[0]
				dispatchUI(func() {
					st.SettingsZoteroDir.Set(picked)
				})
			}
		}()
	})
	components.ButtonWith("同步", components.ButtonOptions{
		Variant:     components.ButtonSecondary,
		LeadingIcon: lucide.RefreshCw(),
	}).OnClick(func() {
		dir := strings.TrimSpace(st.SettingsZoteroDir.Peek())
		if dir == "" {
			st.Notify("请先填写或选择 Zotero 数据目录")
			return
		}
		if st.Runtime != nil && !st.demoMode {
			if cl := st.Runtime.Client(); cl != nil && cl.Available() {
				mode := st.SettingsZoteroPDFMode.Peek()
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
					defer cancel()
					_, _ = cl.ZoteroSync(ctx, dir, mode, nil)
					_ = st.RefreshFromCore(ctx)
				}()
			}
		}
		st.Notify("已触发 Zotero 只读快照同步")
	})
}
