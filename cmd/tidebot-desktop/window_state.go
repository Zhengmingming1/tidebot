package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

const (
	// The WebUI is laid out for 1024×655 logical pixels; below that pages crowd.
	minWindowWidth  = 1024
	minWindowHeight = 655
	// A restored window must keep at least this share of its area, and part of its
	// title bar, on some display's work area; otherwise it is placed like a first start.
	restoreMinVisible = 0.5
	titleBarHeight    = 32
	windowStateFile   = "desktop-window.json"
	windowStateSave   = 500 * time.Millisecond
	windowStateFormat = 1
)

// windowState is the window's normal (not maximised) frame in logical pixels, in
// the same desktop coordinates as application.Screen (may be negative on
// multi-monitor setups), plus whether it was maximised.
type windowState struct {
	Version   int  `json:"version"`
	X         int  `json:"x"`
	Y         int  `json:"y"`
	Width     int  `json:"width"`
	Height    int  `json:"height"`
	Maximised bool `json:"maximised,omitempty"`
}

func (s windowState) rect() application.Rect {
	return application.Rect{X: s.X, Y: s.Y, Width: s.Width, Height: s.Height}
}

// minWindowSize is the design minimum, relaxed to the work area on smaller displays.
func minWindowSize(work application.Rect) (width, height int) {
	clamp := func(want, avail int) int {
		if avail <= 0 {
			return want
		}
		return min(want, avail)
	}
	return clamp(minWindowWidth, work.Width), clamp(minWindowHeight, work.Height)
}

// loadWindowState reads the saved frame; a missing, unreadable, corrupt, or
// implausible file is ignored (ok=false) so the default placement applies.
func loadWindowState(path string) (windowState, bool) {
	b, err := os.ReadFile(path)
	if err != nil || len(b) > 4096 {
		return windowState{}, false
	}
	var s windowState
	if json.Unmarshal(b, &s) != nil || s.Version != windowStateFormat {
		return windowState{}, false
	}
	const limit = 1 << 20 // far outside any desktop: treat as corrupt
	if s.Width <= 0 || s.Height <= 0 || s.Width > limit || s.Height > limit ||
		s.X < -limit || s.X > limit || s.Y < -limit || s.Y > limit {
		return windowState{}, false
	}
	return s, true
}

// saveWindowState writes atomically (temp file in the same folder, then rename),
// so a crash mid-write never leaves a half file behind.
func saveWindowState(path string, s windowState) error {
	s.Version = windowStateFormat
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".desktop-window-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, werr := f.Write(b)
	if werr == nil {
		werr = f.Sync()
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp, path)
	}
	if werr != nil {
		_ = os.Remove(tmp)
	}
	return werr
}

func intersectArea(a, b application.Rect) int {
	w := min(a.X+a.Width, b.X+b.Width) - max(a.X, b.X)
	h := min(a.Y+a.Height, b.Y+b.Height) - max(a.Y, b.Y)
	if w <= 0 || h <= 0 {
		return 0
	}
	return w * h
}

func validScreen(s *application.Screen) bool {
	return s != nil && s.WorkArea.Width > 0 && s.WorkArea.Height > 0
}

// restoreWindowFrame decides where a saved window goes. It returns ok=false when
// the saved frame's display is gone or too little of it (or none of its title
// bar) would be visible, so the caller falls back to the default centred size.
// Otherwise the frame is clamped between the minimum size and the work area of
// the display holding most of it, and shifted fully inside that work area.
func restoreWindowFrame(s windowState, screens []*application.Screen) (application.Rect, *application.Screen, bool) {
	r := s.rect()
	if r.Width <= 0 || r.Height <= 0 {
		return application.Rect{}, nil, false
	}
	var best *application.Screen
	bestArea, visible, titleVisible := 0, 0, false
	title := application.Rect{X: r.X, Y: r.Y, Width: r.Width, Height: min(titleBarHeight, r.Height)}
	for _, sc := range screens {
		if !validScreen(sc) {
			continue
		}
		a := intersectArea(r, sc.WorkArea)
		visible += a // displays never overlap in desktop coordinates
		if intersectArea(title, sc.WorkArea) > 0 {
			titleVisible = true
		}
		if a > bestArea {
			best, bestArea = sc, a
		}
	}
	if best == nil || !titleVisible || float64(visible) < restoreMinVisible*float64(r.Width)*float64(r.Height) {
		return application.Rect{}, nil, false
	}
	wa := best.WorkArea
	minW, minH := minWindowSize(wa)
	r.Width = min(max(r.Width, minW), wa.Width)
	r.Height = min(max(r.Height, minH), wa.Height)
	r.X = min(max(r.X, wa.X), wa.X+wa.Width-r.Width)
	r.Y = min(max(r.Y, wa.Y), wa.Y+wa.Height-r.Height)
	return r, best, true
}

// trackedWindow is what the saver reads from the live window.
type trackedWindow interface {
	Bounds() application.Rect
	IsMaximised() bool
	IsMinimised() bool
	IsFullscreen() bool
}

// windowStateSaver debounces window move/resize/maximise events into one write.
// It keeps the last normal frame in memory, so a maximised, minimised, or
// fullscreen window still saves the frame it returns to.
type windowStateSaver struct {
	path  string
	win   trackedWindow
	delay time.Duration
	write func(string, windowState) error

	mu      sync.Mutex
	timer   *time.Timer
	state   windowState
	known   bool
	written windowState
	stopped bool
}

func newWindowStateSaver(path string, win trackedWindow, initial windowState, known bool) *windowStateSaver {
	initial.Version = windowStateFormat
	return &windowStateSaver{path: path, win: win, delay: windowStateSave, write: saveWindowState, state: initial, known: known, written: initial}
}

// changed schedules a save; repeated calls within the delay coalesce.
func (s *windowStateSaver) changed() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return
	}
	if s.timer != nil {
		s.timer.Stop()
	}
	s.timer = time.AfterFunc(s.delay, s.flush)
}

// capture reads the live window into the in-memory state.
func (s *windowStateSaver) capture() {
	if s.win.IsMinimised() || s.win.IsFullscreen() {
		return // keep the last normal frame and maximised flag
	}
	maxed := s.win.IsMaximised()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.Maximised = maxed
	if maxed {
		return
	}
	b := s.win.Bounds()
	if b.Width <= 0 || b.Height <= 0 {
		return // window gone (shutdown) or not realised yet
	}
	s.state.X, s.state.Y, s.state.Width, s.state.Height = b.X, b.Y, b.Width, b.Height
	s.known = true
}

func (s *windowStateSaver) flush() {
	s.capture()
	s.persist()
}

func (s *windowStateSaver) persist() {
	s.mu.Lock()
	st, known, same := s.state, s.known, s.state == s.written
	s.mu.Unlock()
	if !known || same {
		return
	}
	if err := s.write(s.path, st); err == nil {
		s.mu.Lock()
		s.written = st
		s.mu.Unlock()
	}
}

// stop cancels a pending timer and writes what is already known, without
// touching the (possibly destroyed) window. Later events are ignored.
func (s *windowStateSaver) stop() {
	s.mu.Lock()
	pending := s.timer != nil && s.timer.Stop()
	s.stopped = true
	s.mu.Unlock()
	if pending {
		s.persist()
	}
}
