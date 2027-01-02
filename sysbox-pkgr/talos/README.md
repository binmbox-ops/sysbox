# Sysbox — Talos system extension

This directory builds **Sysbox** as a [Talos Linux system
extension](https://docs.siderolabs.com/talos/latest/build-and-extend-talos/custom-images-and-development/system-extensions)
with [bldr](https://github.com/siderolabs/bldr) (`Pkgfile` + `pkg.yaml`).
Sysbox runs *system containers* — containers that can run systemd, Docker or
Kubernetes inside, unprivileged — by always placing the container in a user
namespace and partially virtualizing `procfs`/`sysfs`.

The bldr package builds everything from pinned sources inside the build
container: `sysbox-runc`, `sysbox-mgr` and `sysbox-fs` from the binmbox-ops
sysbox tree (a single tarball pinned by commit and checksum), plus the
static helpers Talos does not ship (`rsync`, `fusermount3`). No prebuilt
binaries and no external container build scripts are involved; the build
output is the extension OCI image itself.

The extension ships everything Sysbox needs and wires it into Talos:

| path | what |
| --- | --- |
| `/usr/local/bin/sysbox-runc` | the OCI runtime; invoked on the host by containerd |
| `/usr/local/bin/sysbox-mgr`  | manager daemon; runs as an extension service |
| `/usr/local/bin/sysbox-fs`   | FUSE filesystem daemon; runs as an extension service |
| `/usr/local/bin/rsync`       | statically linked; `sysbox-mgr` syncs data stores with it |
| `/usr/local/bin/fusermount3` | statically linked; `sysbox-fs` mounts FUSE filesystems with it |
| `/etc/cri/conf.d/10-sysbox.part` | registers the `sysbox-runc` containerd CRI runtime handler |
| `/usr/local/etc/containers/sysbox-mgr.yaml` | extension service spec (host runner mode) |
| `/usr/local/etc/containers/sysbox-fs.yaml`  | extension service spec (host runner mode) |
| `/usr/local/share/spdx/sysbox.spdx.json` | SPDX SBOM of the package |

`rsync` and `fusermount3` are bundled because Talos does not ship them; both
are built statically (Talos is musl-based and has no glibc). `modprobe` and
`iptables` are already part of Talos, so they are not bundled.

## Why the daemons run in *host* runner mode

`sysbox-mgr` and `sysbox-fs` act on the PIDs of the containers that
`sysbox-runc` creates **on the host**: seccomp notifications and
`pidfd_open(2)` only resolve those PIDs in the host PID namespace, and a
process can only `setns(2)` into a *descendant* PID namespace, never an
ancestor. The default extension-service runner mode gives each service a
private PID namespace, which would break that.

`runnerMode: host` (added in Talos **v1.14.0**) runs the entrypoint directly
as a host process, so the daemons keep the host PID namespace and work. This
is why the extension requires Talos >= v1.14.0 (HeimdallOS v1.15.0 is based on
Talos v1.15.0 and supports it).

## Requirements

* Talos **>= v1.14.0**, or HeimdallOS **>= v1.15.0**.
* Unprivileged user namespaces enabled on the node (Talos disables them by
  default). See the machine configuration below.
* Kubernetes **v1.30+** with containerd **v2.0.5+** for running system
  container pods: sysbox-runc pods require `hostUsers: false` (see
  [Running a Sysbox container](#running-a-sysbox-container)). The CRI
  configuration is not modified beyond registering the runtime handler in
  `/etc/cri/conf.d/10-sysbox.part`.

## Installing the extension

### Option A — use a prebuilt boot asset

The [`talos-extension.yml`](../../.github/workflows/talos-extension.yml)
workflow builds the extension with bldr and uses Talos' `imager` to bake it
into bootable assets for the pinned Talos and HeimdallOS releases (the
versions are pinned in the workflow's `env:` block: `TALOS_VERSION`,
`HEIMDALL_VERSION`, `QEMU_GUEST_AGENT_EXTENSION`; the extension version comes
from `Pkgfile`). Run the workflow (or let it run on a push to
`feat/talos-extension` / `release-*`) and download the artifacts:

* `talos-nocloud-qcow2` — a ready Talos v1.15.0 **nocloud qcow2** with the
  extension baked in, for the talos-dev test cluster; see
  [Custom installer qcow2](#custom-installer-qcow2-talos-dev-test-cluster).
* `talos-boot-assets` / `heimdall-boot-assets` — the usual imager boot
  assets (ISO/WIC/PXE/installer image). Install (or upgrade) the node from
  those installers; the extension is present from first boot.

### Option B — build it yourself

The build is a single bldr (buildkit) run; the context is this directory
(`sysbox-pkgr/talos`). A custom buildkit frontend (`# syntax =`) needs the
`docker-container` buildx driver:

```bash
cd sysbox-pkgr/talos

docker buildx create --name bldr --driver docker-container --use

# Build the extension image, reproducible timestamp from git, and push it.
docker buildx build \
    --target sysbox \
    --file Pkgfile \
    --provenance=false --sbom=false \
    --build-arg=SOURCE_DATE_EPOCH="$(git log -1 --format=%ct)" \
    --tag ghcr.io/<you>/sysbox-talos-extension:0.8.0 \
    --push .

# Bake it into a boot asset with imager
docker run --rm --network host -v "$PWD/out:/out" ghcr.io/siderolabs/imager:v1.15.0 \
    iso --arch amd64 \
    --system-extension-image ghcr.io/<you>/sysbox-talos-extension:0.8.0 \
    --output /out
```

Version and source pins live in `Pkgfile` (`vars:`): `SYSBOX_VERSION`,
`SYSBOX_COMMIT` and the sha256/sha512 of every downloaded tarball. The
patches in `patches/` are applied to the sysbox tree during the build;
`protobuf/` carries the generated gRPC/protobuf files that sysbox's upstream
`.gitignore` excludes from its tree.

To validate the package without building the image:

```bash
docker run --rm --security-opt label=disable -v "$PWD:/src" \
    ghcr.io/siderolabs/bldr:v0.6.6 --root=/src validate --checksums
```

## Custom installer qcow2 (talos-dev test cluster)

The workflow's `installer-qcow2` job produces `talos-nocloud-qcow2`:
`talos-nocloud-amd64-v1.15.0-sysbox.qcow2` — a Talos **v1.15.0** nocloud disk
image (the format the talos-dev Proxmox cluster boots from) with two system
extensions baked into the initramfs:

* `sysbox` (this extension), and
* `siderolabs/qemu-guest-agent` — the stock Image Factory image the cluster
  uses ships it and the Proxmox provider waits for the guest agent, so the
  custom image has to carry it too.

It is built with `imager` using a copy of the built-in
`nocloud-amd64-1.15.0` profile with `diskFormat: qcow2`
(`diskFormatOptions: cluster_size=8k`), the same way the Image Factory does
it. Note that in stdin (`-` profile) mode `imager` ignores the
`--system-extension-image` flags — the extensions must be listed under
`input.systemExtensions` in the profile itself (see the workflow).

To test on the talos-dev cluster, download the artifact and point the
cluster's terraform at it in local-file mode (see the talos-dev README):

```bash
export TF_VAR_talos_image_local_path=/path/to/talos-nocloud-amd64-v1.15.0-sysbox.qcow2
export TF_VAR_talos_image_file_name=talos-nocloud-amd64-v1.15.0-sysbox.qcow2
export TF_VAR_talos_image_sha256=$(sha256sum "$TF_VAR_talos_image_local_path" | cut -d' ' -f1)
```

The extension services and the CRI runtime handler come from the extension
rootfs, so after the cluster is recreated the nodes pick them up on first
boot — no extra machine configuration is needed to start them (see below).

## Extension services and machine configuration

Talos' machined scans `/usr/local/etc/containers/*.yaml` at boot and
**automatically starts** every extension service it finds (they are
registered as `ext-<name>`; here `ext-sysbox-mgr` and `ext-sysbox-fs`).
**No machine configuration is required to start them** — the service specs
(`entrypoint`, `depends`, `restart: always`) ship inside the extension
rootfs.

The `ExtensionServiceConfig` machine configuration object (v1alpha1) exists
only to *feed* configuration to extension services — environment variables
and config files (e.g. the `multipathd` extension requires one to supply
`/etc/multipath.conf`). **Sysbox needs none**: its command line and ordering
are baked into the service specs in the extension rootfs. Note that
`configFiles:` is rejected by Talos in host runner mode
(`extension service config files are not supported in host runner mode`), so
never add config files for these two services; only an `environment`-only
document would be accepted, and the sysbox daemons read no environment
settings.

What the machine configuration *is* needed for is the kernel parameters
below, plus the (recommended) subuid/subgid files.

## Machine configuration

Two machine config document kinds are needed on every node that will run
Sysbox containers (apply them to masters and workers alike — the extension
and its services start on all nodes):

### SysctlConfig — user namespaces and Sysbox limits

Sysbox always places containers in a user namespace. Talos v1.15.0's KSPP
defaults set `user.max_user_namespaces=0`
(`pkg/kernel/kspp/kspp.go`), which makes `sysbox-runc` fail to create the
user namespace (`EPERM`). Override it — and set the rest of Sysbox's
recommended limits — with a `SysctlConfig` document (the replacement for the
old `machine.sysctls` form; `/etc/sysctl.d` does not work on Talos, there is
no systemd-sysctl):

```yaml
apiVersion: v1alpha1
kind: SysctlConfig
params:
  user.max_user_namespaces: "11255"
  fs.inotify.max_queued_events: "1048576"
  fs.inotify.max_user_watches: "1048576"
  fs.inotify.max_user_instances: "1048576"
  kernel.keys.maxkeys: "20000"
  kernel.keys.maxbytes: "1400000"
  kernel.pid_max: "4194304"
```

`user.max_user_namespaces` is the mandatory one (any sane value > 0; the
default KSPP value is 0). Overriding a KSPP-enforced parameter makes machined
log `overriding KSPP enforced parameter, this is not recommended` — for this
parameter that warning is expected and required. Do **not** set
`kernel.unprivileged_userns_clone` — that is a Debian/Ubuntu kernel patch,
the sysctl does not exist in Talos' mainline kernel.

### EtcFileConfig — subuid/subgid allocation files (recommended)

The Talos spec of `sysbox-mgr` reads the subuid/subgid allocation files from
`/etc` first. Talos manages `/etc`, so the recommended setup provides the
files with `EtcFileConfig` documents (one `sysbox` entry of 65536 IDs; the
start 100000 matches the daemon default because Talos has no
`/etc/login.defs`):

```yaml
apiVersion: v1alpha1
kind: EtcFileConfig
name: subuid
mode: 0o644
contents: |
  sysbox:100000:65536
---
apiVersion: v1alpha1
kind: EtcFileConfig
name: subgid
mode: 0o644
contents: |
  sysbox:100000:65536
```

`sysbox-mgr` only reads these files; if the content does not match what it
expects (several `sysbox` entries, wrong size) it tries to rewrite
`/etc/subuid` and crash-loops — that is the first sign of a wrong machine
config.

The `EtcFileConfig` documents are optional, though: the service spec passes
`--subid-dir /var/lib/sysbox-subid`, and the daemon falls back to that
location **per file** whenever the `/etc` file is missing (e.g., a cluster
deployed without the `EtcFileConfig` documents above). On first run the
daemon then creates `/var/lib/sysbox-subid/subuid` and `subgid` with the
`sysbox:100000:65536` allocation; `/var` survives reboots (the allocation is
gone only on a reinstall, and is then re-created deterministically). When
both setups are present, `/etc` always wins. The fallback location is
deliberately not `/var/lib/sysbox`: that directory is sysbox-mgr's lib dir
and is wiped on every mgr start.

### Kubernetes feature gates (older clusters only)

The two `feature-gates` entries are only needed on Kubernetes older than
v1.33, where user-namespace support for pods is not enabled by default:

```yaml
machine:
  kubelet:
    extraArgs:
      feature-gates: UserNamespacesSupport=true
cluster:
  apiServer:
    extraArgs:
      feature-gates: UserNamespacesSupport=true
```

## Running a Sysbox container

The extension registers a containerd runtime handler named `sysbox-runc`.
Expose it to Kubernetes with a `RuntimeClass`:

```yaml
apiVersion: node.k8s.io/v1
kind: RuntimeClass
metadata:
  name: sysbox-runc
handler: sysbox-runc
```

Then select it from a pod. System containers must opt into a user namespace
with `hostUsers: false` — this is the documented and only supported mode for
sysbox-runc pods on Kubernetes (K8s **v1.30+** with containerd **v2.0.5+**;
see `docs/user-guide/deploy.md`, `docs/user-guide/install-k8s.md` and
`docs/user-guide/storage.md`):

```yaml
apiVersion: v1
kind: Pod
metadata:
  name: syscont
spec:
  runtimeClassName: sysbox-runc
  hostUsers: false
  containers:
    - name: syscont
      image: nestybox/ubuntu-noble-systemd-docker
```

The extension does not patch the CRI configuration for pods that omit
`hostUsers: false`; the only CRI change is the runtime handler registration
in `/etc/cri/conf.d/10-sysbox.part`.

## Verifying

* The extension shows up on the node as the annotation/label
  `extensions.talos.dev/sysbox` (visible via `kubectl get node <n> -o yaml`).
* `sysbox-mgr` and `sysbox-fs` run as host processes managed by machined
  (service IDs `ext-sysbox-mgr` and `ext-sysbox-fs`, `restart: always`).
* The real test is a system container coming up:

  ```bash
  $ kubectl get pods
  NAME      READY   STATUS    RESTARTS   AGE
  syscont   1/1     Running   0          40s

  $ kubectl exec syscont -- cat /proc/self/uid_map
           0     165536      65536
  $ kubectl exec syscont -- docker run --rm hello-world
  ```

## Notes and troubleshooting

* **subuid/subgid on Talos-managed `/etc`.** Talos manages `/etc` (the daemon
  cannot write there), so the recommended setup provides the allocation files
  via `EtcFileConfig` machine config documents — see
  [EtcFileConfig](#etcfileconfig--subuidsubgid-allocation-files). When those
  documents are absent, `sysbox-mgr` falls back to the `--subid-dir` location
  (`/var/lib/sysbox-subid` in the Talos service spec), creating the files on
  first run; `/etc` always takes precedence when both are present. Note the
  fallback is per file: a file present in `/etc` is used even if the other one
  falls back.
* **No `shiftfs`.** Talos has no `shiftfs`; Sysbox falls back to ID-mapped
  mounts, which the Talos kernel supports. Nothing needs to be configured.
* **`fusermount3` and the `fuse3` extension.** Both this extension and the
  upstream `fuse3` extension would provide `/usr/local/bin/fusermount3`. They
  are not required together — Sysbox bundles its own copy — but avoid
  installing both on the same node.
* **Logs.** The daemons log to stderr, captured by the service runner; inspect
  them with `talosctl logs` for the node, or via the Kubernetes node logs.
* **Boot-time crash-loop until `/var` is writable.** The daemons keep their
  data under `/var` (`/var/lib/sysbox`, `/var/lib/sysboxfs`,
  `/var/lib/sysbox-subid`), but the extension
  services can start before the EPHEMERAL `/var` partition is mounted
  read-write; the first attempts then fail with
  `mkdir /var/lib: read-only file system`. `restart: always` in the service
  specs recovers them within seconds (observed on talos-dev: ~6 attempts, both
  daemons `Ready` shortly after boot) — nothing to do, but don't mistake the
  early `level=fatal` lines in `talosctl logs` for a broken deployment.
* **Sysbox containers cannot share the host `network`/`uts` namespaces** —
  `sysbox-runc` rejects such specs (`sysbox containers can't share namespaces
  [uts network] with the host`), which is also why Kubernetes forbids
  `hostNetwork` together with `hostUsers: false`. System container pods always
  get their own network namespace, so a CNI is required for them to become
  Ready.
* **`iptables`.** `sysbox-runc` resolves the iptables tools from
  `/usr/sbin`, `/sbin` and then `$PATH`; Talos ships them in `/usr/bin`, which
  the `$PATH` fallback covers.
