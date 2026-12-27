// Package studio implements Form 2 of PaperForge Desktop: the Full Reading &
// Synthesis Studio following AsterLab's 3-column floating rounded islands layout
// (40px frameless rail + 224px navigation island + Z1 reading canvas + on-demand SidePeek).
package studio

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/craft"
	"github.com/LLLin000/AsterUI/geo"
	"github.com/LLLin000/AsterUI/icons/lucide"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/LLLin000/PaperForge-Desktop/internal/engine"
	"github.com/LLLin000/PaperForge-Desktop/internal/theme"
	"github.com/LLLin000/PaperForge-Desktop/internal/uikit"
)

// ReadingMode selects one of the 3 clean reading views in the center island.
type ReadingMode string

const (
	ModeStructured ReadingMode = "structured" // PaperForge-ocr Z1 paper-direct reading
	ModeDualPDF    ReadingMode = "dual_pdf"   // Source + Translated PDF dual column
	ModeGallery    ReadingMode = "gallery"    // Native paper Figure & Table gallery
)

// Actions wires Main Studio events to the desktop host application.
type Actions struct {
	OnSelectPaper     func(citeKey string)
	OnSummonFloatBook func()
	OnSyncZotero      func()
}

// State holds reactive Signals for the Full Reading & Synthesis Studio window.
type State struct {
	WorkspaceLabel *ui.Signal[string]
	Papers         *ui.Signal[[]engine.PaperSummary]
	SelectedKey    *ui.Signal[string]
	ActiveCard     *ui.Signal[*engine.PaperCard]
	ReadingMode    *ui.Signal[ReadingMode]
	MemoryOpen     *ui.Signal[bool]
	Layers         uikit.LayerStack
	Actions        Actions
}

// NewState creates a ready-to-render Studio window state.
func NewState(actions Actions) *State {
	return &State{
		WorkspaceLabel: ui.NewSignal("独立文献库"),
		Papers:         ui.NewSignalFunc[[]engine.PaperSummary](nil, nil),
		SelectedKey:    ui.NewSignal(""),
		ActiveCard:     ui.NewSignal[*engine.PaperCard](nil),
		ReadingMode:    ui.NewSignal(ModeStructured),
		MemoryOpen:     ui.NewSignal(false),
		Actions:        actions,
	}
}

// View renders the Main Studio using AsterLab's desktop 3-column floating islands.
func (st *State) View() {
	tok := theme.PeekTokens()

	st.Layers.BeginFrame()
	st.Layers.Register("studio-memory-peek", st.MemoryOpen.Get(), func() {
		st.MemoryOpen.Set(false)
	})
	st.Layers.BindEscape()

	ui.Row().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Overflow(s.Clip),
		theme.DynamicStyle(func(t theme.Tokens) s.Attr {
			return s.Background(t.RailBackground)
		}),
	).Children(func() {
		// 1. Frameless 40px left icon rail (exact AsterLab rhythm).
		st.renderLeftRail(tok)

		// 2. Floating rounded islands separated by 8px desktop gutter.
		ui.Row().Style(
			s.Grow(1),
			s.MinWidth(0),
			s.Height(s.Fill),
			s.Padding(float32(tok.Spacing8)),
			s.Gap(float32(tok.Spacing8)),
		).Children(func() {
			st.renderNavigationIsland(tok)
			st.renderReadingIsland(tok)
		})

		// 3. On-demand 6D Memory & Relations SidePeek drawer (collapsed by default).
		ui.Dynamic(func() {
			t := theme.TrackedTokens()
			craft.SidePeek(t.Tokens, st.MemoryOpen, craft.SidePeekOptions{
				Title:    "6 维研究记忆与关联",
				Subtitle: st.WorkspaceLabel.Get(),
				Icon:     lucide.BookOpen(),
			}, func() {
				st.renderMemoryDrawerBody(t)
			})
		})

		// Unified Obsidian-Calm translucent notice viewport.
		components.Toasts()
	})
}

func (st *State) renderLeftRail(tok theme.Tokens) {
	railWidth := float32(tok.Spacing32) + float32(tok.Spacing8)
	ui.Column().Style(
		s.Width(railWidth),
		s.Height(s.Fill),
		s.Padding(float32(tok.Spacing12), 0),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.NoShrink(true),
	).Children(func() {
		ui.Column().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing8))).Children(func() {
			libBtn := components.IconButton(lucide.Folder(), "文献库", components.ButtonGhost)
			components.Tooltip(libBtn, "文献库")

			floatBtn := components.IconButton(lucide.BookOpen(), "唤出悬浮文献本", components.ButtonGhost).OnClick(func() {
				if st.Actions.OnSummonFloatBook != nil {
					st.Actions.OnSummonFloatBook()
				}
			})
			components.Tooltip(floatBtn, "唤出悬浮文献本", "Alt+Shift+P")

			syncBtn := components.IconButton(lucide.RefreshCw(), "同步 Zotero", components.ButtonGhost).OnClick(func() {
				if st.Actions.OnSyncZotero != nil {
					st.Actions.OnSyncZotero()
				}
			})
			components.Tooltip(syncBtn, "同步 Zotero 文献库")
		})

		settingsBtn := components.IconButton(lucide.Settings(), "设置", components.ButtonGhost)
		components.Tooltip(settingsBtn, "工作区与引擎设置")
	})
}

func (st *State) renderNavigationIsland(tok theme.Tokens) {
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
		ui.Row().Style(
			s.Width(s.Fill),
			s.Padding(float32(tok.Spacing12)),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
		).Children(func() {
			ui.Text(st.WorkspaceLabel).Style(
				theme.DynamicStyle(func(t theme.Tokens) s.Attr {
					return s.Of(
						s.FontSize(float32(t.TextSection)),
						s.FontWeight(s.Semibold),
						s.TextColor(t.Text),
					)
				}),
			)
		})
		components.HairlineDivider()

		ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Column().Style(
				s.Width(s.Fill),
				s.Padding(float32(tok.Spacing8)),
				s.Gap(float32(tok.Spacing4)),
			).Children(func() {
				ui.Dynamic(func() {
					t := theme.TrackedTokens()
					papers := st.Papers.Get()
					selected := st.SelectedKey.Get()
					if len(papers) == 0 {
						ui.Text("暂无已同步文献").Style(
							s.Padding(float32(t.Spacing12)),
							s.FontSize(float32(t.TextData)),
							s.TextColor(t.TextMuted),
						)
						return
					}
					for _, p := range papers {
						paper := p
						key := paper.EffectiveCiteKey()
						sub := paper.Journal
						if paper.Year > 0 {
							if sub != "" {
								sub = strconv.Itoa(paper.Year) + " · " + sub
							} else {
								sub = strconv.Itoa(paper.Year)
							}
						}
						craft.ListItem(t.Tokens, craft.ListItemOptions{
							Title:    paper.Title,
							Subtitle: sub,
							Selected: selected == key,
							OnClick: func() {
								st.SelectedKey.Set(key)
								if st.Actions.OnSelectPaper != nil {
									st.Actions.OnSelectPaper(key)
								}
							},
						})
					}
				})
			})
		})
	})
}

func (st *State) renderReadingIsland(tok theme.Tokens) {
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
		// 44px top header bar with centered 28px 3-mode capsule.
		ui.Row().Style(
			s.Width(s.Fill),
			s.Padding(float32(tok.Spacing8), float32(tok.Spacing16)),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.NoShrink(true),
		).Children(func() {
			ui.Text("PaperForge 精读工作台").Style(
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
				geo.SegmentIconBar(t.Tokens, st.ReadingMode, []geo.SegmentIconOption[ReadingMode]{
					{Value: ModeStructured, Icon: lucide.FileText(), Label: "结构化精读", Short: "精读"},
					{Value: ModeDualPDF, Icon: lucide.Layers(), Label: "原/译双栏", Short: "双栏"},
					{Value: ModeGallery, Icon: lucide.Image(), Label: "图表画廊", Short: "图表"},
				}, geo.WithSegmentLabel("阅读视图切换"))
			})

			components.Button("研究记忆", components.ButtonOutline).OnClick(func() {
				st.MemoryOpen.Set(!st.MemoryOpen.Get())
			})
		})

		components.HairlineDivider()

		// Z1 zero-indent pure-paper reading surface.
		ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Column().Style(
				s.Width(s.Fill),
				s.Padding(float32(tok.Spacing24), float32(tok.Spacing32)),
				s.Gap(float32(tok.Spacing16)),
			).Children(func() {
				ui.Dynamic(func() {
					t := theme.TrackedTokens()
					card := st.ActiveCard.Get()
					if card == nil {
						ui.Text("从左侧文献库选择一篇论文开始精读，或按 Alt+Shift+P 唤出悬浮文献笔记本").Style(
							s.FontSize(float32(t.TextProse)),
							s.TextColor(t.TextMuted),
						)
						return
					}
					ui.Text(card.Title).Style(
						s.FontSize(float32(t.TextPage)),
						s.FontWeight(s.Bold),
						s.TextColor(t.Text),
					)
					ui.Text(fmt.Sprintf("%s · %d · %s", strings.Join(card.Authors, ", "), card.Year, card.Venue)).Style(
						s.FontSize(float32(t.TextData)),
						s.FontFeatures("tnum"),
						s.TextColor(t.TextMuted),
					)
					switch st.ReadingMode.Get() {
					case ModeDualPDF:
						ui.Text("原版 / 译版 PDF 双栏瓦片视图（Phase 2 接入 libpdfium 二进制瓦片与 translation.json 坐标映射）").Style(
							s.FontSize(float32(t.TextProse)),
							s.TextColor(t.TextMuted),
						)
					case ModeGallery:
						ui.Text(fmt.Sprintf("原生纸面图表画廊（共 %d 项拆出图表，继承当前纸面背景）", len(card.Figures))).Style(
							s.FontSize(float32(t.TextProse)),
							s.FontFeatures("tnum"),
							s.TextColor(t.TextMuted),
						)
					default:
						if ov := strings.TrimSpace(card.Summary6D["overview"]); ov != "" {
							ui.Text(ov).Style(
								s.FontSize(float32(t.TextProse)),
								s.TextColor(t.Text),
							)
						}
					}
				})
			})
		})
	})
}

func (st *State) renderMemoryDrawerBody(t theme.Tokens) {
	card := st.ActiveCard.Get()
	if card == nil {
		ui.Text("当前未选中论文").Style(
			s.FontSize(float32(t.TextData)),
			s.TextColor(t.TextMuted),
		)
		return
	}
	for k, v := range card.Summary6D {
		if strings.TrimSpace(v) == "" {
			continue
		}
		ui.Column().Style(s.Width(s.Fill), s.Gap(float32(t.Spacing4))).Children(func() {
			ui.Text(k).Style(
				s.FontSize(float32(t.TextMeta)),
				s.FontWeight(s.Semibold),
				s.TextColor(t.TextMuted),
			)
			ui.Text(v).Style(
				s.FontSize(float32(t.TextData)),
				s.TextColor(t.Text),
			)
		})
	}
}
