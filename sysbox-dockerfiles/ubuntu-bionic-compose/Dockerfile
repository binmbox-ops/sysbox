#
# Ubuntu Bionic + Docker + Compose
#
# Instructions for Docker compose installation taken from:
# https://docs.docker.com/compose/install/
#

FROM nestybox/ubuntu-bionic-docker:latest@sha256:e0f30d61534fa2c2aaacb18de4dae5bc0c5c0cc1f8e250abee39cd1c4970c022

RUN curl -L "https://github.com/docker/compose/releases/download/1.24.1/docker-compose-$(uname -s)-$(uname -m)" -o /usr/local/bin/docker-compose && \
    chmod +x /usr/local/bin/docker-compose

