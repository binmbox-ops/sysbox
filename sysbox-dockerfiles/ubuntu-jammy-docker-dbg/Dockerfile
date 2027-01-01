#
# Ubuntu Jammy + Docker + Debug tools
#

FROM nestybox/ubuntu-jammy-docker:latest@sha256:51800f91a087a916a365a019fff9c435d186725ee94ec9068b4ad3580c230880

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
