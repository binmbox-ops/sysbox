//
// Copyright 2019-2020 Nestybox, Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//    https://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
//

package seccomp

import (
	"fmt"
	"os"

	"github.com/sirupsen/logrus"
	"golang.org/x/sys/unix"
)

// userNSOfMountNS returns an identifier of the user namespace that owns the
// mount namespace referenced by the given /proc namespace path (e.g.,
// "/proc/1234/ns/mnt").
//
// The identifier is the target of the /proc/self/fd symlink pointing to a
// file descriptor referring to the owning user namespace (e.g.,
// "user:[4026531837]"), and so it uniquely identifies the user namespace.
func userNSOfMountNS(nsPath string) (string, error) {
	fd, err := unix.Open(nsPath, unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return "", fmt.Errorf("failed to open %s: %w", nsPath, err)
	}
	defer unix.Close(fd)

	// NS_GET_USERNS returns (as the ioctl return value, not through the
	// ioctl argument) a file descriptor referring to the user namespace that
	// owns the given namespace.
	ret, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd),
		uintptr(unix.NS_GET_USERNS), 0)
	if errno != 0 {
		return "", fmt.Errorf("failed to get the user-ns owner of %s: %w", nsPath, errno)
	}
	ownerFD := int(ret)
	defer unix.Close(ownerFD)

	owner, err := os.Readlink(fmt.Sprintf("/proc/self/fd/%d", ownerFD))
	if err != nil {
		return "", fmt.Errorf("failed to read the user-ns owner of %s: %w", nsPath, err)
	}

	return owner, nil
}

// inNestedUserNS reports whether the mount namespace of the process with the
// given pid is owned by a user namespace other than the one that owns the
// container init process' mount namespace; i.e., whether the process runs
// inside a user namespace nested in the container's.
//
// The reference is the container init process' mount namespace, not the one
// sysbox-fs itself runs in: sysbox-fs is a host daemon running in the host's
// namespaces, while every sys container runs in a user namespace of its own
// (sysbox-runc always creates one) and its mount namespace is owned by that
// user namespace. Comparing a container process against sysbox-fs' own
// namespaces would therefore report every ordinary container process as
// nested.
//
// Processes sandboxed with tools like bubblewrap or rootless container
// engines run in a user namespace nested in the container's, typically
// together with a new mount namespace owned by that nested user namespace.
// For those processes, the nsenter agents that sysbox-fs dispatches to
// perform operations on their behalf can't succeed: after joining the nested
// user namespace, an agent no longer has the privileges needed to enter the
// namespaces that the process still shares with the container (setns fails),
// and setuid(0) fails if the nested user namespace doesn't map uid 0 (see
// nestybox/sysbox#1072).
func inNestedUserNS(pid uint32, containerPid uint32) (bool, error) {
	return inNestedUserNSWith(pid, containerPid, userNSOfMountNS)
}

// inNestedUserNSWith is inNestedUserNS with the namespace-owner resolver
// injected (see userNSOfMountNS), so tests can exercise the comparison
// without creating real namespaces.
func inNestedUserNSWith(pid uint32, containerPid uint32, ownerOf func(string) (string, error)) (bool, error) {
	traceeOwner, err := ownerOf(fmt.Sprintf("/proc/%d/ns/mnt", pid))
	if err != nil {
		return false, err
	}

	containerOwner, err := ownerOf(fmt.Sprintf("/proc/%d/ns/mnt", containerPid))
	if err != nil {
		return false, err
	}

	return traceeOwner != containerOwner, nil
}

// mountRequestFromNestedUserNS reports whether a mount request (op) from the
// process with the given pid must be resumed by the kernel (CONTINUE) instead
// of being dispatched to an nsenter agent, because the process' mount
// namespace is owned by a user namespace nested in the one that owns the
// container init process' mount namespace.
//
// Resuming with CONTINUE lets the kernel apply the request with the
// process' own privileges; that is the same behavior as running without
// sysbox-fs (and the behavior up to 0.7.0). It is safe in this context: the
// kernel locks the flags of all the mounts that a nested mount namespace
// inherits from its parent (lock_mnt_tree() in copy_mnt_ns(), see
// mount_namespaces(7)), so it rejects remounting an inherited read-only
// mount as read-write regardless of the syscall arguments.
//
// If the container init process' pid or the owner of either process' mount
// namespace can't be determined, return false (i.e., dispatch to the nsenter
// agent as usual).
func mountRequestFromNestedUserNS(pid uint32, containerPid uint32, op string) bool {
	nested, err := inNestedUserNS(pid, containerPid)
	if err != nil {
		logrus.Debugf("Failed to determine the user-ns owner of the mount-ns of pids %d/%d: %v", pid, containerPid, err)
		return false
	}

	if !nested {
		return false
	}

	logrus.Debugf("Resuming %s with CONTINUE: the mount-ns of pid %d is owned by a user-ns nested in the container's", op, pid)

	return true
}
