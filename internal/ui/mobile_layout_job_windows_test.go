package ui

import (
	"context"
	"fmt"
	"golang.org/x/sys/windows"
	"os"
	"os/exec"
	"testing"
	"time"
	"unsafe"
)

func TestMobileLayoutJob(t *testing.T) {
	const selector = "-test.run=^TestMobileLayoutJob$"
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	switch os.Getenv("OB_LAYOUT_JOB_HELPER") {
	case "child":
		time.Sleep(30 * time.Second)
		return
	case "parent":
		t.Setenv("OB_LAYOUT_JOB_HELPER", "child")
		child := exec.Command(exe, selector) //nolint:gosec // current test binary and fixed selector
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		fmt.Println(child.Process.Pid)
		var signal [1]byte
		_, _ = os.Stdin.Read(signal[:])
		os.Exit(7)
	}
	for _, mode := range []string{"cleanup", "error", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("OB_LAYOUT_JOB_HELPER", "parent")
			input, signal, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer input.Close()
			defer signal.Close()
			output, err := os.CreateTemp(t.TempDir(), "pid")
			if err != nil {
				t.Fatal(err)
			}
			defer output.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			p, err := startMobileBrowserProcess(ctx, exe, []string{selector}, input, output)
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- p.wait() }()
			defer p.stop()
			var pid uint32
			deadline := time.Now().Add(10 * time.Second)
			for {
				data, err := os.ReadFile(output.Name()) //nolint:gosec // test-owned file
				if err != nil {
					t.Fatal(err)
				}
				if len(data) > 0 && data[len(data)-1] == '\n' {
					if _, err := fmt.Sscan(string(data), &pid); err != nil {
						t.Fatal(err)
					}
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("no descendant PID")
				}
				time.Sleep(10 * time.Millisecond)
			}
			child, err := windows.OpenProcess(windows.SYNCHRONIZE, false, pid)
			if err != nil {
				t.Fatal(err)
			}
			defer windows.CloseHandle(child)
			var list struct {
				Assigned, Count uint32
				IDs             [2]uintptr
			}
			//nolint:gosec // G103: JOBOBJECT_BASIC_PROCESS_ID_LIST for exactly two processes
			if err := windows.QueryInformationJobObject(p.job, windows.JobObjectBasicProcessIdList, uintptr(unsafe.Pointer(&list)), uint32(unsafe.Sizeof(list)), nil); err != nil {
				t.Fatal(err)
			}
			want := [2]uintptr{uintptr(p.pid), uintptr(pid)}
			if list.Count != 2 || (list.IDs != want && list.IDs != [2]uintptr{want[1], want[0]}) {
				t.Fatalf("job %+v, want %v", list, want)
			}
			wait := func() error {
				select {
				case err := <-done:
					return err
				case <-time.After(5 * time.Second):
					t.Fatal("parent still running")
					return nil
				}
			}
			if mode == "error" {
				if _, err := signal.Write([]byte{1}); err != nil {
					t.Fatal(err)
				}
				if err := wait(); err == nil || err.Error() != "exit status 7" {
					t.Fatalf("fixture failure: %v", err)
				}
			}
			if mode == "cancel" {
				cancel()
			} else if err := p.stop(); err != nil {
				t.Fatal(err)
			}
			if mode != "error" {
				_ = wait()
			}
			if status, err := windows.WaitForSingleObject(child, 5000); err != nil || status != windows.WAIT_OBJECT_0 {
				t.Fatalf("descendant wait: %d %v", status, err)
			}
			if err := p.stop(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
