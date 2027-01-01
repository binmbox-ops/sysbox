//go:build linux
// +build linux

package libcontainer

import (
	"errors"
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

func TestParseMountinfoRoot(t *testing.T) {
	const dockerSrc = "/var/lib/docker/containers/abc123def456/resolv.conf"
	const anchor = "/var/lib/sysbox/ro-anchors/abc123def456/var-lib-docker-containers-abc123def456-resolv.conf"

	// The anchor entry is the live shape observed on the test host (docker
	// 29.1.3, sysbox ro-anchor of a --read-only container's resolv.conf
	// bind); the other entries exercise optional fields, a non-matching
	// mount point and malformed lines.
	mountinfo := "24 23 252:1 " + dockerSrc + " " + anchor + " ro,relatime - ext4 /dev/sda2 rw,errors=remount-ro\n" +
		"25 23 252:1 / /var/lib/docker rw,relatime - ext4 /dev/sda2 rw,errors=remount-ro\n" +
		"malformed line\n" +
		"26 23 253:0 /snap /var/snap/snapd ro - ext4 /dev/sda3 rw\n"

	if got, ok := parseMountinfoRoot(mountinfo, anchor); !ok || got != dockerSrc {
		t.Errorf("parseMountinfoRoot() = %q, %v; want %q, true", got, ok, dockerSrc)
	}

	// Optional fields after the mount options don't shift the field
	// positions.
	withTags := "28 27 252:1 " + dockerSrc + " " + anchor + " ro,relatime shared:1 master:2 - ext4 /dev/sda2 rw\n"
	if got, ok := parseMountinfoRoot(withTags, anchor); !ok || got != dockerSrc {
		t.Errorf("parseMountinfoRoot() with optional fields = %q, %v; want %q, true", got, ok, dockerSrc)
	}

	// A missing mount point is not found.
	if _, ok := parseMountinfoRoot(mountinfo, "/var/lib/sysbox/ro-anchors/other/x"); ok {
		t.Error("parseMountinfoRoot(): unexpected match for a missing mount point")
	}

	// A "/" root field is not a usable resolution.
	rootOnly := "27 23 252:1 / /mnt ro - ext4 /dev/sda2 rw\n"
	if _, ok := parseMountinfoRoot(rootOnly, "/mnt"); ok {
		t.Error("parseMountinfoRoot(): unexpected match for a root-only entry")
	}
}

func TestVerifySameFile(t *testing.T) {
	dir := t.TempDir()

	file := dir + "/file"
	if err := os.WriteFile(file, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}

	// A hard link stats to the same device and inode, standing in for the
	// anchor/original-file pair (a bind mount).
	link := dir + "/link"
	if err := os.Link(file, link); err != nil {
		t.Skipf("hard links not supported in this environment: %v", err)
	}
	if err := verifySameFile(file, link); err != nil {
		t.Errorf("verifySameFile() on a hard-linked pair: unexpected error: %v", err)
	}

	other := dir + "/other"
	if err := os.WriteFile(other, []byte("y"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := verifySameFile(file, other); err == nil {
		t.Error("verifySameFile(): expected an error for two different files, got nil")
	}

	if err := verifySameFile(file, dir+"/missing"); err == nil {
		t.Error("verifySameFile(): expected an error for a missing path, got nil")
	}
}

func TestResolveRoAnchorSource(t *testing.T) {
	dir := t.TempDir()

	// The "original host file" and the "anchor": a hard link stands in for
	// the anchor's bind of the original file (same device and inode).
	orig := dir + "/var-lib-docker-containers-abc123-resolv.conf"
	if err := os.WriteFile(orig, []byte("nameserver 127.0.0.11\n"), 0644); err != nil {
		t.Fatal(err)
	}
	anchor := dir + "/ro-anchor"
	if err := os.Link(orig, anchor); err != nil {
		t.Skipf("hard links not supported in this environment: %v", err)
	}

	// A fixture mountinfo with the anchor's bind entry (root field = the
	// original file path).
	mountinfoPath := dir + "/mountinfo"
	mountinfo := "24 23 252:1 " + orig + " " + anchor + " ro,relatime - ext4 /dev/sda2 rw\n"
	if err := os.WriteFile(mountinfoPath, []byte(mountinfo), 0644); err != nil {
		t.Fatal(err)
	}

	oldPath := hostMountinfoPath
	hostMountinfoPath = mountinfoPath
	defer func() { hostMountinfoPath = oldPath }()

	got, err := resolveRoAnchorSource(anchor)
	if err != nil {
		t.Fatalf("resolveRoAnchorSource(): unexpected error: %v", err)
	}
	if got != orig {
		t.Errorf("resolveRoAnchorSource() = %q, want %q", got, orig)
	}

	// An anchor with no mountinfo entry is an error.
	if _, err := resolveRoAnchorSource(dir + "/no-such-anchor"); err == nil {
		t.Error("resolveRoAnchorSource(): expected an error for an anchor with no mountinfo entry, got nil")
	}
}

func TestDockerDnsResolvconfWriteTargetRoAnchor(t *testing.T) {
	dir := t.TempDir()
	dockerSrc := dir + "/resolv.conf"
	if err := os.WriteFile(dockerSrc, []byte("nameserver 127.0.0.11\n"), 0644); err != nil {
		t.Fatal(err)
	}

	anchor := "/var/lib/sysbox/ro-anchors/abc123def456/var-lib-docker-containers-abc123def456-resolv.conf"
	fallback := "/proc/1234/root/etc/resolv.conf"

	anchorMount := &configs.Mount{
		Source:      anchor,
		Destination: "/etc/resolv.conf",
		Device:      "bind",
		Flags:       unix.MS_BIND,
	}
	plainMount := &configs.Mount{
		Source:      dockerSrc,
		Destination: "/etc/resolv.conf",
		Device:      "bind",
		Flags:       unix.MS_BIND,
	}

	// The anchor resolves to the original host file -> write there.
	resolveOK := func(string) (string, error) { return dockerSrc, nil }
	if got := dockerDnsResolvconfWriteTargetResolve([]*configs.Mount{anchorMount}, fallback, resolveOK); got != dockerSrc {
		t.Errorf("ro anchor resolved: got target %q, want %q", got, dockerSrc)
	}

	// Resolution fails -> fallback (the anchor and the container's view of
	// the file are read-only anyway).
	resolveErr := func(string) (string, error) { return "", errors.New("no mountinfo entry") }
	if got := dockerDnsResolvconfWriteTargetResolve([]*configs.Mount{anchorMount}, fallback, resolveErr); got != fallback {
		t.Errorf("ro anchor unresolvable: got target %q, want fallback %q", got, fallback)
	}

	// The resolved path is not a regular file -> fallback.
	resolveMissing := func(string) (string, error) { return dir + "/missing", nil }
	if got := dockerDnsResolvconfWriteTargetResolve([]*configs.Mount{anchorMount}, fallback, resolveMissing); got != fallback {
		t.Errorf("ro anchor resolving to a missing file: got target %q, want fallback %q", got, fallback)
	}

	// A plain (non-anchor) source is used as is; the resolver must not be
	// consulted.
	resolveBoom := func(string) (string, error) {
		t.Error("the anchor resolver must not be called for a plain source")
		return "", nil
	}
	if got := dockerDnsResolvconfWriteTargetResolve([]*configs.Mount{plainMount}, fallback, resolveBoom); got != dockerSrc {
		t.Errorf("plain source: got target %q, want %q", got, dockerSrc)
	}
}
