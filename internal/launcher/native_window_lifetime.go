package launcher

import (
	"sync"

	"github.com/ivantit66/onebase/internal/i18n/i18nerr"
)

const launcherOwnedWindowEnv = "ONEBASE_LAUNCHER_OWNED_WINDOW"

var errLauncherClosing = i18nerr.Errorf("Лаунчер завершает работу. Откройте OneBase снова.")

type nativeWindowLifetime struct {
	mu       sync.Mutex
	open     int
	closing  bool
	requests chan struct{}
}

func (l *nativeWindowLifetime) start(start func() error, wait func() error) error {
	if l == nil {
		if err := start(); err != nil {
			return err
		}
		go func() { _ = wait() }()
		return nil
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closing {
		return errLauncherClosing
	}
	if err := start(); err != nil {
		return err
	}
	l.open++
	go func() {
		_ = wait()
		l.mu.Lock()
		defer l.mu.Unlock()
		l.open--
		if l.open == 0 && !l.closing {
			l.closing = true
			l.requests <- struct{}{}
		}
	}()
	return nil
}

func (l *nativeWindowLifetime) beginLauncherClose() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.open != 0 {
		return false
	}
	l.closing = true
	return true
}

func (l *nativeWindowLifetime) cancelLauncherClose() {
	l.mu.Lock()
	defer l.mu.Unlock()
	// The click on the main window can race with the final child's message.
	// A user's cancellation also cancels that pending automatic close.
	if l.closing {
		select {
		case <-l.requests:
		default:
		}
	}
	l.closing = false
}

func (l *nativeWindowLifetime) closePending() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.closing && l.open == 0
}

func (l *nativeWindowLifetime) canActivateLauncher() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.open == 0 && !l.closing
}
