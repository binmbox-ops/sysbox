// sysbox-runc:
// Docker embedded-DNS aliasing performed at container start time.

package libcontainer

import (
	"fmt"
	"os"
	"strings"
	"time"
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
// All container-side files are accessed through /proc/<pid>/root (and
// /proc/<pid>/net for the route table), which reflects the container's
// mount and network namespaces without entering them.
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
	// not have a compatible iptables package).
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
	oldData, err := os.ReadFile(resolvconf)
	if err != nil {
		return newSystemErrorWithCausef(err, "reading %s", resolvconf)
	}

	newData := strings.Replace(string(oldData), dockerDnsIP, defRoute, -1)
	if err := os.WriteFile(resolvconf, []byte(newData), 0644); err != nil {
		return newSystemErrorWithCausef(err, "writing %s", resolvconf)
	}

	// Enable routing of local-host addresses to ensure packets make it to
	// the Docker DNS (127.0.0.11:53) after the DNAT above, same as the
	// create-time switch. The container's procfs (through /proc/<pid>/root)
	// is tagged with the container's network namespace, so this writes the
	// container's per-netns sysctl, not the host's.
	routeLocalnet := fmt.Sprintf("/proc/%d/root/proc/sys/net/ipv4/conf/all/route_localnet", pid)
	if err := os.WriteFile(routeLocalnet, []byte("1"), 0644); err != nil {
		return newSystemErrorWithCausef(err, "writing %s", routeLocalnet)
	}

	return nil
}
