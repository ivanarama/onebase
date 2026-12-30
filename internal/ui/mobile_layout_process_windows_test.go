//go:build windows

package ui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// A dedicated Job Object owns only this test's browser. Closing it terminates
// its descendants, including Edge background/renderer processes, even if the
// test binary exits unexpectedly. It never targets the user's browser profile.
func startMobileBrowserProcess(ctx context.Context, executable string, args []string, stdin, output *os.File) (*mobileProcess, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	//nolint:gosec // G103: synchronous WinAPI receives our correctly typed local struct and its exact sizeof, not input-derived memory.
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		_ = windows.CloseHandle(job)
		return nil, err
	}
	pi, err := createMobileProcess(job, executable, args, stdin, output)
	if err != nil {
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("create browser in job: %w", err)
	}
	_ = windows.CloseHandle(pi.Thread)
	closeJob := sync.OnceValue(func() error { return windows.CloseHandle(job) })
	unwatch := context.AfterFunc(ctx, func() { _ = closeJob() })
	return &mobileProcess{job: job, process: pi.Process, pid: pi.ProcessId, stop: func() error { unwatch(); return closeJob() }}, nil
}

type mobileProcess struct {
	job, process windows.Handle
	pid          uint32
	stop         func() error
}

func (p *mobileProcess) wait() error {
	defer windows.CloseHandle(p.process)
	if _, err := windows.WaitForSingleObject(p.process, windows.INFINITE); err != nil {
		return err
	}
	var code uint32
	if err := windows.GetExitCodeProcess(p.process, &code); err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("exit status %d", code)
	}
	return nil
}

func createMobileProcess(job windows.Handle, executable string, args []string, stdin, output *os.File) (windows.ProcessInformation, error) {
	var pi windows.ProcessInformation
	path, err := exec.LookPath(executable)
	if err != nil {
		return pi, err
	}
	app, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return pi, err
	}
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{path}, args...)))
	if err != nil {
		return pi, err
	}
	if stdin == nil {
		stdin, err = os.Open(os.DevNull)
		if err != nil {
			return pi, err
		}
		defer stdin.Close()
	}
	// Only these duplicates may cross the process boundary. In particular the
	// browser must never keep the kill-on-close job alive.
	var handles [2]windows.Handle
	self := windows.CurrentProcess()
	for i, file := range []*os.File{stdin, output} {
		if err := windows.DuplicateHandle(self, windows.Handle(file.Fd()), self, &handles[i], 0, true, windows.DUPLICATE_SAME_ACCESS); err != nil {
			return pi, err
		}
		defer windows.CloseHandle(handles[i])
	}
	attrs, err := windows.NewProcThreadAttributeList(2)
	if err != nil {
		return pi, err
	}
	defer attrs.Delete()
	// ProcThreadAttributeValue(13, FALSE, TRUE, FALSE) from WinBase.h.
	const jobList = 0x0002000d // PROC_THREAD_ATTRIBUTE_JOB_LIST
	//nolint:gosec // G103: typed job handle retained until CreateProcess returns
	if err := attrs.Update(jobList, unsafe.Pointer(&job), unsafe.Sizeof(job)); err != nil {
		return pi, err
	}
	//nolint:gosec // G103: fixed array of duplicated handles with exact byte size
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&handles[0]), unsafe.Sizeof(handles)); err != nil {
		return pi, err
	}
	si := windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Flags = windows.STARTF_USESTDHANDLES
	si.StdInput, si.StdOutput, si.StdErr = handles[0], handles[1], handles[1]
	err = windows.CreateProcess(app, line, nil, nil, true, windows.EXTENDED_STARTUPINFO_PRESENT, nil, nil, &si.StartupInfo, &pi)
	return pi, err
}
