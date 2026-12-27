package companion

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LLLin000/PaperForge-Desktop/internal/engine"
	"github.com/LLLin000/PaperForge-Desktop/pkg/asterlink"
)

type stubBackend struct {
	mu           sync.Mutex
	workArea     Bounds
	cards        map[string]*engine.PaperCard
	summoned     []SummonRequest
	anchored     []AnchorRequest
	hiddenCount  int
	expanded     []ExpandRequest
	themeEvents  []asterlink.ThemeSyncEvent
	themeCh      chan asterlink.ThemeSyncEvent
	basketProj   string
	basketPapers []string
}

func (b *stubBackend) OnThemeSync(ev asterlink.ThemeSyncEvent) {
	b.mu.Lock()
	b.themeEvents = append(b.themeEvents, ev)
	b.mu.Unlock()
	if b.themeCh != nil {
		b.themeCh <- ev
	}
}

func (b *stubBackend) WorkArea() Bounds { return b.workArea }

func (b *stubBackend) SuggestCitations(_ context.Context, query string, limit int, mode string) ([]engine.CiteSuggestion, string, error) {
	var out []engine.CiteSuggestion
	for _, c := range b.cards {
		if query == "" || strings.Contains(strings.ToLower(c.Title+" "+c.CiteKey), strings.ToLower(query)) {
			out = append(out, engine.CiteSuggestion{
				CiteKey: c.CiteKey,
				Title:   c.Title,
				Year:    c.Year,
				Journal: c.Venue,
				DOI:     c.DOI,
				Score:   0.95,
				HasPDF:  true,
			})
		}
		if len(out) >= limit {
			break
		}
	}
	return out, mode, nil
}

func (b *stubBackend) GetPaperCard(_ context.Context, citeKey string) (*engine.PaperCard, error) {
	return b.cards[citeKey], nil
}

func (b *stubBackend) OnSummon(req SummonRequest, _ DockSnapshot) {
	b.mu.Lock()
	b.summoned = append(b.summoned, req)
	b.mu.Unlock()
}

func (b *stubBackend) OnAnchor(req AnchorRequest, _ DockSnapshot) {
	b.mu.Lock()
	b.anchored = append(b.anchored, req)
	b.mu.Unlock()
}

func (b *stubBackend) OnHide(_ DockSnapshot) {
	b.mu.Lock()
	b.hiddenCount++
	b.mu.Unlock()
}

func (b *stubBackend) OnExpand(req ExpandRequest) {
	b.mu.Lock()
	b.expanded = append(b.expanded, req)
	b.mu.Unlock()
}

func (b *stubBackend) BasketSnapshot() (string, []string) {
	return b.basketProj, b.basketPapers
}

type memClipboard struct {
	text string
}

func (m *memClipboard) WriteText(t string) error {
	m.text = t
	return nil
}

func TestHandshakeAtomicWritePermissionsAndOwnershipCleanup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "companion.json")
	tok, err := GenerateBootToken()
	if err != nil || !strings.HasPrefix(tok, "pf_boot_") || len(tok) < 40 {
		t.Fatalf("unexpected boot token: %q, err=%v", tok, err)
	}
	hs := CompanionHandshake{
		PID:      os.Getpid(),
		HTTPAddr: "127.0.0.1:18741",
		Token:    tok,
	}
	if err := WriteHandshakeAtomically(path, hs); err != nil {
		t.Fatalf("WriteHandshakeAtomically failed: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("expected 0600 permissions, got %o", perm)
	}
	loaded, err := ReadHandshake(path)
	if err != nil || loaded.Token != tok || loaded.ProtocolVersion != ProtocolVersion {
		t.Fatalf("unexpected loaded handshake: %+v, err=%v", loaded, err)
	}
	// Wrong token must NOT remove another instance's handshake.
	if err := RemoveHandshakeIfOwned(path, os.Getpid(), "wrong-token"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("handshake should remain when token does not match")
	}
	if err := RemoveHandshakeIfOwned(path, os.Getpid(), tok); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("handshake should be removed when PID and token match")
	}
}

func TestDockControllerMagneticSnapAndDetach(t *testing.T) {
	workArea := Bounds{X: 0, Y: 0, W: 1920, H: 1080}
	dc := NewDockController(420, 680)
	host := Bounds{X: 100, Y: 80, W: 1000, H: 800}

	// Summon outside right edge: 100 + 1000 + 8 = 1108 (fits inside 1920).
	snap := dc.Summon(SummonRequest{
		Host: &HostDescriptor{
			App: "asterlab", WindowID: "win-1", Bounds: &host,
			DockEdge: DockEdgeRight, DockPolicy: DockPolicyOutsideOrInner,
		},
	}, workArea)
	if snap.State != FloatDocked || snap.FloatBounds.X != 1108 {
		t.Fatalf("expected docked at X=1108, got %+v", snap)
	}

	// Host moves right -> notebook follows automatically.
	moved := Bounds{X: 200, Y: 80, W: 1000, H: 800}
	snap, changed := dc.Anchor(AnchorRequest{WindowID: "win-1", State: "moved", Bounds: &moved}, workArea)
	if !changed || snap.FloatBounds.X != 1208 {
		t.Fatalf("expected follow to X=1208, got changed=%v snap=%+v", changed, snap)
	}

	// User manually drags notebook away -> transitions to FloatDetached.
	snap, snapped := dc.UserDragged(Bounds{X: 1400, Y: 120, W: 420, H: 680}, workArea)
	if snapped || snap.State != FloatDetached {
		t.Fatalf("expected detached after manual drag, got snapped=%v snap=%+v", snapped, snap)
	}

	// Subsequent host moves MUST be ignored (no fighting user).
	moved2 := Bounds{X: 150, Y: 80, W: 1000, H: 800}
	snap, changed = dc.Anchor(AnchorRequest{WindowID: "win-1", State: "moved", Bounds: &moved2}, workArea)
	if changed || snap.FloatBounds.X != 1400 {
		t.Fatalf("detached notebook must not follow host: changed=%v snap=%+v", changed, snap)
	}

	// Drag back within 16px of new dock edge (150+1000+8 = 1158) -> snaps cleanly back to FloatDocked!
	snap, snapped = dc.UserDragged(Bounds{X: 1170, Y: 100, W: 420, H: 680}, workArea)
	if !snapped || snap.State != FloatDocked || snap.FloatBounds.X != 1158 {
		t.Fatalf("expected magnetic re-snap to X=1158, got snapped=%v snap=%+v", snapped, snap)
	}

	// Narrow screen overflow -> outside_or_inner falls back to inner right edge.
	narrowWork := Bounds{X: 0, Y: 0, W: 1280, H: 800}
	fullHost := Bounds{X: 0, Y: 0, W: 1280, H: 800}
	b := ComputeDockedBounds(fullHost, 420, 680, DockEdgeRight, DockPolicyOutsideOrInner, narrowWork)
	if b.X != 1280-420-InnerDockInsetPx {
		t.Fatalf("expected inner fallback X=%d, got %d", 1280-420-InnerDockInsetPx, b.X)
	}
}

func TestDispatcherTier1CallbackAndTier3Fallback(t *testing.T) {
	card := engine.PaperCard{
		CiteKey: "smith2025gel",
		Title:   "pH-responsive hydrogel against MRSA biofilm",
		Authors: []string{"Alice Smith", "Bo Chen"},
		Year:    2025,
		Venue:   "Biomaterials",
		DOI:     "10.1016/j.biomaterials.2025.01.001",
	}
	payload := BuildCitationPayload(card, FormatMarkdown)
	if payload.Markdown != "[@smith2025gel]" || payload.LaTeX != `\cite{smith2025gel}` || payload.Plain != "(Smith et al., 2025)" {
		t.Fatalf("unexpected citation payload: %+v", payload)
	}

	var receivedToken string
	var receivedPayload InsertPayload
	hostSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedToken = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&receivedPayload)
		w.WriteHeader(http.StatusOK)
	}))
	defer hostSrv.Close()

	clip := &memClipboard{}
	disp := NewDispatcher(clip)
	ctx := context.Background()

	// Tier 1 direct callback succeeds without touching clipboard.
	out, err := disp.Dispatch(ctx, &InsertCallback{
		InsertURL:       hostSrv.URL + "/v1/companion/insert",
		Token:           "host_secret",
		PreferredFormat: FormatMarkdown,
	}, payload)
	if err != nil || out.Tier != 1 || receivedToken != "Bearer host_secret" || receivedPayload.CiteKey != "smith2025gel" {
		t.Fatalf("unexpected Tier 1 result: out=%+v err=%v tok=%q payload=%+v", out, err, receivedToken, receivedPayload)
	}
	if clip.text != "" {
		t.Fatalf("Tier 1 must not pollute clipboard, got %q", clip.text)
	}

	// Non-loopback callback URL is rejected (anti-SSRF) and degrades cleanly to Tier 3 clipboard.
	out3, err := disp.Dispatch(ctx, &InsertCallback{
		InsertURL:       "http://evil.example.com:9999/steal",
		PreferredFormat: FormatLaTeX,
	}, payload)
	if err != nil || out3.Tier != 3 || clip.text != `\cite{smith2025gel}` {
		t.Fatalf("expected Tier 3 LaTeX fallback, got out=%+v err=%v clip=%q", out3, err, clip.text)
	}
}

func TestParsePaperURIAndPaperForgeURL(t *testing.T) {
	u1, err := ParsePaperURI("paper://doc/smith2025gel/page/4")
	if err != nil || u1.Kind != PaperURIPage || u1.CiteKey != "smith2025gel" || u1.Page != 4 {
		t.Fatalf("unexpected page URI: %+v, err=%v", u1, err)
	}
	u2, err := ParsePaperURI("paper://search?q=MRSA+biofilm&mode=hybrid&limit=5")
	if err != nil || u2.Kind != PaperURISearch || u2.Query != "MRSA biofilm" || u2.Limit != 5 {
		t.Fatalf("unexpected search URI: %+v, err=%v", u2, err)
	}
	action, req, err := ParsePaperForgeURL("paperforge://summon?host=asterlab&tab=paper&cite_key=smith2025gel&page=4&focus=inactive&pin=1")
	if err != nil || action != "summon" || req.Host == nil || req.Host.App != "asterlab" || req.Pin == nil || !*req.Pin || req.Intent.Page != 4 {
		t.Fatalf("unexpected paperforge URL parse: action=%q req=%+v err=%v", action, req, err)
	}
}

func TestCompanionServerSecurityEndpointsAndSSE(t *testing.T) {
	dir := t.TempDir()
	hsPath := filepath.Join(dir, "companion.json")
	be := &stubBackend{
		workArea: Bounds{X: 0, Y: 0, W: 1920, H: 1080},
		cards: map[string]*engine.PaperCard{
			"smith2025gel": {
				CiteKey:   "smith2025gel",
				Title:     "pH-responsive hydrogel against MRSA biofilm",
				Authors:   []string{"Alice Smith"},
				Year:      2025,
				Venue:     "Biomaterials",
				Summary6D: map[string]string{"overview": "Clears MRSA biofilm at pH 5.5."},
			},
		},
		basketProj:   "HydroGel-AB",
		basketPapers: []string{"smith2025gel"},
	}

	srv, err := StartServer(ServerOptions{
		ListenAddr:    "127.0.0.1:0",
		HandshakePath: hsPath,
		AppVersion:    "0.1.0",
		Backend:       be,
	})
	if err != nil {
		t.Fatalf("StartServer failed: %v", err)
	}
	defer srv.Close(context.Background())

	base := "http://" + srv.Addr()
	client := &http.Client{Timeout: 3 * time.Second}

	// 1. Missing Bearer -> 401
	resp, err := client.Get(base + "/v1/health")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", resp.StatusCode)
	}

	// 2. Cross-origin Origin header -> 403 even with valid token
	reqCORS, _ := http.NewRequest(http.MethodGet, base+"/v1/health", nil)
	reqCORS.Header.Set("Authorization", "Bearer "+srv.Token())
	reqCORS.Header.Set("Origin", "https://malicious.example")
	respCORS, err := client.Do(reqCORS)
	if err != nil {
		t.Fatal(err)
	}
	respCORS.Body.Close()
	if respCORS.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for Origin header, got %d", respCORS.StatusCode)
	}

	// 3. Summon + CiteSuggest + PaperCard + SSE flow
	doAuth := func(method, path string, body any) *http.Response {
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, base+path, r)
		req.Header.Set("Authorization", "Bearer "+srv.Token())
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s %s failed: %v", method, path, err)
		}
		return res
	}

	pin := true
	summonResp := doAuth(http.MethodPost, "/v1/float/summon", SummonRequest{
		Host:   &HostDescriptor{App: "asterlab", WindowID: "al-1", Bounds: &Bounds{X: 100, Y: 80, W: 1200, H: 800}},
		Focus:  "inactive",
		Pin:    &pin,
		Intent: &SummonIntent{Tab: TabPaper, CiteKey: "smith2025gel", Page: 4},
	})
	if summonResp.StatusCode != http.StatusOK {
		t.Fatalf("summon status = %d", summonResp.StatusCode)
	}
	summonResp.Body.Close()

	suggestResp := doAuth(http.MethodGet, "/v1/cite/suggest?q=mrsa&limit=5", nil)
	var suggest CiteSuggestResponse
	if err := json.NewDecoder(suggestResp.Body).Decode(&suggest); err != nil {
		t.Fatal(err)
	}
	suggestResp.Body.Close()
	if !suggest.Ok || len(suggest.Items) != 1 || suggest.Items[0].CiteKey != "smith2025gel" {
		t.Fatalf("unexpected suggest response: %+v", suggest)
	}

	cardResp := doAuth(http.MethodGet, "/v1/papers/smith2025gel/card", nil)
	var cardOut PaperCardResponse
	if err := json.NewDecoder(cardResp.Body).Decode(&cardOut); err != nil {
		t.Fatal(err)
	}
	cardResp.Body.Close()
	if !cardOut.Ok || cardOut.Card == nil || cardOut.Card.Venue != "Biomaterials" {
		t.Fatalf("unexpected paper card response: %+v", cardOut)
	}

	// 4. Verify SSE emits immediate snapshot event.
	sseCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, base+"/v1/events", nil)
	sseReq.Header.Set("Authorization", "Bearer "+srv.Token())
	sseResp, err := (&http.Client{}).Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	defer sseResp.Body.Close()
	sc := bufio.NewScanner(sseResp.Body)
	seenSnapshot := false
	for sc.Scan() {
		line := sc.Text()
		if line == "event: snapshot" {
			seenSnapshot = true
			break
		}
	}
	if !seenSnapshot {
		t.Fatal("expected initial SSE snapshot event")
	}
}

func TestCompanionServerNativeAsterLinkEndToEnd(t *testing.T) {
	dir := t.TempDir()
	sockPath := filepath.Join(dir, "asterlink.sock")
	hsPath := filepath.Join(dir, "companion.json")

	// Create a dummy PNG asset on disk to verify zero-Base64 FrameBinary transfer.
	figPath := filepath.Join(dir, "figure_002.png")
	wantPNG := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 1, 2, 3, 4}
	if err := os.WriteFile(figPath, wantPNG, 0o600); err != nil {
		t.Fatal(err)
	}

	themeCh := make(chan asterlink.ThemeSyncEvent, 1)
	be := &stubBackend{
		workArea: Bounds{X: 0, Y: 0, W: 1920, H: 1080},
		themeCh:  themeCh,
		cards: map[string]*engine.PaperCard{
			"smith2025gel": {
				CiteKey: "smith2025gel",
				Title:   "pH-responsive hydrogel against MRSA biofilm",
				Authors: []string{"Alice Smith", "Bo Chen"},
				Year:    2025,
				Venue:   "Biomaterials",
				DOI:     "10.1016/j.biomaterials.2025.01.001",
				Figures: []engine.PaperFigure{
					{ID: "figure_002", Label: "Figure 2", Page: 4, FullPath: figPath},
				},
			},
		},
		basketProj:   "HydroGel-AB",
		basketPapers: []string{"smith2025gel"},
	}

	srv, err := StartServer(ServerOptions{
		SocketPath:    sockPath,
		ListenAddr:    "disabled", // prove UDS-only mode works with zero TCP port!
		HandshakePath: hsPath,
		AppVersion:    "0.1.0",
		Backend:       be,
	})
	if err != nil {
		t.Fatalf("StartServer native UDS failed: %v", err)
	}
	defer srv.Close(context.Background())

	hs, err := ReadHandshake(hsPath)
	if err != nil {
		t.Fatal(err)
	}
	if hs.NativeIPC == nil || hs.NativeIPC.Protocol != asterlink.ProtocolName || hs.NativeIPC.Address != sockPath {
		t.Fatalf("unexpected handshake native_ipc: %+v", hs.NativeIPC)
	}

	ctx := context.Background()
	sess, ack, err := asterlink.Dial(ctx, hs.NativeIPC.Address, asterlink.Hello{
		App:             "asterlab",
		WindowID:        "asterlab-main-1",
		Token:           hs.Token,
		PreferredFormat: "markdown",
	})
	if err != nil {
		t.Fatalf("asterlink.Dial failed: %v", err)
	}
	defer sess.Close()
	if !ack.Ok {
		t.Fatalf("expected ok hello ack: %+v", ack)
	}

	// Register Tier-0 host.insert receiver on AsterLab's side of the SAME socket.
	var inserted InsertPayload
	sess.HandleRequest("host.insert", func(_ context.Context, _ *asterlink.Session, body json.RawMessage) (any, error) {
		_ = json.Unmarshal(body, &inserted)
		return map[string]any{"inserted": true}, nil
	})

	// 1. Summon over native AsterLink.
	var summonOut map[string]any
	if err := sess.Call(ctx, "float.summon", SummonRequest{
		Host:   &HostDescriptor{App: "asterlab", WindowID: "asterlab-main-1", Bounds: &Bounds{X: 100, Y: 80, W: 1000, H: 800}},
		Focus:  "inactive",
		Intent: &SummonIntent{Tab: TabPaper, CiteKey: "smith2025gel", Page: 4},
	}, &summonOut); err != nil {
		t.Fatalf("float.summon failed: %v", err)
	}
	if summonOut["state"] != string(FloatDocked) {
		t.Fatalf("expected docked state, got %+v", summonOut)
	}

	// 2. Zero-Base64 raw PNG figure transfer over FrameBinary.
	figRes, err := sess.CallWithBinary(ctx, "paper.figure_bytes", map[string]string{
		"cite_key":  "smith2025gel",
		"figure_id": "figure_002",
	})
	if err != nil {
		t.Fatalf("paper.figure_bytes failed: %v", err)
	}
	if figRes.ContentType != "image/png" || !bytes.Equal(figRes.Binary, wantPNG) {
		t.Fatalf("binary figure mismatch: ct=%q got=%x want=%x", figRes.ContentType, figRes.Binary, wantPNG)
	}

	// 3. Synchronized theme switch event (host.theme).
	if err := sess.SendEvent("host.theme", asterlink.ThemeSyncEvent{Preset: "darkroom", Dark: true, TextScale: 1.15}); err != nil {
		t.Fatalf("SendEvent host.theme failed: %v", err)
	}
	select {
	case ev := <-themeCh:
		if ev.Preset != "darkroom" || !ev.Dark {
			t.Fatalf("unexpected theme event: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for host.theme")
	}

	// 4. Tier-0 PaperForge -> AsterLab direct host.insert over the exact same socket!
	clip := &memClipboard{}
	disp := NewDispatcher(clip)
	payload := BuildCitationPayload(*be.cards["smith2025gel"], FormatMarkdown)
	out, err := disp.DispatchWithPeer(ctx, srv.ActiveNativePeer(), nil, payload)
	if err != nil || out.Tier != 0 || inserted.CiteKey != "smith2025gel" || clip.text != "" {
		t.Fatalf("expected Tier 0 native insert without touching clipboard: out=%+v err=%v inserted=%+v clip=%q", out, err, inserted, clip.text)
	}
}
