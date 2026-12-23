package testutil

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func cloudflaredName() string {
	if runtime.GOOS == "windows" {
		return "cloudflared.exe"
	}
	return "cloudflared"
}

func InstallFakeCloudflared(t *testing.T, dir string) {
	t.Helper()
	exe, err := os.Executable()
	NoError(t, err)
	data, err := os.ReadFile(exe)
	NoError(t, err)
	NoError(t, os.WriteFile(filepath.Join(dir, cloudflaredName()), data, 0700))
}

func MainWithFakeCloudflared(m *testing.M) {
	exe, err := os.Executable()
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if filepath.Base(exe) != cloudflaredName() {
		os.Exit(m.Run())
	}
	if err := runFakeCloudflared(); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func runFakeCloudflared() error {
	if len(os.Args) == 2 && os.Args[1] == "sleep" {
		time.Sleep(time.Minute)
		return nil
	}
	log, err := os.OpenFile(os.Getenv("ACCESS_TEST_CALLS"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(log, strings.Join(os.Args[1:], " "))
	closeErr := log.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}

	token := os.Getenv("ACCESS_TEST_TOKEN")
	switch os.Getenv("ACCESS_TEST_MODE") {
	case "empty":
		return nil
	case "exit":
		return fmt.Errorf("cloudflared failed")
	case "failed":
		_, _ = io.WriteString(os.Stdout, token)
		_, _ = io.WriteString(os.Stderr, token)
		return fmt.Errorf("cloudflared failed")
	case "oversized":
		token += strings.Repeat("a", 64<<10)
	case "timeout":
		time.Sleep(time.Minute)
		return nil
	case "inherit":
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		child := exec.Command(exe, "sleep")
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		if err := child.Start(); err != nil {
			return err
		}
		if err := os.WriteFile(os.Getenv("ACCESS_TEST_CHILD_PID"), []byte(strconv.Itoa(child.Process.Pid)), 0600); err != nil {
			_ = child.Process.Kill()
			_ = child.Wait()
			return err
		}
		return child.Wait()
	case "release":
		for {
			if _, err := os.Stat(os.Getenv("ACCESS_TEST_RELEASE")); err == nil {
				break
			} else if !os.IsNotExist(err) {
				return err
			}
			time.Sleep(10 * time.Millisecond)
		}
	case "token":
	default:
		return fmt.Errorf("unknown cloudflared test mode")
	}
	_, err = io.WriteString(os.Stdout, token)
	return err
}
