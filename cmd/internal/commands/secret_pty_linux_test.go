//go:build linux

package commands

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/alyraffauf/tg/cmd/internal/backend"
)

func openLinuxPTY(t *testing.T) (master, slave *os.File) {
	t.Helper()
	masterFD, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Skipf("unable to open /dev/ptmx: %v", err)
	}
	master = os.NewFile(uintptr(masterFD), "/dev/ptmx")
	t.Cleanup(func() { _ = master.Close() })

	var unlock int32
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, master.Fd(), unix.TIOCSPTLCK, uintptr(unsafe.Pointer(&unlock))); errno != 0 { //nolint:gosec // required for Linux PTY ioctl
		t.Fatalf("TIOCSPTLCK failed: %v", errno)
	}
	var ptyNum uint32
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, master.Fd(), unix.TIOCGPTN, uintptr(unsafe.Pointer(&ptyNum))); errno != 0 { //nolint:gosec // required for Linux PTY ioctl
		t.Fatalf("TIOCGPTN failed: %v", errno)
	}
	slavePath := fmt.Sprintf("/dev/pts/%d", ptyNum)
	slave, err = os.OpenFile(slavePath, os.O_RDWR|syscall.O_NOCTTY, 0) //nolint:gosec // slavePath is built from kernel TIOCGPTN index
	if err != nil {
		t.Skipf("unable to open %s: %v", slavePath, err)
	}
	t.Cleanup(func() { _ = slave.Close() })
	return master, slave
}

func TestSecretAddHiddenPromptHelperProcess(t *testing.T) {
	if os.Getenv("TG_TEST_SECRET_PTY_HELPER") != "1" {
		return
	}
	svc := &fakeSecretService{cwdTarget: backend.Target{Handle: "owner.test", Repo: "repo"}}
	root := wrapSecretCommand(newSecretAddCommand(svc))
	root.SetIn(os.Stdin)
	root.SetOut(os.Stdout)
	root.SetErr(os.Stderr)
	root.SetArgs([]string{"add", "DEPLOY_TOKEN"})
	if err := root.Execute(); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func TestSecretAddRestoresEchoOnTerminalInterrupt(t *testing.T) {
	master, slave := openLinuxPTY(t)

	initialTermios, err := unix.IoctlGetTermios(int(slave.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatalf("get initial termios: %v", err)
	}
	if initialTermios.Lflag&unix.ECHO == 0 {
		initialTermios.Lflag |= unix.ECHO | unix.ISIG | unix.ICANON
		if setErr := unix.IoctlSetTermios(int(slave.Fd()), unix.TCSETS, initialTermios); setErr != nil {
			t.Fatalf("enable initial ECHO: %v", setErr)
		}
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable(): %v", err)
	}
	cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestSecretAddHiddenPromptHelperProcess$") //nolint:gosec // re-executes current test binary for PTY signal test
	cmd.Env = append(os.Environ(), "TG_TEST_SECRET_PTY_HELPER=1")
	cmd.Stdin = slave
	cmd.Stdout = slave
	cmd.Stderr = slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}

	if startErr := cmd.Start(); startErr != nil {
		t.Fatalf("start helper process: %v", startErr)
	}

	promptSeen := make(chan string, 1)
	go func() {
		buf := make([]byte, 512)
		var collected strings.Builder
		for {
			n, readErr := master.Read(buf)
			if n > 0 {
				collected.Write(buf[:n])
				if strings.Contains(collected.String(), "Secret value for DEPLOY_TOKEN: ") {
					promptSeen <- collected.String()
					return
				}
			}
			if readErr != nil {
				promptSeen <- collected.String()
				return
			}
		}
	}()

	select {
	case out := <-promptSeen:
		if !strings.Contains(out, "Secret value for DEPLOY_TOKEN: ") {
			t.Fatalf("helper did not print prompt: %q", out)
		}
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("timed out waiting for secret prompt")
	}

	// ReadPassword changes the terminal after printing the prompt.
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	for {
		cur, getErr := unix.IoctlGetTermios(int(slave.Fd()), unix.TCGETS)
		if getErr == nil && cur.Lflag&unix.ECHO == 0 {
			break
		}
		if ctx.Err() != nil || getErr != nil {
			_ = cmd.Process.Kill()
			t.Fatalf("waiting for ECHO to be disabled: ioctl=%v context=%v", getErr, ctx.Err())
		}
		runtime.Gosched()
	}

	// Send Ctrl-C through the PTY line discipline to trigger a real SIGINT.
	if _, writeErr := master.Write([]byte{0x03}); writeErr != nil {
		t.Fatalf("write Ctrl-C to PTY: %v", writeErr)
	}

	waitDone := make(chan error, 1)
	go func() { waitDone <- cmd.Wait() }()
	select {
	case waitErr := <-waitDone:
		if waitErr == nil {
			t.Fatal("helper process exited 0 after Ctrl-C, want non-zero")
		}
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("helper process did not exit after Ctrl-C")
	}

	afterTermios, err := unix.IoctlGetTermios(int(slave.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatalf("get post-interrupt termios: %v", err)
	}
	if afterTermios.Lflag&unix.ECHO == 0 {
		t.Fatal("terminal ECHO was not restored after Ctrl-C interrupt")
	}
}
