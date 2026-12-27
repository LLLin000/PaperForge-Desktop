package companion

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	asterlink "github.com/LLLin000/AsterLink"
	"github.com/LLLin000/PaperForge-Desktop/internal/sdk"
)

type sdkStubBackend struct {
	*stubBackend

	sdkMu   sync.Mutex
	caps    map[string]sdk.ToolCapability
	capsErr error
	runs    []sdk.ToolRequest
	runFunc func(ctx context.Context, req sdk.ToolRequest) sdk.RunResult
}

func (b *sdkStubBackend) SDKCapabilities(_ context.Context) (map[string]sdk.ToolCapability, error) {
	b.sdkMu.Lock()
	defer b.sdkMu.Unlock()
	if b.capsErr != nil {
		return nil, b.capsErr
	}
	return b.caps, nil
}

func (b *sdkStubBackend) SDKRun(ctx context.Context, req sdk.ToolRequest) sdk.RunResult {
	b.sdkMu.Lock()
	b.runs = append(b.runs, req)
	fn := b.runFunc
	b.sdkMu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return sdk.RunResult{
		ProtocolVersion: sdk.ProtocolVersion,
		Tool:            req.Tool(),
		ToolVersion:     "0.1.0",
		JobID:           req.JobID,
		Status:          sdk.StatusSucceeded,
		Artifacts:       []sdk.Artifact{},
		Metadata: map[string]any{
			"operation": req.Operation,
			"input":     req.Input,
			"options":   req.Options,
		},
	}
}

func (b *sdkStubBackend) lastRun(t *testing.T) sdk.ToolRequest {
	t.Helper()
	b.sdkMu.Lock()
	defer b.sdkMu.Unlock()
	if len(b.runs) == 0 {
		t.Fatal("expected at least one SDKRun invocation")
	}
	return b.runs[len(b.runs)-1]
}

func newFullSDKStub() *sdkStubBackend {
	return &sdkStubBackend{
		stubBackend: &stubBackend{
			workArea: Bounds{X: 0, Y: 0, W: 1920, H: 1080},
		},
		caps: map[string]sdk.ToolCapability{
			"library": {
				ProtocolVersion:  sdk.ProtocolVersion,
				Tool:             "library",
				ToolVersion:      "0.1.0",
				Operations:       []string{"library.list", "library.find_duplicates", "library.merge"},
				Available:        true,
				SupportsProgress: true,
				SupportsCancel:   true,
			},
			"ingest": {
				ProtocolVersion:  sdk.ProtocolVersion,
				Tool:             "ingest",
				ToolVersion:      "0.1.0",
				Operations:       []string{"ingest.pdf", "ingest.batch", "ingest.clipper_preview", "ingest.clipper_save"},
				Available:        true,
				SupportsProgress: true,
				SupportsCancel:   true,
			},
			"cite": {
				ProtocolVersion:  sdk.ProtocolVersion,
				Tool:             "cite",
				ToolVersion:      "0.1.0",
				Operations:       []string{"cite.styles", "cite.format", "cite.export"},
				Available:        true,
				SupportsProgress: false,
				SupportsCancel:   false,
			},
		},
	}
}

func TestNativeAPISecurityRejectsAuthOriginAndHost(t *testing.T) {
	be := newFullSDKStub()
	srv, err := StartServer(ServerOptions{
		ListenAddr: "127.0.0.1:0",
		AppVersion: "0.2.0",
		Backend:    be,
	})
	if err != nil {
		t.Fatalf("StartServer failed: %v", err)
	}
	defer srv.Close(context.Background())

	base := "http://" + srv.Addr()
	client := &http.Client{Timeout: 3 * time.Second}

	endpoints := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/v1/clipper/preview", `{"url":"https://arxiv.org/abs/2501.00001"}`},
		{http.MethodPost, "/v1/sdk/run", `{"operation":"library.find_duplicates"}`},
		{http.MethodGet, "/v1/sdk/capabilities", ""},
		{http.MethodPost, "/v1/cite/format", `{"paper_ids":["P1"]}`},
	}

	for _, ep := range endpoints {
		// 1. Missing Bearer token -> 401
		reqNoAuth, _ := http.NewRequest(ep.method, base+ep.path, strings.NewReader(ep.body))
		resp, err := client.Do(reqNoAuth)
		if err != nil {
			t.Fatalf("%s %s no-auth error: %v", ep.method, ep.path, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s %s without Bearer: got %d, want 401", ep.method, ep.path, resp.StatusCode)
		}

		// 2. Wrong Bearer token -> 401
		reqBadAuth, _ := http.NewRequest(ep.method, base+ep.path, strings.NewReader(ep.body))
		reqBadAuth.Header.Set("Authorization", "Bearer wrong-token")
		resp, err = client.Do(reqBadAuth)
		if err != nil {
			t.Fatalf("%s %s bad-auth error: %v", ep.method, ep.path, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s %s wrong Bearer: got %d, want 401", ep.method, ep.path, resp.StatusCode)
		}

		// 3. Cross-origin Origin header -> 403 even with valid Bearer token
		reqOrigin, _ := http.NewRequest(ep.method, base+ep.path, strings.NewReader(ep.body))
		reqOrigin.Header.Set("Authorization", "Bearer "+srv.Token())
		reqOrigin.Header.Set("Origin", "https://evil.example.com")
		resp, err = client.Do(reqOrigin)
		if err != nil {
			t.Fatalf("%s %s origin error: %v", ep.method, ep.path, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s %s with Origin: got %d, want 403", ep.method, ep.path, resp.StatusCode)
		}

		// 4. Non-loopback Host header (DNS rebinding) -> 403 even with valid Bearer token
		reqHost, _ := http.NewRequest(ep.method, base+ep.path, strings.NewReader(ep.body))
		reqHost.Host = "rebind.attacker.example:18741"
		reqHost.Header.Set("Authorization", "Bearer "+srv.Token())
		resp, err = client.Do(reqHost)
		if err != nil {
			t.Fatalf("%s %s host error: %v", ep.method, ep.path, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s %s with non-loopback Host: got %d, want 403", ep.method, ep.path, resp.StatusCode)
		}
	}

	be.sdkMu.Lock()
	runCount := len(be.runs)
	be.sdkMu.Unlock()
	if runCount != 0 {
		t.Fatalf("rejected requests must never invoke SDKRun; got %d invocations", runCount)
	}
}

func TestNativeAPIHTTPRoundTripsAndStatusMapping(t *testing.T) {
	be := newFullSDKStub()
	srv, err := StartServer(ServerOptions{
		ListenAddr: "127.0.0.1:0",
		AppVersion: "0.2.0",
		Backend:    be,
	})
	if err != nil {
		t.Fatalf("StartServer failed: %v", err)
	}
	defer srv.Close(context.Background())

	base := "http://" + srv.Addr()
	client := &http.Client{Timeout: 3 * time.Second}

	doJSON := func(method, path string, body any) (int, []byte) {
		t.Helper()
		var r io.Reader
		if body != nil {
			b, err := json.Marshal(body)
			if err != nil {
				t.Fatalf("marshal %s %s: %v", method, path, err)
			}
			r = bytes.NewReader(b)
		}
		req, err := http.NewRequest(method, base+path, r)
		if err != nil {
			t.Fatalf("new request %s %s: %v", method, path, err)
		}
		req.Header.Set("Authorization", "Bearer "+srv.Token())
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("do %s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read %s %s: %v", method, path, err)
		}
		return resp.StatusCode, raw
	}

	// 1. GET /v1/sdk/capabilities
	status, raw := doJSON(http.MethodGet, "/v1/sdk/capabilities", nil)
	if status != http.StatusOK {
		t.Fatalf("GET /v1/sdk/capabilities: status=%d body=%s", status, raw)
	}
	var caps map[string]sdk.ToolCapability
	if err := json.Unmarshal(raw, &caps); err != nil {
		t.Fatalf("decode capabilities: %v", err)
	}
	if !caps["library"].Available || !caps["ingest"].Available || !caps["cite"].Available {
		t.Fatalf("unexpected capabilities map: %+v", caps)
	}

	// 2. POST /v1/sdk/run -> status code mapping & full RunResult envelope preservation
	statusCases := []struct {
		name       string
		result     sdk.RunResult
		wantStatus int
	}{
		{
			name: "succeeded",
			result: sdk.RunResult{
				ProtocolVersion: sdk.ProtocolVersion,
				Tool:            "library",
				ToolVersion:     "0.1.0",
				JobID:           "job-ok",
				Status:          sdk.StatusSucceeded,
				Artifacts:       []sdk.Artifact{{Role: sdk.RoleCitations, Path: "/tmp/out.bib", MediaType: "application/x-bibtex"}},
				Metrics:         map[string]any{"count": float64(2)},
				Metadata:        map[string]any{"ok": true},
			},
			wantStatus: http.StatusOK,
		},
		{
			name: "partial",
			result: sdk.RunResult{
				ProtocolVersion: sdk.ProtocolVersion,
				Tool:            "ingest",
				JobID:           "job-partial",
				Status:          sdk.StatusPartial,
				Warnings:        []string{"remote enrichment skipped"},
			},
			wantStatus: http.StatusOK,
		},
		{
			name: "invalid_input",
			result: sdk.RunResult{
				ProtocolVersion: sdk.ProtocolVersion,
				Tool:            "library",
				JobID:           "job-invalid",
				Status:          sdk.StatusFailed,
				Error:           &sdk.ErrorInfo{Code: sdk.ErrInvalidInput, Message: "bad field", Stage: "validate"},
			},
			wantStatus: http.StatusBadRequest,
		},
		{
			name: "unsupported",
			result: sdk.RunResult{
				ProtocolVersion: sdk.ProtocolVersion,
				Tool:            "ocr",
				JobID:           "job-unsup",
				Status:          sdk.StatusFailed,
				Error:           &sdk.ErrorInfo{Code: sdk.ErrUnsupported, Message: "unknown op"},
			},
			wantStatus: http.StatusBadRequest,
		},
		{
			name: "not_found",
			result: sdk.RunResult{
				ProtocolVersion: sdk.ProtocolVersion,
				Tool:            "library",
				JobID:           "job-404",
				Status:          sdk.StatusFailed,
				Error:           &sdk.ErrorInfo{Code: sdk.ErrNotFound, Message: "paper missing"},
			},
			wantStatus: http.StatusNotFound,
		},
		{
			name: "provider_error",
			result: sdk.RunResult{
				ProtocolVersion: sdk.ProtocolVersion,
				Tool:            "fetch",
				JobID:           "job-500",
				Status:          sdk.StatusFailed,
				Error:           &sdk.ErrorInfo{Code: sdk.ErrProviderError, Message: "upstream down", Retryable: true},
			},
			wantStatus: http.StatusInternalServerError,
		},
	}

	for _, tc := range statusCases {
		be.sdkMu.Lock()
		be.runFunc = func(_ context.Context, _ sdk.ToolRequest) sdk.RunResult {
			return tc.result
		}
		be.sdkMu.Unlock()

		st, body := doJSON(http.MethodPost, "/v1/sdk/run", sdk.NewRequest("library.list").WithJobID(tc.result.JobID))
		if st != tc.wantStatus {
			t.Fatalf("POST /v1/sdk/run [%s]: status=%d want=%d body=%s", tc.name, st, tc.wantStatus, body)
		}
		var got sdk.RunResult
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatalf("POST /v1/sdk/run [%s]: decode RunResult: %v", tc.name, err)
		}
		if got.ProtocolVersion != sdk.ProtocolVersion || got.Status != tc.result.Status || got.JobID != tc.result.JobID {
			t.Fatalf("POST /v1/sdk/run [%s]: envelope mismatch: got=%+v want=%+v", tc.name, got, tc.result)
		}
		if tc.result.Error != nil && (got.Error == nil || got.Error.Code != tc.result.Error.Code || got.Error.Retryable != tc.result.Error.Retryable) {
			t.Fatalf("POST /v1/sdk/run [%s]: error envelope mismatch: got=%+v want=%+v", tc.name, got.Error, tc.result.Error)
		}
	}

	// Empty operation on /v1/sdk/run -> 400 invalid_input RunResult
	stEmptyOp, bodyEmptyOp := doJSON(http.MethodPost, "/v1/sdk/run", map[string]any{})
	if stEmptyOp != http.StatusBadRequest {
		t.Fatalf("empty operation: got %d, want 400, body=%s", stEmptyOp, bodyEmptyOp)
	}

	// Reset to default echo behavior for domain endpoint delegation checks.
	be.sdkMu.Lock()
	be.runFunc = nil
	be.sdkMu.Unlock()

	// 3. POST /v1/clipper/preview -> ingest.clipper_preview
	st, raw := doJSON(http.MethodPost, "/v1/clipper/preview", ClipperRequest{
		URL:        "https://www.nature.com/articles/s41586-025-00001-x",
		HTML:       "<html><head><meta name='citation_doi' content='10.1038/s41586-025-00001-x'></head></html>",
		Title:      "Nanoscale Hydrogel Catalysis",
		PDFURL:     "https://www.nature.com/articles/s41586-025-00001-x.pdf",
		SkipRemote: true,
	})
	if st != http.StatusOK {
		t.Fatalf("POST /v1/clipper/preview: status=%d body=%s", st, raw)
	}
	req := be.lastRun(t)
	if req.Operation != "ingest.clipper_preview" ||
		req.Input["url"] != "https://www.nature.com/articles/s41586-025-00001-x" ||
		req.Input["title"] != "Nanoscale Hydrogel Catalysis" ||
		req.Input["pdf_url"] != "https://www.nature.com/articles/s41586-025-00001-x.pdf" ||
		req.Options["skip_remote"] != true {
		t.Fatalf("unexpected clipper_preview SDK request: %+v", req)
	}

	// Empty clipper payload -> 400
	st, _ = doJSON(http.MethodPost, "/v1/clipper/preview", ClipperRequest{})
	if st != http.StatusBadRequest {
		t.Fatalf("empty clipper preview: got %d, want 400", st)
	}

	// 4. POST /v1/clipper/save -> ingest.clipper_save
	st, raw = doJSON(http.MethodPost, "/v1/clipper/save", ClipperRequest{
		URL:            "https://arxiv.org/abs/2501.12345",
		HTML:           "<html><title>Paper</title></html>",
		FolderID:       "folder-hydrogel",
		Tags:           []string{"biofilm", "hydrogel"},
		ForceDuplicate: true,
		SkipRemote:     true,
	})
	if st != http.StatusOK {
		t.Fatalf("POST /v1/clipper/save: status=%d body=%s", st, raw)
	}
	req = be.lastRun(t)
	if req.Operation != "ingest.clipper_save" ||
		req.Input["url"] != "https://arxiv.org/abs/2501.12345" ||
		req.Options["folder_id"] != "folder-hydrogel" ||
		req.Options["force_duplicate"] != true ||
		req.Options["skip_remote"] != true {
		t.Fatalf("unexpected clipper_save SDK request: %+v", req)
	}
	tags, _ := req.Options["tags"].([]string)
	if !slices.Equal(tags, []string{"biofilm", "hydrogel"}) {
		t.Fatalf("unexpected clipper_save tags: %#v", req.Options["tags"])
	}

	// 5a. POST /v1/library/ingest (PDF) -> ingest.pdf
	st, raw = doJSON(http.MethodPost, "/v1/library/ingest", IngestHTTPRequest{
		PDFPath:     "/tmp/sample-paper.pdf",
		FolderID:    "folder-1",
		ArchiveMode: "copy",
		SkipRemote:  true,
	})
	if st != http.StatusOK {
		t.Fatalf("POST /v1/library/ingest (pdf): status=%d body=%s", st, raw)
	}
	req = be.lastRun(t)
	if req.Operation != "ingest.pdf" ||
		req.Input["path"] != "/tmp/sample-paper.pdf" ||
		req.Options["folder_id"] != "folder-1" ||
		req.Options["archive_mode"] != "copy" ||
		req.Options["skip_remote"] != true {
		t.Fatalf("unexpected ingest.pdf SDK request: %+v", req)
	}

	// 5b. POST /v1/library/ingest (batch) -> ingest.batch
	batchInput := "10.1038/s41586-025-00001-x\n10.1016/j.biomaterials.2025.01.001"
	st, raw = doJSON(http.MethodPost, "/v1/library/ingest", IngestHTTPRequest{
		BatchText:  batchInput,
		FolderID:   "folder-2",
		SkipRemote: false,
	})
	if st != http.StatusOK {
		t.Fatalf("POST /v1/library/ingest (batch): status=%d body=%s", st, raw)
	}
	req = be.lastRun(t)
	if req.Operation != "ingest.batch" ||
		req.Input["text"] != batchInput ||
		req.Options["folder_id"] != "folder-2" {
		t.Fatalf("unexpected ingest.batch SDK request: %+v", req)
	}

	// 5c. POST /v1/library/ingest invalid payloads -> 400
	st, _ = doJSON(http.MethodPost, "/v1/library/ingest", IngestHTTPRequest{})
	if st != http.StatusBadRequest {
		t.Fatalf("empty ingest: got %d, want 400", st)
	}
	st, _ = doJSON(http.MethodPost, "/v1/library/ingest", IngestHTTPRequest{PDFPath: "/a.pdf", BatchText: "10.1/a"})
	if st != http.StatusBadRequest {
		t.Fatalf("ambiguous ingest: got %d, want 400", st)
	}

	// 6. GET /v1/library/duplicates -> library.find_duplicates
	st, raw = doJSON(http.MethodGet, "/v1/library/duplicates", nil)
	if st != http.StatusOK {
		t.Fatalf("GET /v1/library/duplicates: status=%d body=%s", st, raw)
	}
	req = be.lastRun(t)
	if req.Operation != "library.find_duplicates" {
		t.Fatalf("unexpected duplicates SDK request: %+v", req)
	}

	// 7. POST /v1/library/merge -> library.merge
	st, raw = doJSON(http.MethodPost, "/v1/library/merge", MergeHTTPRequest{
		PrimaryID:   "paper-primary",
		SecondaryID: "paper-dup",
	})
	if st != http.StatusOK {
		t.Fatalf("POST /v1/library/merge: status=%d body=%s", st, raw)
	}
	req = be.lastRun(t)
	if req.Operation != "library.merge" ||
		req.Input["primary_id"] != "paper-primary" ||
		req.Input["secondary_id"] != "paper-dup" {
		t.Fatalf("unexpected merge SDK request: %+v", req)
	}
	st, _ = doJSON(http.MethodPost, "/v1/library/merge", MergeHTTPRequest{PrimaryID: "paper-primary"})
	if st != http.StatusBadRequest {
		t.Fatalf("missing secondary_id merge: got %d, want 400", st)
	}

	// 8. POST /v1/cite/format -> cite.format
	st, raw = doJSON(http.MethodPost, "/v1/cite/format", CiteFormatHTTPRequest{
		PaperIDs:   []string{"paper-1", "paper-2"},
		Style:      "gb-t-7714-2015",
		Format:     "markdown",
		AllFormats: true,
	})
	if st != http.StatusOK {
		t.Fatalf("POST /v1/cite/format: status=%d body=%s", st, raw)
	}
	req = be.lastRun(t)
	ids, _ := req.Input["paper_ids"].([]string)
	if req.Operation != "cite.format" ||
		!slices.Equal(ids, []string{"paper-1", "paper-2"}) ||
		req.Options["style"] != "gb-t-7714-2015" ||
		req.Options["format"] != "markdown" ||
		req.Options["all_formats"] != true {
		t.Fatalf("unexpected cite.format SDK request: %+v", req)
	}
	st, _ = doJSON(http.MethodPost, "/v1/cite/format", CiteFormatHTTPRequest{})
	if st != http.StatusBadRequest {
		t.Fatalf("empty paper_ids cite/format: got %d, want 400", st)
	}
}

func TestNativeAPIAsterLinkUDSEndToEnd(t *testing.T) {
	dir := t.TempDir()
	sockPath := filepath.Join(dir, "asterlink-sdk.sock")
	hsPath := filepath.Join(dir, "companion.json")

	be := newFullSDKStub()
	be.runFunc = func(_ context.Context, req sdk.ToolRequest) sdk.RunResult {
		switch req.Operation {
		case "cite.format":
			return sdk.RunResult{
				ProtocolVersion: sdk.ProtocolVersion,
				Tool:            "cite",
				ToolVersion:     "0.1.0",
				JobID:           "job-cite-1",
				Status:          sdk.StatusSucceeded,
				Artifacts:       []sdk.Artifact{},
				Metadata: map[string]any{
					"style":    req.Options["style"],
					"plain":    "Smith, A. (2025). Hydrogel.",
					"markdown": "Smith, A. (2025). *Hydrogel*.",
				},
			}
		default:
			return sdk.RunResult{
				ProtocolVersion: sdk.ProtocolVersion,
				Tool:            req.Tool(),
				ToolVersion:     "0.1.0",
				JobID:           req.JobID,
				Status:          sdk.StatusSucceeded,
				Artifacts:       []sdk.Artifact{},
				Metadata: map[string]any{
					"operation": req.Operation,
					"input":     req.Input,
				},
			}
		}
	}

	srv, err := StartServer(ServerOptions{
		SocketPath:    sockPath,
		ListenAddr:    "disabled",
		HandshakePath: hsPath,
		AppVersion:    "0.2.0",
		Backend:       be,
	})
	if err != nil {
		t.Fatalf("StartServer native UDS failed: %v", err)
	}
	defer srv.Close(context.Background())

	// Verify advertised capabilities in companion.json include the new markers.
	hs, err := ReadHandshake(hsPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, wantCap := range []string{"sdk.v0_1_0", "clipper.v1", "cite.format"} {
		if !slices.Contains(hs.Capabilities, wantCap) {
			t.Fatalf("handshake capabilities %v missing %q", hs.Capabilities, wantCap)
		}
	}

	ctx := context.Background()
	sess, ack, err := asterlink.Dial(ctx, sockPath, asterlink.Hello{
		App:             "asterlab",
		WindowID:        "asterlab-win-1",
		Token:           srv.Token(),
		PreferredFormat: "markdown",
	})
	if err != nil {
		t.Fatalf("asterlink.Dial failed: %v", err)
	}
	defer sess.Close()
	if !ack.Ok {
		t.Fatalf("expected ok hello ack, got %+v", ack)
	}
	for _, wantCap := range []string{"sdk.v0_1_0", "clipper.v1", "cite.format"} {
		if !slices.Contains(ack.Capabilities, wantCap) {
			t.Fatalf("hello ack capabilities %v missing %q", ack.Capabilities, wantCap)
		}
	}

	// 1. UDS sdk.capabilities
	var caps map[string]sdk.ToolCapability
	if err := sess.Call(ctx, "sdk.capabilities", nil, &caps); err != nil {
		t.Fatalf("UDS sdk.capabilities failed: %v", err)
	}
	if !caps["library"].Available || !caps["ingest"].Available || !caps["cite"].Available {
		t.Fatalf("unexpected UDS capabilities: %+v", caps)
	}

	// 2. UDS sdk.run
	var runRes sdk.RunResult
	err = sess.Call(ctx, "sdk.run", sdk.NewRequest("library.find_duplicates").WithJobID("uds-job-1"), &runRes)
	if err != nil {
		t.Fatalf("UDS sdk.run failed: %v", err)
	}
	if !runRes.IsOK() || runRes.JobID != "uds-job-1" || runRes.Metadata["operation"] != "library.find_duplicates" {
		t.Fatalf("unexpected UDS sdk.run result: %+v", runRes)
	}

	// 3. UDS cite.format (direct AsterLab formatting)
	var citeRes sdk.RunResult
	err = sess.Call(ctx, "cite.format", CiteFormatHTTPRequest{
		PaperIDs:   []string{"smith2025gel"},
		Style:      "apa-7th",
		AllFormats: true,
	}, &citeRes)
	if err != nil {
		t.Fatalf("UDS cite.format failed: %v", err)
	}
	if !citeRes.IsOK() || citeRes.Tool != "cite" || citeRes.Metadata["markdown"] != "Smith, A. (2025). *Hydrogel*." {
		t.Fatalf("unexpected UDS cite.format result: %+v", citeRes)
	}
	last := be.lastRun(t)
	if last.Operation != "cite.format" || last.Options["style"] != "apa-7th" || last.Options["all_formats"] != true {
		t.Fatalf("unexpected delegated cite.format request: %+v", last)
	}
}

func TestNativeAPIGraceful501WithoutSDKHandler(t *testing.T) {
	dir := t.TempDir()
	sockPath := filepath.Join(dir, "asterlink-legacy.sock")

	// Plain stubBackend implements ONLY Backend (NOT SDKHandler).
	legacyBackend := &stubBackend{
		workArea: Bounds{X: 0, Y: 0, W: 1920, H: 1080},
	}

	srv, err := StartServer(ServerOptions{
		SocketPath: sockPath,
		ListenAddr: "127.0.0.1:0",
		AppVersion: "0.2.0",
		Backend:    legacyBackend,
	})
	if err != nil {
		t.Fatalf("StartServer failed: %v", err)
	}
	defer srv.Close(context.Background())

	base := "http://" + srv.Addr()
	client := &http.Client{Timeout: 3 * time.Second}

	// Existing endpoint remains 200 OK (100% backward compatibility).
	healthReq, _ := http.NewRequest(http.MethodGet, base+"/v1/health", nil)
	healthReq.Header.Set("Authorization", "Bearer "+srv.Token())
	healthResp, err := client.Do(healthReq)
	if err != nil {
		t.Fatalf("GET /v1/health error: %v", err)
	}
	healthResp.Body.Close()
	if healthResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/health: got %d, want 200", healthResp.StatusCode)
	}

	// Every new HTTP endpoint returns 501 NOT_IMPLEMENTED.
	httpCases := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/v1/sdk/capabilities", ""},
		{http.MethodPost, "/v1/sdk/run", `{"operation":"library.list"}`},
		{http.MethodPost, "/v1/clipper/preview", `{"url":"https://example.com"}`},
		{http.MethodPost, "/v1/clipper/save", `{"url":"https://example.com"}`},
		{http.MethodPost, "/v1/library/ingest", `{"pdf_path":"/tmp/a.pdf"}`},
		{http.MethodGet, "/v1/library/duplicates", ""},
		{http.MethodPost, "/v1/library/merge", `{"primary_id":"a","secondary_id":"b"}`},
		{http.MethodPost, "/v1/cite/format", `{"paper_ids":["a"]}`},
	}

	for _, tc := range httpCases {
		req, _ := http.NewRequest(tc.method, base+tc.path, strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer "+srv.Token())
		if tc.body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s %s error: %v", tc.method, tc.path, err)
		}
		var errBody struct {
			Ok    bool `json:"ok"`
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&errBody)
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotImplemented || errBody.Ok || errBody.Error.Code != "NOT_IMPLEMENTED" {
			t.Fatalf("%s %s: got status=%d body=%+v, want 501 NOT_IMPLEMENTED", tc.method, tc.path, resp.StatusCode, errBody)
		}
	}

	// Every new UDS handler returns NOT_IMPLEMENTED WireError.
	ctx := context.Background()
	sess, _, err := asterlink.Dial(ctx, sockPath, asterlink.Hello{
		App:      "asterlab",
		WindowID: "legacy-win",
		Token:    srv.Token(),
	})
	if err != nil {
		t.Fatalf("asterlink.Dial failed: %v", err)
	}
	defer sess.Close()

	udsCases := []struct {
		method string
		body   any
	}{
		{"sdk.capabilities", nil},
		{"sdk.run", sdk.NewRequest("library.list")},
		{"cite.format", CiteFormatHTTPRequest{PaperIDs: []string{"a"}}},
	}
	for _, tc := range udsCases {
		var out json.RawMessage
		err := sess.Call(ctx, tc.method, tc.body, &out)
		var wireErr *asterlink.WireError
		if !errors.As(err, &wireErr) || wireErr.Code != "NOT_IMPLEMENTED" {
			t.Fatalf("UDS %s: got err=%v, want WireError NOT_IMPLEMENTED", tc.method, err)
		}
	}
}
