package studio

import (
	"fmt"
	"strings"

	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/geo"
	"github.com/LLLin000/AsterUI/icons/lucide"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/LLLin000/PaperForge-Desktop/internal/engine"
	"github.com/LLLin000/PaperForge-Desktop/internal/theme"
	"github.com/LLLin000/PaperForge-Desktop/internal/uikit"
)

// syncLayers updates the frame's LIFO overlay stack inside a reactive context
// so LayerStack tracks paint order (bottom -> top) with zero untracked reads.
func (st *State) syncLayers() {
	st.Layers.BeginFrame()
	st.Layers.Register("studio-memory-peek", st.MemoryOpen.Get(), func() {
		st.MemoryOpen.Set(false)
	})
	st.Layers.Register("studio-screening-peek", st.ScreeningOpen.Get(), func() {
		st.ScreeningOpen.Set(false)
	})
	st.Layers.Register("studio-settings-peek", st.SettingsOpen.Get(), func() {
		st.SettingsOpen.Set(false)
	})
	st.Layers.Register("studio-new-folder", st.NewFolderOpen.Get(), func() {
		st.NewFolderOpen.Set(false)
	})
	st.Layers.Register("studio-import-modal", st.ImportOpen.Get(), func() {
		st.ImportOpen.Set(false)
	})
	st.Layers.Register("studio-lightbox", st.Lightbox.Open.Get(), func() {
		st.Lightbox.Close()
	})
}

// DismissTopLayer pops and closes strictly the topmost active overlay layer (LIFO).
func (st *State) DismissTopLayer() bool {
	return st.Layers.DismissTop()
}

// View renders the complete PaperForge Desktop Main Studio using AsterLab's
// C1 Calm 90/10 monochrome floating rounded islands layout.
func (st *State) View() {
	tok := theme.PeekTokens()

	// Reactive LIFO overlay stack registration (zero untracked signal reads).
	ui.Dynamic(func() {
		st.syncLayers()
		st.Layers.BindEscape()
	})

	ui.Row().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Overflow(s.Clip),
		theme.DynamicStyle(func(t theme.Tokens) s.Attr {
			return s.Background(t.RailBackground)
		}),
	).Children(func() {
		// 1. Frameless 40px left icon rail.
		st.renderLeftRail(tok)

		// 2. Active workspace floating island(s) separated by 8px desktop gutter.
		ui.Row().Style(
			s.Grow(1),
			s.MinWidth(0),
			s.Height(s.Fill),
			s.Padding(float32(tok.Spacing8), float32(tok.Spacing8), float32(tok.Spacing8), 0),
			s.Gap(float32(tok.Spacing8)),
		).Children(func() {
			ui.Dynamic(func() {
				switch st.ActiveTab.Get() {
				case TabEvidence:
					st.renderEvidenceWorkspace(tok)
				case TabReader:
					st.renderReaderWorkspace(tok)
				default:
					st.renderLibraryWorkspace(tok)
				}
			})
		})

		// 3. On-demand overlays in strict bottom -> top LIFO paint order:
		//    memory-peek -> screening-peek -> settings-peek -> new-folder -> import-modal -> lightbox.
		st.renderMemorySidePeek(tok)
		st.renderScreeningSidePeek(tok)
		st.renderSettingsSidePeek(tok)
		st.renderNewFolderModal(tok)
		st.renderImportModal(tok)

		st.Lightbox.Render(uikit.LightboxActions{
			OnCopyFigure: func(citeKey string, fig engine.PaperFigure) {
				if st.Actions.OnCopyText == nil {
					return
				}
				lbl := firstNonEmpty(fig.Label, fig.ID)
				txt := fmt.Sprintf("%s（[@%s]，p.%d）：%s", lbl, citeKey, fig.Page, fig.Caption)
				st.Actions.OnCopyText(txt, "图表溯源")
			},
			OnInsertFigure: func(citeKey string, _ engine.PaperFigure) {
				if st.Actions.OnInsertCite != nil {
					st.Actions.OnInsertCite(citeKey)
				}
			},
		})

		// Unified Obsidian-Calm translucent notice viewport.
		components.Toasts()
	})
}

func (st *State) renderLeftRail(tok theme.Tokens) {
	railWidth := float32(tok.Spacing32) + float32(tok.Spacing8) // 40px
	ui.Column().Style(
		s.Width(railWidth),
		s.Height(s.Fill),
		s.Padding(float32(tok.Spacing12), 0),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.NoShrink(true),
	).Children(func() {
		// Top primary navigation icons.
		ui.Column().Style(
			s.Align(s.Center),
			s.Gap(float32(tok.Spacing8)),
		).Children(func() {
			ui.Dynamic(func() {
				active := st.ActiveTab.Get()
				tabs := st.OpenTabs.Get()

				libVariant := components.ButtonGhost
				if active == TabLibrary {
					libVariant = components.ButtonSecondary
				}
				libBtn := components.IconButton(lucide.Library(), "文献库", libVariant).OnClick(func() {
					st.ActiveTab.Set(TabLibrary)
				})
				components.Tooltip(libBtn, "文献库")

				evVariant := components.ButtonGhost
				if active == TabEvidence {
					evVariant = components.ButtonSecondary
				}
				evBtn := components.IconButton(lucide.Compass(), "证据与综述", evVariant).OnClick(func() {
					st.ActiveTab.Set(TabEvidence)
				})
				components.Tooltip(evBtn, "证据与综述")

				if len(tabs) > 0 || active == TabReader {
					rdVariant := components.ButtonGhost
					if active == TabReader {
						rdVariant = components.ButtonSecondary
					}
					rdBtn := components.IconButton(lucide.BookOpen(), "沉浸精读", rdVariant).OnClick(func() {
						st.ActiveTab.Set(TabReader)
					})
					components.Tooltip(rdBtn, fmt.Sprintf("沉浸精读（%d 篇已打开）", len(tabs)))
				}
			})

			// Hairline rail separator.
			ui.Box().Style(
				s.Width(float32(tok.Spacing20)),
				s.Height(1),
				theme.DynamicStyle(func(t theme.Tokens) s.Attr {
					return s.Background(t.Line1)
				}),
			)

			importBtn := components.IconButton(lucide.Plus(), "导入文献", components.ButtonGhost).OnClick(func() {
				st.ImportOpen.Set(true)
			})
			components.Tooltip(importBtn, "导入文献与 Zotero 迁移")

			floatBtn := components.IconButton(lucide.PanelRight(), "悬浮文献本", components.ButtonGhost).OnClick(func() {
				if st.Actions.OnSummonFloatBook != nil {
					st.Actions.OnSummonFloatBook()
				}
			})
			components.Tooltip(floatBtn, "悬浮文献本", "Alt+Shift+P")
		})

		// Bottom quiet geometric capability pulse + light/dark toggle + settings.
		ui.Column().Style(
			s.Align(s.Center),
			s.Gap(float32(tok.Spacing8)),
		).Children(func() {
			ui.Dynamic(func() {
				t := theme.TrackedTokens()
				p := st.Pulse.Get()
				tip := capabilityPulseSummary(p)

				pulseBtn := ui.ButtonBase().Label(tip).OnClick(func() {
					st.SettingsOpen.Set(true)
				}).Style(
					s.Width(float32(t.ButtonHeight)),
					s.Height(float32(t.ButtonHeight)),
					s.Radius(float32(t.ControlRadius)),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Hover(s.Background(t.GhostHover)),
					s.Pressed(s.Background(t.GhostActive)),
				)
				pulseBtn.Children(func() {
					if strings.TrimSpace(p.BusyLabel) != "" {
						geo.ProgressRing(t.Tokens, p.BusyProgress, geo.WithProgressSize(float32(t.IconSm)))
						return
					}
					state := geo.StatusPlanned
					if p.LibraryReady && p.SemanticReady {
						state = geo.StatusDone
					} else if p.LibraryReady {
						state = geo.StatusActive
					}
					geo.StatusGlyph(t.Tokens, state, geo.WithStatusSize(float32(t.Spacing8)))
				})
				components.Tooltip(pulseBtn, tip)
			})

			ui.Dynamic(func() {
				t := theme.TrackedTokens()
				dark := st.DarkMode.Get()
				ico := lucide.Moon()
				tip := "切换深色纸面"
				if dark || t.Dark {
					ico = lucide.Sun()
					tip = "切换浅色纸面"
				}
				themeBtn := components.IconButton(ico, tip, components.ButtonGhost).OnClick(func() {
					st.DarkMode.Set(!st.DarkMode.Peek())
					if st.Actions.OnToggleDark != nil {
						st.Actions.OnToggleDark()
					}
				})
				components.Tooltip(themeBtn, tip)
			})

			settingsBtn := components.IconButton(lucide.Settings(), "设置", components.ButtonGhost).OnClick(func() {
				st.SettingsOpen.Set(!st.SettingsOpen.Peek())
			})
			components.Tooltip(settingsBtn, "外观与文献库设置")
		})
	})
}

func capabilityPulseSummary(p CapabilityPulse) string {
	if busy := strings.TrimSpace(p.BusyLabel); busy != "" {
		return busy
	}
	parts := make([]string, 0, 3)
	if p.LibraryReady {
		parts = append(parts, "本地文献库就绪")
	} else {
		parts = append(parts, "本地文献库初始化中")
	}
	if p.SemanticReady {
		parts = append(parts, "语义索引就绪")
	}
	if p.PaperCount > 0 {
		parts = append(parts, fmt.Sprintf("%d 篇文献", p.PaperCount))
	}
	return strings.Join(parts, " · ")
}
