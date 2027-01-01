// sysbox-runc:
// Docker embedded-DNS aliasing performed at container start time.

package libcontainer

import (
	"fmt"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/opencontainers/runc/libcontainer/configs"
)

const (
	// dockerDnsIP is the Docker embedded DNS resolver address that Docker
	// places in the resolv.conf of containers attached to user-defined
	// networks.
	dockerDnsIP = "127.0.0.11"

	// dockerDnsSwitchRouteTimeout is the maximum time to wait for the
	// container's default route to show up once its task has been created.
	// The runtime configures the network right after creating the task and
	// before starting it, so the route is normally already there; the wait
	// only guards against runtime ordering differences.
	dockerDnsSwitchRouteTimeout = 5 * time.Second

	// dockerDnsSwitchRouteInterval is how often the default route is
	// re-checked while waiting for it to show up.
	dockerDnsSwitchRouteInterval = 100 * time.Millisecond

	// dockerDnsSwitchIptablesAttempts is the number of attempts to rewrite
	// the container's iptables rules. Docker may install the DOCKER_OUTPUT
	// nat rules shortly after the default route appears; iptables-restore
	// is atomic, so retrying is safe.
	dockerDnsSwitchIptablesAttempts = 3

	// dockerDnsSwitchIptablesInterval is the pause between iptables
	// rewrite attempts.
	dockerDnsSwitchIptablesInterval = 500 * time.Millisecond
)

// SwitchDockerDnsAtStart performs the Docker embedded-DNS aliasing for a
// container whose network was configured only after its task was created.
//
// Docker Engine <= 27 configured the container's network during
// 'runc create' (via the libnetwork prestart hook), so switchDockerDnsIP()
// could perform the aliasing at create time. Starting with Docker Engine 28
// the prestart hook is gone and the network is configured after task
// creation and before the task is started (moby/moby#47406): at create time
// the container has no default route and no DOCKER_OUTPUT iptables rules
// yet, so switchDockerDnsIP() skips the aliasing (the #834 guard) and the
// sys container keeps 'nameserver 127.0.0.11'.
//
// This method is meant to be called from the 'start' command, i.e., after
// the runtime has configured the container's network. It is a no-op when:
//
//   - the container was not configured for the Docker DNS switch, or
//   - the aliasing was already performed at create time (Docker <= 27), or
//   - the container doesn't use the Docker embedded DNS resolver.
//
// The container's resolv.conf is inspected through /proc/<pid>/root (read
// access from the host is enough for that). The iptables rules and the
// per-netns sysctls are updated by a helper process that enters the
// container's network namespace (see below), since neither can be
// manipulated from the host's namespaces. The resolv.conf update itself,
// on the other hand, is written from the host side directly to the bind
// mount's source file, since a read-only (or locked read-only) bind can't
// be rewritten from inside the container.
//
// See Sysbox issue #1063.
func (c *linuxContainer) SwitchDockerDnsAtStart() error {
	if !c.config.SwitchDockerDns {
		return nil
	}

	pid := c.initProcess.pid()

	// The container's resolv.conf, as seen through the container's mount
	// namespace (Docker bind-mounts it into the container).
	resolvconf := fmt.Sprintf("/proc/%d/root/etc/resolv.conf", pid)

	if _, err := os.Stat(resolvconf); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return newSystemErrorWithCausef(err, "stating %s", resolvconf)
	}

	nameservers, err := getDnsNameservers(resolvconf)
	if err != nil {
		return err
	}

	needSwitch := false
	for _, ns := range nameservers {
		if ns == dockerDnsIP {
			needSwitch = true
		}
	}

	if !needSwitch {
		// Not using the Docker embedded DNS, or the aliasing was already
		// performed at create time (Docker <= 27).
		return nil
	}

	// Wait briefly for the container's default route to show up.
	routePath := fmt.Sprintf("/proc/%d/net/route", pid)
	deadline := time.Now().Add(dockerDnsSwitchRouteTimeout)
	defRoute := ""
	for {
		defRoute, err = getDefaultRouteFromPath(routePath)
		if err != nil {
			return err
		}
		if defRoute != "" {
			break
		}
		if time.Now().After(deadline) {
			return newSystemError(fmt.Errorf("timed out waiting for the container's default route in %s", routePath))
		}
		time.Sleep(dockerDnsSwitchRouteInterval)
	}

	// Have a helper process enter the container's network namespace and
	// rewrite the iptables rules to alias the Docker DNS to the gateway
	// (same mechanism as the create-time switch; the container image may
	// not have a compatible iptables package). The same helper also enables
	// route_localnet inside the container's netns (see rootfs_init_linux.go):
	// net sysctls are selected by the writer's netns
	// (current->nsproxy->net_ns), so writing them through
	// /proc/<pid>/root from sysbox-runc -- which lives in the host's netns --
	// would enable the sysctl on the host while the container keeps it off,
	// and packets DNATed to 127.0.0.11 would not reach.
	reqs := []opReq{
		{
			Op:     switchDockerDns,
			OldDns: dockerDnsIP,
			NewDns: defRoute,
		},
	}

	var iptErr error
	for attempt := 0; attempt < dockerDnsSwitchIptablesAttempts; attempt++ {
		if iptErr = c.handleOp(switchDockerDns, pid, reqs); iptErr == nil {
			break
		}
		time.Sleep(dockerDnsSwitchIptablesInterval)
	}
	if iptErr != nil {
		return iptErr
	}

	// Point the container's resolv.conf at the gateway.
	//
	// Docker bind-mounts a per-container resolv.conf file (on the host) into
	// the container at /etc/resolv.conf. The previous implementation ran a
	// helper inside the container's mount namespace that rewrote the file in
	// place and, when the bind was read-only (e.g., with a read-only
	// rootfs), briefly remounted it read-write. That fails when the mount is
	// locked read-only (MNT_LOCK_READONLY): the remount is rejected, so the
	// aliasing is skipped (#1063). It also never worked at all: the helper
	// only enters the container's mount and PID namespaces, and entering a
	// mount namespace doesn't change a process's root, so the absolute path
	// /etc/resolv.conf resolved to the *host's* file, not the container's.
	//
	// Instead, perform the update from the host side, directly to the bind
	// mount's source file: the container's /etc/resolv.conf is a view onto
	// that same file (same inode), so an in-place write to the source is
	// immediately visible inside the container, needs no remounting (the
	// read-only state and MNT_LOCK_READONLY are irrelevant), and preserves
	// the file's owner and permissions. Docker's source file is
	// per-container, so the write affects nothing else.
	//
	// If the config has no such bind mount, fall back to the container's
	// view of the file through /proc/<pid>/root; that write is subject to
	// the bind's read-only state, so it can still fail on a read-only
	// container (in which case the failure is non-fatal: start.go logs it
	// and the container keeps the unswitched DNS configuration, as it would
	// without this fix).
	//
	// On a read-only container the config's bind source is a sysbox-mgr ro
	// anchor (an ro bind of the original host file) rather than the original
	// file itself; dockerDnsResolvconfWriteTarget() resolves it back to the
	// original file (see resolveRoAnchorSource), since writing through the
	// anchor fails with EROFS.
	if err := writeDockerDnsResolvconf(dockerDnsResolvconfWriteTarget(c.config.Mounts, resolvconf), dockerDnsIP, defRoute); err != nil {
		return err
	}

	return nil
}

// dockerDnsResolvconfWriteTarget returns the path to write the Docker DNS
// update to. It is the host-side source of the container's /etc/resolv.conf
// bind mount when the container config has one and its source is a regular
// file; otherwise it is the given fallback path (the container's view of
// the file, reached through /proc/<pid>/root).
//
// On a read-only container the bind's source is a sysbox-mgr ro anchor (an
// ro bind of the original host file; see resolveRoAnchorSource), which is
// resolved back to the original file -- writing through the anchor itself
// would fail with EROFS.
func dockerDnsResolvconfWriteTarget(mounts []*configs.Mount, fallback string) string {
	return dockerDnsResolvconfWriteTargetResolve(mounts, fallback, resolveRoAnchorSource)
}

// dockerDnsResolvconfWriteTargetResolve is dockerDnsResolvconfWriteTarget
// with an injectable ro-anchor resolver (for unit testing).
func dockerDnsResolvconfWriteTargetResolve(mounts []*configs.Mount, fallback string, resolveAnchor func(string) (string, error)) string {
	for _, m := range mounts {
		if m.Destination != "/etc/resolv.conf" || (!m.IsBind() && m.Device != "bind") {
			continue
		}

		source := m.Source

		if isRoAnchorPath(source) {
			// Read-only container: resolve the ro anchor back to the
			// original host file. If that isn't possible, the anchor
			// (and the container's view of the file) is read-only
			// anyway: use the fallback and let the caller report the
			// error (the switch failure is non-fatal, see
			// SwitchDockerDnsAtStart).
			resolved, err := resolveAnchor(source)
			if err != nil || resolved == "" {
				return fallback
			}
			source = resolved
		}

		if fi, err := os.Stat(source); err == nil && fi.Mode().IsRegular() {
			return source
		}

		// The bind's source is missing or not a regular file: writing
		// through it isn't possible, so use the fallback.
		return fallback
	}

	return fallback
}

// roAnchorDirName is the name of the directory (under the sysbox-mgr data
// root, /var/lib/sysbox by default) in which sysbox-mgr creates the
// per-container read-only "ro anchors" of a read-only container's read-only
// bind mounts (see roAnchorSubdir and setupRoAnchor() in sysbox-mgr).
const roAnchorDirName = "ro-anchors"

// hostMountinfoPath is the mountinfo file used to resolve ro anchors; a
// variable for unit testing.
var hostMountinfoPath = "/proc/self/mountinfo"

// isRoAnchorPath returns true if path is a sysbox-mgr ro-anchor path
// (<data-root>/ro-anchors/<container-id>/<sanitized-source>).
func isRoAnchorPath(path string) bool {
	return strings.Contains(path, "/"+roAnchorDirName+"/")
}

// parseMountinfoRoot returns the "root" field of the mountinfo entry whose
// mount point is mountPoint. For a bind mount the root field holds the path
// of the bound file within the mount's source filesystem -- for a source
// filesystem mounted at the host root, that is the original host path.
// Returns false when no entry with a usable (absolute, non-root) root field
// exists.
func parseMountinfoRoot(mountinfo, mountPoint string) (string, bool) {
	for _, line := range strings.Split(mountinfo, "\n") {
		// Space-separated fields: 0 mount ID, 1 parent ID, 2 major:minor,
		// 3 root, 4 mount point, 5 mount options, then optional fields and
		// the "-" separator -- so the positions above are fixed. Note that
		// the kernel octal-escapes special characters in paths; anchor
		// paths (container IDs) contain none.
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		if fields[4] == mountPoint && strings.HasPrefix(fields[3], "/") && fields[3] != "/" {
			return fields[3], true
		}
	}
	return "", false
}

// resolveRoAnchorSource resolves a sysbox-mgr ro-anchor path back to the
// original host source file. The anchor is a read-only bind of that file (so
// writing through the anchor fails with EROFS), and the anchor's name is a
// lossy sanitization of the source path, so it can't be reversed; instead,
// the host's mountinfo reports the bound file's path in the root field of
// the anchor's mount entry. The resolved path is returned only when it stats
// to the same device and inode as the anchor -- proving it is the same file
// even when the source filesystem is not mounted at the host root (where the
// mountinfo root field would not be the host path).
func resolveRoAnchorSource(anchor string) (string, error) {
	data, err := os.ReadFile(hostMountinfoPath)
	if err != nil {
		return "", err
	}

	root, ok := parseMountinfoRoot(string(data), anchor)
	if !ok {
		return "", fmt.Errorf("no mountinfo entry with a usable root field for ro-anchor %s", anchor)
	}

	if err := verifySameFile(anchor, root); err != nil {
		return "", err
	}

	return root, nil
}

// verifySameFile returns an error unless the two paths stat to the same
// device and inode (i.e., they are the same file).
func verifySameFile(a, b string) error {
	stA, err := os.Stat(a)
	if err != nil {
		return err
	}
	stB, err := os.Stat(b)
	if err != nil {
		return err
	}

	sysA, ok := stA.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("cannot stat %s", a)
	}
	sysB, ok := stB.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("cannot stat %s", b)
	}

	if sysA.Dev != sysB.Dev || sysA.Ino != sysB.Ino {
		return fmt.Errorf("%s and %s are not the same file", a, b)
	}

	return nil
}

// writeDockerDnsResolvconf rewrites the resolv.conf at the given path to
// point at the gateway instead of the Docker embedded DNS. The write is
// in-place, preserving the file's owner, permissions and inode.
func writeDockerDnsResolvconf(path, oldDns, newDns string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}

	newData := strings.Replace(string(data), oldDns, newDns, -1)

	return writeFileInPlace(path, []byte(newData))
}

// writeFileInPlace truncates and rewrites an existing file in place, so
// its owner, permissions and inode are preserved (unlike a
// create-new-file-and-rename approach).
func writeFileInPlace(name string, data []byte) error {
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		return err
	}
	defer f.Close()

	_, err = f.Write(data)
	return err
}
