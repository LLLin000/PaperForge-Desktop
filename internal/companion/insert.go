package companion

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/LLLin000/PaperForge-Desktop/internal/engine"
	"github.com/LLLin000/PaperForge-Desktop/pkg/asterlink"
)

// ClipboardWriter abstracts Tier-3 OS clipboard insertion so tests stay headless.
type ClipboardWriter interface {
	WriteText(text string) error
}

// DispatchOutcome reports which tier delivered an insertion and the localized user notice.
type DispatchOutcome struct {
	Tier         int          `json:"tier"` // 0 = AsterLink native RPC, 1 = HTTP callback, 3 = smart clipboard
	Format       InsertFormat `json:"format"`
	DeliveredTxt string       `json:"delivered_text,omitempty"`
	Notice       string       `json:"notice"`
	FallbackErr  string       `json:"fallback_err,omitempty"`
}

// Dispatcher executes PaperForge -> Host insertion across the full degradation ladder:
//   - Tier 0: AsterLink v1 full-duplex `host.insert` RPC over live UDS (AsterLab / AsterSuite)
//   - Tier 1: Loopback HTTP callback (`POST callback.insert_url`, VS Code / Obsidian)
//   - Tier 3: Host-aware smart clipboard fallback (Word / WPS / Overleaf / PPT)
type Dispatcher struct {
	httpClient *http.Client
	clipboard  ClipboardWriter
}

// NewDispatcher creates an InsertPayload dispatcher.
func NewDispatcher(clip ClipboardWriter) *Dispatcher {
	return &Dispatcher{
		httpClient: &http.Client{Timeout: 2 * time.Second},
		clipboard:  clip,
	}
}

// BuildCitationPayload constructs a multi-format InsertPayload for a paper card.
func BuildCitationPayload(card engine.PaperCard, preferred InsertFormat) InsertPayload {
	if preferred == "" {
		preferred = FormatMarkdown
	}
	key := strings.TrimSpace(card.CiteKey)
	if key == "" {
		key = strings.TrimSpace(card.ZoteroKey)
	}
	plain := formatAuthorYearPlain(card.Authors, card.Year, key)
	bib := strings.TrimSpace(card.BibTeX)
	if bib == "" {
		bib = BuildBibTeX(card)
	}
	uri := strings.TrimSpace(card.PaperURI)
	if uri == "" && key != "" {
		uri = "paper://doc/" + key
	}
	return InsertPayload{
		Kind:            InsertCitation,
		CiteKey:         key,
		PreferredFormat: preferred,
		Markdown:        fmt.Sprintf("[@%s]", key),
		LaTeX:           fmt.Sprintf(`\cite{%s}`, key),
		Plain:           plain,
		BibTeX:          bib,
		Provenance: &ProvenancePayload{
			DOI:      card.DOI,
			PaperURI: uri,
		},
	}
}

// TextForFormat selects the rendered string representation of payload for fmtKind.
func TextForFormat(p InsertPayload, fmtKind InsertFormat) string {
	switch fmtKind {
	case FormatLaTeX:
		if p.LaTeX != "" {
			return p.LaTeX
		}
	case FormatBibTeX:
		if p.BibTeX != "" {
			return p.BibTeX
		}
	case FormatPlain, FormatRTF:
		if p.Plain != "" {
			return p.Plain
		}
	}
	if p.Markdown != "" {
		return p.Markdown
	}
	if p.Plain != "" {
		return p.Plain
	}
	return p.CiteKey
}

// Dispatch attempts Tier 1 HTTP callback -> Tier 3 smart clipboard (preserved convenience helper).
func (d *Dispatcher) Dispatch(ctx context.Context, cb *InsertCallback, payload InsertPayload) (DispatchOutcome, error) {
	return d.DispatchWithPeer(ctx, nil, cb, payload)
}

// DispatchWithPeer attempts Tier 0 (AsterLink native `host.insert` on live UDS),
// then Tier 1 (loopback HTTP callback), and degrades cleanly to Tier 3 smart clipboard.
func (d *Dispatcher) DispatchWithPeer(ctx context.Context, peer *asterlink.Session, cb *InsertCallback, payload InsertPayload) (DispatchOutcome, error) {
	format := payload.PreferredFormat
	if peer != nil && peer.Hello().PreferredFormat != "" {
		format = InsertFormat(peer.Hello().PreferredFormat)
	} else if cb != nil && cb.PreferredFormat != "" {
		format = cb.PreferredFormat
	}
	if format == "" {
		format = FormatMarkdown
	}
	payload.PreferredFormat = format

	var fallbackErr string
	// Tier 0: Native AsterLink full-duplex RPC over live Unix Domain Socket.
	if peer != nil {
		tctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		var ack struct {
			Inserted bool `json:"inserted"`
		}
		err := peer.Call(tctx, "host.insert", payload, &ack)
		cancel()
		if err == nil {
			txt := TextForFormat(payload, format)
			return DispatchOutcome{
				Tier:         0,
				Format:       format,
				DeliveredTxt: txt,
				Notice:       fmt.Sprintf("已直插引文 %s", txt),
			}, nil
		}
		fallbackErr = err.Error()
	}

	// Tier 1: Loopback HTTP callback (VS Code / Obsidian / Office JS).
	if cb != nil && strings.TrimSpace(cb.InsertURL) != "" {
		if err := d.postCallback(ctx, cb, payload); err == nil {
			txt := TextForFormat(payload, format)
			return DispatchOutcome{
				Tier:         1,
				Format:       format,
				DeliveredTxt: txt,
				Notice:       fmt.Sprintf("已插入引文 %s", txt),
			}, nil
		} else {
			fallbackErr = err.Error()
		}
	}

	// Tier 3: Host-aware smart clipboard.
	txt := TextForFormat(payload, format)
	if d.clipboard == nil {
		if fallbackErr != "" {
			return DispatchOutcome{Tier: 3, Format: format, FallbackErr: fallbackErr}, errors.New(fallbackErr)
		}
		return DispatchOutcome{Tier: 3, Format: format}, errors.New("clipboard writer not configured")
	}
	if err := d.clipboard.WriteText(txt); err != nil {
		return DispatchOutcome{Tier: 3, Format: format, FallbackErr: fallbackErr}, err
	}
	return DispatchOutcome{
		Tier:         3,
		Format:       format,
		DeliveredTxt: txt,
		Notice:       clipboardNoticeForFormat(format),
		FallbackErr:  fallbackErr,
	}, nil
}

func (d *Dispatcher) postCallback(ctx context.Context, cb *InsertCallback, payload InsertPayload) error {
	// Strict anti-SSRF guard: host callback MUST be loopback http://.
	if _, err := engine.ValidateLoopbackURL(cb.InsertURL); err != nil {
		return fmt.Errorf("callback url rejected: %w", err)
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cb.InsertURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if tok := strings.TrimSpace(cb.Token); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := d.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("host callback returned HTTP %d", resp.StatusCode)
	}
	return nil
}

func clipboardNoticeForFormat(f InsertFormat) string {
	switch f {
	case FormatLaTeX:
		return "已复制 LaTeX 引文"
	case FormatBibTeX:
		return "已复制 BibTeX 条目"
	case FormatPlain, FormatRTF:
		return "已复制参考文献引文"
	default:
		return "已复制 Markdown 引文"
	}
}

func formatAuthorYearPlain(authors []string, year int, fallbackKey string) string {
	var first string
	if len(authors) > 0 {
		a := strings.TrimSpace(authors[0])
		if idx := strings.Index(a, ","); idx > 0 {
			first = strings.TrimSpace(a[:idx])
		} else {
			parts := strings.Fields(a)
			if len(parts) > 0 {
				first = parts[len(parts)-1]
			}
		}
	}
	if first == "" {
		first = fallbackKey
	} else if len(authors) > 1 {
		first += " et al."
	}
	if year > 0 {
		return fmt.Sprintf("(%s, %d)", first, year)
	}
	return fmt.Sprintf("(%s)", first)
}

// BuildBibTeX synthesizes a clean BibTeX entry from a PaperCard when none is cached.
func BuildBibTeX(card engine.PaperCard) string {
	key := strings.TrimSpace(card.CiteKey)
	if key == "" {
		key = strings.TrimSpace(card.ZoteroKey)
	}
	if key == "" {
		key = "unknown"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "@article{%s,\n", key)
	if card.Title != "" {
		fmt.Fprintf(&b, "  title = {%s},\n", card.Title)
	}
	if len(card.Authors) > 0 {
		fmt.Fprintf(&b, "  author = {%s},\n", strings.Join(card.Authors, " and "))
	}
	if card.Venue != "" {
		fmt.Fprintf(&b, "  journal = {%s},\n", card.Venue)
	}
	if card.Year > 0 {
		fmt.Fprintf(&b, "  year = {%d},\n", card.Year)
	}
	if card.DOI != "" {
		fmt.Fprintf(&b, "  doi = {%s},\n", card.DOI)
	}
	b.WriteString("}")
	return b.String()
}

// ExportBibliography formats a Citation Basket in "bibtex", "ris", or "nature" style.
func ExportBibliography(cards []engine.PaperCard, style string) string {
	var parts []string
	switch strings.ToLower(strings.TrimSpace(style)) {
	case "ris":
		for _, c := range cards {
			var b strings.Builder
			b.WriteString("TY  - JOUR\n")
			if c.Title != "" {
				fmt.Fprintf(&b, "TI  - %s\n", c.Title)
			}
			for _, a := range c.Authors {
				fmt.Fprintf(&b, "AU  - %s\n", a)
			}
			if c.Venue != "" {
				fmt.Fprintf(&b, "JO  - %s\n", c.Venue)
			}
			if c.Year > 0 {
				fmt.Fprintf(&b, "PY  - %d\n", c.Year)
			}
			if c.DOI != "" {
				fmt.Fprintf(&b, "DO  - %s\n", c.DOI)
			}
			b.WriteString("ER  -")
			parts = append(parts, b.String())
		}
		return strings.Join(parts, "\n\n")
	case "nature", "biomaterials", "formatted":
		for i, c := range cards {
			auth := strings.Join(c.Authors, ", ")
			if len(c.Authors) > 3 {
				auth = c.Authors[0] + " et al."
			}
			line := fmt.Sprintf("%d. %s. %s. %s (%d).", i+1, auth, c.Title, c.Venue, c.Year)
			if c.DOI != "" {
				line += " https://doi.org/" + c.DOI
			}
			parts = append(parts, line)
		}
		return strings.Join(parts, "\n")
	default: // bibtex
		for _, c := range cards {
			bib := strings.TrimSpace(c.BibTeX)
			if bib == "" {
				bib = BuildBibTeX(c)
			}
			parts = append(parts, bib)
		}
		return strings.Join(parts, "\n\n")
	}
}
