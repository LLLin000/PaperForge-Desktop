package plugin

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/craft"
	"github.com/LLLin000/AsterUI/geo"
	"github.com/LLLin000/AsterUI/icons/lucide"
	"github.com/LLLin000/AsterUI/motion"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// SearchProvider exposes PaperForge's zero-syntax partitioned literature search
// to AsterLab's global `Ctrl+O` quick switcher.
type SearchProvider interface {
	Search(ctx context.Context, query string, limit int) SearchBundle
}

var doiPattern = regexp.MustCompile(`(?i)\b10\.\d{4,9}/[-._;()/:A-Z0-9]+\b`)

// DetectDOI extracts a canonical DOI from raw search text if present.
func DetectDOI(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	m := doiPattern.FindString(trimmed)
	return strings.TrimRight(m, ".,;)]}>")
}

type storeSearchProvider struct {
	st *Store
}

// NewSearchProvider creates a SearchProvider backed by Store (and live CoreClient when active).
// Immediately returns an empty SearchBundle when `!st.Installed.Peek()`.
func NewSearchProvider(st *Store) SearchProvider {
	return &storeSearchProvider{st: st}
}

func (p *storeSearchProvider) Search(ctx context.Context, query string, limit int) SearchBundle {
	if p == nil || p.st == nil || !p.st.Installed.Peek() {
		return SearchBundle{}
	}
	if limit <= 0 {
		limit = 12
	}
	q := strings.TrimSpace(query)
	detectedDOI := DetectDOI(q)

	// Prefer live paperforge-core search when available and not in demo mode.
	if p.st.Runtime != nil && !p.st.demoMode {
		if cl := p.st.Runtime.Client(); cl != nil && cl.Available() {
			if bundle, err := cl.Search(ctx, q, limit); err == nil {
				if bundle.DetectedDOI == "" {
					bundle.DetectedDOI = detectedDOI
				}
				bundle.OnlineLookupAvailable = q != ""
				return bundle
			}
		}
	}

	return p.searchInMemory(p.st.Papers.Peek(), q, detectedDOI, limit)
}

func (p *storeSearchProvider) searchInMemory(papers []Paper, q, detectedDOI string, limit int) SearchBundle {
	ql := strings.ToLower(q)
	var matchedPapers []Paper
	var matchedEvidence []EvidenceHit

	for _, paper := range papers {
		if ql == "" {
			matchedPapers = append(matchedPapers, paper)
		} else {
			hay := strings.ToLower(strings.Join([]string{
				paper.Title,
				paper.CiteKey,
				paper.FirstAuthor,
				strings.Join(paper.Authors, " "),
				paper.Journal,
				paper.DOI,
				paper.CSTR,
				paper.Abstract,
				strings.Join(paper.Tags, " "),
			}, " "))
			if strings.Contains(hay, ql) || (detectedDOI != "" && strings.EqualFold(paper.DOI, detectedDOI)) {
				matchedPapers = append(matchedPapers, paper)
			}
		}

		// Partition 2: Structured body text & annotations (Evidence).
		for _, blk := range p.st.BlocksForPaper(paper.ID) {
			if ql == "" ||
				strings.Contains(strings.ToLower(blk.Source), ql) ||
				strings.Contains(strings.ToLower(blk.Target), ql) ||
				strings.Contains(strings.ToLower(blk.Heading), ql) {
				snippet := blk.Source
				if containsCJK(q) && strings.TrimSpace(blk.Target) != "" {
					snippet = blk.Target
				}
				matchedEvidence = append(matchedEvidence, EvidenceHit{
					PaperID: paper.ID,
					CiteKey: paper.EffectiveCiteKey(),
					Title:   paper.Title,
					Page:    blk.Page,
					Kind:    "text",
					Snippet: snippet,
					Heading: blk.Heading,
				})
			}
		}
		for _, an := range p.st.AnnotationsForPaper(paper.ID) {
			hay := strings.ToLower(an.Quote + " " + an.Translation + " " + an.Comment)
			if ql == "" || strings.Contains(hay, ql) {
				snip := an.Quote
				if strings.TrimSpace(an.Comment) != "" {
					snip = an.Comment + " · " + an.Quote
				}
				matchedEvidence = append(matchedEvidence, EvidenceHit{
					PaperID: paper.ID,
					CiteKey: paper.EffectiveCiteKey(),
					Title:   paper.Title,
					Page:    an.Page,
					AnnotID: an.ID,
					Kind:    an.Kind,
					Snippet: snip,
					Heading: "批注",
				})
			}
		}
	}

	if len(matchedPapers) > limit {
		matchedPapers = matchedPapers[:limit]
	}
	if len(matchedEvidence) > limit {
		matchedEvidence = matchedEvidence[:limit]
	}

	return SearchBundle{
		Papers:                matchedPapers,
		Evidence:              matchedEvidence,
		DetectedDOI:           detectedDOI,
		OnlineLookupAvailable: q != "",
	}
}

// RenderCtrlOPreview renders the AsterLab-style `Ctrl+O` partitioned quick
// switcher (`全部 | 文件 | 试剂库 | 动物房 | 文献`, Top-3 paper cap in `全部`,
// automatic `正文与批注片段` evidence section, DOI capture card, and online
// academic lookup row) for demos and visual verification.
func RenderCtrlOPreview(st *Store) {
	tok := PeekTokens()
	provider := &storeSearchProvider{st: st}

	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Padding(float32(tok.Spacing16)),
		s.Align(s.Center),
		DynamicStyle(func(t Tokens) s.Attr {
			return s.Background(t.Canvas)
		}),
	).Children(func() {
		ui.Column().Style(
			motion.QuickPaletteTransition(),
			s.Width(s.Fill),
			s.MaxWidth(tok.Space(170)),
			s.MaxHeight(s.Fill),
			s.Overflow(s.Clip),
			DynamicStyle(func(t Tokens) s.Attr {
				return s.Of(
					craft.ElevationStyle(t.Tokens, craft.LevelModal),
					s.Radius(float32(t.DialogRadius)),
				)
			}),
		).Children(func() {
			// Top search bar (stable outside Dynamic so typing retains focus).
			ui.Row().Style(
				s.Width(s.Fill),
				s.Padding(float32(tok.Spacing12), float32(tok.Spacing16)),
				s.Align(s.Center),
				s.Gap(float32(tok.Spacing8)),
				s.NoShrink(true),
			).Children(func() {
				ui.Icon(lucide.Search()).Style(
					s.Width(float32(tok.IconMd)),
					s.Height(float32(tok.IconMd)),
					s.NoShrink(true),
					DynamicStyle(func(t Tokens) s.Attr {
						return s.TextColor(t.TextMuted)
					}),
				)
				qBox := components.TextBox(st.CtrlOQuery, components.TextBoxOptions{
					Placeholder: "检索文件、试剂、动物、文献正文与批注，或粘贴 DOI…",
					Label:       "全局检索输入框",
				})
				qBox.Style(s.Grow(1), s.MinWidth(0))
				craft.Keycap(tok.Tokens, "Esc")
			})

			// Partition tab strip: 全部 | 文件 | 试剂库 | 动物房 | 文献
			ui.Row().Style(
				s.Width(s.Fill),
				s.Padding(0, float32(tok.Spacing16), float32(tok.Spacing8), float32(tok.Spacing16)),
				s.Align(s.Center),
				s.NoShrink(true),
			).Children(func() {
				ui.Dynamic(func() {
					t := TrackedTokens()
					geo.SegmentIconBar(t.Tokens, st.CtrlOTab, []geo.SegmentIconOption[string]{
						{Value: "all", Icon: lucide.Layers(), Label: "全部", Short: "全部"},
						{Value: "files", Icon: lucide.FileText(), Label: "文件", Short: "文件"},
						{Value: "reagents", Icon: lucide.FlaskConical(), Label: "试剂库", Short: "试剂库"},
						{Value: "vivarium", Icon: lucide.Microscope(), Label: "动物房", Short: "动物房"},
						{Value: "papers", Icon: lucide.BookOpen(), Label: "文献", Short: "文献"},
					}, geo.WithSegmentLabel("全局检索分区"), geo.WithSegmentMode(geo.ModeAlwaysLabel))
				})
			})

			components.HairlineDivider()

			// Scrollable partitioned results.
			ui.ScrollView().Style(
				s.Width(s.Fill),
				s.Grow(1),
				s.MinHeight(0),
			).Children(func() {
				ui.Dynamic(func() {
					t := TrackedTokens()
					tab := st.CtrlOTab.Get()
					query := strings.TrimSpace(st.CtrlOQuery.Get())
					installed := st.Installed.Get()
					papers := st.Papers.Get()

					var bundle SearchBundle
					if installed {
						bundle = provider.searchInMemory(papers, query, DetectDOI(query), 12)
					}

					ui.Column().Style(
						s.Width(s.Fill),
						s.Padding(float32(t.Spacing12), float32(t.Spacing16)),
						s.Gap(float32(t.Spacing12)),
					).Children(func() {
						// DOI fast-capture card whenever a DOI is detected.
						if installed && bundle.DetectedDOI != "" {
							renderCtrlODOICard(st, t, bundle.DetectedDOI)
						}

						// Non-paper host partitions (shown in `all` or their respective tabs).
						if tab == "all" || tab == "files" {
							renderCtrlOHostGroup(t, "文件", lucide.FileText(), []ctrlOHostRow{
								{Title: "2026_Bone_Scaffold_Manuscript.md", Meta: "工作区文稿 · 今日更新"},
								{Title: "GelMA_Alginate_Protocol_v3.md", Meta: "实验记录 · 力学测试"},
							}, query)
						}
						if tab == "all" || tab == "reagents" {
							renderCtrlOHostGroup(t, "试剂库", lucide.FlaskConical(), []ctrlOHostRow{
								{Title: "GelMA (60% DS) · Sigma #900496", Meta: "4 °C 避光 · 余量 12.5 g"},
							}, query)
						}
						if tab == "all" || tab == "vivarium" {
							renderCtrlOHostGroup(t, "动物房", lucide.Microscope(), []ctrlOHostRow{
								{Title: "SD 大鼠颅骨缺损队列 · #C-2026-04", Meta: "术后 8 周 · 12 只"},
							}, query)
						}

						// PaperForge partitions (`文献` + `正文与批注片段`).
						if tab == "all" || tab == "papers" {
							if !installed {
								renderCtrlOGroupHeader(t, "文献", "未启用")
								ui.Text("PaperForge 文献插件当前未启用，可在设置中一键安装并启用。").Style(
									s.FontSize(float32(t.TextMeta)),
									s.TextColor(t.TextMuted),
								)
								return
							}

							shownPapers := bundle.Papers
							truncated := false
							if tab == "all" && len(shownPapers) > 3 {
								shownPapers = shownPapers[:3]
								truncated = true
							}

							renderCtrlOGroupHeader(t, "文献", fmt.Sprintf("%d 篇", len(bundle.Papers)))
							if len(shownPapers) == 0 {
								ui.Text("本地文献库无直接匹配项").Style(
									s.FontSize(float32(t.TextMeta)),
									s.TextColor(t.TextMuted),
								)
							} else {
								for _, item := range shownPapers {
									paper := item
									renderCtrlOPaperRow(st, t, paper)
								}
							}
							if truncated {
								components.Button(fmt.Sprintf("查看全部 %d 篇文献", len(bundle.Papers)), components.ButtonGhost).OnClick(func() {
									st.CtrlOTab.Set("papers")
								})
							}

							// Automatic `正文与批注片段` section.
							evList := bundle.Evidence
							if tab == "all" && len(evList) > 3 {
								evList = evList[:3]
							}
							if len(evList) > 0 {
								components.HairlineDivider()
								renderCtrlOGroupHeader(t, "正文与批注片段", fmt.Sprintf("%d 条", len(bundle.Evidence)))
								for _, hit := range evList {
									ev := hit
									renderCtrlOEvidenceRow(st, t, ev)
								}
							}

							// Online academic lookup row + live candidate list (`ingest.search_online`).
							if bundle.OnlineLookupAvailable {
								components.HairlineDivider()
								loading := st.OnlineSearchLoading.Get()
								ui.ButtonBase().Label("在线学术检索").OnClick(func() {
									st.SearchOnline(query)
								}).Style(
									s.Width(s.Fill),
									s.Padding(float32(t.Spacing8), float32(t.Spacing12)),
									s.Radius(float32(t.ControlRadius)),
									s.Background(t.Surface),
									s.BorderWidth(1),
									s.BorderColor(t.Line1),
									s.Direction(s.Horizontal),
									s.Align(s.Center),
									s.Justify(s.SpaceBetween),
									s.Hover(s.Background(t.GhostHover)),
								).Children(func() {
									ui.Row().Style(s.Align(s.Center), s.Gap(float32(t.Spacing8)), s.MinWidth(0), s.Grow(1)).Children(func() {
										ui.Icon(lucide.Globe()).Style(
											s.Width(float32(t.IconSm)),
											s.Height(float32(t.IconSm)),
											s.TextColor(t.Accent),
											s.NoShrink(true),
										)
										ui.Text("在线检索学术库（Crossref / OpenAlex / PubMed）："+query).Style(
											s.FontSize(float32(t.TextData)),
											s.TextColor(t.Text),
											s.SingleLine(true),
											s.Ellipsis("…"),
										)
									})
									actionLbl := "回车检索"
									if loading {
										actionLbl = "检索中…"
									}
									ui.Text(actionLbl).Style(
										s.FontSize(float32(t.TextMeta)),
										s.TextColor(t.TextMuted),
										s.NoShrink(true),
									)
								})

								onlineCands := st.OnlineSearchResults.Get()
								if len(onlineCands) > 0 && strings.EqualFold(strings.TrimSpace(st.OnlineSearchQuery.Get()), query) {
									for _, item := range onlineCands {
										cand := item
										ui.Row().Style(
											s.Width(s.Fill),
											s.Padding(float32(t.Spacing8), float32(t.Spacing12)),
											s.Radius(float32(t.ControlRadius)),
											s.Background(t.Fill1),
											s.Align(s.Center),
											s.Justify(s.SpaceBetween),
											s.Gap(float32(t.Spacing8)),
										).Children(func() {
											ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
												ui.Text(cand.Paper.Title).Style(
													s.FontSize(float32(t.TextData)),
													s.FontWeight(s.Medium),
													s.TextColor(t.Text),
													s.SingleLine(true),
													s.Ellipsis("…"),
												)
												metaParts := make([]string, 0, 3)
												if au := cand.Paper.ShortAuthors(); au != "" {
													metaParts = append(metaParts, au)
												}
												if cand.Paper.Year > 0 {
													metaParts = append(metaParts, strconv.Itoa(cand.Paper.Year))
												}
												if cand.Paper.Journal != "" {
													metaParts = append(metaParts, cand.Paper.Journal)
												}
												ui.Text(strings.Join(metaParts, " · ")).Style(
													s.FontSize(float32(t.TextMeta)),
													s.FontFeatures("tnum"),
													s.TextColor(t.TextMuted),
													s.SingleLine(true),
													s.Ellipsis("…"),
												)
											})
											components.ButtonWith("一键入库", components.ButtonOptions{
												Variant:     components.ButtonOutline,
												LeadingIcon: lucide.Download(),
											}).OnClick(func() {
												st.IngestOnlineCandidate(cand)
											})
										})
									}
								}
							}
						}
					})
				})
			})
		})
	})
}

type ctrlOHostRow struct {
	Title string
	Meta  string
}

func renderCtrlOGroupHeader(t Tokens, title, count string) {
	ui.Row().Style(
		s.Width(s.Fill),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
	).Children(func() {
		ui.Text(title).Style(
			s.FontSize(float32(t.TextMeta)),
			s.FontWeight(s.Semibold),
			s.TextColor(t.TextMuted),
		)
		if count != "" {
			ui.Text(count).Style(
				s.FontSize(float32(t.TextMeta)),
				s.FontFeatures("tnum"),
				s.TextColor(t.TextMuted),
			)
		}
	})
}

func renderCtrlOHostGroup(t Tokens, title string, icon *ui.SVG, rows []ctrlOHostRow, query string) {
	ql := strings.ToLower(strings.TrimSpace(query))
	var matched []ctrlOHostRow
	for _, r := range rows {
		if ql == "" || strings.Contains(strings.ToLower(r.Title+" "+r.Meta), ql) {
			matched = append(matched, r)
		}
	}
	if len(matched) == 0 {
		return
	}
	renderCtrlOGroupHeader(t, title, strconv.Itoa(len(matched)))
	for _, r := range matched {
		ui.Row().Style(
			s.Width(s.Fill),
			s.Padding(float32(t.Spacing8), float32(t.Spacing12)),
			s.Radius(float32(t.ControlRadius)),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(float32(t.Spacing8)),
			s.Hover(s.Background(t.GhostHover)),
		).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(float32(t.Spacing8)), s.MinWidth(0), s.Grow(1)).Children(func() {
				ui.Icon(icon).Style(
					s.Width(float32(t.IconSm)),
					s.Height(float32(t.IconSm)),
					s.TextColor(t.TextMuted),
					s.NoShrink(true),
				)
				ui.Text(r.Title).Style(
					s.FontSize(float32(t.TextData)),
					s.TextColor(t.Text),
					s.SingleLine(true),
					s.Ellipsis("…"),
				)
			})
			ui.Text(r.Meta).Style(
				s.FontSize(float32(t.TextMeta)),
				s.TextColor(t.TextMuted),
				s.NoShrink(true),
			)
		})
	}
}

func renderCtrlODOICard(st *Store, t Tokens, doi string) {
	ui.Row().Style(
		s.Width(s.Fill),
		s.Padding(float32(t.Spacing8), float32(t.Spacing12)),
		s.Radius(float32(t.ControlRadius)),
		s.Background(t.AccentSoftBg),
		s.BorderWidth(1),
		s.BorderColor(t.BorderSubtle),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Gap(float32(t.Spacing8)),
	).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
			ui.Text("已识别 DOI · 一键入库").Style(
				s.FontSize(float32(t.TextMeta)),
				s.FontWeight(s.Semibold),
				s.TextColor(t.Accent),
			)
			ui.Text(doi).Style(
				s.FontSize(float32(t.TextData)),
				s.FontFeatures("tnum"),
				s.TextColor(t.Text),
				s.SingleLine(true),
				s.Ellipsis("…"),
			)
		})
		components.ButtonWith("抓取并入库", components.ButtonOptions{
			Variant:     components.ButtonPrimary,
			LeadingIcon: lucide.Download(),
		}).OnClick(func() {
			st.IngestCapturedText(doi)
		})
	})
}

func renderCtrlOPaperRow(st *Store, t Tokens, paper Paper) {
	ui.ButtonBase().Label(paper.Title).OnClick(func() {
		st.OpenPaperDetail(paper.ID)
	}).Style(
		s.Width(s.Fill),
		s.Padding(float32(t.Spacing8), float32(t.Spacing12)),
		s.Radius(float32(t.ControlRadius)),
		s.Direction(s.Horizontal),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Gap(float32(t.Spacing8)),
		s.Hover(s.Background(t.GhostHover)),
	).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(float32(t.Spacing8)), s.Grow(1), s.MinWidth(0)).Children(func() {
			ui.Icon(lucide.BookOpen()).Style(
				s.Width(float32(t.IconSm)),
				s.Height(float32(t.IconSm)),
				s.TextColor(t.TextMuted),
				s.NoShrink(true),
			)
			ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Text(paper.Title).Style(
					s.FontSize(float32(t.TextData)),
					s.FontWeight(s.Medium),
					s.TextColor(t.Text),
					s.SingleLine(true),
					s.Ellipsis("…"),
				)
				meta := fmt.Sprintf("%s · %d · %s · @%s", paper.ShortAuthors(), paper.Year, paper.Journal, paper.EffectiveCiteKey())
				ui.Text(meta).Style(
					s.FontSize(float32(t.TextMeta)),
					s.FontFeatures("tnum"),
					s.TextColor(t.TextMuted),
					s.SingleLine(true),
					s.Ellipsis("…"),
				)
			})
		})
		if paper.ImpactFactor > 0 {
			ui.Text(fmt.Sprintf("IF %.1f", paper.ImpactFactor)).Style(
				s.FontSize(float32(t.TextMeta)),
				s.FontFeatures("tnum"),
				s.TextColor(t.TextMuted),
				s.NoShrink(true),
			)
		}
	})
}

func renderCtrlOEvidenceRow(st *Store, t Tokens, ev EvidenceHit) {
	ui.ButtonBase().Label(ev.Snippet).OnClick(func() {
		st.SelectReaderPaper(ev.PaperID, ReaderOpenOptions{Page: ev.Page, AnnotID: ev.AnnotID})
	}).Style(
		s.Width(s.Fill),
		s.Padding(float32(t.Spacing8), float32(t.Spacing12)),
		s.Radius(float32(t.ControlRadius)),
		s.Background(t.Fill1),
		s.Direction(s.Vertical),
		s.Align(s.Start),
		s.Gap(float32(t.Spacing4)),
		s.Hover(s.Background(t.GhostHover)),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(float32(t.Spacing8))).Children(func() {
			lbl := "@" + ev.CiteKey
			if ev.Heading != "" {
				lbl += " · " + ev.Heading
			}
			ui.Text(lbl).Style(
				s.FontSize(float32(t.TextMeta)),
				s.FontWeight(s.Semibold),
				s.TextColor(t.TextMuted),
				s.SingleLine(true),
				s.Ellipsis("…"),
			)
			if ev.Page > 0 {
				ui.Text(fmt.Sprintf("p.%d", ev.Page)).Style(
					s.FontSize(float32(t.TextMeta)),
					s.FontFeatures("tnum"),
					s.TextColor(t.Accent),
					s.NoShrink(true),
				)
			}
		})
		ui.Text(ev.Snippet).Style(
			s.FontSize(float32(t.TextData)),
			s.TextColor(t.Text),
		)
	})
}
