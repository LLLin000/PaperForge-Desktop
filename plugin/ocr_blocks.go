package plugin

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	asterlink "github.com/LLLin000/AsterLink"
)

var (
	ocrPageCommentRe = regexp.MustCompile(`(?i)<!--\s*page\s*[:=]\s*(\d+)\s*-->`)
	ocrFigureImgRe   = regexp.MustCompile(`^!\[([^\]]*)\]\(([^)]+)\)$`)
	ocrFigureCapRe   = regexp.MustCompile(`(?i)^((?:fig(?:ure)?\.?|table|图|表)\s*[0-9A-Za-z.-]+)\s*[:：.\-—·]?\s*(.*)$`)
)

// parsePaperURI accepts BOTH canonical AsterLink URIs and Rust library back-anchors:
//   - paper://doc/<citekey>/page/<n>[?annot=<id>]
//   - paper://<citekey>?p=<n>&annot=<id>
//   - paper://<citekey>?page=<n>&annot=<id>
//   - paper://<citekey>
func parsePaperURI(rawURI string) (citeKey string, page int, annotID string, ok bool) {
	trimmed := strings.TrimSpace(rawURI)
	trimmed = strings.TrimRight(trimmed, ".,;)>]\"'")
	if trimmed == "" || !strings.HasPrefix(strings.ToLower(trimmed), "paper://") {
		return "", 0, "", false
	}

	// 1. Canonical AsterLink format: paper://doc/<citekey>/page/<n> (with optional ?annot=<id>).
	basePart := trimmed
	var queryVals url.Values
	if qIdx := strings.IndexByte(trimmed, '?'); qIdx >= 0 {
		basePart = trimmed[:qIdx]
		if parsedQ, err := url.ParseQuery(trimmed[qIdx+1:]); err == nil {
			queryVals = parsedQ
		}
	}
	if parsed, err := asterlink.ParsePaperURI(basePart); err == nil && strings.TrimSpace(parsed.CiteKey) != "" {
		pg := parsed.Page
		if pg < 1 && queryVals != nil {
			pg = parsePositivePage(queryVals.Get("p"), queryVals.Get("page"))
		}
		if pg < 1 {
			pg = 1
		}
		aid := ""
		if queryVals != nil {
			aid = strings.TrimSpace(queryVals.Get("annot"))
			if aid == "" {
				aid = strings.TrimSpace(queryVals.Get("annotation"))
			}
		}
		return strings.TrimSpace(parsed.CiteKey), pg, aid, true
	}

	// 2. Rust library back-anchor format: paper://<citekey>?p=<n>&annot=<id>
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", 0, "", false
	}
	hostKey := strings.TrimSpace(u.Host)
	pathParts := nonEmptyPathSegments(u.Path)
	if strings.EqualFold(hostKey, "doc") && len(pathParts) > 0 {
		citeKey = pathParts[0]
		for i := 1; i+1 < len(pathParts); i++ {
			if strings.EqualFold(pathParts[i], "page") {
				if n, nerr := strconv.Atoi(pathParts[i+1]); nerr == nil && n > 0 {
					page = n
				}
			}
		}
	} else if hostKey != "" {
		citeKey = hostKey
	} else if len(pathParts) > 0 {
		citeKey = pathParts[0]
	}
	if citeKey == "" {
		return "", 0, "", false
	}

	q := u.Query()
	if page < 1 {
		page = parsePositivePage(q.Get("p"), q.Get("page"))
	}
	if page < 1 {
		page = 1
	}
	annotID = strings.TrimSpace(q.Get("annot"))
	if annotID == "" {
		annotID = strings.TrimSpace(q.Get("annotation"))
	}
	return citeKey, page, annotID, true
}

func parsePositivePage(vals ...string) int {
	for _, raw := range vals {
		if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && n > 0 {
			return n
		}
	}
	return 0
}

func nonEmptyPathSegments(p string) []string {
	raw := strings.Split(strings.Trim(p, "/"), "/")
	var out []string
	for _, seg := range raw {
		if s := strings.TrimSpace(seg); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// buildOCRProviderConfig maps PluginConfig into PaperForge-ocr CLI provider & provider_config.
func buildOCRProviderConfig(cfg PluginConfig, resolveRole func(role string) string) (string, map[string]any, error) {
	norm := cfg.Normalize()
	switch norm.OCRBackend {
	case "mineru":
		tok := strings.TrimSpace(norm.MineruToken)
		if tok == "" {
			tok = strings.TrimSpace(os.Getenv("PAPERFORGE_MINERU_TOKEN"))
		}
		if tok == "" {
			tok = strings.TrimSpace(os.Getenv("MINERU_API_KEY"))
		}
		if tok == "" {
			return "", nil, fmt.Errorf("未配置 MinerU API Token，请在设置中填写后重试")
		}
		return "mineru", map[string]any{"token": tok}, nil
	case "vlm_role":
		role := ""
		if resolveRole != nil {
			role = strings.TrimSpace(resolveRole("ocr"))
		}
		if role == "" {
			return "", nil, fmt.Errorf("尚未在 AsterLab「模型与角色」中绑定 ocr 视觉角色")
		}
		return "", nil, fmt.Errorf("视觉模型角色（%s）暂需通过 PaddleOCR 或 MinerU 云端解析通道执行结构化 PDF 提取，请在设置中切换解析服务", role)
	default: // paddleocr
		apiURL := strings.TrimSpace(norm.PaddleURL)
		if apiURL == "" {
			apiURL = strings.TrimSpace(os.Getenv("PAPERFORGE_PADDLE_URL"))
		}
		tok := strings.TrimSpace(norm.PaddleToken)
		if tok == "" {
			tok = strings.TrimSpace(os.Getenv("PAPERFORGE_PADDLE_TOKEN"))
		}
		if apiURL == "" || tok == "" {
			return "", nil, fmt.Errorf("未完整配置 PaddleOCR API 地址或 Token，请在设置中补齐")
		}
		pCfg := map[string]any{"token": tok}
		if u, err := url.Parse(apiURL); err == nil && (u.Path == "" || u.Path == "/") {
			pCfg["base_url"] = strings.TrimRight(apiURL, "/")
		} else {
			pCfg["job_url"] = strings.TrimRight(apiURL, "/")
		}
		return "paddleocr", pCfg, nil
	}
}

// ocrBundleDirFor returns `<vaultDir>/ocr/<safeCiteKey>` for storing OCR outputs outside any workspace.
func ocrBundleDirFor(vaultDir string, p Paper) string {
	base := strings.TrimSpace(vaultDir)
	if base == "" {
		base = DefaultVaultDir()
	}
	ck := strings.TrimSpace(p.EffectiveCiteKey())
	if ck == "" {
		ck = "doc"
	}
	safe := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			return r
		}
		return '_'
	}, ck)
	return filepath.Join(base, "ocr", safe)
}

// parseOCRMarkdownBlocks converts OCR-exported fulltext Markdown into interactive StructuredBlocks
// (sections, prose paragraphs, and figure captions) for Detail Workbench and Darkline Reader.
func parseOCRMarkdownBlocks(paperID, mdContent string) []StructuredBlock {
	lines := strings.Split(strings.ReplaceAll(mdContent, "\r\n", "\n"), "\n")
	var blocks []StructuredBlock
	var paraLines []string
	curHeading := ""
	curPage := 1
	seq := 0

	flushParagraph := func() {
		text := strings.TrimSpace(strings.Join(paraLines, " "))
		paraLines = paraLines[:0]
		if text == "" {
			return
		}
		seq++
		blk := StructuredBlock{
			ID:      fmt.Sprintf("ocr_%s_%d", paperID, seq),
			Page:    curPage,
			Heading: curHeading,
			Source:  text,
		}
		if m := ocrFigureCapRe.FindStringSubmatch(text); len(m) == 3 {
			blk.FigureLabel = fmt.Sprintf("%s · p.%d", strings.TrimSpace(m[1]), curPage)
			capText := strings.TrimSpace(m[2])
			if capText == "" {
				capText = text
			}
			blk.FigureCaption = capText
		}
		blocks = append(blocks, blk)
		curHeading = ""
	}

	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if m := ocrPageCommentRe.FindStringSubmatch(line); len(m) == 2 {
			flushParagraph()
			if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
				curPage = n
			}
			continue
		}
		if line == "" {
			flushParagraph()
			continue
		}
		if strings.HasPrefix(line, "#") {
			flushParagraph()
			curHeading = strings.TrimSpace(strings.TrimLeft(line, "#"))
			continue
		}
		if m := ocrFigureImgRe.FindStringSubmatch(line); len(m) == 3 {
			flushParagraph()
			alt := strings.TrimSpace(m[1])
			if alt == "" {
				alt = filepath.Base(strings.TrimSpace(m[2]))
			}
			seq++
			blocks = append(blocks, StructuredBlock{
				ID:            fmt.Sprintf("ocr_%s_%d", paperID, seq),
				Page:          curPage,
				Heading:       curHeading,
				Source:        alt,
				FigureLabel:   fmt.Sprintf("Figure %d · p.%d", seq, curPage),
				FigureCaption: alt,
			})
			curHeading = ""
			continue
		}
		paraLines = append(paraLines, line)
	}
	flushParagraph()
	return blocks
}
