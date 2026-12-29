package process

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestWindowsJobClosesWithHost(t *testing.T) {
	const helper = "-test.run=^TestWindowsJobClosesWithHost$"
	switch os.Getenv("YOBO_TEST_JOB_ROLE") {
	case "child":
		time.Sleep(30 * time.Second)
		return
	case "host":
		child := Manage(exec.Command(os.Args[0], helper))
		child.Env = append(os.Environ(), "YOBO_TEST_JOB_ROLE=child")
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		fmt.Println(child.Process.Pid)
		_ = child.Wait()
		return
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	host := exec.CommandContext(ctx, os.Args[0], helper)
	host.Env = append(os.Environ(), "YOBO_TEST_JOB_ROLE=host")
	stdout, err := host.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := host.Start(); err != nil {
		t.Fatal(err)
	}
	defer host.Wait()
	defer host.Process.Kill()
	var pid uint32
	if _, err := fmt.Fscanln(stdout, &pid); err != nil {
		t.Fatal(err)
	}
	child, err := windows.OpenProcess(windows.SYNCHRONIZE, false, pid)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(child)
	if status, err := windows.WaitForSingleObject(child, 0); err != nil || status != uint32(windows.WAIT_TIMEOUT) {
		t.Fatalf("child already exited: %d, %v", status, err)
	}
	if err := host.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if status, err := windows.WaitForSingleObject(child, 5000); err != nil || status != windows.WAIT_OBJECT_0 {
		t.Fatalf("child survived host crash: %d, %v", status, err)
	}
}
