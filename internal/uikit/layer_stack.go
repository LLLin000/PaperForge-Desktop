// Package uikit provides PaperForge Desktop's thin UI interaction primitives
// learned from AsterLab (LIFO LayerStack Escape handling & scholarly Chinese
// error translation) without polluting AsterUI.
package uikit

import "github.com/egoist/mygo/ui"

// LayerEntry identifies one active modal, popover, lightbox, or drawer layer.
type LayerEntry struct {
	ID        string
	OnDismiss func()
}

// LayerStack tracks open overlay layers in paint order (bottom -> top) so pressing
// Escape strictly dismisses only the topmost active layer (LIFO).
type LayerStack struct {
	entries []LayerEntry
}

// BeginFrame resets the frame's open-layer stack before overlays register themselves.
func (s *LayerStack) BeginFrame() {
	if s == nil {
		return
	}
	s.entries = s.entries[:0]
}

// Register appends an overlay layer when open is true; safe when onDismiss is nil.
func (s *LayerStack) Register(id string, open bool, onDismiss func()) {
	if s == nil || !open || id == "" {
		return
	}
	for i := range s.entries {
		if s.entries[i].ID == id {
			s.entries[i].OnDismiss = onDismiss
			return
		}
	}
	s.entries = append(s.entries, LayerEntry{ID: id, OnDismiss: onDismiss})
}

// HasOpen reports whether at least one registered overlay layer is open.
func (s *LayerStack) HasOpen() bool {
	return s != nil && len(s.entries) > 0
}

// TopID returns the ID of the topmost open overlay layer, or "" when empty.
func (s *LayerStack) TopID() string {
	if s == nil || len(s.entries) == 0 {
		return ""
	}
	return s.entries[len(s.entries)-1].ID
}

// DismissTop pops and dismisses the topmost registered overlay layer.
func (s *LayerStack) DismissTop() bool {
	if s == nil || len(s.entries) == 0 {
		return false
	}
	top := s.entries[len(s.entries)-1]
	s.entries = s.entries[:len(s.entries)-1]
	if top.OnDismiss != nil {
		top.OnDismiss()
	}
	return true
}

// BindEscape registers a window Escape shortcut wired to DismissTop.
func (s *LayerStack) BindEscape() {
	if s == nil || len(s.entries) == 0 {
		return
	}
	ui.Shortcut(0, ui.KeyEscape, func() {
		s.DismissTop()
	})
}
