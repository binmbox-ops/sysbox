# Changelog
All notable changes to this project will be documented in this file.

## [0.8.0] - 2027-01-01
### Added
* Add a Talos Linux system extension (sysbox-pkgr/talos). It packages the sysbox-runc, sysbox-mgr, sysbox-fs and recvtty binaries together with statically linked rsync and fusermount3 (Talos ships neither), registers the `sysbox-runc` containerd CRI runtime handler via /etc/cri/conf.d, and runs the sysbox-mgr and sysbox-fs daemons as Talos extension services in host runner mode so they keep the host PID namespace they require. Requires Talos >= v1.14.0 (HeimdallOS v1.15.0 included). Ships a README, an OCI image build (Dockerfile + build-extension.sh), a static-helper build (build-helpers.sh), and a CI workflow (talos-extension.yml) that bakes the extension into installer boot assets for the latest Talos and HeimdallOS releases with imager.
* sysbox-mgr: add a `--subid-dir` option (default `/etc`) to relocate the subuid/subgid allocation files, for hosts where `/etc` is read-only (e.g., Talos Linux). When `/etc/subuid` and `/etc/subgid` are absent (e.g., a cluster deployed without the `EtcFileConfig` machine config documents), sysbox-mgr falls back to the per-file allocation files under `--subid-dir`, creating the directory if needed; `/etc` keeps precedence when both are present.
* talos-extension: ship a separate CRI part-file (`15-sysbox-no-unpriv-ports.part`) that sets `enable_unprivileged_ports = false` and `enable_unprivileged_icmp = false` in the containerd CRI configuration. Since containerd 2.0 the CRI plugin defaults both options to true, injecting `net.ipv4.ip_unprivileged_port_start=0` and `net.ipv4.ping_group_range` into every sandbox that uses neither the host network nor the host user namespaces; a Sysbox sandbox init runs in a child user namespace while the sandbox netns is created by containerd in the parent user namespace, so those `net.*` writes fail with EPERM and the sandbox never reaches Ready. This is a CRI-plugin-wide setting that applies to every runtime on the node: non-Sysbox containers likewise stop getting these sysctls injected (binding ports below 1024 again requires `CAP_NET_BIND_SERVICE`, ping `CAP_NET_RAW` — the pre-containerd-2.0 behavior). It is kept in a separate file from the `sysbox-runc` runtime handler registration so the two concerns stay independent.

### Changed
* sysbox-libs: `CmdExists` now resolves commands with `exec.LookPath` instead of spawning `/bin/sh -c "command -v ..."`, so the dependency preflight works on minimal hosts that ship no shell (e.g., Talos Linux).
* sysbox-runc: resolve the iptables tools (`iptables`, `iptables-save`, `iptables-restore`) from `/usr/sbin` and `/sbin` and then fall back to a `$PATH` lookup; minimal hosts (e.g., Talos Linux) ship them in `/usr/bin` only.

### Fixed
* sysbox-fs: resolve the container init pid reported by sysbox-runc across nested pid namespaces. When the container runtime runs inside a nested pid namespace (e.g., the Talos v1.15 sandboxd workload isolation), sysbox-runc registers the init pid relative to the sandbox pid namespace, which sysbox-fs — running in the host pid namespace — used to misinterpret, failing the registration with ESRCH or, on a pid collision, attaching to an unrelated host process. sysbox-fs now scans the host procfs for the process whose NSpid chain contains the reported pid at a nested level and validates the match against the init's process start time, which sysbox-runc now reports in a new additive proto field (`ContainerData.InitStartTime`). On regular hosts the translation is a validated no-op, and ambiguous or inconsistent resolutions fail closed.
* sysbox-mgr: resolve the runtime namespace paths reported by sysbox-runc across nested pid namespaces. When the container runtime runs inside a nested pid namespace (e.g., the Talos v1.15 sandboxd workload isolation), the sandbox-relative pid embedded in the netns path sysbox-runc reports (e.g., `/proc/2591/ns/net`) cannot be stat-ed by the host-pid-namespace sysbox daemons, and the Register/Update calls failed with ENOENT, blocking CRI container startup. sysbox-mgr now translates the pid in `/proc/<pid>/ns/<type>` paths with the new `linuxUtils.ResolveNsPath`, which scans the host procfs for the process whose NSpid chain contains the reported pid at its shallowest nested level (the same NSpid-chain approach as the sysbox-fs CRI init-pid fix above); the latent netns-inode tracking gap in sysbox-fs `ContainerPreRegister` is resolved through it as well. On regular hosts the translation is a validated no-op, and an unresolvable pid fails closed instead of stat-ing a foreign path.

## [0.7.6] - Unreleased
### Fixed
* sysbox-fs: close two holes in the nested user-namespace detection added in 0.7.5 ([#1072](https://github.com/nestybox/sysbox/issues/1072), [#1062](https://github.com/nestybox/sysbox/issues/1062)): the mount/umount requests of a process whose mount namespace is owned by a user namespace nested in the container's are now compared against the owner captured at container registration time, so containers whose init process itself unshares a nested user/mount namespace (e.g., an `unshare -Urm` entrypoint) are detected correctly; and if an nsenter agent still dies before reporting its first-child pid, the request is resumed with CONTINUE (applied by the kernel with the process' own privileges) instead of failing with EINVAL.
* sysbox-runc: perform the Docker embedded DNS (127.0.0.11) aliasing at container start for Docker >= 28, which removed the libnetwork prestart hook; the resolv.conf update now resolves the per-container read-only anchors back to the original host file (through the host's mountinfo) when writing the DNS update, so the aliasing also works for read-only bind-mounted `resolv.conf` and for system containers started with `--read-only`, and `route_localnet` is enabled inside the container's netns ([#1063](https://github.com/nestybox/sysbox/issues/1063)).
* sysbox-pkgr/k8s: pick the containerd config template that the RKE2/k3s service actually applies on k3s v1.37 and RKE2 1.33+ (containerd 2.x) — when both `config-v3.toml.tmpl` and `config.toml.tmpl` are present the service applies `config-v3.toml.tmpl` and ignores `config.toml.tmpl`, so patch the version 3 template for a version 3 config (and `config.toml.tmpl` when it is the only template) instead of only `config.toml.tmpl`, so the `sysbox-runc` registration survives service restarts on these hosts; never create `config.toml.tmpl` on a version 3 host (that would downgrade the config to version 2), warn about ephemeral registration instead; report a distinct status when containerd is managed by the k3s/rke2 service (restart it manually — the installer doesn't restart it to avoid taking down the daemonset); and accept Kubernetes v1.36 and v1.37 ([#1000](https://github.com/nestybox/sysbox/issues/1000), [#1068](https://github.com/nestybox/sysbox/issues/1068)).
* sysbox-pkgr: the sysbox-ce release deb now packages exactly the binaries built by the release workflow's `binaries` job (staged into the packaging container via `SYSBOX_PREBUILT_DIR`, with a byte-for-byte `cmp` verification step) instead of rebuilding them from a source copy without git metadata, so the binaries inside the deb are identical to the released `sysbox-runc`/`sysbox-fs`/`sysbox-mgr` assets and carry the correct commit stamp; the package maintainer is set to binmbox-ops and the release workflow writes the build git identity explicitly.
* sysbox-pkgr/alpine: load the `tun`, `configfs` and `fuse` kernel modules via `/etc/modules-load.d/sysbox.conf` and a post-install hook instead of hardcoded modprobe calls in the OpenRC init script; the service now depends on the OpenRC modules service (aports pattern, no kernel-flavor dependency). `fuse` is required because `/dev/fuse` does not appear on its own on Alpine linux-virt, and the `fuse3` dependency does not load it.

## [0.7.5] - 2027-01-01
Release withdrawn on 2027-01-01: the announced #1063 read-only DNS fix was not present in the published build (the fix branch was empty); the fix ships in 0.7.6. The v0.7.5 git tag remains; the GitHub release was removed.
### Fixed
* sysbox-fs: resume mount, umount and sysfs/procfs mount requests from processes in nested user namespaces (bubblewrap, `unshare -Urm`, rootless container engines) — they are no longer dispatched to an nsenter agent that cannot join the nested namespaces ([#1072](https://github.com/nestybox/sysbox/issues/1072), [#1062](https://github.com/nestybox/sysbox/issues/1062)).
* sysbox-runc: mount sysfs in the container's network namespace, so `/sys/class/net` exposes the container's interfaces instead of the host's topology ([#1041](https://github.com/nestybox/sysbox/issues/1041)).
* sysbox-fs/nsenter: reap only the tracked nsenter parent processes instead of a process-wide `wait4(-1)` sweep, fixing intermittent `fusermount3` waitid/ECHILD failures during concurrent container creation ([#1044](https://github.com/nestybox/sysbox/issues/1044)).
* sysbox-fs: make the shared-memory sysctl namespacing check hang-proof (raw syscalls in the child, bounded parent wait with a kill timeout), so startup cannot hang when another thread holds a runtime/allocator lock at clone time ([#1047](https://github.com/nestybox/sysbox/issues/1047)).
* sysbox-pkgr/k8s: register the `sysbox-runc` runtime in the containerd config v3 section that containerd 2.x reads (repairing nodes configured by earlier installers and dropping stale v2 entries); detect the RKE2 and k3s containerd config paths; keep the registration in `config.toml.tmpl` on template-managed nodes so it survives service restarts; copy the default runtime's cgroup driver; wait for the kubelet to report the handler before removing the startup taint ([#1000](https://github.com/nestybox/sysbox/issues/1000)).

## [0.7.4] - 2027-01-01
### Added
* CI: security scanning workflows — CodeQL (Go), gosec + govulncheck + Trivy (dependencies and config), with SARIF results uploaded to the Security tab.

### Security
* Updated the Go toolchain to 1.26.12 and vulnerable dependencies across all Go modules: `golang.org/x/net` v0.64.0, `google.golang.org/grpc` v1.84.1, `go.opentelemetry.io/otel` v1.47.0, `github.com/opencontainers/selinux` v1.13.0 (GO-2025-4098, container escape/DDoS via procfs write redirects), `golang.org/x/text` v0.45.0, `golang.org/x/sys` v0.51.0, `github.com/cilium/ebpf` v0.22.0; `govulncheck` reports zero reachable vulnerabilities in all Sysbox modules.
* Hardening from the security scans (gosec, CodeQL, Trivy): sysbox-mgr/sysbox-fs log files are created with mode 0600 (G302); sysbox-runc rejects out-of-range `--user` uid/gid and CRIU page-server port values instead of silently truncating them (G109, go/incorrect-integer-conversion).
* Pinned container base images: sysbox-pkgr/k8s Dockerfile.sysbox-ce uses a digest-pinned base image (plus `yum clean all`), k8s daemonset manifests use fixed image tags, and sysbox-dockerfiles demo images reference tagged/digested bases (DS-0001, KSV-0013).

## [0.7.3] - 2026-12-31
### Added
* Add Alpine Linux package (sysbox-pkgr/alpine): static binaries plus an openrc service, validated on Alpine 3.25; fuse3 declared as a dependency (sysbox-fs requires fusermount3).
* Add Alpine support to the sysbox setup script (scr/sysbox).
* Add GitHub Actions release automation: static binaries, sysbox-ce deb (jammy baseline) and Alpine apk packages published on v* tags.

### Security
* Backport runc fixes: CVE-2021-43784 (netlink Bytemsg.Serialize length overflow), CVE-2022-29162 (inheritable capabilities), CVE-2024-45310 (rootfs MkdirAll path scoping) and CVE-2026-41579 (fd-based /dev initialisation).

### Fixed
* sysbox-mgr: skip default devices not present in the host (e.g. hosts without tun/configfs), so Sysbox starts instead of failing the preflight check.
* Split mount options on unquoted commas only ([nestybox/sysbox#1071](https://github.com/nestybox/sysbox/issues/1071)): SELinux MLS contexts such as `context="system_u:object_r:container_file_t:s0:c1,c2"` were split at the comma inside the quotes, producing invalid mount options (EINVAL on overlay mounts). Quote-aware SplitOpts in sysbox-libs/overlayUtils, applied to overlay mount options (sysbox-mgr rootfsCloner, sysbox-runc workdir).
* sysbox-runc: do not apply the SELinux mount label to binfmt_misc mounts. On SELinux-enabled hosts the kernel rejects a `context=` mount option on non-whitelisted filesystem types (binfmt_misc) mounted inside a user namespace (`selinux_set_mnt_opts()` returns -EACCES), which made every container creation fail; binfmt_misc mounts (added by sysbox-mgr in syscont mode) now get an empty mount label, same as proc/sysfs.

## [0.7.2] - 2026-11-22
### Added
* Add device-passthrough (GPU and VPN tunneling) support.
* Fix `/proc/uptime` so that it is seekable and tools such as procps can refresh it.
* Fix a sysbox-fs deadlock risk by no longer holding the container-state lock across fuse mount and unmount.
* Keep the sysbox-fs seccomp session open on a transient `POLLERR`.
* Fix sysbox-fs crashes and misbehavior with requests from processes whose pid cannot be resolved, and when capabilities are not loaded.
* Fix the nsenter agent's personality when its pid namespace does not match `/proc`.
* Fix relative overlay paths coming from Docker's overlay2 storage driver (sysbox-mgr and sysbox-runc).
* Treat a missing `/proc/modules` (kernels built without module support) as "module not present" instead of failing sysbox-mgr startup.
* Open the sysbox-mgr, sysbox-fs and sysbox-runc log files without `O_SYNC`.
* Move the per-container read-only anchors to `<data-root>/ro-anchors/<container-id>`.
* Update the grpc dependency in sysbox-fs.
* Add release automation and packaging CI for the Sysbox packages, and improve the Sysbox test suite and its installer-mode test target.

### Security
* Fix read-only bind mounts (including the kernel-header and kernel-module mounts and plain `-v host:container:ro` mounts) being made writable from inside a container via `mount_setattr(2)`. Sysbox now anchors these mounts read-only before the container's user namespace is created, so the kernel locks them. See advisories GHSA-2m3j-rq9r-wgjr (sysbox-mgr), GHSA-73r3-r76m-fg8q (sysbox-runc) and GHSA-x375-85ph-86x2 (sysbox-ipc). Read-only file binds that need shiftfs (because their source cannot be ID-mapped) are not covered.
* Fix immutable read-only mounts being remounted read-write from inside a container by spoofing the `mount(2)` filesystem-type argument, by mixing remount with move or propagation flags, or by racing the syscall arguments. See advisory GHSA-j5mr-7rj2-7p5x (sysbox-fs).
* Fix host files being read, overwritten or deleted through symlinks and image-supplied data-root paths when sysbox-mgr syncs special volumes (Docker, containerd, kubelet, k0s, k3s, rke2, buildkit) in and out of a container. See advisories GHSA-x9jv-fw95-9w3q (sysbox-mgr) and GHSA-29f3-v999-h2q5 (sysbox-runc).

## [0.7.1] - 2026-07-28
### Added
* Support Sysbox on Ubuntu 24.04 with kernel 6.8+ under containerd 2.x; fixes sysfs mount failures ("mount through procfd: operation not permitted") during container/pod creation (issue [#1013](https://github.com/nestybox/sysbox/issues/1013)).
* Fix bug where a container's requested `--ulimit nofile` soft value silently failed to apply when the hard limit exceeded Go's internal rlimit cache threshold (issue [#1014](https://github.com/nestybox/sysbox/issues/1014)).
* Fix nil-pointer crash in sysbox-fs triggered when a container shares another container's network namespace via `docker run --network container:<id>`.
* Fix deadlock in sysbox-fs that could occur when many Docker containers are started/stopped concurrently inside a Sysbox container (issue [#998](https://github.com/nestybox/sysbox/issues/998)).
* Fix sysbox-mgr serializing container registration behind a global lock unnecessarily, slowing down concurrent container restores when Docker is slow to respond.
* Fix bind mounts failing (or silently landing in the wrong place) when a mount's destination is nested inside another pending mount via a symlink in the container image; affected K8s pods mounting a volume at `/run` on images with a `/var/run -> /run` symlink (issue [#1026](https://github.com/nestybox/sysbox/issues/1026)).
* Update grpc dependency to pick up an HTTP/2 flood-protection fix.
* Remove usage of deprecated Go standard library packages (e.g., `io/ioutil`) across Sysbox components.

## [0.7.0] - 2025-03-02
### Added
* Port runc security patches for CVE-2025-3133, CVE-2025-52881, CVE-52565.
* Support volatile overlayfs remounting.
* Add features command to sysbox-runc.
* Enable newer versions of runc to run inside Sysbox containers properly by trapping openat2 system call to allow access to sysbox-fs mounts under /proc and /sys.
* sysbox-deploy-k8s: add support for k8s v1.33, v1.34, and v1.35. Deprecate support for v1.29 to v1.31.
* sysbox-deploy-k8s: enable compatibility with K8s user-namespaces (requires containerd v2.0.5+ or CRI-O).
* sysbox-deploy-k8s: don't install CRI-O when K8s cluster has containerd 2.0.5+.
* Update docs to indicate support for K8s user-namespaces (requires `hostUsers: false` directive in pod spec).

## [0.6.7] - 2025-05-09
### Added
  * Add support for binfmt_misc namespacing inside Sysbox containers (kernel 6.7+); issue [#592](https://github.com/nestybox/sysbox/issues/592).
  * Add edition and version info in sysbox-mgr and sysbox-fs logs.
  * Fix bug when starting/stopping containers with large number of layers, on kernels without idmapping or shiftfs.
  * Fix bug when unmounting fuse device inside Sysbox container (issue [#854](https://github.com/nestybox/sysbox/issues/854)).
  * Fix bug causing failure to open /proc/sys/kernel/shm inside Sysbox container (issues [#903](https://github.com/nestybox/sysbox/issues/903), [#909](https://github.com/nestybox/sysbox/issues/909)).
  * Fix bug causing false-negatives when checking for shiftfs support in hosts (issue [#922](https://github.com/nestybox/sysbox/issues/922))
  * Fix bug causing sysbox-mgr to consume CPU cycles when idle (issue [#915](https://github.com/nestybox/sysbox/issues/915)).
  * sysbox-deploy-k8s: add support for K8s v1.32 and deprecated support for K8s v1.28.

## [0.6.6] - 2025-01-03
### Added
  * Add support for k8s v1.31 and deprecate k8s v1.27.
  * Ensure latest OCI runc works inside Sysbox containers (issue [#879](https://github.com/nestybox/sysbox/issues/879)).
  * Retry fix for bug in sysbox-fs that resulted in left-over nsenter mounts of procfs and sysfs (issue [#829](https://github.com/nestybox/sysbox/issues/829)).
  * Fix bug in parsing of subid limits in /etc/login.defs (issue [#870](https://github.com/nestybox/sysbox/issues/870)).
  * Fix bug in Sysbox shiftfs checker that was causing false negatives.

## [0.6.5] - 2024-11-08
### Added
  * Update to Golang 1.22.
  * Implement 'relaxed-read-only' mode to ease the bind-mount requirements of read-only containers.
  * Enhance sysbox-fs emulation to allow writes to '/proc/sys/kernel/shm*' paths.
  * Fix emulation of /proc/sys/kernel/random (issue [#785](https://github.com/nestybox/sysbox/issues/785)).
  * Fix bug in sysbox-fs that resulted in left-over nsenter mounts of procfs and sysfs (issue [#829](https://github.com/nestybox/sysbox/issues/829)).
  * Fix issue causing Sysbox to slow down due to the accumulation of large numbers of mountpoints when '--allow-immutable-unmounts' knob is set to 'false'.
  * Skip dns change when default route doesn't exists (issue [#834](https://github.com/nestybox/sysbox/issues/834)).
  * Fix issue breaking read() operations over '/sys/kernel' nodes with non-zero offsets.
  * Return error for disallowed unmount of sysbox-fs managed mountpoint (issue [#808](https://github.com/nestybox/sysbox/issues/808)).
  * sysbox-deploy-k8s: add support for K8s v1.29 and v1.30.
  * sysbox-deploy-k8s: deprecate support of K8s v1.26.
  * sysbox-deploy-k8s: add support for incremental Sysbox upgrades.
  * sysbox-deploy-k8s: introduce logic to config Sysbox's daemons through a configMap.
  * sysbox-deploy-k8s: increase 'vm.max_map_count' to satisfy mmap-demanding apps (Elastic).
  * sysbox-deploy-k8s: enhance logic to detect Sysbox's config-environment changes (sysctl vars).
  * sysbox-deploy-k8s: fix issue preventing Sysbox installation from concluding during upgrades.
  * sysbox-deploy-k8s: fix for race-condition in GKE clusters.
  * sysbox-deploy-k8s: fix for 'sysbox-installer-helper' to workaround dpkg error.
  * sysbox-deploy-k8s: check for existence of 'unprivileged_userns_clone' procfs node before attempting to write().
  * sysbox-deploy-k8s: delete preexisting sysbox pods during upgrade or re-installation process.

## [0.6.4] - 2024-04-06
### Added
  * Fix to allowing running x86 apps in Sysbox containers (issue [#350](https://github.com/nestybox/sysbox/issues/350)).
  * Fix sysbox-fs nsenter mount leak.
  * Fix sysbox emulation of /proc and /sys in containers for kernels 6.5+.
  * Add hardening against CVE-2024-21626.
  * Fix ordering of mounts under /run for containers with systemd (issue [#767](https://github.com/nestybox/sysbox/issues/767)).

## [0.6.3] - 2024-01-08
### Added
  * Fix to ensure "docker --net=host" works inside Sysbox containers (issue [#712](https://github.com/nestybox/sysbox/issues/712)).
  * Fix bug when mounting host kernel headers into containers (issue [#727](https://github.com/nestybox/sysbox/issues/727)).
  * Fix emulation of /sys/devices/virtual/* inside containers (issue [#719](https://github.com/nestybox/sysbox/issues/719)).
  * Don't intercept *xattr syscalls by default (improves performance).
  * Add feature to skip shiftfs and idmapping on specific container files/dirs (via `SYSBOX_SKIP_UID_SHIFT` container env var).
  * Fix bug with fsuid-map-fail-on-error config option.
  * Fix bug with pivot-root inside Sysbox containers (ensures docker:24-dind image can run inside Sysbox containers).
  * sysbox-deploy-k8s: add support for Kubernetes v1.27 and v1.28.
  * sysbox-deploy-k8s: automatically detect installation on GKE clusters and set up configs accordingly.
  * sysbox-deploy-k8s: support installation on Debian-based K8s nodes.
  * sysbox-deploy-k8s: don't install shiftfs on K8s nodes with kernel >= 5.19.
### Removed
  * sysbox-deploy-k8s: deprecated support for K8s v1.24 and v1.25 (EOL'd).

## [0.6.2] - 2023-06-09
### Added
  * Fix bug in Sysbox's checking of host support for idmapping and shiftfs.
  * Fix storage leak in /var/lib/sysbox when using Sysbox on K8s clusters.
  * Fix bug in Sysbox's handling of "docker run -w" flag.
  * Change disable-inner-image-preload flag to allow running (but not committing) sysbox containers with preloaded inner images.
  * Set disable-inner-image-preload flag in Sysbox K8s deployments to improve performance when stopping pods.

## [0.6.1] - 2023-04-07
### Added
  * Added support for ID-mapped overlayfs lower layers; eliminates need for shiftfs and Sysbox rootfs chown; requires kernel 5.19+.
  * Have Sysbox perform shiftfs and ID-mapping functional checks during init (issue [#596](https://github.com/nestybox/sysbox/issues/596)).
  * Fixed rootfs cloning to prevent inode leakage (for hosts with kernel < 5.19 and no shiftfs) (issue [#570](https://github.com/nestybox/sysbox/issues/570)).
  * Added support for Kubernetes v1.24 to v1.26.
  * Added --disable-inner-image-preload flag to sysbox-mgr (speeds up Sysbox container startup).
  * Added --syscont-mode flag to sysbox-mgr; allows Sysbox to work in system container mode (default) or regular container mode; the latter is meant for running microservices with stronger isolation.
  * Added --disable-shiftfs-on-fuse flag to sysbox-mgr; prevents Sysbox from mounting shiftfs on top of FUSE-backed filesystems (some of which don't work with shiftfs).
  * Added few optimizations to expedite I/O operations in procfs/sysfs emulated resources.
  * Enhanced life-cycle management of Sysbox daemons in Systemd-free scenarios.
  * Prevented concurrent execution of Sysbox daemons (multi-instance problem).
  * Improved the handling of ungraceful shutdown scenarios.
  * Eliminated Sysbox dependencies on configfs kernel module presence.
  * Fixed emulation of /sys/module/nf_conntrack/parameters inside containers.
  * Added emulation of /sys/devices/virtual/dmi branch inside containers (for hosts where this or inner resources is not present).
  * Hide /sys/kernel/security inside containers (issue [#662](https://github.com/nestybox/sysbox/issues/662))
  * Don't assign more capabilities to the container than those given to Sysbox itself.
  * Don't fail in kernel distros without /lib/modules/<kernel-release>.
  * Increased the pods-per-node limit from 16 to 4K (Sysbox-CE now matches Sysbox-EE on this regard).
  * Extended kubelet config-detection process to multiple drop-in files in sysbox-deploy-k8s daemon-set.
  * Incorporated taints during sysbox-deploy-k8s installation process.
  * Fixed issue preventing sysbox-deploy-k8s installation in rke2 environments (issue [#614](https://github.com/nestybox/sysbox/issues/614)).
  * Fixed issue preventing proper sysbox-deploy-k8s installation in Azure (issue [#612](https://github.com/nestybox/sysbox/issues/612)).

## [0.5.2] - 2022-05-18
### Added
  * Fixed issue [#544](https://github.com/nestybox/sysbox/issues/544) preventing containers initialization within sysbox containers when running latest oci-runc releases (1.1.0-rc.1+).

## [0.5.1] - 2022-04-06
### Added
  * Added support to allow CIFS mounts within Sysbox containers (Sysbox-EE only).
  * Fixed issue to allow shiftfs mounts over files that are themselves bind-mounts.

## [0.5.0] - 2022-03-22
### Added
  * Added support for Linux ID-mapped mounts (shiftfs alternative in kernels >= 5.12).
  * Added support for ARM64 hosts.
  * Added support for running buildx/buildkit inside Sysbox containers.
  * Added support for running Rancher RKE2 and Mirantis K0s inside Sysbox containers.
  * Added configs to disable trapping chown and xattr* syscalls (improves performance but may reduce functionality).
  * Added config to strictly honor container capabilities from higher-level container manager.
  * Added support for per-container configs via `SYSBOX_*` env vars.
  * Improved performance of Sysbox's syscall interception code.
  * Improved the way Sysbox releases the seccomp-fd handles for intercept syscalls (kernels >= 5.8).
  * Improved Sysbox's cross-compilation support (artifacts can now be generated from/to either AMD64 or ARM64 hosts).
  * Update to golang 1.16.
  * Replaced the per-distro *.deb installation packages with a single deb bundle package.
  * Allow alternative Docker data-root inside a Sysbox container (if Docker is pre-installed in the Sysbox container image).
  * Fixed segfault when building Docker image inside Sysbox container (issue [#484](https://github.com/nestybox/sysbox/issues/484)).
  * Fixed segfault when running python pip install inside nested sysbox container (issue [#485](https://github.com/nestybox/sysbox/issues/485)).
  * Fixed issue with running KinD inside a Sysbox container (issue [#415](https://github.com/nestybox/sysbox/issues/415)).
  * Fixed problem with shiftfs mounts on Kubernetes persistent volumes (issue [#431](https://github.com/nestybox/sysbox/issues/431)).

### Removed
  * None.

## [0.4.1] - 2021-09-30
### Added
  * Added important optimization to expedite the container creation cycle.
  * Enhanced uid-shifting logic to perform shifting operations of Sysbox's special dirs on a need basis.
  * Added support for Kinvolk's Flatcar Linux distribution (Sysbox-EE only).
  * Added basic building-blocks to allow Sysbox support on ARM platforms.
  * Fixed issue preventing Sysbox folders from being eliminated from HDD when Sysbox is shutdown.
  * Enable sys container processes to set 'trusted.overlay.opaque' xattr on files (issue [#254](https://github.com/nestybox/sysbox/issues/254)).
  * Fixed bug resulting in the failure of "mount" operation within a sys container.
  * Made various enhancements to Sysbox's kubernetes installer to simplify its operation.
  * Extend Sysbox's kubernetes installer to support Rancher's RKE k8s distribution.

## [0.4.0] - 2021-07-13
### Added
  * Added support to create secure Kubernetes PODs with Sysbox (sysbox-pods).
  * Added support for Cgroups-v2 systems.
  * Added support to allow K3s execution within Sysbox containers.
  * Extended Sysbox support to Fedora-33 and Fedora-34 releases.
  * Extended Sysbox support to Flatcar Linux distribution.
  * Modified Sysbox binaries' installation path ("/usr/local/sbin" -> "/usr/bin").
  * Enhanced generation and handling of logging output by relying on systemd (journald) subsystem.
  * Multiple enhancements in /proc & /sys file-system's emulation logic.
  * Extended installer to allow it to deploy Sysbox in non-strictly-supported distros / releases.
  * Improved security of shiftfs mounts.
  * Fixed issue impacting sysbox-fs stability in scaling scenarios (issue [#266](https://github.com/nestybox/sysbox/issues/266)).
  * Fixed issue preventing sys-container initialization due a recent change in oci-runc (issue [#291](https://github.com/nestybox/sysbox/issues/291)).
  * Fixed issue with "--mountpoint" cli knob being ignored (sysbox issue [#310](https://github.com/nestybox/sysbox/issues/310)).
  * Fixed issue causing sysbox-fs handlers to stall upon access to a procfs node (issue [#306](https://github.com/nestybox/sysbox/issues/306)).
  * Fixed issue preventing write access to 'domainname' procfs node (issue [#287](https://github.com/nestybox/sysbox/issues/287)).
  * Fixed issue preventing systemd-based containers from being able to initialize (issue [#273](https://github.com/nestybox/sysbox/issues/273)).
  * Made changes to allow Docker network sharing between containers.
  * Ensure that Sysbox mounts in read-only containers are mounted as read only.
### Removed
  * Deprecated EOL'd Fedora-31 and Fedora-32 releases.

## [0.3.0] - 2021-03-26
### Added
  * Secured system container initial mounts (mount/remount/unmounts on these from within the container are now restricted). See [here](docs/user-guide/security.md#initial-mount-immutability) for details.
  * Improved Sysbox systemd service unit files (dependencies, open-file limits).
  * Improved logging by sysbox-mgr and sysbox-fs (json logging, more succint logs).
  * Added support for systemd-managed cgroups v1 on the host (cgroups v2 still not supported).
  * Added support for read-only Docker containers.
  * Synced-up sysbox-runc to include the latest changes from the OCI runc.
  * Added support for Debian distribution (Buster and Bullseye).
  * Added ground-work to support Sysbox on RedHat, Fedora, and CentOS (next step is creating a package manager for these).
  * Added config option to configure the Sysbox work directory (defaults to /var/lib/sysbox).
  * Added support and required automation for Sysbox-in-Docker deployments.
  * Fixed sporadic session stalling issue during syscall interception handling.
  * Fixed sysbox-mgr file descriptor leak (sysbox issue [#195](https://github.com/nestybox/sysbox/issues/195)).
  * Fixed problem with "docker --restart" on Sysbox containers (sysbox issue [#184](https://github.com/nestybox/sysbox/issues/184)).
  * Fixed race condition in sysbox-fs procfs & sysfs emulation.
  * Fixed problem preventing kernel-headers from being properly imported within sys containers.
  * Fixed inappropriate handling of mount instructions in chroot jail environments.
### Removed
  * None.

## [0.2.1] - 2020-08-25
### Added
  * Created debian packages for first community-edition release.
  * Fixed package installer bug preventing 'shiftfs' feature from being properly utilized.
  * Enhanced package installer to prevent network overlaps between inner and outer containers.
### Removed
  * Deprecated support of Ubuntu's EOL release: Eoan (19.10).

## [0.2.0] - 2020-07-03
### Added
  * Added initial Kubernetes-in-Docker support to enable secure, flexible and portable K8s clusters.
  * Added support for running privileged-containers within secure system containers.
  * Added support for containerd to run within system containers.
  * Made multiple performance improvements to expedite container initialization and i/o operations.
  * Added support for Ubuntu-Eoan (19.10) and Ubuntu-Focal (20.04).
  * Extended support for Ubuntu-Cloud releases (Bionic, Eoan, Focal).
  * Enhanced Sysbox documentation.
### Removed
  * Deprecated support of Ubuntu's EOL releases: Ubuntu-Disco (19.04) and Ubuntu-Cosmic (18.10).

## [0.1.2] - 2019-11-11
### Added
  * Created Sysbox Quick Start Guide document (with several examples on how to use system containers).
  * Added support for running Systemd in a system container.
  * Added support for the Ubuntu shiftfs filesytem (replaces the Nestybox shiftfs).
  * Using `docker build` to create a system container image that includes inner container images.
  * Using `docker commit` to create a system container image that includes inner container images.
  * Added support for mounts over a system container's `/var/lib/docker` (for persistency of inner container images).
  * Made multiple improvements to the Sysbox User's Guide and Design Guide docs.
  * Rebranded 'sysboxd' to 'sysbox'.
### Removed
  * Deprecated Nestybox shiftfs module.

## [0.1.1] - 2019-09-04
### Added
  * Extend installer support to latest Ubuntu kernel (5.0.0-27).

## [0.1.0] - 2019-08-28
### Added
  * Initial public release.
  * Added external documentation: README, user-guide, design-guide, etc.
  * Extend support to Ubuntu-Bionic (+5.x kernel) with userns-remap disabled.
  * Added consistent versioning to all sysboxd components.
  * Increased list of kernels supported by nbox-shiftfs module (refer to nbox-shiftfs module documentation).
  * Add changelog info to the debian package installer.

## [0.0.1] - unreleased
### Added
  * Internal release (non-public).
  * Supports launching system containers with Docker.
  * Supports running Docker inside a system container.
  * Supports exclusive uid(gid) mappings per system container.
  * Supports partially virtualized procfs.
  * Supports docker with or without userns-remap.
  * Supports Ubuntu Disco (with userns-remap disabled).
  * Supports Ubuntu Disco, Cosmic, and Bionic (with userns-remap enabled).
  * Includes the Nestybox shiftfs kernel module for uid(gid) shifting.
