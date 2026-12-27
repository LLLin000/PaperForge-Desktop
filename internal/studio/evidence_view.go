package studio

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/craft"
	"github.com/LLLin000/AsterUI/icons/lucide"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/LLLin000/PaperForge-Desktop/internal/library"
	"github.com/LLLin000/PaperForge-Desktop/internal/theme"
)

func (st *State) renderEvidenceWorkspace(tok theme.Tokens) {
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
		// Header + Semantic Evidence Search bar.
		ui.Column().Style(
			s.Width(s.Fill),
			s.Padding(float32(tok.Spacing16), float32(tok.Spacing20)),
			s.Gap(float32(tok.Spacing12)),
			s.NoShrink(true),
		).Children(func() {
			ui.Row().Style(
				s.Width(s.Fill),
				s.Align(s.Center),
				s.Justify(s.SpaceBetween),
			).Children(func() {
				ui.Column().Style(s.Gap(float32(tok.Spacing4))).Children(func() {
					ui.Text("证据与跨篇综述").Style(
						theme.DynamicStyle(func(t theme.Tokens) s.Attr {
							return s.Of(
								s.FontSize(float32(t.TextSection)),
								s.FontWeight(s.Semibold),
								s.TextColor(t.Text),
							)
						}),
					)
					ui.Text("跨文献语义检索双语证据切片，并在 6 维综述矩阵中对比研究方法与核心结论").Style(
						theme.DynamicStyle(func(t theme.Tokens) s.Attr {
							return s.Of(
								s.FontSize(float32(t.TextMeta)),
								s.TextColor(t.TextMuted),
							)
						}),
					)
				})
				ui.Dynamic(func() {
					p := st.Pulse.Get()
					label := "标题与摘要检索"
					variant := components.BadgeNeutral
					if p.SemanticReady {
						label = "语义索引就绪"
						variant = components.BadgeSuccess
					}
					components.Badge(label, variant)
				})
			})

			ui.Row().Style(
				s.Width(s.Fill),
				s.Align(s.Center),
				s.Gap(float32(tok.Spacing8)),
			).Children(func() {
				box := components.TextBox(st.EvidenceQuery, components.TextBoxOptions{
					Placeholder: "输入科研问题、实验参数或关键机制，例如：viscoelastic stress relaxation osteogenic…",
					Label:       "跨篇语义证据检索",
				})
				box.Style(s.Grow(1), s.MinWidth(0))
				box.OnSubmit(func() {
					if st.Actions.OnEvidenceSearch != nil {
						st.Actions.OnEvidenceSearch(st.EvidenceQuery.Peek())
					}
				})

				components.ButtonWith("检索证据", components.ButtonOptions{
					Variant:     components.ButtonPrimary,
					LeadingIcon: lucide.Search(),
				}).OnClick(func() {
					if st.Actions.OnEvidenceSearch != nil {
						st.Actions.OnEvidenceSearch(st.EvidenceQuery.Peek())
					}
				})
			})
		})

		components.HairlineDivider()

		// Scrollable evidence cards + cross-paper 6D synthesis matrix.
		ui.ScrollView().Style(
			s.Width(s.Fill),
			s.Grow(1),
			s.MinHeight(0),
		).Children(func() {
			ui.Column().Style(
				s.Width(s.Fill),
				s.Padding(float32(tok.Spacing16), float32(tok.Spacing20)),
				s.Gap(float32(tok.Spacing20)),
			).Children(func() {
				ui.Dynamic(func() {
					t := theme.TrackedTokens()
					results := st.EvidenceResults.Get()
					papers := st.reactivePapers()

					// Section 1: Matched bilingual evidence cards.
					ui.Column().Style(s.Width(s.Fill), s.Gap(float32(t.Spacing12))).Children(func() {
						ui.Row().Style(
							s.Width(s.Fill),
							s.Align(s.Center),
							s.Justify(s.SpaceBetween),
						).Children(func() {
							ui.Text("匹配证据切片").Style(
								s.FontSize(float32(t.TextBody)),
								s.FontWeight(s.Semibold),
								s.TextColor(t.Text),
							)
							if len(results) > 0 {
								ui.Text(fmt.Sprintf("共 %d 条命中", len(results))).Style(
									s.FontSize(float32(t.TextMeta)),
									s.FontFeatures("tnum"),
									s.TextColor(t.TextMuted),
								)
							}
						})

						if len(results) == 0 {
							craft.EmptyBanner(t.Tokens, craft.EmptyBannerOptions{
								Icon:     lucide.Compass(),
								Title:    "输入研究问题开始跨篇证据检索",
								Subtitle: "命中段落将展示章节来源、页码溯源、英文原文与中文对照译文，可一键插入引文或直达精读。",
							})
						} else {
							for _, ev := range results {
								item := ev
								craft.ElevationCard(t.Tokens).Style(
									s.Width(s.Fill),
									s.Padding(float32(t.Spacing16)),
									s.Gap(float32(t.Spacing8)),
								).Children(func() {
									// Title + Year + Score.
									ui.Row().Style(
										s.Width(s.Fill),
										s.Align(s.Start),
										s.Justify(s.SpaceBetween),
										s.Gap(float32(t.Spacing12)),
									).Children(func() {
										ui.Text(item.Title).Style(
											s.Grow(1),
											s.MinWidth(0),
											s.FontSize(float32(t.TextBody)),
											s.FontWeight(s.Semibold),
											s.TextColor(t.Text),
										)
										ui.Row().Style(s.Align(s.Center), s.Gap(float32(t.Spacing8)), s.NoShrink(true)).Children(func() {
											if item.Year > 0 {
												ui.Text(strconv.Itoa(item.Year)).Style(
													s.FontSize(float32(t.TextMeta)),
													s.FontFeatures("tnum"),
													s.TextColor(t.TextMuted),
												)
											}
											if item.Score > 0 {
												components.Badge(fmt.Sprintf("%.2f", item.Score), components.BadgeNeutral)
											}
										})
									})

									// Attribution + Section + Page.
									meta := make([]string, 0, 4)
									if item.AuthorsShort != "" {
										meta = append(meta, item.AuthorsShort)
									}
									if item.Journal != "" {
										meta = append(meta, item.Journal)
									}
									if item.MatchedSection != "" {
										meta = append(meta, item.MatchedSection)
									}
									if item.MatchedPage > 0 {
										meta = append(meta, fmt.Sprintf("p.%d", item.MatchedPage))
									}
									if len(meta) > 0 {
										ui.Text(strings.Join(meta, " · ")).Style(
											s.FontSize(float32(t.TextMeta)),
											s.FontFeatures("tnum"),
											s.TextColor(t.TextMuted),
										)
									}

									// EN + ZH aligned evidence excerpts.
									if strings.TrimSpace(item.Snippet) != "" {
										ui.Text(item.Snippet).Style(
											s.FontSize(float32(t.TextData)),
											s.TextColor(t.Text),
										)
									}
									if strings.TrimSpace(item.SnippetZH) != "" {
										ui.Row().Style(
											s.Width(s.Fill),
											s.Padding(float32(t.Spacing8), float32(t.Spacing12)),
											s.BorderWidth(0, 0, 0, 2),
											s.BorderColor(t.Line3),
											s.Background(t.Fill1),
											s.Radius(t.InnerControlRadius(t.Spacing4)),
										).Children(func() {
											ui.Text(item.SnippetZH).Style(
												s.FontSize(float32(t.TextData)),
												s.TextColor(t.TextMuted),
											)
										})
									}

									// Actions: Insert Citation + Read Original.
									ui.Row().Style(
										s.Width(s.Fill),
										s.Align(s.Center),
										s.Justify(s.SpaceBetween),
										s.Gap(float32(t.Spacing8)),
									).Children(func() {
										if item.CiteKey != "" {
											st.renderCiteKeyChip(t, item.CiteKey, false)
										}
										ui.Row().Style(s.Align(s.Center), s.Gap(float32(t.Spacing8))).Children(func() {
											components.ButtonWith("精读原文", components.ButtonOptions{
												Variant:     components.ButtonOutline,
												LeadingIcon: lucide.BookOpen(),
											}).OnClick(func() {
												targetID := firstNonEmpty(item.ZoteroKey, item.CiteKey)
												if found := findPaperByID(st.LibraryPapers.Peek(), targetID); found != nil {
													st.OpenPaperForReading(*found, found.ToPaperCard(), nil)
												}
												if st.Actions.OnOpenReader != nil && targetID != "" {
													st.Actions.OnOpenReader(targetID)
												}
											})
											components.ButtonWith("插入引用", components.ButtonOptions{
												Variant:     components.ButtonPrimary,
												LeadingIcon: lucide.Quote(),
											}).OnClick(func() {
												if st.Actions.OnInsertCite != nil {
													st.Actions.OnInsertCite(firstNonEmpty(item.CiteKey, item.ZoteroKey))
												}
											})
										})
									})
								})
							}
						}
					})

					components.HairlineDivider()

					// Section 2: Cross-Paper 6D Synthesis Matrix.
					st.renderSynthesisMatrix(t, papers)
				})
			})
		})
	})
}

func (st *State) renderSynthesisMatrix(t theme.Tokens, papers []library.Paper) {
	checked := st.CheckedIDs.Get()
	matrixPapers := make([]library.Paper, 0, 6)
	if len(checked) > 0 {
		for _, p := range papers {
			if checked[p.ID] {
				matrixPapers = append(matrixPapers, p)
			}
		}
	}
	if len(matrixPapers) == 0 {
		limit := len(papers)
		if limit > 6 {
			limit = 6
		}
		matrixPapers = append(matrixPapers, papers[:limit]...)
	}

	ui.Column().Style(s.Width(s.Fill), s.Gap(float32(t.Spacing12))).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
		).Children(func() {
			ui.Text("跨篇 6 维综述对比矩阵").Style(
				s.FontSize(float32(t.TextBody)),
				s.FontWeight(s.Semibold),
				s.TextColor(t.Text),
			)
			ui.Text(fmt.Sprintf("已纳入 %d 篇文献", len(matrixPapers))).Style(
				s.FontSize(float32(t.TextMeta)),
				s.FontFeatures("tnum"),
				s.TextColor(t.TextMuted),
			)
		})

		if len(matrixPapers) == 0 {
			ui.Text("导入文献后，此处将自动横向对比各篇的核心结论、方法参数与发表期刊指标。").Style(
				s.FontSize(float32(t.TextData)),
				s.TextColor(t.TextMuted),
			)
			return
		}

		activeCard := st.ActiveCard.Get()
		ui.Column().Style(
			s.Width(s.Fill),
			s.Radius(float32(t.ControlRadius)),
			s.BorderWidth(1),
			s.BorderColor(t.BorderSubtle),
			s.Overflow(s.Clip),
		).Children(func() {
			// Matrix header row.
			ui.Row().Style(
				s.Width(s.Fill),
				s.Padding(float32(t.Spacing8), float32(t.Spacing12)),
				s.Background(t.Surface),
				s.BorderWidth(0, 0, 1, 0),
				s.BorderColor(t.HairlineDivider),
				s.Gap(float32(t.Spacing12)),
			).Children(func() {
				ui.Text("文献 / 年份").Style(
					s.Width(float32(t.Spacing48)*4), s.NoShrink(true),
					s.FontSize(float32(t.TextMeta)), s.FontWeight(s.Semibold), s.TextColor(t.TextMuted),
				)
				ui.Text("期刊与指标").Style(
					s.Width(float32(t.Spacing48)*3), s.NoShrink(true),
					s.FontSize(float32(t.TextMeta)), s.FontWeight(s.Semibold), s.TextColor(t.TextMuted),
				)
				ui.Text("核心结论 / 摘要要点").Style(
					s.Grow(1), s.MinWidth(0),
					s.FontSize(float32(t.TextMeta)), s.FontWeight(s.Semibold), s.TextColor(t.TextMuted),
				)
				ui.Text("完整度").Style(
					s.Width(float32(t.Spacing48)*2), s.NoShrink(true),
					s.FontSize(float32(t.TextMeta)), s.FontWeight(s.Semibold), s.TextColor(t.TextMuted),
					s.TextAlign(s.End),
				)
			})

			for i, mp := range matrixPapers {
				paper := mp
				bg := t.Canvas
				if i%2 == 1 {
					bg = t.TableStripe
				}
				summaryTxt := truncateRunes(paper.Abstract, 96)
				if activeCard != nil && (activeCard.ZoteroKey == paper.ID || activeCard.CiteKey == paper.CiteKey) {
					if ov := strings.TrimSpace(activeCard.Summary6D["overview"]); ov != "" {
						summaryTxt = truncateRunes(ov, 96)
					}
				}
				if summaryTxt == "" {
					summaryTxt = "待精读解析提取 6 维核心结论"
				}

				ui.ButtonBase().Label("查看综述条目 "+paper.Title).OnClick(func() {
					st.OpenPaperForReading(paper, paper.ToPaperCard(), nil)
					if st.Actions.OnOpenReader != nil {
						st.Actions.OnOpenReader(paper.ID)
					}
				}).Style(
					s.Width(s.Fill),
					s.Padding(float32(t.Spacing12)),
					s.Background(bg),
					s.Hover(s.Background(t.GhostHover)),
					s.BorderWidth(0, 0, 1, 0),
					s.BorderColor(t.Line1),
					s.Align(s.Start),
					s.Gap(float32(t.Spacing12)),
				).Children(func() {
					ui.Column().Style(s.Width(float32(t.Spacing48)*4), s.NoShrink(true), s.Gap(float32(t.Spacing4))).Children(func() {
						ui.Text(truncateRunes(paper.Title, 44)).Style(
							s.FontSize(float32(t.TextData)),
							s.FontWeight(s.Medium),
							s.TextColor(t.Text),
						)
						sub := paper.AuthorsShort()
						if paper.Year > 0 {
							sub = fmt.Sprintf("%s · %d", sub, paper.Year)
						}
						ui.Text(sub).Style(
							s.FontSize(float32(t.TextMeta)),
							s.FontFeatures("tnum"),
							s.TextColor(t.TextMuted),
						)
					})

					ui.Column().Style(s.Width(float32(t.Spacing48)*3), s.NoShrink(true), s.Gap(float32(t.Spacing4))).Children(func() {
						ui.Text(firstNonEmpty(paper.Journal, "—")).Style(
							s.FontSize(float32(t.TextData)),
							s.TextColor(t.Text),
							s.SingleLine(true),
							s.Ellipsis("…"),
						)
						if m := formatVenueMetrics(paper); m != "" {
							ui.Text(m).Style(
								s.FontSize(float32(t.TextMeta)),
								s.FontFeatures("tnum"),
								s.TextColor(t.TextMuted),
							)
						}
					})

					ui.Text(summaryTxt).Style(
						s.Grow(1),
						s.MinWidth(0),
						s.FontSize(float32(t.TextMeta)),
						s.TextColor(t.TextMuted),
					)

					ui.Row().Style(
						s.Width(float32(t.Spacing48)*2),
						s.NoShrink(true),
						s.Justify(s.End),
					).Children(func() {
						st.renderPaperStatusCluster(t, paper)
					})
				})
			}
		})
	})
}
