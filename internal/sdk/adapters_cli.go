package sdk

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// ---------------------------------------------------------------------------
// Shared CLI capability probe & typed option/input validation helpers
// ---------------------------------------------------------------------------

func probeCLICapability(ctx context.Context, tool, bin string, ops []string) ToolCapability {
	version, versionOutput, ok, reason := probeToolVersion(ctx, bin)
	if !ok {
		return UnavailableCapability(tool, ops, bin, reason)
	}
	opsCopy := make([]string, len(ops))
	copy(opsCopy, ops)
	details := map[string]any{
		"program": bin,
	}
	if versionOutput != "" {
		details["version_output"] = versionOutput
	}
	return ToolCapability{
		ProtocolVersion:  ProtocolVersion,
		Tool:             tool,
		ToolVersion:      version,
		Operations:       opsCopy,
		Available:        true,
		SupportsProgress: true,
		SupportsCancel:   true,
		Details:          details,
	}
}

func invalidInputErr(stage, msg string) *ErrorInfo {
	return &ErrorInfo{
		Code:    ErrInvalidInput,
		Message: msg,
		Stage:   stage,
	}
}

func notFoundErr(stage, msg string) *ErrorInfo {
	return &ErrorInfo{
		Code:    ErrNotFound,
		Message: msg,
		Stage:   stage,
	}
}

func internalErr(stage, msg string) *ErrorInfo {
	return &ErrorInfo{
		Code:    ErrInternal,
		Message: msg,
		Stage:   stage,
	}
}

func rejectUnknownOptions(options map[string]any, allowed []string, operation, stage string) *ErrorInfo {
	if len(options) == 0 {
		return nil
	}
	var unknown []string
	for k := range options {
		if !slices.Contains(allowed, k) {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) == 0 {
		return nil
	}
	sort.Strings(unknown)
	return &ErrorInfo{
		Code:        ErrInvalidInput,
		Message:     fmt.Sprintf("unknown option(s) for %s: %s", operation, strings.Join(unknown, ", ")),
		Stage:       stage,
		Remediation: "Remove or correct the unknown option.",
	}
}

func optString(options map[string]any, key, stage string) (string, bool, *ErrorInfo) {
	if options == nil {
		return "", false, nil
	}
	raw, exists := options[key]
	if !exists || raw == nil {
		return "", false, nil
	}
	s, ok := raw.(string)
	if !ok {
		return "", false, invalidInputErr(stage, fmt.Sprintf("option `%s` must be a string", key))
	}
	return s, true, nil
}

func optAliasString(options map[string]any, primary, alias, stage string) (string, bool, *ErrorInfo) {
	v1, ok1, err1 := optString(options, primary, stage)
	if err1 != nil {
		return "", false, err1
	}
	v2, ok2, err2 := optString(options, alias, stage)
	if err2 != nil {
		return "", false, err2
	}
	if ok1 && ok2 && v1 != v2 {
		return "", false, invalidInputErr(stage, fmt.Sprintf("pass only one of `%s` or `%s`", primary, alias))
	}
	if ok1 {
		return v1, true, nil
	}
	if ok2 {
		return v2, true, nil
	}
	return "", false, nil
}

func optBool(options map[string]any, key, stage string) (bool, bool, *ErrorInfo) {
	if options == nil {
		return false, false, nil
	}
	raw, exists := options[key]
	if !exists || raw == nil {
		return false, false, nil
	}
	b, ok := raw.(bool)
	if !ok {
		return false, false, invalidInputErr(stage, fmt.Sprintf("option `%s` must be a boolean", key))
	}
	return b, true, nil
}

func toUint64(raw any) (uint64, bool) {
	switch v := raw.(type) {
	case uint64:
		return v, true
	case uint:
		return uint64(v), true
	case uint32:
		return uint64(v), true
	case int:
		if v < 0 {
			return 0, false
		}
		return uint64(v), true
	case int64:
		if v < 0 {
			return 0, false
		}
		return uint64(v), true
	case int32:
		if v < 0 {
			return 0, false
		}
		return uint64(v), true
	case float64:
		if v < 0 || math.IsNaN(v) || math.IsInf(v, 0) || math.Trunc(v) != v {
			return 0, false
		}
		return uint64(v), true
	case json.Number:
		u, err := strconv.ParseUint(v.String(), 10, 64)
		return u, err == nil
	default:
		return 0, false
	}
}

func toInt64(raw any) (int64, bool) {
	switch v := raw.(type) {
	case int64:
		return v, true
	case int:
		return int64(v), true
	case int32:
		return int64(v), true
	case uint64:
		if v > math.MaxInt64 {
			return 0, false
		}
		return int64(v), true
	case uint:
		if uint64(v) > math.MaxInt64 {
			return 0, false
		}
		return int64(v), true
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Trunc(v) != v {
			return 0, false
		}
		return int64(v), true
	case json.Number:
		i, err := v.Int64()
		return i, err == nil
	default:
		return 0, false
	}
}

func optUint64(options map[string]any, key, stage string) (uint64, bool, *ErrorInfo) {
	if options == nil {
		return 0, false, nil
	}
	raw, exists := options[key]
	if !exists || raw == nil {
		return 0, false, nil
	}
	u, ok := toUint64(raw)
	if !ok {
		return 0, false, invalidInputErr(stage, fmt.Sprintf("option `%s` must be a non-negative integer", key))
	}
	return u, true, nil
}

func optInt64(options map[string]any, key, stage string) (int64, bool, *ErrorInfo) {
	if options == nil {
		return 0, false, nil
	}
	raw, exists := options[key]
	if !exists || raw == nil {
		return 0, false, nil
	}
	i, ok := toInt64(raw)
	if !ok {
		return 0, false, invalidInputErr(stage, fmt.Sprintf("option `%s` must be an integer", key))
	}
	return i, true, nil
}

func optObject(options map[string]any, key, stage string) (map[string]any, bool, *ErrorInfo) {
	if options == nil {
		return nil, false, nil
	}
	raw, exists := options[key]
	if !exists || raw == nil {
		return nil, false, nil
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, false, invalidInputErr(stage, fmt.Sprintf("option `%s` must be a JSON object", key))
	}
	return m, true, nil
}

func optStringList(options map[string]any, key, stage string) ([]string, bool, *ErrorInfo) {
	if options == nil {
		return nil, false, nil
	}
	raw, exists := options[key]
	if !exists || raw == nil {
		return nil, false, nil
	}
	switch v := raw.(type) {
	case string:
		var out []string
		for _, part := range strings.Split(v, ",") {
			trimmed := strings.TrimSpace(part)
			if trimmed != "" {
				out = append(out, trimmed)
			}
		}
		return out, true, nil
	case []string:
		out := make([]string, len(v))
		copy(out, v)
		return out, true, nil
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			s, ok := item.(string)
			if !ok {
				return nil, false, invalidInputErr(stage, fmt.Sprintf("option `%s` must contain strings", key))
			}
			out = append(out, s)
		}
		return out, true, nil
	default:
		return nil, false, invalidInputErr(stage, fmt.Sprintf("option `%s` must be a string or array of strings", key))
	}
}

func optPageList(options map[string]any, key, stage string) ([]uint64, bool, *ErrorInfo) {
	if options == nil {
		return nil, false, nil
	}
	raw, exists := options[key]
	if !exists || raw == nil {
		return nil, false, nil
	}
	var pages []uint64
	switch v := raw.(type) {
	case string:
		for _, part := range strings.Split(v, ",") {
			trimmed := strings.TrimSpace(part)
			if trimmed == "" {
				continue
			}
			p, err := strconv.ParseUint(trimmed, 10, 64)
			if err != nil {
				return nil, false, invalidInputErr(stage, fmt.Sprintf("option `%s` must contain page numbers", key))
			}
			if p == 0 {
				return nil, false, invalidInputErr(stage, fmt.Sprintf("option `%s` page numbers must be >= 1", key))
			}
			pages = append(pages, p)
		}
	case []int:
		for _, n := range v {
			if n <= 0 {
				return nil, false, invalidInputErr(stage, fmt.Sprintf("option `%s` page numbers must be >= 1", key))
			}
			pages = append(pages, uint64(n))
		}
	case []uint64:
		for _, p := range v {
			if p == 0 {
				return nil, false, invalidInputErr(stage, fmt.Sprintf("option `%s` page numbers must be >= 1", key))
			}
			pages = append(pages, p)
		}
	case []any:
		for _, item := range v {
			p, ok := toUint64(item)
			if !ok {
				return nil, false, invalidInputErr(stage, fmt.Sprintf("option `%s` must contain positive integers", key))
			}
			if p == 0 {
				return nil, false, invalidInputErr(stage, fmt.Sprintf("option `%s` page numbers must be >= 1", key))
			}
			pages = append(pages, p)
		}
	default:
		return nil, false, invalidInputErr(stage, fmt.Sprintf("option `%s` must be an array of page numbers or comma-separated string", key))
	}
	if len(pages) == 0 {
		return nil, false, invalidInputErr(stage, fmt.Sprintf("option `%s` must not be empty", key))
	}
	return pages, true, nil
}

func inputPath(input map[string]any, keys []string, stage string) (string, bool, *ErrorInfo) {
	if input == nil {
		return "", false, nil
	}
	for _, key := range keys {
		raw, exists := input[key]
		if !exists || raw == nil {
			continue
		}
		s, ok := raw.(string)
		if !ok || strings.TrimSpace(s) == "" {
			return "", false, invalidInputErr(stage, fmt.Sprintf("input `%s` must be a non-empty path string", key))
		}
		return s, true, nil
	}
	return "", false, nil
}

func inputString(input map[string]any, key, stage string) (string, bool, *ErrorInfo) {
	if input == nil {
		return "", false, nil
	}
	raw, exists := input[key]
	if !exists || raw == nil {
		return "", false, nil
	}
	s, ok := raw.(string)
	if !ok {
		return "", false, invalidInputErr(stage, fmt.Sprintf("input `%s` must be a string", key))
	}
	return s, true, nil
}

func inputStringList(input map[string]any, key, stage string) ([]string, bool, *ErrorInfo) {
	if input == nil {
		return nil, false, nil
	}
	raw, exists := input[key]
	if !exists || raw == nil {
		return nil, false, nil
	}
	switch v := raw.(type) {
	case string:
		if strings.TrimSpace(v) == "" {
			return nil, false, invalidInputErr(stage, fmt.Sprintf("input `%s` must not contain empty strings", key))
		}
		return []string{v}, true, nil
	case []string:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if strings.TrimSpace(item) == "" {
				return nil, false, invalidInputErr(stage, fmt.Sprintf("input `%s` must not contain empty strings", key))
			}
			out = append(out, item)
		}
		return out, true, nil
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			s, ok := item.(string)
			if !ok {
				return nil, false, invalidInputErr(stage, fmt.Sprintf("input `%s` must contain strings", key))
			}
			if strings.TrimSpace(s) == "" {
				return nil, false, invalidInputErr(stage, fmt.Sprintf("input `%s` must not contain empty strings", key))
			}
			out = append(out, s)
		}
		return out, true, nil
	default:
		return nil, false, invalidInputErr(stage, fmt.Sprintf("input `%s` must be an array of strings", key))
	}
}

func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func isDirectory(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func stringSliceFromAny(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		if ss, ok2 := v.([]string); ok2 {
			out := make([]string, len(ss))
			copy(out, ss)
			return out
		}
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func mapString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	s, _ := m[key].(string)
	return s
}

func mapBool(m map[string]any, key string) (bool, bool) {
	if m == nil {
		return false, false
	}
	b, ok := m[key].(bool)
	return b, ok
}

func mapUint64(m map[string]any, key string) (uint64, bool) {
	if m == nil {
		return 0, false
	}
	raw, exists := m[key]
	if !exists {
		return 0, false
	}
	return toUint64(raw)
}

func mapObject(m map[string]any, key string) map[string]any {
	if m == nil {
		return nil
	}
	obj, _ := m[key].(map[string]any)
	return obj
}

func checkContextCancelled(ctx context.Context, operation, stage string) (string, *ErrorInfo) {
	if ctx == nil || ctx.Err() == nil {
		return "", nil
	}
	if ctx.Err() == context.DeadlineExceeded {
		return StatusFailed, &ErrorInfo{
			Code:      ErrTimeout,
			Message:   fmt.Sprintf("%s timed out", operation),
			Stage:     stage,
			Retryable: true,
		}
	}
	return StatusCancelled, &ErrorInfo{
		Code:    ErrCancelled,
		Message: fmt.Sprintf("%s cancelled", operation),
		Stage:   stage,
	}
}

// ---------------------------------------------------------------------------
// 1. OCRAdapter (paperforge-ocr, Protocol 0.1.0 §3.2)
// ---------------------------------------------------------------------------

var (
	ocrOperations = []string{"ocr.parse", "ocr.derive", "ocr.providers", "ocr.doctor"}
	ocrParseOpts  = []string{
		"provider",
		"provider_config",
		"doc_id",
		"pdf_path",
		"arbiter_mode",
		"uncaged_seam1",
		"pdf_backend",
		"materialize_assets",
		"export_markdown",
	}
	ocrDeriveOpts = []string{
		"pdf_path",
		"arbiter_mode",
		"uncaged_seam1",
		"pdf_backend",
		"materialize_assets",
		"export_markdown",
	}
)

// OCRAdapter wraps the paperforge-ocr CLI under Protocol 0.1.0.
type OCRAdapter struct {
	bin string

	parseFlagsOnce             sync.Once
	supportsCancelStdin        bool
	supportsProviderConfigFile bool
}

// NewOCRAdapter creates a PaperForge-ocr CLI adapter for binary bin.
func NewOCRAdapter(bin string) *OCRAdapter {
	return &OCRAdapter{bin: bin}
}

func (a *OCRAdapter) Name() string { return "ocr" }

func (a *OCRAdapter) Operations() []string {
	out := make([]string, len(ocrOperations))
	copy(out, ocrOperations)
	return out
}

func (a *OCRAdapter) Capability(ctx context.Context) ToolCapability {
	return probeCLICapability(ctx, "ocr", a.bin, ocrOperations)
}

func (a *OCRAdapter) probeParseFlags(_ context.Context) (cancelStdin, providerConfigFile bool) {
	a.parseFlagsOnce.Do(func() {
		a.supportsCancelStdin = probeHelpFlag(context.Background(), a.bin, "parse", "--cancel-stdin")
		a.supportsProviderConfigFile = probeHelpFlag(context.Background(), a.bin, "parse", "--provider-config-file")
	})
	return a.supportsCancelStdin, a.supportsProviderConfigFile
}

func (a *OCRAdapter) Run(ctx context.Context, req ToolRequest, exec *ExecutionContext) RunResult {
	switch req.Operation {
	case "ocr.parse":
		return a.runParse(ctx, req, exec)
	case "ocr.derive":
		return a.runDerive(ctx, req, exec)
	case "ocr.providers":
		return a.runProviders(ctx, req, exec)
	case "ocr.doctor":
		return a.runDoctor(ctx, req, exec)
	default:
		return exec.Finish(StatusFailed, nil, nil, nil, &ErrorInfo{
			Code:    ErrUnsupported,
			Message: fmt.Sprintf("unsupported operation %q for ocr", req.Operation),
			Stage:   "ocr",
		}, nil)
	}
}

func (a *OCRAdapter) runParse(ctx context.Context, req ToolRequest, exec *ExecutionContext) RunResult {
	if errInfo := rejectUnknownOptions(req.Options, ocrParseOpts, "ocr.parse", "ocr"); errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	source, ok, errInfo := inputPath(req.Input, []string{"path", "source"}, "ocr")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	if !ok {
		return exec.Finish(StatusFailed, nil, nil, nil, invalidInputErr("ocr", "ocr.parse requires input.path or input.source"), nil)
	}
	if !isRegularFile(source) {
		return exec.Finish(StatusFailed, nil, nil, nil, notFoundErr("ocr", fmt.Sprintf("source file not found: %s", source)), nil)
	}
	bundleDir := req.OutputDir
	if strings.TrimSpace(bundleDir) == "" {
		bundleDir = defaultOCRBundleDir(source)
	}

	isPDF := strings.EqualFold(filepath.Ext(source), ".pdf")
	provider, hasProvider, errInfo := optString(req.Options, "provider", "ocr")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	if !hasProvider || provider == "" {
		if isPDF {
			provider = "paddleocr"
		} else {
			provider = "preparsed"
		}
	}
	docID, hasDocID, errInfo := optString(req.Options, "doc_id", "ocr")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	pdfPath, hasPDFPath, errInfo := optString(req.Options, "pdf_path", "ocr")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	if hasPDFPath {
		if !isRegularFile(pdfPath) {
			return exec.Finish(StatusFailed, nil, nil, nil, notFoundErr("ocr", fmt.Sprintf("pdf_path not found: %s", pdfPath)), nil)
		}
	} else if isPDF {
		pdfPath = source
		hasPDFPath = true
	}

	providerCfg, hasProviderCfg, errInfo := optObject(req.Options, "provider_config", "ocr")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}

	engineArgs, errInfo := buildOCREngineArgs(req.Options, "ocr")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}

	if st, cerr := checkContextCancelled(ctx, "ocr.parse", "ocr"); cerr != nil {
		return exec.Finish(st, nil, nil, nil, cerr, nil)
	}

	exec.Emit("ocr", EventStarted, map[string]any{
		"operation":  "ocr.parse",
		"provider":   provider,
		"source":     source,
		"bundle_dir": bundleDir,
	})

	supportsCancel, supportsCfgFile := a.probeParseFlags(ctx)
	args := []string{"parse", source, "--bundle", bundleDir, "--provider", provider, "--json", "--progress"}
	if supportsCancel {
		args = append(args, "--cancel-stdin")
	}
	if hasDocID && docID != "" {
		args = append(args, "--doc-id", docID)
	}
	if hasPDFPath && pdfPath != "" {
		args = append(args, "--pdf", pdfPath)
	}
	if hasProviderCfg && len(providerCfg) > 0 {
		if supportsCfgFile {
			cfgPath, cleanup, err := writeSecretConfigFile("ocr-provider-config", exec.JobID, providerCfg, bundleDir)
			if err != nil {
				return exec.Finish(StatusFailed, nil, nil, nil, internalErr("ocr", err.Error()), nil)
			}
			defer cleanup()
			args = append(args, "--provider-config-file", cfgPath)
		} else {
			raw, err := json.Marshal(providerCfg)
			if err != nil {
				return exec.Finish(StatusFailed, nil, nil, nil, internalErr("ocr", err.Error()), nil)
			}
			args = append(args, "--provider-config", string(raw))
		}
	}
	args = append(args, engineArgs...)

	var summaryLines []string
	out, startErr := runProcess(ctx, a.bin, args, processRunOpts{
		Env:         exec.MergedEnv(nil),
		Cwd:         exec.Opts.Cwd,
		CancelStdin: supportsCancel,
		OnStdout: func(line string) {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" {
				return
			}
			var obj map[string]any
			if json.Unmarshal([]byte(trimmed), &obj) == nil {
				if evName, ok := obj["event"].(string); ok && evName != "" {
					obj["legacy_event"] = evName
					exec.Emit("ocr", EventProgress, obj)
					return
				}
			}
			summaryLines = append(summaryLines, line)
		},
	})
	if startErr != nil {
		st, ei := classifyStartError(startErr, "ocr")
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}
	if st, ei := checkOCRProcessStatus("ocr.parse", out, summaryLines, "ocr"); ei != nil {
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}
	summary, ei := parseOCRSummary("ocr.parse", summaryLines, out.Stderr, "ocr")
	if ei != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, ei, nil)
	}
	return finishOCRSummary(exec, summary, bundleDir, "ocr")
}

func (a *OCRAdapter) runDerive(ctx context.Context, req ToolRequest, exec *ExecutionContext) RunResult {
	if errInfo := rejectUnknownOptions(req.Options, ocrDeriveOpts, "ocr.derive", "derive"); errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	bundleDir, ok, errInfo := inputPath(req.Input, []string{"bundle", "path"}, "derive")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	if !ok {
		return exec.Finish(StatusFailed, nil, nil, nil, invalidInputErr("derive", "ocr.derive requires input.bundle or input.path"), nil)
	}
	if !isDirectory(bundleDir) {
		return exec.Finish(StatusFailed, nil, nil, nil, notFoundErr("derive", fmt.Sprintf("OCR bundle directory not found: %s", bundleDir)), nil)
	}
	pdfPath, hasPDF, errInfo := optString(req.Options, "pdf_path", "derive")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	if hasPDF && !isRegularFile(pdfPath) {
		return exec.Finish(StatusFailed, nil, nil, nil, notFoundErr("derive", fmt.Sprintf("pdf_path not found: %s", pdfPath)), nil)
	}
	engineArgs, errInfo := buildOCREngineArgs(req.Options, "derive")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}

	if st, cerr := checkContextCancelled(ctx, "ocr.derive", "derive"); cerr != nil {
		return exec.Finish(st, nil, nil, nil, cerr, nil)
	}
	exec.Emit("derive", EventStarted, map[string]any{
		"operation":  "ocr.derive",
		"bundle_dir": bundleDir,
	})

	args := []string{"rebuild", bundleDir, "--json"}
	if hasPDF && pdfPath != "" {
		args = append(args, "--pdf", pdfPath)
	}
	args = append(args, engineArgs...)

	var summaryLines []string
	out, startErr := runProcess(ctx, a.bin, args, processRunOpts{
		Env: exec.MergedEnv(nil),
		Cwd: exec.Opts.Cwd,
		OnStdout: func(line string) {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" {
				return
			}
			var obj map[string]any
			if json.Unmarshal([]byte(trimmed), &obj) == nil {
				if evName, ok := obj["event"].(string); ok && evName != "" {
					obj["legacy_event"] = evName
					exec.Emit("derive", EventProgress, obj)
					return
				}
			}
			summaryLines = append(summaryLines, line)
		},
	})
	if startErr != nil {
		st, ei := classifyStartError(startErr, "derive")
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}
	if st, ei := checkOCRProcessStatus("ocr.derive", out, summaryLines, "derive"); ei != nil {
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}
	summary, ei := parseOCRSummary("ocr.derive", summaryLines, out.Stderr, "derive")
	if ei != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, ei, nil)
	}
	return finishOCRSummary(exec, summary, bundleDir, "derive")
}

func (a *OCRAdapter) runProviders(ctx context.Context, req ToolRequest, exec *ExecutionContext) RunResult {
	if errInfo := rejectUnknownOptions(req.Options, nil, "ocr.providers", "providers"); errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	if st, cerr := checkContextCancelled(ctx, "ocr.providers", "providers"); cerr != nil {
		return exec.Finish(st, nil, nil, nil, cerr, nil)
	}
	exec.Emit("providers", EventStarted, map[string]any{"operation": "ocr.providers"})

	out, stdout, startErr := runCapture(ctx, a.bin, []string{"providers", "--json"}, processRunOpts{
		Env: exec.MergedEnv(nil),
		Cwd: exec.Opts.Cwd,
	})
	if startErr != nil {
		st, ei := classifyStartError(startErr, "providers")
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}
	if out.Cancelled || out.TimedOut || !out.HasExitCode || out.ExitCode != 0 {
		st, ei := classifyProcessFailure("ocr.providers", out, "providers")
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}
	var report map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &report); err != nil || report == nil {
		return exec.Finish(StatusFailed, nil, nil, nil, internalErr("providers", fmt.Sprintf("ocr.providers returned invalid JSON: %v", err)), nil)
	}
	done := map[string]any{}
	if rawProv, exists := report["providers"]; exists {
		if _, ok := rawProv.([]any); !ok {
			return exec.Finish(StatusFailed, nil, nil, nil, internalErr("providers", "ocr.providers field `providers` must be a JSON array"), nil)
		}
		done["providers"] = rawProv
	}
	exec.Emit("providers", EventDone, done)
	return exec.Finish(StatusSucceeded, nil, nil, nil, nil, report)
}

func (a *OCRAdapter) runDoctor(ctx context.Context, req ToolRequest, exec *ExecutionContext) RunResult {
	if errInfo := rejectUnknownOptions(req.Options, nil, "ocr.doctor", "doctor"); errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	if st, cerr := checkContextCancelled(ctx, "ocr.doctor", "doctor"); cerr != nil {
		return exec.Finish(st, nil, nil, nil, cerr, nil)
	}
	exec.Emit("doctor", EventStarted, map[string]any{"operation": "ocr.doctor"})

	out, stdout, startErr := runCapture(ctx, a.bin, []string{"doctor", "--json"}, processRunOpts{
		Env: exec.MergedEnv(nil),
		Cwd: exec.Opts.Cwd,
	})
	if startErr != nil {
		st, ei := classifyStartError(startErr, "doctor")
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}
	if out.Cancelled || out.TimedOut || (out.HasExitCode && out.ExitCode == exitCodeCancelled) {
		st, ei := classifyProcessFailure("ocr.doctor", out, "doctor")
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}
	var report map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &report); err != nil || report == nil {
		if !out.HasExitCode || out.ExitCode != 0 {
			st, ei := classifyProcessFailure("ocr.doctor", out, "doctor")
			return exec.Finish(st, nil, nil, nil, ei, nil)
		}
		return exec.Finish(StatusFailed, nil, nil, nil, internalErr("doctor", "ocr.doctor returned invalid JSON"), nil)
	}
	ok := out.HasExitCode && out.ExitCode == 0
	if stStr, exists := report["status"].(string); exists {
		ok = stStr == "ok"
	}
	done := map[string]any{"ok": ok}
	if ver, exists := report["version"]; exists {
		done["version"] = ver
	}
	if ok {
		exec.Emit("doctor", EventDone, done)
		return exec.Finish(StatusSucceeded, nil, nil, nil, nil, report)
	}
	exec.Emit("doctor", EventFailed, done)
	errInfo := &ErrorInfo{
		Code:    ErrConfigError,
		Message: "paperforge-ocr doctor reported a degraded runtime",
		Stage:   "doctor",
		Details: cloneShallowMap(report),
	}
	return exec.Finish(StatusFailed, nil, nil, nil, errInfo, report)
}

func defaultOCRBundleDir(source string) string {
	parent := filepath.Dir(source)
	base := filepath.Base(source)
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	if stem == "" {
		stem = "document"
	}
	return filepath.Join(parent, stem+".ocr_bundle")
}

func buildOCREngineArgs(options map[string]any, stage string) ([]string, *ErrorInfo) {
	var args []string
	if mode, ok, errInfo := optString(options, "arbiter_mode", stage); errInfo != nil {
		return nil, errInfo
	} else if ok {
		if mode != "hybrid" && mode != "geom_only" && mode != "off" {
			return nil, invalidInputErr(stage, "option `arbiter_mode` must be one of: hybrid, geom_only, off")
		}
		args = append(args, "--arbiter", mode)
	}
	if uncaged, ok, errInfo := optBool(options, "uncaged_seam1", stage); errInfo != nil {
		return nil, errInfo
	} else if ok && !uncaged {
		args = append(args, "--caged-seam1")
	}
	if backend, ok, errInfo := optString(options, "pdf_backend", stage); errInfo != nil {
		return nil, errInfo
	} else if ok {
		if backend != "pdfium" && backend != "pymupdf" {
			return nil, invalidInputErr(stage, "option `pdf_backend` must be one of: pdfium, pymupdf")
		}
		args = append(args, "--pdf-backend", backend)
	}
	if mat, ok, errInfo := optBool(options, "materialize_assets", stage); errInfo != nil {
		return nil, errInfo
	} else if ok && !mat {
		args = append(args, "--no-materialize")
	}
	if md, ok, errInfo := optBool(options, "export_markdown", stage); errInfo != nil {
		return nil, errInfo
	} else if ok && !md {
		args = append(args, "--no-markdown")
	}
	return args, nil
}

func checkOCRProcessStatus(operation string, out processOutput, summaryLines []string, stage string) (string, *ErrorInfo) {
	if out.Cancelled || (out.HasExitCode && out.ExitCode == exitCodeCancelled) {
		return StatusCancelled, &ErrorInfo{
			Code:    ErrCancelled,
			Message: fmt.Sprintf("%s cancelled", operation),
			Stage:   stage,
		}
	}
	if out.TimedOut {
		return StatusFailed, &ErrorInfo{
			Code:      ErrTimeout,
			Message:   fmt.Sprintf("%s timed out", operation),
			Stage:     stage,
			Retryable: true,
		}
	}
	if out.HasExitCode && out.ExitCode == 0 {
		return "", nil
	}
	// paperforge-ocr exits 2 when derivation completed but consistency verification failed.
	if out.HasExitCode && out.ExitCode == 2 {
		trimmed := strings.TrimSpace(strings.Join(summaryLines, "\n"))
		var obj map[string]any
		if trimmed != "" && json.Unmarshal([]byte(trimmed), &obj) == nil && obj != nil {
			return "", nil
		}
	}
	return classifyProcessFailure(operation, out, stage)
}

func parseOCRSummary(operation string, summaryLines []string, stderr, stage string) (map[string]any, *ErrorInfo) {
	trimmed := strings.TrimSpace(strings.Join(summaryLines, "\n"))
	if trimmed == "" {
		msg := fmt.Sprintf("%s produced no JSON summary", operation)
		if s := strings.TrimSpace(stderr); s != "" {
			msg += fmt.Sprintf(" (stderr: %s)", RedactSecretText(s))
		}
		return nil, internalErr(stage, msg)
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil || obj == nil {
		return nil, internalErr(stage, fmt.Sprintf("%s JSON summary parse failed: %v", operation, err))
	}
	return obj, nil
}

func finishOCRSummary(exec *ExecutionContext, summary map[string]any, bundleDir, doneStage string) RunResult {
	metadata := cloneShallowMap(summary)
	metadata["bundle_dir"] = bundleDir

	consistencyPassed := true
	if v, ok := mapBool(summary, "consistency_passed"); ok {
		consistencyPassed = v
	}

	warnings := stringSliceFromAny(summary["degradations"])
	if !consistencyPassed {
		warnings = append(warnings, stringSliceFromAny(summary["consistency_errors"])...)
	}

	artifacts := []Artifact{}
	if isDirectory(bundleDir) {
		bundleMeta := map[string]any{}
		for _, k := range []string{
			"doc_id", "result_hash", "raw_hash", "page_count",
			"block_count", "figure_count", "table_count", "consistency_passed",
		} {
			if val, exists := summary[k]; exists {
				bundleMeta[k] = val
			}
		}
		if art, err := exec.ArtifactForDir(RoleDocumentBundle, bundleDir, bundleMeta); err == nil {
			artifacts = append(artifacts, art)
		}
		fileArtifacts := []struct {
			role      string
			relPath   string
			mediaType string
		}{
			{RoleOCRIR, filepath.Join("derived", "resolved_document.json"), "application/json"},
			{RoleOCRRaw, filepath.Join("raw", "raw_document.json"), "application/json"},
			{RoleMarkdown, filepath.Join("exports", "fulltext.md"), "text/markdown"},
			{RoleOCRManifest, "bundle.manifest.json", "application/json"},
		}
		for _, fa := range fileArtifacts {
			if art, exists, err := exec.ArtifactForExistingFile(fa.role, filepath.Join(bundleDir, fa.relPath), fa.mediaType, nil); err == nil && exists {
				artifacts = append(artifacts, art)
			}
		}
	}

	status := StatusSucceeded
	var errInfo *ErrorInfo
	if !consistencyPassed {
		status = StatusFailed
		details := map[string]any{}
		if ce, exists := summary["consistency_errors"]; exists {
			details["consistency_errors"] = ce
		}
		errInfo = &ErrorInfo{
			Code:    ErrVerificationFailed,
			Message: "OCR consistency check failed; inspect consistency_errors in metadata",
			Stage:   "ocr",
		}
		if len(details) > 0 {
			errInfo.Details = details
		}
	}

	donePayload := map[string]any{}
	for _, k := range []string{
		"doc_id", "bundle_dir", "result_hash", "overall_health",
		"page_count", "block_count", "figure_count", "table_count", "consistency_passed",
	} {
		if val, exists := summary[k]; exists {
			donePayload[k] = val
		}
	}
	if consistencyPassed {
		exec.Emit(doneStage, EventDone, donePayload)
	} else {
		exec.Emit(doneStage, EventFailed, donePayload)
	}
	return exec.Finish(status, artifacts, nil, warnings, errInfo, metadata)
}

// ---------------------------------------------------------------------------
// 2. TransAdapter (paperforge-trans, Protocol 0.1.0 §3.3)
// ---------------------------------------------------------------------------

var (
	transOperations = []string{"trans.translate", "trans.render", "trans.doctor"}
	transOpts       = []string{
		"provider",
		"base_url",
		"model",
		"api_key",
		"config_path",
		"ocr_provider",
		"ocr_provider_config",
		"source_lang",
		"target_lang",
		"bundle_dir",
		"glossary",
		"font_path",
		"font",
		"font_preset",
		"cache_in",
		"cache_out",
		"layout_only",
		"preview",
		"preview_pages",
	}
	transRenderOpts = []string{
		"bundle_dir",
		"bundle",
		"cache",
		"cache_path",
		"source_lang",
		"target_lang",
		"font_path",
		"font",
		"font_preset",
		"glossary",
		"provider",
		"model",
		"output",
		"output_pdf",
	}
	transDoctorOpts = []string{"config_path", "base_url", "model", "output"}
)

// TransAdapter wraps the paperforge-trans CLI under Protocol 0.1.0.
type TransAdapter struct {
	bin string

	ocrCfgOnce        sync.Once
	supportsOCRCfgArg bool
}

// NewTransAdapter creates a PaperForge-trans CLI adapter for binary bin.
func NewTransAdapter(bin string) *TransAdapter {
	return &TransAdapter{bin: bin}
}

func (a *TransAdapter) Name() string { return "trans" }

func (a *TransAdapter) Operations() []string {
	out := make([]string, len(transOperations))
	copy(out, transOperations)
	return out
}

func (a *TransAdapter) Capability(ctx context.Context) ToolCapability {
	return probeCLICapability(ctx, "trans", a.bin, transOperations)
}

func (a *TransAdapter) supportsOCRConfigFile(_ context.Context) bool {
	a.ocrCfgOnce.Do(func() {
		a.supportsOCRCfgArg = probeHelpFlag(context.Background(), a.bin, "translate", "--ocr-config-file")
	})
	return a.supportsOCRCfgArg
}

func (a *TransAdapter) Run(ctx context.Context, req ToolRequest, exec *ExecutionContext) RunResult {
	switch req.Operation {
	case "trans.translate":
		return a.runTranslate(ctx, req, exec)
	case "trans.render":
		return a.runRender(ctx, req, exec)
	case "trans.doctor":
		return a.runDoctor(ctx, req, exec)
	default:
		return exec.Finish(StatusFailed, nil, nil, nil, &ErrorInfo{
			Code:    ErrUnsupported,
			Message: fmt.Sprintf("unsupported operation %q for trans", req.Operation),
			Stage:   "trans",
		}, nil)
	}
}

func resolveGlossaryArg(options map[string]any, jobID, fallbackDir, stage string) (string, func(), *ErrorInfo) {
	if options == nil {
		return "", func() {}, nil
	}
	raw, exists := options["glossary"]
	if !exists || raw == nil {
		return "", func() {}, nil
	}
	switch v := raw.(type) {
	case string:
		if !isRegularFile(v) {
			return "", func() {}, notFoundErr(stage, fmt.Sprintf("glossary file not found: %s", v))
		}
		return v, func() {}, nil
	case map[string]any:
		p, cleanup, err := writeSecretConfigFile("glossary", jobID, v, fallbackDir)
		if err != nil {
			return "", func() {}, internalErr(stage, err.Error())
		}
		return p, cleanup, nil
	default:
		return "", func() {}, invalidInputErr(stage, "option `glossary` must be a path string or a JSON object")
	}
}

func (a *TransAdapter) runTranslate(ctx context.Context, req ToolRequest, exec *ExecutionContext) RunResult {
	if errInfo := rejectUnknownOptions(req.Options, transOpts, "trans.translate", "trans"); errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	pdf, ok, errInfo := inputPath(req.Input, []string{"path", "pdf"}, "trans")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	if !ok {
		return exec.Finish(StatusFailed, nil, nil, nil, invalidInputErr("trans", "trans.translate requires input.path"), nil)
	}
	if !isRegularFile(pdf) {
		return exec.Finish(StatusFailed, nil, nil, nil, notFoundErr("trans", fmt.Sprintf("PDF file not found: %s", pdf)), nil)
	}
	if strings.TrimSpace(req.OutputDir) == "" {
		return exec.Finish(StatusFailed, nil, nil, nil, invalidInputErr("trans", "trans.translate requires output_dir"), nil)
	}
	outputDir := req.OutputDir
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, internalErr("trans", err.Error()), nil)
	}

	sourceLang, _, errInfo := optString(req.Options, "source_lang", "trans")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	targetLang, _, errInfo := optString(req.Options, "target_lang", "trans")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	provider, _, errInfo := optString(req.Options, "provider", "trans")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	baseURL, _, errInfo := optString(req.Options, "base_url", "trans")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	model, _, errInfo := optString(req.Options, "model", "trans")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	configPath, _, errInfo := optString(req.Options, "config_path", "trans")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	apiKey, _, errInfo := optString(req.Options, "api_key", "trans")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	ocrProvider, _, errInfo := optString(req.Options, "ocr_provider", "trans")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	ocrConfig, hasOCRCfg, errInfo := optObject(req.Options, "ocr_provider_config", "trans")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	bundleDir, _, errInfo := optString(req.Options, "bundle_dir", "trans")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	cacheIn, hasCacheIn, errInfo := optString(req.Options, "cache_in", "trans")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	if hasCacheIn && !isRegularFile(cacheIn) {
		return exec.Finish(StatusFailed, nil, nil, nil, notFoundErr("trans", fmt.Sprintf("translation cache file not found: %s", cacheIn)), nil)
	}
	cacheOut, _, errInfo := optString(req.Options, "cache_out", "trans")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	layoutOnly, _, errInfo := optBool(req.Options, "layout_only", "trans")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	preview, hasPreview, errInfo := optBool(req.Options, "preview", "trans")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	previewPages, hasPreviewPages, errInfo := optPageList(req.Options, "preview_pages", "trans")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	fontPath, _, errInfo := optAliasString(req.Options, "font_path", "font", "trans")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	fontPreset, _, errInfo := optString(req.Options, "font_preset", "trans")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}

	glossaryPath, cleanupGlossary, errInfo := resolveGlossaryArg(req.Options, exec.JobID, outputDir, "trans")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	defer cleanupGlossary()

	if st, cerr := checkContextCancelled(ctx, "trans.translate", "translate"); cerr != nil {
		return exec.Finish(st, nil, nil, nil, cerr, nil)
	}

	// Secret contract: api_key is injected STRICTLY via PAPERFORGE_TRANS_API_KEY env, never argv or events.
	extraEnv := map[string]string{}
	if apiKey != "" {
		extraEnv["PAPERFORGE_TRANS_API_KEY"] = apiKey
	}

	started := map[string]any{
		"operation":  "trans.translate",
		"pdf":        pdf,
		"output_dir": outputDir,
	}
	if sourceLang != "" {
		started["source_lang"] = sourceLang
	}
	if targetLang != "" {
		started["target_lang"] = targetLang
	}
	exec.Emit("translate", EventStarted, started)

	args := []string{"translate", pdf, "--output", outputDir, "--events", "--cancel-stdin"}
	if provider != "" {
		args = append(args, "--provider", provider)
	}
	if baseURL != "" {
		args = append(args, "--base-url", baseURL)
	}
	if model != "" {
		args = append(args, "--model", model)
	}
	if configPath != "" {
		args = append(args, "--config", configPath)
	}
	if ocrProvider != "" {
		args = append(args, "--ocr-provider", ocrProvider)
	}
	if hasOCRCfg && len(ocrConfig) > 0 {
		if a.supportsOCRConfigFile(ctx) {
			cfgPath, cleanupOCRCfg, err := writeSecretConfigFile("trans-ocr-config", exec.JobID, ocrConfig, outputDir)
			if err != nil {
				return exec.Finish(StatusFailed, nil, nil, nil, internalErr("trans", err.Error()), nil)
			}
			defer cleanupOCRCfg()
			args = append(args, "--ocr-config-file", cfgPath)
		} else {
			raw, err := json.Marshal(ocrConfig)
			if err != nil {
				return exec.Finish(StatusFailed, nil, nil, nil, internalErr("trans", err.Error()), nil)
			}
			args = append(args, "--ocr-config", string(raw))
		}
	}
	if sourceLang != "" {
		args = append(args, "--from", sourceLang)
	}
	if targetLang != "" {
		args = append(args, "--to", targetLang)
	}
	if bundleDir != "" {
		args = append(args, "--bundle", bundleDir)
	}
	if glossaryPath != "" {
		args = append(args, "--glossary", glossaryPath)
	}
	if fontPath != "" {
		args = append(args, "--font", fontPath)
	}
	if fontPreset != "" {
		args = append(args, "--font-preset", fontPreset)
	}
	if cacheIn != "" {
		args = append(args, "--cache-in", cacheIn)
	}
	if cacheOut != "" {
		args = append(args, "--cache-out", cacheOut)
	}
	if layoutOnly {
		args = append(args, "--layout-only")
	}
	if hasPreview && !preview {
		args = append(args, "--no-preview")
	}
	if hasPreviewPages && len(previewPages) > 0 {
		parts := make([]string, len(previewPages))
		for i, p := range previewPages {
			parts[i] = strconv.FormatUint(p, 10)
		}
		args = append(args, "--preview-pages", strings.Join(parts, ","))
	}

	var unparsedLines []string
	out, startErr := runProcess(ctx, a.bin, args, processRunOpts{
		Env:         exec.MergedEnv(extraEnv),
		Cwd:         exec.Opts.Cwd,
		CancelStdin: true,
		OnStdout: func(line string) {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" {
				return
			}
			var obj map[string]any
			if json.Unmarshal([]byte(trimmed), &obj) == nil && obj != nil {
				if evName, ok := obj["event"].(string); ok && evName != "" {
					stage, state := mapTransEvent(evName)
					exec.Emit(stage, state, obj)
					return
				}
			}
			unparsedLines = append(unparsedLines, trimmed)
		},
	})
	if startErr != nil {
		st, ei := classifyStartError(startErr, "trans")
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}
	if out.Cancelled || out.TimedOut || !out.HasExitCode || out.ExitCode != 0 {
		st, ei := classifyProcessFailure("trans.translate", out, "trans")
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}

	translationPath := filepath.Join(outputDir, "translation.json")
	rawTrans, err := os.ReadFile(translationPath)
	if err != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, internalErr("trans", fmt.Sprintf("trans.translate succeeded but could not read %s: %v", translationPath, err)), nil)
	}
	var translationObj map[string]any
	if err := json.Unmarshal(rawTrans, &translationObj); err != nil || translationObj == nil {
		return exec.Finish(StatusFailed, nil, nil, nil, internalErr("trans", fmt.Sprintf("translation.json must be a JSON object: %v", err)), nil)
	}

	metadata := map[string]any{}
	for _, k := range []string{
		"schema_version", "doc_id", "source_pdf", "source_lang", "target_lang",
		"provider", "layout_scale", "extension_pages", "overflow",
	} {
		if val, exists := translationObj[k]; exists {
			metadata[k] = val
		}
	}
	metadata["output_dir"] = outputDir
	effectiveBundle := mapString(translationObj, "bundle_dir")
	if effectiveBundle == "" {
		effectiveBundle = bundleDir
	}
	if effectiveBundle == "" {
		effectiveBundle = filepath.Join(outputDir, "ocr_bundle")
	}
	metadata["bundle_dir"] = effectiveBundle

	warnings := stringSliceFromAny(translationObj["warnings"])
	for _, line := range unparsedLines {
		warnings = append(warnings, "unparsed stdout: "+RedactSecretText(line))
	}
	if overflow, _ := mapBool(translationObj, "overflow"); overflow {
		warnings = append(warnings, "Typesetting overflow detected; inspect translation.json")
	}

	artifacts := []Artifact{}
	translatedPDF := filepath.Join(outputDir, "translated.pdf")
	if art, exists, err := exec.ArtifactForExistingFile(RoleTranslatedPDF, translatedPDF, "application/pdf", nil); err == nil && exists {
		artifacts = append(artifacts, art)
	}
	if art, exists, err := exec.ArtifactForExistingFile(RoleLayoutJSON, filepath.Join(outputDir, "layout.json"), "application/json", nil); err == nil && exists {
		artifacts = append(artifacts, art)
	}
	if art, exists, err := exec.ArtifactForExistingFile(RoleTranslationJSON, translationPath, "application/json", nil); err == nil && exists {
		artifacts = append(artifacts, art)
	}
	if cacheOut != "" {
		if art, exists, err := exec.ArtifactForExistingFile(RoleTranslationCache, cacheOut, "application/json", nil); err == nil && exists {
			metadata["cache_out"] = art.Path
			artifacts = append(artifacts, art)
		}
	}
	previewsDir := filepath.Join(outputDir, "previews")
	if entries, err := os.ReadDir(previewsDir); err == nil {
		var previewPaths []string
		for _, entry := range entries {
			if !entry.IsDir() && strings.EqualFold(filepath.Ext(entry.Name()), ".png") {
				previewPaths = append(previewPaths, filepath.Join(previewsDir, entry.Name()))
			}
		}
		sort.Strings(previewPaths)
		for _, p := range previewPaths {
			if art, exists, err := exec.ArtifactForExistingFile(RolePreviewPNG, p, "image/png", nil); err == nil && exists {
				artifacts = append(artifacts, art)
			}
		}
	}
	if isRegularFile(filepath.Join(effectiveBundle, "bundle.manifest.json")) {
		if art, err := exec.ArtifactForDir(RoleDocumentBundle, effectiveBundle, nil); err == nil {
			artifacts = append(artifacts, art)
		}
	}

	status := StatusSucceeded
	if !layoutOnly && !isRegularFile(translatedPDF) {
		status = StatusPartial
		warnings = append(warnings, "translated.pdf was not produced")
	}

	metrics := map[string]any{}
	if perf := mapObject(translationObj, "performance"); perf != nil {
		if total, exists := perf["total_ms"]; exists {
			metrics["tool_total_ms"] = total
		}
		if stages, exists := perf["stages"]; exists {
			metrics["stages"] = stages
		}
	}

	done := map[string]any{"translated_pdf": translatedPDF}
	for _, k := range []string{"doc_id", "source_lang", "target_lang", "provider", "extension_pages"} {
		if val, exists := translationObj[k]; exists {
			done[k] = val
		}
	}
	exec.Emit("translate", EventDone, done)
	return exec.Finish(status, artifacts, metrics, warnings, nil, metadata)
}

func (a *TransAdapter) runRender(ctx context.Context, req ToolRequest, exec *ExecutionContext) RunResult {
	if errInfo := rejectUnknownOptions(req.Options, transRenderOpts, "trans.render", "render"); errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	pdf, ok, errInfo := inputPath(req.Input, []string{"path", "pdf"}, "render")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	if !ok {
		return exec.Finish(StatusFailed, nil, nil, nil, invalidInputErr("render", "trans.render requires input.path"), nil)
	}
	if !isRegularFile(pdf) {
		return exec.Finish(StatusFailed, nil, nil, nil, notFoundErr("render", fmt.Sprintf("PDF file not found: %s", pdf)), nil)
	}

	bundleDir, hasBundle, errInfo := optAliasString(req.Options, "bundle_dir", "bundle", "render")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	if !hasBundle || strings.TrimSpace(bundleDir) == "" {
		bundleDir, hasBundle, errInfo = inputPath(req.Input, []string{"bundle_dir", "bundle"}, "render")
		if errInfo != nil {
			return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
		}
		if !hasBundle {
			return exec.Finish(StatusFailed, nil, nil, nil, invalidInputErr("render", "trans.render requires `bundle_dir`"), nil)
		}
	}
	if !isDirectory(bundleDir) {
		return exec.Finish(StatusFailed, nil, nil, nil, notFoundErr("render", fmt.Sprintf("OCR bundle directory not found: %s", bundleDir)), nil)
	}

	cachePath, hasCache, errInfo := optAliasString(req.Options, "cache", "cache_path", "render")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	if !hasCache || strings.TrimSpace(cachePath) == "" {
		cachePath, hasCache, errInfo = inputPath(req.Input, []string{"cache", "cache_path"}, "render")
		if errInfo != nil {
			return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
		}
		if !hasCache {
			return exec.Finish(StatusFailed, nil, nil, nil, invalidInputErr("render", "trans.render requires `cache`"), nil)
		}
	}
	if !isRegularFile(cachePath) {
		return exec.Finish(StatusFailed, nil, nil, nil, notFoundErr("render", fmt.Sprintf("translation cache file not found: %s", cachePath)), nil)
	}

	outputPDF, hasOutPDF, errInfo := optAliasString(req.Options, "output_pdf", "output", "render")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	if !hasOutPDF || strings.TrimSpace(outputPDF) == "" {
		if strings.TrimSpace(req.OutputDir) == "" {
			return exec.Finish(StatusFailed, nil, nil, nil, invalidInputErr("render", "trans.render requires output_dir or option `output_pdf`"), nil)
		}
		outputPDF = filepath.Join(req.OutputDir, "rendered.pdf")
	}

	sourceLang, _, errInfo := optString(req.Options, "source_lang", "render")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	targetLang, _, errInfo := optString(req.Options, "target_lang", "render")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	fontPath, _, errInfo := optAliasString(req.Options, "font_path", "font", "render")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	fontPreset, _, errInfo := optString(req.Options, "font_preset", "render")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	provider, _, errInfo := optString(req.Options, "provider", "render")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	model, _, errInfo := optString(req.Options, "model", "render")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	glossaryPath, cleanupGlossary, errInfo := resolveGlossaryArg(req.Options, exec.JobID, filepath.Dir(outputPDF), "render")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	defer cleanupGlossary()

	if st, cerr := checkContextCancelled(ctx, "trans.render", "render"); cerr != nil {
		return exec.Finish(st, nil, nil, nil, cerr, nil)
	}

	exec.Emit("render", EventStarted, map[string]any{
		"operation":  "trans.render",
		"pdf":        pdf,
		"bundle_dir": bundleDir,
		"cache":      cachePath,
		"output_pdf": outputPDF,
	})

	args := []string{"render", pdf, "-b", bundleDir, "--cache", cachePath, "-o", outputPDF, "--json"}
	if sourceLang != "" {
		args = append(args, "--from", sourceLang)
	}
	if targetLang != "" {
		args = append(args, "--to", targetLang)
	}
	if fontPath != "" {
		args = append(args, "--font", fontPath)
	}
	if fontPreset != "" {
		args = append(args, "--font-preset", fontPreset)
	}
	if glossaryPath != "" {
		args = append(args, "--glossary", glossaryPath)
	}
	if provider != "" {
		args = append(args, "--provider", provider)
	}
	if model != "" {
		args = append(args, "--model", model)
	}

	out, stdout, startErr := runCapture(ctx, a.bin, args, processRunOpts{
		Env: exec.MergedEnv(nil),
		Cwd: exec.Opts.Cwd,
	})
	if startErr != nil {
		st, ei := classifyStartError(startErr, "render")
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}
	if out.Cancelled || out.TimedOut || !out.HasExitCode || out.ExitCode != 0 {
		st, ei := classifyProcessFailure("trans.render", out, "render")
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}

	var metadata map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &metadata); err != nil || metadata == nil {
		return exec.Finish(StatusFailed, nil, nil, nil, internalErr("render", fmt.Sprintf("trans.render returned invalid JSON: %v", err)), nil)
	}
	renderOK := true
	if v, exists := mapBool(metadata, "ok"); exists {
		renderOK = v
	}
	resolvedOut := mapString(metadata, "output_pdf")
	if resolvedOut == "" {
		resolvedOut = outputPDF
	}
	if absOut, err := filepath.Abs(resolvedOut); err == nil {
		resolvedOut = absOut
	}
	metadata["output_pdf"] = resolvedOut
	metadata["bundle_dir"] = bundleDir
	metadata["cache"] = cachePath

	warnings := stringSliceFromAny(metadata["warnings"])
	if missing, exists := mapUint64(metadata, "cache_missing"); exists && missing > 0 {
		warnings = append(warnings, fmt.Sprintf("render cache missed %d unit(s); fell back to source text", missing))
	}

	metrics := map[string]any{}
	if dur, exists := metadata["duration_ms"]; exists {
		metrics["tool_total_ms"] = dur
	}
	for _, k := range []string{"bytes", "pages", "cache_hit", "cache_missing"} {
		if val, exists := metadata[k]; exists {
			metrics[k] = val
		}
	}

	done := map[string]any{
		"ok":         renderOK,
		"output_pdf": resolvedOut,
	}
	for _, k := range []string{"bytes", "pages", "cache_hit", "cache_missing"} {
		if val, exists := metadata[k]; exists {
			done[k] = val
		}
	}

	if !renderOK {
		exec.Emit("render", EventFailed, done)
		errInfo := &ErrorInfo{
			Code:    ErrProviderError,
			Message: "paperforge-trans render failed",
			Stage:   "render",
			Details: cloneShallowMap(metadata),
		}
		return exec.Finish(StatusFailed, nil, metrics, warnings, errInfo, metadata)
	}

	artifacts := []Artifact{}
	if art, exists, err := exec.ArtifactForExistingFile(RoleTranslatedPDF, resolvedOut, "application/pdf", nil); err == nil && exists {
		artifacts = append(artifacts, art)
	}
	status := StatusSucceeded
	if len(artifacts) == 0 {
		warnings = append(warnings, "rendered PDF was not produced")
		status = StatusPartial
	}
	exec.Emit("render", EventDone, done)
	return exec.Finish(status, artifacts, metrics, warnings, nil, metadata)
}

func (a *TransAdapter) runDoctor(ctx context.Context, req ToolRequest, exec *ExecutionContext) RunResult {
	if errInfo := rejectUnknownOptions(req.Options, transDoctorOpts, "trans.doctor", "doctor"); errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	if st, cerr := checkContextCancelled(ctx, "trans.doctor", "doctor"); cerr != nil {
		return exec.Finish(st, nil, nil, nil, cerr, nil)
	}
	exec.Emit("doctor", EventStarted, map[string]any{"operation": "trans.doctor"})

	args := []string{"doctor", "--json"}
	if cfg, ok, errInfo := optString(req.Options, "config_path", "doctor"); errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	} else if ok && cfg != "" {
		args = append(args, "--config", cfg)
	}
	if baseURL, ok, errInfo := optString(req.Options, "base_url", "doctor"); errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	} else if ok && baseURL != "" {
		args = append(args, "--base-url", baseURL)
	}
	if model, ok, errInfo := optString(req.Options, "model", "doctor"); errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	} else if ok && model != "" {
		args = append(args, "--model", model)
	}
	if outOpt, ok, errInfo := optString(req.Options, "output", "doctor"); errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	} else if ok && outOpt != "" {
		args = append(args, "--output", outOpt)
	} else if req.OutputDir != "" {
		args = append(args, "--output", req.OutputDir)
	}

	out, stdout, startErr := runCapture(ctx, a.bin, args, processRunOpts{
		Env: exec.MergedEnv(nil),
		Cwd: exec.Opts.Cwd,
	})
	if startErr != nil {
		st, ei := classifyStartError(startErr, "doctor")
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}
	if out.Cancelled || out.TimedOut || (out.HasExitCode && out.ExitCode == exitCodeCancelled) {
		st, ei := classifyProcessFailure("trans.doctor", out, "doctor")
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}
	var report map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &report); err != nil || report == nil {
		if !out.HasExitCode || out.ExitCode != 0 {
			st, ei := classifyProcessFailure("trans.doctor", out, "doctor")
			return exec.Finish(st, nil, nil, nil, ei, nil)
		}
		return exec.Finish(StatusFailed, nil, nil, nil, internalErr("doctor", "trans.doctor returned invalid JSON"), nil)
	}
	ok := out.HasExitCode && out.ExitCode == 0
	if v, exists := mapBool(report, "ok"); exists {
		ok = v
	}
	done := map[string]any{"ok": ok}
	if ver, exists := report["version"]; exists {
		done["version"] = ver
	}
	if ok {
		exec.Emit("doctor", EventDone, done)
		return exec.Finish(StatusSucceeded, nil, nil, nil, nil, report)
	}
	exec.Emit("doctor", EventFailed, done)
	errInfo := &ErrorInfo{
		Code:    ErrConfigError,
		Message: "paperforge-trans doctor reported a degraded runtime",
		Stage:   "doctor",
		Details: cloneShallowMap(report),
	}
	return exec.Finish(StatusFailed, nil, nil, nil, errInfo, report)
}

func mapTransEvent(eventName string) (stage, state string) {
	switch eventName {
	case "ocr_start":
		return "ocr", EventStarted
	case "ocr_progress":
		return "ocr", EventProgress
	case "ocr_done":
		return "ocr", EventDone
	case "layout_done":
		return "layout", EventDone
	case "translate_start":
		return "translate", EventStarted
	case "translate_progress":
		return "translate", EventProgress
	case "translate_done", "translated":
		return "translate", EventDone
	case "typeset_done":
		return "typeset", EventDone
	case "composed":
		return "compose", EventDone
	case "previews_done":
		return "preview", EventDone
	case "artifacts_written":
		return "artifacts", EventDone
	case "cancelled":
		return "run", EventCancelled
	default:
		return "tool", EventProgress
	}
}

// ---------------------------------------------------------------------------
// 3. FetchAdapter (paperforge-fetch, Protocol 0.1.0 §3.4)
// ---------------------------------------------------------------------------

var (
	fetchOperations = []string{
		"fetch.search",
		"fetch.fetch",
		"fetch.batch",
		"fetch.render_pdf",
		"fetch.export_paperforge",
		"fetch.export_citations",
		"fetch.doctor",
		"fetch.jobs",
		"fetch.sessions",
		"fetch.unlock",
		"fetch.schools",
	}
	fetchSearchOpts = []string{
		"query", "year_from", "year_to", "oa", "journal", "author",
		"sources", "sort", "limit", "out", "no_config",
	}
	fetchFetchOpts = []string{
		"dry_run", "browser", "interactive", "manual_timeout_secs", "ensure_pdf",
		"filename_template", "report_dir", "zotero_attach", "collection",
		"institution", "use_daemon", "daemon_addr", "no_config",
	}
	fetchBatchOpts = []string{
		"resume", "job_id", "name", "report_dir", "browser", "interactive",
		"institution", "ensure_pdf", "use_daemon", "daemon_addr", "no_config",
	}
	fetchRenderOpts          = []string{"out", "browser_pdf", "no_config"}
	fetchExportOpts          = []string{"job_id", "no_copy", "no_md", "browser_pdf", "no_config"}
	fetchDoctorOpts          = []string{"no_config"}
	fetchJobsOpts            = []string{"action", "job_id", "use_daemon", "daemon_addr", "no_config"}
	fetchSessionsOpts        = []string{"local", "daemon_addr", "no_config"}
	fetchUnlockOpts          = []string{"action_id", "doi", "url", "channel", "timeout_secs", "use_daemon", "daemon_addr", "no_config"}
	fetchSchoolsOpts         = []string{"query", "no_config"}
	fetchExportCitationsOpts = []string{"job_id", "format", "out", "no_config"}

	fetchSuccessStatuses = []string{
		"FOUND_LOCAL",
		"FETCHED_OA",
		"FETCHED_TDM",
		"FETCHED_INSTITUTION",
		"FETCHED_BROWSER",
	}
)

// FetchAdapter wraps the paperforge-fetch CLI under Protocol 0.1.0.
type FetchAdapter struct {
	bin string

	cancelOnce          sync.Once
	supportsCancelStdin bool

	noConfigOnce     sync.Once
	supportsNoConfig bool

	schoolsOnce     sync.Once
	supportsSchools bool
}

// NewFetchAdapter creates a PaperForge-fetch CLI adapter for binary bin.
func NewFetchAdapter(bin string) *FetchAdapter {
	return &FetchAdapter{bin: bin}
}

func (a *FetchAdapter) Name() string { return "fetch" }

func (a *FetchAdapter) Operations() []string {
	out := make([]string, len(fetchOperations))
	copy(out, fetchOperations)
	return out
}

func (a *FetchAdapter) Capability(ctx context.Context) ToolCapability {
	return probeCLICapability(ctx, "fetch", a.bin, fetchOperations)
}

func (a *FetchAdapter) cancelStdin(_ context.Context) bool {
	a.cancelOnce.Do(func() {
		a.supportsCancelStdin = probeHelpFlag(context.Background(), a.bin, "fetch", "--cancel-stdin")
	})
	return a.supportsCancelStdin
}

func (a *FetchAdapter) noConfigFlag(_ context.Context) bool {
	a.noConfigOnce.Do(func() {
		a.supportsNoConfig = probeHelpFlag(context.Background(), a.bin, "", "--no-config")
	})
	return a.supportsNoConfig
}

func (a *FetchAdapter) schoolsJSONSubcmd(_ context.Context) bool {
	a.schoolsOnce.Do(func() {
		a.supportsSchools = probeHelpFlag(context.Background(), a.bin, "schools", "--json")
	})
	return a.supportsSchools
}

func (a *FetchAdapter) baseArgs(ctx context.Context, options map[string]any, stage string) ([]string, *ErrorInfo) {
	noCfg, _, errInfo := optBool(options, "no_config", stage)
	if errInfo != nil {
		return nil, errInfo
	}
	if noCfg && a.noConfigFlag(ctx) {
		return []string{"--no-config"}, nil
	}
	return nil, nil
}

func (a *FetchAdapter) Run(ctx context.Context, req ToolRequest, exec *ExecutionContext) RunResult {
	switch req.Operation {
	case "fetch.search":
		return a.runSearch(ctx, req, exec)
	case "fetch.fetch":
		return a.runFetch(ctx, req, exec)
	case "fetch.batch":
		return a.runBatch(ctx, req, exec)
	case "fetch.render_pdf":
		return a.runRenderPDF(ctx, req, exec)
	case "fetch.export_paperforge":
		return a.runExportPaperForge(ctx, req, exec)
	case "fetch.export_citations":
		return a.runExportCitations(ctx, req, exec)
	case "fetch.doctor":
		return a.runDoctor(ctx, req, exec)
	case "fetch.jobs":
		return a.runJobs(ctx, req, exec)
	case "fetch.sessions":
		return a.runSessions(ctx, req, exec)
	case "fetch.unlock":
		return a.runUnlock(ctx, req, exec)
	case "fetch.schools":
		return a.runSchools(ctx, req, exec)
	default:
		return exec.Finish(StatusFailed, nil, nil, nil, &ErrorInfo{
			Code:    ErrUnsupported,
			Message: fmt.Sprintf("unsupported operation %q for fetch", req.Operation),
			Stage:   "fetch",
		}, nil)
	}
}

func (a *FetchAdapter) runSearch(ctx context.Context, req ToolRequest, exec *ExecutionContext) RunResult {
	if errInfo := rejectUnknownOptions(req.Options, fetchSearchOpts, "fetch.search", "search"); errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	query, hasOptQ, errInfo := optString(req.Options, "query", "search")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	if !hasOptQ || strings.TrimSpace(query) == "" {
		query, _, errInfo = inputString(req.Input, "query", "search")
		if errInfo != nil {
			return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
		}
	}
	if strings.TrimSpace(query) == "" {
		return exec.Finish(StatusFailed, nil, nil, nil, invalidInputErr("search", "fetch.search requires query"), nil)
	}

	args, errInfo := a.baseArgs(ctx, req.Options, "search")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	supportsCancel := a.cancelStdin(ctx)
	args = append(args, "search", query, "--json")
	if supportsCancel {
		args = append(args, "--cancel-stdin")
	}
	if yr, ok, ei := optInt64(req.Options, "year_from", "search"); ei != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, ei, nil)
	} else if ok {
		args = append(args, "--year-from", strconv.FormatInt(yr, 10))
	}
	if yr, ok, ei := optInt64(req.Options, "year_to", "search"); ei != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, ei, nil)
	} else if ok {
		args = append(args, "--year-to", strconv.FormatInt(yr, 10))
	}
	if oa, _, ei := optBool(req.Options, "oa", "search"); ei != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, ei, nil)
	} else if oa {
		args = append(args, "--oa")
	}
	if v, ok, ei := optString(req.Options, "journal", "search"); ei != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, ei, nil)
	} else if ok && v != "" {
		args = append(args, "--journal", v)
	}
	if v, ok, ei := optString(req.Options, "author", "search"); ei != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, ei, nil)
	} else if ok && v != "" {
		args = append(args, "--author", v)
	}
	if sources, ok, ei := optStringList(req.Options, "sources", "search"); ei != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, ei, nil)
	} else if ok && len(sources) > 0 {
		args = append(args, "--sources", strings.Join(sources, ","))
	}
	if sortVal, ok, ei := optString(req.Options, "sort", "search"); ei != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, ei, nil)
	} else if ok && sortVal != "" {
		args = append(args, "--sort", sortVal)
	}
	if limit, ok, ei := optUint64(req.Options, "limit", "search"); ei != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, ei, nil)
	} else if ok {
		args = append(args, "--limit", strconv.FormatUint(limit, 10))
	}
	outPath, hasOut, ei := optString(req.Options, "out", "search")
	if ei != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, ei, nil)
	}
	if hasOut && outPath != "" {
		args = append(args, "--out", outPath)
	}

	if st, cerr := checkContextCancelled(ctx, "fetch.search", "search"); cerr != nil {
		return exec.Finish(st, nil, nil, nil, cerr, nil)
	}
	exec.Emit("search", EventStarted, map[string]any{"operation": "fetch.search", "query": query})

	out, stdout, startErr := runCapture(ctx, a.bin, args, processRunOpts{
		Env:         exec.MergedEnv(nil),
		Cwd:         exec.Opts.Cwd,
		CancelStdin: supportsCancel,
	})
	if startErr != nil {
		st, errI := classifyStartError(startErr, "search")
		return exec.Finish(st, nil, nil, nil, errI, nil)
	}
	if out.Cancelled || out.TimedOut || !out.HasExitCode || out.ExitCode != 0 {
		st, errI := classifyProcessFailure("fetch.search", out, "search")
		return exec.Finish(st, nil, nil, nil, errI, nil)
	}

	var payload map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &payload); err != nil || payload == nil {
		return exec.Finish(StatusFailed, nil, nil, nil, internalErr("search", fmt.Sprintf("fetch.search returned invalid JSON: %v", err)), nil)
	}
	metadata := map[string]any{}
	for _, k := range []string{"query", "total_estimated", "elapsed_ms", "source_stats", "hits"} {
		if val, exists := payload[k]; exists {
			metadata[k] = val
		}
	}

	artifacts := []Artifact{}
	if req.OutputDir != "" {
		if err := os.MkdirAll(req.OutputDir, 0o755); err != nil {
			return exec.Finish(StatusFailed, nil, nil, nil, internalErr("search", err.Error()), nil)
		}
		searchFile := filepath.Join(req.OutputDir, "search.json")
		pretty, err := json.MarshalIndent(payload, "", "  ")
		if err != nil {
			return exec.Finish(StatusFailed, nil, nil, nil, internalErr("search", err.Error()), nil)
		}
		if err := os.WriteFile(searchFile, append(pretty, '\n'), 0o644); err != nil {
			return exec.Finish(StatusFailed, nil, nil, nil, internalErr("search", err.Error()), nil)
		}
		if art, err := exec.ArtifactForFile(RoleSearchResultsJSON, searchFile, "application/json", nil); err == nil {
			artifacts = append(artifacts, art)
		}
	}
	if hasOut && outPath != "" {
		if art, exists, err := exec.ArtifactForExistingFile(RoleIdentifierQueue, outPath, "text/plain", nil); err == nil && exists {
			artifacts = append(artifacts, art)
		}
	}

	done := map[string]any{}
	for _, k := range []string{"query", "total_estimated", "elapsed_ms"} {
		if val, exists := payload[k]; exists {
			done[k] = val
		}
	}
	exec.Emit("search", EventDone, done)
	return exec.Finish(StatusSucceeded, artifacts, nil, nil, nil, metadata)
}

func (a *FetchAdapter) runFetch(ctx context.Context, req ToolRequest, exec *ExecutionContext) RunResult {
	if errInfo := rejectUnknownOptions(req.Options, fetchFetchOpts, "fetch.fetch", "fetch"); errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	identifiers, _, errInfo := inputStringList(req.Input, "identifiers", "fetch")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	inputFile, hasInputFile, errInfo := inputPath(req.Input, []string{"path", "input"}, "fetch")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	if len(identifiers) == 0 && !hasInputFile {
		return exec.Finish(StatusFailed, nil, nil, nil, invalidInputErr("fetch", "fetch.fetch requires input.identifiers or input.path"), nil)
	}
	if hasInputFile && !isRegularFile(inputFile) {
		return exec.Finish(StatusFailed, nil, nil, nil, notFoundErr("fetch", fmt.Sprintf("input file not found: %s", inputFile)), nil)
	}
	dryRun, _, errInfo := optBool(req.Options, "dry_run", "fetch")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}

	args, errInfo := a.baseArgs(ctx, req.Options, "fetch")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	args = append(args, "fetch")
	args = append(args, identifiers...)
	if hasInputFile {
		args = append(args, "--input", inputFile)
	}
	if req.OutputDir != "" {
		if err := os.MkdirAll(req.OutputDir, 0o755); err != nil {
			return exec.Finish(StatusFailed, nil, nil, nil, internalErr("fetch", err.Error()), nil)
		}
		args = append(args, "--output-dir", req.OutputDir)
	}
	if dryRun {
		args = append(args, "--dry-run")
	}
	boolFlags := []struct{ opt, flag string }{
		{"browser", "--browser"},
		{"interactive", "--interactive"},
		{"ensure_pdf", "--ensure-pdf"},
		{"zotero_attach", "--zotero-attach"},
		{"institution", "--institution"},
		{"use_daemon", "--use-daemon"},
	}
	for _, bf := range boolFlags {
		if v, _, ei := optBool(req.Options, bf.opt, "fetch"); ei != nil {
			return exec.Finish(StatusFailed, nil, nil, nil, ei, nil)
		} else if v {
			args = append(args, bf.flag)
		}
	}
	if secs, ok, ei := optUint64(req.Options, "manual_timeout_secs", "fetch"); ei != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, ei, nil)
	} else if ok {
		args = append(args, "--manual-timeout-secs", strconv.FormatUint(secs, 10))
	}
	strFlags := []struct{ opt, flag string }{
		{"filename_template", "--filename-template"},
		{"report_dir", "--report-dir"},
		{"collection", "--collection"},
		{"daemon_addr", "--daemon-addr"},
	}
	for _, sf := range strFlags {
		if v, ok, ei := optString(req.Options, sf.opt, "fetch"); ei != nil {
			return exec.Finish(StatusFailed, nil, nil, nil, ei, nil)
		} else if ok && v != "" {
			args = append(args, sf.flag, v)
		}
	}
	supportsCancel := a.cancelStdin(ctx)
	if supportsCancel {
		args = append(args, "--cancel-stdin")
	}
	args = append(args, "--jsonl")

	if st, cerr := checkContextCancelled(ctx, "fetch.fetch", "fetch"); cerr != nil {
		return exec.Finish(st, nil, nil, nil, cerr, nil)
	}
	exec.Emit("fetch", EventStarted, map[string]any{
		"operation":   "fetch.fetch",
		"identifiers": len(identifiers),
		"dry_run":     dryRun,
	})

	var results []map[string]any
	var parseWarnings []string
	out, startErr := runProcess(ctx, a.bin, args, processRunOpts{
		Env:         exec.MergedEnv(nil),
		Cwd:         exec.Opts.Cwd,
		CancelStdin: supportsCancel,
		OnStdout: func(line string) {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" {
				return
			}
			var obj map[string]any
			if err := json.Unmarshal([]byte(trimmed), &obj); err != nil || obj == nil {
				parseWarnings = append(parseWarnings, "unparsed fetch output line: "+RedactSecretText(trimmed))
				return
			}
			payload := map[string]any{"index": len(results) + 1}
			for _, k := range []string{"doi", "pmid", "pmcid", "arxiv_id", "input", "status", "message"} {
				if val, exists := obj[k]; exists {
					payload[k] = val
				}
			}
			results = append(results, obj)
			exec.Emit("fetch", EventProgress, payload)
		},
	})
	if startErr != nil {
		st, ei := classifyStartError(startErr, "fetch")
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}
	if out.Cancelled || out.TimedOut || !out.HasExitCode || out.ExitCode != 0 {
		st, ei := classifyProcessFailure("fetch.fetch", out, "fetch")
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}

	if dryRun {
		metadata := map[string]any{
			"dry_run": true,
			"results": results,
			"total":   len(results),
		}
		exec.Emit("fetch", EventDone, map[string]any{"dry_run": true, "total": len(results)})
		return exec.Finish(StatusSucceeded, nil, nil, parseWarnings, nil, metadata)
	}

	return finalizeFetchPaperResults(exec, "fetch", req, results, parseWarnings, nil)
}

func (a *FetchAdapter) runBatch(ctx context.Context, req ToolRequest, exec *ExecutionContext) RunResult {
	if errInfo := rejectUnknownOptions(req.Options, fetchBatchOpts, "fetch.batch", "batch"); errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	inputFile, hasInputFile, errInfo := inputPath(req.Input, []string{"path", "file", "input"}, "batch")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	resumeID, hasResume, errInfo := optString(req.Options, "resume", "batch")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	if !hasResume || strings.TrimSpace(resumeID) == "" {
		resumeID, hasResume, errInfo = inputString(req.Input, "resume", "batch")
		if errInfo != nil {
			return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
		}
	}
	if !hasInputFile && (!hasResume || strings.TrimSpace(resumeID) == "") {
		return exec.Finish(StatusFailed, nil, nil, nil, invalidInputErr("batch", "fetch.batch requires input.path or option `resume`"), nil)
	}
	if hasInputFile && !isRegularFile(inputFile) {
		return exec.Finish(StatusFailed, nil, nil, nil, notFoundErr("batch", fmt.Sprintf("input file not found: %s", inputFile)), nil)
	}

	jobIDOpt, _, errInfo := optString(req.Options, "job_id", "batch")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	batchName, _, errInfo := optString(req.Options, "name", "batch")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	reportDir, _, errInfo := optString(req.Options, "report_dir", "batch")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}

	args, errInfo := a.baseArgs(ctx, req.Options, "batch")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	args = append(args, "batch")
	if hasInputFile {
		args = append(args, inputFile)
	}
	if strings.TrimSpace(resumeID) != "" {
		args = append(args, "--resume", resumeID)
	}
	if jobIDOpt != "" {
		args = append(args, "--job-id", jobIDOpt)
	}
	if batchName != "" {
		args = append(args, "--name", batchName)
	}
	if req.OutputDir != "" {
		if err := os.MkdirAll(req.OutputDir, 0o755); err != nil {
			return exec.Finish(StatusFailed, nil, nil, nil, internalErr("batch", err.Error()), nil)
		}
		args = append(args, "--output-dir", req.OutputDir)
	}
	if reportDir != "" {
		args = append(args, "--report-dir", reportDir)
	}
	for _, bf := range []struct{ opt, flag string }{
		{"browser", "--browser"},
		{"interactive", "--interactive"},
		{"institution", "--institution"},
		{"ensure_pdf", "--ensure-pdf"},
		{"use_daemon", "--use-daemon"},
	} {
		if v, _, ei := optBool(req.Options, bf.opt, "batch"); ei != nil {
			return exec.Finish(StatusFailed, nil, nil, nil, ei, nil)
		} else if v {
			args = append(args, bf.flag)
		}
	}
	if addr, ok, ei := optString(req.Options, "daemon_addr", "batch"); ei != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, ei, nil)
	} else if ok && addr != "" {
		args = append(args, "--daemon-addr", addr)
	}
	supportsCancel := a.cancelStdin(ctx)
	if supportsCancel {
		args = append(args, "--cancel-stdin")
	}
	args = append(args, "--jsonl")

	if st, cerr := checkContextCancelled(ctx, "fetch.batch", "batch"); cerr != nil {
		return exec.Finish(st, nil, nil, nil, cerr, nil)
	}
	started := map[string]any{"operation": "fetch.batch"}
	if hasInputFile {
		started["file"] = inputFile
	}
	if strings.TrimSpace(resumeID) != "" {
		started["resume"] = resumeID
	}
	if jobIDOpt != "" {
		started["job_id"] = jobIDOpt
	}
	exec.Emit("batch", EventStarted, started)

	var results []map[string]any
	var parseWarnings []string
	out, startErr := runProcess(ctx, a.bin, args, processRunOpts{
		Env:         exec.MergedEnv(nil),
		Cwd:         exec.Opts.Cwd,
		CancelStdin: supportsCancel,
		OnStdout: func(line string) {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" {
				return
			}
			var obj map[string]any
			if err := json.Unmarshal([]byte(trimmed), &obj); err != nil || obj == nil {
				parseWarnings = append(parseWarnings, "unparsed batch output line: "+RedactSecretText(trimmed))
				return
			}
			payload := map[string]any{"index": len(results) + 1}
			for _, k := range []string{"doi", "pmid", "pmcid", "arxiv_id", "input", "status", "message"} {
				if val, exists := obj[k]; exists {
					payload[k] = val
				}
			}
			results = append(results, obj)
			exec.Emit("batch", EventProgress, payload)
		},
	})
	if startErr != nil {
		st, ei := classifyStartError(startErr, "batch")
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}
	if out.Cancelled || out.TimedOut || !out.HasExitCode || out.ExitCode != 0 {
		st, ei := classifyProcessFailure("fetch.batch", out, "batch")
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}

	extraMeta := map[string]any{}
	if jobIDOpt != "" {
		extraMeta["job_id"] = jobIDOpt
	}
	if strings.TrimSpace(resumeID) != "" {
		extraMeta["resume"] = resumeID
	}
	if batchName != "" {
		extraMeta["name"] = batchName
	}
	if reportDir != "" {
		extraMeta["report_dir"] = reportDir
	}
	return finalizeFetchPaperResults(exec, "batch", req, results, parseWarnings, extraMeta)
}

func (a *FetchAdapter) runRenderPDF(ctx context.Context, req ToolRequest, exec *ExecutionContext) RunResult {
	if errInfo := rejectUnknownOptions(req.Options, fetchRenderOpts, "fetch.render_pdf", "render_pdf"); errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	target, ok, errInfo := inputPath(req.Input, []string{"target", "path"}, "render_pdf")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	if !ok {
		return exec.Finish(StatusFailed, nil, nil, nil, invalidInputErr("render_pdf", "fetch.render_pdf requires input.target"), nil)
	}
	outPath, hasOut, errInfo := optString(req.Options, "out", "render_pdf")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	if (!hasOut || outPath == "") && req.OutputDir != "" {
		if err := os.MkdirAll(req.OutputDir, 0o755); err != nil {
			return exec.Finish(StatusFailed, nil, nil, nil, internalErr("render_pdf", err.Error()), nil)
		}
		outPath = filepath.Join(req.OutputDir, "rendered.pdf")
		hasOut = true
	}

	args, errInfo := a.baseArgs(ctx, req.Options, "render_pdf")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	supportsCancel := a.cancelStdin(ctx)
	args = append(args, "render-pdf", target, "--json")
	if supportsCancel {
		args = append(args, "--cancel-stdin")
	}
	if hasOut && outPath != "" {
		args = append(args, "--out", outPath)
	}
	if browserPDF, _, ei := optBool(req.Options, "browser_pdf", "render_pdf"); ei != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, ei, nil)
	} else if browserPDF {
		args = append(args, "--browser-pdf")
	}

	if st, cerr := checkContextCancelled(ctx, "fetch.render_pdf", "render_pdf"); cerr != nil {
		return exec.Finish(st, nil, nil, nil, cerr, nil)
	}
	exec.Emit("render_pdf", EventStarted, map[string]any{"operation": "fetch.render_pdf", "target": target})

	out, stdout, startErr := runCapture(ctx, a.bin, args, processRunOpts{
		Env:         exec.MergedEnv(nil),
		Cwd:         exec.Opts.Cwd,
		CancelStdin: supportsCancel,
	})
	if startErr != nil {
		st, ei := classifyStartError(startErr, "render_pdf")
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}
	if out.Cancelled || out.TimedOut || !out.HasExitCode || out.ExitCode != 0 {
		st, ei := classifyProcessFailure("fetch.render_pdf", out, "render_pdf")
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}

	var payload map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &payload); err != nil || payload == nil {
		return exec.Finish(StatusFailed, nil, nil, nil, internalErr("render_pdf", fmt.Sprintf("fetch.render_pdf returned invalid JSON: %v", err)), nil)
	}
	rendered := mapString(payload, "path")
	if rendered == "" {
		return exec.Finish(StatusFailed, nil, nil, nil, internalErr("render_pdf", "fetch.render_pdf response has no path"), nil)
	}
	if !isRegularFile(rendered) {
		return exec.Finish(StatusFailed, nil, nil, nil, internalErr("render_pdf", fmt.Sprintf("fetch.render_pdf reported missing output: %s", rendered)), nil)
	}
	artMeta := map[string]any{}
	for _, k := range []string{"filename", "engine", "verification"} {
		if val, exists := payload[k]; exists {
			artMeta[k] = val
		}
	}
	art, okArt, err := artifactWithHint(exec, RoleGeneratedPDF, rendered, "application/pdf", payload, artMeta)
	if err != nil || !okArt {
		return exec.Finish(StatusFailed, nil, nil, nil, internalErr("render_pdf", fmt.Sprintf("build rendered artifact: %v", err)), nil)
	}
	done := map[string]any{"path": rendered}
	if engine, exists := payload["engine"]; exists {
		done["engine"] = engine
	}
	exec.Emit("render_pdf", EventDone, done)
	return exec.Finish(StatusSucceeded, []Artifact{art}, nil, nil, nil, payload)
}

func (a *FetchAdapter) runExportPaperForge(ctx context.Context, req ToolRequest, exec *ExecutionContext) RunResult {
	if errInfo := rejectUnknownOptions(req.Options, fetchExportOpts, "fetch.export_paperforge", "export"); errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	identifiers, _, errInfo := inputStringList(req.Input, "identifiers", "export")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	inputFile, hasInputFile, errInfo := inputPath(req.Input, []string{"path", "input"}, "export")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	jobIDOpt, hasJob, errInfo := optString(req.Options, "job_id", "export")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	if !hasJob || strings.TrimSpace(jobIDOpt) == "" {
		jobIDOpt, hasJob, errInfo = inputString(req.Input, "job_id", "export")
		if errInfo != nil {
			return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
		}
	}
	if len(identifiers) == 0 && !hasInputFile && (!hasJob || strings.TrimSpace(jobIDOpt) == "") {
		return exec.Finish(StatusFailed, nil, nil, nil, invalidInputErr("export", "fetch.export_paperforge requires identifiers, input.path, or job_id"), nil)
	}

	args, errInfo := a.baseArgs(ctx, req.Options, "export")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	args = append(args, "export-paperforge")
	args = append(args, identifiers...)
	if hasInputFile {
		args = append(args, "--input", inputFile)
	}
	if strings.TrimSpace(jobIDOpt) != "" {
		args = append(args, "--job-id", jobIDOpt)
	}
	if req.OutputDir != "" {
		if err := os.MkdirAll(req.OutputDir, 0o755); err != nil {
			return exec.Finish(StatusFailed, nil, nil, nil, internalErr("export", err.Error()), nil)
		}
		args = append(args, "--out-dir", req.OutputDir)
	}
	for _, bf := range []struct{ opt, flag string }{
		{"no_copy", "--no-copy"},
		{"no_md", "--no-md"},
		{"browser_pdf", "--browser-pdf"},
	} {
		if v, _, ei := optBool(req.Options, bf.opt, "export"); ei != nil {
			return exec.Finish(StatusFailed, nil, nil, nil, ei, nil)
		} else if v {
			args = append(args, bf.flag)
		}
	}
	supportsCancel := a.cancelStdin(ctx)
	if supportsCancel {
		args = append(args, "--cancel-stdin")
	}
	args = append(args, "--json")

	if st, cerr := checkContextCancelled(ctx, "fetch.export_paperforge", "export"); cerr != nil {
		return exec.Finish(st, nil, nil, nil, cerr, nil)
	}
	exec.Emit("export", EventStarted, map[string]any{"operation": "fetch.export_paperforge"})

	out, stdout, startErr := runCapture(ctx, a.bin, args, processRunOpts{
		Env:         exec.MergedEnv(nil),
		Cwd:         exec.Opts.Cwd,
		CancelStdin: supportsCancel,
	})
	if startErr != nil {
		st, ei := classifyStartError(startErr, "export")
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}
	if out.Cancelled || out.TimedOut || !out.HasExitCode || out.ExitCode != 0 {
		st, ei := classifyProcessFailure("fetch.export_paperforge", out, "export")
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}

	var payload map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &payload); err != nil || payload == nil {
		return exec.Finish(StatusFailed, nil, nil, nil, internalErr("export", fmt.Sprintf("fetch.export_paperforge returned invalid JSON: %v", err)), nil)
	}

	artifacts := []Artifact{}
	seen := map[string]bool{}
	if bundleDir := mapString(payload, "bundle_dir"); bundleDir != "" && isDirectory(bundleDir) {
		if art, err := exec.ArtifactForDir(RolePaperForgeBundle, bundleDir, nil); err == nil {
			pushUniqueArtifact(&artifacts, seen, art)
		}
		if manifestPath := mapString(payload, "manifest_path"); manifestPath != "" {
			if art, okArt, err := artifactWithHint(exec, RolePaperForgeManifest, manifestPath, "application/json", nil, nil); err == nil && okArt {
				pushUniqueArtifact(&artifacts, seen, art)
			}
		}
	}
	if items, ok := payload["items"].([]any); ok {
		for _, item := range items {
			if obj, ok := item.(map[string]any); ok {
				collectExportItemArtifacts(exec, obj, &artifacts, seen)
			}
		}
	}

	count, _ := mapUint64(payload, "count")
	metadata := map[string]any{}
	for _, k := range []string{"schema", "bundle_dir", "manifest_path", "count", "ready_count", "synthesized_pdf_count"} {
		if val, exists := payload[k]; exists {
			metadata[k] = val
		}
	}
	var warnings []string
	if skipped, ok := payload["skipped"].([]any); ok {
		metadata["skipped"] = skipped
		for _, entry := range skipped {
			if m, ok := entry.(map[string]any); ok {
				k := mapString(m, "key")
				if k == "" {
					k = "?"
				}
				st := mapString(m, "status")
				if st == "" {
					st = "skipped"
				}
				warnings = append(warnings, fmt.Sprintf("%s: %s", k, st))
			}
		}
	}
	done := map[string]any{"count": count}
	if rc, exists := payload["ready_count"]; exists {
		done["ready_count"] = rc
	}
	exec.Emit("export", EventDone, done)

	if count == 0 {
		errInfo := &ErrorInfo{
			Code:    ErrProviderError,
			Message: "export-paperforge produced no items",
			Stage:   "export",
		}
		return exec.Finish(StatusFailed, artifacts, nil, warnings, errInfo, metadata)
	}
	return exec.Finish(StatusSucceeded, artifacts, nil, warnings, nil, metadata)
}

func (a *FetchAdapter) runExportCitations(ctx context.Context, req ToolRequest, exec *ExecutionContext) RunResult {
	if errInfo := rejectUnknownOptions(req.Options, fetchExportCitationsOpts, "fetch.export_citations", "export_citations"); errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	identifiers, _, errInfo := inputStringList(req.Input, "identifiers", "export_citations")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	inputFile, hasInputFile, errInfo := inputPath(req.Input, []string{"path", "input"}, "export_citations")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	if hasInputFile && !isRegularFile(inputFile) {
		return exec.Finish(StatusFailed, nil, nil, nil, notFoundErr("export_citations", fmt.Sprintf("input file not found: %s", inputFile)), nil)
	}
	jobIDOpt, hasJob, errInfo := optString(req.Options, "job_id", "export_citations")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	if !hasJob || strings.TrimSpace(jobIDOpt) == "" {
		jobIDOpt, hasJob, errInfo = inputString(req.Input, "job_id", "export_citations")
		if errInfo != nil {
			return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
		}
	}
	if len(identifiers) == 0 && !hasInputFile && (!hasJob || strings.TrimSpace(jobIDOpt) == "") {
		return exec.Finish(StatusFailed, nil, nil, nil, invalidInputErr("export_citations", "fetch.export_citations requires identifiers, input.path, or job_id"), nil)
	}

	rawFormat, hasFmt, errInfo := optString(req.Options, "format", "export_citations")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	if !hasFmt || strings.TrimSpace(rawFormat) == "" {
		rawFormat = "bib"
	}
	cliFormat, ext, mediaType, errInfo := normalizeCitationFormat(rawFormat)
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}

	outPath, hasOut, errInfo := optString(req.Options, "out", "export_citations")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	if (!hasOut || outPath == "") && req.OutputDir != "" {
		if err := os.MkdirAll(req.OutputDir, 0o755); err != nil {
			return exec.Finish(StatusFailed, nil, nil, nil, internalErr("export_citations", err.Error()), nil)
		}
		outPath = filepath.Join(req.OutputDir, "citations."+ext)
		hasOut = true
	}
	if hasOut && outPath != "" {
		if parent := filepath.Dir(outPath); parent != "" && parent != "." {
			if err := os.MkdirAll(parent, 0o755); err != nil {
				return exec.Finish(StatusFailed, nil, nil, nil, internalErr("export_citations", err.Error()), nil)
			}
		}
	}

	args, errInfo := a.baseArgs(ctx, req.Options, "export_citations")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	args = append(args, "export-citations")
	args = append(args, identifiers...)
	if hasInputFile {
		args = append(args, "--input", inputFile)
	}
	if strings.TrimSpace(jobIDOpt) != "" {
		args = append(args, "--job-id", jobIDOpt)
	}
	args = append(args, "--format", cliFormat)
	if hasOut && outPath != "" {
		args = append(args, "--out", outPath)
	}

	if st, cerr := checkContextCancelled(ctx, "fetch.export_citations", "export_citations"); cerr != nil {
		return exec.Finish(st, nil, nil, nil, cerr, nil)
	}
	exec.Emit("export_citations", EventStarted, map[string]any{
		"operation": "fetch.export_citations",
		"format":    cliFormat,
	})

	out, stdout, startErr := runCapture(ctx, a.bin, args, processRunOpts{
		Env: exec.MergedEnv(nil),
		Cwd: exec.Opts.Cwd,
	})
	if startErr != nil {
		st, ei := classifyStartError(startErr, "export_citations")
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}
	if out.Cancelled || out.TimedOut || !out.HasExitCode || out.ExitCode != 0 {
		st, ei := classifyProcessFailure("fetch.export_citations", out, "export_citations")
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}

	artifacts := []Artifact{}
	metadata := map[string]any{"format": cliFormat}
	done := map[string]any{"format": cliFormat}
	if hasOut && outPath != "" {
		if !isRegularFile(outPath) {
			return exec.Finish(StatusFailed, nil, nil, nil, internalErr("export_citations", fmt.Sprintf("fetch.export_citations reported missing output: %s", outPath)), nil)
		}
		art, err := exec.ArtifactForFile(RoleCitations, outPath, mediaType, map[string]any{"format": cliFormat})
		if err != nil {
			return exec.Finish(StatusFailed, nil, nil, nil, internalErr("export_citations", err.Error()), nil)
		}
		metadata["path"] = art.Path
		done["path"] = art.Path
		artifacts = append(artifacts, art)
	} else {
		metadata["content"] = stdout
		done["bytes"] = len(stdout)
	}
	exec.Emit("export_citations", EventDone, done)
	return exec.Finish(StatusSucceeded, artifacts, nil, nil, nil, metadata)
}

func (a *FetchAdapter) runDoctor(ctx context.Context, req ToolRequest, exec *ExecutionContext) RunResult {
	if errInfo := rejectUnknownOptions(req.Options, fetchDoctorOpts, "fetch.doctor", "doctor"); errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	if st, cerr := checkContextCancelled(ctx, "fetch.doctor", "doctor"); cerr != nil {
		return exec.Finish(st, nil, nil, nil, cerr, nil)
	}
	exec.Emit("doctor", EventStarted, map[string]any{"operation": "fetch.doctor"})

	args, errInfo := a.baseArgs(ctx, req.Options, "doctor")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	args = append(args, "doctor", "--json")

	out, stdout, startErr := runCapture(ctx, a.bin, args, processRunOpts{
		Env: exec.MergedEnv(nil),
		Cwd: exec.Opts.Cwd,
	})
	if startErr != nil {
		st, ei := classifyStartError(startErr, "doctor")
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}
	if out.Cancelled || out.TimedOut || (out.HasExitCode && out.ExitCode == exitCodeCancelled) {
		st, ei := classifyProcessFailure("fetch.doctor", out, "doctor")
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}
	var report map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &report); err != nil || report == nil {
		if !out.HasExitCode || out.ExitCode != 0 {
			st, ei := classifyProcessFailure("fetch.doctor", out, "doctor")
			return exec.Finish(st, nil, nil, nil, ei, nil)
		}
		return exec.Finish(StatusFailed, nil, nil, nil, internalErr("doctor", "fetch.doctor returned invalid JSON"), nil)
	}
	ok := out.HasExitCode && out.ExitCode == 0
	if v, exists := mapBool(report, "ok"); exists {
		ok = v
	}
	done := map[string]any{"ok": ok}
	if ver, exists := report["version"]; exists {
		done["version"] = ver
	}
	if ok {
		exec.Emit("doctor", EventDone, done)
		return exec.Finish(StatusSucceeded, nil, nil, nil, nil, report)
	}
	exec.Emit("doctor", EventFailed, done)
	errInfo = &ErrorInfo{
		Code:    ErrConfigError,
		Message: "paperforge-fetch doctor reported failing checks",
		Stage:   "doctor",
		Details: cloneShallowMap(report),
	}
	return exec.Finish(StatusFailed, nil, nil, nil, errInfo, report)
}

func (a *FetchAdapter) runJobs(ctx context.Context, req ToolRequest, exec *ExecutionContext) RunResult {
	if errInfo := rejectUnknownOptions(req.Options, fetchJobsOpts, "fetch.jobs", "jobs"); errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	rawAction, hasAct, errInfo := optString(req.Options, "action", "jobs")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	if !hasAct || strings.TrimSpace(rawAction) == "" {
		rawAction, _, errInfo = inputString(req.Input, "action", "jobs")
		if errInfo != nil {
			return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
		}
	}
	if strings.TrimSpace(rawAction) == "" {
		rawAction = "list"
	}
	var action string
	switch strings.ToLower(strings.TrimSpace(rawAction)) {
	case "list", "status", "pause", "resume", "cancel":
		action = strings.ToLower(strings.TrimSpace(rawAction))
	case "retry-failed", "retry_failed":
		action = "retry-failed"
	default:
		return exec.Finish(StatusFailed, nil, nil, nil, invalidInputErr("jobs", fmt.Sprintf("unknown fetch.jobs action `%s`", rawAction)), nil)
	}
	jobIDOpt, hasJob, errInfo := optString(req.Options, "job_id", "jobs")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	if !hasJob || strings.TrimSpace(jobIDOpt) == "" {
		jobIDOpt, _, errInfo = inputString(req.Input, "job_id", "jobs")
		if errInfo != nil {
			return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
		}
	}
	if action != "list" && strings.TrimSpace(jobIDOpt) == "" {
		return exec.Finish(StatusFailed, nil, nil, nil, invalidInputErr("jobs", fmt.Sprintf("fetch.jobs `%s` requires job_id", action)), nil)
	}

	args, errInfo := a.baseArgs(ctx, req.Options, "jobs")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	args = append(args, "jobs", action)
	if strings.TrimSpace(jobIDOpt) != "" {
		args = append(args, "--job-id", jobIDOpt)
	}
	if v, _, ei := optBool(req.Options, "use_daemon", "jobs"); ei != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, ei, nil)
	} else if v {
		args = append(args, "--use-daemon")
	}
	if addr, ok, ei := optString(req.Options, "daemon_addr", "jobs"); ei != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, ei, nil)
	} else if ok && addr != "" {
		args = append(args, "--daemon-addr", addr)
	}
	args = append(args, "--json")

	if st, cerr := checkContextCancelled(ctx, "fetch.jobs", "jobs"); cerr != nil {
		return exec.Finish(st, nil, nil, nil, cerr, nil)
	}
	exec.Emit("jobs", EventStarted, map[string]any{"operation": "fetch.jobs", "action": action})

	out, stdout, startErr := runCapture(ctx, a.bin, args, processRunOpts{
		Env: exec.MergedEnv(nil),
		Cwd: exec.Opts.Cwd,
	})
	if startErr != nil {
		st, ei := classifyStartError(startErr, "jobs")
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}
	if out.Cancelled || out.TimedOut || !out.HasExitCode || out.ExitCode != 0 {
		st, ei := classifyProcessFailure("fetch.jobs", out, "jobs")
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}

	var rawVal any
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &rawVal); err != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, internalErr("jobs", fmt.Sprintf("fetch.jobs returned invalid JSON: %v", err)), nil)
	}
	metadata := map[string]any{"action": action}
	done := map[string]any{"action": action}
	switch v := rawVal.(type) {
	case []any:
		metadata["jobs"] = v
		metadata["count"] = len(v)
		done["count"] = len(v)
	case map[string]any:
		for k, val := range v {
			metadata[k] = val
		}
		if jobs, ok := metadata["jobs"].([]any); ok {
			if _, exists := metadata["count"]; !exists {
				metadata["count"] = len(jobs)
			}
			done["count"] = len(jobs)
		}
		if j, exists := metadata["job_id"]; exists {
			done["job_id"] = j
		}
		if st, exists := metadata["state"]; exists {
			done["state"] = st
		}
	default:
		return exec.Finish(StatusFailed, nil, nil, nil, internalErr("jobs", "fetch.jobs response must be a JSON object or array"), nil)
	}
	exec.Emit("jobs", EventDone, done)
	return exec.Finish(StatusSucceeded, nil, nil, nil, nil, metadata)
}

func (a *FetchAdapter) runSessions(ctx context.Context, req ToolRequest, exec *ExecutionContext) RunResult {
	if errInfo := rejectUnknownOptions(req.Options, fetchSessionsOpts, "fetch.sessions", "sessions"); errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	localOnly, _, errInfo := optBool(req.Options, "local", "sessions")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	args, errInfo := a.baseArgs(ctx, req.Options, "sessions")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	args = append(args, "sessions")
	if localOnly {
		args = append(args, "--local")
	}
	if addr, ok, ei := optString(req.Options, "daemon_addr", "sessions"); ei != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, ei, nil)
	} else if ok && addr != "" {
		args = append(args, "--daemon-addr", addr)
	}
	args = append(args, "--json")

	if st, cerr := checkContextCancelled(ctx, "fetch.sessions", "sessions"); cerr != nil {
		return exec.Finish(st, nil, nil, nil, cerr, nil)
	}
	exec.Emit("sessions", EventStarted, map[string]any{"operation": "fetch.sessions", "local": localOnly})

	out, stdout, startErr := runCapture(ctx, a.bin, args, processRunOpts{
		Env: exec.MergedEnv(nil),
		Cwd: exec.Opts.Cwd,
	})
	if startErr != nil {
		st, ei := classifyStartError(startErr, "sessions")
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}
	if out.Cancelled || out.TimedOut || !out.HasExitCode || out.ExitCode != 0 {
		st, ei := classifyProcessFailure("fetch.sessions", out, "sessions")
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &payload); err != nil || payload == nil {
		return exec.Finish(StatusFailed, nil, nil, nil, internalErr("sessions", fmt.Sprintf("fetch.sessions returned invalid JSON: %v", err)), nil)
	}
	done := map[string]any{"local": localOnly}
	if entries, ok := payload["entries"].([]any); ok {
		done["entries"] = len(entries)
	}
	exec.Emit("sessions", EventDone, done)
	return exec.Finish(StatusSucceeded, nil, nil, nil, nil, payload)
}

func (a *FetchAdapter) runUnlock(ctx context.Context, req ToolRequest, exec *ExecutionContext) RunResult {
	if errInfo := rejectUnknownOptions(req.Options, fetchUnlockOpts, "fetch.unlock", "unlock"); errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	getField := func(key string) (string, *ErrorInfo) {
		v, ok, ei := optString(req.Options, key, "unlock")
		if ei != nil {
			return "", ei
		}
		if ok && strings.TrimSpace(v) != "" {
			return v, nil
		}
		v, _, ei = inputString(req.Input, key, "unlock")
		return strings.TrimSpace(v), ei
	}
	actionID, ei := getField("action_id")
	if ei != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, ei, nil)
	}
	doi, ei := getField("doi")
	if ei != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, ei, nil)
	}
	targetURL, ei := getField("url")
	if ei != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, ei, nil)
	}
	channel, ei := getField("channel")
	if ei != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, ei, nil)
	}
	if actionID == "" && doi == "" && targetURL == "" && channel == "" {
		return exec.Finish(StatusFailed, nil, nil, nil, invalidInputErr("unlock", "fetch.unlock requires at least one of action_id, doi, url, or channel"), nil)
	}

	args, errInfo := a.baseArgs(ctx, req.Options, "unlock")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	args = append(args, "unlock")
	if actionID != "" {
		args = append(args, "--action-id", actionID)
	}
	if doi != "" {
		args = append(args, "--doi", doi)
	}
	if targetURL != "" {
		args = append(args, "--url", targetURL)
	}
	if channel != "" {
		args = append(args, "--channel", channel)
	}
	if secs, ok, errI := optUint64(req.Options, "timeout_secs", "unlock"); errI != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errI, nil)
	} else if ok {
		args = append(args, "--timeout-secs", strconv.FormatUint(secs, 10))
	}
	if v, _, errI := optBool(req.Options, "use_daemon", "unlock"); errI != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errI, nil)
	} else if v {
		args = append(args, "--use-daemon")
	}
	if addr, ok, errI := optString(req.Options, "daemon_addr", "unlock"); errI != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errI, nil)
	} else if ok && addr != "" {
		args = append(args, "--daemon-addr", addr)
	}
	args = append(args, "--json")

	if st, cerr := checkContextCancelled(ctx, "fetch.unlock", "unlock"); cerr != nil {
		return exec.Finish(st, nil, nil, nil, cerr, nil)
	}
	exec.Emit("unlock", EventStarted, map[string]any{"operation": "fetch.unlock"})

	out, stdout, startErr := runCapture(ctx, a.bin, args, processRunOpts{
		Env: exec.MergedEnv(nil),
		Cwd: exec.Opts.Cwd,
	})
	if startErr != nil {
		st, errI := classifyStartError(startErr, "unlock")
		return exec.Finish(st, nil, nil, nil, errI, nil)
	}
	if out.Cancelled || out.TimedOut || !out.HasExitCode || out.ExitCode != 0 {
		st, errI := classifyProcessFailure("fetch.unlock", out, "unlock")
		return exec.Finish(st, nil, nil, nil, errI, nil)
	}

	var payload map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &payload); err != nil || payload == nil {
		return exec.Finish(StatusFailed, nil, nil, nil, internalErr("unlock", fmt.Sprintf("fetch.unlock returned invalid JSON: %v", err)), nil)
	}
	artifacts := []Artifact{}
	seen := map[string]bool{}
	if resObj := mapObject(payload, "result"); resObj != nil {
		collectFetchResultArtifacts(exec, resObj, &artifacts, seen)
	}
	ok := true
	if v, exists := mapBool(payload, "ok"); exists {
		ok = v
	}
	done := map[string]any{"ok": ok}
	if ch, exists := payload["channel"]; exists {
		done["channel"] = ch
	}
	if ok {
		exec.Emit("unlock", EventDone, done)
		return exec.Finish(StatusSucceeded, artifacts, nil, nil, nil, payload)
	}

	var errRes *ErrorInfo
	if resObj := mapObject(payload, "result"); resObj != nil {
		stUpper := strings.ToUpper(mapString(resObj, "status"))
		errRes = mapFetchFailureError(resObj, stUpper, "unlock")
	} else {
		msg := mapString(payload, "message")
		if msg == "" {
			msg = "manual unlock did not complete"
		}
		errRes = &ErrorInfo{
			Code:    ErrManualRequired,
			Message: msg,
			Stage:   "unlock",
			Details: cloneShallowMap(payload),
		}
	}
	exec.Emit("unlock", EventFailed, done)
	return exec.Finish(StatusFailed, artifacts, nil, nil, errRes, payload)
}

func (a *FetchAdapter) runSchools(ctx context.Context, req ToolRequest, exec *ExecutionContext) RunResult {
	if errInfo := rejectUnknownOptions(req.Options, fetchSchoolsOpts, "fetch.schools", "schools"); errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	query, hasQ, errInfo := optString(req.Options, "query", "schools")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	if !hasQ || strings.TrimSpace(query) == "" {
		query, _, errInfo = inputString(req.Input, "query", "schools")
		if errInfo != nil {
			return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
		}
	}
	args, errInfo := a.baseArgs(ctx, req.Options, "schools")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	if a.schoolsJSONSubcmd(ctx) {
		args = append(args, "schools")
		if strings.TrimSpace(query) != "" {
			args = append(args, query)
		}
		args = append(args, "--json")
	} else {
		args = append(args, "config", "schools")
		if strings.TrimSpace(query) != "" {
			args = append(args, query)
		}
	}

	if st, cerr := checkContextCancelled(ctx, "fetch.schools", "schools"); cerr != nil {
		return exec.Finish(st, nil, nil, nil, cerr, nil)
	}
	exec.Emit("schools", EventStarted, map[string]any{"operation": "fetch.schools"})

	out, stdout, startErr := runCapture(ctx, a.bin, args, processRunOpts{
		Env: exec.MergedEnv(nil),
		Cwd: exec.Opts.Cwd,
	})
	if startErr != nil {
		st, ei := classifyStartError(startErr, "schools")
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}
	if out.Cancelled || out.TimedOut || !out.HasExitCode || out.ExitCode != 0 {
		st, ei := classifyProcessFailure("fetch.schools", out, "schools")
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}
	var rawVal any
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &rawVal); err != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, internalErr("schools", fmt.Sprintf("fetch.schools returned invalid JSON: %v", err)), nil)
	}
	metadata := map[string]any{}
	done := map[string]any{}
	switch v := rawVal.(type) {
	case []any:
		metadata["schools"] = v
		metadata["count"] = len(v)
		done["count"] = len(v)
	case map[string]any:
		for k, val := range v {
			metadata[k] = val
		}
		if _, hasSchools := metadata["schools"]; !hasSchools {
			if presets, ok := metadata["presets"]; ok {
				metadata["schools"] = presets
			}
		}
		if schools, ok := metadata["schools"].([]any); ok {
			if _, exists := metadata["count"]; !exists {
				metadata["count"] = len(schools)
			}
			done["count"] = len(schools)
		}
	default:
		return exec.Finish(StatusFailed, nil, nil, nil, internalErr("schools", "fetch.schools response must be a JSON array or object"), nil)
	}
	if strings.TrimSpace(query) != "" {
		if _, exists := metadata["query"]; !exists {
			metadata["query"] = query
		}
		done["query"] = query
	}
	exec.Emit("schools", EventDone, done)
	return exec.Finish(StatusSucceeded, nil, nil, nil, nil, metadata)
}

func normalizeCitationFormat(raw string) (cliFormat, ext, mediaType string, errInfo *ErrorInfo) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "bib", "bibtex":
		return "bib", "bib", "application/x-bibtex", nil
	case "ris":
		return "ris", "ris", "application/x-research-info-systems", nil
	case "csl", "csl-json", "csljson", "json":
		return "csl", "json", "application/vnd.citationstyles.csl+json", nil
	case "enw", "endnote":
		return "enw", "enw", "application/x-endnote-refer", nil
	default:
		return "", "", "", invalidInputErr("export_citations", fmt.Sprintf("option `format` must be one of: bib, ris, csl, enw (got `%s`)", raw))
	}
}

func finalizeFetchPaperResults(
	exec *ExecutionContext,
	stage string,
	req ToolRequest,
	results []map[string]any,
	parseWarnings []string,
	extraMeta map[string]any,
) RunResult {
	artifacts := []Artifact{}
	seen := map[string]bool{}
	warnings := append([]string(nil), parseWarnings...)
	successCount := 0
	var failedStatuses []string

	for _, res := range results {
		st := strings.ToUpper(mapString(res, "status"))
		if slices.Contains(fetchSuccessStatuses, st) {
			successCount++
		} else {
			failedStatuses = append(failedStatuses, st)
			lbl := fetchResultLabel(res)
			msg := mapString(res, "message")
			if msg != "" {
				warnings = append(warnings, fmt.Sprintf("%s: %s — %s", lbl, st, msg))
			} else {
				warnings = append(warnings, fmt.Sprintf("%s: %s", lbl, st))
			}
		}
		collectFetchResultArtifacts(exec, res, &artifacts, seen)
	}

	total := len(results)
	failedCount := total - successCount
	metadata := map[string]any{
		"results":   results,
		"total":     total,
		"succeeded": successCount,
		"failed":    failedCount,
	}
	if req.OutputDir != "" {
		metadata["output_dir"] = req.OutputDir
	}
	for k, v := range extraMeta {
		metadata[k] = v
	}

	done := map[string]any{
		"total":     total,
		"succeeded": successCount,
		"failed":    failedCount,
	}

	if total == 0 {
		errInfo := &ErrorInfo{
			Code:    ErrProviderError,
			Message: "paperforge-fetch returned no results",
			Stage:   stage,
		}
		exec.Emit(stage, EventFailed, done)
		return exec.Finish(StatusFailed, artifacts, nil, warnings, errInfo, metadata)
	}
	if successCount == total {
		exec.Emit(stage, EventDone, done)
		return exec.Finish(StatusSucceeded, artifacts, nil, warnings, nil, metadata)
	}
	if successCount > 0 {
		exec.Emit(stage, EventDone, done)
		return exec.Finish(StatusPartial, artifacts, nil, warnings, nil, metadata)
	}

	first := results[0]
	firstStatus := ""
	if len(failedStatuses) > 0 {
		firstStatus = failedStatuses[0]
	}
	errInfo := mapFetchFailureError(first, firstStatus, stage)
	exec.Emit(stage, EventFailed, done)
	return exec.Finish(StatusFailed, artifacts, nil, warnings, errInfo, metadata)
}

func fetchResultLabel(res map[string]any) string {
	for _, k := range []string{"doi", "pmid", "pmcid", "arxiv_id", "input"} {
		if v := mapString(res, k); v != "" {
			return v
		}
	}
	return "paper"
}

func mapFetchFailureError(res map[string]any, status, stage string) *ErrorInfo {
	code := ErrProviderError
	switch status {
	case "NOT_ENTITLED":
		code = ErrNotEntitled
	case "NEEDS_LOGIN", "MANUAL_REQUIRED", "MANUAL_TIMEOUT", "CHALLENGE":
		code = ErrManualRequired
	case "NO_OA_VERSION":
		code = ErrNoOAVersion
	case "BLOCKED_BY_HOST":
		code = ErrBlockedByHost
	case "RATE_LIMITED":
		code = ErrRateLimited
	case "TIMEOUT":
		code = ErrTimeout
	case "NETWORK_ERROR":
		code = ErrNetworkError
	case "VERIFY_REJECTED":
		code = ErrVerificationFailed
	case "UNSUPPORTED":
		code = ErrUnsupported
	}
	retryable := code == ErrBlockedByHost || code == ErrRateLimited || code == ErrTimeout || code == ErrNetworkError
	msg := mapString(res, "message")
	if msg == "" {
		msg = fmt.Sprintf("fetch failed with status %s", status)
	}
	details := map[string]any{}
	for _, k := range []string{
		"doi", "pmid", "pmcid", "arxiv_id", "input", "status", "source",
		"next_action", "manual_action", "manual_download", "telemetry",
		"source_failures", "attempts", "agent_hint",
	} {
		if val, exists := res[k]; exists {
			details[k] = val
		}
	}
	errInfo := &ErrorInfo{
		Code:      code,
		Message:   RedactSecretText(msg),
		Stage:     stage,
		Retryable: retryable,
		Details:   details,
	}
	if md := mapObject(res, "manual_download"); md != nil {
		if summary := mapString(md, "summary"); summary != "" {
			errInfo.Remediation = summary
		}
	}
	return errInfo
}

func fetchFormatRoleAndMedia(format string) (role, mediaType string) {
	switch strings.ToLower(format) {
	case "pdf":
		return RoleSourcePDF, "application/pdf"
	case "jats_xml", "xml":
		return RoleSourceDocument, "application/xml"
	case "html":
		return RoleSourceDocument, "text/html"
	default:
		return RoleSourceDocument, defaultArtifactMediaType
	}
}

func artifactWithHint(
	exec *ExecutionContext,
	role, path, mediaType string,
	raw map[string]any,
	meta map[string]any,
) (Artifact, bool, error) {
	if !isRegularFile(path) {
		return Artifact{}, false, nil
	}
	rawBytes, hasRawBytes := mapUint64(raw, "bytes")
	rawSHA := mapString(raw, "sha256")
	if hasRawBytes || rawSHA != "" {
		info, err := os.Stat(path)
		if err != nil {
			return Artifact{}, false, err
		}
		absPath, err := filepath.Abs(path)
		if err != nil {
			absPath = path
		}
		sz := uint64(info.Size())
		if hasRawBytes {
			sz = rawBytes
		}
		sha := rawSHA
		if sha == "" && (exec == nil || !exec.Opts.SkipArtifactHash) {
			if digest, err := sha256File(absPath); err == nil {
				sha = digest
			}
		}
		return Artifact{
			Role:      role,
			Path:      absPath,
			MediaType: mediaType,
			Bytes:     &sz,
			SHA256:    sha,
			Metadata:  meta,
		}, true, nil
	}
	art, err := exec.ArtifactForFile(role, path, mediaType, meta)
	if err != nil {
		return Artifact{}, false, err
	}
	return art, true, nil
}

func pushUniqueArtifact(artifacts *[]Artifact, seen map[string]bool, art Artifact) {
	key := art.Role + "\x00" + art.Path
	if seen[key] {
		return
	}
	seen[key] = true
	*artifacts = append(*artifacts, art)
}

func collectFetchResultArtifacts(exec *ExecutionContext, res map[string]any, artifacts *[]Artifact, seen map[string]bool) {
	if artObj := mapObject(res, "artifact"); artObj != nil {
		if path := mapString(artObj, "path"); path != "" {
			format := mapString(artObj, "format")
			if format == "" {
				format = "pdf"
			}
			role, mediaType := fetchFormatRoleAndMedia(format)
			meta := map[string]any{}
			for _, k := range []string{"format", "source", "verification"} {
				if val, exists := artObj[k]; exists {
					meta[k] = val
				}
			}
			if art, ok, err := artifactWithHint(exec, role, path, mediaType, artObj, meta); err == nil && ok {
				pushUniqueArtifact(artifacts, seen, art)
			}
		}
	}
	if fmtObj := mapObject(res, "format_info"); fmtObj != nil {
		for _, spec := range []struct{ key, role, media string }{
			{"synthesized_pdf_path", RoleGeneratedPDF, "application/pdf"},
			{"canonical_json_path", RoleCanonicalJSON, "application/json"},
			{"fulltext_md_path", RoleMarkdown, "text/markdown"},
		} {
			if path := mapString(fmtObj, spec.key); path != "" {
				if art, ok, err := artifactWithHint(exec, spec.role, path, spec.media, nil, nil); err == nil && ok {
					pushUniqueArtifact(artifacts, seen, art)
				}
			}
		}
		for _, path := range stringSliceFromAny(fmtObj["si_paths"]) {
			if art, ok, err := artifactWithHint(exec, RoleSupplementary, path, defaultArtifactMediaType, nil, nil); err == nil && ok {
				pushUniqueArtifact(artifacts, seen, art)
			}
		}
	}
}

func collectExportItemArtifacts(exec *ExecutionContext, item map[string]any, artifacts *[]Artifact, seen map[string]bool) {
	baseMeta := map[string]any{}
	for _, k := range []string{"key", "doi", "pmid", "pmcid", "arxiv_id", "title", "year"} {
		if val, exists := item[k]; exists {
			baseMeta[k] = val
		}
	}
	if path := mapString(item, "original_path"); path != "" {
		if art, ok, err := artifactWithHint(exec, RoleSourceDocument, path, defaultArtifactMediaType, item, cloneShallowMap(baseMeta)); err == nil && ok {
			pushUniqueArtifact(artifacts, seen, art)
		}
	}
	if path := mapString(item, "pdf_path"); path != "" {
		origin := mapString(item, "pdf_origin")
		role := RoleSourcePDF
		if strings.Contains(origin, "synthesized") {
			role = RoleGeneratedPDF
		}
		meta := cloneShallowMap(baseMeta)
		if val, exists := item["pdf_origin"]; exists {
			meta["pdf_origin"] = val
		}
		if val, exists := item["pdf_engine"]; exists {
			meta["pdf_engine"] = val
		}
		raw := cloneShallowMap(item)
		if sha, exists := item["pdf_sha256"]; exists {
			raw["sha256"] = sha
		}
		if art, ok, err := artifactWithHint(exec, role, path, "application/pdf", raw, meta); err == nil && ok {
			pushUniqueArtifact(artifacts, seen, art)
		}
	}
	for _, spec := range []struct{ key, role, media string }{
		{"canonical_json_path", RoleCanonicalJSON, "application/json"},
		{"fulltext_md_path", RoleMarkdown, "text/markdown"},
		{"blocks_raw_jsonl_path", RoleOCRPayload, "application/x-ndjson"},
	} {
		if path := mapString(item, spec.key); path != "" {
			if art, ok, err := artifactWithHint(exec, spec.role, path, spec.media, nil, cloneShallowMap(baseMeta)); err == nil && ok {
				pushUniqueArtifact(artifacts, seen, art)
			}
		}
	}
	for _, path := range stringSliceFromAny(item["supplementary_files"]) {
		if art, ok, err := artifactWithHint(exec, RoleSupplementary, path, defaultArtifactMediaType, nil, cloneShallowMap(baseMeta)); err == nil && ok {
			pushUniqueArtifact(artifacts, seen, art)
		}
	}
}

// ---------------------------------------------------------------------------
// 4. EmbedAdapter (paperforge-embed, Protocol 0.1.0)
// ---------------------------------------------------------------------------

var (
	embedOperations = []string{
		"embed.index",
		"embed.search",
		"embed.relations",
		"embed.models",
		"embed.doctor",
	}
	embedIndexOpts = []string{
		"db", "provider", "model_dir", "model", "base_url",
		"dim", "batch_size", "api_key", "progress",
	}
	embedSearchOpts = []string{
		"query", "db", "mode", "doc_id", "kind", "limit", "offset",
		"max_per_doc", "rewrite", "rerank", "provider", "model_dir",
		"model", "base_url", "dim", "batch_size", "api_key",
	}
	embedRelationsOpts = []string{"doc_id", "db", "limit"}
	embedModelsOpts    = []string{"model_dir", "no_hash"}
	embedDoctorOpts    = []string{"model_dir"}
)

// EmbedAdapter wraps the paperforge-embed CLI under Protocol 0.1.0.
type EmbedAdapter struct {
	bin string

	indexCancelOnce        sync.Once
	supportsIndexCancelArg bool
}

// NewEmbedAdapter creates a PaperForge-embed CLI adapter for binary bin.
func NewEmbedAdapter(bin string) *EmbedAdapter {
	return &EmbedAdapter{bin: bin}
}

func (a *EmbedAdapter) Name() string { return "embed" }

func (a *EmbedAdapter) Operations() []string {
	out := make([]string, len(embedOperations))
	copy(out, embedOperations)
	return out
}

func (a *EmbedAdapter) Capability(ctx context.Context) ToolCapability {
	return probeCLICapability(ctx, "embed", a.bin, embedOperations)
}

func (a *EmbedAdapter) supportsIndexCancelStdin(_ context.Context) bool {
	a.indexCancelOnce.Do(func() {
		a.supportsIndexCancelArg = probeHelpFlag(context.Background(), a.bin, "index", "--cancel-stdin")
	})
	return a.supportsIndexCancelArg
}

func resolveEmbedDB(req ToolRequest, operation, stage string) (string, *ErrorInfo) {
	if db, ok, ei := optString(req.Options, "db", stage); ei != nil {
		return "", ei
	} else if ok && strings.TrimSpace(db) != "" {
		return db, nil
	}
	if db, ok, ei := inputPath(req.Input, []string{"db"}, stage); ei != nil {
		return "", ei
	} else if ok {
		return db, nil
	}
	return "", invalidInputErr(stage, fmt.Sprintf("%s requires option `db` (or input.db)", operation))
}

func embedAPIKeyEnv(options map[string]any, stage string) (map[string]string, *ErrorInfo) {
	key, ok, ei := optString(options, "api_key", stage)
	if ei != nil {
		return nil, ei
	}
	if ok && key != "" {
		return map[string]string{"PAPERFORGE_EMBED_API_KEY": key}, nil
	}
	return nil, nil
}

func (a *EmbedAdapter) Run(ctx context.Context, req ToolRequest, exec *ExecutionContext) RunResult {
	switch req.Operation {
	case "embed.index":
		return a.runIndex(ctx, req, exec)
	case "embed.search":
		return a.runSearch(ctx, req, exec)
	case "embed.relations":
		return a.runRelations(ctx, req, exec)
	case "embed.models":
		return a.runModels(ctx, req, exec)
	case "embed.doctor":
		return a.runDoctor(ctx, req, exec)
	default:
		return exec.Finish(StatusFailed, nil, nil, nil, &ErrorInfo{
			Code:    ErrUnsupported,
			Message: fmt.Sprintf("unsupported operation %q for embed", req.Operation),
			Stage:   "embed",
		}, nil)
	}
}

func (a *EmbedAdapter) runIndex(ctx context.Context, req ToolRequest, exec *ExecutionContext) RunResult {
	if errInfo := rejectUnknownOptions(req.Options, embedIndexOpts, "embed.index", "index"); errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	inputJSONL, ok, errInfo := inputPath(req.Input, []string{"path", "input_path"}, "index")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	if !ok {
		return exec.Finish(StatusFailed, nil, nil, nil, invalidInputErr("index", "embed.index requires input.path"), nil)
	}
	dbPath, errInfo := resolveEmbedDB(req, "embed.index", "index")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	provider, _, errInfo := optString(req.Options, "provider", "index")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	progress := true
	if p, hasP, ei := optBool(req.Options, "progress", "index"); ei != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, ei, nil)
	} else if hasP {
		progress = p
	}
	extraEnv, errInfo := embedAPIKeyEnv(req.Options, "index")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}

	args := []string{"index", inputJSONL, "--db", dbPath, "--json", "--job-id", exec.JobID}
	if provider != "" {
		args = append(args, "--provider", provider)
	}
	for _, sf := range []struct{ opt, flag string }{
		{"model_dir", "--model-dir"},
		{"model", "--model"},
		{"base_url", "--base-url"},
	} {
		if v, ok, ei := optString(req.Options, sf.opt, "index"); ei != nil {
			return exec.Finish(StatusFailed, nil, nil, nil, ei, nil)
		} else if ok && v != "" {
			args = append(args, sf.flag, v)
		}
	}
	for _, uf := range []struct{ opt, flag string }{
		{"dim", "--dim"},
		{"batch_size", "--batch-size"},
	} {
		if v, ok, ei := optUint64(req.Options, uf.opt, "index"); ei != nil {
			return exec.Finish(StatusFailed, nil, nil, nil, ei, nil)
		} else if ok {
			args = append(args, uf.flag, strconv.FormatUint(v, 10))
		}
	}
	if progress {
		args = append(args, "--progress")
	}
	supportsCancel := a.supportsIndexCancelStdin(ctx)
	if supportsCancel {
		args = append(args, "--cancel-stdin")
	}

	if st, cerr := checkContextCancelled(ctx, "embed.index", "index"); cerr != nil {
		return exec.Finish(st, nil, nil, nil, cerr, nil)
	}
	started := map[string]any{
		"operation":  "embed.index",
		"input_path": inputJSONL,
		"db":         dbPath,
	}
	if provider != "" {
		started["provider"] = provider
	}
	exec.Emit("index", EventStarted, started)

	var stdoutLines []string
	out, startErr := runProcess(ctx, a.bin, args, processRunOpts{
		Env:         exec.MergedEnv(extraEnv),
		Cwd:         exec.Opts.Cwd,
		CancelStdin: supportsCancel,
		OnStdout: func(line string) {
			if trimmed := strings.TrimSpace(line); trimmed != "" {
				stdoutLines = append(stdoutLines, trimmed)
			}
		},
		OnStderr: func(line string) {
			forwardEmbedProgressEvent(line, exec)
		},
	})
	if startErr != nil {
		st, ei := classifyStartError(startErr, "index")
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}
	res := finishEmbedResult("embed.index", out, strings.Join(stdoutLines, "\n"), exec, "index")
	if res.Status == StatusSucceeded {
		exec.Emit("index", EventDone, map[string]any{"artifacts": len(res.Artifacts)})
	} else if res.Status == StatusCancelled {
		exec.Emit("index", EventCancelled, map[string]any{"status": StatusCancelled})
	}
	return res
}

func (a *EmbedAdapter) runSearch(ctx context.Context, req ToolRequest, exec *ExecutionContext) RunResult {
	if errInfo := rejectUnknownOptions(req.Options, embedSearchOpts, "embed.search", "search"); errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	query, hasQ, errInfo := optString(req.Options, "query", "search")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	if !hasQ || strings.TrimSpace(query) == "" {
		query, _, errInfo = inputString(req.Input, "query", "search")
		if errInfo != nil {
			return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
		}
	}
	if strings.TrimSpace(query) == "" {
		return exec.Finish(StatusFailed, nil, nil, nil, invalidInputErr("search", "embed.search requires query"), nil)
	}
	dbPath, errInfo := resolveEmbedDB(req, "embed.search", "search")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	extraEnv, errInfo := embedAPIKeyEnv(req.Options, "search")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}

	args := []string{"search", query, "--db", dbPath, "--json", "--job-id", exec.JobID}
	for _, sf := range []struct{ opt, flag string }{
		{"mode", "--mode"},
		{"doc_id", "--doc-id"},
		{"kind", "--kind"},
		{"provider", "--provider"},
		{"model_dir", "--model-dir"},
		{"model", "--model"},
		{"base_url", "--base-url"},
	} {
		if v, ok, ei := optString(req.Options, sf.opt, "search"); ei != nil {
			return exec.Finish(StatusFailed, nil, nil, nil, ei, nil)
		} else if ok && v != "" {
			args = append(args, sf.flag, v)
		}
	}
	for _, uf := range []struct{ opt, flag string }{
		{"limit", "--limit"},
		{"offset", "--offset"},
		{"max_per_doc", "--max-per-doc"},
		{"dim", "--dim"},
		{"batch_size", "--batch-size"},
	} {
		if v, ok, ei := optUint64(req.Options, uf.opt, "search"); ei != nil {
			return exec.Finish(StatusFailed, nil, nil, nil, ei, nil)
		} else if ok {
			args = append(args, uf.flag, strconv.FormatUint(v, 10))
		}
	}
	for _, bf := range []struct{ opt, flag string }{
		{"rewrite", "--rewrite"},
		{"rerank", "--rerank"},
	} {
		if v, _, ei := optBool(req.Options, bf.opt, "search"); ei != nil {
			return exec.Finish(StatusFailed, nil, nil, nil, ei, nil)
		} else if v {
			args = append(args, bf.flag)
		}
	}

	if st, cerr := checkContextCancelled(ctx, "embed.search", "search"); cerr != nil {
		return exec.Finish(st, nil, nil, nil, cerr, nil)
	}
	exec.Emit("search", EventStarted, map[string]any{"operation": "embed.search", "query": query})

	out, stdout, startErr := runCapture(ctx, a.bin, args, processRunOpts{
		Env: exec.MergedEnv(extraEnv),
		Cwd: exec.Opts.Cwd,
	})
	if startErr != nil {
		st, ei := classifyStartError(startErr, "search")
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}
	res := finishEmbedResult("embed.search", out, stdout, exec, "search")
	if res.Status == StatusSucceeded {
		done := map[string]any{}
		if hc, exists := res.Metrics["hit_count"]; exists {
			done["hit_count"] = hc
		}
		exec.Emit("search", EventDone, done)
	}
	return res
}

func (a *EmbedAdapter) runRelations(ctx context.Context, req ToolRequest, exec *ExecutionContext) RunResult {
	if errInfo := rejectUnknownOptions(req.Options, embedRelationsOpts, "embed.relations", "relations"); errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	docID, hasID, errInfo := optString(req.Options, "doc_id", "relations")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	if !hasID || strings.TrimSpace(docID) == "" {
		docID, _, errInfo = inputString(req.Input, "doc_id", "relations")
		if errInfo != nil {
			return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
		}
	}
	if strings.TrimSpace(docID) == "" {
		return exec.Finish(StatusFailed, nil, nil, nil, invalidInputErr("relations", "embed.relations requires doc_id"), nil)
	}
	dbPath, errInfo := resolveEmbedDB(req, "embed.relations", "relations")
	if errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}

	args := []string{"relations", docID, "--db", dbPath, "--json", "--job-id", exec.JobID}
	if limit, ok, ei := optUint64(req.Options, "limit", "relations"); ei != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, ei, nil)
	} else if ok {
		args = append(args, "--limit", strconv.FormatUint(limit, 10))
	}

	if st, cerr := checkContextCancelled(ctx, "embed.relations", "relations"); cerr != nil {
		return exec.Finish(st, nil, nil, nil, cerr, nil)
	}
	out, stdout, startErr := runCapture(ctx, a.bin, args, processRunOpts{
		Env: exec.MergedEnv(nil),
		Cwd: exec.Opts.Cwd,
	})
	if startErr != nil {
		st, ei := classifyStartError(startErr, "relations")
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}
	return finishEmbedResult("embed.relations", out, stdout, exec, "relations")
}

func (a *EmbedAdapter) runModels(ctx context.Context, req ToolRequest, exec *ExecutionContext) RunResult {
	if errInfo := rejectUnknownOptions(req.Options, embedModelsOpts, "embed.models", "models"); errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	args := []string{"models", "--json", "--job-id", exec.JobID}
	if v, ok, ei := optString(req.Options, "model_dir", "models"); ei != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, ei, nil)
	} else if ok && v != "" {
		args = append(args, "--model-dir", v)
	}
	if noHash, _, ei := optBool(req.Options, "no_hash", "models"); ei != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, ei, nil)
	} else if noHash {
		args = append(args, "--no-hash")
	}
	if st, cerr := checkContextCancelled(ctx, "embed.models", "models"); cerr != nil {
		return exec.Finish(st, nil, nil, nil, cerr, nil)
	}
	out, stdout, startErr := runCapture(ctx, a.bin, args, processRunOpts{
		Env: exec.MergedEnv(nil),
		Cwd: exec.Opts.Cwd,
	})
	if startErr != nil {
		st, ei := classifyStartError(startErr, "models")
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}
	return finishEmbedResult("embed.models", out, stdout, exec, "models")
}

func (a *EmbedAdapter) runDoctor(ctx context.Context, req ToolRequest, exec *ExecutionContext) RunResult {
	if errInfo := rejectUnknownOptions(req.Options, embedDoctorOpts, "embed.doctor", "doctor"); errInfo != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, errInfo, nil)
	}
	args := []string{"doctor", "--json", "--job-id", exec.JobID}
	if v, ok, ei := optString(req.Options, "model_dir", "doctor"); ei != nil {
		return exec.Finish(StatusFailed, nil, nil, nil, ei, nil)
	} else if ok && v != "" {
		args = append(args, "--model-dir", v)
	}
	if st, cerr := checkContextCancelled(ctx, "embed.doctor", "doctor"); cerr != nil {
		return exec.Finish(st, nil, nil, nil, cerr, nil)
	}
	out, stdout, startErr := runCapture(ctx, a.bin, args, processRunOpts{
		Env: exec.MergedEnv(nil),
		Cwd: exec.Opts.Cwd,
	})
	if startErr != nil {
		st, ei := classifyStartError(startErr, "doctor")
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}
	return finishEmbedResult("embed.doctor", out, stdout, exec, "doctor")
}

func forwardEmbedProgressEvent(line string, exec *ExecutionContext) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || !strings.HasPrefix(trimmed, "{") {
		return
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil || obj == nil {
		return
	}
	stage := mapString(obj, "stage")
	state := mapString(obj, "state")
	if stage == "" || state == "" {
		return
	}
	payload := map[string]any{}
	if p := mapObject(obj, "payload"); p != nil {
		payload = cloneShallowMap(p)
	}
	if evName := mapString(obj, "event"); evName != "" {
		if _, exists := payload["event"]; !exists {
			payload["event"] = evName
		}
	}
	switch state {
	case EventStarted, EventProgress, EventDone, EventFailed, EventCancelled:
	default:
		state = EventProgress
	}
	exec.Emit(stage, state, payload)
}

func finishEmbedResult(operation string, out processOutput, stdout string, exec *ExecutionContext, stage string) RunResult {
	if out.TimedOut {
		return exec.Finish(StatusFailed, nil, nil, nil, &ErrorInfo{
			Code:      ErrTimeout,
			Message:   fmt.Sprintf("%s timed out", operation),
			Stage:     stage,
			Retryable: true,
		}, nil)
	}
	if out.Cancelled || (out.HasExitCode && out.ExitCode == exitCodeCancelled) {
		return exec.Finish(StatusCancelled, nil, nil, nil, &ErrorInfo{
			Code:    ErrCancelled,
			Message: fmt.Sprintf("%s cancelled", operation),
			Stage:   operation,
		}, nil)
	}

	var envelope map[string]any
	trimmed := strings.TrimSpace(stdout)
	if trimmed != "" {
		lines := strings.Split(trimmed, "\n")
		for i := len(lines) - 1; i >= 0; i-- {
			var obj map[string]any
			if json.Unmarshal([]byte(strings.TrimSpace(lines[i])), &obj) == nil && obj != nil {
				envelope = obj
				break
			}
		}
	}

	if envelope != nil {
		status := mapString(envelope, "status")
		if status == "" {
			if out.HasExitCode && out.ExitCode == 0 {
				status = StatusSucceeded
			} else {
				status = StatusFailed
			}
		}
		if (!out.HasExitCode || out.ExitCode != 0) && status == StatusSucceeded {
			st, ei := classifyProcessFailure(operation, out, stage)
			return exec.Finish(st, nil, nil, nil, ei, nil)
		}
		metrics := mapObject(envelope, "metrics")
		metadata := mapObject(envelope, "metadata")
		warnings := stringSliceFromAny(envelope["warnings"])
		artifacts := parseEmbedArtifacts(exec, envelope["artifacts"])
		var errInfo *ErrorInfo
		if errObj := mapObject(envelope, "error"); errObj != nil {
			errInfo = parseProtocolErrorInfo(errObj)
		}
		return exec.Finish(status, artifacts, metrics, warnings, errInfo, metadata)
	}

	if !out.HasExitCode || out.ExitCode != 0 {
		st, ei := classifyProcessFailure(operation, out, stage)
		return exec.Finish(st, nil, nil, nil, ei, nil)
	}
	return exec.Finish(StatusFailed, nil, nil, nil, internalErr(stage, fmt.Sprintf("%s returned invalid or empty JSON envelope", operation)), nil)
}

func parseEmbedArtifacts(exec *ExecutionContext, raw any) []Artifact {
	items, ok := raw.([]any)
	if !ok {
		return []Artifact{}
	}
	out := make([]Artifact, 0, len(items))
	for _, item := range items {
		obj, ok := item.(map[string]any)
		if !ok {
			continue
		}
		role := mapString(obj, "role")
		rawPath := mapString(obj, "path")
		if role == "" || rawPath == "" {
			continue
		}
		mediaType := mapString(obj, "media_type")
		if mediaType == "" {
			mediaType = defaultArtifactMediaType
		}
		meta := mapObject(obj, "metadata")
		if isRegularFile(rawPath) {
			if art, okArt, err := artifactWithHint(exec, role, rawPath, mediaType, obj, meta); err == nil && okArt {
				out = append(out, art)
				continue
			}
		}
		art := Artifact{
			Role:      role,
			Path:      rawPath,
			MediaType: mediaType,
			SHA256:    mapString(obj, "sha256"),
			Metadata:  meta,
		}
		if b, hasB := mapUint64(obj, "bytes"); hasB {
			art.Bytes = &b
		}
		out = append(out, art)
	}
	return out
}

func parseProtocolErrorInfo(obj map[string]any) *ErrorInfo {
	code := mapString(obj, "code")
	if code == "" {
		return nil
	}
	retryable, _ := mapBool(obj, "retryable")
	return &ErrorInfo{
		Code:        code,
		Message:     RedactSecretText(mapString(obj, "message")),
		Stage:       mapString(obj, "stage"),
		Retryable:   retryable,
		Remediation: mapString(obj, "remediation"),
		Details:     mapObject(obj, "details"),
	}
}
