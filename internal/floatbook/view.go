// Package floatbook implements Form 1 of PaperForge Desktop: the Style A
// Floating Companion Notebook (modeled on AsterLab's twin-ring Steno Pad) with
// strictly 3 minimal tabs (速查 / 当前文献 / 引文篮) and 3 top-right icons.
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
	"github.com/LLLin000/AsterUI/tokens"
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
	OnCopyCite     func(citeKey string)
	OnAddToBasket  func(citeKey string)
	OnRemoveBasket func(citeKey string)
	OnExportBasket func(style string)
	OnTogglePin    func(pinned bool)
	OnExpandStudio func(citeKey string)
	OnHide         func()
}

// State holds reactive Signals for the Floating Companion Notebook.
// All mutations from background goroutines MUST be marshaled via mygo.RunOnMain.
type State struct {
	ActiveTab    *ui.Signal[companion.TabID]
	Pinned       *ui.Signal[bool]
	Docked       *ui.Signal[bool]
	HostLabel    *ui.Signal[string]
	Query        *ui.Signal[string]
	Results      *ui.Signal[[]engine.CiteSuggestion]
	ActiveCard   *ui.Signal[*engine.PaperCard]
	BasketProj   *ui.Signal[string]
	BasketItems  *ui.Signal[[]engine.PaperCard]
	ExportStyle  *ui.Signal[string]
	EngineStatus *ui.Signal[string]
	Layers       uikit.LayerStack
	Actions      Actions
}

// NewState initializes a ready-to-render Floating Companion Notebook state.
func NewState(actions Actions) *State {
	return &State{
		ActiveTab:    ui.NewSignal(companion.TabSearch),
		Pinned:       ui.NewSignal(false),
		Docked:       ui.NewSignal(false),
		HostLabel:    ui.NewSignal("插入宿主"),
		Query:        ui.NewSignal(""),
		Results:      ui.NewSignalFunc[[]engine.CiteSuggestion](nil, nil),
		ActiveCard:   ui.NewSignal[*engine.PaperCard](nil),
		BasketProj:   ui.NewSignal("默认课题"),
		BasketItems:  ui.NewSignalFunc[[]engine.PaperCard](nil, nil),
		ExportStyle:  ui.NewSignal("bibtex"),
		EngineStatus: ui.NewSignal("已就绪"),
		Actions:      actions,
	}
}

// View renders the Style A Floating Companion Notebook with zero literal design tokens.
func (st *State) View() {
	tok := theme.PeekTokens()

	st.Layers.BeginFrame()
	st.Layers.Register("float-hide", true, func() {
		if st.Actions.OnHide != nil {
			st.Actions.OnHide()
		}
	})
	st.Layers.Register("search-clear", strings.TrimSpace(st.Query.Get()) != "", func() {
		st.Query.Set("")
		if st.Actions.OnSearch != nil {
			st.Actions.OnSearch("")
		}
	})
	st.Layers.BindEscape()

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
		// Left: 3 minimal tabs using AsterUI's locked 28px SegmentIconBar.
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
				if card := st.ActiveCard.Get(); card != nil {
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
	// Single calm search bar supporting natural language, fuzzy title/author, and pasted DOI/PMID/arXiv.
	searchBox := components.TextBox(st.Query, components.TextBoxOptions{
		Placeholder: "搜索文献、科研问题，或粘贴 DOI / PMID / arXiv…",
		Label:       "悬浮本速查输入框",
	})
	searchBox.Style(s.Width(s.Fill))
	searchBox.OnSubmit(func() {
		if st.Actions.OnSearch != nil {
			st.Actions.OnSearch(st.Query.Get())
		}
	})

	// Non-intrusive quick-fetch pill when user pastes a DOI / PMID / arXiv ID.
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
				ui.Text(fmt.Sprintf("已识别 %s", strings.ToUpper(string(kind)))).Style(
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
			components.Button("获取全文", components.ButtonPrimary).OnClick(func() {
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
			ui.Text("输入关键词检索，或直接粘贴 DOI 获取全文").Style(
				s.FontSize(float32(tok.TextData)),
				s.TextColor(tok.TextMuted),
			)
		})
		return
	}

	hostLbl := st.HostLabel.Get()
	for _, hit := range results {
		item := hit
		t := theme.TrackedTokens()
		craft.ElevationCard(t.Tokens).Style(
			s.Width(s.Fill),
			s.Padding(float32(t.Spacing12)),
			s.Gap(float32(t.Spacing8)),
		).Children(func() {
			// Title + tabular year/journal metadata.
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

			metaParts := make([]string, 0, 2)
			if item.AuthorsShort != "" {
				metaParts = append(metaParts, item.AuthorsShort)
			}
			if item.Journal != "" {
				metaParts = append(metaParts, item.Journal)
			}
			if len(metaParts) > 0 {
				ui.Text(strings.Join(metaParts, " · ")).Style(
					s.FontSize(float32(t.TextMeta)),
					s.TextColor(t.TextMuted),
					s.SingleLine(true),
					s.Ellipsis("…"),
				)
			}

			if item.Snippet != "" {
				ui.Text(item.Snippet).Style(
					s.FontSize(float32(t.TextData)),
					s.TextColor(t.TextMuted),
				)
			}

			// Bottom card actions: strictly 2 direct actions + 1 basket icon.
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
							st.Actions.OnCopyCite(item.CiteKey)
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
				addBtn := components.IconButton(lucide.Quote(), "收进引文篮", components.ButtonGhost).OnClick(func() {
					if st.Actions.OnAddToBasket != nil {
						st.Actions.OnAddToBasket(item.CiteKey)
					}
				})
				components.Tooltip(addBtn, "收进本篇引文篮")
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
	ui.Column().Style(s.Width(s.Fill), s.Gap(float32(t.Spacing12))).Children(func() {
		ui.Text(card.Title).Style(
			s.FontSize(float32(t.TextBody)),
			s.FontWeight(s.Bold),
			s.TextColor(t.Text),
		)

		meta := fmt.Sprintf("%s · %d · %s", strings.Join(card.Authors, ", "), card.Year, card.Venue)
		ui.Text(meta).Style(
			s.FontSize(float32(t.TextMeta)),
			s.FontFeatures("tnum"),
			s.TextColor(t.TextMuted),
		)

		components.HairlineDivider()

		// 6D Research Memory facets (empty facets stay hidden to prevent visual clutter).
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

		// Method parameters table (tabular numerals, space before units).
		if len(card.MethodParams) > 0 {
			components.HairlineDivider()
			ui.Text("提取方法参数").Style(
				s.FontSize(float32(t.TextMeta)),
				s.FontWeight(s.Semibold),
				s.TextColor(t.TextMuted),
			)
			for _, mp := range card.MethodParams {
				val := mp.Value
				if mp.Unit != "" {
					val += " " + mp.Unit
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
		}

		// Extracted Figures summary strip.
		if len(card.Figures) > 0 {
			components.HairlineDivider()
			ui.Text(fmt.Sprintf("已拆出图表（%d）", len(card.Figures))).Style(
				s.FontSize(float32(t.TextMeta)),
				s.FontWeight(s.Semibold),
				s.FontFeatures("tnum"),
				s.TextColor(t.TextMuted),
			)
			for _, fig := range card.Figures {
				lbl := fig.Label
				if lbl == "" {
					lbl = fig.ID
				}
				craft.ListItem(t.Tokens, craft.ListItemOptions{
					Title:    lbl,
					Subtitle: fig.Caption,
					StartSlot: func() {
						craft.IconBox(t.Tokens, lucide.Image(), t.TextMuted)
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
		ui.Text("课题引文篮 · "+st.BasketProj.Get()).Style(
			s.FontSize(float32(t.TextMeta)),
			s.FontWeight(s.Semibold),
			s.TextColor(t.TextMuted),
		)
		if len(items) > 0 {
			components.Badge(fmt.Sprintf("%d 篇", len(items)))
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

	for _, c := range items {
		card := c
		craft.ListItem(t.Tokens, craft.ListItemOptions{
			Title:    card.Title,
			Subtitle: fmt.Sprintf("%s · %d · %s", card.CiteKey, card.Year, card.Venue),
			HoverEndSlot: func() {
				components.IconButton(lucide.X(), "移出引文篮", components.ButtonGhost).OnClick(func() {
					if st.Actions.OnRemoveBasket != nil {
						st.Actions.OnRemoveBasket(card.CiteKey)
					}
				})
			},
		})
	}

	components.HairlineDivider()

	// Format selector + single Primary CTA.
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
				st.Actions.OnExportBasket(st.ExportStyle.Get())
			}
		})
	})
}

// Keep tokens import explicitly referenced for future craft extensions.
var _ = tokens.PresetPaper
