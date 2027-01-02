# Sysbox User Guide: Supported Kubernetes Installations

This document lists the Kubernetes installations that Sysbox supports, the
minimum versions of each installation, and the installation-specific notes for
kubeadm/generic clusters, Flatcar, Alpine Linux, and the managed cloud
offerings (EKS, GKE, AKS).

It applies to the supported "clean" deployment mode of Sysbox on Kubernetes:
an unpatched containerd (v2.0.5 or later) with pod-level user namespaces
enabled via the `hostUsers: false` pod directive. See the
[Kubernetes installation guide](install-k8s.md) for the general installation
instructions.

## Contents

-   [Supported Installations Matrix](#supported-installations-matrix)
-   [No Support for Patched Runtimes](#no-support-for-patched-runtimes)
-   [Clean Mode Requirements](#clean-mode-requirements)
-   [Kubernetes (kubeadm / Generic) Clusters](#kubernetes-kubeadm--generic-clusters)
-   [k3s](#k3s)
-   [Rancher RKE2](#rancher-rke2)
-   [Flatcar (k3s + System Extension)](#flatcar-k3s--system-extension)
-   [Alpine Linux (k3s + OpenRC)](#alpine-linux-k3s--openrc)
-   [Managed Kubernetes Clusters (EKS, GKE, AKS)](#managed-kubernetes-clusters-eks-gke-aks)

## Supported Installations Matrix

The following table lists the Kubernetes installations supported by Sysbox in
the clean mode (unpatched containerd >= v2.0.5 with `hostUsers: false`).

| Installation | Minimum supported version | containerd version | Clean mode | Verification |
| ------------ | ------------------------- | ------------------ | ---------- | ------------ |
| Kubernetes (kubeadm / generic) | K8s v1.32.\*–v1.37.\* | Any containerd >= v2.0.5 (installed by the operator) | Supported (config v4 is registered automatically since v0.7.7; see the [v0.7.6 known issue](#known-issue-installer-support-for-containerd-config-v4)) | Verified: kubeadm v1.37.4 with containerd 2.3.8 and 2.4.3 (manual v4 registration) |
| k3s | v1.33.1+k3s1 | Bundled: 2.0.5-k3s1 (first clean release); later releases carry 2.1.x–2.3.x | Supported | Verified: v1.37.4+k3s1 (containerd 2.3.8-k3s1) on Ubuntu 22.04 |
| Flatcar + k3s | k3s v1.33.1+k3s1 or later | Bundled with k3s: >= 2.0.5 | Supported (see [Flatcar notes](#flatcar-k3s--system-extension)) | Verified: Flatcar 4757.2.6, k3s v1.37.4+k3s1, sysbox sysext 0.7.6 |
| Alpine Linux + k3s | k3s v1.33.1+k3s1 or later | Bundled with k3s: >= 2.0.5 | Supported (see [Alpine notes](#alpine-linux-k3s--openrc)) | Verified: Alpine 3.25.1, k3s v1.37.4+k3s1, sysbox apk 0.7.6 |
| Rancher RKE2 | v1.33.1+rke2r1 | Bundled: 2.0.5-k3s1 (first clean release); later releases carry 2.2.x–2.3.x | Supported | Verified: v1.37.4+rke2r1 (containerd 2.3.8-k3s1) on Ubuntu 22.04 |
| Amazon EKS | Node group on EKS-optimized AMI v20250915 (2025-09-15) or later | AMI-dependent: 2.1.4 (first 2.x in EKS AMIs); newer AMIs carry 2.2.x/2.3.x | Supported | Not verified locally; check empirically (see [managed clusters](#managed-kubernetes-clusters-eks-gke-aks)) |
| Google GKE | v1.34+ | 2.1 (GKE 1.34+) | Supported on 1.34+. GKE 1.33 carries containerd 2.0 with an undocumented patch level: verify empirically. GKE <= 1.32 (containerd 1.7): not supported | Not verified locally; check empirically |
| Azure AKS | v1.32+ on the AzureLinux 3.0 or Ubuntu 24.04 (osSKU `Ubuntu2404`) node images | 2.0 with an undocumented patch level: verify empirically | Supported if the node's containerd is >= 2.0.5; otherwise not supported | Not verified locally; check empirically |
| Rancher RKE (RKE1), Kinvolk Lokomotive | — | — | Not supported: RKE1 — EOL (v1.8 is the final release), Docker-based runtime, so the clean-mode requirement (unpatched containerd >= 2.0.5) is not met; Lokomotive — EOL since 2021 | — |

Notes:

-   k3s/RKE2 v1.33.0 is **not** supported: it carries containerd 2.0.4, which
    is in the buggy range described below. The first supported k3s/RKE2
    releases are v1.33.1 (containerd 2.0.5).

-   On the EKS, GKE, and AKS rows, the containerd version is carried by the
    node image/SKU rather than by the control-plane version. On EKS, old
    node-groups in a new cluster may still run containerd 1.7: check the actual
    node version, not just the cluster version.

## No Support for Patched Runtimes

**Sysbox does NOT support runtimes or configurations that require patching.**
The supported deployment mode on Kubernetes is the "clean" mode: an unpatched,
official containerd (v2.0.5 or later) combined with pod-level user namespaces
via the `hostUsers: false` pod directive.

The older installation path, in which the sysbox-deploy-k8s installer replaces
containerd with a customized (patched) CRI-O runtime on clusters that lack
user-namespace support, is legacy. Patched runtimes and patched CRI-O
configurations are not supported, verified or troubleshot. Please move such
clusters to the clean mode.

The fallback was **removed in Sysbox v0.7.7**: the sysbox-deploy-k8s installer
now requires containerd v2.0.5+ with user-namespace support and exits with an
error on nodes that don't meet the requirement, instead of installing the
patched CRI-O runtime. This is a breaking change for clusters running
containerd older than v2.0.5.

## Clean Mode Requirements

To run Sysbox pods in the clean mode, each node must meet these requirements:

-   **containerd v2.0.5 or later.** containerd v2.0.1 to v2.0.4 have a bug
    that prevents Kubernetes from launching user-namespace pods with
    alternative runtimes such as Sysbox (the sandbox gets `sysbox-runc` but
    the containers get the default `runc`). containerd v2.0.5 and above do not
    have this problem.

-   **`hostUsers: false` in the pod spec.** This is required for user-namespace
    isolation and to avoid the `EPERM` sysctl-injection failures on containerd
    2.x. See [launching pods](install-k8s.md#launching-pods-on-sysbox) and the
    [troubleshooting doc](troubleshoot-k8s.md#pod-fails-with-eperm-writing-sysctls-unprivileged-ports--icmp).

-   **`slow_chown = true` for the overlayfs snapshotter.** On hosts where the
    containerd overlayfs snapshotter cannot do idmapped mounts, pods with
    `hostUsers: false` fail with `snapshotter "overlayfs" doesn't support idmap
    mounts on this host`. Add the following to the containerd config (and to
    the `config-v3.toml.tmpl` template on k3s/RKE2 nodes) and restart the
    container runtime:

    ```toml
    [plugins."io.containerd.snapshotter.v1.overlayfs"]
      slow_chown = true
    ```

-   **fuse3.** `sysbox-fs` requires the `fusermount3` binary (fuse3 package,
    not the fuse v2 `fusermount`). The Kubernetes installer takes care of this
    on the supported distros, but if you install the Sysbox package manually on
    a host, make sure fuse3 is installed; otherwise Sysbox pods stay in
    `ContainerCreating` with a `fusermount3: executable file not found` error
    in the sysbox-fs logs.

-   **Persistent runtime registration on k3s/RKE2 nodes.** On k3s and RKE2
    nodes the containerd config is regenerated from a template on every
    service start, so the `sysbox-runc` registration must live in the
    `config-v3.toml.tmpl` template (or `config.toml.tmpl` for version 2
    configs). See the [containerd requirement notes](install-k8s.md#containerd-requirement)
    for details; without the template the registration is ephemeral and is
    lost when the service restarts.

## Kubernetes (kubeadm / Generic) Clusters

Sysbox works on kubeadm and other generic Kubernetes clusters that run a
standalone containerd v2.0.5 or later within the supported Kubernetes version
range (v1.32.\*–v1.37.\*). Install Sysbox with the sysbox-deploy-k8s
daemonset as described in the [Kubernetes installation guide](install-k8s.md),
then deploy pods with `runtimeClassName: sysbox-runc` and `hostUsers: false`.

This configuration was verified with kubeadm v1.37.4 on Ubuntu 22.04 against
two containerd builds: containerd v2.3.8 (GitHub release tarball) and
containerd v2.4.3 (the `containerd.io` package).

### Known issue: installer support for containerd config v4

**FIXED in Sysbox v0.7.7.** `containerd config default` on containerd 2.3.8
and 2.4.3 produces a **config version 4** file. The 0.7.6 sysbox-deploy-k8s
installer only handles config version 3: on a version 4 config it writes the
`sysbox-runc` runtime into the legacy `plugins."io.containerd.grpc.v1.cri"`
section, which containerd ignores. The installer still exits successfully, but
the runtime never shows up in CRI (`crictl info` lists only `runc`), and pods
with `runtimeClassName: sysbox-runc` cannot start. The installer also misreads
`SystemdCgroup` from the wrong section and may write `SystemdCgroup = false`
on systemd hosts. The 0.7.7 installer registers the runtime in the
`plugins."io.containerd.cri.v1.runtime"` section for every config version 3
and above, so no manual step is needed.

If you are still on the 0.7.6 installer, register the runtime manually in the
section that config v4 actually reads. Add the following to
`/etc/containerd/config.toml` (next to the `runc` runtime definition), set
`SystemdCgroup = true` for both the `runc` and `sysbox-runc` runtimes on
systemd hosts, ensure `slow_chown = true` is set for the overlayfs snapshotter
(see [clean mode requirements](#clean-mode-requirements)), and restart
containerd:

```toml
[plugins."io.containerd.cri.v1.runtime".containerd.runtimes.sysbox-runc]
  runtime_type = "io.containerd.runc.v2"
  [plugins."io.containerd.cri.v1.runtime".containerd.runtimes.sysbox-runc.options]
    BinaryName = "/usr/bin/sysbox-runc"
    SystemdCgroup = true
```

After restarting containerd, `crictl info` should list both `runc` and
`sysbox-runc`. On nodes where the kubelet does not pick up the new runtime
handlers automatically, restart the kubelet (`systemctl restart kubelet`) once
to refresh the node's `runtimeHandlers` status.

NOTE: this section describes the behavior of the v0.7.6 installer; the manual
step is not needed with the v0.7.7 installer, which supports containerd
config v4 out of the box.

## k3s

k3s is supported from **v1.33.1+k3s1** onwards (the first k3s release with
containerd >= 2.0.5; v1.33.0 carries the buggy containerd 2.0.4).

Install Sysbox with the sysbox-deploy-k8s daemonset as described in the
[Kubernetes installation guide](install-k8s.md), making sure the
`config-v3.toml.tmpl` template exists so the runtime registration survives
restarts (see the [containerd requirement notes](install-k8s.md#containerd-requirement)).
Then restart the `k3s` service (not `containerd`) so the node picks up the
registered runtime:

```console
systemctl restart k3s
```

Add `slow_chown = true` for the overlayfs snapshotter if the node's snapshotter
cannot do idmapped mounts (see [clean mode requirements](#clean-mode-requirements)).

## Rancher RKE2

RKE2 is supported from **v1.33.1+rke2r1** onwards (the first RKE2 release with
containerd >= 2.0.5; v1.33.0 carries the buggy containerd 2.0.4).

The flow is the same as for [k3s](#k3s): use the sysbox-deploy-k8s daemonset,
keep the registration in `config-v3.toml.tmpl` under
`/var/lib/rancher/rke2/agent/etc/containerd/`, and restart the `rke2` service
after the installation to register the runtime:

```console
systemctl restart rke2-server   # on server nodes
systemctl restart rke2-agent    # on agent nodes
```

This configuration was verified with RKE2 v1.37.4+rke2r1 (containerd
2.3.8-k3s1) on Ubuntu 22.04.

## Flatcar (k3s + System Extension)

Flatcar Container Linux worker nodes are supported running k3s (v1.33.1+k3s1
or later) with Sysbox delivered as a systemd system extension image (sysext,
shipped in the [Sysbox releases](https://github.com/binmbox-ops/sysbox/releases)).
This configuration was verified with Flatcar 4757.2.6, k3s v1.37.4+k3s1
(bundled containerd 2.3.8-k3s1), and the Sysbox 0.7.6 sysext.

Flatcar has three specifics that differ from the generic flow:

1.  **Binary location.** The Sysbox sysext places the binaries in
    `/usr/bin/` (`/usr/bin/sysbox-runc`, `/usr/bin/sysbox-fs`,
    `/usr/bin/sysbox-mgr`), while `/usr` is a read-only overlay. The
    sysbox-deploy-k8s installer expects Sysbox at `/opt/bin/sysbox-runc` on
    Flatcar. Create a symlink so both paths resolve:

    ```console
    sudo ln -sf /usr/bin/sysbox-runc /opt/bin/sysbox-runc
    ```

2.  **Template and config.** Before running the installer, create the
    `config-v3.toml.tmpl` template (e.g., containing `{{ template "base" . }}`)
    in `/var/lib/rancher/k3s/agent/etc/containerd/` so the `sysbox-runc`
    registration is persistent, and add `slow_chown = true` for the overlayfs
    snapshotter (see [clean mode requirements](#clean-mode-requirements)).

3.  **Which service to restart.** Flatcar runs its own host-level
    `containerd.service` (used by Docker) that is independent of the containerd
    bundled inside k3s. The installer restarts the host `containerd.service`,
    which does **not** apply the k3s containerd config. The installer exits 0
    as if the config were applied, so don't rely on its restart; check the
    runtimeHandlers after restarting k3s. To apply the runtime registration,
    restart the **k3s** service:

    ```console
    systemctl restart k3s
    ```

    Do not restart the host `containerd.service` for this purpose; it only
    restarts Flatcar's Docker runtime.

After the restart, verify that the node reports `sysbox-runc` among its runtime
handlers, then deploy pods with `runtimeClassName: sysbox-runc` and
`hostUsers: false` as described in the [installation guide](install-k8s.md#launching-pods-on-sysbox).

## Alpine Linux (k3s + OpenRC)

Alpine Linux worker nodes are supported running k3s (v1.33.1+k3s1 or later)
with the Sysbox apk package. This configuration was verified with Alpine
3.25.1, k3s v1.37.4+k3s1 (bundled containerd 2.3.8-k3s1), and the Sysbox
0.7.6 apk package.

**NOTE:** the sysbox-deploy-k8s installer depends on bash and systemd
(`systemctl`), which are not present on a base Alpine installation, so the
daemonset flow does not complete there (the config step exits with rc=4 and
does not restart k3s). On Alpine, perform the runtime registration manually as
follows:

1.  Install Sysbox with the apk package:

    ```console
    apk add --allow-untrusted sysbox-0.7.6-r0.apk
    rc-service sysbox start
    ```

2.  Create the `config-v3.toml.tmpl` template (e.g., containing
    `{{ template "base" . }}`) in
    `/var/lib/rancher/k3s/agent/etc/containerd/`, and append the `sysbox-runc`
    runtime section to it (version 3 config), using `SystemdCgroup = false`
    (Alpine has no systemd) and the apk binary location:

    ```toml
    [plugins."io.containerd.cri.v1.runtime".containerd.runtimes.sysbox-runc]
      runtime_type = "io.containerd.runc.v2"
      [plugins."io.containerd.cri.v1.runtime".containerd.runtimes.sysbox-runc.options]
        BinaryName = "/usr/bin/sysbox-runc"
        SystemdCgroup = false
    ```

    Also add `slow_chown = true` for the overlayfs snapshotter (see
    [clean mode requirements](#clean-mode-requirements)).

3.  Restart k3s via OpenRC to apply the config:

    ```console
    rc-service k3s restart
    ```

The registration then survives k3s restarts. Deploy pods with
`runtimeClassName: sysbox-runc` and `hostUsers: false` as described in the
[installation guide](install-k8s.md#launching-pods-on-sysbox).

## Managed Kubernetes Clusters (EKS, GKE, AKS)

Sysbox can run on EKS, GKE, and AKS nodes whose containerd meets the clean
mode requirements (>= v2.0.5, outside the buggy 2.0.1–2.0.4 range). The
containerd version is carried by the node image/SKU, not by the control-plane
version, so always check the actual node version before relying on the clean
mode:

```console
kubectl get nodes -o custom-columns=NAME:.metadata.name,CONTAINERD:.status.nodeInfo.containerRuntimeVersion
```

Installation-specific notes:

-   **EKS:** the first EKS-optimized AMIs with containerd 2.x are v20250915
    (containerd 2.1.4); newer AMIs carry 2.2.x/2.3.x. Node groups left on
    older AMIs run containerd 1.7 and are not supported. Refresh the node
    group's AMI, then verify with the command above.

-   **GKE:** GKE 1.34+ nodes run containerd 2.1 (supported). GKE 1.33 nodes
    run containerd 2.0 with an undocumented patch level: verify with the
    command above (2.0.1–2.0.4 are not supported). GKE <= 1.32 nodes run
    containerd 1.7 and are not supported.

-   **AKS:** containerd 2.0 is available on the AzureLinux 3.0 node image
    (default from Kubernetes 1.32) and on the Ubuntu 24.04 image (osSKU
    `Ubuntu2404`, Kubernetes 1.32+). The exact 2.0.x patch level is not
    documented: verify with the command above. Node images based on Ubuntu
    22.04/20.04 or AzureLinux 2 run containerd 1.7 and are not supported.

On supported managed clusters, install Sysbox with the sysbox-deploy-k8s
daemonset as described in the [Kubernetes installation guide](install-k8s.md)
(see also the [distro-specific instructions](install-k8s-distros.md)).
