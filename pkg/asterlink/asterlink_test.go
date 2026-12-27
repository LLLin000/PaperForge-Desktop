package asterlink

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFrameRoundTripAndBounds(t *testing.T) {
	var buf bytes.Buffer
	orig := Frame{
		Type:     FrameBinary,
		Flags:    FlagEndOfStream,
		StreamID: 42,
		Payload:  []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a},
	}
	if err := WriteFrame(&buf, orig); err != nil {
		t.Fatalf("WriteFrame failed: %v", err)
	}
	got, err := ReadFrame(&buf)
	if err != nil {
		t.Fatalf("ReadFrame failed: %v", err)
	}
	if got.Version != WireVersion || got.Type != orig.Type || got.Flags != orig.Flags || got.StreamID != orig.StreamID || !bytes.Equal(got.Payload, orig.Payload) {
		t.Fatalf("frame mismatch: got=%+v want=%+v", got, orig)
	}
}

func TestFullDuplexBidirectionalRPCBinaryAndCancel(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "asterlink.sock")
	const token = "pf_boot_test_secret_token_0123456789"

	themeCh := make(chan ThemeSyncEvent, 1)
	cancelObserved := make(chan struct{}, 1)

	srv, err := Listen(ServerOptions{
		SocketPath:    sock,
		Token:         token,
		ServerVersion: "0.1.0",
		Capabilities:  []string{"float.summon", "paper.figure_bytes", "host.theme"},
		InitialState:  func() any { return map[string]any{"float_state": "hidden"} },
	})
	if err != nil {
		t.Fatalf("Listen failed: %v", err)
	}
	defer srv.Close()

	// Verify 0600 permissions on Unix Domain Socket.
	info, err := os.Stat(sock)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("expected 0600 socket permissions, got %o", perm)
	}

	// Register server-side RPCs:
	// 1) paper.figure_bytes returns JSON metadata + raw PNG bytes via FrameBinary (zero Base64).
	rawPNG := []byte{0x89, 'P', 'N', 'G', 1, 2, 3, 4, 5, 6}
	srv.HandleRequest("paper.figure_bytes", func(_ context.Context, _ *Session, _ json.RawMessage) (any, error) {
		return &BinaryResponse{
			Meta:        map[string]any{"figure_id": "figure_002", "page": 4},
			ContentType: "image/png",
			Data:        rawPNG,
		}, nil
	})
	// 2) cite.slow_suggest respects FrameCancel via ctx.Done().
	srv.HandleRequest("cite.slow_suggest", func(ctx context.Context, _ *Session, _ json.RawMessage) (any, error) {
		<-ctx.Done()
		cancelObserved <- struct{}{}
		return nil, ctx.Err()
	})
	// 3) Listen for host.theme sync event from AsterLab.
	srv.OnEvent(func(_ *Session, ev EventEnvelope) {
		if ev.Topic == "host.theme" {
			var ts ThemeSyncEvent
			if json.Unmarshal(ev.Body, &ts) == nil {
				themeCh <- ts
			}
		}
	})

	// Unauthorized token MUST be rejected.
	ctx := context.Background()
	if _, _, err := Dial(ctx, sock, Hello{App: "rogue", Token: "wrong"}); err == nil {
		t.Fatal("expected handshake failure with wrong token")
	}

	// Connect as AsterLab native client.
	client, ack, err := Dial(ctx, sock, Hello{
		App:             "asterlab",
		AppVersion:      "0.2.0",
		WindowID:        "asterlab-main-1",
		Token:           token,
		PreferredFormat: "markdown",
	})
	if err != nil {
		t.Fatalf("Dial failed: %v", err)
	}
	defer client.Close()
	if !ack.Ok || ack.PeerID == "" || ack.ServerApp != "paperforge-desktop" {
		t.Fatalf("unexpected ack: %+v", ack)
	}

	// Register client-side `host.insert` handler on the EXACT SAME SOCKET (zero reverse HTTP server!).
	client.HandleRequest("host.insert", func(_ context.Context, _ *Session, body json.RawMessage) (any, error) {
		var p map[string]any
		_ = json.Unmarshal(body, &p)
		return map[string]any{"inserted": true, "cite_key": p["cite_key"]}, nil
	})

	// 1. Client -> Server zero-Base64 binary RPC.
	res, err := client.CallWithBinary(ctx, "paper.figure_bytes", map[string]string{"figure_id": "figure_002"})
	if err != nil {
		t.Fatalf("CallWithBinary failed: %v", err)
	}
	if res.ContentType != "image/png" || !bytes.Equal(res.Binary, rawPNG) {
		t.Fatalf("binary payload mismatch: ct=%q len=%d", res.ContentType, len(res.Binary))
	}

	// 2. Server -> Client symmetric `host.insert` RPC over the exact same connection!
	peer := srv.PeerByWindow("asterlab-main-1", "asterlab")
	if peer == nil {
		t.Fatal("expected connected asterlab peer")
	}
	var insertResp map[string]any
	if err := peer.Call(ctx, "host.insert", map[string]any{"kind": "citation", "cite_key": "smith2025gel"}, &insertResp); err != nil {
		t.Fatalf("server -> client host.insert failed: %v", err)
	}
	if insertResp["inserted"] != true || insertResp["cite_key"] != "smith2025gel" {
		t.Fatalf("unexpected insert response: %+v", insertResp)
	}

	// 3. Real-time synchronized theme switch event.
	if err := client.SendEvent("host.theme", ThemeSyncEvent{Preset: "darkroom", Dark: true, TextScale: 1.1}); err != nil {
		t.Fatalf("SendEvent host.theme failed: %v", err)
	}
	select {
	case ts := <-themeCh:
		if ts.Preset != "darkroom" || !ts.Dark {
			t.Fatalf("unexpected theme sync event: %+v", ts)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for host.theme event")
	}

	// 4. Live per-request cancellation via FrameCancel.
	cctx, cancel := context.WithTimeout(ctx, 40*time.Millisecond)
	defer cancel()
	if err := client.Call(cctx, "cite.slow_suggest", nil, nil); err == nil {
		t.Fatal("expected cancelled error")
	}
	select {
	case <-cancelObserved:
	case <-time.After(time.Second):
		t.Fatal("server handler did not observe FrameCancel")
	}
}
