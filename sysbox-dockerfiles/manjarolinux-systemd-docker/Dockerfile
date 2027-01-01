#
# ManjaroLinux + Systemd + Docker
#
# Description:
#
# This image serves as a basic reference example for user's looking to run
# ManjaroLinux + Systemd + Docker inside a container.
#
# Usage:
#
# $ docker run --runtime=sysbox-runc -it --rm --name=syscont nestybox/manjarolinux-systemd-docker
#
# This will run systemd and prompt for a user login; the default user/password
# in this image is "admin/admin". Docker will be automatically started and user
# admin can launch inner Docker containers.

FROM nestybox/manjarolinux-systemd:latest@sha256:dab9bc29ccbaef527104504479d434878f51ff8205227bbc4d7d990436fae9bb

RUN pacman --noconfirm -Syu \
    bash-completion \
    docker

RUN systemctl enable docker

RUN usermod -aG docker admin
