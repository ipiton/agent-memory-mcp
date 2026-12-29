package main

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// A detached worker must exclude other processes, then lose both locks
// if it exits without running any cleanup.
func TestWorkerLocksReleasedOnExit(t *testing.T) {
	const key = "AMM_TEST_LOCK_DIR"
	if dir := os.Getenv(key); dir != "" {
		release, locked, err := lockCompile(dir)
		if err != nil || !locked {
			t.Fatalf("compile lock: %v, %v", locked, err)
		}
		defer release()
		unlock, err := lockSessionCapture(filepath.Join(dir, "bank.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer unlock()
		if _, err = os.Stdout.WriteString("!"); err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, os.Stdin)
		return
	}
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWorkerLocksReleasedOnExit$")
	cmd.SysProcAttr = detachedProcessAttrs()
	cmd.Env = append(os.Environ(), key+"="+dir)
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	var ready [1]byte
	if _, err = io.ReadFull(stdout, ready[:]); err != nil || ready[0] != '!' {
		t.Fatalf("worker not ready: %v", err)
	}
	if release, locked, err := lockCompile(dir); err != nil || locked || release != nil {
		t.Fatalf("contended compile: %v, %v", locked, err)
	}
	acquired := make(chan error, 1)
	go func() {
		unlock, err := lockSessionCapture(filepath.Join(dir, "bank.db"))
		if err == nil {
			unlock()
		}
		acquired <- err
	}()
	select {
	case err := <-acquired:
		t.Fatalf("capture did not wait: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	if err = cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	select {
	case err := <-acquired:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("capture lock survived process death")
	}
	release, locked, err := lockCompile(dir)
	if err != nil || !locked {
		t.Fatalf("reacquire: %v, %v", locked, err)
	}
	release()
}
