package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// DaemonEnvelope is the exact outer wire response returned by paperforge-daemon v2.1.13.
// Note: argv-mode responses omit `ok`; always gate success on ExitCode == 0 (and Ok when set).
type DaemonEnvelope struct {
	ID       any    `json:"id,omitempty"`
	Ok       *bool  `json:"ok,omitempty"`
	ExitCode int    `json:"exit_code"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	TraceID  string `json:"trace_id,omitempty"`
}

// Succeeded reports whether the daemon envelope represents a successful invocation.
func (e DaemonEnvelope) Succeeded() bool {
	if e.ExitCode != 0 {
		return false
	}
	if e.Ok != nil && !*e.Ok {
		return false
	}
	return true
}

// PFResult is the canonical inner JSON payload encoded inside DaemonEnvelope.Stdout
// by `native.*`, `org.*`, `kernel.*`, and `--json` CLI subcommands.
type PFResult struct {
	Ok       bool            `json:"ok"`
	Command  string          `json:"command"`
	Version  string          `json:"version"`
	Data     json.RawMessage `json:"data"`
	Error    *PFError        `json:"error"`
	Warnings []string        `json:"warnings,omitempty"`
}

// PFError is the structured error inside PFResult.
type PFError struct {
	Code        string   `json:"code"`
	Message     string   `json:"message"`
	Details     any      `json:"details,omitempty"`
	Suggestions []string `json:"suggestions,omitempty"`
}

func (e *PFError) Error() string {
	if e == nil {
		return ""
	}
	if e.Code != "" {
		return fmt.Sprintf("%s: %s", e.Code, e.Message)
	}
	return e.Message
}

// DaemonPushEvent represents an unsolicited push or stream frame emitted on stdout
// when `PAPERFORGE_DAEMON_PUSH=1` or during `job.stream` (distinguished by Event != "" and ID == nil).
type DaemonPushEvent struct {
	Event    string          `json:"event"`
	Seq      int64           `json:"seq,omitempty"`
	TS       float64         `json:"ts,omitempty"`
	Vault    string          `json:"vault,omitempty"`
	Data     json.RawMessage `json:"data,omitempty"`
	StreamID string          `json:"stream_id,omitempty"`
	JobID    string          `json:"job_id,omitempty"`
	TraceID  string          `json:"trace_id,omitempty"`
	Line     string          `json:"line,omitempty"`
	ExitCode *int            `json:"exit_code,omitempty"`
	Stderr   string          `json:"stderr,omitempty"`
}

// DaemonHealth matches `op: "daemon.health"` raw JSON response.
type DaemonHealth struct {
	Backend               string  `json:"backend"`
	Version               string  `json:"version"`
	PythonWorkerAvailable bool    `json:"python_worker_available"`
	PID                   int     `json:"pid"`
	ParentPID             int     `json:"parent_pid"`
	UptimeSec             float64 `json:"uptime_sec"`
	RSSBytes              uint64  `json:"rss_bytes"`
	RSSMB                 float64 `json:"rss_mb"`
	ActiveJobs            int     `json:"active_jobs"`
	UnackedNoticeCount    int     `json:"unacked_notice_count"`
	CachedVaults          int     `json:"cached_vaults"`
}

// DaemonOptions configures how DaemonClient launches paperforge-daemon.
type DaemonOptions struct {
	BinaryPath string
	VaultPath  string
	EnablePush bool
	OnPush     func(DaemonPushEvent)
}

// DaemonClient is a concurrency-safe resident NDJSON client for paperforge-daemon.
type DaemonClient struct {
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	stdout    io.ReadCloser
	vaultPath string
	onPush    func(DaemonPushEvent)

	writeMu sync.Mutex
	reqSeq  atomic.Uint64

	pendMu  sync.Mutex
	pending map[string]chan DaemonEnvelope
	closed  bool
	readErr error
	doneCh  chan struct{}
}

// StartDaemon spawns a resident paperforge-daemon process wired to the current PID
// so it exits cleanly if PaperForge Desktop terminates unexpectedly.
func StartDaemon(opts DaemonOptions) (*DaemonClient, error) {
	bin := strings.TrimSpace(opts.BinaryPath)
	if bin == "" {
		bin = "paperforge-daemon"
	}
	args := []string{
		"--stdio",
		"--idle-timeout", "0",
		"--parent-pid", strconv.Itoa(os.Getpid()),
	}
	cmd := exec.Command(bin, args...)
	env := os.Environ()
	if opts.EnablePush {
		env = append(env, "PAPERFORGE_DAEMON_PUSH=1")
	}
	cmd.Env = env

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("daemon stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("daemon stdout pipe: %w", err)
	}
	cmd.Stderr = io.Discard

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("start paperforge-daemon: %w", err)
	}

	c := NewDaemonClientFromPipes(stdin, stdout, opts.VaultPath, opts.OnPush)
	c.cmd = cmd
	return c, nil
}

// NewDaemonClientFromPipes creates a DaemonClient over arbitrary stdio streams.
// Useful for deterministic protocol tests without spawning a real binary.
func NewDaemonClientFromPipes(stdin io.WriteCloser, stdout io.ReadCloser, vaultPath string, onPush func(DaemonPushEvent)) *DaemonClient {
	c := &DaemonClient{
		stdin:     stdin,
		stdout:    stdout,
		vaultPath: vaultPath,
		onPush:    onPush,
		pending:   make(map[string]chan DaemonEnvelope),
		doneCh:    make(chan struct{}),
	}
	go c.readLoop()
	return c
}

func (c *DaemonClient) readLoop() {
	defer close(c.doneCh)
	scanner := bufio.NewScanner(c.stdout)
	// Allow up to 16 MiB lines for large snapshot/search payloads.
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var raw map[string]json.RawMessage
		if err := json.Unmarshal([]byte(line), &raw); err != nil {
			continue
		}
		// Unsolicited push/stream frames have "event" and no "id".
		if _, hasEvent := raw["event"]; hasEvent {
			if _, hasID := raw["id"]; !hasID {
				if c.onPush != nil {
					var ev DaemonPushEvent
					if json.Unmarshal([]byte(line), &ev) == nil {
						c.onPush(ev)
					}
				}
				continue
			}
		}

		var env DaemonEnvelope
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			continue
		}
		key := idToKey(env.ID)
		c.pendMu.Lock()
		ch, ok := c.pending[key]
		if ok {
			delete(c.pending, key)
		}
		c.pendMu.Unlock()
		if ok {
			ch <- env
			close(ch)
		}
	}

	err := scanner.Err()
	if err == nil {
		err = io.EOF
	}
	c.pendMu.Lock()
	c.closed = true
	c.readErr = err
	for k, ch := range c.pending {
		delete(c.pending, k)
		close(ch)
	}
	c.pendMu.Unlock()
}

func idToKey(id any) string {
	switch v := id.(type) {
	case string:
		return v
	case float64:
		return strconv.FormatInt(int64(v), 10)
	case int:
		return strconv.Itoa(v)
	case int64:
		return strconv.FormatInt(v, 10)
	default:
		return fmt.Sprint(v)
	}
}

// CallOp invokes a direct Mode-A daemon RPC (`op` + flat top-level arguments).
func (c *DaemonClient) CallOp(ctx context.Context, op string, fields map[string]any) (DaemonEnvelope, error) {
	id := fmt.Sprintf("pf-%d", c.reqSeq.Add(1))
	payload := make(map[string]any, len(fields)+3)
	for k, v := range fields {
		payload[k] = v
	}
	payload["id"] = id
	payload["op"] = strings.ToLower(strings.TrimSpace(op))
	if _, hasVault := payload["vault"]; !hasVault && c.vaultPath != "" {
		payload["vault"] = c.vaultPath
	}
	return c.sendAndWait(ctx, id, payload)
}

// CallArgv invokes a Mode-B CLI multiplex command (`argv` without `op`).
func (c *DaemonClient) CallArgv(ctx context.Context, argv []string) (DaemonEnvelope, error) {
	id := fmt.Sprintf("pf-%d", c.reqSeq.Add(1))
	payload := map[string]any{
		"id":   id,
		"argv": argv,
	}
	if c.vaultPath != "" {
		payload["vault"] = c.vaultPath
	}
	return c.sendAndWait(ctx, id, payload)
}

func (c *DaemonClient) sendAndWait(ctx context.Context, id string, payload map[string]any) (DaemonEnvelope, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return DaemonEnvelope{}, fmt.Errorf("marshal daemon request: %w", err)
	}
	raw = append(raw, '\n')

	ch := make(chan DaemonEnvelope, 1)
	c.pendMu.Lock()
	if c.closed {
		readErr := c.readErr
		c.pendMu.Unlock()
		return DaemonEnvelope{}, fmt.Errorf("daemon connection closed: %w", readErr)
	}
	c.pending[id] = ch
	c.pendMu.Unlock()

	c.writeMu.Lock()
	_, werr := c.stdin.Write(raw)
	c.writeMu.Unlock()
	if werr != nil {
		c.pendMu.Lock()
		delete(c.pending, id)
		c.pendMu.Unlock()
		return DaemonEnvelope{}, fmt.Errorf("write daemon request: %w", werr)
	}

	select {
	case env, ok := <-ch:
		if !ok {
			c.pendMu.Lock()
			rerr := c.readErr
			c.pendMu.Unlock()
			return DaemonEnvelope{}, fmt.Errorf("daemon stream terminated: %w", rerr)
		}
		return env, nil
	case <-ctx.Done():
		c.pendMu.Lock()
		delete(c.pending, id)
		c.pendMu.Unlock()
		return DaemonEnvelope{}, ctx.Err()
	}
}

// DecodePFResult unwraps the double-encoded PFResult JSON inside DaemonEnvelope.Stdout.
func DecodePFResult(env DaemonEnvelope) (PFResult, error) {
	if !env.Succeeded() {
		// Even on non-zero exit_code, stdout may carry a structured PFResult error.
		var parsed PFResult
		if strings.TrimSpace(env.Stdout) != "" && json.Unmarshal([]byte(env.Stdout), &parsed) == nil && parsed.Error != nil {
			return parsed, parsed.Error
		}
		msg := strings.TrimSpace(env.Stderr)
		if msg == "" {
			msg = strings.TrimSpace(env.Stdout)
		}
		return PFResult{}, fmt.Errorf("daemon exit_code=%d: %s", env.ExitCode, msg)
	}
	var res PFResult
	if err := json.Unmarshal([]byte(env.Stdout), &res); err != nil {
		return PFResult{}, fmt.Errorf("decode daemon PFResult: %w", err)
	}
	if !res.Ok {
		if res.Error != nil {
			return res, res.Error
		}
		return res, errors.New("daemon returned ok=false without error payload")
	}
	return res, nil
}

// Ping verifies the resident daemon loop is alive ("pong").
func (c *DaemonClient) Ping(ctx context.Context) error {
	env, err := c.CallOp(ctx, "ping", nil)
	if err != nil {
		return err
	}
	if !env.Succeeded() {
		return fmt.Errorf("daemon ping failed (exit_code=%d): %s", env.ExitCode, env.Stderr)
	}
	if strings.TrimSpace(env.Stdout) != "pong" {
		return fmt.Errorf("unexpected daemon ping stdout: %q", env.Stdout)
	}
	return nil
}

// Health fetches `op: "daemon.health"` raw JSON metrics.
func (c *DaemonClient) Health(ctx context.Context) (DaemonHealth, error) {
	env, err := c.CallOp(ctx, "daemon.health", nil)
	if err != nil {
		return DaemonHealth{}, err
	}
	if !env.Succeeded() {
		return DaemonHealth{}, fmt.Errorf("daemon.health failed (exit_code=%d): %s", env.ExitCode, env.Stderr)
	}
	var h DaemonHealth
	if err := json.Unmarshal([]byte(env.Stdout), &h); err != nil {
		return DaemonHealth{}, fmt.Errorf("decode daemon.health: %w", err)
	}
	return h, nil
}

// ListPapers queries `op: "vault.papers"` for paginated metadata rows.
func (c *DaemonClient) ListPapers(ctx context.Context, query string, offset, limit int) ([]PaperSummary, error) {
	if limit <= 0 {
		limit = 50
	}
	fields := map[string]any{
		"offset": offset,
		"limit":  limit,
	}
	if q := strings.TrimSpace(query); q != "" {
		fields["query"] = q
	}
	env, err := c.CallOp(ctx, "vault.papers", fields)
	if err != nil {
		return nil, err
	}
	if !env.Succeeded() {
		return nil, fmt.Errorf("vault.papers failed (exit_code=%d): %s", env.ExitCode, env.Stderr)
	}
	var raw struct {
		Papers []PaperSummary `json:"papers"`
		Items  []PaperSummary `json:"items"`
	}
	if err := json.Unmarshal([]byte(env.Stdout), &raw); err != nil {
		return nil, fmt.Errorf("decode vault.papers: %w", err)
	}
	if len(raw.Papers) > 0 {
		return raw.Papers, nil
	}
	return raw.Items, nil
}

// ReadMemoryCard invokes `argv: ["memory-card", "read", key, "--json"]` and returns
// the 6-dimensional research memory map for a paper.
func (c *DaemonClient) ReadMemoryCard(ctx context.Context, paperKey string) (map[string]string, error) {
	env, err := c.CallArgv(ctx, []string{"memory-card", "read", paperKey, "--json"})
	if err != nil {
		return nil, err
	}
	res, err := DecodePFResult(env)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Facets map[string]string `json:"facets"`
		Cards  map[string]string `json:"cards"`
	}
	if err := json.Unmarshal(res.Data, &payload); err != nil {
		return nil, fmt.Errorf("decode memory-card data: %w", err)
	}
	if len(payload.Facets) > 0 {
		return payload.Facets, nil
	}
	if len(payload.Cards) > 0 {
		return payload.Cards, nil
	}
	return map[string]string{}, nil
}

// Close requests a graceful daemon shutdown and waits briefly before releasing resources.
func (c *DaemonClient) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	_, _ = c.CallOp(ctx, "shutdown", nil)
	_ = c.stdin.Close()
	select {
	case <-c.doneCh:
	case <-time.After(1500 * time.Millisecond):
	}
	if c.cmd != nil && c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
		_ = c.cmd.Wait()
	}
	return nil
}
