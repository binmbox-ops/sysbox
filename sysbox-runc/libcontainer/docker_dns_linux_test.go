//go:build linux
// +build linux

package libcontainer

import (
	"os"
	"syscall"
	"testing"

	"github.com/opencontainers/runc/libcontainer/configs"
	"golang.org/x/sys/unix"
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

func TestWriteDockerDnsResolvconf(t *testing.T) {
	dir := t.TempDir()
	name := dir + "/resolv.conf"

	content := "nameserver 127.0.0.11\noptions ndots:0\n"
	if err := os.WriteFile(name, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(name, 1234, 5678); err != nil {
		t.Skipf("cannot chown in this environment: %v", err)
	}

	if err := writeDockerDnsResolvconf(name, "127.0.0.11", "172.17.0.1"); err != nil {
		t.Fatalf("writeDockerDnsResolvconf: unexpected error: %v", err)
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
	if err := writeDockerDnsResolvconf(missing, "127.0.0.11", "172.17.0.1"); err == nil {
		t.Error("writeDockerDnsResolvconf: expected an error for a missing file, got nil")
	}
}

func TestDockerDnsResolvconfWriteTarget(t *testing.T) {
	dir := t.TempDir()
	source := dir + "/resolv.conf"
	if err := os.WriteFile(source, []byte("nameserver 127.0.0.11\n"), 0644); err != nil {
		t.Fatal(err)
	}
	notRegular := dir + "/adir"
	if err := os.Mkdir(notRegular, 0755); err != nil {
		t.Fatal(err)
	}

	fallback := "/proc/1234/root/etc/resolv.conf"

	resolvBind := func(src string) *configs.Mount {
		return &configs.Mount{
			Source:      src,
			Destination: "/etc/resolv.conf",
			Device:      "bind",
			Flags:       unix.MS_BIND,
		}
	}

	tests := []struct {
		name   string
		mounts []*configs.Mount
		want   string
	}{
		{
			name:   "bind source is used when it is a regular file",
			mounts: []*configs.Mount{resolvBind(source)},
			want:   source,
		},
		{
			name:   "non-bind mount at the destination is ignored",
			mounts: []*configs.Mount{{Source: "tmpfs", Destination: "/etc/resolv.conf", Device: "tmpfs"}},
			want:   fallback,
		},
		{
			name:   "missing bind source falls back",
			mounts: []*configs.Mount{resolvBind(dir + "/missing")},
			want:   fallback,
		},
		{
			name:   "non-regular bind source falls back",
			mounts: []*configs.Mount{resolvBind(notRegular)},
			want:   fallback,
		},
		{
			name:   "no resolv.conf mount falls back",
			mounts: nil,
			want:   fallback,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := dockerDnsResolvconfWriteTarget(tt.mounts, fallback); got != tt.want {
				t.Errorf("dockerDnsResolvconfWriteTarget() = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestOpReqTypeValues pins the numeric values of the op request types: they
// are serialized as ints over the init-helper pipe, so existing values must
// stay stable (new ones may only be appended).
func TestOpReqTypeValues(t *testing.T) {
	for op, want := range map[opReqType]int{
		bind:            0,
		switchDockerDns: 1,
		chown:           2,
		mkdir:           3,
		rootfsIDMap:     4,
		overlay:         5,
		sysfs:           6,
	} {
		if int(op) != want {
			t.Errorf("op %d: got value %d, want %d", op, int(op), want)
		}
	}
}
