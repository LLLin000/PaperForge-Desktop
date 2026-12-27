package uikit

import (
	"errors"
	"strings"
	"testing"
)

func TestLayerStackLIFO(t *testing.T) {
	var stack LayerStack
	var order []string

	stack.BeginFrame()
	stack.Register("float-hide", true, func() { order = append(order, "float-hide") })
	stack.Register("search-clear", true, func() { order = append(order, "search-clear") })
	stack.Register("figure-lightbox", true, func() { order = append(order, "figure-lightbox") })
	stack.Register("closed-layer", false, func() { order = append(order, "closed-layer") })

	if stack.TopID() != "figure-lightbox" {
		t.Fatalf("expected figure-lightbox on top, got %q", stack.TopID())
	}
	for stack.DismissTop() {
	}
	want := "figure-lightbox,search-clear,float-hide"
	if got := strings.Join(order, ","); got != want {
		t.Fatalf("LIFO order = %q, want %q", got, want)
	}
}

func TestFriendlyErrorNeverLeaksRawStackTokens(t *testing.T) {
	cases := []error{
		errors.New("dial tcp 127.0.0.1:18741: connectex: No connection could be made"),
		errors.New("SQLITE_BUSY: database is locked"),
		errors.New("exec: \"paperforge-daemon\": executable file not found in $PATH"),
	}
	for _, err := range cases {
		msg := FriendlyError(err)
		if msg == "" || strings.Contains(strings.ToLower(msg), "connectex") || strings.Contains(strings.ToLower(msg), "sqlite_busy") {
			t.Fatalf("unexpected raw leak in FriendlyError(%v) -> %q", err, msg)
		}
	}
}
