package seccomp

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"syscall"
	"testing"

	"github.com/nestybox/sysbox-fs/domain"
	"github.com/nestybox/sysbox-fs/fuse"
	"github.com/nestybox/sysbox-fs/mount"
	"github.com/nestybox/sysbox-fs/nsenter"
	"golang.org/x/sys/unix"
)

// Embed unused interfaces so unexpected dispatch paths fail the test instead
// of being silently accepted by a permissive mock.
type dispatchProcess struct{ domain.ProcessIface }

func (dispatchProcess) Pid() uint32                         { return uint32(os.Getpid()) }
func (dispatchProcess) MountNsInode() (domain.Inode, error) { return 1, nil }
func (dispatchProcess) RootInode() uint64                   { return 2 }
func (dispatchProcess) Root() string                        { return "/" }

type dispatchContainer struct{ domain.ContainerIface }

func (dispatchContainer) IsMountInfoInitialized() bool  { return true }
func (dispatchContainer) InitProc() domain.ProcessIface { return dispatchProcess{} }
func (dispatchContainer) IsImmutableRoMountID(int) bool { return true }
func (dispatchContainer) ProcRoPaths() []string         { return nil }
func (dispatchContainer) ProcMaskPaths() []string       { return nil }

// No owner captured at registration time: the nested-user-ns detection must
// fall back to the container init process' current mount-ns owner.
func (dispatchContainer) RegistrationNSOwner() string { return "" }

// gap1Container models a container whose init process unshared a nested
// user/mount namespace after registering with sysbox-fs: the owner captured
// at registration time (captured) is the reference for the nested-user-ns
// detection, not the init process' current mount-ns owner.
type gap1Container struct {
	dispatchContainer
	captured string
}

func (c gap1Container) RegistrationNSOwner() string { return c.captured }

type dispatchParser struct{ domain.MountInfoParserIface }

func (dispatchParser) IsSysboxfsBaseMount(string) bool  { return false }
func (dispatchParser) IsSysboxfsSubmount(string) bool   { return false }
func (dispatchParser) IsRoMount(*domain.MountInfo) bool { return true }
func (dispatchParser) GetInfo(string) *domain.MountInfo { return &domain.MountInfo{MountID: 10} }

type dispatchMountService struct {
	domain.MountServiceIface
	helper domain.MountHelperIface
	parses int
}

type dispatchHandler struct{ domain.HandlerServiceIface }

func (s *dispatchMountService) MountHelper() domain.MountHelperIface { return s.helper }
func (s *dispatchMountService) NewMountInfoParser(domain.ContainerIface, domain.ProcessIface, bool, bool, bool) (domain.MountInfoParserIface, error) {
	s.parses++
	return dispatchParser{}, nil
}

// dispatchNSenter fakes the nsenter service: it records the requests that
// sysbox-fs sends and answers each of them with resp. If sendErr is set,
// SendRequestEvent fails with it instead (e.g., the agent died before
// reporting its first-child pid).
type dispatchNSenter struct {
	domain.NSenterServiceIface
	reqs    []*domain.NSenterMessage
	resp    *domain.NSenterMessage
	sendErr error
}

type dispatchEvent struct {
	domain.NSenterEventIface
	req *domain.NSenterMessage
}

func (n *dispatchNSenter) NewEvent(pid, uid, gid uint32, ns *[]domain.NStype,
	cloneFlags uint32, req, res *domain.NSenterMessage, async bool) domain.NSenterEventIface {
	return &dispatchEvent{req: req}
}

func (n *dispatchNSenter) SendRequestEvent(e domain.NSenterEventIface) error {
	n.reqs = append(n.reqs, e.(*dispatchEvent).req)
	return n.sendErr
}

func (n *dispatchNSenter) ReceiveResponseEvent(domain.NSenterEventIface) *domain.NSenterMessage {
	return n.resp
}

func dispatchRequest(flags uint64, fstype string) (*mountSyscallInfo, *dispatchMountService) {
	mts := mount.NewMountService()
	mts.Setup(nil, dispatchHandler{}, nil, nil)
	svc := &dispatchMountService{helper: mts.NewMountHelper()}
	nss := &dispatchNSenter{resp: &domain.NSenterMessage{Type: domain.MountSyscallResponse}}
	tracer := &syscallTracer{service: &SyscallMonitorService{mts: svc, nss: nss}}
	m := &mountSyscallInfo{
		syscallCtx: syscallCtx{
			reqId: 42, root: "/", cntr: dispatchContainer{},
			processInfo: dispatchProcess{}, tracer: tracer,
		},
		MountSyscallPayload: &domain.MountSyscallPayload{
			Mount: domain.Mount{Source: "/source", Target: "/protected", FsType: fstype, Flags: flags},
		},
	}
	return m, svc
}

func TestMountRemountPrecedence(t *testing.T) {
	extra := []uint64{unix.MS_MOVE, unix.MS_SHARED, unix.MS_PRIVATE, unix.MS_SLAVE, unix.MS_UNBINDABLE}
	for mask := 0; mask < 1<<len(extra); mask++ {
		flags := uint64(unix.MS_REMOUNT)
		for i, flag := range extra {
			if mask&(1<<i) != 0 {
				flags |= flag
			}
		}
		for _, bind := range []uint64{0, unix.MS_BIND} {
			for _, magic := range []uint64{0, unix.MS_MGC_VAL} {
				for _, fstype := range []string{"", "proc", "sysfs"} {
					f := flags | bind | magic
					t.Run(fmt.Sprintf("%x/%s", f, fstype), func(t *testing.T) {
						m, svc := dispatchRequest(f, fstype)
						got, err := m.process()
						want := m.tracer.createErrorResponse(m.reqId, syscall.EPERM)
						if err != nil || !reflect.DeepEqual(got, want) || svc.parses != 1 {
							t.Fatalf("immutable remount bypassed authorization: response=%+v error=%v parses=%d", got, err, svc.parses)
						}
					})
				}
			}
		}
	}
}

func TestMountDispatchControls(t *testing.T) {
	for _, tc := range []struct {
		name   string
		flags  uint64
		parses int
		direct bool
	}{
		{"move", unix.MS_MOVE, 0, false},
		{"propagation", unix.MS_PRIVATE, 0, false},
		{"bind-before-move", unix.MS_BIND | unix.MS_MOVE, 1, false},
		{"bind-before-propagation", unix.MS_BIND | unix.MS_PRIVATE, 1, false},
		{"new-with-magic", unix.MS_MGC_VAL, 1, false},
		{"remount-readonly", unix.MS_REMOUNT | unix.MS_BIND | unix.MS_RDONLY | unix.MS_MOVE, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, svc := dispatchRequest(tc.flags, "ext4")
			nss := m.tracer.service.nss.(*dispatchNSenter)
			got, err := m.process()

			// An authorized remount is executed by sysbox-fs (never resumed
			// via CONTINUE); every other path is left to the kernel.
			want := m.tracer.createContinueResponse(m.reqId)
			wantReqs := 0
			if tc.direct {
				want = m.tracer.createSuccessResponse(m.reqId)
				wantReqs = 1
			}

			if err != nil || !reflect.DeepEqual(got, want) || svc.parses != tc.parses || len(nss.reqs) != wantReqs {
				t.Fatalf("unexpected dispatch: response=%+v error=%v parses=%d nsenter-requests=%d",
					got, err, svc.parses, len(nss.reqs))
			}

			// The nsenter request must carry the arguments that were
			// validated, not a second read of the tracee's memory.
			if tc.direct {
				payload := *nss.reqs[0].Payload.(*[]*domain.MountSyscallPayload)
				if len(payload) != 1 || payload[0] != m.MountSyscallPayload {
					t.Fatalf("nsenter request does not carry the validated mount payload: %+v", payload)
				}
			}
		})
	}
}

func TestMountRemountDirectError(t *testing.T) {
	m, _ := dispatchRequest(unix.MS_REMOUNT|unix.MS_BIND|unix.MS_RDONLY, "ext4")
	nss := m.tracer.service.nss.(*dispatchNSenter)
	nss.resp = &domain.NSenterMessage{
		Type:    domain.ErrorResponse,
		Payload: fuse.IOerror{Code: syscall.EACCES},
	}

	got, err := m.process()
	want := m.tracer.createErrorResponse(m.reqId, syscall.EACCES)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("remount failure not reported to the tracee: response=%+v error=%v", got, err)
	}
}

// An authorized remount requested by a process whose mount namespace is
// owned by a user namespace different from the container's can't be dispatched
// to an nsenter agent (the agent can't enter the process' namespaces); it must
// be resumed with CONTINUE instead (nestybox/sysbox#1072).
func TestMountRemountNestedUserNSContinue(t *testing.T) {
	pid := startNestedNSHelper(t)
	m, svc := dispatchRequest(unix.MS_REMOUNT|unix.MS_BIND|unix.MS_RDONLY, "ext4")
	m.pid = uint32(pid)
	nss := m.tracer.service.nss.(*dispatchNSenter)

	got, err := m.process()
	want := m.tracer.createContinueResponse(m.reqId)
	if err != nil || !reflect.DeepEqual(got, want) || len(nss.reqs) != 0 || svc.parses != 1 {
		t.Fatalf("nested-user-ns remount not resumed with CONTINUE: response=%+v error=%v nsenter-requests=%d parses=%d",
			got, err, len(nss.reqs), svc.parses)
	}
}

// The same holds for new procfs mounts (nestybox/sysbox#1062): resume with
// CONTINUE instead of dispatching an nsenter agent that can't enter the
// process' namespaces.
func TestMountProcNestedUserNSContinue(t *testing.T) {
	pid := startNestedNSHelper(t)
	m, svc := dispatchRequest(0, "proc")
	m.pid = uint32(pid)
	nss := m.tracer.service.nss.(*dispatchNSenter)

	got, err := m.process()
	want := m.tracer.createContinueResponse(m.reqId)
	if err != nil || !reflect.DeepEqual(got, want) || len(nss.reqs) != 0 || svc.parses != 1 {
		t.Fatalf("nested-user-ns procfs mount not resumed with CONTINUE: response=%+v error=%v nsenter-requests=%d parses=%d",
			got, err, len(nss.reqs), svc.parses)
	}
}

// The same holds for new sysfs mounts (nestybox/sysbox#1062): the nsenter
// agent that builds the sysfs mount can't enter the namespaces of a process
// whose mount namespace is owned by a user namespace different from the
// container's; resume the mount with CONTINUE instead.
func TestMountSysfsNestedUserNSContinue(t *testing.T) {
	pid := startNestedNSHelper(t)
	m, svc := dispatchRequest(0, "sysfs")
	m.pid = uint32(pid)
	nss := m.tracer.service.nss.(*dispatchNSenter)

	got, err := m.process()
	want := m.tracer.createContinueResponse(m.reqId)
	if err != nil || !reflect.DeepEqual(got, want) || len(nss.reqs) != 0 || svc.parses != 1 {
		t.Fatalf("nested-user-ns sysfs mount not resumed with CONTINUE: response=%+v error=%v nsenter-requests=%d parses=%d",
			got, err, len(nss.reqs), svc.parses)
	}
}

// When the container init process itself unshared a nested user/mount
// namespace after registering, the registration-time owner (not the init
// process' current mount-ns owner) is the reference for the nested-user-ns
// detection: a tracee sharing the init process' CURRENT (nested) mount-ns
// must still be reported as nested and resumed with CONTINUE.
func TestMountRemountNestedUserNSCapturedOwner(t *testing.T) {
	pid := startNestedNSHelper(t)
	m, svc := dispatchRequest(unix.MS_REMOUNT|unix.MS_BIND|unix.MS_RDONLY, "ext4")
	m.pid = uint32(pid)
	// An owner that matches neither the tracee's nor the init process'
	// current mount-ns owner: only the registration-time capture can
	// classify the request correctly.
	m.cntr = gap1Container{captured: "user:[4294967294]"}
	nss := m.tracer.service.nss.(*dispatchNSenter)

	got, err := m.process()
	want := m.tracer.createContinueResponse(m.reqId)
	if err != nil || !reflect.DeepEqual(got, want) || len(nss.reqs) != 0 || svc.parses != 1 {
		t.Fatalf("remount by a process nested in the init process' post-registration unshare not resumed with CONTINUE: response=%+v error=%v nsenter-requests=%d parses=%d",
			got, err, len(nss.reqs), svc.parses)
	}
}

// If the nsenter agent dies before reporting its first-child pid (e.g., it
// can't enter the process' namespaces; nestybox/sysbox#1072), the remount
// must be resumed with CONTINUE (the kernel applies it with the process' own
// privileges) instead of failing with EINVAL.
func TestMountRemountDirectAgentDiedContinue(t *testing.T) {
	m, _ := dispatchRequest(unix.MS_REMOUNT|unix.MS_BIND|unix.MS_RDONLY, "ext4")
	nss := m.tracer.service.nss.(*dispatchNSenter)
	nss.sendErr = nsenter.ErrFirstChildPid

	got, err := m.process()
	want := m.tracer.createContinueResponse(m.reqId)
	if err != nil || !reflect.DeepEqual(got, want) || len(nss.reqs) != 1 {
		t.Fatalf("remount not resumed with CONTINUE after the agent died: response=%+v error=%v nsenter-requests=%d",
			got, err, len(nss.reqs))
	}
}

// The same fallback applies to new procfs and sysfs mounts.
func TestMountProcSysfsAgentDiedContinue(t *testing.T) {
	for _, fstype := range []string{"proc", "sysfs"} {
		t.Run(fstype, func(t *testing.T) {
			m, _ := dispatchRequest(0, fstype)
			nss := m.tracer.service.nss.(*dispatchNSenter)
			nss.sendErr = nsenter.ErrFirstChildPid

			got, err := m.process()
			want := m.tracer.createContinueResponse(m.reqId)
			if err != nil || !reflect.DeepEqual(got, want) || len(nss.reqs) != 1 {
				t.Fatalf("%s mount not resumed with CONTINUE after the agent died: response=%+v error=%v nsenter-requests=%d",
					fstype, got, err, len(nss.reqs))
			}
		})
	}
}

// Failures of the nsenter dispatch other than the agent dying before
// reporting its pid must keep failing the request (they are reported to the
// seccomp layer, which turns them into an error response), not be silently
// resumed with CONTINUE.
func TestMountRemountDirectAgentOtherError(t *testing.T) {
	m, _ := dispatchRequest(unix.MS_REMOUNT|unix.MS_BIND|unix.MS_RDONLY, "ext4")
	nss := m.tracer.service.nss.(*dispatchNSenter)
	nss.sendErr = errors.New("boom")

	got, err := m.process()
	if err == nil || err.Error() != "boom" || got != nil {
		t.Fatalf("expected the nsenter dispatch failure to propagate: response=%+v error=%v", got, err)
	}
}
