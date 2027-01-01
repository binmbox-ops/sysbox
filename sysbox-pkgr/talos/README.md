# Sysbox — Talos system extension

This directory builds **Sysbox** as a [Talos Linux system
extension](https://docs.siderolabs.com/talos/latest/build-and-extend-talos/custom-images-and-development/system-extensions).
Sysbox runs *system containers* — containers that can run systemd, Docker or
Kubernetes inside, unprivileged — by always placing the container in a user
namespace and partially virtualizing `procfs`/`sysfs`.

The extension ships everything Sysbox needs and wires it into Talos:

| path | what |
| --- | --- |
| `/usr/local/bin/sysbox-runc` | the OCI runtime; invoked on the host by containerd |
| `/usr/local/bin/sysbox-mgr`  | manager daemon; runs as an extension service |
| `/usr/local/bin/sysbox-fs`   | FUSE filesystem daemon; runs as an extension service |
| `/usr/local/bin/recvtty`     | PTY helper used by `sysbox-runc` |
| `/usr/local/bin/rsync`       | statically linked; `sysbox-mgr` syncs data stores with it |
| `/usr/local/bin/fusermount3` | statically linked; `sysbox-fs` mounts FUSE filesystems with it |
| `/etc/cri/conf.d/10-sysbox.part` | registers the `sysbox-runc` containerd CRI runtime handler |
| `/usr/local/etc/containers/sysbox-mgr.yaml` | extension service spec (host runner mode) |
| `/usr/local/etc/containers/sysbox-fs.yaml`  | extension service spec (host runner mode) |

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

## Installing the extension

### Option A — use a prebuilt boot asset

The [`talos-extension.yml`](../../.github/workflows/talos-extension.yml)
workflow builds the extension and uses Talos' `imager` to bake it into
bootable installer assets for the latest Talos and HeimdallOS releases. Run
the workflow (or let it run on a push to `feat/talos-extension` / `release-*`)
and download the `talos-boot-assets` / `heimdall-boot-assets` artifacts.
Install (or upgrade) the node from those installers; the extension is present
from first boot.

### Option B — build it yourself

```bash
# 1. static sysbox binaries (from the repo root)
make sysbox-static-local EDITION="Community Edition (CE)"

# 2. static rsync + fusermount3 (run inside a container with
#    build-essential meson ninja-build pkg-config; see build-helpers.sh)
sysbox-pkgr/talos/build-helpers.sh

# 3. assemble + build the extension OCI image, push it somewhere reachable
sysbox-pkgr/talos/build-extension.sh \
    --bin-dir <dir-with-the-six-binaries> \
    --image ghcr.io/<you>/sysbox-talos-extension:0.8.0 \
    --push

# 4. bake it into a boot asset with imager
docker run --rm -v "$PWD/out:/out" ghcr.io/siderolabs/imager:v1.15.0 \
    --arch amd64 \
    --system-extension-image ghcr.io/<you>/sysbox-talos-extension:0.8.0 \
    --output /out
```

## Machine configuration (user namespaces)

Sysbox needs unprivileged user namespaces, which Talos disables by default. On
the nodes that will run Sysbox containers:

```yaml
machine:
  sysctls:
    user.max_user_namespaces: "11255"
  kubelet:
    extraArgs:
      feature-gates: UserNamespacesSupport=true
cluster:
  apiServer:
    extraArgs:
      feature-gates: UserNamespacesSupport=true
```

The two `feature-gates` entries are only needed on Kubernetes older than
v1.33, where user-namespace support for pods is not enabled by default.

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
with `hostUsers: false`:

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

* **Read-only `/etc`.** Talos' `/etc` is a read-only bind mount, so
  `sysbox-mgr` cannot write `/etc/subuid`/`/etc/subgid`. The `sysbox-mgr`
  service spec passes `--subid-dir=/var/lib/sysbox` to relocate those files to
  the writable `/var`.
* **No `shiftfs`.** Talos has no `shiftfs`; Sysbox falls back to ID-mapped
  mounts, which the Talos kernel supports. Nothing needs to be configured.
* **`fusermount3` and the `fuse3` extension.** Both this extension and the
  upstream `fuse3` extension would provide `/usr/local/bin/fusermount3`. They
  are not required together — Sysbox bundles its own copy — but avoid
  installing both on the same node.
* **Logs.** The daemons log to stderr, captured by the service runner; inspect
  them with `talosctl logs` for the node, or via the Kubernetes node logs.
* **`iptables`.** `sysbox-runc` resolves the iptables tools from
  `/usr/sbin`, `/sbin` and then `$PATH`; Talos ships them in `/usr/bin`, which
  the `$PATH` fallback covers.