#!/usr/bin/env bash
#
# Build the statically linked helper binaries that the sysbox Talos extension
# bundles but that Talos itself does not ship:
#
#   - rsync        (sysbox-mgr syncs container data stores with it, and refuses
#                   to start unless it is present)
#   - fusermount3  (sysbox-fs mounts its per-container FUSE filesystems by
#                   executing it)
#
# Talos is musl-based with no glibc, so both must be static (the dynamically
# linked copies in Debian/Alpine packages will not run there).
#
# Run this inside a build container that provides: gcc, make, meson, ninja,
# pkg-config (e.g. debian:bookworm or ubuntu:24.04 with build-essential
# meson ninja-build pkg-config). The CI workflow (talos-extension.yml) does
# that; see .github/workflows/talos-extension.yml.
#
# Usage:
#   build-helpers.sh [work-dir] [out-dir]
#
#   work-dir  scratch space for sources/builds (default: ./_helpers-build)
#   out-dir   where rsync and fusermount3 are placed  (default: ./_helpers-out)
#
# Versions are pinned for reproducibility and can be overridden:
#   RSYNC_VERSION, FUSE_VERSION

set -euo pipefail

RSYNC_VERSION="${RSYNC_VERSION:-3.5.3}"
FUSE_VERSION="${FUSE_VERSION:-3.17.2}"

RSYNC_URL="https://download.samba.org/pub/rsync/src/rsync-${RSYNC_VERSION}.tar.gz"
FUSE_URL="https://github.com/libfuse/libfuse/releases/download/fuse-${FUSE_VERSION}/fuse-${FUSE_VERSION}.tar.gz"

WORK_DIR="${1:-$(pwd)/_helpers-build}"
OUT_DIR="${2:-$(pwd)/_helpers-out}"

require() {
    for tool in "$@"; do
        command -v "${tool}" >/dev/null 2>&1 || {
            echo "build-helpers: required tool not found: ${tool}" >&2
            exit 1
        }
    done
}

# Assert a binary is statically linked (no PT_INTERP program header).
assert_static() {
    local bin="$1"
    if readelf -l "${bin}" 2>/dev/null | grep -q INTERP; then
        echo "build-helpers: ${bin} is NOT statically linked" >&2
        exit 1
    fi
}

require gcc make tar curl meson ninja pkg-config readelf

rm -rf "${WORK_DIR}" "${OUT_DIR}"
mkdir -p "${WORK_DIR}" "${OUT_DIR}"
cd "${WORK_DIR}"

#
# rsync (static)
#
# sysbox-mgr invokes "rsync -rauqlH --no-devices --delete", i.e. without -A/-X,
# so the ACL/xattr/optional-compression support can be compiled out; that also
# keeps the static link free of libacl/libxattr/libzstd/liblz4 dependencies.
# popt and zlib are taken from rsync's bundled copies.
#
echo "==> building static rsync ${RSYNC_VERSION}"
curl -fsSL "${RSYNC_URL}" -o "rsync.tar.gz"
tar -xzf rsync.tar.gz
pushd "rsync-${RSYNC_VERSION}" >/dev/null
LDFLAGS="-static" ./configure \
    --prefix=/usr/local \
    --disable-md2man \
    --disable-openssl \
    --disable-xxhash \
    --disable-zstd \
    --disable-lz4 \
    --disable-iconv \
    --disable-idn \
    --disable-acl-support \
    --disable-xattr-support \
    --enable-roll-simd=no \
    --enable-roll-asm=no \
    --enable-md5-asm=no \
    --with-included-popt \
    --with-included-zlib
make -j "$(nproc)"
popd >/dev/null

#
# fusermount3 (static, from libfuse)
#
# Only the util/fusermount3 target is built. It is the single binary sysbox-fs
# executes; building it static keeps sysbox-fs free of any host library
# dependency. useroot=false is fine because sysbox-fs runs as root already and
# does not need a setuid helper.
#
echo "==> building static fusermount3 (libfuse ${FUSE_VERSION})"
curl -fsSL "${FUSE_URL}" -o fuse.tar.gz
tar -xzf fuse.tar.gz
pushd "fuse-${FUSE_VERSION}" >/dev/null
meson setup _build \
    -Dc_link_args=-static \
    -Dexamples=false \
    -Dtests=false \
    -Duseroot=false \
    -Dinitscriptdir=''
ninja -C _build util/fusermount3
popd >/dev/null

#
# Collect + verify
#
cp "rsync-${RSYNC_VERSION}/rsync"      "${OUT_DIR}/rsync"
cp "fuse-${FUSE_VERSION}/_build/util/fusermount3" "${OUT_DIR}/fusermount3"

strip "${OUT_DIR}/rsync" "${OUT_DIR}/fusermount3"
chmod 0755 "${OUT_DIR}/rsync" "${OUT_DIR}/fusermount3"

assert_static "${OUT_DIR}/rsync"
assert_static "${OUT_DIR}/fusermount3"

echo "==> helpers built:"
ls -l "${OUT_DIR}/rsync" "${OUT_DIR}/fusermount3"