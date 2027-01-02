# Sysbox Platform Architecture Compatibility

## Contents

-   [Supported Architectures](#supported-architectures)

## Supported Architectures

The following table summarizes the platform architectures where Sysbox is
currently supported.

It is important to highlight that Sysbox implementation is expected to be fully
platform agnostic. Thus, it should be relatively easy to extend the number of
supported architectures -- it's expected to be mostly a testing/validation exercise.

| Architecture  | Supported Sysbox release |
| ------------- | :----------------------: |
| amd64         |    v0.1.0+               |
| arm64         |    v0.5.0+               |

**NOTE:** the pre-built release artifacts (the sysbox-ce deb, the Alpine apk
and the Flatcar system extension image) are currently built for amd64 only.
On arm64 hosts, [build and install Sysbox from source](developers-guide/README.md)
instead.

Please file a new issue if you have a use-case that requires a non-supported
architecture.
