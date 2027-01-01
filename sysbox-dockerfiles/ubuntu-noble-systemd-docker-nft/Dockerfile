# Acceptance/test image: Ubuntu Noble + Systemd + Docker (dind) with the
# iptables-nft backend, for Sysbox hosts whose kernel ships nf_tables only
# and has no legacy ip_tables module (e.g., Alpine linux-virt kernels).
#
# Same as ubuntu-noble-systemd-docker, but iptables/ip6tables are switched to
# the nft backend via update-alternatives, so the inner dockerd works on
# nf_tables-only kernels where legacy ip_tables.ko is absent.
#
# Usage:
#
# $ docker build -t sysbox-acc-noble .
# $ docker run --runtime=sysbox-runc -it --rm -P --name=syscont sysbox-acc-noble
#
# Default user/password in this image is "admin/admin"; ssh is also available:
#
# $ ssh admin@<host-ip> -p <host-port>
#
# where <host-port> is chosen by Docker and mapped into the system container's
# sshd port.

FROM nestybox/ubuntu-noble-systemd:latest@sha256:c6f30386028fb71ddbb7e6112dd7caa95b6bfec006356c6c26341255a3e0d1be

# Install Docker
RUN apt-get update && apt-get install -y curl ca-certificates \
    && rm -rf /var/lib/apt/lists/* \
    && curl -fsSL https://get.docker.com -o get-docker.sh && sh get-docker.sh \
    # Add user "admin" to the Docker group
    && usermod -a -G docker admin \
    # Switch to the iptables-nft backend: required on nf_tables-only kernels.
    && update-alternatives --set iptables /usr/sbin/iptables-nft \
    && update-alternatives --set ip6tables /usr/sbin/ip6tables-nft \
    && iptables -V \
    && docker --version
ADD https://raw.githubusercontent.com/docker/docker-ce/master/components/cli/contrib/completion/bash/docker /etc/bash_completion.d/docker.sh

# Install Sshd
RUN apt-get update && apt-get install --no-install-recommends -y openssh-server \
    && rm -rf /var/lib/apt/lists/* \
    && mkdir /home/admin/.ssh \
    && chown admin:admin /home/admin/.ssh

EXPOSE 22

# Set systemd as entrypoint.
ENTRYPOINT [ "/sbin/init", "--log-level=err" ]