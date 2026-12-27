package companion

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// PaperURIKind identifies the resolved resource target of a paper:// URI.
type PaperURIKind string

const (
	PaperURISearch  PaperURIKind = "search"
	PaperURIDoc     PaperURIKind = "doc"
	PaperURISummary PaperURIKind = "summary"
	PaperURIPage    PaperURIKind = "page"
	PaperURIFigures PaperURIKind = "figures"
	PaperURIBibTeX  PaperURIKind = "bibtex"
)

// PaperURI is the parsed representation of unified human/agent `paper://` URIs:
//   - paper://search?q=MRSA+biofilm&mode=hybrid&limit=5
//   - paper://doc/smith2025gel
//   - paper://doc/smith2025gel/summary
//   - paper://doc/smith2025gel/page/4
//   - paper://doc/smith2025gel/figures[/figure_002]
//   - paper://doc/smith2025gel/bibtex
type PaperURI struct {
	Kind     PaperURIKind `json:"kind"`
	CiteKey  string       `json:"cite_key,omitempty"`
	Page     int          `json:"page,omitempty"`
	FigureID string       `json:"figure_id,omitempty"`
	Query    string       `json:"query,omitempty"`
	Mode     string       `json:"mode,omitempty"`
	Limit    int          `json:"limit,omitempty"`
}

// ParsePaperURI parses and validates a paper:// URI string.
func ParsePaperURI(raw string) (PaperURI, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return PaperURI{}, fmt.Errorf("invalid paper uri: %w", err)
	}
	if !strings.EqualFold(u.Scheme, "paper") {
		return PaperURI{}, fmt.Errorf("expected paper:// scheme, got %q", u.Scheme)
	}
	host := strings.ToLower(strings.TrimSpace(u.Host))
	switch host {
	case "search":
		q := u.Query()
		res := PaperURI{
			Kind:  PaperURISearch,
			Query: strings.TrimSpace(q.Get("q")),
			Mode:  strings.ToLower(strings.TrimSpace(q.Get("mode"))),
		}
		if res.Mode == "" {
			res.Mode = "hybrid"
		}
		if limStr := strings.TrimSpace(q.Get("limit")); limStr != "" {
			if n, convErr := strconv.Atoi(limStr); convErr == nil && n > 0 {
				res.Limit = n
			}
		}
		if res.Limit == 0 {
			res.Limit = 8
		}
		return res, nil

	case "doc":
		trimmed := strings.Trim(u.Path, "/")
		if trimmed == "" {
			return PaperURI{}, fmt.Errorf("paper://doc URI missing cite_key")
		}
		segs := strings.Split(trimmed, "/")
		citeKey := strings.TrimSpace(segs[0])
		if citeKey == "" {
			return PaperURI{}, fmt.Errorf("paper://doc URI missing cite_key")
		}
		if len(segs) == 1 {
			return PaperURI{Kind: PaperURIDoc, CiteKey: citeKey}, nil
		}
		switch strings.ToLower(segs[1]) {
		case "summary":
			return PaperURI{Kind: PaperURISummary, CiteKey: citeKey}, nil
		case "bibtex":
			return PaperURI{Kind: PaperURIBibTeX, CiteKey: citeKey}, nil
		case "figures":
			figID := ""
			if len(segs) >= 3 {
				figID = strings.TrimSpace(segs[2])
			}
			return PaperURI{Kind: PaperURIFigures, CiteKey: citeKey, FigureID: figID}, nil
		case "page":
			if len(segs) < 3 {
				return PaperURI{}, fmt.Errorf("paper://doc/%s/page requires page number", citeKey)
			}
			p, convErr := strconv.Atoi(strings.TrimSpace(segs[2]))
			if convErr != nil || p < 1 {
				return PaperURI{}, fmt.Errorf("invalid page number %q", segs[2])
			}
			return PaperURI{Kind: PaperURIPage, CiteKey: citeKey, Page: p}, nil
		default:
			return PaperURI{}, fmt.Errorf("unsupported paper://doc subresource %q", segs[1])
		}

	default:
		return PaperURI{}, fmt.Errorf("unsupported paper:// target %q", host)
	}
}

// ToSummonIntent converts a parsed PaperURI into a Floating Notebook SummonIntent.
func (p PaperURI) ToSummonIntent() SummonIntent {
	switch p.Kind {
	case PaperURISearch:
		return SummonIntent{Tab: TabSearch, Query: p.Query}
	case PaperURIPage:
		return SummonIntent{Tab: TabPaper, CiteKey: p.CiteKey, Page: p.Page}
	case PaperURIFigures:
		return SummonIntent{Tab: TabPaper, CiteKey: p.CiteKey, FigureID: p.FigureID}
	default:
		return SummonIntent{Tab: TabPaper, CiteKey: p.CiteKey}
	}
}
