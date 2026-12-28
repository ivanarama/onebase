package ui

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Exercise the same owned-process helper with a real browser whose launcher
// deliberately takes longer than the old budget. The three expected failures run
// in subprocesses so Fatal and the helper's actual Cleanup both execute.
func TestMobileLayoutBrowserStartupBudget(t *testing.T) {
	browser := managedLayoutTestBrowser(t)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Run("delayed-ready", func(t *testing.T) {
		t.Setenv("OB_LAYOUT_STARTUP_PROCESS", "delay")
		t.Setenv("OB_LAYOUT_STARTUP_BROWSER", browser)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprint(w, `<html><body><pre id="list-mobile-measure">{"ready":true}</pre></body></html>`)
		}))
		t.Cleanup(server.Close)
		start := time.Now()
		var startupBudget time.Duration
		var requestedAt time.Time
		var startupDeadline time.Time
		b := newMobileLayoutBrowser(t, executable, mobileLayoutBrowserStartup{
			commandPrefix: []string{"-test.run=^TestMobileLayoutStartupProcess$", "--"},
			withTimeout: func(parent context.Context, budget time.Duration) (context.Context, context.CancelFunc) {
				startupBudget = budget
				requestedAt = time.Now()
				ctx, cancel := context.WithTimeout(parent, budget)
				startupDeadline, _ = ctx.Deadline()
				return ctx, cancel
			},
		})
		if elapsed := time.Since(start); elapsed < 31*time.Second {
			t.Fatalf("controlled browser startup was not delayed beyond 30 seconds: %s", elapsed)
		}
		if startupBudget != 2*time.Minute || startupDeadline.Before(requestedAt.Add(2*time.Minute)) || startupDeadline.After(requestedAt.Add(2*time.Minute+5*time.Second)) {
			t.Fatalf("unexpected real startup budget %s or deadline %s", startupBudget, startupDeadline)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		data, err := b.measure(ctx, server.URL)
		if err != nil || string(data) != `{"ready":true}` {
			t.Fatalf("real delayed browser measurement: %s, %v", data, err)
		}
	})
	for _, mode := range []string{"exit", "dial-exit", "deadline"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 135*time.Second)
			defer cancel()
			t.Setenv("OB_LAYOUT_STARTUP_FAILURE", mode)
			output, err := os.CreateTemp(t.TempDir(), "fixture")
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := output.Close(); err != nil {
					t.Errorf("close startup fixture output: %v", err)
				}
			}()
			start := time.Now()
			proc, err := startMobileBrowserProcess(ctx, executable, []string{"-test.run=^TestMobileLayoutStartupFailure$"}, nil, output)
			if err != nil {
				t.Fatal(err)
			}
			// The fixture owns its browser tree; this outer owner also bounds the
			// whole fixture if a regression prevents its cleanup from returning.
			done := make(chan error, 1)
			go func() { done <- proc.wait() }()
			select {
			case err = <-done:
				if stopErr := proc.stop(); stopErr != nil {
					t.Errorf("stop startup fixture: %v", stopErr)
				}
			case <-ctx.Done():
				_ = proc.stop()
				select {
				case <-done:
				case <-time.After(5 * time.Second):
					t.Fatal("startup fixture process tree did not exit")
				}
				t.Fatalf("startup fixture exceeded its outer deadline: %v", ctx.Err())
			}
			elapsed := time.Since(start)
			data, readErr := os.ReadFile(output.Name()) //nolint:gosec // test-owned temporary file
			if readErr != nil {
				t.Fatal(readErr)
			}
			text := string(data)
			if err == nil {
				t.Fatalf("unready browser unexpectedly succeeded:\n%s", text)
			}
			want := "browser stopped before ready:"
			if mode != "deadline" {
				marker := "controlled startup exit"
				if mode == "dial-exit" {
					marker = "controlled startup exit during pending handshake"
				}
				if elapsed > 30*time.Second || !strings.Contains(text, marker) {
					t.Fatalf("process exit was not diagnosed promptly (%s):\n%s", elapsed, text)
				}
			} else {
				want = "browser readiness: context deadline exceeded"
				if elapsed < time.Second || !strings.Contains(text, "controlled startup timer: 2m0s -> 1s") {
					t.Fatalf("controlled startup deadline was not exercised (%s):\n%s", elapsed, text)
				}
			}
			if !strings.Contains(text, want) || !strings.Contains(text, "owned startup fixture cleanup completed") {
				t.Fatalf("missing startup failure or cleanup evidence:\n%s", text)
			}
			for _, unexpected := range []string{"stop owned browser process tree:", "browser process tree did not exit", "unready browser was accepted"} {
				if strings.Contains(text, unexpected) {
					t.Fatalf("startup failure did not preserve owned cleanup:\n%s", text)
				}
			}
		})
	}
}

func TestMobileLayoutStartupFailure(t *testing.T) {
	mode := os.Getenv("OB_LAYOUT_STARTUP_FAILURE")
	if mode == "" {
		t.Skip("startup failure subprocess only")
	}
	if mode != "exit" && mode != "dial-exit" && mode != "deadline" {
		t.Fatal("unexpected startup fixture mode")
	}
	t.Setenv("OB_LAYOUT_STARTUP_PROCESS", mode)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fmt.Println("owned startup fixture cleanup completed") })
	startup := mobileLayoutBrowserStartup{commandPrefix: []string{"-test.run=^TestMobileLayoutStartupProcess$", "--"}}
	if mode == "deadline" {
		// Exercise real context expiry and owned-process cleanup without spending
		// two minutes of every integration job waiting for an unready fixture.
		// The delayed-ready case above uses the requested real startup duration.
		startup.withTimeout = func(parent context.Context, budget time.Duration) (context.Context, context.CancelFunc) {
			if budget != 2*time.Minute {
				t.Fatalf("unexpected requested startup budget: %s", budget)
			}
			fmt.Println("controlled startup timer: 2m0s -> 1s")
			return context.WithTimeout(parent, time.Second)
		}
	}
	if mode == "dial-exit" {
		ready, signal, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ready.Close(); _ = signal.Close() })
		startup.stdin = ready
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/devtools/browser/controlled" || r.Header.Get("Upgrade") != "websocket" {
				http.Error(w, "unexpected browser handshake", http.StatusBadRequest)
				return
			}
			if _, err := signal.Write([]byte{1}); err != nil {
				t.Errorf("signal pending handshake: %v", err)
				return
			}
			// This server belongs to the fixture, not the launcher: its pending
			// handshake survives the launcher's exit. Only cancellation of Dial
			// should close this request before the complete startup budget.
			<-r.Context().Done()
		}))
		t.Cleanup(server.Close)
		port := strconv.Itoa(server.Listener.Addr().(*net.TCPAddr).Port)
		startup.prepare = func(profile string) {
			// The helper supplies its own t.TempDir child directly. The launcher
			// receives an anonymous pipe, never a filesystem path to read/write.
			if err := os.Mkdir(profile, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(profile, "DevToolsActivePort"), []byte(port+"\n/devtools/browser/controlled\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	newMobileLayoutBrowser(t, executable, startup)
	t.Fatal("unready browser was accepted")
}

func TestMobileLayoutStartupProcess(t *testing.T) {
	mode := os.Getenv("OB_LAYOUT_STARTUP_PROCESS")
	if mode == "" {
		t.Skip("controlled browser launcher subprocess only")
	}
	var browserArgs []string
	for i, arg := range os.Args {
		if arg == "--" {
			browserArgs = os.Args[i+1:]
			break
		}
	}
	if len(browserArgs) == 0 || !strings.HasPrefix(browserArgs[0], "--") {
		t.Fatal("missing controlled browser arguments")
	}
	switch mode {
	case "exit":
		fmt.Fprintln(os.Stderr, "controlled startup exit")
		os.Exit(23)
	case "deadline":
		fmt.Fprintln(os.Stderr, "controlled startup remains unready")
		time.Sleep(3 * time.Minute)
		os.Exit(24)
	case "dial-exit":
		var signal [1]byte
		if _, err := io.ReadFull(os.Stdin, signal[:]); err != nil || signal[0] != 1 {
			t.Fatalf("pending handshake was not signalled: %v", err)
		}
		fmt.Fprintln(os.Stderr, "controlled startup exit during pending handshake")
		os.Exit(23)
	case "delay":
		time.Sleep(31 * time.Second)
	default:
		t.Fatal("unexpected controlled browser mode")
	}
	// Resolve the same closed browser allow-list in the child. The parent's
	// identity check proves this is the browser used for the capability probe.
	browser := managedLayoutTestBrowser(t)
	if browser != os.Getenv("OB_LAYOUT_STARTUP_BROWSER") {
		t.Fatal("controlled browser identity changed")
	}
	cmd := exec.Command(browser, browserArgs...) //nolint:gosec // resolved closed browser allow-list and inherited fixed helper arguments
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
}
