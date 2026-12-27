package winprobe

import (
	"testing"

	"github.com/LLLin000/PaperForge-Desktop/internal/companion"
)

func TestActiveWindowFormatAndHostLabels(t *testing.T) {
	cases := []struct {
		win        ActiveWindow
		nativeConn bool
		nativeApp  string
		wantFmt    companion.InsertFormat
		wantLabel  string
	}{
		{
			win:        ActiveWindow{AppName: "AsterLab.exe", WindowTitle: "HydroGel-AB.asterml"},
			nativeConn: true,
			nativeApp:  "asterlab",
			wantFmt:    companion.FormatMarkdown,
			wantLabel:  "插入 AsterLab",
		},
		{
			win:       ActiveWindow{AppName: "chrome.exe", WindowTitle: "Manuscript.tex - Overleaf, Online LaTeX Editor"},
			wantFmt:   companion.FormatLaTeX,
			wantLabel: "复制 LaTeX",
		},
		{
			win:       ActiveWindow{AppName: "WINWORD.EXE", WindowTitle: "Draft_v4.docx - Word"},
			wantFmt:   companion.FormatPlain,
			wantLabel: "复制引文 (Word)",
		},
		{
			win:       ActiveWindow{AppName: "Code.exe", WindowTitle: "methods.tex - Visual Studio Code"},
			wantFmt:   companion.FormatLaTeX,
			wantLabel: "复制 LaTeX",
		},
	}

	for _, tc := range cases {
		if got := tc.win.InferFormat(); got != tc.wantFmt {
			t.Fatalf("%+v InferFormat() = %q, want %q", tc.win, got, tc.wantFmt)
		}
		if got := tc.win.HostLabel(tc.nativeConn, tc.nativeApp); got != tc.wantLabel {
			t.Fatalf("%+v HostLabel() = %q, want %q", tc.win, got, tc.wantLabel)
		}
	}
}

func TestProbeForegroundNeverPanicsInHeadlessEnv(t *testing.T) {
	w := ProbeForeground()
	_ = w.InferFormat()
}
