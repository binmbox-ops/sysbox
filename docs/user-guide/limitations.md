# Sysbox User Guide: Functional Limitations

This document describes functional restrictions and limitations of Sysbox and
the containers created by it.

## Contents

-   [Sysbox Container Limitations](#sysbox-container-limitations)
-   [Docker Restrictions](#docker-restrictions)
-   [Kubernetes Restrictions](#kubernetes-restrictions)
-   [Sysbox Functional Limitations](#sysbox-functional-limitations)

## Sysbox Container Limitations

Sysbox enables containers to run applications or system software such as
systemd, Docker, Kubernetes, K3s, etc., seamlessly & securely (e.g., no
privileged containers, no complex setups).

While our goal is for Sysbox containers to run **any software that runs on
bare-metal or VMs**, this is still a work-in-progress.

Thus, there are some limitations at this time. The table below describes these.

| Limitation    | Description       | Affected Software | Planned Fix |
| --------      | --------------- | ----- | :--: |
| mknod         | Fails with "operation not permitted". | Software that creates devices such as /dev/tun, /dev/tap, /dev/fuse, etc. Note that Sysbox pre-creates and exposes the devices it manages on your behalf (see the Host device access row below). | WIP |
| binfmt-misc   | On hosts with kernel 6.7+, Sysbox namespaces binfmt_misc (since v0.6.7) and multi-arch builds work. On older kernels it fails with "permission denied". | Software that uses /proc/sys/fs/binfmt_misc inside the container on hosts with kernel < 6.7 (e.g., buildx+QEMU for multi-arch builds). | WIP |
| Nested user-namespace | Mount, umount and sysfs/procfs mount requests from processes in nested user namespaces are supported since v0.7.5 (v0.7.6 further improved the nested-namespace detection), so tools such as bubblewrap and `unshare -Urm` work inside Sysbox containers. | Software that deeply nests user namespaces (e.g., Docker + userns-remap inside a Sysbox container). Note that the Sysbox container is fake-root already, so this implies nesting Linux user-namespaces. | Yes |
| Host device access | Devices handled by Sysbox's device manager (e.g., /dev/net/tun and NVIDIA/AMD/Intel GPU devices) are created by sysbox-mgr with proper ownership inside the container (since v0.7.2). Other host devices exposed to the container (e.g., `docker run --devices ...`) still show up with "nobody:nogroup" ownership, so access to them will fail with "permission denied" unless the device grants read/write permissions to "others". | Software that needs access to host device types beyond the ones the device manager handles. | Yes |
| rpc-pipefs    | Mounting rpc-pipefs fails with "permission denied". | Running an NFS server inside the Sysbox container. | Yes |
| insmod        | Fails with "operation not permitted". | Can't load kernel modules from inside containers. | TBD |

**NOTES:**

-   "WIP" means the fix is being worked-on right now. "TBD" means a
    decision is yet to be made.

-   If you find other software that fails inside the Sysbox container, please open
    a GitHub issue so we can add it to the list and work on a fix.

## Docker Restrictions

This section describes restrictions when using Docker + Sysbox.

These restrictions are in place because they reduce or break container-to-host
isolation, which is one of the key features of Sysbox.

Note that some of these options (e.g., --privileged) are typically needed when
running complex workloads in containers. With Sysbox, this is no longer needed.

| Limitation    | Description     | Comment |
| ----------    | --------------- | ------- |
| docker --privileged | Does not work with Sysbox | Breaks container-to-host isolation. |
| docker --userns=host | Does not work with Sysbox | Breaks container-to-host isolation. |
| docker --pid=host | Does not work with Sysbox | Breaks container-to-host isolation. |
| docker --net=host | Does not work with Sysbox | Breaks container-to-host isolation. |

## Kubernetes Restrictions

This section describes restrictions when using Kubernetes + Sysbox.

Some of these restrictions are in place because they reduce or break
container-to-host isolation, which is one of the key features of Sysbox.

Note that some of these options (e.g., privileged: true) are typically needed when
running complex workloads in pods. With Sysbox, this is no longer needed.

| Limitation    | Description     | Comment |
| ----------    | --------------- | ------- |
| privileged: true  | Not supported in pod security context | Breaks container-to-host isolation. |
| hostNetwork: true  | Not supported in pod security context | Breaks container-to-host isolation. |
| hostIPC: true  | Not supported in pod security context | Breaks container-to-host isolation. |
| hostPID: true  | Not supported in pod security context | Breaks container-to-host isolation. |

**NOTE:** On K8s clusters with containerd v2.x, Sysbox pods that don't run
with a pod-level user namespace (i.e., without `hostUsers: false`, see the
[deployment chapter](deploy.md#deploying-pods-with-kubernetes--sysbox)) can
fail to start: containerd injects unprivileged-ports and ICMP sysctls into
such sandboxes and the writes fail with `EPERM`. Deploy the pods with
`hostUsers: false` (recommended), or disable the sysctl injection node-wide;
see the [troubleshooting section](troubleshoot-k8s.md#pod-fails-with-eperm-writing-sysctls-unprivileged-ports--icmp)
for details.

## Sysbox Functional Limitations

| Limitation    | Description     | Planned Fix |
| ----------    | --------------- | ------- |
| Sysbox must run as root | Sysbox needs root privileges on the host to perform the advanced OS virtualization it provides (e.g., procfs/sysfs emualtion, syscall trappings, etc.) | TBD |
| Container Checkpoint/Restore | Not yet supported | Yes |
| Sysbox Nesting | Running Sysbox inside a Sysbox container is not supported | TBD |
