package companion

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	asterlink "github.com/LLLin000/AsterLink"
	"github.com/LLLin000/PaperForge-Desktop/internal/sdk"
)

const maxClipperBodyBytes = 8 << 20 // 8 MiB hard cap for browser Clipper HTML / batch ingest payloads

// SDKHandler is an optional Backend extension that exposes the unified
// PaperForge SDK Protocol 0.1.0 surface (library, ingest/clipper, citation
// formatting, and companion tool adapters) over both the loopback HTTP bridge
// and native AsterLink v1 UDS.
type SDKHandler interface {
	SDKCapabilities(ctx context.Context) (map[string]sdk.ToolCapability, error)
	SDKRun(ctx context.Context, req sdk.ToolRequest) sdk.RunResult
}

// ClipperRequest is the JSON request body for POST /v1/clipper/preview and
// POST /v1/clipper/save.
type ClipperRequest struct {
	URL            string   `json:"url"`
	HTML           string   `json:"html"`
	Title          string   `json:"title,omitempty"`
	PDFURL         string   `json:"pdf_url,omitempty"`
	FolderID       string   `json:"folder_id,omitempty"`
	Tags           []string `json:"tags,omitempty"`
	ForceDuplicate bool     `json:"force_duplicate,omitempty"`
	SkipRemote     bool     `json:"skip_remote,omitempty"`
}

// IngestHTTPRequest is the JSON request body for POST /v1/library/ingest.
// Callers supply either PDFPath (delegated to ingest.pdf) or BatchText
// (delegated to ingest.batch).
type IngestHTTPRequest struct {
	PDFPath     string `json:"pdf_path,omitempty"`
	BatchText   string `json:"batch_text,omitempty"`
	FolderID    string `json:"folder_id,omitempty"`
	ArchiveMode string `json:"archive_mode,omitempty"`
	SkipRemote  bool   `json:"skip_remote,omitempty"`
}

// MergeHTTPRequest is the JSON request body for POST /v1/library/merge.
type MergeHTTPRequest struct {
	PrimaryID   string `json:"primary_id"`
	SecondaryID string `json:"secondary_id"`
}

// CiteFormatHTTPRequest is the JSON request body for POST /v1/cite/format and
// the native AsterLink v1 `cite.format` RPC.
type CiteFormatHTTPRequest struct {
	PaperIDs   []string `json:"paper_ids"`
	Style      string   `json:"style,omitempty"`
	Format     string   `json:"format,omitempty"`
	AllFormats bool     `json:"all_formats,omitempty"`
}

func (s *Server) sdkHandler() (SDKHandler, bool) {
	h, ok := s.opts.Backend.(SDKHandler)
	return h, ok
}

func (s *Server) registerNativeHTTPRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/sdk/capabilities", s.handleSDKCapabilities)
	mux.HandleFunc("POST /v1/sdk/run", s.handleSDKRun)
	mux.HandleFunc("POST /v1/clipper/preview", s.handleClipperPreview)
	mux.HandleFunc("POST /v1/clipper/save", s.handleClipperSave)
	mux.HandleFunc("POST /v1/library/ingest", s.handleLibraryIngest)
	mux.HandleFunc("GET /v1/library/duplicates", s.handleLibraryDuplicates)
	mux.HandleFunc("POST /v1/library/merge", s.handleLibraryMerge)
	mux.HandleFunc("POST /v1/cite/format", s.handleCiteFormat)
}

func (s *Server) registerNativeSDKHandlers(ns *asterlink.Server) {
	ns.HandleRequest("sdk.capabilities", func(ctx context.Context, _ *asterlink.Session, _ json.RawMessage) (any, error) {
		h, ok := s.sdkHandler()
		if !ok {
			return nil, &asterlink.WireError{Code: "NOT_IMPLEMENTED", Message: "SDK backend is not enabled"}
		}
		caps, err := h.SDKCapabilities(ctx)
		if err != nil {
			return nil, err
		}
		if caps == nil {
			caps = map[string]sdk.ToolCapability{}
		}
		return caps, nil
	})

	ns.HandleRequest("sdk.run", func(ctx context.Context, _ *asterlink.Session, body json.RawMessage) (any, error) {
		h, ok := s.sdkHandler()
		if !ok {
			return nil, &asterlink.WireError{Code: "NOT_IMPLEMENTED", Message: "SDK backend is not enabled"}
		}
		if len(body) == 0 {
			return nil, &asterlink.WireError{Code: "INVALID_INPUT", Message: "operation is required"}
		}
		var req sdk.ToolRequest
		if err := json.Unmarshal(body, &req); err != nil {
			return nil, &asterlink.WireError{Code: "INVALID_INPUT", Message: err.Error()}
		}
		req = normalizeSDKToolRequest(req)
		if req.Operation == "" {
			return nil, &asterlink.WireError{Code: "INVALID_INPUT", Message: "operation is required"}
		}
		return h.SDKRun(ctx, req), nil
	})

	ns.HandleRequest("cite.format", func(ctx context.Context, _ *asterlink.Session, body json.RawMessage) (any, error) {
		h, ok := s.sdkHandler()
		if !ok {
			return nil, &asterlink.WireError{Code: "NOT_IMPLEMENTED", Message: "SDK backend is not enabled"}
		}
		if len(body) == 0 {
			return nil, &asterlink.WireError{Code: "INVALID_INPUT", Message: "paper_ids is required"}
		}
		var in CiteFormatHTTPRequest
		if err := json.Unmarshal(body, &in); err != nil {
			return nil, &asterlink.WireError{Code: "INVALID_INPUT", Message: err.Error()}
		}
		sdkReq, err := buildCiteFormatSDKRequest(in)
		if err != nil {
			return nil, &asterlink.WireError{Code: "INVALID_INPUT", Message: err.Error()}
		}
		return h.SDKRun(ctx, sdkReq), nil
	})
}

func (s *Server) handleSDKCapabilities(w http.ResponseWriter, r *http.Request) {
	h, ok := s.sdkHandler()
	if !ok {
		writeError(w, http.StatusNotImplemented, "NOT_IMPLEMENTED", "SDK backend is not enabled")
		return
	}
	caps, err := h.SDKCapabilities(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", err.Error())
		return
	}
	if caps == nil {
		caps = map[string]sdk.ToolCapability{}
	}
	writeJSON(w, http.StatusOK, caps)
}

func (s *Server) handleSDKRun(w http.ResponseWriter, r *http.Request) {
	h, ok := s.sdkHandler()
	if !ok {
		writeError(w, http.StatusNotImplemented, "NOT_IMPLEMENTED", "SDK backend is not enabled")
		return
	}
	var req sdk.ToolRequest
	if err := decodeJSONBodyWithLimit(r, &req, maxClipperBodyBytes); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error())
		return
	}
	req = normalizeSDKToolRequest(req)
	if req.Operation == "" {
		writeSDKRunResult(w, invalidInputRunResult("", "operation is required"))
		return
	}
	writeSDKRunResult(w, h.SDKRun(r.Context(), req))
}

func (s *Server) handleClipperPreview(w http.ResponseWriter, r *http.Request) {
	s.handleClipperOp(w, r, "ingest.clipper_preview")
}

func (s *Server) handleClipperSave(w http.ResponseWriter, r *http.Request) {
	s.handleClipperOp(w, r, "ingest.clipper_save")
}

func (s *Server) handleClipperOp(w http.ResponseWriter, r *http.Request, operation string) {
	h, ok := s.sdkHandler()
	if !ok {
		writeError(w, http.StatusNotImplemented, "NOT_IMPLEMENTED", "SDK backend is not enabled")
		return
	}
	var cr ClipperRequest
	if err := decodeJSONBodyWithLimit(r, &cr, maxClipperBodyBytes); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error())
		return
	}
	if strings.TrimSpace(cr.URL) == "" && strings.TrimSpace(cr.HTML) == "" {
		writeSDKRunResult(w, invalidInputRunResult("ingest", "url or html is required"))
		return
	}
	writeSDKRunResult(w, h.SDKRun(r.Context(), buildClipperSDKRequest(operation, cr)))
}

func (s *Server) handleLibraryIngest(w http.ResponseWriter, r *http.Request) {
	h, ok := s.sdkHandler()
	if !ok {
		writeError(w, http.StatusNotImplemented, "NOT_IMPLEMENTED", "SDK backend is not enabled")
		return
	}
	var in IngestHTTPRequest
	if err := decodeJSONBodyWithLimit(r, &in, maxClipperBodyBytes); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error())
		return
	}
	pdfPath := strings.TrimSpace(in.PDFPath)
	hasBatch := strings.TrimSpace(in.BatchText) != ""
	if pdfPath == "" && !hasBatch {
		writeSDKRunResult(w, invalidInputRunResult("ingest", "pdf_path or batch_text is required"))
		return
	}
	if pdfPath != "" && hasBatch {
		writeSDKRunResult(w, invalidInputRunResult("ingest", "provide either pdf_path or batch_text, not both"))
		return
	}

	var sdkReq sdk.ToolRequest
	if pdfPath != "" {
		sdkReq = sdk.NewRequest("ingest.pdf").WithInput("path", pdfPath)
		if mode := strings.TrimSpace(in.ArchiveMode); mode != "" {
			sdkReq = sdkReq.WithOption("archive_mode", mode)
		}
	} else {
		sdkReq = sdk.NewRequest("ingest.batch").WithInput("text", in.BatchText)
	}
	if folderID := strings.TrimSpace(in.FolderID); folderID != "" {
		sdkReq = sdkReq.WithOption("folder_id", folderID)
	}
	if in.SkipRemote {
		sdkReq = sdkReq.WithOption("skip_remote", true)
	}
	writeSDKRunResult(w, h.SDKRun(r.Context(), sdkReq))
}

func (s *Server) handleLibraryDuplicates(w http.ResponseWriter, r *http.Request) {
	h, ok := s.sdkHandler()
	if !ok {
		writeError(w, http.StatusNotImplemented, "NOT_IMPLEMENTED", "SDK backend is not enabled")
		return
	}
	writeSDKRunResult(w, h.SDKRun(r.Context(), sdk.NewRequest("library.find_duplicates")))
}

func (s *Server) handleLibraryMerge(w http.ResponseWriter, r *http.Request) {
	h, ok := s.sdkHandler()
	if !ok {
		writeError(w, http.StatusNotImplemented, "NOT_IMPLEMENTED", "SDK backend is not enabled")
		return
	}
	var in MergeHTTPRequest
	if err := decodeJSONBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error())
		return
	}
	primaryID := strings.TrimSpace(in.PrimaryID)
	secondaryID := strings.TrimSpace(in.SecondaryID)
	if primaryID == "" || secondaryID == "" {
		writeSDKRunResult(w, invalidInputRunResult("library", "primary_id and secondary_id are required"))
		return
	}
	sdkReq := sdk.NewRequest("library.merge").
		WithInput("primary_id", primaryID).
		WithInput("secondary_id", secondaryID)
	writeSDKRunResult(w, h.SDKRun(r.Context(), sdkReq))
}

func (s *Server) handleCiteFormat(w http.ResponseWriter, r *http.Request) {
	h, ok := s.sdkHandler()
	if !ok {
		writeError(w, http.StatusNotImplemented, "NOT_IMPLEMENTED", "SDK backend is not enabled")
		return
	}
	var in CiteFormatHTTPRequest
	if err := decodeJSONBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error())
		return
	}
	sdkReq, err := buildCiteFormatSDKRequest(in)
	if err != nil {
		writeSDKRunResult(w, invalidInputRunResult("cite", err.Error()))
		return
	}
	writeSDKRunResult(w, h.SDKRun(r.Context(), sdkReq))
}

func normalizeSDKToolRequest(req sdk.ToolRequest) sdk.ToolRequest {
	req.Operation = strings.TrimSpace(req.Operation)
	if req.ProtocolVersion == "" {
		req.ProtocolVersion = sdk.ProtocolVersion
	}
	if req.Input == nil {
		req.Input = map[string]any{}
	}
	if req.Options == nil {
		req.Options = map[string]any{}
	}
	if req.Metadata == nil {
		req.Metadata = map[string]any{}
	}
	return req
}

func buildClipperSDKRequest(operation string, cr ClipperRequest) sdk.ToolRequest {
	req := sdk.NewRequest(operation).
		WithInput("url", strings.TrimSpace(cr.URL)).
		WithInput("html", cr.HTML)
	if title := strings.TrimSpace(cr.Title); title != "" {
		req = req.WithInput("title", title)
	}
	if pdfURL := strings.TrimSpace(cr.PDFURL); pdfURL != "" {
		req = req.WithInput("pdf_url", pdfURL)
	}
	if folderID := strings.TrimSpace(cr.FolderID); folderID != "" {
		req = req.WithOption("folder_id", folderID)
	}
	if len(cr.Tags) > 0 {
		tags := make([]string, len(cr.Tags))
		copy(tags, cr.Tags)
		req = req.WithOption("tags", tags)
	}
	if cr.ForceDuplicate {
		req = req.WithOption("force_duplicate", true)
	}
	if cr.SkipRemote {
		req = req.WithOption("skip_remote", true)
	}
	return req
}

func buildCiteFormatSDKRequest(in CiteFormatHTTPRequest) (sdk.ToolRequest, error) {
	ids := make([]string, 0, len(in.PaperIDs))
	for _, id := range in.PaperIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			ids = append(ids, trimmed)
		}
	}
	if len(ids) == 0 {
		return sdk.ToolRequest{}, errors.New("paper_ids is required")
	}
	req := sdk.NewRequest("cite.format").WithInput("paper_ids", ids)
	if style := strings.TrimSpace(in.Style); style != "" {
		req = req.WithOption("style", style)
	}
	if format := strings.TrimSpace(in.Format); format != "" {
		req = req.WithOption("format", format)
	}
	if in.AllFormats {
		req = req.WithOption("all_formats", true)
	}
	return req, nil
}

func httpStatusForRunResult(res sdk.RunResult) int {
	if res.IsOK() {
		return http.StatusOK
	}
	if res.Error != nil {
		switch res.Error.Code {
		case sdk.ErrInvalidInput, sdk.ErrUnsupported:
			return http.StatusBadRequest
		case sdk.ErrNotFound:
			return http.StatusNotFound
		}
	}
	return http.StatusInternalServerError
}

func writeSDKRunResult(w http.ResponseWriter, res sdk.RunResult) {
	writeJSON(w, httpStatusForRunResult(res), res)
}

func invalidInputRunResult(tool, message string) sdk.RunResult {
	return sdk.RunResult{
		ProtocolVersion: sdk.ProtocolVersion,
		Tool:            tool,
		Status:          sdk.StatusFailed,
		Artifacts:       []sdk.Artifact{},
		Error: &sdk.ErrorInfo{
			Code:    sdk.ErrInvalidInput,
			Message: message,
			Stage:   "companion",
		},
	}
}

func decodeJSONBodyWithLimit(r *http.Request, dst any, maxBytes int64) error {
	if r.Body == nil {
		return nil
	}
	limited := io.LimitReader(r.Body, maxBytes)
	dec := json.NewDecoder(limited)
	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return err
	}
	return nil
}
