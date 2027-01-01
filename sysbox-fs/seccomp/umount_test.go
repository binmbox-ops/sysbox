package seccomp

import (
	"errors"
	"os"
	"reflect"
	"testing"

	"github.com/nestybox/sysbox-fs/domain"
	"github.com/nestybox/sysbox-fs/nsenter"
)

// umountDispatchParser models a parser that sees the unmount target as a
// sysbox-fs base mount of the given filesystem type (as a new procfs/sysfs
// mount resumed with CONTINUE is seen by sysbox-fs: FsType proc or sysfs,
// Root "/"). The target must not be "/proc" or "/sys", or process() rejects
// the unmount with EBUSY before reaching the nested-user-ns check.
type umountDispatchParser struct {
	domain.MountInfoParserIface
	fstype string
}

func (p umountDispatchParser) IsSysboxfsBaseMount(string) bool    { return true }
func (p umountDispatchParser) IsSysboxfsSubmount(string) bool     { return false }
func (p umountDispatchParser) HasNonSysboxfsSubmount(string) bool { return false }
func (p umountDispatchParser) IsRoMount(*domain.MountInfo) bool   { return true }
func (p umountDispatchParser) GetInfo(string) *domain.MountInfo {
	return &domain.MountInfo{MountID: 10, FsType: p.fstype, MountPoint: "/some/proc"}
}
func (p umountDispatchParser) GetSysboxfsSubMounts(string) []string { return nil }

type umountDispatchMountService struct {
	domain.MountServiceIface
	fstype string
}

func (s *umountDispatchMountService) NewMountInfoParser(domain.ContainerIface, domain.ProcessIface, bool, bool, bool) (domain.MountInfoParserIface, error) {
	return umountDispatchParser{fstype: s.fstype}, nil
}

// dispatchUmountRequest builds an umount request for a proc/sysfs base mount
// whose target is neither "/proc" nor "/sys".
func dispatchUmountRequest(fstype string) (*umountSyscallInfo, *dispatchNSenter) {
	svc := &umountDispatchMountService{fstype: fstype}
	nss := &dispatchNSenter{resp: &domain.NSenterMessage{Type: domain.UmountSyscallResponse}}
	tracer := &syscallTracer{service: &SyscallMonitorService{mts: svc, nss: nss}}
	u := &umountSyscallInfo{
		syscallCtx: syscallCtx{
			reqId: 42, root: "/", cntr: dispatchContainer{},
			processInfo: dispatchProcess{}, tracer: tracer,
		},
		UmountSyscallPayload: &domain.UmountSyscallPayload{
			Header: domain.NSenterMsgHeader{},
			Mount:  domain.Mount{Target: "/some/proc"},
		},
	}
	return u, nss
}

// A new procfs/sysfs mount requested by a process whose mount namespace is
// owned by a user namespace different from the container's is resumed with
// CONTINUE, so the kernel mounts it in the process' mount namespace. An
// unmount of that mount then lands in process() as a base proc/sysfs mount;
// the same limitation applies there (the nsenter agent can't enter the
// process' namespaces), so it must be resumed with CONTINUE as well instead
// of being dispatched to the agent (nestybox/sysbox#1062, #1072).
func TestUmountNestedUserNSContinue(t *testing.T) {
	pid := startNestedNSHelper(t)

	for _, fstype := range []string{"proc", "sysfs"} {
		u, nss := dispatchUmountRequest(fstype)
		u.pid = uint32(pid)

		got, err := u.process()
		want := u.tracer.createContinueResponse(u.reqId)
		if err != nil || !reflect.DeepEqual(got, want) || len(nss.reqs) != 0 {
			t.Fatalf("nested-user-ns %s unmount not resumed with CONTINUE: response=%+v error=%v nsenter-requests=%d",
				fstype, got, err, len(nss.reqs))
		}
	}
}

// Regression guard: an ordinary container process (its mount namespace is
// owned by the container's user namespace, like sysbox-fs' reference check)
// must still be served by the nsenter agent for base proc/sysfs unmounts.
func TestUmountOrdinaryProcessDispatched(t *testing.T) {
	for _, fstype := range []string{"proc", "sysfs"} {
		u, nss := dispatchUmountRequest(fstype)

		got, err := u.process()
		if err != nil {
			t.Fatalf("%s unmount: %v", fstype, err)
		}
		if !reflect.DeepEqual(got, u.tracer.createSuccessResponse(u.reqId)) {
			t.Fatalf("%s unmount not dispatched to the nsenter agent: response=%+v", fstype, got)
		}
		if len(nss.reqs) != 1 {
			t.Fatalf("%s unmount: expected one nsenter request, got %d", fstype, len(nss.reqs))
		}
	}
}

// If the nsenter agent dies before reporting its first-child pid (e.g., it
// can't enter the process' namespaces; nestybox/sysbox#1072), the unmount
// of a base proc/sysfs mount must be resumed with CONTINUE (the kernel
// applies it with the process' own privileges) instead of failing, just
// like mount requests are (see sendMountEvent in mount.go).
func TestUmountAgentDiedContinue(t *testing.T) {
	for _, fstype := range []string{"proc", "sysfs"} {
		t.Run(fstype, func(t *testing.T) {
			u, nss := dispatchUmountRequest(fstype)
			nss.sendErr = nsenter.ErrFirstChildPid

			got, err := u.process()
			want := u.tracer.createContinueResponse(u.reqId)
			if err != nil || !reflect.DeepEqual(got, want) || len(nss.reqs) != 1 {
				t.Fatalf("%s unmount not resumed with CONTINUE after the agent died: response=%+v error=%v nsenter-requests=%d",
					fstype, got, err, len(nss.reqs))
			}
		})
	}
}

// Failures of the nsenter dispatch other than the agent dying before
// reporting its pid must keep failing the unmount (they are reported to the
// seccomp layer, which turns them into an error response), not be silently
// resumed with CONTINUE.
func TestUmountAgentOtherError(t *testing.T) {
	u, nss := dispatchUmountRequest("proc")
	nss.sendErr = errors.New("boom")

	got, err := u.process()
	if err == nil || err.Error() != "boom" || got != nil {
		t.Fatalf("expected the nsenter dispatch failure to propagate: response=%+v error=%v", got, err)
	}
}

// The mount-ns owner cache must return the same owner as resolving it on
// every request, and must keep working when the same pid is looked up
// repeatedly (the hot path).
func TestMountNSOwnerCache(t *testing.T) {
	cache := newMountNSOwnerCache()

	pid := uint32(os.Getpid())
	first, err := cache.owner(pid)
	if err != nil {
		t.Skipf("cannot inspect the test process' namespaces: %v", err)
	}
	if first == "" {
		t.Fatal("empty user-ns owner identifier")
	}

	// Repeated lookups must hit the cache and return the same owner.
	for i := 0; i < 3; i++ {
		got, err := cache.owner(pid)
		if err != nil || got != first {
			t.Fatalf("cached owner mismatch: %q (err: %v), want %q", got, err, first)
		}
	}

	// A pid whose mount-ns can't be resolved must report an error and must
	// not poison the cache.
	if _, err := cache.owner(4294967295); err == nil {
		t.Fatal("expected an error for a nonexistent pid")
	}
	if _, err := cache.owner(4294967295); err == nil {
		t.Fatal("expected an error for a nonexistent pid (second lookup)")
	}
}
