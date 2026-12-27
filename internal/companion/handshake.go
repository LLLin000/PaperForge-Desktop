package companion

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// DefaultHandshakePath returns ~/.paperforge/companion.json.
func DefaultHandshakePath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve user home dir: %w", err)
	}
	return filepath.Join(home, ".paperforge", "companion.json"), nil
}

// GenerateBootToken produces a cryptographically random 256-bit per-boot Bearer token.
func GenerateBootToken() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate random companion token: %w", err)
	}
	return "pf_boot_" + hex.EncodeToString(raw[:]), nil
}

// WriteHandshakeAtomically writes hs to path with strict 0600 permissions via temp + rename.
func WriteHandshakeAtomically(path string, hs CompanionHandshake) error {
	if hs.ProtocolVersion == "" {
		hs.ProtocolVersion = ProtocolVersion
	}
	if hs.URIScheme == "" {
		hs.URIScheme = URIScheme
	}
	if hs.StartedAt.IsZero() {
		hs.StartedAt = time.Now().UTC()
	}
	if len(hs.Capabilities) == 0 {
		hs.Capabilities = append([]string(nil), DefaultCapabilities...)
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create companion dir: %w", err)
	}
	data, err := json.MarshalIndent(hs, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal companion handshake: %w", err)
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(dir, ".companion-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp handshake file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp handshake file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp handshake file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp handshake file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp handshake file: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("rename handshake file: %w", err)
	}
	cleanup = false
	return nil
}

// ReadHandshake reads and parses companion.json from path.
func ReadHandshake(path string) (CompanionHandshake, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return CompanionHandshake{}, err
	}
	var hs CompanionHandshake
	if err := json.Unmarshal(raw, &hs); err != nil {
		return CompanionHandshake{}, fmt.Errorf("parse companion handshake: %w", err)
	}
	return hs, nil
}

// RemoveHandshakeIfOwned deletes path only if it belongs to expectedPID and expectedToken,
// preventing a shutting-down instance from accidentally removing a newer instance's handshake.
func RemoveHandshakeIfOwned(path string, expectedPID int, expectedToken string) error {
	hs, err := ReadHandshake(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if hs.PID != expectedPID || hs.Token != expectedToken {
		return nil
	}
	return os.Remove(path)
}

// ParsePaperForgeURL parses cold-start OS custom protocol URIs such as:
//
//	paperforge://summon?host=asterlab&tab=paper&cite_key=smith2025gel&page=4&focus=inactive&pin=1
func ParsePaperForgeURL(raw string) (action string, req SummonRequest, err error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", SummonRequest{}, fmt.Errorf("invalid paperforge url: %w", err)
	}
	if !strings.EqualFold(u.Scheme, "paperforge") {
		return "", SummonRequest{}, fmt.Errorf("unexpected scheme %q", u.Scheme)
	}
	action = strings.ToLower(strings.TrimSpace(u.Host))
	if action == "" {
		action = strings.ToLower(strings.Trim(u.Path, "/"))
	}
	if action == "" {
		action = "summon"
	}

	q := u.Query()
	req = SummonRequest{
		Focus: strings.ToLower(strings.TrimSpace(q.Get("focus"))),
	}
	if app := strings.TrimSpace(q.Get("host")); app != "" {
		req.Host = &HostDescriptor{
			App:        app,
			WindowID:   strings.TrimSpace(q.Get("window_id")),
			DockEdge:   DockEdge(strings.TrimSpace(q.Get("dock_edge"))),
			DockPolicy: DockPolicy(strings.TrimSpace(q.Get("dock_policy"))),
		}
	}
	if pinRaw := strings.TrimSpace(q.Get("pin")); pinRaw != "" {
		p := pinRaw == "1" || strings.EqualFold(pinRaw, "true")
		req.Pin = &p
	}
	intent := &SummonIntent{
		Tab:         TabID(strings.ToLower(strings.TrimSpace(q.Get("tab")))),
		CiteKey:     strings.TrimSpace(q.Get("cite_key")),
		FigureID:    strings.TrimSpace(q.Get("figure_id")),
		Query:       strings.TrimSpace(q.Get("query")),
		ProjectHint: strings.TrimSpace(q.Get("project_hint")),
	}
	if pageStr := strings.TrimSpace(q.Get("page")); pageStr != "" {
		if p, convErr := strconv.Atoi(pageStr); convErr == nil && p > 0 {
			intent.Page = p
		}
	}
	if intent.Tab != "" || intent.CiteKey != "" || intent.Page > 0 || intent.FigureID != "" || intent.Query != "" || intent.ProjectHint != "" {
		req.Intent = intent
	}
	return action, req, nil
}
