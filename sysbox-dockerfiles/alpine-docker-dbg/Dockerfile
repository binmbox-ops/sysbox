# Alpine image used by several Sysbox tests (carries alpine plus a few useful
# debug utilities).

FROM alpine:latest@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e

RUN apk update && apk add \
    acl \
    bash \
    curl \
    findmnt \
    nano \
    strace \
    tree \
    libcap \
    bind-tools \
    nftables

RUN apk update && apk add docker

CMD ["/bin/sh"]
