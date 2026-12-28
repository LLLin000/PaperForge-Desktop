// Command paperforge-plugin-demo runs a standalone preview of the embeddable
// AsterLab native PaperForge plugin (`github.com/LLLin000/PaperForge-Desktop/plugin`)
// and supports `--render-shots <dir>` for deterministic @2x PNG visual verification.
package main

import (
	"flag"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"time"

	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/geo"
	"github.com/LLLin000/AsterUI/icons/lucide"
	"github.com/LLLin000/AsterUI/tokens"
	pfplugin "github.com/LLLin000/PaperForge-Desktop/plugin"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func main() {
	shotsDir := flag.String("render-shots", "", "render @2x PNG verification screenshots into directory and exit")
	flag.Parse()

	if *shotsDir != "" {
		if err := renderAllShots(*shotsDir); err != nil {
			fmt.Fprintf(os.Stderr, "render shots failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("rendered screenshots to %s\n", *shotsDir)
		return
	}

	st := pfplugin.NewDemoStore()
	activeSurface := ui.NewSignal("sidebar")
	st.OnOpenSettings = func() {
		activeSurface.Set("settings")
	}
	st.Host.OnOpenCtrlO = func(tab, q string) {
		st.CtrlOTab.Set(tab)
		st.CtrlOQuery.Set(q)
		activeSurface.Set("ctrlo")
	}

	mygo.App.SetName("PaperForge Plugin Demo")
	mygo.App.SetLanguages("zh-Hans")
	mygo.App.WhenReady(func() {
		mygo.NewWindow(mygo.WindowOptions{
			Title:  "PaperForge · AsterLab Native Plugin Demo",
			Width:  1240,
			Height: 820,
			Content: ui.View(func() {
				tokens.ApplyThemes(ui.Current())
				renderDemoShell(st, activeSurface)
			}),
		})
	})
	_ = mygo.App.Run()
}

func renderDemoShell(st *pfplugin.Store, activeSurface *ui.Signal[string]) {
	tok := pfplugin.PeekTokens()

	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		pfplugin.DynamicStyle(func(t pfplugin.Tokens) s.Attr {
			return s.Background(t.Canvas)
		}),
	).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill),
			s.Padding(float32(tok.Spacing8), float32(tok.Spacing16)),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.NoShrink(true),
		).Children(func() {
			ui.Dynamic(func() {
				t := pfplugin.TrackedTokens()
				geo.SegmentIconBar(t.Tokens, activeSurface, []geo.SegmentIconOption[string]{
					{Value: "sidebar", Icon: lucide.PanelRight(), Label: "侧边栏", Short: "侧边栏"},
					{Value: "settings", Icon: lucide.Settings(), Label: "设置", Short: "设置"},
					{Value: "ctrlo", Icon: lucide.Search(), Label: "全局 ⌘O", Short: "⌘O"},
					{Value: "reader", Icon: lucide.BookOpen(), Label: "阅读批注", Short: "阅读批注"},
				}, geo.WithSegmentLabel("演示界面切换"), geo.WithSegmentMode(geo.ModeAlwaysLabel))
			})

			components.ButtonWith("独立窗口打开 PDF 阅读器", components.ButtonOptions{
				Variant:     components.ButtonOutline,
				LeadingIcon: lucide.ExternalLink(),
			}).OnClick(func() {
				pfplugin.OpenPDFReader(st, "PF0001", pfplugin.ReaderOpenOptions{})
			})
		})

		components.HairlineDivider()

		ui.Box().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Dynamic(func() {
				switch activeSurface.Get() {
				case "settings":
					pfplugin.RenderSettings(st, false, nil)
				case "ctrlo":
					pfplugin.RenderCtrlOPreview(st)
				case "reader":
					pfplugin.RenderPDFReaderBody(st)
				default:
					ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Justify(s.End)).Children(func() {
						ui.Box().Style(s.Width(tok.Space(90)), s.Height(s.Fill)).Children(func() {
							pfplugin.RenderSidebar(st, pfplugin.HostModeAsterLab)
						})
					})
				}
			})
		})
	})
}

type shotSpec struct {
	name   string
	width  float32
	height float32
	dark   bool
	setup  func(*pfplugin.Store)
	view   func(*pfplugin.Store)
}

func renderAllShots(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tokens.SetActiveLook(tokens.PresetPaper, false)

	specs := []shotSpec{
		{
			name:   "01_sidebar_collections_light.png",
			width:  360,
			height: 780,
			dark:   false,
			setup: func(st *pfplugin.Store) {
				st.SourceMode.Set("local")
				st.LocalCursor.Set("col_bone")
			},
			view: func(st *pfplugin.Store) { pfplugin.RenderSidebar(st, pfplugin.HostModeAsterLab) },
		},
		{
			name:   "02_sidebar_zotero_dark.png",
			width:  360,
			height: 780,
			dark:   true,
			setup: func(st *pfplugin.Store) {
				st.SourceMode.Set("zotero")
				st.ZoteroCursor.Set("zot_lab")
				st.AssigningPaperID.Set("PF0004")
			},
			view: func(st *pfplugin.Store) { pfplugin.RenderSidebar(st, pfplugin.HostModeAsterLab) },
		},
		{
			name:   "03_sidebar_detail_ocr_gate_light.png",
			width:  360,
			height: 780,
			dark:   false,
			setup: func(st *pfplugin.Store) {
				st.OpenPaperDetail("PF0002")
			},
			view: func(st *pfplugin.Store) { pfplugin.RenderSidebar(st, pfplugin.HostModeAsterLab) },
		},
		{
			name:   "04_settings_installed_light.png",
			width:  820,
			height: 860,
			dark:   false,
			setup:  func(_ *pfplugin.Store) {},
			view:   func(st *pfplugin.Store) { pfplugin.RenderSettings(st, false, nil) },
		},
		{
			name:   "05_settings_uninstalled_dark.png",
			width:  820,
			height: 420,
			dark:   true,
			setup: func(st *pfplugin.Store) {
				st.Installed.Set(false)
			},
			view: func(st *pfplugin.Store) { pfplugin.RenderSettings(st, false, nil) },
		},
		{
			name:   "06_ctrlo_partitioned_dark.png",
			width:  760,
			height: 680,
			dark:   true,
			setup: func(st *pfplugin.Store) {
				st.CtrlOTab.Set("all")
				st.CtrlOQuery.Set("")
			},
			view: func(st *pfplugin.Store) { pfplugin.RenderCtrlOPreview(st) },
		},
		{
			name:   "07_pdf_reader_dark_paper_notes.png",
			width:  1140,
			height: 780,
			dark:   true,
			setup: func(st *pfplugin.Store) {
				st.ReaderPaperTheme.Set("dark")
				st.ReaderViewMode.Set("bilingual")
				st.ReaderLeftTab.Set("markups")
				st.ReaderNoteOpen.Set(true)
				st.ReaderSelectedBlock.Set("blk_smith_2")
				st.TranslateSelection("Fast-relaxing GelMA-alginate hydrogels (t1/2 = 42 s)")
			},
			view: func(st *pfplugin.Store) { pfplugin.RenderPDFReaderBody(st) },
		},
		{
			name:   "08_pdf_reader_sepia_light.png",
			width:  1140,
			height: 780,
			dark:   false,
			setup: func(st *pfplugin.Store) {
				st.ReaderPaperTheme.Set("sepia")
				st.ReaderViewMode.Set("pdf")
				st.ReaderLeftTab.Set("outline")
				st.ReaderNoteOpen.Set(false)
				st.RefreshPDFDoctor()
			},
			view: func(st *pfplugin.Store) { pfplugin.RenderPDFReaderBody(st) },
		},
		{
			name:   "09_settings_mobile_402_light.png",
			width:  402,
			height: 874,
			dark:   false,
			setup: func(st *pfplugin.Store) {
				st.RefreshPDFDoctor()
			},
			view: func(st *pfplugin.Store) { pfplugin.RenderSettings(st, true, nil) },
		},
		{
			name:   "10_settings_advanced_dedup_dark.png",
			width:  820,
			height: 1320,
			dark:   true,
			setup: func(st *pfplugin.Store) {
				papers := append([]pfplugin.Paper(nil), st.Papers.Peek()...)
				papers = append(papers, pfplugin.Paper{
					ID:          "PF0001_DUP",
					CiteKey:     "smith2025gel_preprint",
					Title:       "Tunable Viscoelastic Hydrogels Accelerate Osteogenic Differentiation via YAP/TAZ Signaling",
					FirstAuthor: "Alice Smith",
					Year:        2025,
					DOI:         "10.1038/s41563-025-02104-x",
					SourceKind:  "local",
				})
				st.Papers.Set(papers)
				st.SettingsAdvancedOpen.Set(true)
				st.RefreshPDFDoctor()
				st.ScanDuplicates()
			},
			view: func(st *pfplugin.Store) { pfplugin.RenderSettings(st, false, nil) },
		},
		{
			name:   "11_sidebar_manage_basket_light.png",
			width:  360,
			height: 780,
			dark:   false,
			setup: func(st *pfplugin.Store) {
				st.Host.InsertCitation = func(string) {}
				st.SourceMode.Set("local")
				st.LocalCursor.Set("col_bone")
				st.ManagingFolder.Set(true)
				st.EditFolderName.Set("水凝胶骨再生")
				st.EditFolderColor.Set("amber")
				st.BasketOpen.Set(true)
			},
			view: func(st *pfplugin.Store) { pfplugin.RenderSidebar(st, pfplugin.HostModeAsterLab) },
		},
		{
			name:   "12_sidebar_detail_bib_delete_dark.png",
			width:  360,
			height: 780,
			dark:   true,
			setup: func(st *pfplugin.Store) {
				st.OpenPaperDetail("PF0001")
				st.DetailTab.Set(3)
				st.ConfirmDeletePaperID.Set("PF0001")
			},
			view: func(st *pfplugin.Store) { pfplugin.RenderSidebar(st, pfplugin.HostModeAsterLab) },
		},
		{
			name:   "13_ctrlo_online_candidates_dark.png",
			width:  760,
			height: 680,
			dark:   true,
			setup: func(st *pfplugin.Store) {
				st.CtrlOTab.Set("all")
				st.CtrlOQuery.Set("viscoelastic hydrogel")
				st.OnlineSearchQuery.Set("viscoelastic hydrogel")
				st.OnlineSearchResults.Set([]pfplugin.OnlineCandidate{
					{
						Paper: pfplugin.Paper{
							Title:       "Viscoelastic alginate hydrogels regulate chondrocyte mechanotransduction",
							FirstAuthor: "O. Chaudhuri",
							Authors:     []string{"O. Chaudhuri", "L. Gu", "D. Klumpers"},
							Year:        2016,
							Journal:     "Nature Materials",
							DOI:         "10.1038/nmat4489",
						},
						PDFURLs: []string{"https://europepmc.org/articles/pmc4767627?pdf=render"},
						Sources: []string{"openalex", "crossref"},
					},
					{
						Paper: pfplugin.Paper{
							Title:       "Stress-relaxing GelMA networks promote 3D osteogenic matrix deposition",
							FirstAuthor: "J. Lin",
							Authors:     []string{"J. Lin", "H. Chen"},
							Year:        2025,
							Journal:     "Advanced Materials",
							DOI:         "10.1002/adma.202501122",
						},
						Sources: []string{"crossref"},
					},
				})
			},
			view: func(st *pfplugin.Store) { pfplugin.RenderCtrlOPreview(st) },
		},
	}

	for _, sp := range specs {
		st := pfplugin.NewDemoStore()
		sp.setup(st)
		tt := ui.NewTesterWith(func() {
			tokens.ApplyThemes(ui.Current())
			sp.view(st)
		}, sp.width, sp.height, ui.TesterOptions{Dark: sp.dark})
		tt.SetScale(2)
		tt.Advance(220 * time.Millisecond)
		if u := tt.Untracked(); len(u) > 0 {
			tt.Close()
			return fmt.Errorf("%s had untracked reads: %v", sp.name, u)
		}
		img := tt.Image()
		tt.Close()
		if img == nil {
			return fmt.Errorf("%s returned nil image", sp.name)
		}
		outPath := filepath.Join(dir, sp.name)
		f, err := os.Create(outPath)
		if err != nil {
			return err
		}
		if err := png.Encode(f, img); err != nil {
			_ = f.Close()
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
	}
	return nil
}
