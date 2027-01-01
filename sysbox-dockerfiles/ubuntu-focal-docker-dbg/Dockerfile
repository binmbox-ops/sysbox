#
# Ubuntu Focal + Docker
#
# Instructions for docker installation taken from:
# https://docs.docker.com/install/linux/docker-ce/ubuntu/
#

FROM nestybox/ubuntu-focal-docker:latest@sha256:8c73fec1217a462407559ce61f7924312f0ea0eb8395ed18a77bcd80c42fc264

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
