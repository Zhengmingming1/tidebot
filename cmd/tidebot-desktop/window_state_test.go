package main

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

var (
	primaryScreen = &application.Screen{ID: "1", IsPrimary: true,
		Bounds:   application.Rect{Width: 1920, Height: 1080},
		WorkArea: application.Rect{Y: 25, Width: 1920, Height: 1015}}
	leftScreen = &application.Screen{ID: "2",
		Bounds:   application.Rect{X: -1440, Y: -100, Width: 1440, Height: 900},
		WorkArea: application.Rect{X: -1440, Y: -100, Width: 1440, Height: 860}}
	smallScreen = &application.Screen{ID: "3", IsPrimary: true,
		Bounds:   application.Rect{Width: 1366, Height: 768},
		WorkArea: application.Rect{Width: 1366, Height: 600}}
)

func TestMinWindowSize(t *testing.T) {
	for _, tt := range []struct {
		work   application.Rect
		wW, wH int
	}{
		{application.Rect{Width: 1920, Height: 1015}, 1024, 655},
		{application.Rect{Width: 1366, Height: 600}, 1024, 600},
		{application.Rect{Width: 900, Height: 1400}, 900, 655},
		{application.Rect{}, 1024, 655},
	} {
		if w, h := minWindowSize(tt.work); w != tt.wW || h != tt.wH {
			t.Errorf("minWindowSize(%v) = %d×%d, want %d×%d", tt.work, w, h, tt.wW, tt.wH)
		}
	}
}

func TestRestoreWindowFrame(t *testing.T) {
	screens := []*application.Screen{primaryScreen, leftScreen}
	tests := []struct {
		name    string
		saved   windowState
		screens []*application.Screen
		ok      bool
		want    application.Rect
		on      *application.Screen
	}{
		{"same place on primary", windowState{X: 200, Y: 100, Width: 1440, Height: 900}, screens, true, application.Rect{X: 200, Y: 100, Width: 1440, Height: 900}, primaryScreen},
		{"negative coordinates on left display", windowState{X: -1300, Y: -50, Width: 1200, Height: 760}, screens, true, application.Rect{X: -1300, Y: -50, Width: 1200, Height: 760}, leftScreen},
		{"left display unplugged", windowState{X: -1300, Y: -50, Width: 1200, Height: 760}, []*application.Screen{primaryScreen}, false, application.Rect{}, nil},
		{"mostly off screen", windowState{X: 1500, Y: 100, Width: 1280, Height: 820}, screens, false, application.Rect{}, nil},
		{"title bar above every display", windowState{X: 100, Y: -40 - 200, Width: 1280, Height: 1200}, []*application.Screen{primaryScreen}, false, application.Rect{}, nil},
		{"partly off: shifted inside", windowState{X: 900, Y: 300, Width: 1280, Height: 820}, screens, true, application.Rect{X: 640, Y: 220, Width: 1280, Height: 820}, primaryScreen},
		{"smaller than minimum grows", windowState{X: 10, Y: 30, Width: 600, Height: 400}, screens, true, application.Rect{X: 10, Y: 30, Width: 1024, Height: 655}, primaryScreen},
		{"larger than work area shrinks", windowState{X: 0, Y: 0, Width: 1400, Height: 760}, []*application.Screen{smallScreen}, true, application.Rect{X: 0, Y: 0, Width: 1366, Height: 600}, smallScreen},
		{"no usable displays", windowState{X: 0, Y: 0, Width: 1280, Height: 820}, []*application.Screen{nil, {}}, false, application.Rect{}, nil},
		{"empty frame", windowState{}, screens, false, application.Rect{}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, on, ok := restoreWindowFrame(tt.saved, tt.screens)
			if ok != tt.ok || got != tt.want || on != tt.on {
				t.Fatalf("restore = %v on %v ok=%v, want %v on %v ok=%v", got, on, ok, tt.want, tt.on, tt.ok)
			}
			if ok {
				minW, minH := minWindowSize(on.WorkArea)
				wa := on.WorkArea
				if got.Width < minW || got.Height < minH || got.X < wa.X || got.Y < wa.Y || got.X+got.Width > wa.X+wa.Width || got.Y+got.Height > wa.Y+wa.Height {
					t.Fatalf("restored %v not within %v with min %d×%d", got, wa, minW, minH)
				}
			}
		})
	}
}

func TestWindowStateFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", windowStateFile)
	if _, ok := loadWindowState(path); ok {
		t.Fatal("missing file must be ignored")
	}
	want := windowState{X: -1300, Y: -50, Width: 1200, Height: 760, Maximised: true}
	if err := saveWindowState(path, want); err != nil {
		t.Fatal(err)
	}
	got, ok := loadWindowState(path)
	want.Version = windowStateFormat
	if !ok || got != want {
		t.Fatalf("load = %+v %v, want %+v", got, ok, want)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "sub", ".desktop-window-*")); len(left) != 0 {
		t.Fatalf("temp files left: %v", left)
	}
	for name, body := range map[string]string{
		"corrupt":   `{"version":1,"x":`,
		"version":   `{"version":99,"x":0,"y":0,"width":1280,"height":820}`,
		"zero size": `{"version":1,"x":0,"y":0,"width":0,"height":820}`,
		"huge":      `{"version":1,"x":99999999,"y":0,"width":1280,"height":820}`,
		"not json":  "\x00\x01",
	} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, ok := loadWindowState(path); ok {
			t.Errorf("%s file must be ignored", name)
		}
	}
}

type trackedStub struct {
	mu                   sync.Mutex
	b                    application.Rect
	max, min, fullscreen bool
}

func (w *trackedStub) Bounds() application.Rect { w.mu.Lock(); defer w.mu.Unlock(); return w.b }
func (w *trackedStub) IsMaximised() bool        { w.mu.Lock(); defer w.mu.Unlock(); return w.max }
func (w *trackedStub) IsMinimised() bool        { w.mu.Lock(); defer w.mu.Unlock(); return w.min }
func (w *trackedStub) IsFullscreen() bool       { w.mu.Lock(); defer w.mu.Unlock(); return w.fullscreen }
func (w *trackedStub) set(f func(*trackedStub)) { w.mu.Lock(); f(w); w.mu.Unlock() }

func TestWindowStateSaverDebouncesAndKeepsNormalFrame(t *testing.T) {
	win := &trackedStub{b: application.Rect{X: 10, Y: 20, Width: 1300, Height: 800}}
	var mu sync.Mutex
	var writes []windowState
	s := newWindowStateSaver("unused", win, windowState{}, false)
	s.delay = 20 * time.Millisecond
	s.write = func(_ string, st windowState) error { mu.Lock(); writes = append(writes, st); mu.Unlock(); return nil }
	count := func() int { mu.Lock(); defer mu.Unlock(); return len(writes) }
	last := func() windowState { mu.Lock(); defer mu.Unlock(); return writes[len(writes)-1] }

	for i := 0; i < 10; i++ { // a drag: many events, one write
		win.set(func(w *trackedStub) { w.b.X = 10 + i })
		s.changed()
		time.Sleep(2 * time.Millisecond)
	}
	waitFor(t, func() bool { return count() == 1 })
	if got := last(); got.X != 19 || got.Width != 1300 || got.Maximised {
		t.Fatalf("debounced write = %+v", got)
	}

	// Maximised: keep the normal frame, set the flag (the maximised bounds are not saved).
	win.set(func(w *trackedStub) { w.max = true; w.b = application.Rect{Width: 1920, Height: 1015} })
	s.changed()
	waitFor(t, func() bool { return count() == 2 })
	if got := last(); !got.Maximised || got.X != 19 || got.Width != 1300 {
		t.Fatalf("maximised write = %+v", got)
	}

	// Minimised (Windows reports -32000 bounds): nothing changes, nothing written.
	win.set(func(w *trackedStub) {
		w.min = true
		w.b = application.Rect{X: -32000, Y: -32000, Width: 160, Height: 28}
	})
	s.changed()
	time.Sleep(60 * time.Millisecond)
	if count() != 2 {
		t.Fatalf("minimised window must not be saved: %+v", writes)
	}

	// Restored, then the app quits before the timer fires: stop writes it without the window.
	win.set(func(w *trackedStub) {
		w.min, w.max = false, false
		w.b = application.Rect{X: 50, Y: 60, Width: 1440, Height: 900}
	})
	s.flush()
	if got := last(); got.Maximised || got.X != 50 || got.Width != 1440 {
		t.Fatalf("restored write = %+v", got)
	}
	n := count()
	s.stop()
	s.changed() // after stop: ignored
	time.Sleep(60 * time.Millisecond)
	if count() != n {
		t.Fatal("no writes after stop")
	}
}

func TestWindowStateSaverSkipsDestroyedWindow(t *testing.T) {
	win := &trackedStub{} // Bounds() of a destroyed window is the zero Rect
	s := newWindowStateSaver("unused", win, windowState{X: 1, Y: 2, Width: 1280, Height: 820}, true)
	wrote := false
	s.write = func(string, windowState) error { wrote = true; return nil }
	s.flush()
	if wrote {
		t.Fatal("unchanged known state must not be rewritten, and a zero frame must not replace it")
	}
}

func TestPlaceInitialWindow(t *testing.T) {
	screens := []*application.Screen{primaryScreen, leftScreen}
	t.Run("restores saved frame and maximise flag", func(t *testing.T) {
		win := &initialWindowStub{current: primaryScreen}
		maxed := placeInitialWindow(win, screens, windowState{X: -1300, Y: -50, Width: 1200, Height: 760, Maximised: true}, true)
		if !maxed || win.bounds == nil || *win.bounds != (application.Rect{X: -1300, Y: -50, Width: 1200, Height: 760}) || win.sets != 0 {
			t.Fatalf("restore: max=%v bounds=%v sets=%d", maxed, win.bounds, win.sets)
		}
		if win.minW != 1024 || win.minH != 655 {
			t.Fatalf("min size %d×%d", win.minW, win.minH)
		}
	})
	t.Run("falls back to default when display is gone", func(t *testing.T) {
		win := &initialWindowStub{current: primaryScreen}
		maxed := placeInitialWindow(win, []*application.Screen{primaryScreen}, windowState{X: -1300, Y: -50, Width: 1200, Height: 760, Maximised: true}, true)
		if maxed || win.bounds != nil || win.width != 1280 || win.height != 820 || win.centered != primaryScreen {
			t.Fatalf("fallback: max=%v bounds=%v size=%d×%d", maxed, win.bounds, win.width, win.height)
		}
	})
	t.Run("short display relaxes the minimum", func(t *testing.T) {
		win := &initialWindowStub{current: smallScreen}
		placeInitialWindow(win, []*application.Screen{smallScreen}, windowState{}, false)
		if win.minW != 1024 || win.minH != 600 {
			t.Fatalf("min size %d×%d", win.minW, win.minH)
		}
	})
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
