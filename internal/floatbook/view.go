// Package floatbook implements Form 1 of PaperForge Desktop: the polished
// Style A Floating Companion Notebook (modeled on AsterLab's twin-ring Steno Pad)
// with strictly 3 minimal tabs (速查 / 当前文献 / 引文篮), 3 top-right icons,
// bilingual evidence cards, figure thumbnails + Darkroom Lightbox, craft.ContextMenu,
// and a quiet live status strip.
package floatbook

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

	"github.com/LLLin000/PaperForge-Desktop/internal/companion"
	"github.com/LLLin000/PaperForge-Desktop/internal/engine"
	"github.com/LLLin000/PaperForge-Desktop/internal/theme"
	"github.com/LLLin000/PaperForge-Desktop/internal/uikit"
)

// Actions wires UI interactions from the Floating Companion Notebook back to the host app.
type Actions struct {
	OnSearch       func(query string)
	OnQuickFetch   func(kind engine.IdentifierKind, id string)
	OnSelectPaper  func(citeKey string)
	OnInsertCite   func(citeKey string)
	OnCopyCite     func(citeKey string, format companion.InsertFormat)
	OnCopyPaperURI func(citeKey string)
	OnInsertFigure func(citeKey string, fig engine.PaperFigure)
	OnCopyFigure   func(citeKey string, fig engine.PaperFigure)
	OnAddToBasket  func(citeKey string)
	OnRemoveBasket func(citeKey string)
	OnMoveBasket   func(citeKey string, delta int)
	OnClearBasket  func()
	OnExportBasket func(style string)
	OnTogglePin    func(pinned bool)
	OnExpandStudio func(citeKey string)
	OnCycleTheme   func()
	OnHide         func()
}

// State holds reactive Signals for the Floating Companion Notebook.
// All mutations from background goroutines MUST be marshaled via mygo.RunOnMain.
type State struct {
	ActiveTab     *ui.Signal[companion.TabID]
	Pinned        *ui.Signal[bool]
	Docked        *ui.Signal[bool]
	HostConnected *ui.Signal[bool]
	HostName      *ui.Signal[string]
	HostLabel     *ui.Signal[string]
	Query         *ui.Signal[string]
	Results       *ui.Signal[[]engine.EvidenceResult]
	ActiveCard    *ui.Signal[*engine.PaperCard]
	Related       *ui.Signal[[]engine.PaperSummary]
	BasketProj    *ui.Signal[string]
	BasketItems   *ui.Signal[[]engine.PaperCard]
	ExportStyle   *ui.Signal[string]
	ShowPreview   *ui.Signal[bool]
	FetchStatus   *ui.Signal[string]
	FetchProgress *ui.Signal[float32]
	EngineStatus  *ui.Signal[string]
	ImgCache      *uikit.ImageCache
	Lightbox      *uikit.LightboxState
	Layers        uikit.LayerStack
	Actions       Actions
}

// NewState initializes a ready-to-render Floating Companion Notebook state.
func NewState(actions Actions) *State {
	cache := uikit.NewImageCache(32)
	return &State{
		ActiveTab:     ui.NewSignal(companion.TabSearch),
		Pinned:        ui.NewSignal(false),
		Docked:        ui.NewSignal(false),
		HostConnected: ui.NewSignal(false),
		HostName:      ui.NewSignal(""),
		HostLabel:     ui.NewSignal("插入宿主"),
		Query:         ui.NewSignal(""),
		Results:       ui.NewSignalFunc[[]engine.EvidenceResult](nil, nil),
		ActiveCard:    ui.NewSignal[*engine.PaperCard](nil),
		Related:       ui.NewSignalFunc[[]engine.PaperSummary](nil, nil),
		BasketProj:    ui.NewSignal("默认课题"),
		BasketItems:   ui.NewSignalFunc[[]engine.PaperCard](nil, nil),
		ExportStyle:   ui.NewSignal("bibtex"),
		ShowPreview:   ui.NewSignal(false),
		FetchStatus:   ui.NewSignal(""),
		FetchProgress: ui.NewSignal(float32(0)),
		EngineStatus:  ui.NewSignal("已就绪"),
		ImgCache:      cache,
		Lightbox:      uikit.NewLightboxState(cache),
		Actions:       actions,
	}
}

// ReleaseTransientCaches frees decoded image textures when hidden to tray.
func (st *State) ReleaseTransientCaches() {
	if st.ImgCache != nil {
		st.ImgCache.Clear()
	}
}

// IsInBasket reports whether citeKey is already collected in the active Citation Basket.
func (st *State) IsInBasket(citeKey string) bool {
	for _, c := range st.BasketItems.Get() {
		if c.CiteKey == citeKey {
			return true
		}
	}
	return false
}

// View renders the Style A Floating Companion Notebook with zero literal design tokens
// and zero untracked Signal reads.
func (st *State) View() {
	tok := theme.PeekTokens()

	// LIFO Escape stack: Lightbox -> Clear Search Query -> Hide Floating Notebook.
	ui.Shortcut(0, ui.KeyEscape, func() {
		if st.Lightbox.Open.Peek() {
			st.Lightbox.Close()
			return
		}
		if st.ActiveTab.Peek() == companion.TabSearch && strings.TrimSpace(st.Query.Peek()) != "" {
			st.Query.Set("")
			if st.Actions.OnSearch != nil {
				st.Actions.OnSearch("")
			}
			return
		}
		if st.Actions.OnHide != nil {
			st.Actions.OnHide()
		}
	})

	root := ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Overflow(s.Clip),
		theme.DynamicStyle(func(t theme.Tokens) s.Attr {
			pal := theme.ResolveSheetPalette(t)
			return s.Of(
				s.Background(pal.PageBg),
				s.Radius(float32(t.DialogRadius)),
				s.BorderWidth(1),
				s.BorderColor(pal.Border),
				s.Shadow(pal.Shadow1, pal.Shadow2),
			)
		}),
	)

	root.Children(func() {
		// 1px top architectural specular rim (AsterLab Steno Pad signature).
		ui.Box().Style(
			s.Position(s.Absolute),
			s.Top(0), s.Left(0), s.Right(0),
			s.Height(1),
			s.ZIndex(2),
			theme.DynamicStyle(func(t theme.Tokens) s.Attr {
				return s.Background(theme.ResolveSheetPalette(t).RimTop)
			}),
		)

		// Magnetic dock edge indicator line when attached to a host window.
		ui.Show(st.Docked, func() {
			ui.Box().Style(
				s.Position(s.Absolute),
				s.Top(float32(tok.Spacing16)),
				s.Bottom(float32(tok.Spacing16)),
				s.Left(0),
				s.Width(2),
				s.ZIndex(3),
				theme.DynamicStyle(func(t theme.Tokens) s.Attr {
					return s.Of(
						s.Radius(float32(t.PillRadius)),
						s.Background(theme.ResolveSheetPalette(t).DockAccent),
					)
				}),
			)
		})

		// Style A punched-hole architectural binding spine (draggable window region).
		st.renderBindingSpine(tok)

		// Compact header: 3 capsule tabs on left, strictly 3 icon buttons on right.
		st.renderHeader(tok)

		components.HairlineDivider()

		// Main scrollable content body for the active tab.
		ui.ScrollView().Style(
			s.Width(s.Fill),
			s.Grow(1),
			s.MinHeight(0),
		).Children(func() {
			ui.Column().Style(
				s.Width(s.Fill),
				s.Padding(float32(tok.Spacing12)),
				s.Gap(float32(tok.Spacing12)),
			).Children(func() {
				ui.Dynamic(func() {
					switch st.ActiveTab.Get() {
					case companion.TabPaper:
						st.renderPaperTab(tok)
					case companion.TabBasket:
						st.renderBasketTab(tok)
					default:
						st.renderSearchTab(tok)
					}
				})
			})
		})

		// Quiet bottom status strip (24px hairline instrument bar).
		components.HairlineDivider()
		st.renderStatusStrip(tok)

		// Darkroom Figure Lightbox overlay (when triggered from any figure thumbnail).
		st.Lightbox.Render(uikit.LightboxActions{
			OnInsertFigure: st.Actions.OnInsertFigure,
			OnCopyFigure:   st.Actions.OnCopyFigure,
		})

		// Unified Obsidian-Calm translucent notice viewport (top-right).
		components.Toasts()
	})
}

func (st *State) renderBindingSpine(tok theme.Tokens) {
	const ringCount = 9
	spine := ui.Row().DragWindow().Style(
		s.Width(s.Fill),
		s.Height(float32(tok.Spacing20)),
		s.Padding(0, float32(tok.Spacing20)),
		s.Align(s.End),
		s.Justify(s.SpaceBetween),
		s.NoShrink(true),
	)
	spine.Children(func() {
		holeSize := float32(tok.Spacing4) + float32(tok.Spacing4)/2
		pinOffset := float32(tok.Spacing12)/2 - 1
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
					theme.DynamicStyle(func(t theme.Tokens) s.Attr {
						pal := theme.ResolveSheetPalette(t)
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
					s.Left(pinOffset),
					s.Width(2),
					s.Height(float32(tok.Spacing12)),
					theme.DynamicStyle(func(t theme.Tokens) s.Attr {
						pal := theme.ResolveSheetPalette(t)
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

func (st *State) renderHeader(tok theme.Tokens) {
	ui.Row().DragWindow().Style(
		s.Width(s.Fill),
		s.Padding(float32(tok.Spacing8), float32(tok.Spacing12)),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Gap(float32(tok.Spacing8)),
		s.NoShrink(true),
	).Children(func() {
		// Left: strictly 3 minimal tabs using AsterUI's locked 28px SegmentIconBar.
		ui.Dynamic(func() {
			basketLabel := "引文篮"
			if n := len(st.BasketItems.Get()); n > 0 {
				basketLabel = fmt.Sprintf("引文篮 %d", n)
			}
			t := theme.TrackedTokens()
			geo.SegmentIconBar(t.Tokens, st.ActiveTab, []geo.SegmentIconOption[companion.TabID]{
				{Value: companion.TabSearch, Icon: lucide.Search(), Label: "速查", Short: "速查"},
				{Value: companion.TabPaper, Icon: lucide.BookOpen(), Label: "当前文献", Short: "文献"},
				{Value: companion.TabBasket, Icon: lucide.Quote(), Label: basketLabel, Short: basketLabel},
			}, geo.WithSegmentLabel("悬浮文献本活页切换"))
		})

		// Right: strictly 3 minimal icon actions (Pin / Expand / Hide).
		ui.Row().Style(
			s.Align(s.Center),
			s.Gap(float32(tok.Spacing4)),
			s.NoShrink(true),
		).Children(func() {
			ui.Dynamic(func() {
				pinned := st.Pinned.Get()
				icon := lucide.Pin()
				tip := "钉住置顶（不随失焦收起）"
				variant := components.ButtonGhost
				if pinned {
					icon = lucide.PinOff()
					tip = "取消置顶（点外部自动收起）"
					variant = components.ButtonSecondary
				}
				btn := components.IconButton(icon, tip, variant).OnClick(func() {
					next := !pinned
					st.Pinned.Set(next)
					if st.Actions.OnTogglePin != nil {
						st.Actions.OnTogglePin(next)
					}
				})
				components.Tooltip(btn, tip)
			})

			expandBtn := components.IconButton(lucide.Maximize2(), "在主窗口精读", components.ButtonGhost).OnClick(func() {
				key := ""
				if card := st.ActiveCard.Peek(); card != nil {
					key = card.CiteKey
				}
				if st.Actions.OnExpandStudio != nil {
					st.Actions.OnExpandStudio(key)
				}
			})
			components.Tooltip(expandBtn, "展开为主窗口精读")

			hideBtn := components.IconButton(lucide.X(), "收起至托盘", components.ButtonGhost).OnClick(func() {
				if st.Actions.OnHide != nil {
					st.Actions.OnHide()
				}
			})
			components.Tooltip(hideBtn, "收起至托盘", "Esc")
		})
	})
}

func (st *State) renderSearchTab(tok theme.Tokens) {
	// Single calm search bar supporting live query, hybrid semantic search, and pasted DOI/PMID/arXiv.
	searchBox := components.TextBox(st.Query, components.TextBoxOptions{
		Placeholder: "搜索文献、科研问题，或粘贴 DOI / PMID / arXiv…",
		Label:       "悬浮本速查输入框",
	})
	searchBox.Style(s.Width(s.Fill))
	searchBox.OnSubmit(func() {
		if st.Actions.OnSearch != nil {
			st.Actions.OnSearch(st.Query.Peek())
		}
	})

	// Live fetch progress indicator when paperforge-fetch is actively downloading/unlocking.
	ui.Dynamic(func() {
		status := strings.TrimSpace(st.FetchStatus.Get())
		if status == "" {
			return
		}
		t := theme.TrackedTokens()
		prog := st.FetchProgress.Get()
		craft.ElevationCard(t.Tokens).Style(
			motion.FloatingBarTransition(),
			s.Width(s.Fill),
			s.Padding(float32(t.Spacing8), float32(t.Spacing12)),
			s.Direction(s.Horizontal),
			s.Align(s.Center),
			s.Gap(float32(t.Spacing8)),
		).Children(func() {
			geo.ProgressRing(t.Tokens, prog, geo.WithProgressSize(float32(t.IconLg)))
			ui.Text(status).Style(
				s.FontSize(float32(t.TextData)),
				s.FontFeatures("tnum"),
				s.TextColor(t.Text),
				s.Grow(1),
				s.SingleLine(true),
				s.Ellipsis("…"),
			)
		})
	})

	// Non-intrusive quick-fetch action card when user pastes a DOI / PMID / arXiv ID.
	ui.Dynamic(func() {
		kind, id := engine.DetectPaperIdentifier(st.Query.Get())
		if kind == engine.IdentifierNone {
			return
		}
		t := theme.TrackedTokens()
		craft.ElevationCard(t.Tokens).Style(
			motion.FloatingBarTransition(),
			s.Width(s.Fill),
			s.Padding(float32(t.Spacing8), float32(t.Spacing12)),
			s.Direction(s.Horizontal),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(float32(t.Spacing8)),
		).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Text(fmt.Sprintf("已识别 %s · 可直接抓取全文", strings.ToUpper(string(kind)))).Style(
					s.FontSize(float32(t.TextMeta)),
					s.TextColor(t.TextMuted),
				)
				ui.Text(id).Style(
					s.FontSize(float32(t.TextData)),
					s.FontWeight(s.Medium),
					s.TextColor(t.Text),
					s.FontFeatures("tnum"),
					s.SingleLine(true),
					s.Ellipsis("…"),
				)
			})
			components.ButtonWith("获取全文", components.ButtonOptions{
				Variant:     components.ButtonPrimary,
				LeadingIcon: lucide.Download(),
			}).OnClick(func() {
				if st.Actions.OnQuickFetch != nil {
					st.Actions.OnQuickFetch(kind, id)
				}
			})
		})
	})

	// Evidence cards list.
	results := st.Results.Get()
	if len(results) == 0 {
		ui.Column().Style(
			s.Width(s.Fill),
			s.Padding(float32(tok.Spacing24), float32(tok.Spacing12)),
			s.Align(s.Center),
			s.Gap(float32(tok.Spacing8)),
		).Children(func() {
			craft.IconBox(tok.Tokens, lucide.BookOpen(), tok.TextMuted)
			ui.Text("输入关键词检索双语切片，或粘贴 DOI 秒抓全文").Style(
				s.FontSize(float32(tok.TextData)),
				s.TextColor(tok.TextMuted),
			)
		})
		return
	}

	hostLbl := st.HostLabel.Get()
	t := theme.TrackedTokens()
	for _, hit := range results {
		item := hit
		inBasket := st.IsInBasket(item.CiteKey)

		cardEl := craft.ElevationCard(t.Tokens).Style(
			s.Width(s.Fill),
			s.Padding(float32(t.Spacing12)),
			s.Gap(float32(t.Spacing8)),
		)

		// Safe-triangle right-click menu via AsterUI craft.ContextMenu (never raw components.ContextMenu).
		craft.ContextMenu(t.Tokens, cardEl, func(m *craft.Menu) {
			m.Item("复制 Markdown 引文").Icon(lucide.Copy()).OnClick(func() {
				if st.Actions.OnCopyCite != nil {
					st.Actions.OnCopyCite(item.CiteKey, companion.FormatMarkdown)
				}
			})
			m.Item("复制 LaTeX 引文").Icon(lucide.Copy()).OnClick(func() {
				if st.Actions.OnCopyCite != nil {
					st.Actions.OnCopyCite(item.CiteKey, companion.FormatLaTeX)
				}
			})
			m.Item("复制 BibTeX 条目").Icon(lucide.FileText()).OnClick(func() {
				if st.Actions.OnCopyCite != nil {
					st.Actions.OnCopyCite(item.CiteKey, companion.FormatBibTeX)
				}
			})
			m.Item("复制 paper:// 溯源链接").Icon(lucide.Link()).OnClick(func() {
				if st.Actions.OnCopyPaperURI != nil {
					st.Actions.OnCopyPaperURI(item.CiteKey)
				}
			})
			m.Separator()
			m.Item("在主窗口展开精读").Icon(lucide.Maximize2()).OnClick(func() {
				if st.Actions.OnExpandStudio != nil {
					st.Actions.OnExpandStudio(item.CiteKey)
				}
			})
		})

		cardEl.Children(func() {
			// Row 1: Title + Year (tabular numerals).
			ui.Row().Style(
				s.Width(s.Fill),
				s.Align(s.Start),
				s.Justify(s.SpaceBetween),
				s.Gap(float32(t.Spacing8)),
			).Children(func() {
				ui.ButtonBase().Label(item.Title).OnClick(func() {
					if st.Actions.OnSelectPaper != nil {
						st.Actions.OnSelectPaper(item.CiteKey)
					}
				}).Style(
					s.Grow(1),
					s.MinWidth(0),
					s.Justify(s.Start),
				).Children(func() {
					ui.Text(item.Title).Style(
						s.FontSize(float32(t.TextBody)),
						s.FontWeight(s.Semibold),
						s.TextColor(t.Text),
					)
				})
				if item.Year > 0 {
					ui.Text(strconv.Itoa(item.Year)).Style(
						s.FontSize(float32(t.TextMeta)),
						s.FontFeatures("tnum"),
						s.TextColor(t.TextMuted),
						s.NoShrink(true),
					)
				}
			})

			// Row 2: Author · Journal · Matched Section/Page.
			metaParts := make([]string, 0, 3)
			if item.AuthorsShort != "" {
				metaParts = append(metaParts, item.AuthorsShort)
			}
			if item.Journal != "" {
				metaParts = append(metaParts, item.Journal)
			}
			if item.MatchedPage > 0 {
				metaParts = append(metaParts, fmt.Sprintf("p.%d", item.MatchedPage))
			}
			if len(metaParts) > 0 {
				ui.Text(strings.Join(metaParts, " · ")).Style(
					s.FontSize(float32(t.TextMeta)),
					s.FontFeatures("tnum"),
					s.TextColor(t.TextMuted),
					s.SingleLine(true),
					s.Ellipsis("…"),
				)
			}

			// Row 3: Bilingual EN + ZH evidence slice (when translation.json exists).
			if item.Snippet != "" {
				ui.Text(item.Snippet).Style(
					s.FontSize(float32(t.TextData)),
					s.TextColor(t.Text),
				)
			}
			if item.SnippetZH != "" {
				ui.Row().Style(
					s.Width(s.Fill),
					s.Padding(float32(t.Spacing4), float32(t.Spacing8)),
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

			// Row 4: Horizontal extracted Figure thumbnail strip (click -> Darkroom Lightbox!).
			if len(item.MatchedFigures) > 0 {
				figs := item.MatchedFigures
				ui.Row().Style(
					s.Width(s.Fill),
					s.Gap(float32(t.Spacing8)),
					s.Align(s.Center),
				).Children(func() {
					thumbW := float32(t.Spacing48) + float32(t.Spacing32)
					thumbH := float32(t.Spacing48)
					for fi, f := range figs {
						fig := f
						figIdx := fi
						src := st.ImgCache.Load(firstNonEmptyPath(fig.ThumbPath, fig.FullPath))
						lbl := fig.Label
						if lbl == "" {
							lbl = fig.ID
						}
						thumbBtn := ui.ButtonBase().Label("放大查看 "+lbl).OnClick(func() {
							st.Lightbox.ShowAt(item.CiteKey, figs, figIdx)
						}).Style(
							motion.TactilePress(),
							s.Width(thumbW),
							s.Height(thumbH),
							s.Radius(t.InnerPanelRadius(t.Spacing4)),
							s.Background(t.RecessedWell),
							s.BorderWidth(1),
							s.BorderColor(t.Line2),
							s.Overflow(s.Clip),
							s.Align(s.Center),
							s.Justify(s.Center),
						)
						thumbBtn.Children(func() {
							if src != nil {
								ui.Image(func() ui.ImageSource { return src }).
									Fit(ui.Contain).
									Style(s.Width(s.Fill), s.Height(s.Fill))
							} else {
								ui.Text(lbl).Style(
									s.FontSize(float32(t.TextMeta)),
									s.TextColor(t.TextMuted),
									s.SingleLine(true),
								)
							}
						})
					}
				})
			}

			// Row 5: Strictly 2 direct actions + 1 basket toggle icon.
			ui.Row().Style(
				s.Width(s.Fill),
				s.Align(s.Center),
				s.Justify(s.SpaceBetween),
				s.Gap(float32(t.Spacing8)),
			).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(float32(t.Spacing8))).Children(func() {
					components.ButtonWith("复制引文", components.ButtonOptions{
						Variant:     components.ButtonOutline,
						LeadingIcon: lucide.Copy(),
					}).OnClick(func() {
						if st.Actions.OnCopyCite != nil {
							st.Actions.OnCopyCite(item.CiteKey, companion.FormatMarkdown)
						}
					})
					components.ButtonWith(hostLbl, components.ButtonOptions{
						Variant:     components.ButtonPrimary,
						LeadingIcon: lucide.ArrowDownToLine(),
					}).OnClick(func() {
						if st.Actions.OnInsertCite != nil {
							st.Actions.OnInsertCite(item.CiteKey)
						}
					})
				})

				bIcon := lucide.Quote()
				bTip := "收进本篇引文篮"
				bVar := components.ButtonGhost
				if inBasket {
					bIcon = lucide.Check()
					bTip = "已收进引文篮"
					bVar = components.ButtonSecondary
				}
				addBtn := components.IconButton(bIcon, bTip, bVar).OnClick(func() {
					if inBasket {
						if st.Actions.OnRemoveBasket != nil {
							st.Actions.OnRemoveBasket(item.CiteKey)
						}
					} else if st.Actions.OnAddToBasket != nil {
						st.Actions.OnAddToBasket(item.CiteKey)
					}
				})
				components.Tooltip(addBtn, bTip)
			})
		})
	}
}

func (st *State) renderPaperTab(tok theme.Tokens) {
	card := st.ActiveCard.Get()
	if card == nil {
		ui.Column().Style(
			s.Width(s.Fill),
			s.Padding(float32(tok.Spacing24), float32(tok.Spacing12)),
			s.Align(s.Center),
			s.Gap(float32(tok.Spacing8)),
		).Children(func() {
			craft.IconBox(tok.Tokens, lucide.FileText(), tok.TextMuted)
			ui.Text("在速查页点选文献，或在 AsterLab 点击引文即可展开 6 维记忆与图表").Style(
				s.FontSize(float32(tok.TextData)),
				s.TextColor(tok.TextMuted),
			)
		})
		return
	}

	t := theme.TrackedTokens()
	inBasket := st.IsInBasket(card.CiteKey)
	hostLbl := st.HostLabel.Get()

	ui.Column().Style(s.Width(s.Fill), s.Gap(float32(t.Spacing12))).Children(func() {
		// Title + bibliometric strip (tabular numerals, zero noisy boxes).
		ui.Column().Style(s.Width(s.Fill), s.Gap(float32(t.Spacing4))).Children(func() {
			ui.Text(card.Title).Style(
				s.FontSize(float32(t.TextBody)),
				s.FontWeight(s.Bold),
				s.TextColor(t.Text),
			)
			metaParts := make([]string, 0, 4)
			if len(card.Authors) > 0 {
				if len(card.Authors) > 3 {
					metaParts = append(metaParts, card.Authors[0]+" et al.")
				} else {
					metaParts = append(metaParts, strings.Join(card.Authors, ", "))
				}
			}
			if card.Year > 0 {
				metaParts = append(metaParts, strconv.Itoa(card.Year))
			}
			if card.Venue != "" {
				metaParts = append(metaParts, card.Venue)
			}
			if card.ImpactFactor > 0 {
				ifStr := fmt.Sprintf("IF %.1f", card.ImpactFactor)
				if card.JournalPartition != "" {
					ifStr += " · " + card.JournalPartition
				}
				metaParts = append(metaParts, ifStr)
			}
			ui.Text(strings.Join(metaParts, " · ")).Style(
				s.FontSize(float32(t.TextMeta)),
				s.FontFeatures("tnum"),
				s.TextColor(t.TextMuted),
			)
		})

		// Compact primary action strip.
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(float32(t.Spacing8))).Children(func() {
			components.ButtonWith(hostLbl, components.ButtonOptions{
				Variant:     components.ButtonPrimary,
				LeadingIcon: lucide.ArrowDownToLine(),
			}).OnClick(func() {
				if st.Actions.OnInsertCite != nil {
					st.Actions.OnInsertCite(card.CiteKey)
				}
			})
			basketText := "加入引文篮"
			if inBasket {
				basketText = "已在引文篮"
			}
			components.ButtonWith(basketText, components.ButtonOptions{
				Variant:     components.ButtonOutline,
				LeadingIcon: lucide.Quote(),
			}).OnClick(func() {
				if !inBasket && st.Actions.OnAddToBasket != nil {
					st.Actions.OnAddToBasket(card.CiteKey)
				}
			})
			components.IconButton(lucide.Maximize2(), "主窗口精读", components.ButtonGhost).OnClick(func() {
				if st.Actions.OnExpandStudio != nil {
					st.Actions.OnExpandStudio(card.CiteKey)
				}
			})
		})

		components.HairlineDivider()

		// 6D Research Memory facets (empty facets stay hidden).
		facetOrder := []struct{ slug, label string }{
			{"overview", "核心结论"},
			{"idea_logic", "研究思路"},
			{"methods_params", "关键方法与参数"},
			{"research_craft", "实验与图表工艺"},
			{"critique_limits", "局限与批注"},
			{"my_connection", "与本课题关联"},
		}
		for _, f := range facetOrder {
			content := strings.TrimSpace(card.Summary6D[f.slug])
			if content == "" {
				continue
			}
			ui.Column().Style(s.Width(s.Fill), s.Gap(float32(t.Spacing4))).Children(func() {
				ui.Text(f.label).Style(
					s.FontSize(float32(t.TextMeta)),
					s.FontWeight(s.Semibold),
					s.TextColor(t.TextMuted),
				)
				ui.Text(content).Style(
					s.FontSize(float32(t.TextData)),
					s.TextColor(t.Text),
				)
			})
		}

		// Extracted quantitative method parameters table (tabular numerals + 1 space before unit).
		if len(card.MethodParams) > 0 {
			components.HairlineDivider()
			ui.Text("关键方法参数").Style(
				s.FontSize(float32(t.TextMeta)),
				s.FontWeight(s.Semibold),
				s.TextColor(t.TextMuted),
			)
			ui.Column().Style(
				s.Width(s.Fill),
				s.Radius(float32(t.ControlRadius)),
				s.Background(t.RecessedWell),
				s.Padding(float32(t.Spacing8), float32(t.Spacing12)),
				s.Gap(float32(t.Spacing4)),
			).Children(func() {
				for _, mp := range card.MethodParams {
					val := mp.Value
					if mp.Unit != "" {
						val += " " + mp.Unit
					}
					if mp.Page > 0 {
						val += fmt.Sprintf("  (p.%d)", mp.Page)
					}
					ui.Row().Style(
						s.Width(s.Fill),
						s.Justify(s.SpaceBetween),
						s.Align(s.Center),
					).Children(func() {
						ui.Text(mp.Name).Style(s.FontSize(float32(t.TextData)), s.TextColor(t.TextMuted))
						ui.Text(val).Style(
							s.FontSize(float32(t.TextData)),
							s.FontFeatures("tnum"),
							s.FontWeight(s.Medium),
							s.TextColor(t.Text),
						)
					})
				}
			})
		}

		// Extracted Figures & Tables visual flow (click -> Darkroom Lightbox, right-click -> ContextMenu).
		if len(card.Figures) > 0 {
			components.HairlineDivider()
			ui.Text(fmt.Sprintf("拆出图表（%d）", len(card.Figures))).Style(
				s.FontSize(float32(t.TextMeta)),
				s.FontWeight(s.Semibold),
				s.FontFeatures("tnum"),
				s.TextColor(t.TextMuted),
			)
			figs := card.Figures
			for idx, f := range figs {
				fig := f
				figIdx := idx
				lbl := fig.Label
				if lbl == "" {
					lbl = fig.ID
				}
				if fig.Page > 0 {
					lbl = fmt.Sprintf("%s · 第 %d 页", lbl, fig.Page)
				}
				src := st.ImgCache.Load(firstNonEmptyPath(fig.ThumbPath, fig.FullPath))

				figCard := craft.ElevationCard(t.Tokens).Style(
					s.Width(s.Fill),
					s.Padding(float32(t.Spacing8)),
					s.Gap(float32(t.Spacing8)),
				)
				craft.ContextMenu(t.Tokens, figCard, func(m *craft.Menu) {
					m.Item("高清灯箱放大查看").Icon(lucide.ZoomIn()).OnClick(func() {
						st.Lightbox.ShowAt(card.CiteKey, figs, figIdx)
					})
					m.Item("插入图卡至宿主").Icon(lucide.ArrowDownToLine()).OnClick(func() {
						if st.Actions.OnInsertFigure != nil {
							st.Actions.OnInsertFigure(card.CiteKey, fig)
						}
					})
					m.Item("复制图注与来源").Icon(lucide.Copy()).OnClick(func() {
						if st.Actions.OnCopyFigure != nil {
							st.Actions.OnCopyFigure(card.CiteKey, fig)
						}
					})
				})

				figCard.Children(func() {
					if src != nil {
						imgBtn := ui.ButtonBase().Label("放大 "+lbl).OnClick(func() {
							st.Lightbox.ShowAt(card.CiteKey, figs, figIdx)
						}).Style(
							s.Width(s.Fill),
							s.Height(float32(t.Spacing48)*2+float32(t.Spacing32)),
							s.Radius(t.InnerPanelRadius(t.Spacing8)),
							s.Background(t.RecessedWell),
							s.Overflow(s.Clip),
							s.Align(s.Center),
							s.Justify(s.Center),
						)
						imgBtn.Children(func() {
							ui.Image(func() ui.ImageSource { return src }).
								Fit(ui.Contain).
								Style(s.Width(s.Fill), s.Height(s.Fill))
						})
					}
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(float32(t.Spacing8))).Children(func() {
						ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
							ui.Text(lbl).Style(
								s.FontSize(float32(t.TextData)),
								s.FontWeight(s.Medium),
								s.FontFeatures("tnum"),
								s.TextColor(t.Text),
								s.SingleLine(true),
							)
							if fig.Caption != "" {
								ui.Text(fig.Caption).Style(
									s.FontSize(float32(t.TextMeta)),
									s.TextColor(t.TextMuted),
									s.SingleLine(true),
									s.Ellipsis("…"),
								)
							}
						})
						ui.Row().Style(s.Align(s.Center), s.Gap(float32(t.Spacing4)), s.NoShrink(true)).Children(func() {
							components.IconButton(lucide.ZoomIn(), "灯箱放大", components.ButtonGhost).OnClick(func() {
								st.Lightbox.ShowAt(card.CiteKey, figs, figIdx)
							})
							components.IconButton(lucide.ArrowDownToLine(), "插入图卡至宿主", components.ButtonGhost).OnClick(func() {
								if st.Actions.OnInsertFigure != nil {
									st.Actions.OnInsertFigure(card.CiteKey, fig)
								}
							})
						})
					})
				})
			}
		}

		// Semantically related papers (paperforge-embed relations).
		if rels := st.Related.Get(); len(rels) > 0 {
			components.HairlineDivider()
			ui.Text("相似文献延伸").Style(
				s.FontSize(float32(t.TextMeta)),
				s.FontWeight(s.Semibold),
				s.TextColor(t.TextMuted),
			)
			for _, rel := range rels {
				r := rel
				key := r.EffectiveCiteKey()
				craft.ListItem(t.Tokens, craft.ListItemOptions{
					Title:    r.Title,
					Subtitle: fmt.Sprintf("%d · %s", r.Year, r.Journal),
					Compact:  true,
					OnClick: func() {
						if st.Actions.OnSelectPaper != nil {
							st.Actions.OnSelectPaper(key)
						}
					},
				})
			}
		}
	})
}

func (st *State) renderBasketTab(tok theme.Tokens) {
	t := theme.TrackedTokens()
	items := st.BasketItems.Get()

	ui.Row().Style(
		s.Width(s.Fill),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
	).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(float32(t.Spacing8))).Children(func() {
			ui.Text("课题引文篮 · "+st.BasketProj.Get()).Style(
				s.FontSize(float32(t.TextMeta)),
				s.FontWeight(s.Semibold),
				s.TextColor(t.TextMuted),
			)
			if len(items) > 0 {
				components.Badge(fmt.Sprintf("%d 篇", len(items)))
			}
		})
		if len(items) > 0 {
			components.Button("清空", components.ButtonGhost).OnClick(func() {
				if st.Actions.OnClearBasket != nil {
					st.Actions.OnClearBasket()
				}
			})
		}
	})

	if len(items) == 0 {
		ui.Column().Style(
			s.Width(s.Fill),
			s.Padding(float32(tok.Spacing24), float32(tok.Spacing12)),
			s.Align(s.Center),
			s.Gap(float32(tok.Spacing8)),
		).Children(func() {
			craft.IconBox(tok.Tokens, lucide.Quote(), tok.TextMuted)
			ui.Text("写作期间顺手将用到的文献收进引文篮，文末一键导出参考文献表").Style(
				s.FontSize(float32(tok.TextData)),
				s.TextColor(tok.TextMuted),
			)
		})
		return
	}

	for i, c := range items {
		card := c
		idx := i
		craft.ListItem(t.Tokens, craft.ListItemOptions{
			Title:    fmt.Sprintf("%d. %s", idx+1, card.Title),
			Subtitle: fmt.Sprintf("%s · %d · %s", card.CiteKey, card.Year, card.Venue),
			OnClick: func() {
				if st.Actions.OnSelectPaper != nil {
					st.Actions.OnSelectPaper(card.CiteKey)
				}
			},
			HoverEndSlot: func() {
				if idx > 0 {
					components.IconButton(lucide.ArrowUp(), "上移", components.ButtonGhost).OnClick(func() {
						if st.Actions.OnMoveBasket != nil {
							st.Actions.OnMoveBasket(card.CiteKey, -1)
						}
					})
				}
				if idx < len(items)-1 {
					components.IconButton(lucide.ArrowDown(), "下移", components.ButtonGhost).OnClick(func() {
						if st.Actions.OnMoveBasket != nil {
							st.Actions.OnMoveBasket(card.CiteKey, 1)
						}
					})
				}
				components.IconButton(lucide.X(), "移出引文篮", components.ButtonGhost).OnClick(func() {
					if st.Actions.OnRemoveBasket != nil {
						st.Actions.OnRemoveBasket(card.CiteKey)
					}
				})
			},
		})
	}

	components.HairlineDivider()

	// Format selector + live preview toggle + single Primary CTA.
	ui.Row().Style(
		s.Width(s.Fill),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Gap(float32(t.Spacing8)),
	).Children(func() {
		geo.SegmentIconBar(t.Tokens, st.ExportStyle, []geo.SegmentIconOption[string]{
			{Value: "bibtex", Icon: lucide.FileText(), Label: "BibTeX", Short: "BibTeX"},
			{Value: "ris", Icon: lucide.Layers(), Label: "RIS", Short: "RIS"},
			{Value: "nature", Icon: lucide.Quote(), Label: "Nature", Short: "Nature"},
		}, geo.WithSegmentMode(geo.ModeAlwaysLabel))

		components.Button("一键导出", components.ButtonPrimary).OnClick(func() {
			if st.Actions.OnExportBasket != nil {
				st.Actions.OnExportBasket(st.ExportStyle.Peek())
			}
		})
	})

	// Optional live bibliography preview well.
	ui.Row().Style(s.Width(s.Fill), s.Justify(s.Start)).Children(func() {
		lbl := "预览导出文本"
		if st.ShowPreview.Get() {
			lbl = "收起预览"
		}
		components.Button(lbl, components.ButtonGhost).OnClick(func() {
			st.ShowPreview.Set(!st.ShowPreview.Peek())
		})
	})

	ui.Show(st.ShowPreview, func() {
		preview := companion.ExportBibliography(items, st.ExportStyle.Get())
		ui.Column().Style(
			s.Width(s.Fill),
			s.Padding(float32(t.Spacing8), float32(t.Spacing12)),
			s.Radius(float32(t.ControlRadius)),
			s.Background(t.RecessedWell),
			s.BorderWidth(1),
			s.BorderColor(t.Line1),
		).Children(func() {
			ui.Text(preview).Style(
				s.FontSize(float32(t.TextMeta)),
				s.FontFeatures("tnum"),
				s.TextColor(t.TextMuted),
			)
		})
	})
}

func (st *State) renderStatusStrip(tok theme.Tokens) {
	ui.Row().Style(
		s.Width(s.Fill),
		s.Height(float32(tok.RowHeight)),
		s.Padding(0, float32(tok.Spacing12)),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Gap(float32(tok.Spacing8)),
		s.NoShrink(true),
	).Children(func() {
		ui.Dynamic(func() {
			t := theme.TrackedTokens()
			conn := st.HostConnected.Get()
			hostName := st.HostName.Get()
			engText := st.EngineStatus.Get()

			state := geo.StatusPlanned
			label := engText
			if conn && hostName != "" {
				state = geo.StatusDone
				label = "AsterLink · 已连 " + hostName + " · " + engText
			}
			ui.Row().Style(s.Align(s.Center), s.Gap(float32(t.Spacing4)), s.MinWidth(0)).Children(func() {
				geo.StatusGlyph(t.Tokens, state, geo.WithStatusSize(float32(t.Spacing8)))
				ui.Text(label).Style(
					s.FontSize(float32(t.TextMeta)),
					s.FontFeatures("tnum"),
					s.TextColor(t.TextMuted),
					s.SingleLine(true),
					s.Ellipsis("…"),
				)
			})
		})

		ui.Dynamic(func() {
			t := theme.TrackedTokens()
			ico := lucide.Moon()
			tip := "切换外观主题"
			if t.Dark {
				ico = lucide.Sun()
			}
			btn := components.IconButton(ico, tip, components.ButtonGhost).OnClick(func() {
				if st.Actions.OnCycleTheme != nil {
					st.Actions.OnCycleTheme()
				}
			})
			components.Tooltip(btn, tip)
		})
	})
}

func firstNonEmptyPath(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
