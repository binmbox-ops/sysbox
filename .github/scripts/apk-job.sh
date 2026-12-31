#!/bin/sh
#
# Container-side script for the apk CI job (ci.yml and release.yml).
#
# Runs inside alpine:3.25 with the checkout mounted at /work and builds the
# sysbox apk via .github/scripts/apk-build.sh as an unprivileged user.
#
# This lives in a file instead of an inline sh -c block in the workflow YAML
# so that comments and quotes cannot break the YAML quoting: two CI rounds
# were lost to an apostrophe and nested single quotes inside the inline
# block (they terminated the sh -c string early, running the rest of the
# commands on the runner host).
#
# Key handling: abuild-keygen bakes an absolute PACKAGER_PRIVKEY path into
# ~/.config/abuild/abuild.conf at generation time, so the throwaway key is
# generated AS THE BUILD USER (HOME=/home/build). Generating it as root
# would leave the build user pointing at /root/... (unreadable for it) and
# abuild-sign would die with "File not found" before the build starts. The
# public half is installed into /etc/apk/keys so the repository index is
# trusted inside the container; the private key never leaves it.

set -eu

export PACKAGER="GitHub Actions <actions@github.com>"

apk add --no-cache abuild alpine-sdk sudo bash coreutils tar findutils
adduser -D -u 1000 -G abuild build
mkdir -p /home/build
chown -R build:abuild /home/build /work

su -p build -c "export HOME=/home/build; abuild-keygen -a -n"
cp /home/build/.config/abuild/*.rsa.pub /etc/apk/keys/

su -p build -c "export HOME=/home/build; bash /work/.github/scripts/apk-build.sh /work/apk-out /work/binaries"
