package cli

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/ivantit66/onebase/internal/launcher"
	oblog "github.com/ivantit66/onebase/internal/logging"
	"github.com/ivantit66/onebase/internal/selfupdate"
	"github.com/spf13/cobra"
)

// launcherURLPrefix — стабильный префикс строки с адресом лаунчера. По нему
// smoke-гейт CI находит адрес в выводе процесса (план 122A).
const launcherURLPrefix = "Лаунчер доступен по адресу: "

var openLauncherFrontend = launcher.OpenWindow
var waitLauncherFrontend = launcher.WaitForClose

func runLauncherFrontend(url, title string, done <-chan struct{}, cc launcher.CloseCoordinator) error {
	if guiDisabled() {
		waitLauncherFrontend(done)
		return nil
	}
	return openLauncherFrontend(url, title, done, cc)
}

var startCmd = &cobra.Command{
	Use:   "start",
	Short: "Open the information bases launcher",
	RunE:  runStart,
}

func runStart(_ *cobra.Command, _ []string) error {
	startLog := oblog.Component("cli.start")
	restarting := os.Getenv(launcher.RestartWaitEnv) == "1"
	instance, err := launcher.AcquireLauncherInstance(restarting)
	if !restarting && !guiDisabled() && launcher.NativeIsolatedSupported() && errors.Is(err, launcher.ErrLauncherAlreadyRunning) {
		// During a fast double-click the first process can already hold the
		// lease while its window is still being created. Also retry the lease
		// in case the existing launcher is finishing its shutdown.
		started := time.Now()
		deadline := started.Add(3 * time.Second)
		for errors.Is(err, launcher.ErrLauncherAlreadyRunning) && time.Now().Before(deadline) {
			activated, closing := launcher.ActivateExistingWindow()
			if activated {
				return nil
			}
			if closing {
				deadline = started.Add(launcher.LauncherHandoffTimeout)
			}
			time.Sleep(50 * time.Millisecond)
			instance, err = launcher.AcquireLauncherInstance(false)
		}
	}
	if err != nil {
		return fmt.Errorf("start: %w", err)
	}
	defer func() {
		if err := instance.Release(); err != nil {
			startLog.Warn("launcher instance lock release failed", "err", err)
		}
	}()
	consumer, consumerErr := selfupdate.AcquireBinaryConsumerLeaseIfWritable()
	pendingAtEntry := errors.Is(consumerErr, selfupdate.ErrPendingBinaryTransaction)
	if errors.Is(consumerErr, selfupdate.ErrConsumerGenerationChanged) {
		if restartErr := launcher.RestartSelf(); restartErr != nil {
			return fmt.Errorf("start: restart after concurrent update: %w", restartErr)
		}
		return nil
	}
	if consumerErr != nil && !pendingAtEntry {
		return fmt.Errorf("start: acquire binary consumer lease: %w", consumerErr)
	}
	if consumer != nil {
		defer func() {
			if err := consumer.Release(); err != nil {
				startLog.Warn("binary consumer lease release failed", "err", err)
			}
		}()
	}

	store, err := launcher.NewStore()
	if err != nil {
		return fmt.Errorf("start: store: %w", err)
	}

	runner := launcher.NewRunner()

	// Базы, работавшие до перезапуска ради обновления, поднимаем обратно.
	if err := launcher.ResumeAfterUpdate(store, runner); err != nil {
		if errors.Is(err, launcher.ErrBinaryRecoveryRestartRequired) {
			if restartErr := launcher.RestartSelf(); restartErr != nil {
				return fmt.Errorf("start: restart after update recovery: %w", restartErr)
			}
			return nil
		}
		return fmt.Errorf("start: update recovery: %w", err)
	}
	if pendingAtEntry {
		// Another updater may have settled the marker between our entry check and
		// ResumeAfterUpdate. This process was loaded before that handoff, so it
		// must never continue even when Resume itself observed a clean target.
		if restartErr := launcher.RestartSelf(); restartErr != nil {
			return fmt.Errorf("start: restart after concurrent recovery: %w", restartErr)
		}
		return nil
	}

	// Автообновление безопасно только после recovery и проверки, что ни одна
	// база не пережила прошлый launcher в background-режиме.
	if launcher.ApplyStagedOnStart(store, runner) {
		if err := launcher.RestartSelf(); err != nil {
			return fmt.Errorf("start: update applied but restart failed: %w", err)
		}
		return nil
	}

	srv, err := launcher.NewServer(store, runner)
	if err != nil {
		return fmt.Errorf("start: server: %w", err)
	}

	if !guiDisabled() && launcher.NativeIsolatedSupported() {
		if dir, dirErr := selfupdate.BinaryDir(); dirErr == nil && selfupdate.LoadPolicy(dir).ExitWithLastNativeWindow {
			srv.ExitWithLastNativeWindow()
		}
	}

	go func() {
		if err := srv.ListenAndServe(); err != nil {
			startLog.Error("launcher server failed", "err", err)
		}
	}()

	// Адрес печатается всегда, а не только когда окно не открылось.
	//
	// Порт лаунчера динамический (127.0.0.1:0), и до этой строки узнать его
	// было неоткуда: если браузер не нашёлся или открылся не туда, человек
	// видел «нажал — ничего не произошло» и не мог зайти руками. Заодно это
	// единственный способ для smoke-гейта (план 122A) понять, куда стучаться:
	// префикс строки — часть контракта, его разбирает CI.
	outf("%s%s\n", launcherURLPrefix, srv.EntryURL())

	// В обычном режиме frontend блокируется до закрытия окна/браузера или /quit.
	// С --no-gui тот же контракт выполняет WaitForClose без открытия GUI. Для
	// webview-сборки OpenWindow ОБЯЗАН остаться на main goroutine (требование
	// Win32). srv здесь ещё и CloseCoordinator: окно спрашивает у него, что
	// делать с работающими базами при закрытии крестиком (см. closepolicy.go).
	_ = runLauncherFrontend(srv.EntryURL(), "onebase — Информационные базы", srv.Done(), srv)

	// Window closed — shut down server and force exit after a short grace period
	// for lingering goroutines/threads.
	shutdownDeadline := time.AfterFunc(3*time.Second, func() { os.Exit(1) })
	srv.Close()
	shutdownDeadline.Stop()
	os.Exit(0)
	return nil
}
