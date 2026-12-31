# Build recipe for the anthropics/oss-scanner service (enrolment:
# projects/sysbox in anthropics/oss-scanner).
#
# The scanner builds with the repository as the build context, so
# `COPY . /src` puts the checkout inside the image (scanner contract).
# Network access exists during this build only; everything the scanner's
# agents may need afterwards must be fetched or built here.
FROM golang:1.25-bookworm
ENV DEBIAN_FRONTEND=noninteractive

# Build dependencies (same set as the project's CI binary job).
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates build-essential libseccomp-dev git unzip curl \
    && rm -rf /var/lib/apt/lists/*

# protoc + Go plugins: sysbox-ipc generates its gRPC/protobuf code at build
# time (the generated .pb.go files are not committed); the Makefiles expect
# protoc on PATH and its well-known types in /usr/local/include.
RUN curl -fsSLO https://github.com/protocolbuffers/protobuf/releases/download/v21.12/protoc-21.12-linux-x86_64.zip \
    && unzip -q protoc-21.12-linux-x86_64.zip -d /usr/local \
    && rm -f protoc-21.12-linux-x86_64.zip \
    && go install github.com/golang/protobuf/protoc-gen-go@latest \
    && go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@v1.5.1

COPY . /src
WORKDIR /src
ENV PATH=/go/bin:${PATH}

# Build the way the maintainers do: the root Makefile wires the sysbox-ipc
# codegen prerequisite and stamps edition/version/commit into every binary.
# Outputs (static, linux/amd64):
#   sysbox-runc/build/amd64/sysbox-runc
#   sysbox-fs/build/amd64/sysbox-fs
#   sysbox-mgr/build/amd64/sysbox-mgr
#   sysbox-runc/contrib/cmd/recvtty/recvtty
RUN make sysbox-static-local EDITION="Community Edition (CE)"

# Fail the build if any expected binary is missing.
RUN for b in sysbox-runc/build/amd64/sysbox-runc \
             sysbox-fs/build/amd64/sysbox-fs \
             sysbox-mgr/build/amd64/sysbox-mgr \
             sysbox-runc/contrib/cmd/recvtty/recvtty; do \
      test -f "$b" || { echo "missing $b" >&2; exit 1; }; \
    done