package sdk

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Protocol version implemented by this package (1:1 with paperforge-protocol 0.1.0).
const ProtocolVersion = "0.1.0"

// RunResult status values.
const (
	StatusSucceeded = "succeeded"
	StatusPartial   = "partial"
	StatusFailed    = "failed"
	StatusCancelled = "cancelled"
)

// Event state values.
const (
	EventStarted   = "started"
	EventProgress  = "progress"
	EventDone      = "done"
	EventFailed    = "failed"
	EventCancelled = "cancelled"
)

// Standard PaperForge SDK Protocol 0.1.0 error codes (all 18 codes).
const (
	ErrInvalidInput       = "invalid_input"
	ErrUnsupported        = "unsupported"
	ErrNotInstalled       = "not_installed"
	ErrNotFound           = "not_found"
	ErrPermissionDenied   = "permission_denied"
	ErrAuthMissing        = "auth_missing"
	ErrConfigError        = "config_error"
	ErrProviderError      = "provider_error"
	ErrRateLimited        = "rate_limited"
	ErrTimeout            = "timeout"
	ErrNetworkError       = "network_error"
	ErrVerificationFailed = "verification_failed"
	ErrNotEntitled        = "not_entitled"
	ErrManualRequired     = "manual_required"
	ErrNoOAVersion        = "no_oa_version"
	ErrBlockedByHost      = "blocked_by_host"
	ErrCancelled          = "cancelled"
	ErrInternal           = "internal"
)

// Standard Artifact roles defined by Protocol 0.1.0.
const (
	RoleSourcePDF          = "source_pdf"
	RoleSourceDocument     = "source_document"
	RoleGeneratedPDF       = "generated_pdf"
	RoleDocumentBundle     = "document_bundle"
	RoleOCRRaw             = "ocr_raw"
	RoleOCRIR              = "ocr_ir"
	RoleOCRManifest        = "ocr_manifest"
	RoleMarkdown           = "markdown"
	RoleLayoutJSON         = "layout_json"
	RoleTranslationJSON    = "translation_json"
	RoleTranslationCache   = "translation_cache"
	RoleTranslatedPDF      = "translated_pdf"
	RolePreviewPNG         = "preview_png"
	RolePaperForgeBundle   = "paperforge_bundle"
	RolePaperForgeManifest = "paperforge_manifest"
	RoleCanonicalJSON      = "canonical_json"
	RoleOCRPayload         = "ocr_payload"
	RoleSearchResultsJSON  = "search_results_json"
	RoleIdentifierQueue    = "identifier_queue"
	RoleCitations          = "citations"
	RoleSupplementary      = "supplementary"
)

const (
	defaultArtifactMediaType = "application/octet-stream"
	directoryMediaType       = "inode/directory"
)

// Artifact describes a file or directory produced or materialized by a tool.
type Artifact struct {
	Role      string         `json:"role"`
	Path      string         `json:"path"`
	MediaType string         `json:"media_type"`
	Bytes     *uint64        `json:"bytes,omitempty"`
	SHA256    string         `json:"sha256,omitempty"`
	Metadata  map[string]any `json:"metadata,omitempty"`
}

// UnmarshalJSON applies the protocol default media_type when omitted.
func (a *Artifact) UnmarshalJSON(data []byte) error {
	type alias Artifact
	var tmp alias
	if err := json.Unmarshal(data, &tmp); err != nil {
		return err
	}
	if tmp.MediaType == "" {
		tmp.MediaType = defaultArtifactMediaType
	}
	*a = Artifact(tmp)
	return nil
}

// ErrorInfo carries machine-readable failure details inside a RunResult.
type ErrorInfo struct {
	Code        string         `json:"code"`
	Message     string         `json:"message"`
	Stage       string         `json:"stage,omitempty"`
	Retryable   bool           `json:"retryable"`
	Remediation string         `json:"remediation,omitempty"`
	Details     map[string]any `json:"details,omitempty"`
}

// Error implements the standard error interface.
func (e *ErrorInfo) Error() string {
	if e == nil {
		return ""
	}
	if e.Message == "" {
		return e.Code
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// PaperForgeError wraps a non-OK RunResult as a Go error.
type PaperForgeError struct {
	Result RunResult
}

// Error implements the standard error interface.
func (e *PaperForgeError) Error() string {
	if e == nil {
		return ""
	}
	if e.Result.Error != nil {
		return e.Result.Error.Error()
	}
	return fmt.Sprintf("%s run %s", e.Result.Tool, e.Result.Status)
}

// Unwrap returns the underlying ErrorInfo when present so errors.As works cleanly.
func (e *PaperForgeError) Unwrap() error {
	if e == nil || e.Result.Error == nil {
		return nil
	}
	return e.Result.Error
}

// RunResult is the unified result envelope returned by every SDK run.
type RunResult struct {
	ProtocolVersion string         `json:"protocol_version"`
	Tool            string         `json:"tool"`
	ToolVersion     string         `json:"tool_version"`
	JobID           string         `json:"job_id"`
	Status          string         `json:"status"`
	Artifacts       []Artifact     `json:"artifacts"`
	Metrics         map[string]any `json:"metrics,omitempty"`
	Warnings        []string       `json:"warnings,omitempty"`
	Error           *ErrorInfo     `json:"error"`
	Metadata        map[string]any `json:"metadata,omitempty"`
}

// MarshalJSON ensures ProtocolVersion defaults to 0.1.0 and Artifacts always serializes as [].
func (r RunResult) MarshalJSON() ([]byte, error) {
	type alias RunResult
	cp := alias(r)
	if cp.ProtocolVersion == "" {
		cp.ProtocolVersion = ProtocolVersion
	}
	if cp.Artifacts == nil {
		cp.Artifacts = []Artifact{}
	}
	return json.Marshal(cp)
}

// UnmarshalJSON applies protocol defaults when omitted on the wire.
func (r *RunResult) UnmarshalJSON(data []byte) error {
	type alias RunResult
	var tmp alias
	if err := json.Unmarshal(data, &tmp); err != nil {
		return err
	}
	if tmp.ProtocolVersion == "" {
		tmp.ProtocolVersion = ProtocolVersion
	}
	if tmp.Artifacts == nil {
		tmp.Artifacts = []Artifact{}
	}
	*r = RunResult(tmp)
	return nil
}

// IsOK reports whether the operation succeeded or produced partial usable output.
func (r RunResult) IsOK() bool {
	return r.Status == StatusSucceeded || r.Status == StatusPartial
}

// Artifact returns a pointer to the first artifact matching role, or nil.
func (r RunResult) Artifact(role string) *Artifact {
	for i := range r.Artifacts {
		if r.Artifacts[i].Role == role {
			cp := r.Artifacts[i]
			return &cp
		}
	}
	return nil
}

// ArtifactsOf returns all artifacts matching role in order.
func (r RunResult) ArtifactsOf(role string) []Artifact {
	var out []Artifact
	for _, a := range r.Artifacts {
		if a.Role == role {
			out = append(out, a)
		}
	}
	return out
}

// Err returns nil if IsOK(), otherwise a *PaperForgeError wrapping this RunResult.
func (r RunResult) Err() error {
	if r.IsOK() {
		return nil
	}
	return &PaperForgeError{Result: r}
}

// ToolRequest is an operation request passed to Client.Run.
type ToolRequest struct {
	ProtocolVersion string         `json:"protocol_version"`
	Operation       string         `json:"operation"`
	Input           map[string]any `json:"input"`
	OutputDir       string         `json:"output_dir,omitempty"`
	Options         map[string]any `json:"options"`
	Metadata        map[string]any `json:"metadata"`
	JobID           string         `json:"job_id,omitempty"`
}

// MarshalJSON ensures protocol_version and empty JSON object fields conform to schema.
func (req ToolRequest) MarshalJSON() ([]byte, error) {
	type alias ToolRequest
	cp := alias(req)
	if cp.ProtocolVersion == "" {
		cp.ProtocolVersion = ProtocolVersion
	}
	if cp.Input == nil {
		cp.Input = map[string]any{}
	}
	if cp.Options == nil {
		cp.Options = map[string]any{}
	}
	if cp.Metadata == nil {
		cp.Metadata = map[string]any{}
	}
	return json.Marshal(cp)
}

// UnmarshalJSON applies protocol defaults when omitted on the wire.
func (req *ToolRequest) UnmarshalJSON(data []byte) error {
	type alias ToolRequest
	var tmp alias
	if err := json.Unmarshal(data, &tmp); err != nil {
		return err
	}
	if tmp.ProtocolVersion == "" {
		tmp.ProtocolVersion = ProtocolVersion
	}
	if tmp.Input == nil {
		tmp.Input = map[string]any{}
	}
	if tmp.Options == nil {
		tmp.Options = map[string]any{}
	}
	if tmp.Metadata == nil {
		tmp.Metadata = map[string]any{}
	}
	*req = ToolRequest(tmp)
	return nil
}

// NewRequest constructs an empty ToolRequest for op (e.g. "ocr.parse").
func NewRequest(op string) ToolRequest {
	return ToolRequest{
		ProtocolVersion: ProtocolVersion,
		Operation:       op,
		Input:           map[string]any{},
		Options:         map[string]any{},
		Metadata:        map[string]any{},
	}
}

// Tool returns the tool prefix before the first '.' in Operation.
func (req ToolRequest) Tool() string {
	tool, _, _ := strings.Cut(req.Operation, ".")
	return tool
}

// WithInput returns a copy of req with input[key] = value.
func (req ToolRequest) WithInput(key string, value any) ToolRequest {
	req.Input = cloneShallowMap(req.Input)
	req.Input[key] = value
	return req
}

// WithOption returns a copy of req with options[key] = value.
func (req ToolRequest) WithOption(key string, value any) ToolRequest {
	req.Options = cloneShallowMap(req.Options)
	req.Options[key] = value
	return req
}

// WithMetadata returns a copy of req with metadata[key] = value.
func (req ToolRequest) WithMetadata(key string, value any) ToolRequest {
	req.Metadata = cloneShallowMap(req.Metadata)
	req.Metadata[key] = value
	return req
}

// WithOutputDir returns a copy of req with OutputDir set.
func (req ToolRequest) WithOutputDir(dir string) ToolRequest {
	req.OutputDir = dir
	return req
}

// WithJobID returns a copy of req with JobID set.
func (req ToolRequest) WithJobID(jobID string) ToolRequest {
	req.JobID = jobID
	return req
}

// OCRParse builds an ocr.parse request for source and optional bundleDir.
func OCRParse(source, bundleDir string) ToolRequest {
	req := NewRequest("ocr.parse").WithInput("path", source)
	if bundleDir != "" {
		req = req.WithOutputDir(bundleDir)
	}
	return req
}

// OCRDerive builds an ocr.derive request for an existing OCR bundle directory.
func OCRDerive(bundleDir string) ToolRequest {
	return NewRequest("ocr.derive").WithInput("bundle", bundleDir)
}

// OCRProviders builds an ocr.providers request.
func OCRProviders() ToolRequest {
	return NewRequest("ocr.providers")
}

// OCRDoctor builds an ocr.doctor request.
func OCRDoctor() ToolRequest {
	return NewRequest("ocr.doctor")
}

// TransTranslate builds a trans.translate request for pdf into outputDir.
func TransTranslate(pdf, outputDir string) ToolRequest {
	req := NewRequest("trans.translate").WithInput("path", pdf)
	if outputDir != "" {
		req = req.WithOutputDir(outputDir)
	}
	return req
}

// TransRender builds a zero-network trans.render request from bundleDir and cachePath.
func TransRender(pdf, bundleDir, cachePath, outputDir string) ToolRequest {
	req := NewRequest("trans.render").
		WithInput("path", pdf).
		WithOption("bundle_dir", bundleDir).
		WithOption("cache", cachePath)
	if outputDir != "" {
		req = req.WithOutputDir(outputDir)
	}
	return req
}

// TransDoctor builds a trans.doctor request.
func TransDoctor() ToolRequest {
	return NewRequest("trans.doctor")
}

// FetchSearch builds a fetch.search request for query.
func FetchSearch(query string) ToolRequest {
	return NewRequest("fetch.search").WithInput("query", query)
}

// FetchFetch builds a fetch.fetch request for identifiers into optional outputDir.
func FetchFetch(identifiers []string, outputDir string) ToolRequest {
	ids := make([]string, len(identifiers))
	copy(ids, identifiers)
	req := NewRequest("fetch.fetch").WithInput("identifiers", ids)
	if outputDir != "" {
		req = req.WithOutputDir(outputDir)
	}
	return req
}

// FetchBatch builds a fetch.batch request from an identifier queue file into optional outputDir.
func FetchBatch(inputPath, outputDir string) ToolRequest {
	req := NewRequest("fetch.batch")
	if inputPath != "" {
		req = req.WithInput("path", inputPath)
	}
	if outputDir != "" {
		req = req.WithOutputDir(outputDir)
	}
	return req
}

// FetchDoctor builds a fetch.doctor request.
func FetchDoctor() ToolRequest {
	return NewRequest("fetch.doctor")
}

// FetchExportCitations builds a fetch.export_citations request.
func FetchExportCitations(identifiers []string, format, outputDir string) ToolRequest {
	req := NewRequest("fetch.export_citations")
	if len(identifiers) > 0 {
		ids := make([]string, len(identifiers))
		copy(ids, identifiers)
		req = req.WithInput("identifiers", ids)
	}
	if format != "" {
		req = req.WithOption("format", format)
	}
	if outputDir != "" {
		req = req.WithOutputDir(outputDir)
	}
	return req
}

// EmbedIndex builds an embed.index request for inputJSONL into dbPath.
func EmbedIndex(inputJSONL, dbPath string) ToolRequest {
	return NewRequest("embed.index").
		WithInput("path", inputJSONL).
		WithOption("db", dbPath)
}

// EmbedSearch builds an embed.search request for query against dbPath.
func EmbedSearch(query, dbPath string) ToolRequest {
	return NewRequest("embed.search").
		WithInput("query", query).
		WithOption("db", dbPath)
}

// EmbedRelations builds an embed.relations request for docID against dbPath.
func EmbedRelations(docID, dbPath string) ToolRequest {
	return NewRequest("embed.relations").
		WithInput("doc_id", docID).
		WithOption("db", dbPath)
}

// EmbedDoctor builds an embed.doctor request.
func EmbedDoctor() ToolRequest {
	return NewRequest("embed.doctor")
}

// Event is one record in the unified JSONL progress stream.
type Event struct {
	ProtocolVersion string         `json:"protocol_version"`
	Tool            string         `json:"tool"`
	JobID           string         `json:"job_id"`
	Seq             uint64         `json:"seq"`
	Timestamp       string         `json:"timestamp"`
	Stage           string         `json:"stage"`
	State           string         `json:"state"`
	Payload         map[string]any `json:"payload,omitempty"`
}

// MarshalJSON defaults protocol_version to 0.1.0 when omitted.
func (e Event) MarshalJSON() ([]byte, error) {
	type alias Event
	cp := alias(e)
	if cp.ProtocolVersion == "" {
		cp.ProtocolVersion = ProtocolVersion
	}
	return json.Marshal(cp)
}

// UnmarshalJSON defaults protocol_version to 0.1.0 when omitted.
func (e *Event) UnmarshalJSON(data []byte) error {
	type alias Event
	var tmp alias
	if err := json.Unmarshal(data, &tmp); err != nil {
		return err
	}
	if tmp.ProtocolVersion == "" {
		tmp.ProtocolVersion = ProtocolVersion
	}
	*e = Event(tmp)
	return nil
}

// ToolCapability advertises availability, version, and operations for one tool.
type ToolCapability struct {
	ProtocolVersion  string         `json:"protocol_version"`
	Tool             string         `json:"tool"`
	ToolVersion      string         `json:"tool_version"`
	Operations       []string       `json:"operations"`
	Available        bool           `json:"available"`
	SupportsProgress bool           `json:"supports_progress"`
	SupportsCancel   bool           `json:"supports_cancel"`
	Details          map[string]any `json:"details,omitempty"`
}

// MarshalJSON ensures protocol_version and non-null operations array.
func (c ToolCapability) MarshalJSON() ([]byte, error) {
	type alias ToolCapability
	cp := alias(c)
	if cp.ProtocolVersion == "" {
		cp.ProtocolVersion = ProtocolVersion
	}
	if cp.Operations == nil {
		cp.Operations = []string{}
	}
	return json.Marshal(cp)
}

// UnavailableCapability constructs a standard unavailable ToolCapability envelope.
func UnavailableCapability(tool string, operations []string, program, reason string) ToolCapability {
	ops := make([]string, len(operations))
	copy(ops, operations)
	details := map[string]any{
		"program": program,
		"reason":  reason,
	}
	return ToolCapability{
		ProtocolVersion:  ProtocolVersion,
		Tool:             tool,
		ToolVersion:      "",
		Operations:       ops,
		Available:        false,
		SupportsProgress: true,
		SupportsCancel:   true,
		Details:          details,
	}
}

// ---------------------------------------------------------------------------
// Shared additive IR & domain DTOs (1:1 with paperforge-protocol/src/lib.rs)
// ---------------------------------------------------------------------------

// DocumentBlock represents a lightweight structural block within a DocumentIR.
type DocumentBlock struct {
	BlockID     string         `json:"block_id"`
	Page        uint32         `json:"page"`
	Role        string         `json:"role"`
	Text        string         `json:"text"`
	BBox        *[4]float64    `json:"bbox,omitempty"`
	SectionPath []string       `json:"section_path,omitempty"`
	Metadata    map[string]any `json:"metadata,omitempty"`
}

// DocumentIR is the host-agnostic structured document representation shared across
// OCR, grounding, translation, and retrieval components.
type DocumentIR struct {
	ProtocolVersion string          `json:"protocol_version"`
	DocID           string          `json:"doc_id"`
	Title           string          `json:"title,omitempty"`
	SourcePath      string          `json:"source_path,omitempty"`
	PageCount       uint32          `json:"page_count"`
	Blocks          []DocumentBlock `json:"blocks"`
	Metadata        map[string]any  `json:"metadata,omitempty"`
}

// MarshalJSON defaults protocol_version and ensures blocks serializes as [].
func (d DocumentIR) MarshalJSON() ([]byte, error) {
	type alias DocumentIR
	cp := alias(d)
	if cp.ProtocolVersion == "" {
		cp.ProtocolVersion = ProtocolVersion
	}
	if cp.Blocks == nil {
		cp.Blocks = []DocumentBlock{}
	}
	return json.Marshal(cp)
}

// UnmarshalJSON defaults protocol_version when omitted.
func (d *DocumentIR) UnmarshalJSON(data []byte) error {
	type alias DocumentIR
	var tmp alias
	if err := json.Unmarshal(data, &tmp); err != nil {
		return err
	}
	if tmp.ProtocolVersion == "" {
		tmp.ProtocolVersion = ProtocolVersion
	}
	if tmp.Blocks == nil {
		tmp.Blocks = []DocumentBlock{}
	}
	*d = DocumentIR(tmp)
	return nil
}

// BibItem is the bibliographic record exchanged between Zotero, fetch, and host libraries.
type BibItem struct {
	ItemKey     string         `json:"item_key"`
	CiteKey     string         `json:"cite_key,omitempty"`
	Title       string         `json:"title"`
	Authors     []string       `json:"authors"`
	Year        *int           `json:"year,omitempty"`
	Venue       string         `json:"venue,omitempty"`
	DOI         string         `json:"doi,omitempty"`
	PMID        string         `json:"pmid,omitempty"`
	ArxivID     string         `json:"arxiv_id,omitempty"`
	URL         string         `json:"url,omitempty"`
	Abstract    string         `json:"abstract,omitempty"`
	Tags        []string       `json:"tags,omitempty"`
	Collections []string       `json:"collections,omitempty"`
	Attachments []string       `json:"attachments,omitempty"`
	Metadata    map[string]any `json:"metadata,omitempty"`
}

// MarshalJSON ensures authors serializes as [] instead of null.
func (b BibItem) MarshalJSON() ([]byte, error) {
	type alias BibItem
	cp := alias(b)
	if cp.Authors == nil {
		cp.Authors = []string{}
	}
	return json.Marshal(cp)
}

// GroundingAnchor maps extracted text or citations back to a PDF region.
type GroundingAnchor struct {
	AnchorID   string         `json:"anchor_id"`
	DocID      string         `json:"doc_id"`
	Page       uint32         `json:"page"`
	BlockID    string         `json:"block_id,omitempty"`
	BBox       *[4]float64    `json:"bbox,omitempty"`
	Quote      string         `json:"quote"`
	Confidence *float64       `json:"confidence,omitempty"`
	Method     string         `json:"method,omitempty"`
	Metadata   map[string]any `json:"metadata,omitempty"`
}

// AnnotationSidecar carries grounding anchors for one source document.
type AnnotationSidecar struct {
	ProtocolVersion string            `json:"protocol_version"`
	DocID           string            `json:"doc_id"`
	SourceHash      string            `json:"source_hash,omitempty"`
	Anchors         []GroundingAnchor `json:"anchors"`
	Metadata        map[string]any    `json:"metadata,omitempty"`
}

// MarshalJSON defaults protocol_version and ensures anchors serializes as [].
func (s AnnotationSidecar) MarshalJSON() ([]byte, error) {
	type alias AnnotationSidecar
	cp := alias(s)
	if cp.ProtocolVersion == "" {
		cp.ProtocolVersion = ProtocolVersion
	}
	if cp.Anchors == nil {
		cp.Anchors = []GroundingAnchor{}
	}
	return json.Marshal(cp)
}

// UnmarshalJSON defaults protocol_version when omitted.
func (s *AnnotationSidecar) UnmarshalJSON(data []byte) error {
	type alias AnnotationSidecar
	var tmp alias
	if err := json.Unmarshal(data, &tmp); err != nil {
		return err
	}
	if tmp.ProtocolVersion == "" {
		tmp.ProtocolVersion = ProtocolVersion
	}
	if tmp.Anchors == nil {
		tmp.Anchors = []GroundingAnchor{}
	}
	*s = AnnotationSidecar(tmp)
	return nil
}

// RetrievalUnit is the atomic retrieval chunk shared between extraction and embedding/search.
type RetrievalUnit struct {
	DocID       string         `json:"doc_id"`
	UnitID      string         `json:"unit_id"`
	Kind        string         `json:"kind"`
	SectionPath []string       `json:"section_path,omitempty"`
	Page        *uint32        `json:"page,omitempty"`
	BlockID     string         `json:"block_id,omitempty"`
	Text        string         `json:"text"`
	Metadata    map[string]any `json:"metadata,omitempty"`
}

// ---------------------------------------------------------------------------
// Secret redaction & Artifact hashing helpers
// ---------------------------------------------------------------------------

const redactedPlaceholder = "[REDACTED]"

var sensitiveKeySubstrings = []string{
	"token",
	"api_key",
	"apikey",
	"secret",
	"password",
	"cookie",
	"authorization",
}

func isSensitiveKey(key string) bool {
	lower := strings.ToLower(key)
	for _, sub := range sensitiveKeySubstrings {
		if strings.Contains(lower, sub) {
			return true
		}
	}
	return false
}

// RedactSecrets deep-copies m and masks any keys containing token, api_key,
// secret, password, cookie, or authorization, plus common inline secret strings.
func RedactSecrets(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		if isSensitiveKey(k) {
			if v != nil {
				out[k] = redactedPlaceholder
			} else {
				out[k] = nil
			}
			continue
		}
		out[k] = redactValue(v)
	}
	return out
}

func redactValue(v any) any {
	switch val := v.(type) {
	case map[string]any:
		return RedactSecrets(val)
	case []any:
		out := make([]any, len(val))
		for i, item := range val {
			out[i] = redactValue(item)
		}
		return out
	case []map[string]any:
		out := make([]any, len(val))
		for i, item := range val {
			out[i] = RedactSecrets(item)
		}
		return out
	case string:
		return RedactSecretText(val)
	default:
		return v
	}
}

func isTokenByte(b byte) bool {
	return (b >= 'a' && b <= 'z') ||
		(b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9') ||
		b == '-' || b == '_' || b == '.' || b == '+' || b == '/' || b == '='
}

func isASCIIAlphaNum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

// RedactSecretText masks inline credential patterns (Bearer/Basic tokens,
// prefixed API keys, and key=value secret assignments) in arbitrary text.
func RedactSecretText(text string) string {
	if text == "" {
		return text
	}
	lines := strings.Split(text, "\n")
	for idx, line := range lines {
		lines[idx] = redactLineSecrets(line)
	}
	return strings.Join(lines, "\n")
}

func toLowerASCII(s string) string {
	b := make([]byte, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		b[i] = c
	}
	return string(b)
}

func redactLineSecrets(line string) string {
	var out strings.Builder
	out.Grow(len(line))
	lower := toLowerASCII(line)
	n := len(line)
	i := 0

	prefixedKeys := []struct {
		prefix string
		minLen int
	}{
		{"sk-", 12},
		{"ghp_", 12},
		{"gho_", 12},
		{"github_pat_", 16},
		{"xoxb-", 12},
		{"aiza", 20},
	}

	kvKeys := []string{
		"api_key",
		"apikey",
		"api_token",
		"access_token",
		"auth_token",
		"secret_key",
		"password",
		"cookie",
	}

	for i < n {
		// 1. Authorization schemes: Bearer <token> / Basic <token>
		slen := 0
		if strings.HasPrefix(lower[i:], "bearer ") {
			slen = 7
		} else if strings.HasPrefix(lower[i:], "basic ") {
			slen = 6
		}
		if slen > 0 && (i == 0 || !isASCIIAlphaNum(line[i-1])) {
			valStart := i + slen
			for valStart < n && line[valStart] == ' ' {
				valStart++
			}
			valEnd := valStart
			for valEnd < n && isTokenByte(line[valEnd]) {
				valEnd++
			}
			if valEnd-valStart >= 6 {
				out.WriteString(line[i:valStart])
				out.WriteString(redactedPlaceholder)
				i = valEnd
				continue
			}
		}

		// 2. Well-known prefixed keys
		if i == 0 || !(isASCIIAlphaNum(line[i-1]) || line[i-1] == '-' || line[i-1] == '_') {
			matched := false
			for _, pk := range prefixedKeys {
				if strings.HasPrefix(lower[i:], pk.prefix) {
					end := i
					for end < n && isTokenByte(line[end]) {
						end++
					}
					if end-i >= pk.minLen {
						out.WriteString(redactedPlaceholder)
						i = end
						matched = true
						break
					}
				}
			}
			if matched {
				continue
			}
		}

		// 3. Key-value assignments like api_key=xxx, "api_token": "xxx", password=xxx
		if i == 0 || !isASCIIAlphaNum(line[i-1]) {
			matchedKV := false
			for _, key := range kvKeys {
				if !strings.HasPrefix(lower[i:], key) {
					continue
				}
				afterKey := i + len(key)
				if afterKey >= n {
					continue
				}
				sep := afterKey
				if line[sep] == '"' || line[sep] == '\'' {
					sep++
				}
				for sep < n && line[sep] == ' ' {
					sep++
				}
				if sep >= n || (line[sep] != '=' && line[sep] != ':') {
					continue
				}
				sep++
				for sep < n && line[sep] == ' ' {
					sep++
				}
				var quote byte
				if sep < n && (line[sep] == '"' || line[sep] == '\'') {
					quote = line[sep]
					sep++
				}
				valStart := sep
				valEnd := valStart
				for valEnd < n {
					if quote != 0 {
						if line[valEnd] == quote {
							break
						}
					} else if !isTokenByte(line[valEnd]) {
						break
					}
					valEnd++
				}
				valLower := lower[valStart:valEnd]
				isPlaceholder := valLower == "" ||
					valLower == "none" ||
					valLower == "null" ||
					valLower == "true" ||
					valLower == "false" ||
					valLower == "missing" ||
					valLower == "empty" ||
					valLower == "[redacted]"
				if !isPlaceholder && valEnd-valStart >= 4 {
					out.WriteString(line[i:valStart])
					out.WriteString(redactedPlaceholder)
					if quote != 0 && valEnd < n && line[valEnd] == quote {
						out.WriteByte(quote)
						valEnd++
					}
					i = valEnd
					matchedKV = true
					break
				}
			}
			if matchedKV {
				continue
			}
		}

		out.WriteByte(line[i])
		i++
	}
	return out.String()
}

// HashFileArtifact constructs an Artifact for path, resolving its absolute path,
// byte size (or inode/directory for directories), and streaming SHA-256 digest.
func HashFileArtifact(role, path, mediaType string) Artifact {
	art, _ := buildArtifact(role, path, mediaType, nil, false)
	return art
}

func buildArtifact(role, path, mediaType string, meta map[string]any, skipHash bool) (Artifact, error) {
	if mediaType == "" {
		mediaType = defaultArtifactMediaType
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		absPath = path
	}
	art := Artifact{
		Role:      role,
		Path:      absPath,
		MediaType: mediaType,
		Metadata:  meta,
	}
	info, statErr := os.Stat(absPath)
	if statErr != nil {
		return art, statErr
	}
	if info.IsDir() {
		art.MediaType = directoryMediaType
		art.Bytes = nil
		art.SHA256 = ""
		return art, nil
	}
	size := uint64(info.Size())
	art.Bytes = &size
	if !skipHash {
		digest, hashErr := sha256File(absPath)
		if hashErr != nil {
			return art, hashErr
		}
		art.SHA256 = digest
	}
	return art, nil
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func cloneShallowMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in)+1)
	for k, v := range in {
		out[k] = v
	}
	return out
}
