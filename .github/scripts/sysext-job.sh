#!/bin/bash
#
# Runner-side script for the Flatcar sysext job in release.yml.
#
# Assembles sysbox-<version>-sysext.raw -- a Flatcar systemd system extension
# image -- from the release binaries already built by the binaries job, the
# static helper binaries Flatcar does not ship (rsync, fusermount3) and the
# systemd units from sysbox-pkgr/systemd. The raw image is attached to the
# same GitHub Release as the binaries, the deb and the apk.
#
# Usage: sysext-job.sh <binaries-dir> <out-dir>
#
# <binaries-dir> holds the flat set of release binaries: sysbox-runc,
# sysbox-fs, sysbox-mgr, recvtty.
#
# Requires (installed by the workflow): build-essential meson ninja-build
# pkg-config binutils curl squashfs-tools.

set -euo pipefail

BIN_DIR="${1:?binaries dir}"
OUT_DIR="${2:?output dir}"
VERSION="$(tr -d '[:space:]' < VERSION)"
UNITS_DIR="sysbox-pkgr/systemd"
WORK_DIR="${PWD}/_sysext-build"
HELPERS_DIR="${PWD}/_sysext-helpers"

RSYNC_VERSION="${RSYNC_VERSION:-3.5.3}"
FUSE_VERSION="${FUSE_VERSION:-3.17.2}"
RSYNC_URL="https://download.samba.org/pub/rsync/src/rsync-${RSYNC_VERSION}.tar.gz"
FUSE_URL="https://github.com/libfuse/libfuse/releases/download/fuse-${FUSE_VERSION}/fuse-${FUSE_VERSION}.tar.gz"

for bin in sysbox-runc sysbox-fs sysbox-mgr recvtty; do
    [[ -f "${BIN_DIR}/${bin}" ]] || { echo "missing binary: ${BIN_DIR}/${bin}" >&2; exit 1; }
done

assert_static() {
    local bin="$1"
    if readelf -l "${bin}" 2>/dev/null | grep -q INTERP; then
        echo "${bin} is NOT statically linked" >&2
        exit 1
    fi
}

rm -rf "${WORK_DIR}" "${HELPERS_DIR}"
mkdir -p "${WORK_DIR}" "${HELPERS_DIR}"

#
# Static helpers Flatcar does not ship: rsync (sysbox-mgr refuses to start
# without it) and fusermount3 (sysbox-fs executes it to mount its FUSE
# filesystems). Built the same way as for the Talos extension
# (sysbox-pkgr/talos/build-helpers.sh).
#
pushd "${WORK_DIR}" >/dev/null
echo "==> building static rsync ${RSYNC_VERSION}"
curl -fsSL "${RSYNC_URL}" -o rsync.tar.gz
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
popd >/dev/null

cp "${WORK_DIR}/rsync-${RSYNC_VERSION}/rsync" "${HELPERS_DIR}/rsync"
cp "${WORK_DIR}/fuse-${FUSE_VERSION}/_build/util/fusermount3" "${HELPERS_DIR}/fusermount3"
strip "${HELPERS_DIR}/rsync" "${HELPERS_DIR}/fusermount3"
chmod 0755 "${HELPERS_DIR}/rsync" "${HELPERS_DIR}/fusermount3"
assert_static "${HELPERS_DIR}/rsync"
assert_static "${HELPERS_DIR}/fusermount3"

#
# Flatcar systemd system extension layout:
#   usr/lib/extension-release.d/extension-release.sysbox  (ID=flatcar, SYSEXT_LEVEL=1.0)
#   usr/bin/{sysbox-runc,sysbox-mgr,sysbox-fs,recvtty,fusermount3,rsync}
#   usr/lib/systemd/system/{sysbox,sysbox-mgr,sysbox-fs}.service
#   usr/lib/systemd/system/multi-user.target.d/10-sysbox.conf  (Upholds=sysbox.service)
# The binaries are static, so the image is tied to Flatcar's sysext ABI
# (SYSEXT_LEVEL) rather than to a specific VERSION_ID.
#
ROOT="${WORK_DIR}/root"
mkdir -p "${ROOT}/usr/bin" \
         "${ROOT}/usr/lib/systemd/system/multi-user.target.d" \
         "${ROOT}/usr/lib/extension-release.d"
cat > "${ROOT}/usr/lib/extension-release.d/extension-release.sysbox" <<EOF
ID=flatcar
SYSEXT_LEVEL=1.0
EOF
install -m 0755 "${BIN_DIR}/sysbox-runc" "${BIN_DIR}/sysbox-fs" \
    "${BIN_DIR}/sysbox-mgr" "${BIN_DIR}/recvtty" \
    "${HELPERS_DIR}/rsync" "${HELPERS_DIR}/fusermount3" "${ROOT}/usr/bin/"
for u in sysbox sysbox-mgr sysbox-fs; do
    install -m 0644 "${UNITS_DIR}/${u}.service" "${ROOT}/usr/lib/systemd/system/${u}.service"
done
cat > "${ROOT}/usr/lib/systemd/system/multi-user.target.d/10-sysbox.conf" <<EOF
[Unit]
Upholds=sysbox.service
EOF

mkdir -p "${OUT_DIR}"
OUT_DIR="$(cd "${OUT_DIR}" && pwd)"
IMG="sysbox-${VERSION}-sysext.raw"
rm -f "${OUT_DIR}/${IMG}" "${OUT_DIR}/${IMG}.sha256"
mksquashfs "${ROOT}" "${OUT_DIR}/${IMG}" -noappend -comp xz -quiet
(cd "${OUT_DIR}" && sha256sum "${IMG}" > "${IMG}.sha256")
ls -l "${OUT_DIR}"
cat "${OUT_DIR}/${IMG}.sha256"
