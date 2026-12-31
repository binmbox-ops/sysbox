#!/usr/bin/env bash
#
# Builds the Alpine apk package from the sysbox-pkgr/alpine APKBUILD.
#
# Usage: apk-build.sh <apk-out-dir> [sysbox-bin-dir]
#
#   <apk-out-dir>    directory the resulting apk is copied into
#   [sysbox-bin-dir] directory holding sysbox-runc, sysbox-fs, sysbox-mgr,
#                    recvtty (default: <repo>/sysbox-runc/build/amd64 plus
#                    sysbox-fs, sysbox-mgr, recvtty build dirs)
#
# The APKBUILD ships the sha256 of the prebuilt static binaries, but those
# were built elsewhere (the binaries stamp builtAt/commit into ldflags, so a
# rebuild never matches them byte-for-byte). This script recomputes the
# checksums in-run against the binaries staged next to the APKBUILD, then
# runs abuild with a throwaway signing key (ephemeral, CI-only; the private
# key never leaves the build container).
#
# Must run as an unprivileged user in the abuild group (abuild refuses root).

set -euo pipefail

apk_out=${1:?usage: apk-build.sh <apk-out-dir> [bin-dir]}
repo_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
apkdir="${repo_dir}/sysbox-pkgr/alpine"
bin_dir=${2:-}

if [[ -z ${bin_dir} ]]; then
    # Default layout: the standard per-component build dirs.
    bin_dir="${repo_dir}"
    bins=(
        "${repo_dir}/sysbox-runc/build/amd64/sysbox-runc"
        "${repo_dir}/sysbox-fs/build/amd64/sysbox-fs"
        "${repo_dir}/sysbox-mgr/build/amd64/sysbox-mgr"
        "${repo_dir}/sysbox-runc/contrib/cmd/recvtty/recvtty"
    )
else
    bins=()
    for bin in sysbox-runc sysbox-fs sysbox-mgr recvtty; do
        bins+=("${bin_dir}/${bin}")
    done
fi

for bin in "${bins[@]}"; do
    [[ -f ${bin} ]] || {
        echo "missing ${bin}; build the static binaries first" >&2
        exit 1
    }
done

# Stage the freshly built binaries next to the APKBUILD (the APKBUILD expects
# them there, same layout as the maintainer flow in README.alpine).
for bin in "${bins[@]}"; do
    cp -f "${bin}" "${apkdir}/$(basename "${bin}")"
done

pushd "${apkdir}" > /dev/null

# Throwaway signing key (CI-only; never published anywhere). abuild writes it
# under $HOME/.config/abuild and picks it up via abuild.conf.
export PACKAGER="GitHub Actions <actions@github.com>"
abuild-keygen -a -n

# Recompute the sha256sums in place against the staged files. `abuild checksum`
# is not used: on alpine:3.25 it rewrites the block as sha512sums and corrupts
# the multi-line sha256sums block (abuild then dies with "syntax error:
# unexpected end of file (expecting '}')"), so the block is rewritten manually
# instead. The block always ends on the line carrying the closing quote
# (e.g. '...README.alpine"'); that is located with grep rather than arithmetic
# on line counts, because the APKBUILD has no trailing newline (wc -l would
# undercount by one and splice the old block back in).
sum_start=$(grep -n '^sha256sums=' APKBUILD | cut -d: -f1)
sum_end=$(grep -n '"$' APKBUILD | awk -F: -v s="${sum_start}" '$1 > s {print $1; exit}')
[[ -n ${sum_start} && -n ${sum_end} ]] || {
    echo "could not locate the sha256sums block in APKBUILD" >&2
    exit 1
}

{
    sed -n "1,$((sum_start - 1))p" APKBUILD
    printf 'sha256sums="'
    first=1
    for src in sysbox-runc sysbox-fs sysbox-mgr recvtty sysbox.initd README.alpine; do
        [[ -f ${src} ]] || {
            echo "missing source ${src} in ${apkdir}" >&2
            exit 1
        }
        if (( first )); then
            first=0
        else
            printf '\n'
        fi
        printf '%s  %s' "$(sha256sum "${src}" | awk '{print $1}')" "${src}"
    done
    printf '"\n'
    sed -n "$((sum_end + 1)),\$p" APKBUILD
} > APKBUILD.new
mv -f APKBUILD.new APKBUILD
# Validate the result. Validate a copy with a trailing newline: the committed
# APKBUILD has no final newline, and busybox sh -n misreports that as
# "unterminated quoted string" (the file itself is valid POSIX sh).
{ cat APKBUILD; printf '\n'; } > APKBUILD.validate
sh -n APKBUILD.validate
rm -f APKBUILD.validate

mkdir -p "${apk_out}"
# Point the package repository at a fixed dir so the built apk has a known
# home regardless of abuild version/user defaults.
export REPODEST="${repo_dir}/apk-repo"
mkdir -p "${REPODEST}"

# The throwaway signing key is not installed into the container's trusted
# keys, so abuild's repository-index signing step fails with "UNTRUSTED
# signature" AFTER the package itself is built. That step is only needed for
# publishing an apk repository, which CI does not do: run abuild, tolerate the
# index failure, and take the package it produced.
abuild -r || true

# abuild writes the apk under $REPODEST/<pkgname>/<arch>/ (abuild >= 3.16) or
# $HOME/packages/<pkgname>/<arch>/ (older); search both plus the whole
# filesystem as a last resort.
apk_file=$(find "${REPODEST}" "${HOME}/packages" / -name 'sysbox-*_r*.apk' 2>/dev/null | head -1 || true)
if [[ -z ${apk_file} ]]; then
    # The index-sign failure cleanup can remove the package; rebuild it
    # directly (rootpkg skips the repository-index step entirely).
    echo "no apk after abuild -r; rebuilding with abuild rootpkg" >&2
    abuild rootpkg
    apk_file=$(find "${REPODEST}" "${HOME}/packages" / -name 'sysbox-*_r*.apk' 2>/dev/null | head -1 || true)
fi
if [[ -z ${apk_file} ]]; then
    echo "abuild finished but no apk found anywhere" >&2
    exit 1
fi
cp -f "${apk_file}" "${apk_out}/"
echo "built: ${apk_out}/$(basename "${apk_file}")"