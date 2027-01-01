//go:build linux
// +build linux

package libcontainer

import (
	"os"
	"syscall"
	"testing"
)

func TestWriteFileInPlace(t *testing.T) {
	dir := t.TempDir()
	name := dir + "/file"

	// Start from a longer content, owned by a different user, so that we
	// can verify the write preserves the inode's owner, mode, and truncates
	// the old content.
	if err := os.WriteFile(name, []byte("old-long-content\n"), 0640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(name, 1234, 5678); err != nil {
		t.Skipf("cannot chown in this environment: %v", err)
	}

	if err := writeFileInPlace(name, []byte("new\n")); err != nil {
		t.Fatalf("writeFileInPlace: unexpected error: %v", err)
	}

	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "new\n" {
		t.Errorf("file content = %q, want %q", data, "new\n")
	}

	st, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0640 {
		t.Errorf("file mode = %v, want -rw-r-----", st.Mode().Perm())
	}
	stat := st.Sys().(*syscall.Stat_t)
	if stat.Uid != 1234 || stat.Gid != 5678 {
		t.Errorf("file owner = %d:%d, want 1234:5678", stat.Uid, stat.Gid)
	}
}

func TestDoDockerDnsResolvconfWriteAt(t *testing.T) {
	dir := t.TempDir()
	name := dir + "/resolv.conf"

	content := "nameserver 127.0.0.11\noptions ndots:0\n"
	if err := os.WriteFile(name, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(name, 1234, 5678); err != nil {
		t.Skipf("cannot chown in this environment: %v", err)
	}

	if err := doDockerDnsResolvconfWriteAt(name, "127.0.0.11", "172.17.0.1", nil); err != nil {
		t.Fatalf("doDockerDnsResolvconfWriteAt: unexpected error: %v", err)
	}

	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	want := "nameserver 172.17.0.1\noptions ndots:0\n"
	if string(data) != want {
		t.Errorf("file content = %q, want %q", data, want)
	}

	// The write must be in-place: the file's owner is preserved.
	st, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	stat := st.Sys().(*syscall.Stat_t)
	if stat.Uid != 1234 || stat.Gid != 5678 {
		t.Errorf("file owner = %d:%d, want 1234:5678", stat.Uid, stat.Gid)
	}

	// A missing file is an error.
	missing := dir + "/missing"
	if err := doDockerDnsResolvconfWriteAt(missing, "127.0.0.11", "172.17.0.1", nil); err == nil {
		t.Error("doDockerDnsResolvconfWriteAt: expected an error for a missing file, got nil")
	}
}

// TestOpReqTypeValues pins the numeric values of the op request types: they
// are serialized as ints over the init-helper pipe, so existing values must
// stay stable (new ones may only be appended).
func TestOpReqTypeValues(t *testing.T) {
	for op, want := range map[opReqType]int{
		bind:                     0,
		switchDockerDns:          1,
		chown:                    2,
		mkdir:                    3,
		rootfsIDMap:              4,
		overlay:                  5,
		sysfs:                    6,
		writeDockerDnsResolvconf: 7,
	} {
		if int(op) != want {
			t.Errorf("op %d: got value %d, want %d", op, int(op), want)
		}
	}
}
