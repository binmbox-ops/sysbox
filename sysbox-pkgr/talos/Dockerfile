# Talos system extension image for Sysbox.
#
# A Talos system extension is an OCI image whose root filesystem holds:
#   - manifest.yaml  (extension metadata; see manifest.yaml.tmpl)
#   - rootfs/        (files overlaid onto the host at boot)
# Talos pulls the image (crane) and extracts it; at boot the rootfs/ tree is
# composed as an additional read-only overlay, so /usr/local/... and
# /etc/cri/conf.d/... land in place on the host.
#
# The build context is this directory (sysbox-pkgr/talos/). build-extension.sh
# stages the binaries into rootfs/usr/local/bin/ and renders manifest.yaml
# before invoking the build, so both inputs are present here at build time.
#
# FROM scratch keeps the image to exactly the two entries above -- no package
# manager, no base layer -- which is what the extension validator expects.

FROM scratch

COPY manifest.yaml /manifest.yaml
COPY rootfs /rootfs