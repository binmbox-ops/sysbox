#!/usr/bin/env bash
#
# Assemble the sysbox Talos system-extension rootfs and build its OCI image.
#
# A Talos system extension is an OCI image whose root filesystem holds
# manifest.yaml and rootfs/ (see Dockerfile). This script:
#
#   1. stages the six runtime binaries into rootfs/usr/local/bin/,
#   2. renders manifest.yaml from manifest.yaml.tmpl,
#   3. builds the OCI image with the local Docker daemon,
#   4. optionally pushes it (--push) to a registry.
#
# The six binaries must already be present in --bin-dir:
#   sysbox-runc  sysbox-fs  sysbox-mgr  recvtty  rsync  fusermount3
# (the first four come from `make sysbox-static-local`; rsync and fusermount3
#  from build-helpers.sh).
#
# Usage:
#   build-extension.sh --bin-dir <dir> [--version <ver>] [--image <ref>] [--push]
#
#   --bin-dir <dir>  directory holding the six binaries (required)
#   --version <ver>  extension version (default: $SYSBOX_VERSION or ../../VERSION)
#   --image <ref>    image reference to build/tag
#                    (default: localhost:5000/sysbox-talos-extension:<version>)
#   --push           push the image after building it
#
# The default image reference points at a local registry (registry:2 on
# localhost:5000); both Docker and crane/go-containerregistry treat localhost as
# an insecure (HTTP) registry, so no TLS setup is needed.

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

BIN_DIR=""
VERSION="${SYSBOX_VERSION:-}"
IMAGE=""
PUSH=false

while [[ $# -gt 0 ]]; do
    case "$1" in
        --bin-dir) BIN_DIR="$2"; shift 2 ;;
        --version) VERSION="$2"; shift 2 ;;
        --image)   IMAGE="$2";   shift 2 ;;
        --push)    PUSH=true;    shift ;;
        -h|--help)
            sed -n '2,30p' "${BASH_SOURCE[0]}"
            exit 0 ;;
        *)
            echo "build-extension: unknown argument: $1" >&2
            exit 1 ;;
    esac
done

[[ -n "${BIN_DIR}" ]] || { echo "build-extension: --bin-dir is required" >&2; exit 1; }
[[ -d "${BIN_DIR}" ]] || { echo "build-extension: --bin-dir not a directory: ${BIN_DIR}" >&2; exit 1; }

# Resolve the extension version.
if [[ -z "${VERSION}" ]]; then
    VERSION_FILE="${SCRIPT_DIR}/../../VERSION"
    [[ -f "${VERSION_FILE}" ]] || { echo "build-extension: no version given and ${VERSION_FILE} not found" >&2; exit 1; }
    VERSION="$(tr -d '[:space:]' < "${VERSION_FILE}")"
fi
[[ -n "${VERSION}" ]] || { echo "build-extension: empty version" >&2; exit 1; }

if [[ -z "${IMAGE}" ]]; then
    IMAGE="localhost:5000/sysbox-talos-extension:${VERSION}"
fi

BINARIES=(sysbox-runc sysbox-fs sysbox-mgr recvtty rsync fusermount3)

#
# 1. Stage the binaries into rootfs/usr/local/bin/.
#
ROOTFS_BIN="${SCRIPT_DIR}/rootfs/usr/local/bin"
mkdir -p "${ROOTFS_BIN}"
for bin in "${BINARIES[@]}"; do
    src="${BIN_DIR}/${bin}"
    [[ -f "${src}" ]] || { echo "build-extension: missing binary in --bin-dir: ${bin} (${src})" >&2; exit 1; }
    install -m 0755 "${src}" "${ROOTFS_BIN}/${bin}"
done

# Sanity: the sysbox binaries and helpers must be static (Talos has no glibc).
if command -v readelf >/dev/null 2>&1; then
    for bin in "${BINARIES[@]}"; do
        if readelf -l "${ROOTFS_BIN}/${bin}" 2>/dev/null | grep -q INTERP; then
            echo "build-extension: ${bin} is NOT statically linked" >&2
            exit 1
        fi
    done
fi

#
# 2. Render manifest.yaml from the template.
#
echo "==> rendering manifest.yaml (version ${VERSION})"
sed "s/{{[[:space:]]*\.VERSION[[:space:]]*}}/${VERSION}/g" \
    "${SCRIPT_DIR}/manifest.yaml.tmpl" > "${SCRIPT_DIR}/manifest.yaml"

#
# 3. Build the OCI image.
#
# The Docker daemon special-cases localhost as an insecure registry, so the
# default image reference works without TLS. Build for linux/amd64 to match the
# binaries and to give imager's platform-selected pull a matching manifest.
#
echo "==> building OCI image ${IMAGE}"
docker build \
    --platform linux/amd64 \
    --tag "${IMAGE}" \
    "${SCRIPT_DIR}"

#
# 4. Optionally push.
#
if [[ "${PUSH}" == true ]]; then
    echo "==> pushing ${IMAGE}"
    docker push "${IMAGE}"
fi

echo "==> done: ${IMAGE}"