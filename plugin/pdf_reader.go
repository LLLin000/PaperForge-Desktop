package plugin

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/craft"
	"github.com/LLLin000/AsterUI/geo"
	"github.com/LLLin000/AsterUI/icons/lucide"
	"github.com/LLLin000/AsterUI/motion"
	"github.com/LLLin000/AsterUI/tokens"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var (
	readerWindowMu sync.Mutex
	readerWindow   *mygo.Window
)

// OpenPDFReader opens (or focuses & reuses) PaperForge's standalone native MyGo
// Darkline popup PDF reader window for paperID.
func OpenPDFReader(st *Store, paperID string, opts ReaderOpenOptions) {
	if st == nil {
		return
	}
	st.SelectReaderPaper(paperID, opts)
	triggerAsyncPageRender(st)

	// Under headless `go test` there is no running MyGo OS event loop; calling
	// mygo.NewWindow would block on main-thread dispatch. State is already synced above.
	if testing.Testing() {
		return
	}

	// Safely guard window creation if called before/after GUI loop teardown.
	defer func() { _ = recover() }()

	readerWindowMu.Lock()
	existing := readerWindow
	readerWindowMu.Unlock()

	if existing != nil && !existing.IsDestroyed() {
		existing.Show()
		existing.Focus()
		return
	}

	win := mygo.NewWindow(mygo.WindowOptions{
		Title:     "PaperForge · 阅读批注",
		Width:     1140,
		Height:    780,
		MinWidth:  840,
		MinHeight: 560,
		StateKey:  "paperforge-pdf-reader",
		Content: ui.View(func() {
			tokens.ApplyThemes(ui.Current())
			RenderPDFReaderBody(st)
		}),
	})
	if win == nil {
		return
	}
	readerWindowMu.Lock()
	readerWindow = win
	readerWindowMu.Unlock()

	win.OnClosed(func() {
		readerWindowMu.Lock()
		if readerWindow == win {
			readerWindow = nil
		}
		readerWindowMu.Unlock()
	})
}

func triggerAsyncPageRender(st *Store) {
	if st == nil || st.Runtime == nil || st.demoMode {
		return
	}
	p := st.FindPaper(st.ReaderActiveID.Peek())
	if p == nil || strings.TrimSpace(p.PDFPath) == "" {
		return
	}
	page := max(1, st.ReaderPage.Peek())
	paperTheme := st.ReaderPaperTheme.Peek()
	pdfPath := p.PDFPath
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		pngBytes, pageCount, err := st.Runtime.RenderPDFBytes(ctx, pdfPath, page, paperTheme)
		if err != nil {
			return
		}
		dispatchUI(func() {
			st.ReaderRenderedPNG.Set(pngBytes)
			if pageCount > 0 {
				st.ReaderPageCount.Set(pageCount)
			}
		})
	}()
}

// RenderPDFReaderBody renders the Darkline-style standalone popup PDF reader UI:
// multi-PDF tabs, single crisp toolbar, collapsible left drawer (大纲|缩略图|批注),
// calibrated physical paper surface (亮白|羊皮纸|暗纸) with libpdfium PNG + interactive
// blocks + floating translation/highlight/comment bar, and live `.md 笔记` drawer.
func RenderPDFReaderBody(st *Store) {
	tok := PeekTokens()

	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Overflow(s.Clip),
		DynamicStyle(func(t Tokens) s.Attr {
			return s.Background(t.Canvas)
		}),
	).Children(func() {
		// 1. Multi-PDF tab strip + paper theme / zoom / find / live note toggles.
		renderReaderTopTabStrip(st, tok)
		components.HairlineDivider()

		// 2. Single crisp Darkline toolbar: Left drawer | View Mode | Tools | 4 Inks.
		renderReaderMainToolbar(st, tok)
		components.HairlineDivider()

		// 3. Optional inline Find bar.
		ui.Show(st.ReaderFindOpen, func() {
			renderReaderFindBar(st, tok)
			components.HairlineDivider()
		})

		// 4. Honest Cloud OCR gate banner when active PDF is unparsed.
		ui.Dynamic(func() {
			t := TrackedTokens()
			p := st.FindPaperTracked(st.ReaderActiveID.Get())
			if p == nil || p.IsParsed() {
				return
			}
			renderReaderOCRGateBanner(st, t, *p)
			components.HairlineDivider()
		})

		// 5. 3-Pane reading workbench: Left Drawer | Center Paper Canvas | Right .md Drawer.
		ui.Row().Style(
			s.Width(s.Fill),
			s.Grow(1),
			s.MinHeight(0),
			s.Overflow(s.Clip),
		).Children(func() {
			ui.Show(st.ReaderLeftOpen, func() {
				renderReaderLeftDrawer(st, tok)
				ui.Box().Style(
					s.Width(1),
					s.Height(s.Fill),
					s.NoShrink(true),
					DynamicStyle(func(t Tokens) s.Attr {
						return s.Background(t.BorderSubtle)
					}),
				)
			})

			renderReaderCenterCanvas(st, tok)

			ui.Show(st.ReaderNoteOpen, func() {
				ui.Box().Style(
					s.Width(1),
					s.Height(s.Fill),
					s.NoShrink(true),
					DynamicStyle(func(t Tokens) s.Attr {
						return s.Background(t.BorderSubtle)
					}),
				)
				renderReaderRightNoteDrawer(st, tok)
			})
		})
	})
}

func renderReaderTopTabStrip(st *Store, tok Tokens) {
	ui.Row().Style(
		s.Width(s.Fill),
		s.MinHeight(tok.Space(10)),
		s.Padding(float32(tok.Spacing4), float32(tok.Spacing12)),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Gap(float32(tok.Spacing8)),
		s.NoShrink(true),
		DynamicStyle(func(t Tokens) s.Attr {
			return s.Background(t.Surface)
		}),
	).Children(func() {
		// Multi-PDF open tabs.
		ui.Row().Style(
			s.Grow(1),
			s.MinWidth(0),
			s.Align(s.Center),
			s.Gap(float32(tok.Spacing4)),
			s.Overflow(s.Clip),
		).Children(func() {
			ui.Dynamic(func() {
				t := TrackedTokens()
				tabs := st.ReaderTabs.Get()
				activeID := st.ReaderActiveID.Get()
				if len(tabs) == 0 {
					ui.Text("未打开文献").Style(
						s.FontSize(float32(t.TextMeta)),
						s.TextColor(t.TextMuted),
					)
					return
				}
				for _, tid := range tabs {
					pid := tid
					p := st.FindPaperTracked(pid)
					if p == nil {
						continue
					}
					active := pid == activeID
					bg := s.Transparent
					bd := s.Transparent
					fg := t.TextMuted
					if active {
						bg = t.Elevated
						bd = t.BorderSubtle
						fg = t.Text
					}
					ui.Row().Style(
						s.Padding(float32(t.Spacing4), float32(t.Spacing8)),
						s.Radius(float32(t.ControlRadius)),
						s.Background(bg),
						s.BorderWidth(1),
						s.BorderColor(bd),
						s.Align(s.Center),
						s.Gap(float32(t.Spacing4)),
						s.MaxWidth(t.Space(52)),
						s.NoShrink(true),
					).Children(func() {
						ui.ButtonBase().Label(p.EffectiveCiteKey()).OnClick(func() {
							st.SelectReaderPaper(pid, ReaderOpenOptions{})
							triggerAsyncPageRender(st)
						}).Style(s.Grow(1), s.MinWidth(0)).Children(func() {
							ui.Text("@"+p.EffectiveCiteKey()+" · "+p.Title).Style(
								s.FontSize(float32(t.TextMeta)),
								s.FontWeight(s.Medium),
								s.TextColor(fg),
								s.SingleLine(true),
								s.Ellipsis("…"),
							)
						})
						ui.ButtonBase().Label("关闭标签 "+p.EffectiveCiteKey()).OnClick(func() {
							st.CloseReaderTab(pid)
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

		// Right-side paper theme + zoom + find + live .md note drawer toggle.
		ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing8)), s.NoShrink(true)).Children(func() {
			ui.Dynamic(func() {
				t := TrackedTokens()
				geo.SegmentIconBar(t.Tokens, st.ReaderPaperTheme, []geo.SegmentIconOption[string]{
					{Value: "light", Icon: lucide.Sun(), Label: "亮白", Short: "亮白"},
					{Value: "sepia", Icon: lucide.BookOpen(), Label: "羊皮纸", Short: "羊皮纸"},
					{Value: "dark", Icon: lucide.Moon(), Label: "暗纸", Short: "暗纸"},
				}, geo.WithSegmentLabel("纸色切换"), geo.WithSegmentMode(geo.ModeAlwaysLabel))
			})

			ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing4))).Children(func() {
				components.IconButton(lucide.ZoomOut(), "缩小", components.ButtonGhost).OnClick(func() {
					z := st.ReaderZoom.Peek() - 10
					if z < 70 {
						z = 70
					}
					st.ReaderZoom.Set(z)
				})
				ui.Dynamic(func() {
					t := TrackedTokens()
					ui.Text(fmt.Sprintf("%d%%", st.ReaderZoom.Get())).Style(
						s.FontSize(float32(t.TextMeta)),
						s.FontFeatures("tnum"),
						s.TextColor(t.TextMuted),
					)
				})
				components.IconButton(lucide.ZoomIn(), "放大", components.ButtonGhost).OnClick(func() {
					z := st.ReaderZoom.Peek() + 10
					if z > 200 {
						z = 200
					}
					st.ReaderZoom.Set(z)
				})
			})

			ui.Dynamic(func() {
				fVar := components.ButtonGhost
				if st.ReaderFindOpen.Get() {
					fVar = components.ButtonSecondary
				}
				components.IconButton(lucide.Search(), "页内查找", fVar).OnClick(func() {
					st.ReaderFindOpen.Set(!st.ReaderFindOpen.Peek())
				})

				nVar := components.ButtonOutline
				if st.ReaderNoteOpen.Get() {
					nVar = components.ButtonSecondary
				}
				components.ButtonWith(".md 笔记", components.ButtonOptions{
					Variant:     nVar,
					LeadingIcon: lucide.PanelRight(),
				}).OnClick(func() {
					st.ReaderNoteOpen.Set(!st.ReaderNoteOpen.Peek())
				})
			})
		})
	})
}

func renderReaderMainToolbar(st *Store, tok Tokens) {
	ui.Row().Style(
		s.Width(s.Fill),
		s.MinHeight(tok.Space(11)),
		s.Padding(float32(tok.Spacing4), float32(tok.Spacing12)),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Gap(float32(tok.Spacing12)),
		s.NoShrink(true),
		DynamicStyle(func(t Tokens) s.Attr {
			return s.Background(t.Surface)
		}),
	).Children(func() {
		// Left: Drawer toggle + page navigation.
		ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing8)), s.NoShrink(true)).Children(func() {
			ui.Dynamic(func() {
				lVar := components.ButtonGhost
				if st.ReaderLeftOpen.Get() {
					lVar = components.ButtonSecondary
				}
				components.IconButton(lucide.PanelLeft(), "左侧导航栏", lVar).OnClick(func() {
					st.ReaderLeftOpen.Set(!st.ReaderLeftOpen.Peek())
				})
			})

			ui.Dynamic(func() {
				t := TrackedTokens()
				pg := st.ReaderPage.Get()
				total := st.ReaderPageCount.Get()
				ui.Row().Style(s.Align(s.Center), s.Gap(float32(t.Spacing4))).Children(func() {
					components.IconButton(lucide.ChevronUp(), "上一页", components.ButtonGhost).OnClick(func() {
						if cur := st.ReaderPage.Peek(); cur > 1 {
							st.ReaderPage.Set(cur - 1)
							triggerAsyncPageRender(st)
						}
					})
					ui.Text(fmt.Sprintf("%d / %d", pg, max(1, total))).Style(
						s.FontSize(float32(t.TextMeta)),
						s.FontFeatures("tnum"),
						s.TextColor(t.TextMuted),
					)
					components.IconButton(lucide.ChevronDown(), "下一页", components.ButtonGhost).OnClick(func() {
						cur := st.ReaderPage.Peek()
						if cur < max(1, st.ReaderPageCount.Peek()) {
							st.ReaderPage.Set(cur + 1)
							triggerAsyncPageRender(st)
						}
					})
				})
			})
		})

		// Center: View Mode (`原版 PDF | 双语对照 | 纯文重排`).
		ui.Dynamic(func() {
			t := TrackedTokens()
			geo.SegmentIconBar(t.Tokens, st.ReaderViewMode, []geo.SegmentIconOption[string]{
				{Value: "pdf", Icon: lucide.FileText(), Label: "原版 PDF", Short: "原版 PDF"},
				{Value: "bilingual", Icon: lucide.Columns2(), Label: "双语对照", Short: "双语对照"},
				{Value: "reflow", Icon: lucide.TextAlignStart(), Label: "纯文重排", Short: "纯文重排"},
			}, geo.WithSegmentLabel("阅读视图模式"), geo.WithSegmentMode(geo.ModeAlwaysLabel))
		})

		// Right: Annotation Tools (`选词 | 高亮 | 框选图`) + 4 Ink Color Swatches.
		ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing8)), s.NoShrink(true)).Children(func() {
			ui.Dynamic(func() {
				t := TrackedTokens()
				geo.SegmentIconBar(t.Tokens, st.ReaderTool, []geo.SegmentIconOption[string]{
					{Value: "select", Icon: lucide.MousePointer2(), Label: "选词", Short: "选词"},
					{Value: "highlight", Icon: lucide.Highlighter(), Label: "高亮", Short: "高亮"},
					{Value: "area", Icon: lucide.Crop(), Label: "框选图", Short: "框选图"},
				}, geo.WithSegmentLabel("批注工具"), geo.WithSegmentMode(geo.ModeAlwaysLabel))
			})

			ui.Dynamic(func() {
				t := TrackedTokens()
				activeInk := st.ReaderInk.Get()
				inks := []struct{ id, label string }{
					{"amber", "琥珀高亮"},
					{"sage", "苔绿高亮"},
					{"sky", "天蓝高亮"},
					{"rose", "朱砂高亮"},
				}
				ui.Row().Style(s.Align(s.Center), s.Gap(float32(t.Spacing4))).Children(func() {
					for _, ik := range inks {
						ink := ik
						solid, _ := t.InkColors(ink.id)
						bd := s.Transparent
						if activeInk == ink.id {
							bd = t.Text
						}
						ui.ButtonBase().Label(ink.label).OnClick(func() {
							st.ReaderInk.Set(ink.id)
						}).Style(
							s.Width(float32(t.Spacing20)),
							s.Height(float32(t.Spacing20)),
							s.Radius(float32(t.PillRadius)),
							s.BorderWidth(2),
							s.BorderColor(bd),
							s.Align(s.Center),
							s.Justify(s.Center),
						).Children(func() {
							ui.Box().Style(
								s.Width(float32(t.Spacing12)),
								s.Height(float32(t.Spacing12)),
								s.Radius(float32(t.PillRadius)),
								s.Background(solid),
							)
						})
					}
				})
			})
		})
	})
}

func renderReaderFindBar(st *Store, tok Tokens) {
	ui.Row().Style(
		s.Width(s.Fill),
		s.Padding(float32(tok.Spacing8), float32(tok.Spacing16)),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Gap(float32(tok.Spacing8)),
		s.NoShrink(true),
		DynamicStyle(func(t Tokens) s.Attr {
			return s.Background(t.Surface)
		}),
	).Children(func() {
		tb := components.TextBox(st.ReaderFindQuery, components.TextBoxOptions{
			Placeholder: "在当前文献正文与批注中查找…",
			Label:       "页内查找",
		})
		tb.Style(s.Grow(1), s.MinWidth(0))
		components.IconButton(lucide.X(), "关闭查找", components.ButtonGhost).OnClick(func() {
			st.ReaderFindOpen.Set(false)
			st.ReaderFindQuery.Set("")
		})
	})
}

func renderReaderOCRGateBanner(st *Store, t Tokens, p Paper) {
	cfg := st.Config.Get()
	configured := cfg.OCRConfigured(st.Host.ResolveModelRole)
	running := st.ReaderOCRRunning.Get()
	statusMsg := strings.TrimSpace(st.ReaderOCRStatus.Get())

	ui.Row().Style(
		s.Width(s.Fill),
		s.Padding(float32(t.Spacing8), float32(t.Spacing16)),
		s.Background(t.WarningBg),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Gap(float32(t.Spacing12)),
		s.NoShrink(true),
	).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(float32(t.Spacing8)), s.Grow(1), s.MinWidth(0)).Children(func() {
			ui.Icon(lucide.TriangleAlert()).Style(
				s.Width(float32(t.IconSm)),
				s.Height(float32(t.IconSm)),
				s.TextColor(t.WarningText),
				s.NoShrink(true),
			)
			msg := "该 PDF 尚未深度解析（" + p.EffectiveCiteKey() + "）：原版页面可直接浏览，双语对照与结构重排需先配置云端 PaddleOCR 或 MinerU。"
			if running {
				if statusMsg != "" {
					msg = "云端深度解析中（" + p.EffectiveCiteKey() + "）：" + statusMsg
				} else {
					msg = "正在云端深度解析（" + p.EffectiveCiteKey() + "）…"
				}
			} else if configured {
				msg = "该 PDF 尚未深度解析（" + p.EffectiveCiteKey() + "）：云端 OCR 凭据已就绪，可一键提取结构化正文与图表。"
			}
			ui.Text(msg).Style(
				s.FontSize(float32(t.TextMeta)),
				s.TextColor(t.WarningText),
				s.SingleLine(true),
				s.Ellipsis("…"),
			)
		})
		if !configured {
			components.ButtonWith("前往配置 OCR", components.ButtonOptions{
				Variant:     components.ButtonOutline,
				LeadingIcon: lucide.Settings(),
			}).OnClick(func() {
				if st.OnOpenSettings != nil {
					st.OnOpenSettings()
				} else {
					st.Notify("请在「设置 -> 文档深度解析（OCR）」中配置云端凭据")
				}
			})
		} else if running {
			components.ButtonWith("解析中…", components.ButtonOptions{
				Variant:     components.ButtonSecondary,
				LeadingIcon: lucide.RefreshCw(),
			}).OnClick(func() {})
		} else {
			components.ButtonWith("开始云端解析", components.ButtonOptions{
				Variant:     components.ButtonPrimary,
				LeadingIcon: lucide.Sparkles(),
			}).OnClick(func() {
				st.RunCloudOCR(p.ID)
			})
		}
	})
}

func renderReaderLeftDrawer(st *Store, tok Tokens) {
	ui.Column().Style(
		s.Width(tok.Space(58)),
		s.Height(s.Fill),
		s.NoShrink(true),
		DynamicStyle(func(t Tokens) s.Attr {
			return s.Background(t.SidebarBackground)
		}),
	).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill),
			s.Padding(float32(tok.Spacing8)),
			s.Justify(s.Center),
			s.NoShrink(true),
		).Children(func() {
			ui.Dynamic(func() {
				t := TrackedTokens()
				geo.SegmentIconBar(t.Tokens, st.ReaderLeftTab, []geo.SegmentIconOption[string]{
					{Value: "outline", Icon: lucide.List(), Label: "大纲", Short: "大纲"},
					{Value: "thumbs", Icon: lucide.Layers(), Label: "缩略图", Short: "缩略"},
					{Value: "markups", Icon: lucide.Highlighter(), Label: "批注", Short: "批注"},
				}, geo.WithSegmentLabel("左侧抽屉页签"), geo.WithSegmentMode(geo.ModeAlwaysLabel))
			})
		})

		components.HairlineDivider()

		ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Dynamic(func() {
				t := TrackedTokens()
				tab := st.ReaderLeftTab.Get()
				p := st.FindPaperTracked(st.ReaderActiveID.Get())
				if p == nil {
					return
				}
				ui.Column().Style(
					s.Width(s.Fill),
					s.Padding(float32(t.Spacing8)),
					s.Gap(float32(t.Spacing8)),
				).Children(func() {
					switch tab {
					case "thumbs":
						renderReaderThumbsList(st, t)
					case "markups":
						renderReaderMarkupsList(st, t, *p)
					default:
						renderReaderOutlineList(st, t, *p)
					}
				})
			})
		})
	})
}

func renderReaderOutlineList(st *Store, t Tokens, p Paper) {
	blocks := st.BlocksForPaper(p.ID)
	curPage := st.ReaderPage.Get()
	if len(blocks) == 0 {
		ui.Text("待深度解析后生成结构大纲").Style(
			s.FontSize(float32(t.TextMeta)),
			s.TextColor(t.TextMuted),
		)
		return
	}
	for _, blk := range blocks {
		if strings.TrimSpace(blk.Heading) == "" {
			continue
		}
		b := blk
		bg := s.Transparent
		if curPage == b.Page {
			bg = t.SelectedRow
		}
		ui.ButtonBase().Label(b.Heading).OnClick(func() {
			st.ReaderPage.Set(b.Page)
			triggerAsyncPageRender(st)
		}).Style(
			s.Width(s.Fill),
			s.Padding(float32(t.Spacing8)),
			s.Radius(float32(t.ControlRadius)),
			s.Background(bg),
			s.Direction(s.Horizontal),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(float32(t.Spacing4)),
			s.Hover(s.Background(t.GhostHover)),
		).Children(func() {
			ui.Text(b.Heading).Style(
				s.FontSize(float32(t.TextMeta)),
				s.TextColor(t.Text),
				s.Grow(1),
				s.MinWidth(0),
				s.SingleLine(true),
				s.Ellipsis("…"),
			)
			ui.Text(fmt.Sprintf("p.%d", b.Page)).Style(
				s.FontSize(float32(t.TextMeta)),
				s.FontFeatures("tnum"),
				s.TextColor(t.TextMuted),
				s.NoShrink(true),
			)
		})
	}
}

func renderReaderThumbsList(st *Store, t Tokens) {
	curPage := st.ReaderPage.Get()
	total := max(1, st.ReaderPageCount.Get())
	if total > 12 {
		total = 12
	}
	paperTheme := st.ReaderPaperTheme.Get()
	pal := t.PaperPalette(paperTheme)
	for pg := 1; pg <= total; pg++ {
		pageNum := pg
		bd := t.Line1
		if curPage == pageNum {
			bd = t.Accent
		}
		ui.ButtonBase().Label(fmt.Sprintf("第 %d 页", pageNum)).OnClick(func() {
			st.ReaderPage.Set(pageNum)
			triggerAsyncPageRender(st)
		}).Style(
			s.Width(s.Fill),
			s.Padding(float32(t.Spacing8)),
			s.Radius(float32(t.ControlRadius)),
			s.Background(pal.Bg),
			s.BorderWidth(1),
			s.BorderColor(bd),
			s.Direction(s.Horizontal),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
		).Children(func() {
			ui.Text("Page "+strconv.Itoa(pageNum)).Style(
				s.FontSize(float32(t.TextMeta)),
				s.FontFeatures("tnum"),
				s.TextColor(pal.Fg),
			)
			ui.Text("PDF").Style(
				s.FontSize(float32(t.TextMeta)),
				s.TextColor(pal.Muted),
			)
		})
	}
}

func renderReaderMarkupsList(st *Store, t Tokens, p Paper) {
	filter := st.ReaderMarkupFilter.Get()
	annots := st.ReaderAnnotations.Get()
	focusedID := st.ReaderFocusedAnnotID.Get()

	filters := []struct{ id, lbl string }{
		{"all", "全部"},
		{"highlight", "高亮"},
		{"translation", "翻译"},
		{"area", "框选"},
		{"note", "笔记"},
	}
	ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(float32(t.Spacing4))).Children(func() {
		for _, fl := range filters {
			f := fl
			bg := s.Transparent
			bd := s.Transparent
			fg := t.TextMuted
			if filter == f.id {
				bg = t.Surface
				bd = t.BorderSubtle
				fg = t.Text
			}
			ui.ButtonBase().Label(f.lbl).OnClick(func() {
				st.ReaderMarkupFilter.Set(f.id)
			}).Style(
				s.Padding(float32(t.Spacing4), float32(t.Spacing8)),
				s.Radius(float32(t.ControlRadius)),
				s.Background(bg),
				s.BorderWidth(1),
				s.BorderColor(bd),
				s.Hover(s.Background(t.GhostHover)),
			).Children(func() {
				ui.Text(f.lbl).Style(
					s.FontSize(float32(t.TextMeta)),
					s.FontWeight(s.Medium),
					s.TextColor(fg),
				)
			})
		}
	})

	shown := 0
	for _, item := range annots {
		an := item
		if filter != "all" && an.Kind != filter {
			continue
		}
		shown++
		solid, _ := t.InkColors(an.Color)
		cardBg := t.Surface
		if focusedID != "" && focusedID == an.ID {
			cardBg = t.SelectedRow
		}
		ui.Column().Style(
			s.Width(s.Fill),
			s.Padding(float32(t.Spacing8)),
			s.Radius(float32(t.ControlRadius)),
			s.Background(cardBg),
			s.BorderWidth(0, 0, 0, 3),
			s.BorderColor(solid),
			s.Gap(float32(t.Spacing4)),
		).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				components.Button(fmt.Sprintf("p.%d · %s", an.Page, markupKindLabel(an.Kind)), components.ButtonGhost).OnClick(func() {
					st.ReaderFocusedAnnotID.Set(an.ID)
					st.ReaderPage.Set(an.Page)
					triggerAsyncPageRender(st)
				})
				components.IconButton(lucide.Trash(), "删除批注", components.ButtonGhost).OnClick(func() {
					st.DeleteAnnotation(p.ID, an.ID)
				})
			})
			if strings.TrimSpace(an.Quote) != "" {
				ui.Text(an.Quote).Style(
					s.FontSize(float32(t.TextMeta)),
					s.TextColor(t.Text),
				)
			}
			if strings.TrimSpace(an.Translation) != "" {
				ui.Text("译："+an.Translation).Style(
					s.FontSize(float32(t.TextMeta)),
					s.TextColor(t.TextMuted),
				)
			}
			if strings.TrimSpace(an.Comment) != "" {
				ui.Text("注："+an.Comment).Style(
					s.FontSize(float32(t.TextMeta)),
					s.FontWeight(s.Medium),
					s.TextColor(t.Text),
				)
			}
		})
	}
	if shown == 0 {
		ui.Text("点击正文段落即可高亮、划词翻译或撰写批注，所有批注自动同步至 .md 笔记。").Style(
			s.FontSize(float32(t.TextMeta)),
			s.TextColor(t.TextMuted),
		)
	}
}

func markupKindLabel(kind string) string {
	switch kind {
	case "translation":
		return "翻译"
	case "area":
		return "框选"
	case "note":
		return "笔记"
	default:
		return "高亮"
	}
}

func renderReaderCenterCanvas(st *Store, tok Tokens) {
	ui.ScrollView().Style(
		s.Grow(1),
		s.MinWidth(0),
		s.Height(s.Fill),
		DynamicStyle(func(t Tokens) s.Attr {
			return s.Background(t.ReaderDeskColor(st.ReaderPaperTheme.Get()))
		}),
	).Children(func() {
		ui.Dynamic(func() {
			t := TrackedTokens()
			paperTheme := st.ReaderPaperTheme.Get()
			viewMode := st.ReaderViewMode.Get()
			p := st.FindPaperTracked(st.ReaderActiveID.Get())
			page := st.ReaderPage.Get()
			total := max(1, st.ReaderPageCount.Get())
			selectedBlkID := st.ReaderSelectedBlock.Get()
			pngBytes := st.ReaderRenderedPNG.Get()
			annots := st.ReaderAnnotations.Get()
			findQ := strings.ToLower(strings.TrimSpace(st.ReaderFindQuery.Get()))
			pdfChecked := st.PDFDoctorChecked.Get()
			pdfReport := st.PDFDoctorReport.Get()

			pal := t.PaperPalette(paperTheme)
			if p == nil {
				ui.Column().Style(
					s.Width(s.Fill),
					s.Padding(float32(t.Spacing32)),
					s.Align(s.Center),
				).Children(func() {
					ui.Text("从文献侧边栏点选「阅读批注」以打开 PDF").Style(
						s.FontSize(float32(t.TextData)),
						s.TextColor(pal.Muted),
					)
				})
				return
			}

			ui.Row().Style(
				s.Width(s.Fill),
				s.Padding(float32(t.Spacing24)),
				s.Justify(s.Center),
			).Children(func() {
				// Calibrated physical paper slab.
				ui.Column().Style(
					s.Width(s.Fill),
					s.MaxWidth(t.Space(190)),
					s.Padding(float32(t.Spacing24)),
					s.Radius(float32(t.PanelRadius)),
					s.Background(pal.Bg),
					s.BorderWidth(1),
					s.BorderColor(pal.Rule),
					s.Gap(float32(t.Spacing16)),
				).Children(func() {
					// Running paper header.
					ui.Row().Style(
						s.Width(s.Fill),
						s.Padding(0, 0, float32(t.Spacing8), 0),
						s.BorderWidth(0, 0, 1, 0),
						s.BorderColor(pal.Rule),
						s.Align(s.Center),
						s.Justify(s.SpaceBetween),
					).Children(func() {
						ui.Text(p.Journal+" · "+p.ShortAuthors()).Style(
							s.FontSize(float32(t.TextMeta)),
							s.TextColor(pal.Muted),
						)
						ui.Text(fmt.Sprintf("p.%d / %d", page, total)).Style(
							s.FontSize(float32(t.TextMeta)),
							s.FontFeatures("tnum"),
							s.TextColor(pal.Muted),
						)
					})

					// Title on physical paper sheet.
					ui.Text(p.Title).Style(
						s.FontSize(float32(t.TextSection)),
						s.FontWeight(s.Bold),
						s.TextColor(pal.Fg),
					)

					// Real libpdfium rendered PNG frame when provided by paperforge-core.
					if viewMode == "pdf" && len(pngBytes) > 0 {
						if imgSrc, err := ui.DecodeImage(pngBytes); err == nil && imgSrc != nil {
							ui.Image(func() ui.ImageSource { return imgSrc }).
								Fit(ui.Contain).
								Style(
									s.Width(s.Fill),
									s.MinHeight(t.Space(90)),
									s.Radius(float32(t.ControlRadius)),
								)
						}
					} else if viewMode == "pdf" && pdfChecked && !pdfReport.Available {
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
							geo.StatusGlyph(t.Tokens, geo.StatusPlanned, geo.WithStatusSize(float32(t.Spacing8)))
							ui.Text("未检测到 libpdfium，当前自动回退结构化/双语视图；将 libpdfium 放入 ~/.paperforge/lib/ 或设置 PAPERFORGE_PDFIUM_LIB 即可启用原版光栅页面。").Style(
								s.FontSize(float32(t.TextMeta)),
								s.TextColor(t.TextMuted),
								s.Grow(1),
								s.MinWidth(0),
							)
						})
					}

					// Honest Cloud OCR empty state for Bilingual / Reflow on unparsed PDFs.
					if !p.IsParsed() && (viewMode == "bilingual" || viewMode == "reflow") {
						renderHonestOCRGateCard(st, t, *p)
						return
					}

					blocks := st.BlocksForPaper(p.ID)
					if len(blocks) == 0 {
						// Unparsed PDF still exposes readable abstract/page surface for highlighting.
						blocks = []StructuredBlock{
							{
								ID:      "blk_abs_" + p.ID,
								Page:    page,
								Heading: "Abstract (原版页面文本层)",
								Source:  p.Abstract,
							},
						}
					}

					// Interactive reading blocks.
					for _, item := range blocks {
						blk := item
						if findQ != "" &&
							!strings.Contains(strings.ToLower(blk.Source), findQ) &&
							!strings.Contains(strings.ToLower(blk.Target), findQ) &&
							!strings.Contains(strings.ToLower(blk.Heading), findQ) {
							continue
						}
						isSelected := selectedBlkID == blk.ID
						blockBg := s.Transparent
						blockBorder := s.Transparent
						if isSelected {
							_, fill := t.InkColors(st.ReaderInk.Get())
							solid, _ := t.InkColors(st.ReaderInk.Get())
							blockBg = fill
							blockBorder = solid
						} else {
							for _, an := range annots {
								if strings.TrimSpace(an.Quote) != "" && strings.Contains(blk.Source, an.Quote) {
									_, fill := t.InkColors(an.Color)
									blockBg = fill
									break
								}
							}
						}

						ui.Column().Style(s.Width(s.Fill), s.Gap(float32(t.Spacing8))).Children(func() {
							if blk.Heading != "" {
								ui.Text(blk.Heading).Style(
									s.FontSize(float32(t.TextBody)),
									s.FontWeight(s.Semibold),
									s.TextColor(pal.Fg),
								)
							}

							ui.ButtonBase().Label("选中段落 "+blk.ID).OnClick(func() {
								if st.ReaderSelectedBlock.Peek() == blk.ID {
									st.ReaderSelectedBlock.Set("")
									st.ReaderInlineTransOpen.Set(false)
									st.ReaderInlineCommentOpen.Set(false)
								} else {
									st.ReaderSelectedBlock.Set(blk.ID)
									st.ReaderPage.Set(blk.Page)
									st.ReaderInlineTransOpen.Set(false)
									st.ReaderInlineCommentOpen.Set(false)
								}
							}).Style(
								s.Width(s.Fill),
								s.Padding(float32(t.Spacing8), float32(t.Spacing12)),
								s.Radius(float32(t.ControlRadius)),
								s.Background(blockBg),
								s.BorderWidth(1),
								s.BorderColor(blockBorder),
								s.Direction(s.Vertical),
								s.Align(s.Start),
								s.Gap(float32(t.Spacing8)),
							).Children(func() {
								if viewMode == "bilingual" {
									ui.Row().Style(s.Width(s.Fill), s.Gap(float32(t.Spacing16)), s.Align(s.Stretch)).Children(func() {
										ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0)).Children(func() {
											ui.Text(blk.Source).Style(
												s.FontSize(float32(t.TextProse)),
												s.TextColor(pal.Fg),
											)
										})
										ui.Box().Style(s.Width(1), s.Background(pal.Rule), s.NoShrink(true))
										ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0)).Children(func() {
											zh := blk.Target
											if strings.TrimSpace(zh) == "" {
												zh = "（点击段落并选择「译 · 划词翻译」实时译出）"
											}
											ui.Text(zh).Style(
												s.FontSize(float32(t.TextProse)),
												s.TextColor(pal.Muted),
											)
										})
									})
								} else {
									ui.Text(blk.Source).Style(
										s.FontSize(float32(t.TextProse)),
										s.TextColor(pal.Fg),
									)
								}
							})

							// Compact floating selection action bar right under the selected block.
							if isSelected {
								renderReaderFloatingSelectionBar(st, t, *p, blk)
							}
						})
					}
				})
			})
		})
	})
}

func renderReaderFloatingSelectionBar(st *Store, t Tokens, p Paper, blk StructuredBlock) {
	ui.Column().Style(
		motion.FloatingBarTransition(),
		s.Width(s.Fill),
		s.Padding(float32(t.Spacing8), float32(t.Spacing12)),
		s.Radius(float32(t.ControlRadius)),
		craft.ElevationStyle(t.Tokens, craft.LevelFloating),
		s.Gap(float32(t.Spacing8)),
	).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill),
			s.Wrap(true),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(float32(t.Spacing8)),
		).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Wrap(true), s.Gap(float32(t.Spacing8))).Children(func() {
				components.ButtonWith("译 · 划词翻译", components.ButtonOptions{
					Variant:     components.ButtonPrimary,
					LeadingIcon: lucide.Languages(),
				}).OnClick(func() {
					st.TranslateSelection(blk.Source)
				})

				// 4 quick highlight color swatches.
				inks := []struct{ id, lbl string }{
					{"amber", "琥珀高亮段落"},
					{"sage", "苔绿高亮段落"},
					{"sky", "天蓝高亮段落"},
					{"rose", "朱砂高亮段落"},
				}
				for _, ik := range inks {
					ink := ik
					solid, _ := t.InkColors(ink.id)
					ui.ButtonBase().Label(ink.lbl).OnClick(func() {
						st.ReaderInk.Set(ink.id)
						st.AddAnnotation(Annotation{
							PaperID: p.ID,
							Page:    blk.Page,
							Kind:    "highlight",
							Color:   ink.id,
							Quote:   blk.Source,
						})
						st.ReaderLeftTab.Set("markups")
						st.Notify("已高亮并同步至 " + p.NoteFilename())
					}).Style(
						s.Width(float32(t.Spacing20)),
						s.Height(float32(t.Spacing20)),
						s.Radius(float32(t.PillRadius)),
						s.Background(solid),
					)
				}

				components.ButtonWith("+ 批注", components.ButtonOptions{
					Variant:     components.ButtonOutline,
					LeadingIcon: lucide.MessageSquare(),
				}).OnClick(func() {
					st.ReaderInlineCommentOpen.Set(!st.ReaderInlineCommentOpen.Peek())
				})

				components.ButtonWith("摘入 .md", components.ButtonOptions{
					Variant:     components.ButtonSecondary,
					LeadingIcon: lucide.StickyNote(),
				}).OnClick(func() {
					st.AddAnnotation(Annotation{
						PaperID: p.ID,
						Page:    blk.Page,
						Kind:    "note",
						Color:   st.ReaderInk.Peek(),
						Quote:   blk.Source,
					})
					st.ReaderNoteOpen.Set(true)
					st.Notify("已摘录并写入 " + p.NoteFilename())
				})
			})
		})

		// Inline OMP translation card.
		if st.ReaderInlineTransOpen.Get() {
			trans := st.ReaderInlineTransText.Get()
			ui.Column().Style(
				s.Width(s.Fill),
				s.Padding(float32(t.Spacing8)),
				s.Radius(float32(t.ControlRadius)),
				s.Background(t.RecessedWell),
				s.BorderWidth(1),
				s.BorderColor(t.Line1),
				s.Gap(float32(t.Spacing8)),
			).Children(func() {
				ui.Text(trans).Style(
					s.FontSize(float32(t.TextData)),
					s.TextColor(t.Text),
				)
				ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(float32(t.Spacing8))).Children(func() {
					components.ButtonWith("存为译文批注并同步 .md", components.ButtonOptions{
						Variant:     components.ButtonPrimary,
						LeadingIcon: lucide.Check(),
					}).OnClick(func() {
						st.AddAnnotation(Annotation{
							PaperID:     p.ID,
							Page:        blk.Page,
							Kind:        "translation",
							Color:       "sky",
							Quote:       blk.Source,
							Translation: st.ReaderInlineTransText.Peek(),
						})
						st.ReaderLeftTab.Set("markups")
						st.ReaderNoteOpen.Set(true)
						st.ReaderInlineTransOpen.Set(false)
					})
				})
			})
		}

		// Inline comment composer.
		if st.ReaderInlineCommentOpen.Get() {
			submitComment := func() {
				cm := strings.TrimSpace(st.ReaderInlineCommentText.Peek())
				if cm == "" {
					return
				}
				st.AddAnnotation(Annotation{
					PaperID: p.ID,
					Page:    blk.Page,
					Kind:    "highlight",
					Color:   st.ReaderInk.Peek(),
					Quote:   blk.Source,
					Comment: cm,
				})
				st.ReaderInlineCommentText.Set("")
				st.ReaderInlineCommentOpen.Set(false)
				st.ReaderLeftTab.Set("markups")
				st.ReaderNoteOpen.Set(true)
			}
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(float32(t.Spacing8))).Children(func() {
				tb := components.TextBox(st.ReaderInlineCommentText, components.TextBoxOptions{
					Placeholder: "输入批注想法（自动写入 .md 笔记）…",
					Label:       "批注输入框",
				})
				tb.Style(s.Grow(1), s.MinWidth(0))
				tb.OnSubmit(submitComment)
				components.Button("保存批注", components.ButtonPrimary).OnClick(submitComment)
			})
		}
	})
}

func renderReaderRightNoteDrawer(st *Store, tok Tokens) {
	ui.Column().Style(
		s.Width(tok.Space(75)),
		s.Height(s.Fill),
		s.NoShrink(true),
		DynamicStyle(func(t Tokens) s.Attr {
			return s.Background(t.SidebarBackground)
		}),
	).Children(func() {
		ui.Dynamic(func() {
			t := TrackedTokens()
			p := st.FindPaperTracked(st.ReaderActiveID.Get())
			name := "note.md"
			pid := ""
			if p != nil {
				name = p.NoteFilename()
				pid = p.ID
			}
			ui.Row().Style(
				s.Width(s.Fill),
				s.Padding(float32(t.Spacing8), float32(t.Spacing12)),
				s.Align(s.Center),
				s.Justify(s.SpaceBetween),
				s.NoShrink(true),
			).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(float32(t.Spacing4)), s.Grow(1), s.MinWidth(0)).Children(func() {
					ui.Icon(lucide.StickyNote()).Style(
						s.Width(float32(t.IconSm)),
						s.Height(float32(t.IconSm)),
						s.TextColor(t.Accent),
						s.NoShrink(true),
					)
					ui.Text(name).Style(
						s.FontSize(float32(t.TextData)),
						s.FontWeight(s.Semibold),
						s.TextColor(t.Text),
						s.SingleLine(true),
						s.Ellipsis("…"),
					)
				})
				components.Button("保存", components.ButtonGhost).OnClick(func() {
					if pid != "" {
						st.SaveActiveNote(pid)
					}
				})
			})
		})

		components.HairlineDivider()

		ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Column().Style(
				s.Width(s.Fill),
				s.Padding(float32(tok.Spacing12)),
				s.Gap(float32(tok.Spacing12)),
			).Children(func() {
				ta := components.TextArea(st.NoteContent).
					Lines(16, 30).
					Placeholder("# 精读笔记 (纯 Markdown)…")
				ta.Style(s.Width(s.Fill))

				ui.Dynamic(func() {
					t := TrackedTokens()
					ui.Text("同步回跳锚点预览").Style(
						s.FontSize(float32(t.TextMeta)),
						s.FontWeight(s.Semibold),
						s.TextColor(t.TextMuted),
					)
					renderMarkdownNotePreview(st, t, st.NoteContent.Get())
				})
			})
		})
	})
}
