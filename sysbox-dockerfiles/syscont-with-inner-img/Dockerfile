#
# Sample Dockerfile to build a system container image that include inner container images.
#
# Build with: (must use the old docker builder, does not work with buildx yet):
#   $ DOCKER_BUILDKIT=0 docker build -t ghcr.io/nestybox/syscont-inner-img:latest .
#
# For arm64, build it on an arm64 host and tag it differently:
#   $ DOCKER_BUILDKIT=0 docker build -t ghcr.io/nestybox/syscont-inner-img:latest-arm64 .
#
# Run with:
#   $ docker run -it --runtime=sysbox-runc --hostname=syscont nestybox/syscont-with-inner-img:latest

FROM ghcr.io/nestybox/alpine-docker:latest@sha256:ab0cd55c4f42c0d8dde8e28d710a7ef94a1b00a4884d03fcf871a26101045974

COPY docker-pull.sh /usr/bin
RUN chmod +x /usr/bin/docker-pull.sh && docker-pull.sh && rm /usr/bin/docker-pull.sh
