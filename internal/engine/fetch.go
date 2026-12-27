package engine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// DefaultFetchHTTPAddr is paperforge-fetch's embedded HTTP/SSE server address.
	DefaultFetchHTTPAddr = "127.0.0.1:18738"
	// DefaultFetchMCPAddr is paperforge-fetch's Streamable HTTP MCP address.
	DefaultFetchMCPAddr = "127.0.0.1:18739"
)

// FetchHealth matches GET /api/health on paperforge-fetch :18738.
type FetchHealth struct {
	Ok  bool   `json:"ok"`
	Seq uint64 `json:"seq"`
}

// FetchSSEEvent represents a single SSE frame from GET /events on paperforge-fetch.
type FetchSSEEvent struct {
	ID    string          `json:"id,omitempty"`
	Event string          `json:"event"` // "snapshot" | "runtime"
	Data  json.RawMessage `json:"data"`
}

// FetchClient talks to paperforge-fetch's loopback HTTP/SSE server (:18738).
type FetchClient struct {
	baseURL    string
	httpClient *http.Client
}

// ValidateLoopbackURL ensures target points strictly to loopback (127.0.0.1, ::1, or localhost)
// over plain http to prevent SSRF and credential leakage.
func ValidateLoopbackURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("invalid url: %w", err)
	}
	if u.Scheme != "http" {
		return nil, fmt.Errorf("only http loopback scheme permitted, got %q", u.Scheme)
	}
	host := u.Hostname()
	if host == "localhost" {
		return u, nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return nil, fmt.Errorf("refusing non-loopback host %q", host)
	}
	return u, nil
}

// NewFetchClient creates a FetchClient bound strictly to a loopback HTTP address.
func NewFetchClient(addr string) (*FetchClient, error) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		addr = DefaultFetchHTTPAddr
	}
	if !strings.HasPrefix(addr, "http://") && !strings.HasPrefix(addr, "https://") {
		addr = "http://" + addr
	}
	u, err := ValidateLoopbackURL(addr)
	if err != nil {
		return nil, err
	}
	return &FetchClient{
		baseURL: strings.TrimRight(u.String(), "/"),
		httpClient: &http.Client{
			Timeout: 10 * time.Second,
		},
	}, nil
}

// Health calls GET /api/health.
func (f *FetchClient) Health(ctx context.Context) (FetchHealth, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.baseURL+"/api/health", nil)
	if err != nil {
		return FetchHealth{}, err
	}
	resp, err := f.httpClient.Do(req)
	if err != nil {
		return FetchHealth{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return FetchHealth{}, fmt.Errorf("fetch /api/health returned HTTP %d", resp.StatusCode)
	}
	var h FetchHealth
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&h); err != nil {
		return FetchHealth{}, err
	}
	return h, nil
}

// TriggerFetch submits one or more DOI/PMID/arXiv identifiers to POST /api/fetch.
func (f *FetchClient) TriggerFetch(ctx context.Context, identifiers []string, interactive bool) (json.RawMessage, error) {
	if len(identifiers) == 0 {
		return nil, errors.New("identifiers must not be empty")
	}
	body, err := json.Marshal(map[string]any{
		"identifiers": identifiers,
		"interactive": interactive,
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.baseURL+"/api/fetch", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := f.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("fetch /api/fetch HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return json.RawMessage(raw), nil
}

// SubscribeEvents streams SSE frames from GET /events until ctx is cancelled or EOF.
func (f *FetchClient) SubscribeEvents(ctx context.Context, onEvent func(FetchSSEEvent)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.baseURL+"/events", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	// Use a client without overall timeout for long-lived SSE streams.
	streamClient := &http.Client{}
	resp, err := streamClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("fetch /events HTTP %d", resp.StatusCode)
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	var curID, curEvent string
	var dataLines []string

	flush := func() {
		if len(dataLines) == 0 {
			curID = ""
			curEvent = ""
			return
		}
		if curEvent == "" {
			curEvent = "message"
		}
		if onEvent != nil {
			onEvent(FetchSSEEvent{
				ID:    curID,
				Event: curEvent,
				Data:  json.RawMessage(strings.Join(dataLines, "\n")),
			})
		}
		curID = ""
		curEvent = ""
		dataLines = dataLines[:0]
	}

	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			flush()
			continue
		}
		if strings.HasPrefix(line, ":") {
			// SSE keepalive comment
			continue
		}
		switch {
		case strings.HasPrefix(line, "id:"):
			curID = strings.TrimSpace(strings.TrimPrefix(line, "id:"))
		case strings.HasPrefix(line, "event:"):
			curEvent = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	flush()
	if err := scanner.Err(); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}
