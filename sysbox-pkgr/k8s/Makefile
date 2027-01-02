#
# Sysbox Deploy K8s Daemonset Makefile
#

.PHONY: sysbox-deploy-k8s-image \
	fetch_sysbox_ce_bins \
	fetch_sysbox_ee_bins \
	check-sysbox-artifacts \
	print-image-tag \
	clean-sysbox-ce clean


SHELL := /bin/bash

SYSBOX_BINS = sysbox-runc sysbox-mgr sysbox-fs

# Obtain the version to build from the Sysbox repo itself. If a full version string
# is not found in the corresponding VERSION file, append a dummy revision/patch ("0")
# to match the name of the sysbox's deb image to download.
# Examples:
# 1) if VERSION = 0.6.3, then
#     SYSBOX_CE_VER        = 0.6.3
#     SYSBOX_CE_VER_SEMVER = 0.6.3
#     SYSBOX_CE_VER_FULL   = 0.6.3-0
#
# 2) if VERSION = 0.6.3-1, then
#     SYSBOX_CE_VER        = 0.6.3-1
#     SYSBOX_CE_VER_SEMVER = 0.6.3
#     SYSBOX_CE_VER_FULL   = 0.6.3-1
#
SYSBOX_CE_VER = $(shell cat ../sources/sysbox/VERSION)
SYSBOX_CE_VER_SEMVER = $(shell echo $(SYSBOX_CE_VER) | cut -d"-" -f1)
SYSBOX_CE_VER_FULL = $(shell echo $(SYSBOX_CE_VER) | sed '/-[0-9]/!s/.*/&-0/')

# Name (without tag) of the sysbox-deploy-k8s image to build.
K8S_IMAGE ?= ghcr.io/nestybox/sysbox-deploy-k8s

# Patch version is used to track changes to the sysbox-deploy-k8s image not related to
# the Sysbox's version. For example, if we need to rebuild the sysbox-deploy-k8s image
# due to a change in any of the files in this directory, we bump this patch version.
# If there's no need for a 'patch' version, then the patch version is set to nil (i.e.,
# empty). This is useful to distinguish between sysbox-deploy-k8s images that have the
# same Sysbox version but differ in other components (e.g., supported k8s releases,
# etc.).
SYSBOX_DEPLOY_K8S_IMAGE_PATCH := ""

# Obtain the current system architecture.
UNAME_M := $(shell uname -m)
ifeq ($(UNAME_M),x86_64)
	SYS_ARCH := amd64
else ifeq ($(UNAME_M),aarch64)
	SYS_ARCH := arm64
else ifeq ($(UNAME_M),arm64)
	SYS_ARCH := arm64
else ifeq ($(UNAME_M),arm)
	SYS_ARCH := armhf
else ifeq ($(UNAME_M),armel)
	SYS_ARCH := armel
endif

#
# Sysbox artifacts for Ubuntu distro
#

# The fetch_* targets download the Sysbox binaries from the Sysbox repo and
# place them in the "bin" sub-directory. The *_image targets then load those
# binaries into the sysbox-deploy-k8s image. Variable SYSBOX_CE_VER selects
# the version of the Sysbox binaries to download.

# If SYSBOX_CE_DEB is set to the path of a sysbox-ce deb package for the target
# architecture, that package is used instead of downloading the released one.
SYSBOX_CE_DEB ?=

fetch-sysbox-ce-bins:
	@echo "Fetching Sysbox CE binaries ..."
	$(eval TMPDIR := $(shell mktemp -d))
	@echo "TMPDIR = $(TMPDIR)"
ifeq ($(SYSBOX_CE_DEB),)
	wget https://storage.googleapis.com/sysbox-releases/v$(SYSBOX_CE_VER_SEMVER)/sysbox-ce/sysbox-ce_$(SYSBOX_CE_VER_FULL).linux_$(SYS_ARCH).deb -P $(TMPDIR)
else
	cp $(SYSBOX_CE_DEB) $(TMPDIR)/sysbox-ce_$(SYSBOX_CE_VER_FULL).linux_$(SYS_ARCH).deb
endif
	mkdir -p $(TMPDIR)/sysbox-ce-generic
	dpkg -x $(TMPDIR)/sysbox-ce_$(SYSBOX_CE_VER_FULL).linux_$(SYS_ARCH).deb $(TMPDIR)/sysbox-ce-generic
	mkdir -p bin/sysbox-ce/generic
	rm -rf bin/sysbox-ce/generic/*
	cp $(TMPDIR)/sysbox-ce-generic/usr/bin/sysbox-* bin/sysbox-ce/generic/.
	rm -rf $(TMPDIR)

#
# The check-* targets verify that the Sysbox binaries and its dependencies
# are all in the "bin" directory:
#
# bin
# └── sysbox-ce
#     ├── ubuntu-bionic
#     │   ├── sysbox-fs
#     │   ├── sysbox-mgr
#     │   └── sysbox-runc
#     └── ubuntu-focal
#         ├── sysbox-fs
#         ├── sysbox-mgr
#         └── sysbox-runc
#

check-sysbox-artifacts:
	$(foreach file,$(SYSBOX_BINS),[ -f "bin/sysbox-ce/generic/$(file)" ] || "missing sysbox-ce binary: bin/sysbox-ce/generic/$(file)")

#
# These targets build the sysbox-deploy-k8s images for sysbox-ce
#

all: sysbox-deploy-k8s-image

sysbox-deploy-k8s-image: fetch-sysbox-ce-bins check-sysbox-artifacts
	docker build -t $(K8S_IMAGE):v$(SYSBOX_CE_VER_FULL)$(SYSBOX_DEPLOY_K8S_IMAGE_PATCH) \
		--build-arg sys_arch=$(SYS_ARCH) \
		--build-arg sysbox_version=v$(SYSBOX_CE_VER_FULL) \
		-f Dockerfile.sysbox-ce .

# Prints the tag of the image built by sysbox-deploy-k8s-image.
print-image-tag:
	@echo v$(SYSBOX_CE_VER_FULL)$(patsubst "%",%,$(SYSBOX_DEPLOY_K8S_IMAGE_PATCH))

#
# Cleanup targets
#

clean-sysbox-ce:
	-rm -rf bin/sysbox-ce

clean: clean-sysbox-ce
