package seccomp

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// startNestedNSHelper starts a process whose mount namespace is owned by a
// user namespace nested in the test's one: "unshare -Urm" creates a new user
// namespace (mapping the caller's uid to root) together with a new mount
// namespace owned by it. The shell inside reports once the namespaces are in
// place, so callers don't race the unshare(2) itself. The process is killed
// when the test ends.
//
// The test is skipped if unshare(1) is unavailable or user namespace
// creation is not permitted.
func startNestedNSHelper(t *testing.T) int {
	t.Helper()

	unshare, err := exec.LookPath("unshare")
	if err != nil {
		t.Skip("unshare(1) not available")
	}

	var stderr strings.Builder
	cmd := exec.Command(unshare, "-Urm", "sh", "-c", "echo ready; exec sleep 60")
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Skipf("failed to create the helper's stdout pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Skipf("failed to start the nested-ns helper: %v", err)
	}

	t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
	})

	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Skipf("the nested-ns helper failed to start (user namespaces unavailable?): %v (stderr: %s)", err, stderr.String())
	}
	if strings.TrimSpace(line) != "ready" {
		t.Skipf("the nested-ns helper reported unexpected output %q", line)
	}

	return cmd.Process.Pid
}

// startNestedNSChild starts a process pair inside a new user/mount namespace:
// the shell (the "container init" of the test) runs "sleep 60" in the
// background, so the child shares the shell's nested namespaces, and then
// waits on it (keeping the pair alive until the test ends). It returns the
// shell's pid and the child's pid.
func startNestedNSChild(t *testing.T) (int, int) {
	t.Helper()

	unshare, err := exec.LookPath("unshare")
	if err != nil {
		t.Skip("unshare(1) not available")
	}

	var stderr strings.Builder
	cmd := exec.Command(unshare, "-Urm", "sh", "-c", "sleep 60 & child=$!; echo $child; wait")
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Skipf("failed to create the helper's stdout pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Skipf("failed to start the nested-ns helper: %v", err)
	}

	t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
	})

	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Skipf("the nested-ns helper failed to start (user namespaces unavailable?): %v (stderr: %s)", err, stderr.String())
	}
	childPid, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Skipf("the nested-ns helper reported unexpected output %q", line)
	}

	return cmd.Process.Pid, childPid
}

func TestUserNSOfMountNS(t *testing.T) {
	owner, err := userNSOfMountNS("/proc/self/ns/mnt")
	if err != nil {
		t.Skipf("cannot inspect the test process' namespaces: %v", err)
	}
	if owner == "" {
		t.Fatal("empty user-ns owner identifier")
	}

	again, err := userNSOfMountNS("/proc/self/ns/mnt")
	if err != nil || again != owner {
		t.Fatalf("the user-ns owner of the test mount-ns is not stable: %q then %q (err: %v)", owner, again, err)
	}

	// A namespace that can't be opened must be reported as an error.
	if _, err := userNSOfMountNS("/proc/4294967295/ns/mnt"); err == nil {
		t.Fatal("expected an error for a nonexistent mount-ns path")
	}
}

func TestInNestedUserNSWith(t *testing.T) {
	const (
		traceeNS    = "/proc/1234/ns/mnt"
		containerNS = "/proc/5678/ns/mnt"
	)

	resolve := func(owners map[string]string, failOn string) func(string) (string, error) {
		return func(path string) (string, error) {
			if path == failOn {
				return "", errors.New("injected failure")
			}
			return owners[path], nil
		}
	}

	for _, tc := range []struct {
		name    string
		owners  map[string]string
		failOn  string
		want    bool
		wantErr bool
	}{
		{
			// The regression case: an ordinary (non-nested) container process
			// shares the user namespace that owns the container's mount
			// namespace. sysbox-fs runs in the host's user namespace, which is
			// irrelevant here: comparing against sysbox-fs' own namespaces
			// (as an earlier implementation did via /proc/self/ns/mnt) made
			// every ordinary container process look nested.
			name:   "ordinary container process in the container's user-ns",
			owners: map[string]string{traceeNS: "user:[1]", containerNS: "user:[1]"},
			want:   false,
		},
		{
			name:   "nested user-ns",
			owners: map[string]string{traceeNS: "user:[2]", containerNS: "user:[1]"},
			want:   true,
		},
		{
			name:    "tracee owner unknown",
			owners:  map[string]string{containerNS: "user:[1]"},
			failOn:  traceeNS,
			wantErr: true,
		},
		{
			name:    "container owner unknown",
			owners:  map[string]string{traceeNS: "user:[1]"},
			failOn:  containerNS,
			wantErr: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := inNestedUserNSWith(1234, 5678, resolve(tc.owners, tc.failOn))
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected an error")
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("inNestedUserNSWith() = %v, %v; want %v, nil", got, err, tc.want)
			}
		})
	}
}

func TestInNestedUserNS(t *testing.T) {
	// Model the sys container's init process with a process whose mount
	// namespace is owned by its own user namespace ("unshare -Urm").
	containerPid := startNestedNSHelper(t)

	// An ordinary process in the container (the container init itself, or
	// any process that didn't unshare a user namespace) shares the owner of
	// the container's mount namespace: it must not be reported as nested.
	// This is the regression case: sysbox-fs itself runs in a different
	// (host) user namespace, but it must not be the reference.
	nested, err := inNestedUserNS(uint32(containerPid), uint32(containerPid))
	if err != nil {
		t.Skipf("cannot inspect the helper process' namespaces: %v", err)
	}
	if nested {
		t.Fatal("the container's own process is unexpectedly reported as nested")
	}

	// A process in a user namespace different from the container's (here:
	// another "unshare -Urm" process) must be reported as nested.
	nestedPid := startNestedNSHelper(t)
	nested, err = inNestedUserNS(uint32(nestedPid), uint32(containerPid))
	if err != nil {
		t.Skipf("cannot inspect the helper process' namespaces: %v", err)
	}
	if !nested {
		t.Fatal("a process in a user namespace other than the container's is unexpectedly reported as not nested")
	}
}

func TestMountRequestFromNestedUserNS(t *testing.T) {
	// If the mount-ns owner can't be determined, the request must be
	// dispatched to the nsenter agent as usual.
	if mountRequestFromNestedUserNS(4294967295, uint32(os.Getpid()), "remount") {
		t.Fatal("expected the nsenter agent for an undeterminable mount-ns owner")
	}

	// A plain (non-nested) child process shares the test process' (i.e.,
	// the modeled container's) mount namespace owner: it must be served by
	// the nsenter agent as well.
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Skipf("failed to start a plain child process: %v", err)
	}
	t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
	})
	if mountRequestFromNestedUserNS(uint32(cmd.Process.Pid), uint32(os.Getpid()), "remount") {
		t.Fatal("expected the nsenter agent for a non-nested child process")
	}

	// A process in a nested user namespace must be resumed with CONTINUE.
	pid := startNestedNSHelper(t)
	if !mountRequestFromNestedUserNS(uint32(pid), uint32(os.Getpid()), "remount") {
		t.Fatal("expected CONTINUE for a process in a nested user-ns")
	}
}

// The cached variant must classify the same way as the uncached one.
func TestMountRequestFromNestedUserNSCached(t *testing.T) {
	cache := newMountNSOwnerCache()

	// If the mount-ns owner can't be determined, the request must be
	// dispatched to the nsenter agent as usual.
	if mountRequestFromNestedUserNSCached(4294967295, uint32(os.Getpid()), "remount", cache) {
		t.Fatal("expected the nsenter agent for an undeterminable mount-ns owner")
	}

	// A plain (non-nested) child process shares the test process' (i.e.,
	// the modeled container's) mount namespace owner: it must be served by
	// the nsenter agent as well.
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Skipf("failed to start a plain child process: %v", err)
	}
	t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
	})
	if mountRequestFromNestedUserNSCached(uint32(cmd.Process.Pid), uint32(os.Getpid()), "remount", cache) {
		t.Fatal("expected the nsenter agent for a non-nested child process")
	}

	// A process in a nested user namespace must be resumed with CONTINUE.
	pid := startNestedNSHelper(t)
	if !mountRequestFromNestedUserNSCached(uint32(pid), uint32(os.Getpid()), "remount", cache) {
		t.Fatal("expected CONTINUE for a process in a nested user-ns")
	}
}

// The comparison against the owner captured at container registration time
// must take precedence over the container init process' CURRENT mount-ns
// owner: when the init process itself unshared a nested user/mount namespace
// after registering (e.g., an "unshare -Urm" entrypoint), the tracee shares
// the init process' current (nested) mount-ns owner, and only the captured
// owner classifies the request as nested.
func TestInNestedUserNSWithOwnerCaptured(t *testing.T) {
	initPid, traceePid := startNestedNSChild(t)

	// Model the owner captured at registration time (before the init
	// process unshared): the test process' mount-ns owner, which differs
	// from the nested user namespace the init process and its child now
	// share.
	captured, err := userNSOfMountNS("/proc/self/ns/mnt")
	if err != nil {
		t.Skipf("cannot inspect the test process' namespaces: %v", err)
	}

	// Sanity check of the gap: comparing against the init process' current
	// mount-ns owner reports the tracee as NOT nested (both are in the
	// nested namespace the init process unshared into).
	nested, err := inNestedUserNS(uint32(traceePid), uint32(initPid))
	if err != nil {
		t.Skipf("cannot inspect the helper processes' namespaces: %v", err)
	}
	if nested {
		t.Fatal("the live comparison unexpectedly reports the tracee as nested; the test no longer models the gap")
	}

	// The registration-time owner must classify the tracee as nested.
	nested, err = inNestedUserNSWithOwner(uint32(traceePid), uint32(initPid), captured, userNSOfMountNS)
	if err != nil || !nested {
		t.Fatalf("inNestedUserNSWithOwner() with the captured owner = %v, %v; want true, nil", nested, err)
	}

	// With no captured owner, the comparison falls back to the init
	// process' current mount-ns owner (the behavior up to 0.7.5).
	nested, err = inNestedUserNSWithOwner(uint32(traceePid), uint32(initPid), "", userNSOfMountNS)
	if err != nil || nested {
		t.Fatalf("inNestedUserNSWithOwner() without a captured owner = %v, %v; want false, nil (live fallback)", nested, err)
	}
}

func TestInNestedUserNSWithOwner(t *testing.T) {
	const (
		traceeNS    = "/proc/1234/ns/mnt"
		containerNS = "/proc/5678/ns/mnt"
	)

	resolve := func(owners map[string]string, failOn string) func(string) (string, error) {
		return func(path string) (string, error) {
			if path == failOn {
				return "", errors.New("injected failure")
			}
			return owners[path], nil
		}
	}

	for _, tc := range []struct {
		name     string
		owners   map[string]string
		failOn   string
		captured string
		want     bool
		wantErr  bool
	}{
		{
			// The regression case: the container init unshared a nested
			// user/mount namespace after registering. The tracee shares the
			// init process' CURRENT (nested) mount-ns owner, so the live
			// comparison reports "not nested"; the captured owner (the
			// container's original one) reports it as nested.
			name:     "init unshared after registration",
			owners:   map[string]string{traceeNS: "user:[2]", containerNS: "user:[2]"},
			captured: "user:[1]",
			want:     true,
		},
		{
			// An ordinary container process: the captured owner matches the
			// tracee's owner.
			name:     "ordinary container process",
			owners:   map[string]string{traceeNS: "user:[1]", containerNS: "user:[1]"},
			captured: "user:[1]",
			want:     false,
		},
		{
			// A process in a user namespace nested in the container's.
			name:     "nested user-ns",
			owners:   map[string]string{traceeNS: "user:[2]", containerNS: "user:[1]"},
			captured: "user:[1]",
			want:     true,
		},
		{
			// No captured owner: fall back to the init process' current
			// mount-ns owner.
			name:     "no captured owner falls back to the live owner",
			owners:   map[string]string{traceeNS: "user:[1]", containerNS: "user:[1]"},
			captured: "",
			want:     false,
		},
		{
			name:     "tracee owner unknown",
			owners:   map[string]string{containerNS: "user:[1]"},
			failOn:   traceeNS,
			captured: "user:[1]",
			wantErr:  true,
		},
		{
			name:     "container owner unknown without a captured owner",
			owners:   map[string]string{traceeNS: "user:[1]"},
			failOn:   containerNS,
			captured: "",
			wantErr:  true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := inNestedUserNSWithOwner(1234, 5678, tc.captured, resolve(tc.owners, tc.failOn))
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected an error")
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("inNestedUserNSWithOwner() = %v, %v; want %v, nil", got, err, tc.want)
			}
		})
	}
}

// The cached variant with a captured owner must classify the same way.
func TestMountRequestFromNestedUserNSCachedOwner(t *testing.T) {
	cache := newMountNSOwnerCache()

	captured, err := userNSOfMountNS("/proc/self/ns/mnt")
	if err != nil {
		t.Skipf("cannot inspect the test process' namespaces: %v", err)
	}

	// A plain child process shares the test process' (i.e., the modeled
	// container's) mount namespace owner: it must be served by the nsenter
	// agent.
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Skipf("failed to start a plain child process: %v", err)
	}
	t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
	})
	if mountRequestFromNestedUserNSCachedOwner(uint32(cmd.Process.Pid), uint32(os.Getpid()), captured, "remount", cache) {
		t.Fatal("expected the nsenter agent for a non-nested child process")
	}

	// A process in a nested user namespace must be resumed with CONTINUE.
	pid := startNestedNSHelper(t)
	if !mountRequestFromNestedUserNSCachedOwner(uint32(pid), uint32(os.Getpid()), captured, "remount", cache) {
		t.Fatal("expected CONTINUE for a process in a nested user-ns")
	}

	// With no captured owner, the comparison falls back to the container
	// init process' current mount-ns owner (here: the test process').
	if mountRequestFromNestedUserNSCachedOwner(uint32(cmd.Process.Pid), uint32(os.Getpid()), "", "remount", cache) {
		t.Fatal("expected the nsenter agent for a non-nested child process (live fallback)")
	}

	// If the mount-ns owner can't be determined, the request must be
	// dispatched to the nsenter agent as usual.
	if mountRequestFromNestedUserNSCachedOwner(4294967295, 4294967295, captured, "remount", cache) {
		t.Fatal("expected the nsenter agent for an undeterminable mount-ns owner")
	}
}

// The mount-ns owner cache must not return a stale owner when the pid's
// mount namespace changes under it (the process unshares a new mount
// namespace, or the pid is reused): entries are validated by the mount-ns
// file's dev/ino, so a changed namespace must re-resolve to the new owner.
// A stale entry could otherwise produce a false "not nested" result for a
// process that moved into a nested user namespace.
func TestMountNSOwnerCacheInvalidatedOnNSChange(t *testing.T) {
	if _, err := exec.LookPath("unshare"); err != nil {
		t.Skip("unshare(1) not available")
	}

	// The helper reports when it's ready, then (once we write a newline to
	// its stdin) execs "unshare -Urm", replacing its own mount namespace
	// (same pid) with one owned by a new nested user namespace.
	var stderr strings.Builder
	cmd := exec.Command("sh", "-c", "echo ready; read line; exec unshare -Urm sleep 60")
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Skipf("failed to create the helper's stdout pipe: %v", err)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Skipf("failed to create the helper's stdin pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Skipf("failed to start the helper: %v", err)
	}
	t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
	})

	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "ready" {
		t.Skipf("the helper failed to start: %v (stderr: %s)", err, stderr.String())
	}

	cache := newMountNSOwnerCache()
	pid := uint32(cmd.Process.Pid)

	// The helper shares the test process' mount namespace: the cached owner
	// must be the test process' mount-ns owner.
	want, err := userNSOfMountNS("/proc/self/ns/mnt")
	if err != nil {
		t.Skipf("cannot inspect the test process' namespaces: %v", err)
	}
	owner1, err := cache.owner(pid)
	if err != nil || owner1 != want {
		t.Skipf("cannot resolve the helper's initial mount-ns owner: %q (err: %v), want %q", owner1, err, want)
	}

	// Make the helper unshare a new mount namespace (same pid).
	if _, err := stdin.Write([]byte("\n")); err != nil {
		t.Fatalf("failed to trigger the helper's unshare: %v", err)
	}

	// The next lookup must detect that the mount namespace changed and
	// re-resolve the owner (poll briefly: the unshare may not have
	// completed yet).
	owner2 := owner1
	for i := 0; i < 100 && owner2 == owner1; i++ {
		owner2, err = cache.owner(pid)
		if err != nil {
			break
		}
		if owner2 != owner1 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("failed to re-resolve the mount-ns owner after the unshare: %v", err)
	}
	if owner2 == owner1 {
		t.Fatal("the cache returned a stale mount-ns owner after the pid's mount namespace changed")
	}

	// Consequence: with the fresh owner, the helper's mount-ns is now owned
	// by a user namespace different from the (modeled) container's, and the
	// detection must report it as nested instead of trusting the stale
	// "same owner" entry.
	nested, err := inNestedUserNSCachedOwner(pid, uint32(os.Getpid()), "", cache)
	if err != nil || !nested {
		t.Fatalf("inNestedUserNSCachedOwner() = %v, %v; want true, nil after the mount-ns change", nested, err)
	}
}
