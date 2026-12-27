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

	"github.com/LLLin000/PaperForge-Desktop/internal/engine"
	"github.com/LLLin000/PaperForge-Desktop/internal/theme"
)

func (st *State) renderReaderWorkspace(tok theme.Tokens) {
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
		// Row 1: Back to 文献库 + dynamic open-paper tabs bar.
		st.renderReaderTabStrip(tok)
		components.HairlineDivider()

		// Row 2: Centered 3-mode reading capsule + Cite + 6D Memory toggle.
		st.renderReaderToolbar(tok)
		components.HairlineDivider()

		// Main Z1 pure-paper reading surface.
		ui.ScrollView().Style(
			s.Width(s.Fill),
			s.Grow(1),
			s.MinHeight(0),
		).Children(func() {
			ui.Dynamic(func() {
				t := theme.TrackedTokens()
				card := st.ActiveCard.Get()
				paper := st.SelectedPaper.Get()
				if card == nil && paper != nil {
					card = paper.ToPaperCard()
				}
				if card == nil {
					st.renderReaderEmpty(t)
					return
				}
				bundle := st.ActiveBundle.Get()
				switch st.ReadingMode.Get() {
				case ModeDualPDF:
					st.renderReaderBilingual(t, card, bundle)
				case ModeGallery:
					st.renderReaderGallery(t, card, bundle)
				default:
					st.renderReaderStructured(t, card, bundle)
				}
			})
		})
	})
}

func (st *State) renderReaderTabStrip(tok theme.Tokens) {
	ui.Row().Style(
		s.Width(s.Fill),
		s.Padding(float32(tok.Spacing4), float32(tok.Spacing12)),
		s.Align(s.Center),
		s.Gap(float32(tok.Spacing8)),
		s.NoShrink(true),
		theme.DynamicStyle(func(t theme.Tokens) s.Attr {
			return s.Background(t.Surface)
		}),
	).Children(func() {
		components.ButtonWith("文献库", components.ButtonOptions{
			Variant:     components.ButtonGhost,
			LeadingIcon: lucide.ArrowLeft(),
		}).OnClick(func() {
			st.ActiveTab.Set(TabLibrary)
		})

		ui.Box().Style(
			s.Width(1),
			s.Height(float32(tok.Spacing16)),
			s.NoShrink(true),
			theme.DynamicStyle(func(t theme.Tokens) s.Attr {
				return s.Background(t.Line1)
			}),
		)

		ui.Row().Style(
			s.Grow(1),
			s.MinWidth(0),
			s.Align(s.Center),
			s.Gap(float32(tok.Spacing4)),
			s.Overflow(s.Clip),
		).Children(func() {
			ui.Dynamic(func() {
				t := theme.TrackedTokens()
				tabs := st.OpenTabs.Get()
				curID := ""
				if sel := st.SelectedPaper.Get(); sel != nil {
					curID = sel.ID
				}
				if len(tabs) == 0 {
					ui.Text("暂未打开文献标签").Style(
						s.FontSize(float32(t.TextMeta)),
						s.TextColor(t.TextMuted),
					)
					return
				}
				for _, tb := range tabs {
					tab := tb
					active := curID == tab.ID
					bg := s.Transparent
					bd := s.Transparent
					fg := t.TextMuted
					if active {
						bg = t.Canvas
						bd = t.BorderSubtle
						fg = t.Text
					}
					label := truncateRunes(firstNonEmpty(tab.Title, effectivePaperKey(tab)), 26)
					ui.Row().Style(
						s.Padding(float32(t.Spacing4), float32(t.Spacing8)),
						s.Radius(float32(t.ControlRadius)),
						s.Background(bg),
						s.BorderWidth(1),
						s.BorderColor(bd),
						s.Align(s.Center),
						s.Gap(float32(t.Spacing4)),
						s.MaxWidth(float32(t.Spacing48)*5),
						s.NoShrink(true),
					).Children(func() {
						ui.ButtonBase().Label(tab.Title).OnClick(func() {
							st.OpenPaperForReading(tab, tab.ToPaperCard(), nil)
							if st.Actions.OnOpenReader != nil {
								st.Actions.OnOpenReader(tab.ID)
							}
						}).Style(s.MinWidth(0), s.Grow(1)).Children(func() {
							ui.Text(label).Style(
								s.FontSize(float32(t.TextMeta)),
								s.FontWeight(s.Medium),
								s.TextColor(fg),
								s.SingleLine(true),
								s.Ellipsis("…"),
							)
						})
						ui.ButtonBase().Label("关闭标签 "+tab.Title).OnClick(func() {
							st.CloseReaderTab(tab.ID)
						}).Style(
							s.Width(float32(t.Spacing16)),
							s.Height(float32(t.Spacing16)),
							s.Radius(float32(t.ControlRadius)),
							s.Align(s.Center),
							s.Justify(s.Center),
							s.Hover(s.Background(t.GhostHover)),
							s.NoShrink(true),
						).Children(func() {
							ui.Icon(lucide.X()).Style(
								s.Width(float32(t.Spacing12)),
								s.Height(float32(t.Spacing12)),
								s.TextColor(t.TextMuted),
							)
						})
					})
				}
			})
		})
	})
}

func (st *State) renderReaderToolbar(tok theme.Tokens) {
	ui.Row().Style(
		s.Width(s.Fill),
		s.Padding(float32(tok.Spacing8), float32(tok.Spacing16)),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Gap(float32(tok.Spacing12)),
		s.NoShrink(true),
	).Children(func() {
		// Left: quiet active CiteKey + year indicator.
		ui.Dynamic(func() {
			t := theme.TrackedTokens()
			card := st.ActiveCard.Get()
			if card == nil {
				ui.Text("沉浸精读").Style(
					s.FontSize(float32(t.TextData)),
					s.FontWeight(s.Semibold),
					s.TextColor(t.TextMuted),
				)
				return
			}
			ui.Row().Style(s.Align(s.Center), s.Gap(float32(t.Spacing8)), s.MinWidth(0)).Children(func() {
				if card.CiteKey != "" {
					st.renderCiteKeyChip(t, card.CiteKey, false)
				}
				if card.Year > 0 {
					ui.Text(strconv.Itoa(card.Year)).Style(
						s.FontSize(float32(t.TextMeta)),
						s.FontFeatures("tnum"),
						s.TextColor(t.TextMuted),
					)
				}
			})
		})

		// Center: 3-mode reading switch capsule.
		ui.Dynamic(func() {
			t := theme.TrackedTokens()
			geo.SegmentIconBar(t.Tokens, st.ReadingMode, []geo.SegmentIconOption[ReadingMode]{
				{Value: ModeStructured, Icon: lucide.FileText(), Label: "结构化精读", Short: "结构化精读"},
				{Value: ModeDualPDF, Icon: lucide.Layers(), Label: "原·译双栏", Short: "原·译双栏"},
				{Value: ModeGallery, Icon: lucide.Image(), Label: "图表画廊", Short: "图表画廊"},
			}, geo.WithSegmentLabel("精读模式切换"), geo.WithSegmentMode(geo.ModeAlwaysLabel))
		})

		// Right: Cite button + 6D Memory drawer toggle.
		ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing8)), s.NoShrink(true)).Children(func() {
			ui.Dynamic(func() {
				t := theme.TrackedTokens()
				card := st.ActiveCard.Get()
				citeKey := ""
				if card != nil {
					citeKey = firstNonEmpty(card.CiteKey, card.ZoteroKey)
				}
				craft.CopyMorphButton(t.Tokens, "reader-cite-copy", st.copyReaderCiteDone, "引用", "已复制", func() {
					if citeKey == "" {
						return
					}
					if st.Actions.OnInsertCite != nil {
						st.Actions.OnInsertCite(citeKey)
					} else if st.Actions.OnCopyText != nil {
						st.Actions.OnCopyText("[@"+citeKey+"]", "引文标记")
					}
				})
			})

			ui.Dynamic(func() {
				open := st.MemoryOpen.Get()
				variant := components.ButtonOutline
				if open {
					variant = components.ButtonSecondary
				}
				components.ButtonWith("6维记忆", components.ButtonOptions{
					Variant:     variant,
					LeadingIcon: lucide.BookOpen(),
				}).OnClick(func() {
					st.MemoryOpen.Set(!st.MemoryOpen.Peek())
				})
			})
		})
	})
}

func (st *State) renderReaderEmpty(t theme.Tokens) {
	ui.Column().Style(
		s.Width(s.Fill),
		s.Padding(float32(t.Spacing32), float32(t.Spacing24)),
		s.Align(s.Center),
	).Children(func() {
		craft.EmptyBanner(t.Tokens, craft.EmptyBannerOptions{
			Icon:        lucide.BookOpen(),
			Title:       "尚未打开精读文献",
			Subtitle:    "在文献库点击任意论文并进入沉浸精读，即可获得 Z1 纯纸面排版、原译双栏与原生图表画廊",
			ActionLabel: "返回文献库",
			OnAction: func() {
				st.ActiveTab.Set(TabLibrary)
			},
		})
	})
}

func (st *State) renderPaperMasthead(t theme.Tokens, card *engine.PaperCard) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(float32(t.Spacing8))).Children(func() {
		ui.Text(card.Title).Style(
			s.FontSize(float32(t.TextPage)),
			s.FontWeight(s.Bold),
			s.TextColor(t.Text),
		)
		meta := make([]string, 0, 5)
		if len(card.Authors) > 0 {
			meta = append(meta, strings.Join(card.Authors, ", "))
		}
		if card.Venue != "" {
			meta = append(meta, card.Venue)
		}
		if card.Year > 0 {
			meta = append(meta, strconv.Itoa(card.Year))
		}
		if card.ImpactFactor > 0 {
			ifTxt := fmt.Sprintf("IF %.1f", card.ImpactFactor)
			if card.JournalPartition != "" {
				ifTxt += " · " + card.JournalPartition
			}
			meta = append(meta, ifTxt)
		}
		if card.DOI != "" {
			meta = append(meta, "DOI "+card.DOI)
		}
		if len(meta) > 0 {
			ui.Text(strings.Join(meta, " · ")).Style(
				s.FontSize(float32(t.TextData)),
				s.FontFeatures("tnum"),
				s.TextColor(t.TextMuted),
			)
		}
	})
}

func (st *State) renderReaderStructured(t theme.Tokens, card *engine.PaperCard, bundle *DocumentBundle) {
	paper := st.SelectedPaper.Get()
	ui.Row().Style(
		s.Width(s.Fill),
		s.Justify(s.Center),
		s.Padding(float32(t.Spacing24), float32(t.Spacing32)),
	).Children(func() {
		ui.Column().Style(
			s.Width(s.Fill),
			s.MaxWidth(float32(t.Spacing48)*16),
			s.Gap(float32(t.Spacing16)),
		).Children(func() {
			st.renderPaperMasthead(t, card)
			components.HairlineDivider()

			if bundle != nil && len(bundle.Sections) > 0 {
				for _, sec := range bundle.Sections {
					ui.Column().Style(s.Width(s.Fill), s.Gap(float32(t.Spacing8))).Children(func() {
						if strings.TrimSpace(sec.Heading) != "" {
							ui.Row().Style(
								s.Width(s.Fill),
								s.Align(s.Center),
								s.Justify(s.SpaceBetween),
								s.Gap(float32(t.Spacing8)),
							).Children(func() {
								ui.Text(sec.Heading).Style(
									s.FontSize(float32(t.TextSection)),
									s.FontWeight(s.Semibold),
									s.TextColor(t.Text),
									s.Grow(1),
									s.MinWidth(0),
								)
								if sec.Page > 0 {
									ui.Text(fmt.Sprintf("p.%d", sec.Page)).Style(
										s.FontSize(float32(t.TextMeta)),
										s.FontFeatures("tnum"),
										s.TextColor(t.TextMuted),
										s.NoShrink(true),
									)
								}
							})
						}
						for _, para := range sec.Paragraphs {
							if strings.TrimSpace(para) == "" {
								continue
							}
							ui.Text(para).Style(
								s.FontSize(float32(t.TextProse)),
								s.TextColor(t.Text),
							)
						}
					})
				}
				return
			}

			// Fallback when structured full text has not been parsed yet:
			// show clean Abstract / 6D Overview + honest StepRail parse trigger.
			if ov := strings.TrimSpace(card.Summary6D["overview"]); ov != "" {
				ui.Column().Style(s.Width(s.Fill), s.Gap(float32(t.Spacing8))).Children(func() {
					ui.Text("摘要与研究概览").Style(
						s.FontSize(float32(t.TextSection)),
						s.FontWeight(s.Semibold),
						s.TextColor(t.Text),
					)
					ui.Text(ov).Style(
						s.FontSize(float32(t.TextProse)),
						s.TextColor(t.Text),
					)
				})
			}

			hasPDF := paper != nil && (paper.HasPDF || strings.TrimSpace(paper.PDFPath) != "")
			pdfState := geo.StatusPlanned
			if hasPDF {
				pdfState = geo.StatusDone
			}
			paperID := firstNonEmpty(card.ZoteroKey, card.CiteKey)
			if paper != nil && paper.ID != "" {
				paperID = paper.ID
			}

			craft.ElevationCard(t.Tokens).Style(
				s.Width(s.Fill),
				s.Padding(float32(t.Spacing20)),
				s.Gap(float32(t.Spacing16)),
			).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(float32(t.Spacing4))).Children(func() {
					ui.Text("精读解析管线").Style(
						s.FontSize(float32(t.TextBody)),
						s.FontWeight(s.Semibold),
						s.TextColor(t.Text),
					)
					ui.Text("尚未完成结构化全文解析。启动精读解析后将自动提取正文结构、论文图表与 6 维研究记忆。").Style(
						s.FontSize(float32(t.TextData)),
						s.TextColor(t.TextMuted),
					)
				})

				geo.StepRail(t.Tokens, []geo.StepRailNode{
					{Index: "1", Label: "原文入库", State: pdfState},
					{Index: "2", Label: "版面解析", State: geo.StatusPlanned, Active: hasPDF},
					{Index: "3", Label: "图表拆解", State: geo.StatusPlanned},
					{Index: "4", Label: "记忆与检索", State: geo.StatusPlanned},
				}, geo.WithStepAxis(geo.AxisHorizontal), geo.WithStepRailLabel("精读解析进度"))

				ui.Row().Style(
					s.Width(s.Fill),
					s.Align(s.Center),
					s.Justify(s.End),
				).Children(func() {
					components.ButtonWith("开始精读解析", components.ButtonOptions{
						Variant:     components.ButtonPrimary,
						LeadingIcon: lucide.Sparkles(),
					}).OnClick(func() {
						if st.Actions.OnRunOCR != nil && paperID != "" {
							st.Actions.OnRunOCR(paperID)
						}
					})
				})
			})
		})
	})
}

func (st *State) renderReaderBilingual(t theme.Tokens, card *engine.PaperCard, bundle *DocumentBundle) {
	paper := st.SelectedPaper.Get()
	paperID := firstNonEmpty(card.ZoteroKey, card.CiteKey)
	if paper != nil && paper.ID != "" {
		paperID = paper.ID
	}

	ui.Column().Style(
		s.Width(s.Fill),
		s.Padding(float32(t.Spacing20), float32(t.Spacing24)),
		s.Gap(float32(t.Spacing16)),
	).Children(func() {
		st.renderPaperMasthead(t, card)
		components.HairlineDivider()

		// Column headers for synchronized bilingual view.
		ui.Row().Style(
			s.Width(s.Fill),
			s.Gap(float32(t.Spacing16)),
		).Children(func() {
			ui.Text("原文对照 (Source)").Style(
				s.Grow(1), s.Basis(0), s.MinWidth(0),
				s.FontSize(float32(t.TextMeta)),
				s.FontWeight(s.Semibold),
				s.TextColor(t.TextMuted),
			)
			ui.Text("中文译文 (Translation)").Style(
				s.Grow(1), s.Basis(0), s.MinWidth(0),
				s.FontSize(float32(t.TextMeta)),
				s.FontWeight(s.Semibold),
				s.TextColor(t.TextMuted),
			)
		})

		if bundle == nil || len(bundle.Translation) == 0 {
			// Honest zero-fake-green empty state when translation has not been generated.
			if bundle != nil && len(bundle.Sections) > 0 {
				ui.Row().Style(s.Width(s.Fill), s.Gap(float32(t.Spacing16)), s.Align(s.Start)).Children(func() {
					ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(float32(t.Spacing12))).Children(func() {
						for _, sec := range bundle.Sections {
							craft.ElevationCard(t.Tokens).Style(
								s.Width(s.Fill),
								s.Padding(float32(t.Spacing16)),
								s.Gap(float32(t.Spacing8)),
							).Children(func() {
								if sec.Heading != "" {
									ui.Text(sec.Heading).Style(
										s.FontSize(float32(t.TextBody)),
										s.FontWeight(s.Semibold),
										s.TextColor(t.Text),
									)
								}
								for _, p := range sec.Paragraphs {
									ui.Text(p).Style(
										s.FontSize(float32(t.TextData)),
										s.TextColor(t.Text),
									)
								}
							})
						}
					})
					ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0)).Children(func() {
						craft.EmptyBanner(t.Tokens, craft.EmptyBannerOptions{
							Icon:     lucide.Layers(),
							Title:    "尚未生成中文对照译文",
							Subtitle: "当前仅完成结构化原文解析；运行双语对照翻译后，右侧将按段落同步呈现译文。",
						})
					})
				})
				return
			}

			craft.EmptyBanner(t.Tokens, craft.EmptyBannerOptions{
				Icon:        lucide.Layers(),
				Title:       "暂无原·译双栏数据",
				Subtitle:    "请先执行精读解析并生成双语对照，原版与中文译文将按自然段严格对齐呈现。",
				ActionLabel: "开始精读解析",
				OnAction: func() {
					if st.Actions.OnRunOCR != nil && paperID != "" {
						st.Actions.OnRunOCR(paperID)
					}
				},
			})
			return
		}

		// Render synchronized English / Chinese aligned cards.
		for _, u := range bundle.Translation {
			unit := u
			page := unit.FirstPage()
			ctxLabel := strings.TrimSpace(unit.Context)
			ui.Row().Style(
				s.Width(s.Fill),
				s.Gap(float32(t.Spacing16)),
				s.Align(s.Stretch),
			).Children(func() {
				// Left: Source text card.
				craft.ElevationCard(t.Tokens).Style(
					s.Grow(1),
					s.Basis(0),
					s.MinWidth(0),
					s.Padding(float32(t.Spacing16)),
					s.Gap(float32(t.Spacing8)),
				).Children(func() {
					if ctxLabel != "" || page > 0 {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
							ui.Text(firstNonEmpty(ctxLabel, "原文段落")).Style(
								s.FontSize(float32(t.TextMeta)),
								s.FontWeight(s.Semibold),
								s.TextColor(t.TextMuted),
								s.SingleLine(true),
								s.Ellipsis("…"),
							)
							if page > 0 {
								ui.Text(fmt.Sprintf("p.%d", page)).Style(
									s.FontSize(float32(t.TextMeta)),
									s.FontFeatures("tnum"),
									s.TextColor(t.TextMuted),
									s.NoShrink(true),
								)
							}
						})
					}
					ui.Text(strings.TrimSpace(unit.SourceText)).Style(
						s.FontSize(float32(t.TextProse)),
						s.TextColor(t.Text),
					)
				})

				// Right: Translated Chinese card on quiet paper slab.
				ui.Column().Style(
					s.Grow(1),
					s.Basis(0),
					s.MinWidth(0),
					s.Padding(float32(t.Spacing16)),
					s.Gap(float32(t.Spacing8)),
					s.Radius(float32(t.PanelRadius)),
					s.Background(t.Surface),
					s.BorderWidth(1),
					s.BorderColor(t.BorderSubtle),
				).Children(func() {
					if ctxLabel != "" || page > 0 {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
							ui.Text("中文同步译文").Style(
								s.FontSize(float32(t.TextMeta)),
								s.FontWeight(s.Semibold),
								s.TextColor(t.TextMuted),
							)
							if page > 0 {
								ui.Text(fmt.Sprintf("p.%d", page)).Style(
									s.FontSize(float32(t.TextMeta)),
									s.FontFeatures("tnum"),
									s.TextColor(t.TextMuted),
									s.NoShrink(true),
								)
							}
						})
					}
					zh := strings.TrimSpace(unit.TargetText)
					if zh == "" {
						ui.Text("（该段译文待生成）").Style(
							s.FontSize(float32(t.TextData)),
							s.TextColor(t.TextMuted),
						)
					} else {
						ui.Text(zh).Style(
							s.FontSize(float32(t.TextProse)),
							s.TextColor(t.Text),
						)
					}
				})
			})
		}
	})
}

func (st *State) renderReaderGallery(t theme.Tokens, card *engine.PaperCard, bundle *DocumentBundle) {
	figs := card.Figures
	if len(figs) == 0 && bundle != nil {
		figs = bundle.Figures
	}

	ui.Column().Style(
		s.Width(s.Fill),
		s.Padding(float32(t.Spacing20), float32(t.Spacing24)),
		s.Gap(float32(t.Spacing16)),
	).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
		).Children(func() {
			ui.Text(fmt.Sprintf("论文图表画廊 · 共 %d 项", len(figs))).Style(
				s.FontSize(float32(t.TextSection)),
				s.FontWeight(s.Semibold),
				s.FontFeatures("tnum"),
				s.TextColor(t.Text),
			)
			ui.Text("点击任意图表打开暗房高清灯箱").Style(
				s.FontSize(float32(t.TextMeta)),
				s.TextColor(t.TextMuted),
			)
		})

		if len(figs) == 0 {
			craft.EmptyBanner(t.Tokens, craft.EmptyBannerOptions{
				Icon:     lucide.Image(),
				Title:    "当前文献尚未拆出图表",
				Subtitle: "执行精读解析后，论文内所有插图与表格将自动裁切归档，支持 1x–3x 暗房灯箱缩放查验。",
			})
			return
		}

		citeKey := firstNonEmpty(card.CiteKey, card.ZoteroKey)
		for i := 0; i < len(figs); i += 2 {
			ui.Row().Style(
				s.Width(s.Fill),
				s.Gap(float32(t.Spacing16)),
				s.Align(s.Stretch),
			).Children(func() {
				for col := 0; col < 2; col++ {
					idx := i + col
					if idx >= len(figs) {
						ui.Box().Style(s.Grow(1), s.Basis(0), s.MinWidth(0))
						continue
					}
					fig := figs[idx]
					figIdx := idx
					lbl := firstNonEmpty(fig.Label, fig.ID)
					if fig.Page > 0 {
						lbl = fmt.Sprintf("%s · 第 %d 页", lbl, fig.Page)
					}
					src := st.ImgCache.Load(firstNonEmpty(fig.ThumbPath, fig.FullPath))

					craft.ElevationCard(t.Tokens).Style(
						s.Grow(1),
						s.Basis(0),
						s.MinWidth(0),
						s.Padding(float32(t.Spacing12)),
						s.Gap(float32(t.Spacing12)),
					).Children(func() {
						imgBtn := ui.ButtonBase().Label("暗房放大查看 "+lbl).OnClick(func() {
							st.Lightbox.ShowAt(citeKey, figs, figIdx)
						}).Style(
							motion.TactilePress(),
							s.Width(s.Fill),
							s.Height(float32(t.Spacing48)*4),
							s.Radius(t.InnerPanelRadius(t.Spacing8)),
							s.Background(t.RecessedWell),
							s.BorderWidth(1),
							s.BorderColor(t.Line1),
							s.Overflow(s.Clip),
							s.Align(s.Center),
							s.Justify(s.Center),
						)
						imgBtn.Children(func() {
							if src != nil {
								ui.Image(func() ui.ImageSource { return src }).
									Fit(ui.Contain).
									Style(s.Width(s.Fill), s.Height(s.Fill))
							} else {
								ui.Column().Style(s.Align(s.Center), s.Gap(float32(t.Spacing8))).Children(func() {
									ui.Icon(lucide.Image()).Style(
										s.Width(float32(t.IconLg)),
										s.Height(float32(t.IconLg)),
										s.TextColor(t.TextMuted),
									)
									ui.Text("图表文件待载入").Style(
										s.FontSize(float32(t.TextMeta)),
										s.TextColor(t.TextMuted),
									)
								})
							}
						})

						ui.Row().Style(
							s.Width(s.Fill),
							s.Align(s.Center),
							s.Justify(s.SpaceBetween),
							s.Gap(float32(t.Spacing8)),
						).Children(func() {
							ui.Text(lbl).Style(
								s.FontSize(float32(t.TextData)),
								s.FontWeight(s.Semibold),
								s.FontFeatures("tnum"),
								s.TextColor(t.Text),
								s.SingleLine(true),
								s.Ellipsis("…"),
							)
							components.IconButton(lucide.ZoomIn(), "暗房灯箱放大", components.ButtonGhost).OnClick(func() {
								st.Lightbox.ShowAt(citeKey, figs, figIdx)
							})
						})

						if capTxt := strings.TrimSpace(fig.Caption); capTxt != "" {
							ui.Text(capTxt).Style(
								s.FontSize(float32(t.TextMeta)),
								s.TextColor(t.TextMuted),
							)
						}
					})
				}
			})
		}
	})
}

func (st *State) renderMemorySidePeek(tok theme.Tokens) {
	sideW := float32(tok.Spacing48)*9 + float32(tok.Spacing32)
	ui.Dynamic(func() {
		t := theme.TrackedTokens()
		craft.SidePeek(t.Tokens, st.MemoryOpen, craft.SidePeekOptions{
			Title:    "6 维研究记忆",
			Subtitle: "结构化结论 · 实验参数 · 课题关联",
			Icon:     lucide.BookOpen(),
			Width:    sideW,
		}, func() {
			ui.Dynamic(func() {
				dt := theme.TrackedTokens()
				card := st.ActiveCard.Get()
				if card == nil {
					if sel := st.SelectedPaper.Get(); sel != nil {
						card = sel.ToPaperCard()
					}
				}
				if card == nil {
					ui.Text("当前未打开精读文献").Style(
						s.FontSize(float32(dt.TextData)),
						s.TextColor(dt.TextMuted),
					)
					return
				}

				ui.Text(card.Title).Style(
					s.FontSize(float32(dt.TextBody)),
					s.FontWeight(s.Semibold),
					s.TextColor(dt.Text),
				)

				facets := []struct{ slug, label string }{
					{"overview", "核心结论"},
					{"idea_logic", "研究思路"},
					{"methods_params", "关键方法与参数"},
					{"research_craft", "实验与图表工艺"},
					{"critique_limits", "局限与批注"},
					{"my_connection", "与本课题关联"},
				}
				shown := 0
				for _, f := range facets {
					val := strings.TrimSpace(card.Summary6D[f.slug])
					if val == "" {
						continue
					}
					shown++
					ui.Column().Style(
						s.Width(s.Fill),
						s.Padding(float32(dt.Spacing12)),
						s.Radius(float32(dt.ControlRadius)),
						s.Background(dt.RecessedWell),
						s.Gap(float32(dt.Spacing4)),
					).Children(func() {
						ui.Text(f.label).Style(
							s.FontSize(float32(dt.TextMeta)),
							s.FontWeight(s.Semibold),
							s.TextColor(dt.TextMuted),
						)
						ui.Text(val).Style(
							s.FontSize(float32(dt.TextData)),
							s.TextColor(dt.Text),
						)
					})
				}

				if shown == 0 {
					ui.Text("尚未沉淀 6 维研究记忆。完成精读解析后将自动按 6 个维度归档核心要点。").Style(
						s.FontSize(float32(dt.TextData)),
						s.TextColor(dt.TextMuted),
					)
				}

				if len(card.MethodParams) > 0 {
					components.HairlineDivider()
					ui.Text("关键实验参数").Style(
						s.FontSize(float32(dt.TextMeta)),
						s.FontWeight(s.Semibold),
						s.TextColor(dt.TextMuted),
					)
					ui.Column().Style(
						s.Width(s.Fill),
						s.Padding(float32(dt.Spacing8), float32(dt.Spacing12)),
						s.Radius(float32(dt.ControlRadius)),
						s.Background(dt.Surface),
						s.BorderWidth(1),
						s.BorderColor(dt.Line1),
						s.Gap(float32(dt.Spacing4)),
					).Children(func() {
						for _, mp := range card.MethodParams {
							val := mp.Value
							if mp.Unit != "" {
								val += " " + mp.Unit
							}
							if mp.Page > 0 {
								val += fmt.Sprintf(" (p.%d)", mp.Page)
							}
							ui.Row().Style(
								s.Width(s.Fill),
								s.Align(s.Center),
								s.Justify(s.SpaceBetween),
							).Children(func() {
								ui.Text(mp.Name).Style(
									s.FontSize(float32(dt.TextData)),
									s.TextColor(dt.TextMuted),
								)
								ui.Text(val).Style(
									s.FontSize(float32(dt.TextData)),
									s.FontFeatures("tnum"),
									s.FontWeight(s.Medium),
									s.TextColor(dt.Text),
								)
							})
						}
					})
				}
			})
		})
	})
}
