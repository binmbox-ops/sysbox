package seccomp

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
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
