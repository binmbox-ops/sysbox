package nsenter

import (
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// TestReaperDoesNotBlockNewNsenter verifies that signaling the zombie reaper
// while an nsenter is active does not prevent a new nsenter from starting.
//
// This is a regression test for a deadlock caused by Go's sync.RWMutex
// writer-preference: when the reaper's Lock() was pending (waiting for an
// active nsenter's RLock to be released), all new RLock() callers — including
// FUSE handlers that needed to start their own nsenter — were blocked. If the
// active nsenter depended on one of those FUSE handlers to complete, the
// system deadlocked.
//
// The fix replaced Lock() with TryLock() in the reaper goroutine so it never
// registers a pending writer.
func TestReaperDoesNotBlockNewNsenter(t *testing.T) {
	zr := newZombieReaper()

	// Simulate an active nsenter holding the read lock.
	zr.nsenterStarted()

	// Signal the reaper multiple times over a few seconds to ensure at least
	// one signal arrives after the reaper's internal delay and the goroutine
	// reaches its lock attempt.
	for i := 0; i < 5; i++ {
		zr.nsenterReapReq()
		time.Sleep(500 * time.Millisecond)
	}

	// Try to start a second nsenter from a new goroutine. This calls RLock().
	// If the reaper registered a pending writer via Lock(), this blocks
	// indefinitely due to writer-preference.
	done := make(chan struct{})
	go func() {
		zr.nsenterStarted()
		zr.nsenterEnded()
		close(done)
	}()

	select {
	case <-done:
		// New nsenter started successfully — no writer-preference deadlock.
	case <-time.After(3 * time.Second):
		t.Fatal("nsenterStarted() blocked: reaper's pending write lock is starving new readers")
	}

	zr.nsenterEnded()
}

// TestReapProcessAsyncReleasesCallerPromptly verifies that reapProcessAsync
// does not block the caller. This is a regression test for a deadlock where
// SendRequest() called Process.Wait() synchronously while holding the reaper
// RLock. If the child's exit was delayed (e.g., by the kernel's fuse_flush on
// inherited FUSE file descriptors), the RLock was held indefinitely, preventing
// both the reaper and new FUSE handlers from making progress.
//
// The fix moved Process.Wait() into reapProcessAsync, which waits in a
// background goroutine so the caller can release the RLock immediately.
func TestReapProcessAsyncReleasesCallerPromptly(t *testing.T) {
	cmd := exec.Command("sleep", "3")
	if err := cmd.Start(); err != nil {
		t.Fatalf("failed to start child: %v", err)
	}
	defer cmd.Process.Kill()

	zr := newZombieReaper()

	// Simulate SendRequest's locking pattern: hold RLock, schedule async
	// reap, release RLock.
	zr.nsenterStarted()
	zr.reapProcessAsync(cmd.Process)
	zr.nsenterEnded()

	// The reaper must be able to acquire Lock immediately. If
	// reapProcessAsync blocked the caller (old behavior), the RLock would
	// still be held and this would time out.
	locked := make(chan struct{})
	go func() {
		zr.mu.Lock()
		zr.mu.Unlock()
		close(locked)
	}()

	select {
	case <-locked:
		// RLock was released before the child exited.
	case <-time.After(2 * time.Second):
		t.Fatal("reaper Lock blocked: reapProcessAsync is not releasing the caller promptly")
	}

	// The child must still be alive, proving we did not wait synchronously.
	if err := cmd.Process.Signal(syscall.Signal(0)); err != nil {
		t.Fatalf("child exited prematurely: reapProcessAsync should not wait synchronously: %v", err)
	}
}

// TestReaperDoesNotStealExecCmdChildren verifies that a reaper sweep never
// collects a child owned by exec.Cmd — like the fusermount3 helpers launched
// by the FUSE library — leaving the library's Wait() to collect it.
//
// This is a regression test for nestybox/sysbox#1044: the reaper used to run
// a process-wide wait4(-1) sweep, which collected the fusermount3 child before
// the FUSE library's exec.Cmd.Wait() did, making Wait() fail with ECHILD
// ("fusermount: waitid: no child processes") and container pre-registration
// fail intermittently under concurrent container creation.
func TestReaperDoesNotStealExecCmdChildren(t *testing.T) {
	cmd := exec.Command("sleep", "0.2")
	if err := cmd.Start(); err != nil {
		t.Fatalf("failed to start child: %v", err)
	}

	// Wait until the child has exited: it is now a zombie that nobody has
	// collected yet.
	time.Sleep(600 * time.Millisecond)

	zr := newZombieReaper()
	zr.nsenterReapReq()

	// Give the sweep time to run. With the old process-wide wait4(-1)
	// sweep, the child would be collected here.
	time.Sleep(600 * time.Millisecond)

	// The child must still be ours to collect: Wait() must succeed.
	if err := cmd.Wait(); err != nil {
		t.Fatalf("reaper stole the exec.Cmd child (Wait failed: %v): it must only reap tracked nsenter parents", err)
	}
}

// TestReaperCollectsTrackedParent verifies that the reaper collects an nsenter
// parent process registered with trackParent() once it turns into a zombie
// (the error paths of SendRequest() abandon the process without waiting on
// it).
func TestReaperCollectsTrackedParent(t *testing.T) {
	cmd := exec.Command("sleep", "0.2")
	if err := cmd.Start(); err != nil {
		t.Fatalf("failed to start child: %v", err)
	}

	zr := newZombieReaper()
	zr.trackParent(cmd.Process)

	// Wait for the child to exit and become a zombie, then run a sweep.
	time.Sleep(600 * time.Millisecond)
	zr.nsenterReapReq()
	time.Sleep(600 * time.Millisecond)

	zr.pendingMu.Lock()
	pending := len(zr.pending)
	zr.pendingMu.Unlock()
	if pending != 0 {
		t.Fatalf("reaper did not collect the tracked nsenter parent (%d pids still pending)", pending)
	}

	// The reaper collected the child: waiting on its pid must now fail.
	var wstatus syscall.WaitStatus
	if _, err := syscall.Wait4(cmd.Process.Pid, &wstatus, 0, nil); err == nil {
		t.Fatal("tracked child was not reaped by the reaper")
	}

	// Let exec.Cmd release its state for the (already collected) child; the
	// error is expected, since the reaper reaped it. Without this the
	// process' exit state would linger until the test binary exits.
	_ = cmd.Wait()
}
