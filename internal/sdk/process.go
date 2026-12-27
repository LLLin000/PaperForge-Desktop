package sdk

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const (
	probeTimeout       = 5 * time.Second
	cancelGracePeriod  = 3 * time.Second
	postKillWait       = 2 * time.Second
	postExitDrainQuiet = 500 * time.Millisecond
	stderrTailLines    = 200
	maxStderrLineBytes = 8192
	maxErrStderrChars  = 4000
	exitCodeCancelled  = 130
)

var secretTempCounter atomic.Uint64

type notInstalledError struct {
	program string
	err     error
}

func (e *notInstalledError) Error() string {
	if e.err != nil {
		return fmt.Sprintf("tool executable not found: %s (%v)", e.program, e.err)
	}
	return fmt.Sprintf("tool executable not found: %s", e.program)
}

func (e *notInstalledError) Unwrap() error { return e.err }

type processRunOpts struct {
	Env         []string
	Cwd         string
	CancelStdin bool
	OnStdout    func(line string)
	OnStderr    func(line string)
}

type processOutput struct {
	ExitCode    int
	HasExitCode bool
	Stderr      string
	Cancelled   bool
	TimedOut    bool
}

func runProcess(ctx context.Context, bin string, args []string, opts processRunOpts) (processOutput, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return processOutput{TimedOut: true}, nil
		}
		return processOutput{Cancelled: true}, nil
	}

	cmd := exec.Command(bin, args...)
	configureProcess(cmd)
	if len(opts.Env) > 0 {
		cmd.Env = opts.Env
	}
	if opts.Cwd != "" {
		cmd.Dir = opts.Cwd
	}

	rOut, wOut, err := os.Pipe()
	if err != nil {
		return processOutput{}, err
	}
	rErr, wErr, err := os.Pipe()
	if err != nil {
		_ = rOut.Close()
		_ = wOut.Close()
		return processOutput{}, err
	}
	var rIn, wIn *os.File
	if opts.CancelStdin {
		rIn, wIn, err = os.Pipe()
		if err != nil {
			_ = rOut.Close()
			_ = wOut.Close()
			_ = rErr.Close()
			_ = wErr.Close()
			return processOutput{}, err
		}
		cmd.Stdin = rIn
	}
	cmd.Stdout = wOut
	cmd.Stderr = wErr

	if err := cmd.Start(); err != nil {
		_ = rOut.Close()
		_ = wOut.Close()
		_ = rErr.Close()
		_ = wErr.Close()
		if rIn != nil {
			_ = rIn.Close()
		}
		if wIn != nil {
			_ = wIn.Close()
		}
		if errors.Is(err, exec.ErrNotFound) || os.IsNotExist(err) {
			return processOutput{}, &notInstalledError{program: bin, err: err}
		}
		return processOutput{}, err
	}

	// Close child-owned pipe ends immediately in the parent so EOF propagates cleanly.
	_ = wOut.Close()
	_ = wErr.Close()
	if rIn != nil {
		_ = rIn.Close()
	}

	var stdinMu sync.Mutex
	closeStdin := func() {
		stdinMu.Lock()
		defer stdinMu.Unlock()
		if wIn != nil {
			_ = wIn.Close()
			wIn = nil
		}
	}
	sendCancelStdin := func() {
		stdinMu.Lock()
		defer stdinMu.Unlock()
		if wIn != nil {
			_, _ = wIn.WriteString("cancel\n")
			_ = wIn.Close()
			wIn = nil
		}
	}
	defer closeStdin()

	var lastActivity atomic.Int64
	lastActivity.Store(time.Now().UnixNano())

	var stderrRing []string
	var stderrMu sync.Mutex
	pushStderr := func(line string) {
		truncated := truncateUTF8Bytes(line, maxStderrLineBytes)
		stderrMu.Lock()
		if len(stderrRing) >= stderrTailLines {
			copy(stderrRing, stderrRing[1:])
			stderrRing[len(stderrRing)-1] = truncated
		} else {
			stderrRing = append(stderrRing, truncated)
		}
		stderrMu.Unlock()
	}

	var readersWG sync.WaitGroup
	readersWG.Add(2)
	go func() {
		defer readersWG.Done()
		streamLines(rOut, func(line string) {
			lastActivity.Store(time.Now().UnixNano())
			if opts.OnStdout != nil {
				opts.OnStdout(line)
			}
		})
	}()
	go func() {
		defer readersWG.Done()
		streamLines(rErr, func(line string) {
			lastActivity.Store(time.Now().UnixNano())
			if opts.OnStderr != nil {
				opts.OnStderr(line)
			}
			pushStderr(line)
		})
	}()

	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	var waitErr error
	var waited bool
	var cancelled bool
	var timedOut bool

	select {
	case waitErr = <-waitCh:
		waited = true
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			timedOut = true
			closeStdin()
			killProcessTree(cmd)
		} else {
			cancelled = true
			if opts.CancelStdin {
				sendCancelStdin()
				grace := time.NewTimer(cancelGracePeriod)
				select {
				case waitErr = <-waitCh:
					waited = true
				case <-grace.C:
					killProcessTree(cmd)
				}
				grace.Stop()
			} else {
				closeStdin()
				killProcessTree(cmd)
			}
		}
		if !waited {
			reap := time.NewTimer(postKillWait)
			select {
			case waitErr = <-waitCh:
				waited = true
			case <-reap.C:
				killProcessTree(cmd)
			}
			reap.Stop()
		}
	}

	closeStdin()

	// Drain remaining buffered stdout/stderr lines without hanging if a grandchild
	// inherited the pipes.
	readersDone := make(chan struct{})
	go func() {
		readersWG.Wait()
		close(readersDone)
	}()

	exitTime := time.Now().UnixNano()
	if lastActivity.Load() < exitTime {
		lastActivity.Store(exitTime)
	}

	drainTicker := time.NewTicker(25 * time.Millisecond)
	defer drainTicker.Stop()
drainLoop:
	for {
		select {
		case <-readersDone:
			break drainLoop
		case <-drainTicker.C:
			quietFor := time.Since(time.Unix(0, lastActivity.Load()))
			if quietFor >= postExitDrainQuiet {
				_ = rOut.Close()
				_ = rErr.Close()
				<-readersDone
				break drainLoop
			}
		}
	}
	_ = rOut.Close()
	_ = rErr.Close()

	stderrMu.Lock()
	stderrText := strings.Join(stderrRing, "\n")
	stderrMu.Unlock()

	out := processOutput{
		Stderr:    stderrText,
		Cancelled: cancelled,
		TimedOut:  timedOut,
	}
	if waited {
		if waitErr == nil {
			out.ExitCode = 0
			out.HasExitCode = true
		} else {
			var exitErr *exec.ExitError
			if errors.As(waitErr, &exitErr) {
				out.ExitCode = exitErr.ExitCode()
				out.HasExitCode = true
			}
		}
	}
	return out, nil
}

func runCapture(ctx context.Context, bin string, args []string, opts processRunOpts) (processOutput, string, error) {
	var lines []string
	origStdout := opts.OnStdout
	opts.OnStdout = func(line string) {
		lines = append(lines, line)
		if origStdout != nil {
			origStdout(line)
		}
	}
	out, err := runProcess(ctx, bin, args, opts)
	return out, strings.Join(lines, "\n"), err
}

func streamLines(r io.Reader, onLine func(string)) {
	br := bufio.NewReaderSize(r, 64*1024)
	for {
		chunk, err := br.ReadBytes('\n')
		if len(chunk) > 0 {
			for len(chunk) > 0 && (chunk[len(chunk)-1] == '\n' || chunk[len(chunk)-1] == '\r') {
				chunk = chunk[:len(chunk)-1]
			}
			onLine(string(chunk))
		}
		if err != nil {
			return
		}
	}
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

func tailUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

// probeToolVersion runs `<bin> --version` with a bounded 5s timeout and parses
// the reported tool version.
func probeToolVersion(ctx context.Context, bin string) (version string, versionOutput string, available bool, reason string) {
	if strings.TrimSpace(bin) == "" {
		return "", "", false, "executable path is empty"
	}
	pCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()

	out, stdoutRaw, err := runCapture(pCtx, bin, []string{"--version"}, processRunOpts{})
	if err != nil {
		return "", "", false, err.Error()
	}
	if out.TimedOut {
		return "", "", false, fmt.Sprintf("version probe timed out after %ds", int(probeTimeout.Seconds()))
	}
	stdout := strings.TrimSpace(stdoutRaw)
	stderr := strings.TrimSpace(out.Stderr)
	text := stdout
	if text == "" {
		text = stderr
	}
	if !out.HasExitCode || out.ExitCode != 0 {
		msg := text
		if msg == "" {
			msg = fmt.Sprintf("version probe exited with code %d", out.ExitCode)
		}
		return "", text, false, msg
	}
	return parseVersionString(text), text, true, ""
}

func parseVersionString(text string) string {
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		for i := len(fields) - 1; i >= 0; i-- {
			tok := fields[i]
			if isVersionToken(tok) {
				return strings.TrimPrefix(tok, "v")
			}
		}
	}
	return "unknown"
}

func isVersionToken(tok string) bool {
	if tok == "" {
		return false
	}
	hasDigit := false
	for i := 0; i < len(tok); i++ {
		c := tok[i]
		if c >= '0' && c <= '9' {
			hasDigit = true
			continue
		}
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '.' || c == '-' || c == '_' || c == '+' {
			continue
		}
		return false
	}
	return hasDigit
}

// probeHelpFlag lazily checks whether `<bin> [subcmd] --help` advertises flag.
func probeHelpFlag(ctx context.Context, bin, subcmd, flag string) bool {
	if strings.TrimSpace(bin) == "" || strings.TrimSpace(flag) == "" {
		return false
	}
	pCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()

	args := []string{"--help"}
	if strings.TrimSpace(subcmd) != "" {
		args = []string{subcmd, "--help"}
	}
	out, stdout, err := runCapture(pCtx, bin, args, processRunOpts{})
	if err != nil || out.TimedOut {
		return false
	}
	combined := strings.ToLower(stdout + "\n" + out.Stderr)
	return strings.Contains(combined, strings.ToLower(flag))
}

// writeSecretConfigFile writes obj as a JSON file with 0o600 permissions so
// sensitive credentials never appear in argv. The returned cleanup func removes
// the temporary file and should always be deferred by the caller.
func writeSecretConfigFile(prefix, jobID string, obj map[string]any, fallbackDir string) (string, func(), error) {
	payload, err := json.Marshal(obj)
	if err != nil {
		return "", func() {}, err
	}

	var safeID strings.Builder
	for i := 0; i < len(jobID); i++ {
		c := jobID[i]
		if isASCIIAlphaNum(c) || c == '-' || c == '_' {
			safeID.WriteByte(c)
		}
	}
	idPart := safeID.String()
	if idPart == "" {
		idPart = "job"
	}
	seq := secretTempCounter.Add(1)
	fileName := fmt.Sprintf("paperforge-sdk-%s-%d-%s-%d-%d.json",
		prefix, os.Getpid(), idPart, seq, time.Now().UnixNano())

	dirs := []string{os.TempDir()}
	if fallbackDir != "" {
		if info, statErr := os.Stat(fallbackDir); statErr == nil && info.IsDir() {
			if filepath.Clean(fallbackDir) != filepath.Clean(dirs[0]) {
				dirs = append(dirs, fallbackDir)
			}
		}
	}

	var lastErr error
	for _, dir := range dirs {
		path := filepath.Join(dir, fileName)
		f, openErr := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if openErr != nil {
			lastErr = openErr
			if os.IsPermission(openErr) {
				continue
			}
			return "", func() {}, fmt.Errorf("create secret temp file %s: %w", path, openErr)
		}
		if _, werr := f.Write(payload); werr != nil {
			_ = f.Close()
			_ = os.Remove(path)
			return "", func() {}, fmt.Errorf("write secret temp file %s: %w", path, werr)
		}
		if cerr := f.Close(); cerr != nil {
			_ = os.Remove(path)
			return "", func() {}, fmt.Errorf("close secret temp file %s: %w", path, cerr)
		}
		cleanup := func() {
			_ = os.Remove(path)
		}
		return path, cleanup, nil
	}
	return "", func() {}, fmt.Errorf("create secret temp file: %w", lastErr)
}

func lastNonEmptyLine(text string) string {
	lines := strings.Split(text, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// classifyProcessFailure maps process exit status, cancellation, timeout, and
// stderr diagnostics onto Protocol 0.1.0 status + ErrorInfo with secret redaction.
func classifyProcessFailure(operation string, out processOutput, stage string) (string, *ErrorInfo) {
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

	detail := lastNonEmptyLine(out.Stderr)
	if detail == "" {
		if out.HasExitCode {
			detail = fmt.Sprintf("%s exited with code %d", operation, out.ExitCode)
		} else {
			detail = fmt.Sprintf("%s exited abnormally", operation)
		}
	}

	combined := strings.ToLower(detail + "\n" + out.Stderr)
	code := ErrProviderError
	retryable := false

	switch {
	case strings.Contains(combined, "invalid input") || strings.Contains(combined, "not a readable pdf"):
		code = ErrInvalidInput
	case strings.Contains(combined, "rate limited") || strings.Contains(combined, "http 429"):
		code = ErrRateLimited
		retryable = true
	case strings.Contains(combined, "manual action") || strings.Contains(combined, "manual_required"):
		code = ErrManualRequired
	case strings.Contains(combined, "blocked_by_host") ||
		(strings.Contains(combined, "host ") && strings.Contains(combined, " blocked for ")):
		code = ErrBlockedByHost
		retryable = true
	case strings.Contains(combined, "timeout") ||
		strings.Contains(combined, "timed out") ||
		strings.Contains(combined, "http 408") ||
		strings.Contains(combined, "http 504"):
		code = ErrTimeout
		retryable = true
	case strings.Contains(combined, "auth error") ||
		strings.Contains(combined, "http 401") ||
		strings.Contains(combined, "http 403") ||
		strings.Contains(combined, "requires a token") ||
		strings.Contains(combined, "api key is missing"):
		code = ErrAuthMissing
	case strings.Contains(combined, "config error") || strings.Contains(combined, "invalid config"):
		code = ErrConfigError
	case strings.Contains(combined, "permission denied"):
		code = ErrPermissionDenied
	case strings.Contains(combined, "network error") ||
		strings.Contains(combined, "http error") ||
		strings.Contains(combined, "connection refused") ||
		strings.Contains(combined, "http 500") ||
		strings.Contains(combined, "http 502") ||
		strings.Contains(combined, "http 503") ||
		strings.Contains(combined, "http 529"):
		code = ErrNetworkError
		retryable = true
	case strings.Contains(combined, "verification failed") ||
		strings.Contains(combined, "verify_rejected") ||
		strings.Contains(combined, "consistency check failed") ||
		strings.Contains(combined, "inconsistent bundle"):
		code = ErrVerificationFailed
	case strings.Contains(combined, "not entitled") || strings.Contains(combined, "not_entitled"):
		code = ErrNotEntitled
	case strings.Contains(combined, "no module named") || strings.Contains(combined, "modulenotfounderror"):
		code = ErrNotInstalled
	case strings.Contains(combined, "no suitable font") || strings.Contains(combined, "pdf file not found"):
		code = ErrNotFound
	}

	details := map[string]any{}
	if out.HasExitCode {
		details["returncode"] = out.ExitCode
	}
	if out.Stderr != "" {
		redactedStderr := RedactSecretText(out.Stderr)
		details["stderr"] = tailUTF8Bytes(redactedStderr, maxErrStderrChars)
	}
	errInfo := &ErrorInfo{
		Code:      code,
		Message:   RedactSecretText(detail),
		Stage:     stage,
		Retryable: retryable,
		Details:   details,
	}
	switch code {
	case ErrAuthMissing:
		errInfo.Remediation = "Inspect the tool's session/auth configuration."
	case ErrNotInstalled:
		errInfo.Remediation = "Install the missing tool or configure its executable path."
	}
	return StatusFailed, errInfo
}

func classifyStartError(err error, stage string) (string, *ErrorInfo) {
	var ni *notInstalledError
	if errors.As(err, &ni) {
		return StatusFailed, &ErrorInfo{
			Code:        ErrNotInstalled,
			Message:     ni.Error(),
			Stage:       stage,
			Remediation: "Install the tool or configure its executable path.",
		}
	}
	if os.IsPermission(err) {
		return StatusFailed, &ErrorInfo{
			Code:    ErrPermissionDenied,
			Message: err.Error(),
			Stage:   stage,
		}
	}
	return StatusFailed, &ErrorInfo{
		Code:    ErrInternal,
		Message: err.Error(),
		Stage:   stage,
	}
}
