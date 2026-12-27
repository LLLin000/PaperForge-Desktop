package companion

import (
	"math"
	"strings"
)

const (
	// DefaultFloatWidth is the default logical width of the Floating Companion Notebook.
	DefaultFloatWidth = 420
	// DefaultFloatHeight is the default logical height of the Floating Companion Notebook.
	DefaultFloatHeight = 680
	// OuterDockGapPx is the clean 8px air gap between a host window and the docked notebook.
	OuterDockGapPx = 8
	// InnerDockInsetPx is the inset margin when falling back to inner-edge floating on narrow screens.
	InnerDockInsetPx = 12
	// MagneticSnapThresholdPx is the re-snap distance when dragging the notebook back to a host edge.
	MagneticSnapThresholdPx = 16
)

// DockSnapshot captures the immutable state of the floating notebook dock controller.
type DockSnapshot struct {
	State          FloatState
	DockedWindowID string
	DockedApp      string
	DockEdge       DockEdge
	DockPolicy     DockPolicy
	HostBounds     *Bounds
	FloatBounds    Bounds
	Pinned         bool
	HiddenByHost   bool
}

// DockController manages magnetic edge docking, manual user detach, and 16px re-snap
// without fighting the user for window placement.
type DockController struct {
	state          FloatState
	dockedWindowID string
	dockedApp      string
	dockEdge       DockEdge
	dockPolicy     DockPolicy
	hostBounds     *Bounds
	floatBounds    Bounds
	pinned         bool
	hiddenByHost   bool
}

// NewDockController initializes a hidden floating notebook controller with default size.
func NewDockController(width, height int) *DockController {
	if width <= 0 {
		width = DefaultFloatWidth
	}
	if height <= 0 {
		height = DefaultFloatHeight
	}
	return &DockController{
		state:      FloatHidden,
		dockEdge:   DockEdgeRight,
		dockPolicy: DockPolicyOutsideOrInner,
		floatBounds: Bounds{
			W: width,
			H: height,
		},
	}
}

// Snapshot returns a value copy of the current docking state.
func (d *DockController) Snapshot() DockSnapshot {
	var hb *Bounds
	if d.hostBounds != nil {
		cp := *d.hostBounds
		hb = &cp
	}
	return DockSnapshot{
		State:          d.state,
		DockedWindowID: d.dockedWindowID,
		DockedApp:      d.dockedApp,
		DockEdge:       d.dockEdge,
		DockPolicy:     d.dockPolicy,
		HostBounds:     hb,
		FloatBounds:    d.floatBounds,
		Pinned:         d.pinned,
		HiddenByHost:   d.hiddenByHost,
	}
}

// SetPinned updates whether the floating notebook stays visible when losing focus.
func (d *DockController) SetPinned(pin bool) {
	d.pinned = pin
}

// Hide hides the floating notebook to the system tray while preserving its size.
func (d *DockController) Hide() DockSnapshot {
	d.state = FloatHidden
	d.hiddenByHost = false
	return d.Snapshot()
}

// Summon shows and optionally docks the floating notebook next to req.Host within workArea.
func (d *DockController) Summon(req SummonRequest, workArea Bounds) DockSnapshot {
	if req.Pin != nil {
		d.pinned = *req.Pin
	}
	d.hiddenByHost = false

	if req.Host != nil {
		if req.Host.App != "" {
			d.dockedApp = req.Host.App
		}
		if req.Host.DockEdge != "" {
			d.dockEdge = req.Host.DockEdge
		}
		if req.Host.DockPolicy != "" {
			d.dockPolicy = req.Host.DockPolicy
		}
		if req.Host.Bounds != nil && req.Host.Bounds.W > 0 && req.Host.Bounds.H > 0 {
			hb := *req.Host.Bounds
			d.hostBounds = &hb
			d.dockedWindowID = req.Host.WindowID
			// Respect manual detached position if user already detached from this exact host window.
			if !(d.state == FloatDetached && d.dockedWindowID != "" && d.dockedWindowID == req.Host.WindowID && d.dockEdge == DockEdgeLast) {
				d.floatBounds = ComputeDockedBounds(hb, d.floatBounds.W, d.floatBounds.H, d.dockEdge, d.dockPolicy, workArea)
				if req.Host.WindowID != "" {
					d.state = FloatDocked
				} else {
					d.state = FloatDetached
				}
			}
			return d.Snapshot()
		}
	}

	if d.state == FloatHidden {
		if d.floatBounds.X == 0 && d.floatBounds.Y == 0 && workArea.W > 0 && workArea.H > 0 {
			// Default fallback placement: right edge of active screen work area.
			d.floatBounds.X = workArea.X + workArea.W - d.floatBounds.W - InnerDockInsetPx
			d.floatBounds.Y = workArea.Y + max(InnerDockInsetPx, (workArea.H-d.floatBounds.H)/3)
		}
		d.state = FloatDetached
	}
	return d.Snapshot()
}

// Anchor handles host move/resize/minimize/restore/close notifications.
// Returns (snapshot, changed) where changed is true only when the floating window
// should reposition or change visibility.
func (d *DockController) Anchor(req AnchorRequest, workArea Bounds) (DockSnapshot, bool) {
	if req.WindowID == "" || d.dockedWindowID != req.WindowID {
		return d.Snapshot(), false
	}
	// Never hijack a user-detached floating window, but keep tracking the latest
	// host bounds so dragging the notebook back within 16px re-snaps to its live edge.
	if d.state == FloatDetached {
		switch strings.ToLower(strings.TrimSpace(req.State)) {
		case "moved", "resized":
			if req.Bounds != nil && req.Bounds.W > 0 && req.Bounds.H > 0 {
				hb := *req.Bounds
				d.hostBounds = &hb
			}
		case "closed":
			d.dockedWindowID = ""
			d.hostBounds = nil
		}
		return d.Snapshot(), false
	}

	switch strings.ToLower(strings.TrimSpace(req.State)) {
	case "moved", "resized":
		if d.state != FloatDocked || req.Bounds == nil || req.Bounds.W <= 0 || req.Bounds.H <= 0 {
			return d.Snapshot(), false
		}
		hb := *req.Bounds
		d.hostBounds = &hb
		next := ComputeDockedBounds(hb, d.floatBounds.W, d.floatBounds.H, d.dockEdge, d.dockPolicy, workArea)
		changed := next != d.floatBounds
		d.floatBounds = next
		return d.Snapshot(), changed
	case "minimized":
		if d.state != FloatDocked {
			return d.Snapshot(), false
		}
		d.state = FloatHidden
		d.hiddenByHost = true
		return d.Snapshot(), true
	case "restored":
		if !d.hiddenByHost {
			return d.Snapshot(), false
		}
		d.hiddenByHost = false
		if req.Bounds != nil && req.Bounds.W > 0 && req.Bounds.H > 0 {
			hb := *req.Bounds
			d.hostBounds = &hb
			d.floatBounds = ComputeDockedBounds(hb, d.floatBounds.W, d.floatBounds.H, d.dockEdge, d.dockPolicy, workArea)
		}
		d.state = FloatDocked
		return d.Snapshot(), true
	case "closed":
		if d.state != FloatDocked && !d.hiddenByHost {
			return d.Snapshot(), false
		}
		d.state = FloatHidden
		d.hiddenByHost = false
		d.dockedWindowID = ""
		d.hostBounds = nil
		return d.Snapshot(), true
	default:
		return d.Snapshot(), false
	}
}

// UserDragged records a manual drag by the user. Dragging away transitions to
// FloatDetached; dragging back within MagneticSnapThresholdPx (16px) of the host
// dock edge snaps cleanly back to FloatDocked.
func (d *DockController) UserDragged(newBounds Bounds, workArea Bounds) (DockSnapshot, bool) {
	if newBounds.W > 0 {
		d.floatBounds.W = newBounds.W
	}
	if newBounds.H > 0 {
		d.floatBounds.H = newBounds.H
	}
	d.floatBounds.X = newBounds.X
	d.floatBounds.Y = newBounds.Y

	if d.hostBounds != nil && d.dockedWindowID != "" {
		target := ComputeDockedBounds(*d.hostBounds, d.floatBounds.W, d.floatBounds.H, d.dockEdge, d.dockPolicy, workArea)
		distX := int(math.Abs(float64(newBounds.X - target.X)))
		distY := int(math.Abs(float64(newBounds.Y - target.Y)))
		if distX <= MagneticSnapThresholdPx && distY <= d.hostBounds.H/2 {
			d.floatBounds.X = target.X
			d.state = FloatDocked
			return d.Snapshot(), true // snapped!
		}
	}
	d.state = FloatDetached
	return d.Snapshot(), false
}

// ComputeDockedBounds computes the clamped floating notebook position relative to hostBounds
// inside screen workArea using the outside_or_inner policy.
func ComputeDockedBounds(host Bounds, floatW, floatH int, edge DockEdge, policy DockPolicy, workArea Bounds) Bounds {
	if floatW <= 0 {
		floatW = DefaultFloatWidth
	}
	if floatH <= 0 {
		floatH = DefaultFloatHeight
	}
	if edge == "" || edge == DockEdgeCursor || edge == DockEdgeLast {
		edge = DockEdgeRight
	}
	if policy == "" {
		policy = DockPolicyOutsideOrInner
	}

	// Vertical alignment: align cleanly with top of host window (offset 16px), clamped to workArea.
	y := host.Y + 16
	h := floatH
	if workArea.H > 0 && h > workArea.H-2*InnerDockInsetPx {
		h = max(360, workArea.H-2*InnerDockInsetPx)
	}

	var x int
	switch edge {
	case DockEdgeLeft:
		outsideX := host.X - floatW - OuterDockGapPx
		innerX := host.X + InnerDockInsetPx
		if policy == DockPolicyInnerOnly {
			x = innerX
		} else if policy == DockPolicyOutsideOnly || workArea.W <= 0 || outsideX >= workArea.X {
			x = outsideX
		} else {
			x = innerX
		}
	default: // DockEdgeRight
		outsideX := host.X + host.W + OuterDockGapPx
		innerX := host.X + host.W - floatW - InnerDockInsetPx
		if policy == DockPolicyInnerOnly {
			x = innerX
		} else if policy == DockPolicyOutsideOnly || workArea.W <= 0 || outsideX+floatW <= workArea.X+workArea.W {
			x = outsideX
		} else {
			x = innerX
		}
	}

	if workArea.W > 0 {
		minX := workArea.X
		maxX := workArea.X + workArea.W - floatW
		if maxX < minX {
			x = minX
		} else if x < minX {
			x = minX
		} else if x > maxX {
			x = maxX
		}
	}
	if workArea.H > 0 {
		minY := workArea.Y
		maxY := workArea.Y + workArea.H - h
		if maxY < minY {
			y = minY
		} else if y < minY {
			y = minY
		} else if y > maxY {
			y = maxY
		}
	}

	return Bounds{X: x, Y: y, W: floatW, H: h, DPIScale: host.DPIScale}
}

// HostFormatForApp infers the optimal citation insertion format from the host app
// process identifier and optional active window title.
func HostFormatForApp(appName, windowTitle string) InsertFormat {
	app := strings.ToLower(strings.TrimSpace(appName))
	title := strings.ToLower(strings.TrimSpace(windowTitle))

	switch {
	case strings.Contains(app, "asterlab"),
		strings.Contains(app, "obsidian"),
		strings.Contains(app, "typora"),
		strings.Contains(app, "logseq"):
		return FormatMarkdown
	case strings.Contains(app, "texstudio"),
		strings.Contains(app, "texshop"),
		strings.Contains(app, "lyx"),
		strings.Contains(title, "overleaf"),
		strings.HasSuffix(title, ".tex"),
		strings.Contains(title, ".tex "):
		return FormatLaTeX
	case strings.Contains(app, "winword"),
		strings.Contains(app, "word"),
		strings.Contains(app, "wps"),
		strings.Contains(app, "pages"),
		strings.Contains(app, "soffice"),
		strings.Contains(app, "powerpoint"),
		strings.Contains(app, "keynote"):
		return FormatPlain
	default:
		return FormatMarkdown
	}
}
