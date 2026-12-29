package apply

import (
	"bufio"
	"context"
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"
)

// The lock is an OS file lock (flock on Unix, LockFileEx on Windows), so it
// must hold against another process, and be released when that process
// exits or is killed.

const lockHelperEnv = "VALKYRIE_LOCK_HELPER_DIR"

// TestLockHelperProcess is not a test: it is the other process. It takes
// the lock on the given runs folder, says "locked", and holds it until its
// stdin closes or it is killed.
func TestLockHelperProcess(t *testing.T) {
	dir := os.Getenv(lockHelperEnv)
	if dir == "" {
		t.Skip("helper process only")
	}
	unlock, err := lockRuns(dir)
	if err != nil {
		os.Stdout.WriteString("error: " + err.Error() + "\n")
		os.Exit(3)
	}
	os.Stdout.WriteString("locked\n")
	bufio.NewReader(os.Stdin).ReadString('\n')
	unlock()
	os.Exit(0)
}

func holdLockInOtherProcess(t *testing.T, runsDir string) (*exec.Cmd, func()) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestLockHelperProcess$", "-test.count=1")
	cmd.Env = append(os.Environ(), lockHelperEnv+"="+runsDir)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			cmd.Process.Kill()
			cmd.Wait()
		}
	})
	got := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(stdout).ReadString('\n')
		got <- line
	}()
	select {
	case line := <-got:
		if line != "locked\n" {
			t.Fatalf("helper: %q", line)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("helper did not take the lock")
	}
	return cmd, func() { stdin.Close() }
}

func waitUnlocked(t *testing.T, runsDir string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		unlock, err := lockRuns(runsDir)
		if err == nil {
			unlock()
			return
		}
		if !errors.Is(err, ErrBusy) || time.Now().After(deadline) {
			t.Fatalf("lock not released: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestLockAcrossProcesses(t *testing.T) {
	e := newEnv(t)
	first := e.mustApply()

	cmd, release := holdLockInOtherProcess(t, e.runs)
	if _, err := e.apply(nil); !errors.Is(err, ErrBusy) {
		t.Errorf("apply while another process holds the lock: %v", err)
	}
	if _, err := Undo(context.Background(), e.runs, first.RunID, nil); !errors.Is(err, ErrBusy) {
		t.Errorf("undo while another process holds the lock: %v", err)
	}
	release()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("helper exit: %v", err)
	}
	waitUnlocked(t, e.runs)
	if _, err := Undo(context.Background(), e.runs, first.RunID, nil); err != nil {
		t.Fatalf("undo after the other process let go: %v", err)
	}
}

// A process that dies holding the lock (crash, kill -9, power button on the
// terminal) must not leave Valkyrie locked forever.
func TestLockReleasedWhenHolderIsKilled(t *testing.T) {
	e := newEnv(t)
	cmd, _ := holdLockInOtherProcess(t, e.runs)
	if _, err := e.apply(nil); !errors.Is(err, ErrBusy) {
		t.Fatalf("apply while locked: %v", err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	cmd.Wait()
	waitUnlocked(t, e.runs)
	if _, err := e.apply(nil); err != nil {
		t.Fatalf("apply after the holder was killed: %v", err)
	}
}
