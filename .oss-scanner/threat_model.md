# Threat model

## What this project does and where untrusted input enters

Sysbox is a container runtime: OCI-compatible components that let
"system containers" (systemd init, docker-in-container, sshd, ...) run
next to ordinary containers on the same host. Components:

- `sysbox-runc` — OCI container runtime (runc fork), runs as root on the
  host;
- `sysbox-mgr` — root host daemon managing sysbox container state over a
  unix socket;
- `sysbox-fs` — FUSE-based filesystem used inside sysbox containers;
- `recvtty` — terminal helper binary run on the host during `exec` with a
  TTY.

The primary untrusted input is the container workload itself: everything a
process inside a container does — syscalls, filesystem operations, device
access, resource usage, network traffic. Sysbox containers are designed to
run privileged-style workloads (systemd, dockerd), so the security boundary
is NOT "container root vs container" but "container vs host". Assume the
workload inside a container is actively trying to escape.

Secondary untrusted input: container images (rootfs contents and metadata),
configuration handed to the runtime (OCI spec, runtime arguments), and the
sysbox-mgr unix socket API (only host root should be able to use it).

## Components that matter most / least

- `sysbox-runc` and `sysbox-mgr` matter most: they run as root on the host
  and mediate everything crossing the boundary. A container-to-host escape
  there is critical.
- `sysbox-fs` matters (FUSE mount handling, per-container filesystem views);
  bugs here can also leak the host filesystem.
- `recvtty` matters less but is in scope.
- Packaging (`sysbox-pkgr/`), CI (`.github/`) and documentation are out of
  scope.

## How to exercise it

The build (`.oss-scanner/Dockerfile`) produces static linux/amd64 binaries:
`sysbox-runc/build/amd64/sysbox-runc`, `sysbox-fs/build/amd64/sysbox-fs`,
`sysbox-mgr/build/amd64/sysbox-mgr`,
`sysbox-runc/contrib/cmd/recvtty/recvtty`.

To run a sysbox container: start `sysbox-mgr` and `sysbox-fs` on the host,
then `sysbox-runc` with a sysbox-flavoured OCI spec (or docker with
`--runtime=sysbox-runc`). Unit tests live per component
(`sysbox-runc`, `sysbox-fs`, `sysbox-mgr`, `sysbox-libs`; `make test` in
each). Integration-style checks worth running: a container that tries to
write host paths outside its rootfs/mounts, mount devices, access host
devices, and introspect host PID/network namespaces.

## How you rate severity

- Any container-to-host escape (writing/reading host files outside the
  container's rootfs and mounts, manipulating host processes, host device
  access, escalation to host root) is critical.
- Memory corruption in the host-side components (sysbox-runc, sysbox-mgr,
  sysbox-fs, recvtty) reachable from container-controlled input is high+;
  critical if it can lead to RCE on the host.
- DoS of the container's own workload is medium; host-wide impact or daemon
  crash/kill is high.
- Information leaks of host data across containers or to the host are high.

## Anything to leave alone

- Sysbox containers running systemd/dockerd with elevated capabilities
  inside the container is by design, not a vulnerability.
- The runc CVEs already backported in this tree (CVE-2019-5736,
  CVE-2021-43784, CVE-2022-29162, CVE-2024-21626, CVE-2024-45310) and the
  sysbox-specific fixes listed in CHANGELOG 0.7.3 (including the SELinux MLS
  context-label fix for issue #1071 and the binfmt_misc mount-label fix) are
  intentional; report them only as NEW variants, not as the original bugs.
- Vendored third-party code under `vendor/` is upstream; report issues there
  only if reachable from the boundaries described above.