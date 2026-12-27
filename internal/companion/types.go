// Package companion implements the PaperForge Local Companion Protocol v1:
// discovery (~/.paperforge/companion.json), loopback + Bearer security boundary,
// 6 HTTP/SSE endpoints, magnetic dock/detach state machine, 3-tier InsertPayload
// dispatcher, and unified paper:// URI routing.
package companion

import (
	"encoding/json"
	"time"

	"github.com/LLLin000/PaperForge-Desktop/internal/engine"
)

const (
	// ProtocolVersion is the current Local Companion protocol version.
	ProtocolVersion = "1.0"
	// DefaultHTTPAddr is the preferred loopback bind address for Companion API v1.
	DefaultHTTPAddr = "127.0.0.1:18741"
	// URIScheme is the OS custom URL protocol handled by PaperForge Desktop.
	URIScheme = "paperforge://"
)

// DefaultCapabilities lists the v1 capability identifiers advertised in companion.json.
var DefaultCapabilities = []string{
	"asterlink.v1",
	"float.summon",
	"float.anchor",
	"float.hide",
	"float.expand",
	"cite.suggest",
	"cite.format",
	"paper.card",
	"paper.figure_bytes",
	"events.native",
	"events.sse",
	"host.insert",
	"host.theme",
	"host.context",
	"insert.callback",
	"paper.uri",
	"sdk.v0_1_0",
	"clipper.v1",
}

// Bounds describes a desktop window rectangle in logical/screen coordinates.
type Bounds struct {
	X        int     `json:"x"`
	Y        int     `json:"y"`
	W        int     `json:"w"`
	H        int     `json:"h"`
	DPIScale float64 `json:"dpi_scale,omitempty"`
}

// NativeIPCInfo advertises the primary OS-native AsterLink v1 Unix Domain Socket endpoint.
type NativeIPCInfo struct {
	Protocol  string `json:"protocol"`  // "asterlink/1"
	Transport string `json:"transport"` // "unix"
	Address   string `json:"address"`   // ~/.paperforge/run/asterlink.sock
}

// CompanionHandshake is written atomically (0600) to ~/.paperforge/companion.json.
type CompanionHandshake struct {
	ProtocolVersion string         `json:"protocol_version"`
	AppVersion      string         `json:"app_version,omitempty"`
	PID             int            `json:"pid"`
	StartedAt       time.Time      `json:"started_at"`
	NativeIPC       *NativeIPCInfo `json:"native_ipc,omitempty"`
	HTTPAddr        string         `json:"http_addr,omitempty"`
	MCPHTTPAddr     string         `json:"mcp_http_addr,omitempty"`
	Token           string         `json:"token"`
	URIScheme       string         `json:"uri_scheme"`
	Capabilities    []string       `json:"capabilities"`
}

// DockEdge selects which edge of the host window the floating notebook prefers.
type DockEdge string

const (
	DockEdgeRight  DockEdge = "right"
	DockEdgeLeft   DockEdge = "left"
	DockEdgeCursor DockEdge = "cursor"
	DockEdgeLast   DockEdge = "last"
)

// DockPolicy controls fallback when the preferred outer edge overflows screen work area.
type DockPolicy string

const (
	DockPolicyOutsideOrInner DockPolicy = "outside_or_inner"
	DockPolicyOutsideOnly    DockPolicy = "outside_only"
	DockPolicyInnerOnly      DockPolicy = "inner_only"
)

// FloatState tracks the floating notebook's visibility and magnetic attachment.
type FloatState string

const (
	FloatHidden   FloatState = "hidden"
	FloatDocked   FloatState = "docked"
	FloatDetached FloatState = "detached"
)

// TabID selects one of the 3 strict tabs in the Floating Companion Notebook.
type TabID string

const (
	TabSearch TabID = "search"
	TabPaper  TabID = "paper"
	TabBasket TabID = "basket"
)

// HostDescriptor identifies the calling host application and its window geometry.
type HostDescriptor struct {
	App        string     `json:"app,omitempty"`
	WindowID   string     `json:"window_id,omitempty"`
	Bounds     *Bounds    `json:"bounds,omitempty"`
	DockEdge   DockEdge   `json:"dock_edge,omitempty"`
	DockPolicy DockPolicy `json:"dock_policy,omitempty"`
}

// SummonIntent tells the floating notebook which tab, paper, page, figure, or query to show.
type SummonIntent struct {
	Tab         TabID  `json:"tab,omitempty"`
	CiteKey     string `json:"cite_key,omitempty"`
	Page        int    `json:"page,omitempty"`
	FigureID    string `json:"figure_id,omitempty"`
	Query       string `json:"query,omitempty"`
	ProjectHint string `json:"project_hint,omitempty"`
}

// InsertFormat selects the preferred citation/insertion syntax for the host.
type InsertFormat string

const (
	FormatMarkdown InsertFormat = "markdown"
	FormatLaTeX    InsertFormat = "latex"
	FormatBibTeX   InsertFormat = "bibtex"
	FormatRTF      InsertFormat = "rtf"
	FormatPlain    InsertFormat = "plain"
)

// InsertCallback registers a host-side loopback callback for Tier-1 direct insertion.
type InsertCallback struct {
	InsertURL       string       `json:"insert_url"`
	Token           string       `json:"token,omitempty"`
	PreferredFormat InsertFormat `json:"preferred_format,omitempty"`
}

// SummonRequest is the body of POST /v1/float/summon.
type SummonRequest struct {
	Host     *HostDescriptor `json:"host,omitempty"`
	Focus    string          `json:"focus,omitempty"` // "inactive" | "active"
	Pin      *bool           `json:"pin,omitempty"`
	Intent   *SummonIntent   `json:"intent,omitempty"`
	Callback *InsertCallback `json:"callback,omitempty"`
}

// AnchorRequest is the body of POST /v1/float/anchor.
type AnchorRequest struct {
	WindowID string  `json:"window_id"`
	State    string  `json:"state"` // "moved" | "resized" | "minimized" | "restored" | "closed"
	Bounds   *Bounds `json:"bounds,omitempty"`
}

// ExpandRequest is the body of POST /v1/float/expand.
type ExpandRequest struct {
	CiteKey     string `json:"cite_key,omitempty"`
	Page        int    `json:"page,omitempty"`
	FigureID    string `json:"figure_id,omitempty"`
	HighlightID string `json:"highlight_id,omitempty"`
}

// InsertKind categorizes a host-insertion payload.
type InsertKind string

const (
	InsertCitation      InsertKind = "citation"
	InsertEvidenceQuote InsertKind = "evidence_quote"
	InsertFigureCard    InsertKind = "figure_card"
	InsertMethodSnippet InsertKind = "method_snippet"
	InsertBibliography  InsertKind = "bibliography"
)

// QuotePayload carries bilingual evidence excerpt provenance.
type QuotePayload struct {
	En      string `json:"en,omitempty"`
	Zh      string `json:"zh,omitempty"`
	Page    int    `json:"page,omitempty"`
	Section string `json:"section,omitempty"`
}

// FigurePayload carries extracted figure metadata and absolute path for host insertion.
type FigurePayload struct {
	ID      string `json:"id"`
	Label   string `json:"label,omitempty"`
	Caption string `json:"caption,omitempty"`
	AbsPath string `json:"abs_path,omitempty"`
}

// ProvenancePayload carries verifiable academic source identifiers.
type ProvenancePayload struct {
	DOI      string `json:"doi,omitempty"`
	PaperURI string `json:"paper_uri,omitempty"`
}

// InsertPayload is the unified multi-format structure sent to Tier-1 host callbacks
// or formatted for Tier-3 smart clipboard fallback.
type InsertPayload struct {
	Kind            InsertKind         `json:"kind"`
	CiteKey         string             `json:"cite_key"`
	PreferredFormat InsertFormat       `json:"preferred_format,omitempty"`
	Markdown        string             `json:"markdown,omitempty"`
	LaTeX           string             `json:"latex,omitempty"`
	Plain           string             `json:"plain,omitempty"`
	BibTeX          string             `json:"bibtex,omitempty"`
	Quote           *QuotePayload      `json:"quote,omitempty"`
	Figure          *FigurePayload     `json:"figure,omitempty"`
	Provenance      *ProvenancePayload `json:"provenance,omitempty"`
}

// SSEEvent is pushed to connected GET /v1/events subscribers.
type SSEEvent struct {
	ID    uint64          `json:"id"`
	Event string          `json:"event"`
	Data  json.RawMessage `json:"data"`
}

// HealthResponse is returned by GET /v1/health.
type HealthResponse struct {
	Ok              bool       `json:"ok"`
	ProtocolVersion string     `json:"protocol_version"`
	PID             int        `json:"pid"`
	FloatState      FloatState `json:"float_state"`
	Pinned          bool       `json:"pinned"`
	ActiveTab       TabID      `json:"active_tab"`
	ActiveCiteKey   string     `json:"active_cite_key,omitempty"`
}

// CiteSuggestResponse is returned by GET /v1/cite/suggest.
type CiteSuggestResponse struct {
	Ok            bool                    `json:"ok"`
	Query         string                  `json:"query"`
	ModeEffective string                  `json:"mode_effective"`
	DurationMS    int64                   `json:"duration_ms"`
	Items         []engine.CiteSuggestion `json:"items"`
}

// PaperCardResponse is returned by GET /v1/papers/{cite_key}/card.
type PaperCardResponse struct {
	Ok   bool              `json:"ok"`
	Card *engine.PaperCard `json:"card"`
}
