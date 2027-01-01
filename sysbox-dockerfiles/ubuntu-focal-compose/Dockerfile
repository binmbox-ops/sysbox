#
# Ubuntu Focal + Docker + Compose
#
# Instructions for Docker compose installation taken from:
# https://docs.docker.com/compose/install/
#

FROM nestybox/ubuntu-focal-docker:latest@sha256:8c73fec1217a462407559ce61f7924312f0ea0eb8395ed18a77bcd80c42fc264

RUN curl -L "https://github.com/docker/compose/releases/download/1.24.1/docker-compose-$(uname -s)-$(uname -m)" -o /usr/local/bin/docker-compose && \
    chmod +x /usr/local/bin/docker-compose
