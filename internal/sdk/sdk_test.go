package sdk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// 1. Wire DTO & Shared IR Round-Trip Tests
// ---------------------------------------------------------------------------

func TestProtocolWireDTOsRoundTrip(t *testing.T) {
	// Verify all 18 error codes & 21 artifact roles are non-empty and unique.
	errCodes := []string{
		ErrInvalidInput, ErrUnsupported, ErrNotInstalled, ErrNotFound,
		ErrPermissionDenied, ErrAuthMissing, ErrConfigError, ErrProviderError,
		ErrRateLimited, ErrTimeout, ErrNetworkError, ErrVerificationFailed,
		ErrNotEntitled, ErrManualRequired, ErrNoOAVersion, ErrBlockedByHost,
		ErrCancelled, ErrInternal,
	}
	if len(errCodes) != 18 {
		t.Fatalf("expected 18 error codes, got %d", len(errCodes))
	}
	seenCodes := map[string]bool{}
	for _, c := range errCodes {
		if c == "" || seenCodes[c] {
			t.Fatalf("invalid or duplicate error code: %q", c)
		}
		seenCodes[c] = true
	}

	roles := []string{
		RoleSourcePDF, RoleSourceDocument, RoleGeneratedPDF, RoleDocumentBundle,
		RoleOCRRaw, RoleOCRIR, RoleOCRManifest, RoleMarkdown, RoleLayoutJSON,
		RoleTranslationJSON, RoleTranslationCache, RoleTranslatedPDF, RolePreviewPNG,
		RolePaperForgeBundle, RolePaperForgeManifest, RoleCanonicalJSON, RoleOCRPayload,
		RoleSearchResultsJSON, RoleIdentifierQueue, RoleCitations, RoleSupplementary,
	}
	if len(roles) != 21 {
		t.Fatalf("expected 21 standard roles, got %d", len(roles))
	}

	// ToolRequest round-trip + fluent constructors.
	req := TransTranslate("/tmp/paper.pdf", "/tmp/out").
		WithOption("source_lang", "en").
		WithOption("target_lang", "zh").
		WithMetadata("caller", "desktop").
		WithJobID("job-42")
	rawReq, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal ToolRequest: %v", err)
	}
	var decodedReq ToolRequest
	if err := json.Unmarshal(rawReq, &decodedReq); err != nil {
		t.Fatalf("unmarshal ToolRequest: %v", err)
	}
	if decodedReq.ProtocolVersion != ProtocolVersion || decodedReq.Operation != "trans.translate" || decodedReq.JobID != "job-42" {
		t.Fatalf("unexpected ToolRequest round-trip: %+v", decodedReq)
	}
	if decodedReq.Input["path"] != "/tmp/paper.pdf" || decodedReq.Options["target_lang"] != "zh" {
		t.Fatalf("unexpected ToolRequest input/options: %+v", decodedReq)
	}

	// Spot-check all fluent constructors.
	constructors := map[string]ToolRequest{
		"ocr.parse":              OCRParse("a.pdf", "b"),
		"ocr.derive":             OCRDerive("b"),
		"ocr.providers":          OCRProviders(),
		"ocr.doctor":             OCRDoctor(),
		"trans.translate":        TransTranslate("a.pdf", "out"),
		"trans.render":           TransRender("a.pdf", "b", "c.json", "out"),
		"trans.doctor":           TransDoctor(),
		"fetch.search":           FetchSearch("cancer"),
		"fetch.fetch":            FetchFetch([]string{"10.1000/a"}, "out"),
		"fetch.batch":            FetchBatch("ids.txt", "out"),
		"fetch.doctor":           FetchDoctor(),
		"fetch.export_citations": FetchExportCitations([]string{"10.1000/a"}, "bib", "out"),
		"embed.index":            EmbedIndex("units.jsonl", "mem.db"),
		"embed.search":           EmbedSearch("query", "mem.db"),
		"embed.relations":        EmbedRelations("doc-1", "mem.db"),
		"embed.doctor":           EmbedDoctor(),
	}
	for wantOp, r := range constructors {
		if r.Operation != wantOp {
			t.Errorf("constructor produced %q, want %q", r.Operation, wantOp)
		}
		if r.ProtocolVersion != ProtocolVersion {
			t.Errorf("constructor %s missing protocol_version", wantOp)
		}
	}

	// RunResult + Artifact + ErrorInfo round-trip.
	sz := uint64(2048)
	res := RunResult{
		ProtocolVersion: ProtocolVersion,
		Tool:            "trans",
		ToolVersion:     "0.4.3",
		JobID:           "job-42",
		Status:          StatusSucceeded,
		Artifacts: []Artifact{
			{
				Role:      RoleTranslatedPDF,
				Path:      "/tmp/out/translated.pdf",
				MediaType: "application/pdf",
				Bytes:     &sz,
				SHA256:    strings.Repeat("a", 64),
			},
			{
				Role:      RolePreviewPNG,
				Path:      "/tmp/out/previews/p1.png",
				MediaType: "image/png",
			},
			{
				Role:      RolePreviewPNG,
				Path:      "/tmp/out/previews/p2.png",
				MediaType: "image/png",
			},
		},
		Metrics:  map[string]any{"duration_ms": float64(123)},
		Warnings: []string{"minor overflow"},
		Error:    nil,
		Metadata: map[string]any{"doc_id": "d1"},
	}
	if !res.IsOK() || res.Err() != nil {
		t.Fatalf("expected succeeded RunResult to be OK")
	}
	if got := res.Artifact(RoleTranslatedPDF); got == nil || got.Path != "/tmp/out/translated.pdf" {
		t.Fatalf("Artifact(translated_pdf) mismatch: %+v", got)
	}
	if previews := res.ArtifactsOf(RolePreviewPNG); len(previews) != 2 {
		t.Fatalf("expected 2 preview_png artifacts, got %d", len(previews))
	}
	rawRes, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal RunResult: %v", err)
	}
	if !strings.Contains(string(rawRes), `"error":null`) {
		t.Fatalf("expected explicit error:null in JSON envelope, got %s", rawRes)
	}
	var decodedRes RunResult
	if err := json.Unmarshal(rawRes, &decodedRes); err != nil {
		t.Fatalf("unmarshal RunResult: %v", err)
	}
	if !reflect.DeepEqual(decodedRes, res) {
		t.Fatalf("RunResult round-trip mismatch:\ngot:  %+v\nwant: %+v", decodedRes, res)
	}

	// Failed RunResult.Err() unwraps to *ErrorInfo.
	failed := RunResult{
		Tool:   "fetch",
		Status: StatusFailed,
		Error:  &ErrorInfo{Code: ErrRateLimited, Message: "HTTP 429", Stage: "fetch", Retryable: true},
	}
	if failed.IsOK() {
		t.Fatalf("failed RunResult must not be OK")
	}
	var ei *ErrorInfo
	if !errors.As(failed.Err(), &ei) || ei.Code != ErrRateLimited || !ei.Retryable {
		t.Fatalf("failed.Err() did not unwrap to ErrorInfo: %v", failed.Err())
	}

	// Event round-trip.
	ev := Event{
		ProtocolVersion: ProtocolVersion,
		Tool:            "ocr",
		JobID:           "job-1",
		Seq:             3,
		Timestamp:       "2026-12-27T05:00:00.000Z",
		Stage:           "ocr",
		State:           EventProgress,
		Payload:         map[string]any{"page": float64(2)},
	}
	rawEv, err := json.Marshal(ev)
	if err != nil {
		t.Fatalf("marshal Event: %v", err)
	}
	var decodedEv Event
	if err := json.Unmarshal(rawEv, &decodedEv); err != nil {
		t.Fatalf("unmarshal Event: %v", err)
	}
	if !reflect.DeepEqual(decodedEv, ev) {
		t.Fatalf("Event round-trip mismatch")
	}

	// ToolCapability round-trip.
	capObj := ToolCapability{
		ProtocolVersion:  ProtocolVersion,
		Tool:             "ocr",
		ToolVersion:      "0.2.1",
		Operations:       []string{"ocr.parse", "ocr.doctor"},
		Available:        true,
		SupportsProgress: true,
		SupportsCancel:   true,
		Details:          map[string]any{"program": "paperforge-ocr"},
	}
	rawCap, err := json.Marshal(capObj)
	if err != nil {
		t.Fatalf("marshal ToolCapability: %v", err)
	}
	var decodedCap ToolCapability
	if err := json.Unmarshal(rawCap, &decodedCap); err != nil {
		t.Fatalf("unmarshal ToolCapability: %v", err)
	}
	if !reflect.DeepEqual(decodedCap, capObj) {
		t.Fatalf("ToolCapability round-trip mismatch")
	}
}

func TestSharedIRDTOsRoundTrip(t *testing.T) {
	bbox := [4]float64{10.5, 20.0, 200.0, 40.5}
	doc := DocumentIR{
		ProtocolVersion: ProtocolVersion,
		DocID:           "doc-1",
		Title:           "Sample Paper",
		SourcePath:      "paper.pdf",
		PageCount:       10,
		Blocks: []DocumentBlock{
			{
				BlockID:     "b-1",
				Page:        1,
				Role:        "body",
				Text:        "Hello world",
				BBox:        &bbox,
				SectionPath: []string{"Introduction"},
			},
		},
	}
	rawDoc, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal DocumentIR: %v", err)
	}
	var decDoc DocumentIR
	if err := json.Unmarshal(rawDoc, &decDoc); err != nil {
		t.Fatalf("unmarshal DocumentIR: %v", err)
	}
	if !reflect.DeepEqual(decDoc, doc) {
		t.Fatalf("DocumentIR round-trip mismatch:\ngot:  %+v\nwant: %+v", decDoc, doc)
	}

	yr := 2026
	bib := BibItem{
		ItemKey:     "ABCD1234",
		CiteKey:     "smith2026",
		Title:       "Medical AI",
		Authors:     []string{"Smith, Alice"},
		Year:        &yr,
		DOI:         "10.1000/test",
		Abstract:    "Summary text",
		Tags:        []string{"radiology"},
		Collections: []string{"inbox"},
		Attachments: []string{"paper.pdf"},
	}
	rawBib, err := json.Marshal(bib)
	if err != nil {
		t.Fatalf("marshal BibItem: %v", err)
	}
	if !strings.Contains(string(rawBib), `"abstract":"Summary text"`) {
		t.Fatalf("BibItem must serialize Abstract as JSON field `abstract`, got %s", rawBib)
	}
	var decBib BibItem
	if err := json.Unmarshal(rawBib, &decBib); err != nil {
		t.Fatalf("unmarshal BibItem: %v", err)
	}
	if !reflect.DeepEqual(decBib, bib) {
		t.Fatalf("BibItem round-trip mismatch")
	}

	conf := 0.95
	sidecar := AnnotationSidecar{
		ProtocolVersion: ProtocolVersion,
		DocID:           "doc-1",
		SourceHash:      "deadbeef",
		Anchors: []GroundingAnchor{
			{
				AnchorID:   "a-1",
				DocID:      "doc-1",
				Page:       2,
				BlockID:    "b-1",
				BBox:       &bbox,
				Quote:      "key finding",
				Confidence: &conf,
				Method:     "exact",
			},
		},
	}
	rawSidecar, err := json.Marshal(sidecar)
	if err != nil {
		t.Fatalf("marshal AnnotationSidecar: %v", err)
	}
	var decSidecar AnnotationSidecar
	if err := json.Unmarshal(rawSidecar, &decSidecar); err != nil {
		t.Fatalf("unmarshal AnnotationSidecar: %v", err)
	}
	if !reflect.DeepEqual(decSidecar, sidecar) {
		t.Fatalf("AnnotationSidecar round-trip mismatch")
	}

	page := uint32(3)
	unit := RetrievalUnit{
		DocID:       "doc-1",
		UnitID:      "u-1",
		Kind:        "body",
		SectionPath: []string{"Results"},
		Page:        &page,
		BlockID:     "b-7",
		Text:        "Sensitivity was 94%.",
	}
	rawUnit, err := json.Marshal(unit)
	if err != nil {
		t.Fatalf("marshal RetrievalUnit: %v", err)
	}
	var decUnit RetrievalUnit
	if err := json.Unmarshal(rawUnit, &decUnit); err != nil {
		t.Fatalf("unmarshal RetrievalUnit: %v", err)
	}
	if !reflect.DeepEqual(decUnit, unit) {
		t.Fatalf("RetrievalUnit round-trip mismatch")
	}
}

// ---------------------------------------------------------------------------
// 2. RedactSecrets & HashFileArtifact Tests
// ---------------------------------------------------------------------------

func TestRedactSecrets(t *testing.T) {
	orig := map[string]any{
		"api_key":       "sk-live-secret-123456789",
		"ocr_token":     "tok-abc-999",
		"client_secret": "s3cr3t",
		"password":      "hunter2",
		"cookie":        "sid=xyz123",
		"Authorization": "Bearer eyJhbGciOiJIUzI1NiJ9.payload.sig",
		"safe_msg":      "Authorization: Bearer super_secret_token_99 and sk-proj-1234567890abcdef",
		"normal_prose":  "API key is missing; api_key=none",
		"nested": map[string]any{
			"inner_token": "secret-nested",
			"ok":          true,
		},
		"items": []any{
			map[string]any{"password": "pw1", "name": "alice"},
		},
	}

	redacted := RedactSecrets(orig)

	// Original must remain untouched.
	if orig["api_key"] != "sk-live-secret-123456789" {
		t.Fatalf("RedactSecrets mutated original map")
	}

	for _, k := range []string{"api_key", "ocr_token", "client_secret", "password", "cookie", "Authorization"} {
		if redacted[k] != "[REDACTED]" {
			t.Errorf("expected key %q to be [REDACTED], got %v", k, redacted[k])
		}
	}
	safeMsg := redacted["safe_msg"].(string)
	if strings.Contains(safeMsg, "super_secret_token_99") || strings.Contains(safeMsg, "sk-proj-1234567890abcdef") {
		t.Errorf("inline secret leaked in safe_msg: %q", safeMsg)
	}
	if !strings.Contains(safeMsg, "Bearer [REDACTED]") {
		t.Errorf("expected Bearer [REDACTED] in safe_msg: %q", safeMsg)
	}
	if redacted["normal_prose"] != "API key is missing; api_key=none" {
		t.Errorf("normal prose should stay intact, got %q", redacted["normal_prose"])
	}
	nested := redacted["nested"].(map[string]any)
	if nested["inner_token"] != "[REDACTED]" || nested["ok"] != true {
		t.Errorf("unexpected nested redaction: %+v", nested)
	}
	item0 := redacted["items"].([]any)[0].(map[string]any)
	if item0["password"] != "[REDACTED]" || item0["name"] != "alice" {
		t.Errorf("unexpected slice redaction: %+v", item0)
	}
}

func TestHashFileArtifact(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "sample.txt")
	content := []byte("hello paperforge protocol 0.1.0\n")
	if err := os.WriteFile(filePath, content, 0o600); err != nil {
		t.Fatalf("write sample: %v", err)
	}

	sum := sha256.Sum256(content)
	wantHex := hex.EncodeToString(sum[:])

	art := HashFileArtifact(RoleMarkdown, filePath, "text/markdown")
	if !filepath.IsAbs(art.Path) {
		t.Errorf("expected absolute path, got %q", art.Path)
	}
	if art.MediaType != "text/markdown" {
		t.Errorf("media_type = %q, want text/markdown", art.MediaType)
	}
	if art.Bytes == nil || *art.Bytes != uint64(len(content)) {
		t.Errorf("bytes = %v, want %d", art.Bytes, len(content))
	}
	if art.SHA256 != wantHex {
		t.Errorf("sha256 = %q, want %q", art.SHA256, wantHex)
	}

	dirArt := HashFileArtifact(RoleDocumentBundle, dir, "application/octet-stream")
	if dirArt.MediaType != "inode/directory" {
		t.Errorf("dir media_type = %q, want inode/directory", dirArt.MediaType)
	}
	if dirArt.Bytes != nil || dirArt.SHA256 != "" {
		t.Errorf("dir artifact must omit bytes and sha256, got bytes=%v sha256=%q", dirArt.Bytes, dirArt.SHA256)
	}
}

// ---------------------------------------------------------------------------
// 3. Cross-OS Fake Tool Binary Builder (Pure Go, Offline, No Bash/Python)
// ---------------------------------------------------------------------------

var (
	fakeBinOnce   sync.Once
	fakeBinTmpDir string
	fakeBinPath   string
	fakeBinErr    error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if fakeBinTmpDir != "" {
		_ = os.RemoveAll(fakeBinTmpDir)
	}
	os.Exit(code)
}

func buildFakeToolBinary(t *testing.T) string {
	t.Helper()
	fakeBinOnce.Do(func() {
		tmpRoot, err := os.MkdirTemp("", "paperforge-sdk-fakebin-*")
		if err != nil {
			fakeBinErr = err
			return
		}
		fakeBinTmpDir = tmpRoot
		srcPath := filepath.Join(tmpRoot, "main.go")
		binName := "fake-tool"
		if runtime.GOOS == "windows" {
			binName += ".exe"
		}
		outBin := filepath.Join(tmpRoot, binName)
		if err := os.WriteFile(srcPath, []byte(fakeToolSource), 0o600); err != nil {
			fakeBinErr = err
			return
		}
		goMod := "module fake-tool\n\ngo 1.22\n"
		if err := os.WriteFile(filepath.Join(tmpRoot, "go.mod"), []byte(goMod), 0o600); err != nil {
			fakeBinErr = err
			return
		}
		cmd := exec.Command("go", "build", "-o", outBin, ".")
		cmd.Dir = tmpRoot
		if out, err := cmd.CombinedOutput(); err != nil {
			fakeBinErr = errors.New(string(out) + ": " + err.Error())
			return
		}
		fakeBinPath = outBin
	})
	if fakeBinErr != nil {
		t.Fatalf("failed to build fake tool binary: %v", fakeBinErr)
	}
	return fakeBinPath
}

const fakeToolSource = `package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func argValue(args []string, flag string) string {
	for i := 0; i < len(args)-1; i++ {
		if args[i] == flag {
			return args[i+1]
		}
	}
	return ""
}

func hasFlag(args []string, flag string) bool {
	for _, a := range args {
		if a == flag {
			return true
		}
	}
	return false
}

func main() {
	args := os.Args[1:]
	if len(args) == 0 {
		os.Exit(2)
	}

	// Global --version / --help
	if args[0] == "--version" {
		mode := os.Getenv("FAKE_TOOL_KIND")
		if mode == "" {
			mode = "paperforge-tool"
		}
		fmt.Printf("%s 0.9.9\n", mode)
		return
	}
	if args[0] == "--help" {
		fmt.Println("Usage: fake-tool [--no-config] <subcommand>")
		return
	}
	if args[0] == "--no-config" {
		args = args[1:]
	}
	if len(args) == 0 {
		os.Exit(2)
	}

	sub := args[0]
	if hasFlag(args, "--help") {
		switch sub {
		case "parse":
			fmt.Println("parse --cancel-stdin --provider-config-file")
		case "translate":
			fmt.Println("translate --cancel-stdin --ocr-config-file")
		case "fetch":
			fmt.Println("fetch --cancel-stdin")
		case "index":
			fmt.Println("index --cancel-stdin")
		case "schools":
			fmt.Println("schools --json")
		default:
			fmt.Println("help")
		}
		return
	}

	// Audit log of argv + selected env + config files if FAKE_AUDIT_FILE is set
	if auditFile := os.Getenv("FAKE_AUDIT_FILE"); auditFile != "" {
		rec := map[string]any{
			"argv":      os.Args[1:],
			"trans_key": os.Getenv("PAPERFORGE_TRANS_API_KEY"),
			"embed_key": os.Getenv("PAPERFORGE_EMBED_API_KEY"),
		}
		if cfgPath := argValue(args, "--provider-config-file"); cfgPath != "" {
			if raw, err := os.ReadFile(cfgPath); err == nil {
				rec["provider_config_content"] = string(raw)
			}
		}
		if cfgPath := argValue(args, "--ocr-config-file"); cfgPath != "" {
			if raw, err := os.ReadFile(cfgPath); err == nil {
				rec["ocr_config_content"] = string(raw)
			}
		}
		if raw, err := json.Marshal(rec); err == nil {
			_ = os.WriteFile(auditFile, raw, 0o600)
		}
	}

	// Cancel-on-stdin test mode
	if os.Getenv("FAKE_MODE") == "wait_cancel" {
		fmt.Println(` + "`" + `{"event":"page_progress","page":1,"total":10}` + "`" + `)
		sc := bufio.NewScanner(os.Stdin)
		for sc.Scan() {
			if strings.TrimSpace(sc.Text()) == "cancel" {
				fmt.Println(` + "`" + `{"event":"cancelled"}` + "`" + `)
				os.Exit(130)
			}
		}
		time.Sleep(10 * time.Second)
		os.Exit(1)
	}

	if os.Getenv("FAKE_MODE") == "sleep_timeout" {
		time.Sleep(5 * time.Second)
		return
	}

	switch sub {
	case "parse":
		bundleDir := argValue(args, "--bundle")
		_ = os.MkdirAll(filepath.Join(bundleDir, "derived"), 0o755)
		_ = os.MkdirAll(filepath.Join(bundleDir, "raw"), 0o755)
		_ = os.MkdirAll(filepath.Join(bundleDir, "exports"), 0o755)
		_ = os.WriteFile(filepath.Join(bundleDir, "derived", "resolved_document.json"), []byte(` + "`" + `{"doc_id":"doc-1","blocks":[]}` + "`" + `), 0o600)
		_ = os.WriteFile(filepath.Join(bundleDir, "raw", "raw_document.json"), []byte(` + "`" + `{"raw":true}` + "`" + `), 0o600)
		_ = os.WriteFile(filepath.Join(bundleDir, "exports", "fulltext.md"), []byte("# Paper\nBody\n"), 0o600)
		_ = os.WriteFile(filepath.Join(bundleDir, "bundle.manifest.json"), []byte(` + "`" + `{"schema_version":"2.0"}` + "`" + `), 0o600)

		fmt.Println(` + "`" + `{"event":"page_start","page":1}` + "`" + `)
		fmt.Println(` + "`" + `{"event":"page_done","page":1,"blocks":12}` + "`" + `)

		if os.Getenv("FAKE_MODE") == "consistency_fail" {
			fmt.Println(` + "`" + `{"doc_id":"doc-1","consistency_passed":false,"consistency_errors":["missing page 2"],"degradations":["low dpi"]}` + "`" + `)
			os.Exit(2)
		}
		fmt.Println(` + "`" + `{"doc_id":"doc-1","result_hash":"abc123","page_count":1,"block_count":12,"consistency_passed":true,"degradations":[]}` + "`" + `)

	case "translate":
		outDir := argValue(args, "--output")
		cacheOut := argValue(args, "--cache-out")
		_ = os.MkdirAll(filepath.Join(outDir, "previews"), 0o755)
		_ = os.WriteFile(filepath.Join(outDir, "translated.pdf"), []byte("%PDF-1.4\n%fake\n"), 0o600)
		_ = os.WriteFile(filepath.Join(outDir, "layout.json"), []byte(` + "`" + `{"pages":1}` + "`" + `), 0o600)
		_ = os.WriteFile(filepath.Join(outDir, "previews", "page_001.png"), []byte("PNGDATA"), 0o600)
		if cacheOut != "" {
			_ = os.WriteFile(cacheOut, []byte(` + "`" + `{"schema_version":1,"entries":{}}` + "`" + `), 0o600)
		}
		transJSON := map[string]any{
			"schema_version": "0.1.0",
			"doc_id":         "doc-1",
			"source_lang":    "en",
			"target_lang":    "zh",
			"provider":       "openai",
			"overflow":       false,
			"warnings":       []string{},
			"performance": map[string]any{
				"total_ms": 42,
				"stages":   map[string]any{"translate": 30},
			},
		}
		raw, _ := json.Marshal(transJSON)
		_ = os.WriteFile(filepath.Join(outDir, "translation.json"), raw, 0o600)

		fmt.Println(` + "`" + `{"event":"ocr_done","pages":1}` + "`" + `)
		fmt.Println(` + "`" + `{"event":"translate_progress","done":1,"total":1}` + "`" + `)
		fmt.Println(` + "`" + `{"event":"artifacts_written"}` + "`" + `)

	case "render":
		outPDF := argValue(args, "-o")
		_ = os.MkdirAll(filepath.Dir(outPDF), 0o755)
		_ = os.WriteFile(outPDF, []byte("%PDF-1.4\n%rendered\n"), 0o600)
		resp := map[string]any{
			"ok":            true,
			"doc_id":        "doc-1",
			"output_pdf":    outPDF,
			"bytes":         19,
			"pages":         1,
			"cache_hit":     10,
			"cache_missing": 2,
			"duration_ms":   15,
		}
		raw, _ := json.Marshal(resp)
		fmt.Println(string(raw))

	case "fetch":
		outDir := argValue(args, "--output-dir")
		mode := os.Getenv("FAKE_MODE")
		switch mode {
		case "partial":
			pdfPath := filepath.Join(outDir, "paper1.pdf")
			_ = os.WriteFile(pdfPath, []byte("%PDF-1.4\n%oa\n"), 0o600)
			line1, _ := json.Marshal(map[string]any{
				"doi":    "10.1000/ok",
				"status": "FETCHED_OA",
				"artifact": map[string]any{
					"path":   pdfPath,
					"format": "pdf",
					"source": "openalex",
				},
			})
			line2, _ := json.Marshal(map[string]any{
				"doi":     "10.1000/paywall",
				"status":  "NO_OA_VERSION",
				"message": "no open access copy found",
			})
			fmt.Println(string(line1))
			fmt.Println(string(line2))
		case "no_oa":
			line, _ := json.Marshal(map[string]any{
				"doi":     "10.1000/paywall",
				"status":  "NO_OA_VERSION",
				"message": "no open access version",
				"manual_download": map[string]any{
					"summary": "Sign in via institutional library to download PDF.",
					"url":     "https://doi.org/10.1000/paywall",
				},
			})
			fmt.Println(string(line))
		case "rate_limited":
			line, _ := json.Marshal(map[string]any{
				"doi":     "10.1000/busy",
				"status":  "RATE_LIMITED",
				"message": "upstream rate limit exceeded",
			})
			fmt.Println(string(line))
		case "not_entitled":
			line, _ := json.Marshal(map[string]any{
				"doi":     "10.1000/sub",
				"status":  "NOT_ENTITLED",
				"message": "institution lacks subscription",
			})
			fmt.Println(string(line))
		case "blocked":
			line, _ := json.Marshal(map[string]any{
				"doi":     "10.1000/block",
				"status":  "BLOCKED_BY_HOST",
				"message": "host temporarily blocked",
			})
			fmt.Println(string(line))
		case "manual":
			line, _ := json.Marshal(map[string]any{
				"doi":     "10.1000/login",
				"status":  "NEEDS_LOGIN",
				"message": "institutional login required",
				"manual_download": map[string]any{
					"summary": "Open institutional portal and authenticate.",
				},
			})
			fmt.Println(string(line))
		default:
			pdfPath := filepath.Join(outDir, "ok.pdf")
			_ = os.WriteFile(pdfPath, []byte("%PDF-1.4\n%ok\n"), 0o600)
			line, _ := json.Marshal(map[string]any{
				"doi":    "10.1000/ok",
				"status": "FETCHED_OA",
				"artifact": map[string]any{
					"path":   pdfPath,
					"format": "pdf",
				},
			})
			fmt.Println(string(line))
		}

	case "export-citations":
		outPath := argValue(args, "--out")
		bib := "@article{smith2026,\n  title={Demo},\n  year={2026}\n}\n"
		if outPath != "" {
			_ = os.WriteFile(outPath, []byte(bib), 0o600)
		} else {
			fmt.Print(bib)
		}

	case "index":
		dbPath := argValue(args, "--db")
		_ = os.WriteFile(dbPath, []byte("SQLITE-MOCK"), 0o600)
		fmt.Fprintln(os.Stderr, ` + "`" + `{"stage":"embed","state":"progress","payload":{"indexed":5}}` + "`" + `)
		env := map[string]any{
			"protocol_version": "0.1.0",
			"tool":             "embed",
			"status":           "succeeded",
			"artifacts": []map[string]any{
				{"role": "index_db", "path": dbPath, "media_type": "application/x-sqlite3"},
			},
			"metrics":  map[string]any{"indexed_units": 5},
			"metadata": map[string]any{"provider": "local"},
		}
		raw, _ := json.Marshal(env)
		fmt.Println(string(raw))

	case "search":
		// Handle both embed search (has --db) and fetch search
		if argValue(args, "--db") != "" {
			env := map[string]any{
				"protocol_version": "0.1.0",
				"tool":             "embed",
				"status":           "succeeded",
				"artifacts":        []any{},
				"metrics":          map[string]any{"hit_count": 2},
				"metadata":         map[string]any{"hits": []any{map[string]any{"doc_id": "doc-1", "score": 0.91}}},
			}
			raw, _ := json.Marshal(env)
			fmt.Println(string(raw))
		} else {
			resp := map[string]any{
				"query":           args[1],
				"total_estimated": 1,
				"elapsed_ms":      12,
				"hits":            []any{map[string]any{"doi": "10.1000/ok", "title": "Demo"}},
			}
			raw, _ := json.Marshal(resp)
			fmt.Println(string(raw))
		}

	default:
		fmt.Fprintf(os.Stderr, "unknown subcommand %s\n", sub)
		os.Exit(1)
	}
}
`

// ---------------------------------------------------------------------------
// 4. Client Validation & Error Mapping Tests
// ---------------------------------------------------------------------------

func TestClientUnsupportedAndInvalidOption(t *testing.T) {
	fakeBin := buildFakeToolBinary(t)
	client := NewClient(ClientOptions{
		OCRBin:   fakeBin,
		TransBin: fakeBin,
		FetchBin: fakeBin,
		EmbedBin: fakeBin,
	})

	// Unknown tool -> ErrUnsupported + terminal run event.
	var events []Event
	res := client.Run(context.Background(), NewRequest("unknown.op"), RunOptions{
		OnEvent: func(e Event) { events = append(events, e) },
	})
	if res.IsOK() || res.Error == nil || res.Error.Code != ErrUnsupported {
		t.Fatalf("expected ErrUnsupported for unknown tool, got %+v", res)
	}
	if len(events) == 0 || events[len(events)-1].Stage != "run" || events[len(events)-1].State != EventFailed {
		t.Fatalf("expected terminal run/failed event, got %+v", events)
	}

	// Malformed operation without dot -> ErrUnsupported.
	res2 := client.Run(context.Background(), NewRequest("nodot"), RunOptions{})
	if res2.Error == nil || res2.Error.Code != ErrUnsupported {
		t.Fatalf("expected ErrUnsupported for malformed op, got %+v", res2)
	}

	// Unknown operation on known tool -> ErrUnsupported.
	res3 := client.Run(context.Background(), NewRequest("ocr.bogus_verb"), RunOptions{})
	if res3.Error == nil || res3.Error.Code != ErrUnsupported {
		t.Fatalf("expected ErrUnsupported for unknown verb, got %+v", res3)
	}

	// Unknown option on valid operation -> ErrInvalidInput naming offending key.
	res4 := client.Run(context.Background(),
		OCRParse("/nonexistent.pdf", "").WithOption("bogus_flag", true),
		RunOptions{},
	)
	if res4.Error == nil || res4.Error.Code != ErrInvalidInput {
		t.Fatalf("expected ErrInvalidInput for unknown option, got %+v", res4)
	}
	if !strings.Contains(res4.Error.Message, "bogus_flag") {
		t.Fatalf("expected error message to name unknown option, got %q", res4.Error.Message)
	}

	// Unavailable binary -> ErrNotInstalled.
	missingClient := NewClient(ClientOptions{
		OCRBin: filepath.Join(t.TempDir(), "definitely-missing-ocr-bin"),
	})
	res5 := missingClient.Run(context.Background(), OCRDoctor(), RunOptions{})
	if res5.Error == nil || res5.Error.Code != ErrNotInstalled {
		t.Fatalf("expected ErrNotInstalled for missing binary, got %+v", res5)
	}
}

// ---------------------------------------------------------------------------
// 5. Real Subprocess CLI Contract Tests (OCR, Trans, Fetch, Embed, Cancel)
// ---------------------------------------------------------------------------

func TestOCRParseStreamingEventsAndArtifacts(t *testing.T) {
	fakeBin := buildFakeToolBinary(t)
	tmp := t.TempDir()
	srcPDF := filepath.Join(tmp, "paper.pdf")
	if err := os.WriteFile(srcPDF, []byte("%PDF-1.4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	bundleDir := filepath.Join(tmp, "bundle")
	eventFile := filepath.Join(tmp, "events.jsonl")
	auditFile := filepath.Join(tmp, "audit.json")

	client := NewClient(ClientOptions{
		OCRBin: fakeBin,
		DefaultEnv: map[string]string{
			"FAKE_TOOL_KIND":  "paperforge-ocr",
			"FAKE_AUDIT_FILE": auditFile,
		},
	})

	var streamed []Event
	req := OCRParse(srcPDF, bundleDir).
		WithOption("provider", "paddleocr").
		WithOption("provider_config", map[string]any{"api_token": "super-secret-ocr-tok-999"})
	res := client.Run(context.Background(), req, RunOptions{
		EventFile: eventFile,
		OnEvent:   func(e Event) { streamed = append(streamed, e) },
	})
	if !res.IsOK() || res.Status != StatusSucceeded {
		t.Fatalf("ocr.parse failed: %+v (err=%+v)", res, res.Error)
	}
	if res.ToolVersion != "0.9.9" {
		t.Errorf("tool_version = %q, want 0.9.9", res.ToolVersion)
	}
	if _, ok := res.Metrics["duration_ms"]; !ok {
		t.Errorf("missing metrics.duration_ms")
	}

	// Verify monotonic seq starting at 1 and terminal stage="run" event.
	if len(streamed) < 4 {
		t.Fatalf("expected >= 4 events (started + progress + done + run), got %d: %+v", len(streamed), streamed)
	}
	for i, ev := range streamed {
		wantSeq := uint64(i + 1)
		if ev.Seq != wantSeq {
			t.Errorf("event[%d].Seq = %d, want %d", i, ev.Seq, wantSeq)
		}
		if ev.ProtocolVersion != ProtocolVersion || ev.JobID != res.JobID {
			t.Errorf("event[%d] envelope mismatch: %+v", i, ev)
		}
	}
	lastEv := streamed[len(streamed)-1]
	if lastEv.Stage != "run" || lastEv.State != EventDone {
		t.Errorf("expected terminal run/done event, got %+v", lastEv)
	}

	// Verify EventFile JSONL matches streamed events and contains zero secrets.
	fileEvents, err := ReadEvents(eventFile)
	if err != nil {
		t.Fatalf("ReadEvents: %v", err)
	}
	if len(fileEvents) != len(streamed) {
		t.Fatalf("EventFile had %d events, streamed had %d", len(fileEvents), len(streamed))
	}
	rawEvBytes, _ := os.ReadFile(eventFile)
	if strings.Contains(string(rawEvBytes), "super-secret-ocr-tok-999") {
		t.Fatalf("secret leaked into EventFile!")
	}

	// Verify artifacts: document_bundle + ocr_ir + ocr_raw + markdown + ocr_manifest with SHA-256.
	bundleArt := res.Artifact(RoleDocumentBundle)
	if bundleArt == nil || bundleArt.MediaType != "inode/directory" || bundleArt.Bytes != nil || bundleArt.SHA256 != "" {
		t.Fatalf("unexpected document_bundle artifact: %+v", bundleArt)
	}
	for _, role := range []string{RoleOCRIR, RoleOCRRaw, RoleMarkdown, RoleOCRManifest} {
		art := res.Artifact(role)
		if art == nil {
			t.Errorf("missing artifact role %q", role)
			continue
		}
		if len(art.SHA256) != 64 || art.Bytes == nil || *art.Bytes == 0 {
			t.Errorf("artifact %q missing valid sha256/bytes: %+v", role, art)
		}
	}

	// Verify provider_config passed via --provider-config-file (not raw JSON in argv) and temp file cleaned up.
	auditRaw, err := os.ReadFile(auditFile)
	if err != nil {
		t.Fatalf("read audit file: %v", err)
	}
	var audit map[string]any
	if err := json.Unmarshal(auditRaw, &audit); err != nil {
		t.Fatalf("parse audit: %v", err)
	}
	argv := stringSliceFromAny(audit["argv"])
	for _, a := range argv {
		if strings.Contains(a, "super-secret-ocr-tok-999") {
			t.Fatalf("provider_config secret leaked into argv: %v", argv)
		}
	}
	var cfgPath string
	for i := 0; i < len(argv)-1; i++ {
		if argv[i] == "--provider-config-file" {
			cfgPath = argv[i+1]
		}
	}
	if cfgPath == "" {
		t.Fatalf("expected --provider-config-file in argv: %v", argv)
	}
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Errorf("expected temp secret config file %s to be deleted after run", cfgPath)
	}

	// Verify exit code 2 consistency failure -> ErrVerificationFailed.
	failRes := client.Run(context.Background(), OCRParse(srcPDF, filepath.Join(tmp, "bundle-fail")), RunOptions{
		Env: map[string]string{"FAKE_MODE": "consistency_fail"},
	})
	if failRes.Status != StatusFailed || failRes.Error == nil || failRes.Error.Code != ErrVerificationFailed {
		t.Fatalf("expected ErrVerificationFailed on exit 2, got %+v", failRes)
	}
	if failRes.Error.Details["consistency_errors"] == nil {
		t.Errorf("expected consistency_errors in error.details: %+v", failRes.Error)
	}
}

func TestTransTranslateSecretSafetyAndArtifacts(t *testing.T) {
	fakeBin := buildFakeToolBinary(t)
	tmp := t.TempDir()
	srcPDF := filepath.Join(tmp, "paper.pdf")
	if err := os.WriteFile(srcPDF, []byte("%PDF-1.4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cacheIn := filepath.Join(tmp, "cache_in.json")
	if err := os.WriteFile(cacheIn, []byte(`{"schema_version":1,"entries":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cacheOut := filepath.Join(tmp, "cache_out.json")
	outDir := filepath.Join(tmp, "trans_out")
	eventFile := filepath.Join(tmp, "trans_events.jsonl")
	auditFile := filepath.Join(tmp, "trans_audit.json")

	secretAPIKey := "sk-live-trans-secret-xyz987654"
	secretOCRCfg := "ocr-secret-token-abc123456"

	client := NewClient(ClientOptions{
		TransBin: fakeBin,
		DefaultEnv: map[string]string{
			"FAKE_TOOL_KIND":  "paperforge-trans",
			"FAKE_AUDIT_FILE": auditFile,
		},
	})

	req := TransTranslate(srcPDF, outDir).
		WithOption("provider", "openai").
		WithOption("api_key", secretAPIKey).
		WithOption("ocr_provider_config", map[string]any{"token": secretOCRCfg}).
		WithOption("source_lang", "en").
		WithOption("target_lang", "zh").
		WithOption("font_preset", "editorial_serif").
		WithOption("cache_in", cacheIn).
		WithOption("cache_out", cacheOut)

	res := client.Run(context.Background(), req, RunOptions{EventFile: eventFile})
	if !res.IsOK() || res.Status != StatusSucceeded {
		t.Fatalf("trans.translate failed: %+v (err=%+v)", res, res.Error)
	}

	// Verify api_key arrived strictly via PAPERFORGE_TRANS_API_KEY and NEVER in argv or event file.
	auditRaw, err := os.ReadFile(auditFile)
	if err != nil {
		t.Fatalf("read audit: %v", err)
	}
	var audit map[string]any
	if err := json.Unmarshal(auditRaw, &audit); err != nil {
		t.Fatalf("parse audit: %v", err)
	}
	if audit["trans_key"] != secretAPIKey {
		t.Errorf("expected PAPERFORGE_TRANS_API_KEY=%q, got %v", secretAPIKey, audit["trans_key"])
	}
	argv := stringSliceFromAny(audit["argv"])
	argvJoined := strings.Join(argv, " ")
	if strings.Contains(argvJoined, secretAPIKey) {
		t.Fatalf("api_key leaked into argv: %v", argv)
	}
	if strings.Contains(argvJoined, secretOCRCfg) {
		t.Fatalf("ocr_provider_config secret leaked into argv: %v", argv)
	}
	if !strings.Contains(argvJoined, "--ocr-config-file") || !strings.Contains(argvJoined, "--font-preset editorial_serif") {
		t.Errorf("expected --ocr-config-file and --font-preset in argv: %v", argv)
	}

	evBytes, _ := os.ReadFile(eventFile)
	if strings.Contains(string(evBytes), secretAPIKey) || strings.Contains(string(evBytes), secretOCRCfg) {
		t.Fatalf("secret leaked into EventFile!")
	}

	// Verify artifacts collected.
	for _, role := range []string{RoleTranslatedPDF, RoleLayoutJSON, RoleTranslationJSON, RoleTranslationCache, RolePreviewPNG} {
		if res.Artifact(role) == nil {
			t.Errorf("missing expected trans artifact role %q", role)
		}
	}

	// Also test trans.render with cache_missing warning.
	bundleDir := filepath.Join(tmp, "bundle_render")
	if err := os.MkdirAll(bundleDir, 0o755); err != nil {
		t.Fatal(err)
	}
	renderOut := filepath.Join(tmp, "render_out")
	renderRes := client.Run(context.Background(), TransRender(srcPDF, bundleDir, cacheOut, renderOut), RunOptions{})
	if !renderRes.IsOK() || renderRes.Artifact(RoleTranslatedPDF) == nil {
		t.Fatalf("trans.render failed: %+v (err=%+v)", renderRes, renderRes.Error)
	}
	if len(renderRes.Warnings) == 0 || !strings.Contains(renderRes.Warnings[0], "cache missed 2") {
		t.Errorf("expected cache_missing warning, got %v", renderRes.Warnings)
	}
}

func TestFetchStatusAndErrorMappings(t *testing.T) {
	fakeBin := buildFakeToolBinary(t)
	tmp := t.TempDir()
	client := NewClient(ClientOptions{
		FetchBin: fakeBin,
		DefaultEnv: map[string]string{
			"FAKE_TOOL_KIND": "paperforge-fetch",
		},
	})

	// 1. Partial: 1 success + 1 NO_OA_VERSION -> StatusPartial, source_pdf artifact collected.
	partialDir := filepath.Join(tmp, "partial")
	partialRes := client.Run(context.Background(), FetchFetch([]string{"10.1000/ok", "10.1000/paywall"}, partialDir), RunOptions{
		Env: map[string]string{"FAKE_MODE": "partial"},
	})
	if partialRes.Status != StatusPartial || !partialRes.IsOK() {
		t.Fatalf("expected StatusPartial, got %+v", partialRes)
	}
	if partialRes.Artifact(RoleSourcePDF) == nil {
		t.Errorf("expected source_pdf artifact in partial result")
	}

	// 2. Failure mapping matrix.
	cases := []struct {
		mode            string
		wantCode        string
		wantRetryable   bool
		wantRemediation string
	}{
		{"no_oa", ErrNoOAVersion, false, "Sign in via institutional library"},
		{"rate_limited", ErrRateLimited, true, ""},
		{"not_entitled", ErrNotEntitled, false, ""},
		{"blocked", ErrBlockedByHost, true, ""},
		{"manual", ErrManualRequired, false, "Open institutional portal"},
	}
	for _, tc := range cases {
		res := client.Run(context.Background(), FetchFetch([]string{"10.1000/x"}, filepath.Join(tmp, tc.mode)), RunOptions{
			Env: map[string]string{"FAKE_MODE": tc.mode},
		})
		if res.Status != StatusFailed || res.Error == nil {
			t.Fatalf("mode %s: expected failed RunResult, got %+v", tc.mode, res)
		}
		if res.Error.Code != tc.wantCode {
			t.Errorf("mode %s: error.code = %q, want %q", tc.mode, res.Error.Code, tc.wantCode)
		}
		if res.Error.Retryable != tc.wantRetryable {
			t.Errorf("mode %s: retryable = %v, want %v", tc.mode, res.Error.Retryable, tc.wantRetryable)
		}
		if tc.wantRemediation != "" {
			if !strings.Contains(res.Error.Remediation, tc.wantRemediation) {
				t.Errorf("mode %s: remediation = %q, want substring %q", tc.mode, res.Error.Remediation, tc.wantRemediation)
			}
			if res.Error.Details["manual_download"] == nil {
				t.Errorf("mode %s: expected manual_download preserved in error.details", tc.mode)
			}
		}
	}

	// 3. Citations export produces RoleCitations artifact.
	citDir := filepath.Join(tmp, "cit")
	citRes := client.Run(context.Background(), FetchExportCitations([]string{"10.1000/ok"}, "bibtex", citDir), RunOptions{})
	if !citRes.IsOK() || citRes.Artifact(RoleCitations) == nil {
		t.Fatalf("fetch.export_citations failed: %+v (err=%+v)", citRes, citRes.Error)
	}
}

func TestEmbedIndexAndSearch(t *testing.T) {
	fakeBin := buildFakeToolBinary(t)
	tmp := t.TempDir()
	jsonlPath := filepath.Join(tmp, "units.jsonl")
	if err := os.WriteFile(jsonlPath, []byte(`{"doc_id":"d1","unit_id":"u1","text":"hello"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(tmp, "mem.db")
	auditFile := filepath.Join(tmp, "embed_audit.json")

	client := NewClient(ClientOptions{
		EmbedBin: fakeBin,
		DefaultEnv: map[string]string{
			"FAKE_TOOL_KIND":  "paperforge-embed",
			"FAKE_AUDIT_FILE": auditFile,
		},
	})

	var gotStderrProgress bool
	res := client.Run(context.Background(),
		EmbedIndex(jsonlPath, dbPath).WithOption("api_key", "embed-secret-key-555"),
		RunOptions{
			OnEvent: func(e Event) {
				if e.Stage == "embed" && e.State == EventProgress {
					gotStderrProgress = true
				}
			},
		},
	)
	if !res.IsOK() || res.Status != StatusSucceeded {
		t.Fatalf("embed.index failed: %+v (err=%+v)", res, res.Error)
	}
	if !gotStderrProgress {
		t.Errorf("expected stderr progress event forwarded from paperforge-embed")
	}
	if res.Artifact("index_db") == nil {
		t.Errorf("expected index_db artifact")
	}

	auditRaw, _ := os.ReadFile(auditFile)
	var audit map[string]any
	_ = json.Unmarshal(auditRaw, &audit)
	if audit["embed_key"] != "embed-secret-key-555" {
		t.Errorf("expected PAPERFORGE_EMBED_API_KEY passed via env, got %v", audit["embed_key"])
	}

	searchRes := client.Run(context.Background(), EmbedSearch("radiology", dbPath), RunOptions{})
	if !searchRes.IsOK() {
		t.Fatalf("embed.search failed: %+v", searchRes)
	}
}

func TestGracefulCancelStdinAndTimeout(t *testing.T) {
	fakeBin := buildFakeToolBinary(t)
	tmp := t.TempDir()
	srcPDF := filepath.Join(tmp, "cancel.pdf")
	if err := os.WriteFile(srcPDF, []byte("%PDF-1.4\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	client := NewClient(ClientOptions{
		OCRBin: fakeBin,
		DefaultEnv: map[string]string{
			"FAKE_TOOL_KIND": "paperforge-ocr",
		},
	})

	// Cancel via context once first progress event arrives -> child receives "cancel\n" and exits 130.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var events []Event
	var evMu sync.Mutex
	started := time.Now()
	res := client.Run(ctx, OCRParse(srcPDF, filepath.Join(tmp, "b-cancel")), RunOptions{
		Env: map[string]string{"FAKE_MODE": "wait_cancel"},
		OnEvent: func(e Event) {
			evMu.Lock()
			events = append(events, e)
			evMu.Unlock()
			if e.Stage == "ocr" && e.State == EventProgress {
				cancel()
			}
		},
	})
	elapsed := time.Since(started)
	if res.Status != StatusCancelled {
		t.Fatalf("expected StatusCancelled, got %+v (err=%+v)", res, res.Error)
	}
	if res.Error == nil || res.Error.Code != ErrCancelled {
		t.Fatalf("expected ErrCancelled, got %+v", res.Error)
	}
	if elapsed > 4*time.Second {
		t.Errorf("graceful cancel took too long: %v", elapsed)
	}
	evMu.Lock()
	lastEv := events[len(events)-1]
	evMu.Unlock()
	if lastEv.Stage != "run" || lastEv.State != EventCancelled {
		t.Errorf("expected terminal run/cancelled event, got %+v", lastEv)
	}

	// Timeout -> StatusFailed + ErrTimeout (retryable=true).
	toRes := client.Run(context.Background(), OCRParse(srcPDF, filepath.Join(tmp, "b-timeout")), RunOptions{
		Timeout: 250 * time.Millisecond,
		Env:     map[string]string{"FAKE_MODE": "sleep_timeout"},
	})
	if toRes.Status != StatusFailed || toRes.Error == nil || toRes.Error.Code != ErrTimeout || !toRes.Error.Retryable {
		t.Fatalf("expected retryable ErrTimeout, got %+v (err=%+v)", toRes, toRes.Error)
	}
}

// ---------------------------------------------------------------------------
// 6. Custom In-Process Adapter Registration, Capability Cache & Compose
// ---------------------------------------------------------------------------

type mockNativeAdapter struct {
	name       string
	ops        []string
	probeCount atomic.Int32
	failOnOp   string
}

func (m *mockNativeAdapter) Name() string         { return m.name }
func (m *mockNativeAdapter) Operations() []string { return m.ops }

func (m *mockNativeAdapter) Capability(_ context.Context) ToolCapability {
	m.probeCount.Add(1)
	return ToolCapability{
		ProtocolVersion:  ProtocolVersion,
		Tool:             m.name,
		ToolVersion:      "1.0.0-native",
		Operations:       m.ops,
		Available:        true,
		SupportsProgress: true,
		SupportsCancel:   true,
	}
}

func (m *mockNativeAdapter) Run(_ context.Context, req ToolRequest, exec *ExecutionContext) RunResult {
	exec.Emit(m.name, EventStarted, map[string]any{"operation": req.Operation})
	if req.Operation == m.failOnOp {
		errInfo := &ErrorInfo{Code: ErrProviderError, Message: "simulated failure", Stage: m.name}
		exec.Emit(m.name, EventFailed, map[string]any{"operation": req.Operation})
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	exec.Emit(m.name, EventDone, map[string]any{"operation": req.Operation})
	return exec.Finish(StatusSucceeded, nil, nil, nil, nil, map[string]any{"handled": req.Operation})
}

func TestCustomAdapterCapabilityCacheAndCompose(t *testing.T) {
	lib := &mockNativeAdapter{name: "library", ops: []string{"library.upsert", "library.fail"}}
	cite := &mockNativeAdapter{name: "cite", ops: []string{"cite.format"}}

	client := NewClient(ClientOptions{
		EnabledTools: []string{"ocr"},
		Adapters:     []ToolAdapter{lib},
	})
	client.RegisterAdapter(cite)

	// Lazy caching: probing library must NOT probe cite.
	capLib, ok := client.Capability(context.Background(), "library")
	if !ok || !capLib.Available || capLib.ToolVersion != "1.0.0-native" {
		t.Fatalf("unexpected library capability: %+v", capLib)
	}
	if lib.probeCount.Load() != 1 || cite.probeCount.Load() != 0 {
		t.Fatalf("expected lazy probe (lib=1, cite=0), got lib=%d cite=%d", lib.probeCount.Load(), cite.probeCount.Load())
	}

	// Cached on second call.
	_, _ = client.Capability(context.Background(), "library")
	if lib.probeCount.Load() != 1 {
		t.Fatalf("expected cached capability, got %d probes", lib.probeCount.Load())
	}

	// Invalidate triggers fresh probe.
	client.InvalidateCapability("library")
	_, _ = client.Capability(context.Background(), "library")
	if lib.probeCount.Load() != 2 {
		t.Fatalf("expected re-probe after invalidate, got %d", lib.probeCount.Load())
	}

	// Compose succeeding 2-step pipeline.
	results, err := client.Compose(context.Background(), []ToolRequest{
		NewRequest("library.upsert").WithInput("key", "P1"),
		NewRequest("cite.format").WithInput("key", "P1"),
	}, RunOptions{})
	if err != nil {
		t.Fatalf("Compose succeeded pipeline returned err: %v", err)
	}
	if len(results) != 2 || results[0].Metadata["handled"] != "library.upsert" || results[1].Metadata["handled"] != "cite.format" {
		t.Fatalf("unexpected Compose results: %+v", results)
	}

	// Compose stops immediately on failure without running step 3.
	lib.failOnOp = "library.fail"
	var executedOps []string
	failResults, failErr := client.Compose(context.Background(), []ToolRequest{
		NewRequest("library.upsert"),
		NewRequest("library.fail"),
		NewRequest("cite.format"),
	}, RunOptions{
		OnEvent: func(e Event) {
			if e.State == EventStarted {
				if op, ok := e.Payload["operation"].(string); ok {
					executedOps = append(executedOps, op)
				}
			}
		},
	})
	if failErr == nil {
		t.Fatalf("expected Compose to return error on failed step")
	}
	if len(failResults) != 2 {
		t.Fatalf("expected Compose to stop after step 2, got %d results", len(failResults))
	}
	if len(executedOps) != 2 || executedOps[0] != "library.upsert" || executedOps[1] != "library.fail" {
		t.Fatalf("step 3 should not have run; executedOps = %v", executedOps)
	}

	// SetToolBinary rejects non-builtin tools and accepts builtin tools.
	if err := client.SetToolBinary("library", "/tmp/x"); err == nil {
		t.Errorf("expected SetToolBinary to reject non-builtin tool")
	}
	if err := client.SetToolBinary("ocr", buildFakeToolBinary(t)); err != nil {
		t.Errorf("SetToolBinary(ocr) failed: %v", err)
	}
	ocrCap, ok := client.Capability(context.Background(), "ocr")
	if !ok || !ocrCap.Available {
		t.Errorf("expected ocr available after SetToolBinary, got %+v", ocrCap)
	}
}

func TestSecretConfigFilePermissionsSkipHashAndConcurrency(t *testing.T) {
	// 1. Secret config file created with 0o600 on Unix and removed on cleanup.
	cfgPath, cleanup, err := writeSecretConfigFile("unit-test", "job-1", map[string]any{"token": "abc"}, t.TempDir())
	if err != nil {
		t.Fatalf("writeSecretConfigFile: %v", err)
	}
	info, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatalf("stat secret file: %v", err)
	}
	if runtime.GOOS != "windows" {
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Errorf("secret temp file perm = %o, want 0600", perm)
		}
	}
	cleanup()
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Errorf("expected secret file deleted on cleanup")
	}

	// 2. fetch.search with OutputDir + SkipArtifactHash skips SHA-256 while keeping bytes.
	fakeBin := buildFakeToolBinary(t)
	outDir := filepath.Join(t.TempDir(), "search_out")
	client := NewClient(ClientOptions{
		OCRBin:   fakeBin,
		TransBin: fakeBin,
		FetchBin: fakeBin,
		EmbedBin: fakeBin,
	})
	searchRes := client.Run(context.Background(), FetchSearch("transformer").WithOutputDir(outDir), RunOptions{
		SkipArtifactHash: true,
	})
	if !searchRes.IsOK() {
		t.Fatalf("fetch.search failed: %+v", searchRes)
	}
	sArt := searchRes.Artifact(RoleSearchResultsJSON)
	if sArt == nil || sArt.Bytes == nil || *sArt.Bytes == 0 || sArt.SHA256 != "" {
		t.Fatalf("expected search_results_json with bytes and skipped sha256, got %+v", sArt)
	}

	// 3. Concurrent Capabilities() + Run() across goroutines under -race.
	native := &mockNativeAdapter{name: "zotero", ops: []string{"zotero.sync"}}
	client.RegisterAdapter(native)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			caps := client.Capabilities(context.Background())
			if !caps["zotero"].Available {
				t.Errorf("goroutine %d: zotero unavailable", idx)
			}
			res := client.Run(context.Background(), NewRequest("zotero.sync"), RunOptions{})
			if !res.IsOK() {
				t.Errorf("goroutine %d: zotero.sync failed: %+v", idx, res)
			}
		}(i)
	}
	wg.Wait()
}
