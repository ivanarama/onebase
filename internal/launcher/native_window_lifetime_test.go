package launcher

import (
	"errors"
	"testing"
	"time"
)

func TestCloseWithLastNativeWindow(t *testing.T) {
	lifetime := &nativeWindowLifetime{requests: make(chan struct{}, 1)}
	first, second := make(chan struct{}), make(chan struct{})
	for _, window := range []chan struct{}{first, second} {
		if err := lifetime.start(func() error { return nil }, func() error { <-window; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	if lifetime.beginLauncherClose() {
		t.Fatal("main window would exit with active Enterprise windows")
	}
	close(first)
	if lifetime.beginLauncherClose() {
		t.Fatal("closing one window would exit with the other window active")
	}
	close(second)
	select {
	case <-lifetime.requests:
	case <-time.After(5 * time.Second):
		t.Fatal("last Enterprise window did not request launcher exit")
	}
	if !lifetime.closePending() {
		t.Fatal("last window exit must remain pending until handled")
	}
	if err := lifetime.start(func() error { t.Error("started window while closing"); return nil }, func() error { return nil }); !errors.Is(err, errLauncherClosing) {
		t.Fatalf("got %v, want launcher closing", err)
	}

	lifetime.cancelLauncherClose()
	if lifetime.closePending() {
		t.Fatal("cancellation did not clear pending exit")
	}
	expected := errors.New("launch failed")
	if err := lifetime.start(func() error { return expected }, func() error { return nil }); !errors.Is(err, expected) {
		t.Fatalf("got %v, want start failure", err)
	}
	if !lifetime.beginLauncherClose() {
		t.Fatal("failed process start was registered as an open window")
	}
}
