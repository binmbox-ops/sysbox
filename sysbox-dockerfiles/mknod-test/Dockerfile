# Docker image that includes as FIFO device as part of the image. Meant for
# testing Sysbox inner Docker image preloading.
#
# Build with:
#   $ docker build -t nestybox/mknod-test:latest .

FROM alpine:latest@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e

RUN apk add --update \
    ulogd \
    && rm -rf /var/cache/apk/* \
    && mknod /var/log/ulogd.pcap p
