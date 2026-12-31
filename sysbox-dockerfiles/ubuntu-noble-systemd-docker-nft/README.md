# Ubuntu Noble + Systemd + Docker (dind), iptables-nft backend

Acceptance/test image for Sysbox hosts whose kernel ships **nf_tables only**
and has no legacy `ip_tables` module (e.g., Alpine `linux-virt` kernels such as
7.3.x). It is `ubuntu-noble-systemd-docker` with `iptables`/`ip6tables`
switched to the `iptables-nft` backend via `update-alternatives`, so the inner
dockerd can program rules with nftables where legacy iptables images fail with
«iptables: No chain/target/match by that name» or «modprobe ip_tables» errors.

## Why

Sysbox system containers run their own dockerd, which needs an iptables
backend. On kernels without legacy `ip_tables.ko` the legacy backend cannot
work; `iptables-nft` (shipped by default in Ubuntu images) talks to the
kernel's nf_tables API instead and works fine.

## Build

```
docker build -t sysbox-acc-noble .
```

## Run (as a Sysbox system container)

```
docker run --runtime=sysbox-runc -it --rm -P --name=syscont sysbox-acc-noble
```

Default user/password: `admin`/`admin`. SSH is also exposed:

```
ssh admin@<host-ip> -p <host-port>
```

## Verify inside the container

```
iptables -V          # should show: nf_tables backend (iptables v1.8+)
iptables -L -n       # should list chains without errors
docker run --rm hello-world
```