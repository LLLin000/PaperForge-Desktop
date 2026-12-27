package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestResolveWorkspacePaths(t *testing.T) {
	dir := t.TempDir()
	// Standalone default uses .paperforge/indexes/{paperforge.db, embed.db}
	ws := ResolveWorkspacePaths(dir, WorkspaceStandalone)
	if ws.EngineDir != filepath.Join(dir, ".paperforge") {
		t.Fatalf("unexpected standalone engine dir: %s", ws.EngineDir)
	}
	if ws.PaperForgeDB != filepath.Join(dir, ".paperforge", "indexes", "paperforge.db") {
		t.Fatalf("unexpected paperforge.db path: %s", ws.PaperForgeDB)
	}
	if ws.EmbedDB != filepath.Join(dir, ".paperforge", "indexes", "embed.db") {
		t.Fatalf("unexpected embed.db path: %s", ws.EmbedDB)
	}

	// Vault paperforge.json with custom system_dir "System" maps to <root>/System/PaperForge
	cfg := `{"workspace_mode":"obsidian_vault","vault_config":{"system_dir":"System"}}`
	if err := os.WriteFile(filepath.Join(dir, "paperforge.json"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	ws2 := ResolveWorkspacePaths(dir, WorkspaceStandalone)
	if ws2.Mode != WorkspaceObsidianVault {
		t.Fatalf("expected obsidian_vault mode from paperforge.json, got %s", ws2.Mode)
	}
	if ws2.EngineDir != filepath.Join(dir, "System", "PaperForge") {
		t.Fatalf("unexpected vault engine dir: %s", ws2.EngineDir)
	}
}

func TestDetectPaperIdentifier(t *testing.T) {
	cases := []struct {
		in   string
		kind IdentifierKind
		val  string
	}{
		{"https://doi.org/10.1016/j.biomaterials.2025.01.001.", IdentifierDOI, "10.1016/j.biomaterials.2025.01.001"},
		{"PMID: 39123456", IdentifierPMID, "39123456"},
		{"arXiv:2501.01234v2", IdentifierArXiv, "2501.01234v2"},
		{"MRSA biofilm pH hydrogel", IdentifierNone, ""},
	}
	for _, tc := range cases {
		k, v := DetectPaperIdentifier(tc.in)
		if k != tc.kind || v != tc.val {
			t.Fatalf("DetectPaperIdentifier(%q) = (%q, %q), want (%q, %q)", tc.in, k, v, tc.kind, tc.val)
		}
	}
}

func TestDaemonClientOpArgvDoubleEncodedAndPushFrames(t *testing.T) {
	reqR, reqW := io.Pipe()
	respR, respW := io.Pipe()

	var pushMu sync.Mutex
	var pushes []DaemonPushEvent
	pushCh := make(chan DaemonPushEvent, 2)

	client := NewDaemonClientFromPipes(reqW, respR, "/tmp/vault", func(ev DaemonPushEvent) {
		pushMu.Lock()
		pushes = append(pushes, ev)
		pushMu.Unlock()
		pushCh <- ev
	})
	defer client.Close()

	// Simulated paperforge-daemon server loop
	go func() {
		defer respW.Close()
		scanner := bufio.NewScanner(reqR)
		for scanner.Scan() {
			var req map[string]any
			if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
				return
			}
			id := req["id"]
			if op, _ := req["op"].(string); op != "" {
				switch op {
				case "ping":
					// Emit an unsolicited push frame BEFORE the response to verify demuxing.
					_, _ = fmt.Fprintln(respW, `{"event":"state.changed","seq":7,"ts":1735267921.5,"vault":"/tmp/vault","data":{"seq":7}}`)
					resp, _ := json.Marshal(map[string]any{"id": id, "ok": true, "exit_code": 0, "stdout": "pong", "stderr": ""})
					_, _ = fmt.Fprintln(respW, string(resp))
				case "vault.papers":
					inner, _ := json.Marshal(map[string]any{
						"papers": []PaperSummary{
							{ZoteroKey: "AB12CD34", CitationKey: "smith2025gel", Title: "Hydrogel Biofilm", Year: 2025, HasPDF: true},
						},
					})
					resp, _ := json.Marshal(map[string]any{"id": id, "ok": true, "exit_code": 0, "stdout": string(inner), "stderr": ""})
					_, _ = fmt.Fprintln(respW, string(resp))
				case "shutdown":
					resp, _ := json.Marshal(map[string]any{"id": id, "ok": true, "exit_code": 0, "stdout": "", "stderr": ""})
					_, _ = fmt.Fprintln(respW, string(resp))
					return
				}
				continue
			}
			// Mode B argv response intentionally omits top-level "ok" (mirrors real daemon main.rs:1141).
			innerPF, _ := json.Marshal(map[string]any{
				"ok":      true,
				"command": "memory-card",
				"version": "2.1.13",
				"data":    map[string]any{"facets": map[string]string{"overview": "pH-responsive hydrogel clears MRSA biofilm."}},
				"error":   nil,
			})
			resp, _ := json.Marshal(map[string]any{"id": id, "exit_code": 0, "stdout": string(innerPF), "stderr": ""})
			_, _ = fmt.Fprintln(respW, string(resp))
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if err := client.Ping(ctx); err != nil {
		t.Fatalf("Ping failed: %v", err)
	}

	select {
	case ev := <-pushCh:
		if ev.Event != "state.changed" || ev.Seq != 7 {
			t.Fatalf("unexpected push event: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for async push event")
	}

	papers, err := client.ListPapers(ctx, "biofilm", 0, 10)
	if err != nil {
		t.Fatalf("ListPapers failed: %v", err)
	}
	if len(papers) != 1 || papers[0].EffectiveCiteKey() != "smith2025gel" {
		t.Fatalf("unexpected papers: %+v", papers)
	}

	facets, err := client.ReadMemoryCard(ctx, "AB12CD34")
	if err != nil {
		t.Fatalf("ReadMemoryCard failed: %v", err)
	}
	if !strings.Contains(facets["overview"], "MRSA") {
		t.Fatalf("unexpected memory card facets: %+v", facets)
	}
}

func TestEmbedClientSearchAndRelations(t *testing.T) {
	reqR, reqW := io.Pipe()
	respR, respW := io.Pipe()

	client := NewEmbedClientFromPipes(reqW, respR, "/tmp/embed.db", "model2vec")
	defer client.Close()

	go func() {
		defer respW.Close()
		scanner := bufio.NewScanner(reqR)
		for scanner.Scan() {
			var req EmbedRequest
			if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
				return
			}
			switch req.Op {
			case "search":
				page := 4
				meta, _ := json.Marshal(EmbedSearchResponse{
					Query: req.Query,
					Mode:  "hybrid",
					Hits: []SearchHit{
						{DocID: "AB12CD34", UnitID: "u1", Kind: "body", Page: &page, Text: "pH 5.5 MRSA biofilm clearance", Score: 0.92},
					},
				})
				res := EmbedRunResult{
					ID:              req.ID,
					ProtocolVersion: "0.1.0",
					Tool:            "embed",
					ToolVersion:     "0.2.0",
					JobID:           req.ID,
					Status:          "succeeded",
					Metrics:         map[string]any{"duration_us": 1400},
					Metadata:        meta,
				}
				b, _ := json.Marshal(res)
				_, _ = fmt.Fprintln(respW, string(b))
			case "relations":
				meta, _ := json.Marshal(map[string]any{
					"doc_id":    req.DocID,
					"relations": []RelationHit{{DocID: "XY98ZW76", Score: 0.87, UnitCount: 12}},
				})
				res := EmbedRunResult{ID: req.ID, Status: "succeeded", Metadata: meta}
				b, _ := json.Marshal(res)
				_, _ = fmt.Fprintln(respW, string(b))
			case "shutdown":
				res := EmbedRunResult{ID: req.ID, Status: "succeeded"}
				b, _ := json.Marshal(res)
				_, _ = fmt.Fprintln(respW, string(b))
				return
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	sr, err := client.Search(ctx, "MRSA biofilm", "hybrid", 5, true)
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if len(sr.Hits) != 1 || sr.Hits[0].DocID != "AB12CD34" || sr.DurationUS != 1400 {
		t.Fatalf("unexpected search response: %+v", sr)
	}

	rels, err := client.Relations(ctx, "AB12CD34", 5)
	if err != nil {
		t.Fatalf("Relations failed: %v", err)
	}
	if len(rels) != 1 || rels[0].DocID != "XY98ZW76" {
		t.Fatalf("unexpected relations: %+v", rels)
	}
}

func TestFetchClientLoopbackGuardAndSSE(t *testing.T) {
	if _, err := NewFetchClient("http://example.com:18738"); err == nil {
		t.Fatal("expected non-loopback fetch URL to be rejected")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/health":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"seq":42}`))
		case "/events":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "id: 1\nevent: snapshot\ndata: {\"jobs\":[]}\n\nid: 2\nevent: runtime\ndata: {\"seq\":2,\"stage\":\"download\"}\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	fc, err := NewFetchClient(srv.URL)
	if err != nil {
		t.Fatalf("NewFetchClient failed: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	h, err := fc.Health(ctx)
	if err != nil || !h.Ok || h.Seq != 42 {
		t.Fatalf("unexpected health: %+v, err=%v", h, err)
	}

	var events []FetchSSEEvent
	if err := fc.SubscribeEvents(ctx, func(ev FetchSSEEvent) {
		events = append(events, ev)
	}); err != nil {
		t.Fatalf("SubscribeEvents failed: %v", err)
	}
	if len(events) != 2 || events[0].Event != "snapshot" || events[1].Event != "runtime" {
		t.Fatalf("unexpected SSE events: %+v", events)
	}
}
