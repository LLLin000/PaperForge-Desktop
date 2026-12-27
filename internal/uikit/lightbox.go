package uikit

import (
	"fmt"
	"strings"

	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/icons/lucide"
	"github.com/LLLin000/AsterUI/motion"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/LLLin000/PaperForge-Desktop/internal/engine"
	"github.com/LLLin000/PaperForge-Desktop/internal/theme"
)

const (
	lightboxMinZoom  float32 = 1.0
	lightboxMaxZoom  float32 = 3.0
	lightboxZoomStep float32 = 0.5
)

// LightboxState drives PaperForge Desktop's Darkroom Figure Lightbox modeled on
// AsterLab's DarkroomLightbox (1.0x-3.0x zoom, prev/next navigation, LIFO Esc).
type LightboxState struct {
	Open    *ui.Signal[bool]
	Figures *ui.Signal[[]engine.PaperFigure]
	Index   *ui.Signal[int]
	Zoom    *ui.Signal[float32]
	CiteKey *ui.Signal[string]
	Cache   *ImageCache
}

// NewLightboxState initializes a closed Darkroom Figure Lightbox state.
func NewLightboxState(cache *ImageCache) *LightboxState {
	if cache == nil {
		cache = NewImageCache(32)
	}
	return &LightboxState{
		Open:    ui.NewSignal(false),
		Figures: ui.NewSignalFunc[[]engine.PaperFigure](nil, nil),
		Index:   ui.NewSignal(0),
		Zoom:    ui.NewSignal(lightboxMinZoom),
		CiteKey: ui.NewSignal(""),
		Cache:   cache,
	}
}

// ShowAt opens the Darkroom Lightbox focused on figures[idx].
func (lb *LightboxState) ShowAt(citeKey string, figures []engine.PaperFigure, idx int) {
	if len(figures) == 0 {
		return
	}
	if idx < 0 {
		idx = 0
	}
	if idx >= len(figures) {
		idx = len(figures) - 1
	}
	lb.CiteKey.Set(citeKey)
	lb.Figures.Set(append([]engine.PaperFigure(nil), figures...))
	lb.Index.Set(idx)
	lb.Zoom.Set(lightboxMinZoom)
	lb.Open.Set(true)
}

// Close closes the lightbox and resets zoom to 1.0x.
func (lb *LightboxState) Close() {
	lb.Open.Set(false)
	lb.Zoom.Set(lightboxMinZoom)
}

// Prev steps to the previous figure in the list (wrapping cleanly).
func (lb *LightboxState) Prev() {
	figs := lb.Figures.Peek()
	if len(figs) <= 1 {
		return
	}
	next := lb.Index.Peek() - 1
	if next < 0 {
		next = len(figs) - 1
	}
	lb.Index.Set(next)
	lb.Zoom.Set(lightboxMinZoom)
}

// Next steps to the next figure in the list (wrapping cleanly).
func (lb *LightboxState) Next() {
	figs := lb.Figures.Peek()
	if len(figs) <= 1 {
		return
	}
	next := (lb.Index.Peek() + 1) % len(figs)
	lb.Index.Set(next)
	lb.Zoom.Set(lightboxMinZoom)
}

// ZoomIn increases zoom up to 3.0x.
func (lb *LightboxState) ZoomIn() {
	z := lb.Zoom.Peek() + lightboxZoomStep
	if z > lightboxMaxZoom {
		z = lightboxMaxZoom
	}
	lb.Zoom.Set(z)
}

// ZoomOut decreases zoom down to 1.0x.
func (lb *LightboxState) ZoomOut() {
	z := lb.Zoom.Peek() - lightboxZoomStep
	if z < lightboxMinZoom {
		z = lightboxMinZoom
	}
	lb.Zoom.Set(z)
}

// LightboxActions wires figure provenance actions from the lightbox footer.
type LightboxActions struct {
	OnInsertFigure func(citeKey string, fig engine.PaperFigure)
	OnCopyFigure   func(citeKey string, fig engine.PaperFigure)
}

// Render displays the Darkroom Figure Lightbox inside ui.Overlay when lb.Open is true.
func (lb *LightboxState) Render(actions LightboxActions) {
	ui.Show(lb.Open, func() {
		ui.Overlay(func() {
			ui.Shortcut(0, ui.KeyEscape, func() { lb.Close() })
			ui.Shortcut(0, ui.KeyLeft, func() { lb.Prev() })
			ui.Shortcut(0, ui.KeyRight, func() { lb.Next() })

			tok := theme.PeekTokens()
			root := ui.Column().Modal().Role(ui.RoleDialog).Label("论文图表高清预览").Style(
				motion.MobileOverlayFadeTransition(),
				s.Position(s.Absolute),
				s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
				s.Width(s.Fill),
				s.Height(s.Fill),
				s.Overflow(s.Clip),
				theme.DynamicStyle(func(t theme.Tokens) s.Attr {
					return s.Background(t.DarkroomCanvas)
				}),
			)

			root.Children(func() {
				// Top HUD bar: figure title/page + zoom controls + close.
				ui.Row().Style(
					s.Width(s.Fill),
					s.Padding(float32(tok.Spacing8), float32(tok.Spacing12)),
					s.Align(s.Center),
					s.Justify(s.SpaceBetween),
					s.Gap(float32(tok.Spacing8)),
					s.NoShrink(true),
					theme.DynamicStyle(func(t theme.Tokens) s.Attr {
						return s.Of(
							s.Background(t.DarkroomSurface),
							s.BorderWidth(0, 0, 1, 0),
							s.BorderColor(t.DarkroomBorder),
						)
					}),
				).Children(func() {
					ui.Dynamic(func() {
						t := theme.TrackedTokens()
						figs := lb.Figures.Get()
						idx := lb.Index.Get()
						if idx < 0 || idx >= len(figs) {
							return
						}
						fig := figs[idx]
						lbl := fig.Label
						if lbl == "" {
							lbl = fig.ID
						}
						if fig.Page > 0 {
							lbl = fmt.Sprintf("%s · 第 %d 页", lbl, fig.Page)
						}
						counter := fmt.Sprintf("%d / %d", idx+1, len(figs))
						ui.Row().Style(s.Align(s.Center), s.Gap(float32(t.Spacing8)), s.MinWidth(0)).Children(func() {
							ui.Text(lbl).Style(
								s.FontSize(float32(t.TextData)),
								s.FontWeight(s.Semibold),
								s.FontFeatures("tnum"),
								s.TextColor(t.DarkroomText),
								s.SingleLine(true),
								s.Ellipsis("…"),
							)
							ui.Text(counter).Style(
								s.FontSize(float32(t.TextMeta)),
								s.FontFeatures("tnum"),
								s.TextColor(t.DarkroomMuted),
								s.NoShrink(true),
							)
						})
					})

					ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing4)), s.NoShrink(true)).Children(func() {
						iconInk := theme.DynamicStyle(func(t theme.Tokens) s.Attr {
							return s.TextColor(t.DarkroomText)
						})
						components.IconButton(lucide.ZoomOut(), "缩小", components.ButtonGhost).Style(iconInk).OnClick(lb.ZoomOut)
						ui.Dynamic(func() {
							t := theme.TrackedTokens()
							pct := int(lb.Zoom.Get() * 100)
							ui.Text(fmt.Sprintf("%d%%", pct)).Style(
								s.FontSize(float32(t.TextMeta)),
								s.FontFeatures("tnum"),
								s.TextColor(t.DarkroomText),
								s.Padding(0, float32(t.Spacing4)),
							)
						})
						components.IconButton(lucide.ZoomIn(), "放大", components.ButtonGhost).Style(iconInk).OnClick(lb.ZoomIn)
						components.IconButton(lucide.X(), "关闭灯箱", components.ButtonGhost).Style(iconInk).OnClick(lb.Close)
					})
				})

				// Center Darkroom image stage with prev/next buttons.
				ui.Row().Style(
					s.Width(s.Fill),
					s.Grow(1),
					s.MinHeight(0),
					s.Align(s.Center),
					s.Justify(s.SpaceBetween),
					s.Padding(float32(tok.Spacing12)),
					s.Gap(float32(tok.Spacing8)),
				).Children(func() {
					navInk := theme.DynamicStyle(func(t theme.Tokens) s.Attr {
						return s.TextColor(t.DarkroomText)
					})
					ui.Show(func() bool { return len(lb.Figures.Get()) > 1 }, func() {
						components.IconButton(lucide.ChevronLeft(), "上一张图表", components.ButtonGhost).Style(navInk).OnClick(lb.Prev)
					})

					ui.ScrollView().Style(
						s.Grow(1),
						s.MinWidth(0),
						s.Height(s.Fill),
					).Children(func() {
						ui.Column().Style(
							s.Width(s.Fill),
							s.Align(s.Center),
							s.Justify(s.Center),
							s.Padding(float32(tok.Spacing8)),
						).Children(func() {
							ui.Dynamic(func() {
								t := theme.TrackedTokens()
								figs := lb.Figures.Get()
								idx := lb.Index.Get()
								z := lb.Zoom.Get()
								if idx < 0 || idx >= len(figs) {
									return
								}
								fig := figs[idx]
								imgPath := fig.FullPath
								if imgPath == "" {
									imgPath = fig.ThumbPath
								}
								src := lb.Cache.Load(imgPath)
								if src == nil {
									ui.Column().Style(
										s.Padding(float32(t.Spacing24)),
										s.Align(s.Center),
										s.Gap(float32(t.Spacing8)),
										s.Radius(float32(t.PanelRadius)),
										s.Background(t.DarkroomElevated),
										s.BorderWidth(1),
										s.BorderColor(t.DarkroomBorder),
									).Children(func() {
										ui.Icon(lucide.Image()).Style(
											s.Width(float32(t.IconLg)),
											s.Height(float32(t.IconLg)),
											s.TextColor(t.DarkroomMuted),
										)
										ui.Text("暂未找到本地高清裁图文件").Style(
											s.FontSize(float32(t.TextData)),
											s.TextColor(t.DarkroomMuted),
										)
									})
									return
								}
								baseH := float32(t.Spacing48) * 6.5
								ui.Image(func() ui.ImageSource { return src }).
									Fit(ui.Contain).
									Style(
										s.Width(s.Fill),
										s.Height(baseH*z),
										s.Radius(float32(t.ControlRadius)),
									)
							})
						})
					})

					ui.Show(func() bool { return len(lb.Figures.Get()) > 1 }, func() {
						components.IconButton(lucide.ChevronRight(), "下一张图表", components.ButtonGhost).Style(navInk).OnClick(lb.Next)
					})
				})

				// Quiet scholarly footer: full caption + provenance actions.
				ui.Column().Style(
					s.Width(s.Fill),
					s.Padding(float32(tok.Spacing12)),
					s.Gap(float32(tok.Spacing8)),
					s.NoShrink(true),
					theme.DynamicStyle(func(t theme.Tokens) s.Attr {
						return s.Of(
							s.Background(t.DarkroomSurface),
							s.BorderWidth(1, 0, 0, 0),
							s.BorderColor(t.DarkroomBorder),
						)
					}),
				).Children(func() {
					ui.Dynamic(func() {
						t := theme.TrackedTokens()
						figs := lb.Figures.Get()
						idx := lb.Index.Get()
						if idx < 0 || idx >= len(figs) {
							return
						}
						fig := figs[idx]
						citeKey := lb.CiteKey.Get()
						if capTxt := strings.TrimSpace(fig.Caption); capTxt != "" {
							ui.Text(capTxt).Style(
								s.FontSize(float32(t.TextMeta)),
								s.TextColor(t.DarkroomText),
							)
						}
						ui.Row().Style(
							s.Width(s.Fill),
							s.Align(s.Center),
							s.Justify(s.End),
							s.Gap(float32(t.Spacing8)),
						).Children(func() {
							components.ButtonWith("复制图注溯源", components.ButtonOptions{
								Variant:     components.ButtonOutline,
								LeadingIcon: lucide.Copy(),
							}).OnClick(func() {
								if actions.OnCopyFigure != nil {
									actions.OnCopyFigure(citeKey, fig)
								}
							})
							components.ButtonWith("插入图卡至宿主", components.ButtonOptions{
								Variant:     components.ButtonPrimary,
								LeadingIcon: lucide.ArrowDownToLine(),
							}).OnClick(func() {
								if actions.OnInsertFigure != nil {
									actions.OnInsertFigure(citeKey, fig)
								}
							})
						})
					})
				})
			})
		})
	})
}
