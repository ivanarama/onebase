//go:build webview

package launcher

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	webview "github.com/webview/webview_go"
)

var (
	user32              = syscall.NewLazyDLL("user32.dll")
	procSetFgWnd        = user32.NewProc("SetForegroundWindow")
	procShowWindow      = user32.NewProc("ShowWindow")
	procSetWndPos       = user32.NewProc("SetWindowPos")
	procMessageBox      = user32.NewProc("MessageBoxW")
	procCallWndProc     = user32.NewProc("CallWindowProcW")
	procDefWndProc      = user32.NewProc("DefWindowProcW")
	procPostMessage     = user32.NewProc("PostMessageW")
	procPostThreadMsg   = user32.NewProc("PostThreadMessageW")
	procPostQuitMessage = user32.NewProc("PostQuitMessage")
	procSetWndLongPtr   = user32.NewProc("SetWindowLongPtrW")
	procSetWndLong      = user32.NewProc("SetWindowLongW")
	kernel32            = syscall.NewLazyDLL("kernel32.dll")
	procCurrentThreadID = kernel32.NewProc("GetCurrentThreadId")
	closeHookCallback   = syscall.NewCallback(launcherWndProc)
	activeWindowSession atomic.Pointer[windowSession]
)

const (
	swHide        = 0
	swRestore     = 9
	hwndTopmost   = ^uintptr(0) // -1
	hwndNoTopmost = ^uintptr(1) // -2
	swpNoMove     = 0x0002
	swpNoSize     = 0x0001

	gwlpWndProc = ^uintptr(3) // GWLP_WNDPROC = -4

	wmClose     = 0x0010
	wmQuit      = 0x0012
	wmNCDestroy = 0x0082
	wmApp       = 0x8000

	// Private messages are sent only to the subclassed top-level launcher HWND.
	wmCloseStopTimeout  = wmApp + 0x151
	wmCloseStopFinished = wmApp + 0x152
	wmActivateLauncher  = wmApp + 0x153
	wmLastNativeWindow  = wmApp + 0x154

	mbYesNoCancel   = 0x00000003
	mbIconError     = 0x00000010
	mbIconQuestion  = 0x00000020
	mbIconWarning   = 0x00000030
	mbSetForeground = 0x00010000
	idYes           = 6
	idNo            = 7

	closeStopTimeout   = 60 * time.Second
	closeStateTimeout  = 5 * time.Second
	closeFailureNotice = 5 * time.Second
)

type windowPhase uint8

const (
	windowIdle windowPhase = iota
	windowCheckingClose
	windowStopping
	windowTerminating
	windowEnded
)

// windowSession is the sole owner of a native window's close lifecycle.
//
// The Win32 callback and OpenWindow cleanup run on the locked UI thread. The
// done watcher and stop workers never retain or call the C++ webview object;
// they communicate through the UI thread's queue and are joined before
// Destroy. This keeps a late /quit or StopAll result from touching freed native
// memory.
type windowSession struct {
	mu sync.Mutex

	hwnd       uintptr
	uiThreadID uint32
	cc         CloseCoordinator
	lifetime   *nativeWindowLifetime
	property   *uint16 // UI-thread only

	phase    windowPhase
	runEnded bool

	origWndProc   uintptr
	hookInstalled bool // UI-thread only

	stopErr      error
	stopSkipped  []RunningBase
	stopTimedOut bool
	timeoutAck   chan struct{}

	runEndedCh   chan struct{}
	runEndedOnce sync.Once
	workers      sync.WaitGroup

	doneCancel chan struct{}
	doneExited chan struct{}
}

func newWindowSession(hwnd uintptr, uiThreadID uint32, cc CloseCoordinator) *windowSession {
	return &windowSession{
		hwnd:       hwnd,
		uiThreadID: uiThreadID,
		cc:         cc,
		phase:      windowIdle,
		runEndedCh: make(chan struct{}),
	}
}

// OpenWindow opens the launcher in a native webview window and blocks until
// the window is closed or done is closed (via /quit).
// MUST be called from the main goroutine; webview requires the main OS thread.
func OpenWindow(url, title string, done <-chan struct{}, cc CloseCoordinator) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	// false = production mode; debug mode can fail silently when launched via
	// ShellExecute (double-click from Explorer).
	w := webview.New(false)
	w.SetTitle(title)
	w.SetSize(900, 600, webview.HintNone)
	w.Init(`window.addEventListener('load', function(){ window.focus(); });`)
	w.Navigate(url)

	// The vendored Win32 backend creates and shows its HWND synchronously in
	// webview.New. Install the hook now, on the owning UI thread, before Run can
	// process even the first WM_CLOSE.
	hwnd := uintptr(w.Window())
	threadID, _, _ := procCurrentThreadID.Call()
	session := newWindowSession(hwnd, uint32(threadID), cc)
	if server, ok := cc.(*Server); ok {
		session.lifetime = server.nativeWindow
	}
	if hwnd != 0 {
		if err := session.installCloseHook(); err != nil {
			respondLog().Warn("не удалось перехватить закрытие окна лаунчера", "err", err)
		}
		kind := mainLauncherWindow
		if cc == nil {
			kind = enterpriseLauncherWindow
		}
		if session.hookInstalled && (cc != nil || os.Getenv(launcherOwnedWindowEnv) == "1") {
			session.property = launcherWindowProperty()
			if session.property != nil {
				procSetWindowProp.Call(hwnd, uintptr(unsafe.Pointer(session.property)), kind)
			}
		}
		bringWindowToFront(hwnd)
	}

	session.startDoneWatcher(done)
	w.Run()

	// The UI cleanup waits only for workers that can post to this window. In the opt-in
	// close mode the database stop worker owns only the server and can continue
	// while the window and launcher exit.
	session.markRunEnded()
	session.stopDoneWatcher()
	session.workers.Wait()
	session.uninstallCloseHook()
	session.reset()
	w.Destroy()
	return nil
}

func bringWindowToFront(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	procSetWndPos.Call(hwnd, hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize)
	procShowWindow.Call(hwnd, swRestore)
	procSetFgWnd.Call(hwnd)
	procSetWndPos.Call(hwnd, hwndNoTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize)
}

func (s *windowSession) installCloseHook() error {
	if s.hwnd == 0 {
		return fmt.Errorf("native HWND is unavailable")
	}
	if activeWindowSession.Load() != nil {
		return fmt.Errorf("another launcher close hook is still active")
	}

	orig, err := setWindowLongPtr(s.hwnd, gwlpWndProc, closeHookCallback)
	if orig == 0 {
		return err
	}
	s.origWndProc = orig
	s.hookInstalled = true
	if !activeWindowSession.CompareAndSwap(nil, s) {
		_, restoreErr := setWindowLongPtr(s.hwnd, gwlpWndProc, orig)
		s.hookInstalled = false
		if restoreErr != nil {
			return fmt.Errorf("close hook raced with another window; restore: %w", restoreErr)
		}
		return fmt.Errorf("close hook raced with another window")
	}
	return nil
}

// uninstallCloseHook runs only on the owning UI thread. It is safe both from
// WM_NCDESTROY and from the orderly WM_QUIT -> Run return path.
func (s *windowSession) uninstallCloseHook() {
	if s.property != nil {
		procRemoveWindowProp.Call(s.hwnd, uintptr(unsafe.Pointer(s.property)))
		s.property = nil
	}
	if !s.hookInstalled {
		activeWindowSession.CompareAndSwap(s, nil)
		return
	}
	hwnd, orig := s.hwnd, s.origWndProc
	if hwnd != 0 && orig != 0 {
		if _, err := setWindowLongPtr(hwnd, gwlpWndProc, orig); err != nil {
			respondLog().Warn("не удалось восстановить обработчик окна лаунчера", "err", err)
		}
	}
	s.hookInstalled = false
	activeWindowSession.CompareAndSwap(s, nil)
}

// setWindowLongPtr uses SetWindowLongW on 32-bit Windows, where
// SetWindowLongPtrW is a preprocessor alias and is not exported by user32.dll.
func setWindowLongPtr(hwnd, index, value uintptr) (uintptr, error) {
	proc := procSetWndLongPtr
	if err := proc.Find(); err != nil {
		proc = procSetWndLong
		if err := proc.Find(); err != nil {
			return 0, err
		}
	}
	ret, _, callErr := proc.Call(hwnd, index, value)
	if ret == 0 {
		return 0, win32CallError("SetWindowLongPtrW", callErr)
	}
	return ret, nil
}

func launcherWndProc(hwnd, msg, wparam, lparam uintptr) uintptr {
	s := activeWindowSession.Load()
	if s == nil || s.hwnd != hwnd {
		ret, _, _ := procDefWndProc.Call(hwnd, msg, wparam, lparam)
		return ret
	}

	orig := s.origWndProc
	switch msg {
	case wmClose:
		if s.handleWindowClose() {
			return 0
		}
	case wmActivateLauncher:
		if !s.canActivate() {
			return windowActivationClosing
		}
		procShowWindow.Call(hwnd, swRestore)
		if focused, _, _ := procSetFgWnd.Call(hwnd); focused == 0 {
			procFlashWindow.Call(hwnd, 1)
		}
		if !s.canActivate() {
			return windowActivationClosing
		}
		return windowActivationAccepted
	case wmLastNativeWindow:
		if s.lifetime != nil && s.lifetime.closePending() && !s.handleWindowClose() {
			ret, _, _ := procCallWndProc.Call(orig, hwnd, wmClose, 0, 0)
			return ret
		}
		return 0
	case wmCloseStopTimeout:
		s.handleStopTimeout()
		return 0
	case wmCloseStopFinished:
		s.handleStopFinished()
		return 0
	case wmNCDestroy:
		// Remove instance subclassing in reverse order while the HWND is still
		// valid. Call the saved procedure explicitly for this final message.
		s.uninstallCloseHook()
		s.markRunEnded()
		ret, _, _ := procCallWndProc.Call(orig, hwnd, msg, wparam, lparam)
		return ret
	}

	ret, _, _ := procCallWndProc.Call(orig, hwnd, msg, wparam, lparam)
	return ret
}

// handleWindowClose returns true when WM_CLOSE must be swallowed.
func (s *windowSession) handleWindowClose() bool {
	if !s.beginCloseCheck() {
		return true
	}
	if s.cc == nil {
		s.allowClose()
		return false
	}

	if s.lifetime != nil && !s.lifetime.beginLauncherClose() {
		procShowWindow.Call(s.hwnd, swHide)
		s.cancelCloseCheck()
		return true
	}

	running, policy, err := s.closeState()
	if err != nil {
		lang := currentLang()
		if s.lifetime != nil {
			s.finishFailedClose(closeStateErrorReason(lang, err))
			return true
		}
		showNativeError(s.hwnd, closeStateErrorText(lang, err), tr(lang, "Ошибка"))
		s.cancelCloseCheck()
		return true
	}

	plan, warnUnverified := planForRuntimeClose(policy, running)
	switch plan {
	case planKeepRunning:
		if warnUnverified {
			lang := currentLang()
			showNativeWarning(s.hwnd, skippedBasesText(lang, running), tr(lang, "Закрытие окна информационных баз"))
		}
		s.allowClose()
		return false
	case planStopAll:
		s.startStop()
		return true
	}

	lang := currentLang()
	answer, err := nativeMessageBox(s.hwnd, closeDialogText(lang, running),
		tr(lang, "Закрытие окна информационных баз"),
		mbYesNoCancel|mbIconQuestion|mbSetForeground)
	if err != nil {
		respondLog().Warn("не удалось показать вопрос при закрытии лаунчера", "err", err)
		if s.lifetime != nil {
			s.finishFailedClose(closeStateErrorReason(lang, err))
			return true
		}
		s.cancelCloseCheck()
		return true
	}
	switch answer {
	case idYes:
		s.allowClose()
		return false
	case idNo:
		s.startStop()
		return true
	default: // Cancel, Esc, the dialog's X, or an unknown result.
		if s.lifetime != nil {
			s.lifetime.cancelLauncherClose()
		}
		s.cancelCloseCheck()
		return true
	}
}

func (s *windowSession) closeState() ([]RunningBase, string, error) {
	if s.lifetime == nil {
		return s.cc.CloseState()
	}
	type outcome struct {
		bases  []RunningBase
		policy string
		err    error
	}
	cc := s.cc
	results := make(chan outcome, 1)
	go func() {
		bases, policy, err := cc.CloseState()
		results <- outcome{bases, policy, err}
	}()
	timer := time.NewTimer(closeStateTimeout)
	defer timer.Stop()
	select {
	case out := <-results:
		return out.bases, out.policy, out.err
	case <-timer.C:
		seconds := int(closeStateTimeout / time.Second)
		if isEnglishLang(currentLang()) {
			return nil, "", fmt.Errorf("no response within %d seconds", seconds)
		}
		return nil, "", fmt.Errorf("ответ не получен за %d с", seconds)
	}
}

func (s *windowSession) finishFailedClose(message string) {
	s.mu.Lock()
	s.phase = windowTerminating
	s.mu.Unlock()
	bringWindowToFront(s.hwnd)
	deadline := time.AfterFunc(closeFailureNotice, func() { os.Exit(1) })
	showNativeError(s.hwnd, message+closeFailureExitText(currentLang()), tr(currentLang(), "Ошибка"))
	deadline.Stop()
	procPostQuitMessage.Call(0)
}

func (s *windowSession) canActivate() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.phase == windowIdle && (s.lifetime == nil || s.lifetime.canActivateLauncher())
}

func (l *nativeWindowLifetime) canActivateLauncher() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.open == 0 && !l.closing
}

// setActivationClosing is called by the owning UI thread. A signaling process
// can see shutdown even while that thread is waiting on a close-state check.
func (s *windowSession) setActivationClosing(closing bool) {
	if s.property == nil {
		return
	}
	kind := mainLauncherWindow
	if s.cc == nil {
		kind = enterpriseLauncherWindow
	}
	if closing {
		kind += closingLauncherWindow - mainLauncherWindow
	}
	procSetWindowProp.Call(s.hwnd, uintptr(unsafe.Pointer(s.property)), kind)
}

func (s *windowSession) beginCloseCheck() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runEnded || s.phase != windowIdle {
		return false
	}
	s.phase = windowCheckingClose
	s.setActivationClosing(true)
	return true
}

func (s *windowSession) allowClose() {
	s.mu.Lock()
	if s.phase == windowCheckingClose {
		s.phase = windowTerminating
	}
	s.mu.Unlock()
}

func (s *windowSession) cancelCloseCheck() {
	s.mu.Lock()
	if s.phase == windowCheckingClose {
		s.phase = windowIdle
		s.setActivationClosing(false)
	}
	s.mu.Unlock()
}

// startStop hides the window and starts the database shutdown. The default
// policy joins the stop worker. The opt-in close mode can exit after displaying
// a timeout because the stop worker does not reference the native window.
func (s *windowSession) startStop() {
	s.mu.Lock()
	if s.runEnded || s.phase != windowCheckingClose {
		s.mu.Unlock()
		return
	}
	s.phase = windowStopping
	s.stopErr = nil
	s.stopSkipped = nil
	s.stopTimedOut = false
	s.timeoutAck = make(chan struct{}, 1)
	cc := s.cc
	joinedStop := s.lifetime == nil
	s.workers.Add(1)
	if joinedStop {
		s.workers.Add(1)
	}
	s.mu.Unlock()

	procShowWindow.Call(s.hwnd, swHide)
	result := make(chan stopOutcome, 1)
	stop := func() {
		skipped, err := cc.StopAllBases()
		result <- stopOutcome{skipped: skipped, err: err}
	}
	if joinedStop {
		go func() {
			defer s.workers.Done()
			stop()
		}()
	} else {
		// The coordinator owns only the server. It can finish after the UI
		// loop returns without using a window handle or blocking shutdown.
		go stop()
	}
	go func() {
		defer s.workers.Done()
		s.monitorStop(result)
	}()
}

// stopOutcome — результат StopAllBases: базы, оставшиеся работать на чужом
// порту, отделены от настоящей ошибки остановки.
type stopOutcome struct {
	skipped []RunningBase
	err     error
}

func (s *windowSession) monitorStop(result <-chan stopOutcome) {
	timer := time.NewTimer(closeStopTimeout)
	defer timer.Stop()

	select {
	case out := <-result:
		s.recordStopResult(out)
		if postErr := s.postWindowMessage(wmCloseStopFinished); postErr != nil {
			respondLog().Warn("не удалось обработать результат остановки баз", "err", postErr)
		}
		return
	case <-timer.C:
		s.mu.Lock()
		if s.runEnded || s.phase != windowStopping {
			s.mu.Unlock()
			if s.lifetime == nil {
				<-result
			}
			return
		}
		s.stopTimedOut = true
		ack := s.timeoutAck
		s.mu.Unlock()
		if err := s.postWindowMessage(wmCloseStopTimeout); err != nil {
			respondLog().Warn("не удалось показать таймаут остановки баз", "err", err)
			if s.lifetime != nil {
				os.Exit(1)
			}
			select {
			case ack <- struct{}{}:
			default:
			}
		}
		if s.lifetime != nil {
			return
		}

		// Do not allow a completion event to re-enter the timeout MessageBox.
		select {
		case <-ack:
		case <-s.runEndedCh:
		}
		s.recordStopResult(<-result)
		if postErr := s.postWindowMessage(wmCloseStopFinished); postErr != nil {
			respondLog().Warn("не удалось обработать результат остановки баз после таймаута", "err", postErr)
		}
	}
}

func (s *windowSession) recordStopResult(out stopOutcome) {
	s.mu.Lock()
	s.stopErr = out.err
	s.stopSkipped = out.skipped
	s.mu.Unlock()
}

func (s *windowSession) postWindowMessage(msg uintptr) error {
	s.mu.Lock()
	if s.runEnded {
		s.mu.Unlock()
		return nil
	}
	hwnd := s.hwnd
	s.mu.Unlock()
	ret, _, callErr := procPostMessage.Call(hwnd, msg, 0, 0)
	if ret == 0 {
		return win32CallError("PostMessageW", callErr)
	}
	return nil
}

func (s *windowSession) handleStopTimeout() {
	s.mu.Lock()
	if s.runEnded || s.phase != windowStopping || !s.stopTimedOut {
		s.mu.Unlock()
		return
	}
	ack := s.timeoutAck
	s.mu.Unlock()

	lang := currentLang()
	if s.lifetime != nil {
		s.finishFailedClose(stopTimeoutReason(lang))
		return
	}
	bringWindowToFront(s.hwnd)
	showNativeError(s.hwnd, stopTimeoutErrorText(lang), tr(lang, "Ошибка"))
	select {
	case ack <- struct{}{}:
	default:
	}
}

func (s *windowSession) handleStopFinished() {
	s.mu.Lock()
	if s.runEnded || s.phase != windowStopping {
		s.mu.Unlock()
		return
	}
	err, timedOut, skipped := s.stopErr, s.stopTimedOut, s.stopSkipped
	if err == nil {
		s.phase = windowTerminating
		s.mu.Unlock()
		// Базы, которые лаунчер не вправе останавливать, продолжают работать —
		// сказать об этом надо до закрытия окна: другого места узнать уже нет.
		if len(skipped) != 0 {
			bringWindowToFront(s.hwnd)
			lang := currentLang()
			showNativeWarning(s.hwnd, skippedBasesText(lang, skipped), tr(lang, "Закрытие окна информационных баз"))
		}
		// We are in the owning UI thread. Posting WM_QUIT here terminates the
		// exact queue consumed by webview.Run.
		procPostQuitMessage.Call(0)
		return
	}
	s.mu.Unlock()

	if s.lifetime != nil {
		s.finishFailedClose(stopBasesErrorReason(currentLang(), err))
		return
	}
	bringWindowToFront(s.hwnd)
	if !timedOut {
		lang := currentLang()
		showNativeError(s.hwnd, stopBasesErrorText(lang, err), tr(lang, "Ошибка"))
	} else if err != nil {
		respondLog().Warn("остановка баз завершилась ошибкой после таймаута", "err", err)
	}

	// Keep phase=stopping while the error dialog is open, so a concurrent
	// /quit cannot close the process underneath the failed stop. Once the user
	// has acknowledged the error (and the worker has returned), closing may be
	// attempted again.
	s.mu.Lock()
	if !s.runEnded && s.phase == windowStopping {
		s.phase = windowIdle
		s.setActivationClosing(false)
		s.stopErr = nil
		s.stopSkipped = nil
		s.stopTimedOut = false
		s.timeoutAck = nil
	}
	s.mu.Unlock()
}

func (s *windowSession) startDoneWatcher(done <-chan struct{}) {
	if done == nil {
		return
	}
	s.doneCancel = make(chan struct{})
	s.doneExited = make(chan struct{})
	var lastWindow <-chan struct{}
	if s.lifetime != nil {
		lastWindow = s.lifetime.requests
	}
	go func() {
		defer close(s.doneExited)
		for {
			select {
			case <-done:
				s.requestDoneTermination()
				return
			case <-lastWindow:
				if err := s.postWindowMessage(wmLastNativeWindow); err != nil {
					respondLog().Warn("не удалось закрыть лаунчер после последнего окна", "err", err)
				}
			case <-s.doneCancel:
				return
			}
		}
	}()
}

func (s *windowSession) requestDoneTermination() {
	s.mu.Lock()
	if s.runEnded || s.phase == windowEnded || s.phase == windowTerminating {
		s.mu.Unlock()
		return
	}
	if s.phase == windowCheckingClose || s.phase == windowStopping {
		// The close check/stop owns the decision. Consuming this one-shot done
		// request is intentional: an error or timeout must leave the window open.
		s.mu.Unlock()
		return
	}
	s.phase = windowTerminating
	threadID := s.uiThreadID
	s.mu.Unlock()

	ret, _, callErr := procPostThreadMsg.Call(uintptr(threadID), wmQuit, 0, 0)
	if ret != 0 {
		return
	}
	respondLog().Warn("не удалось завершить цикл окна лаунчера",
		"err", win32CallError("PostThreadMessageW", callErr))
	s.mu.Lock()
	if !s.runEnded && s.phase == windowTerminating {
		s.phase = windowIdle
	}
	s.mu.Unlock()
}

func (s *windowSession) stopDoneWatcher() {
	if s.doneCancel == nil {
		return
	}
	close(s.doneCancel)
	<-s.doneExited
}

func (s *windowSession) markRunEnded() {
	s.mu.Lock()
	s.runEnded = true
	s.phase = windowEnded
	s.mu.Unlock()
	s.runEndedOnce.Do(func() { close(s.runEndedCh) })
}

func (s *windowSession) reset() {
	activeWindowSession.CompareAndSwap(s, nil)
	s.mu.Lock()
	s.cc = nil
	s.stopErr = nil
	s.stopSkipped = nil
	s.timeoutAck = nil
	s.doneCancel = nil
	s.doneExited = nil
	s.runEndedCh = nil
	s.hwnd = 0
	s.uiThreadID = 0
	s.origWndProc = 0
	s.hookInstalled = false
	s.mu.Unlock()
}

func closeStateErrorReason(lang string, err error) string {
	if isEnglishLang(lang) {
		return "Could not check running bases:\n\n" + err.Error()
	}
	return "Не удалось проверить работающие базы:\n\n" + err.Error()
}

func closeStateErrorText(lang string, err error) string {
	return closeStateErrorReason(lang, err) + closeFailureKeepOpenText(lang)
}

func stopBasesErrorReason(lang string, err error) string {
	if isEnglishLang(lang) {
		return "Could not stop all bases:\n\n" + err.Error()
	}
	return "Не удалось остановить все базы:\n\n" + err.Error()
}

func stopBasesErrorText(lang string, err error) string {
	return stopBasesErrorReason(lang, err) + closeFailureKeepOpenText(lang)
}

func closeFailureKeepOpenText(lang string) string {
	if isEnglishLang(lang) {
		return "\n\nThe launcher window will remain open."
	}
	return "\n\nОкно лаунчера останется открытым."
}

func closeFailureExitText(lang string) string {
	seconds := int(closeFailureNotice / time.Second)
	if isEnglishLang(lang) {
		return fmt.Sprintf("\n\nThe launcher will close in %d seconds.", seconds)
	}
	return fmt.Sprintf("\n\nЛаунчер завершится через %d с.", seconds)
}

func stopTimeoutReason(lang string) string {
	seconds := int(closeStopTimeout / time.Second)
	if isEnglishLang(lang) {
		return fmt.Sprintf("The bases did not stop within %d seconds.", seconds)
	}
	return fmt.Sprintf("Базы не остановились за %d секунд.", seconds)
}

func stopTimeoutErrorText(lang string) string {
	if isEnglishLang(lang) {
		return stopTimeoutReason(lang) + "\n\nThe launcher window will remain open until the stop operation finishes."
	}
	return stopTimeoutReason(lang) + "\n\nОкно лаунчера останется открытым до завершения остановки."
}

func isEnglishLang(lang string) bool {
	return strings.HasPrefix(strings.ToLower(lang), "en")
}

func showNativeError(hwnd uintptr, text, caption string) {
	if _, err := nativeMessageBox(hwnd, text, caption, mbIconError|mbSetForeground); err != nil {
		respondLog().Warn("не удалось показать ошибку закрытия лаунчера", "err", err)
	}
}

func showNativeWarning(hwnd uintptr, text, caption string) {
	if _, err := nativeMessageBox(hwnd, text, caption, mbIconWarning|mbSetForeground); err != nil {
		respondLog().Warn("не удалось показать предупреждение при закрытии лаунчера", "err", err)
	}
}

func nativeMessageBox(hwnd uintptr, text, caption string, flags uintptr) (int, error) {
	textPtr, err := syscall.UTF16PtrFromString(text)
	if err != nil {
		return 0, err
	}
	captionPtr, err := syscall.UTF16PtrFromString(caption)
	if err != nil {
		return 0, err
	}
	ret, _, callErr := procMessageBox.Call(hwnd,
		uintptr(unsafe.Pointer(textPtr)), uintptr(unsafe.Pointer(captionPtr)), flags)
	runtime.KeepAlive(textPtr)
	runtime.KeepAlive(captionPtr)
	if ret == 0 {
		return 0, win32CallError("MessageBoxW", callErr)
	}
	return int(ret), nil
}

func win32CallError(name string, err error) error {
	if err == nil {
		return fmt.Errorf("%s failed", name)
	}
	return fmt.Errorf("%s failed: %w", name, err)
}
