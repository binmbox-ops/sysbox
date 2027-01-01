// sysbox-runc:
// Docker embedded-DNS aliasing performed at container start time.

package libcontainer

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/opencontainers/runc/libcontainer/configs"
	"golang.org/x/sys/unix"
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
// access from the host is enough for that); the updates themselves are
// performed by helper processes that enter the container's namespaces (see
// below), since both the iptables rules and the per-netns sysctls and
// read-only bind mounts can't be manipulated from the host's namespaces.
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

	// Point the container's resolv.conf at the gateway. Docker bind-mounts
	// resolv.conf into the container and it may be read-only (e.g., with a
	// read-only rootfs), so the update is performed by a helper inside the
	// container's mount namespace: it writes in place -- preserving the
	// file's owner and permissions -- and briefly remounts the bind
	// read-write (and flips it back) when needed, mirroring the create-time
	// path.
	var resolvconfMount *configs.Mount
	for _, m := range c.config.Mounts {
		if m.Destination == "/etc/resolv.conf" &&
			m.Flags&unix.MS_RDONLY == unix.MS_RDONLY {
			resolvconfMount = m
			break
		}
	}

	dnsReq := opReq{
		Op:     writeDockerDnsResolvconf,
		OldDns: dockerDnsIP,
		NewDns: defRoute,
	}
	if resolvconfMount != nil {
		dnsReq.Mount = *resolvconfMount
	}
	if err := c.handleOp(writeDockerDnsResolvconf, pid, []opReq{dnsReq}); err != nil {
		return err
	}

	return nil
}

// doDockerDnsResolvconfWrite rewrites the container's resolv.conf to point
// at the gateway instead of the Docker embedded DNS. It runs inside the
// container's mount namespace (the helper entered it), so the bind mount's
// read-only state is the one that applies. roMount, when non-nil, is the
// read-only resolv.conf bind mount from the container config; it is briefly
// remounted read-write, written, and flipped back to read-only.
func doDockerDnsResolvconfWrite(oldDns, newDns string, roMount *configs.Mount) error {
	return doDockerDnsResolvconfWriteAt("/etc/resolv.conf", oldDns, newDns, roMount)
}

// doDockerDnsResolvconfWriteAt is doDockerDnsResolvconfWrite with an
// explicit path (for unit testing).
func doDockerDnsResolvconfWriteAt(path, oldDns, newDns string, roMount *configs.Mount) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}

	newData := strings.Replace(string(data), oldDns, newDns, -1)

	err = writeFileInPlace(path, []byte(newData))
	if err == nil {
		return nil
	}

	// The file is on a read-only (or otherwise protected) bind mount:
	// remount it read-write, write, and flip it back -- the same approach
	// as the create-time path (see switchDockerDnsIP).
	if roMount == nil || roMount.Destination == "" {
		return err
	}

	if rerr := remountReadwrite(roMount); rerr != nil {
		return err
	}

	err = writeFileInPlace(path, []byte(newData))
	if err != nil {
		_ = remountReadonly(roMount)
		return err
	}

	if rerr := remountReadonly(roMount); rerr != nil {
		return rerr
	}

	return nil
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
