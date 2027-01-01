#
# Ubuntu Bionic + Docker
#
# Instructions for docker installation taken from:
# https://docs.docker.com/install/linux/docker-ce/ubuntu/
#

FROM nestybox/ubuntu-bionic-docker:latest@sha256:e0f30d61534fa2c2aaacb18de4dae5bc0c5c0cc1f8e250abee39cd1c4970c022

# Debug utilities
RUN apt-get update && apt-get install -y \
       procps \
       psmisc \
       nano \
       strace \
       net-tools \
       less \
       wget \
       iproute2

CMD ["/bin/bash"]
