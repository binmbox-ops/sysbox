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
	"sync"
	"syscall"

	"github.com/nestybox/sysbox-fs/domain"
	"github.com/sirupsen/logrus"
)

// userNSOfMountNS returns an identifier of the user namespace that owns the
// mount namespace referenced by the given /proc namespace path (e.g.,
// "/proc/1234/ns/mnt"). See domain.UserNSOfMountNS.
func userNSOfMountNS(nsPath string) (string, error) {
	return domain.UserNSOfMountNS(nsPath)
}

// inNestedUserNS reports whether the mount namespace of the process with the
// given pid is owned by a user namespace different from the one that owns
// the container init process' mount namespace.
//
// The reference is the container init process' mount namespace, not the one
// sysbox-fs itself runs in: sysbox-fs is a host daemon running in the host's
// namespaces, while every sys container runs in a user namespace of its own
// (sysbox-runc always creates one) and its mount namespace is owned by that
// user namespace. Comparing a container process against sysbox-fs' own
// namespaces would therefore report every ordinary container process as
// different from the container's.
//
// The typical (though not the only) case where this happens is a process
// sandboxed with tools like bubblewrap or rootless container engines: it runs
// in a user namespace nested in the container's, typically together with a
// new mount namespace owned by that nested user namespace.
// For those processes, the nsenter agents that sysbox-fs dispatches to
// perform operations on their behalf can't succeed: after joining the nested
// user namespace, an agent no longer has the privileges needed to enter the
// namespaces that the process still shares with the container (setns fails),
// and setuid(0) fails if the nested user namespace doesn't map uid 0 (see
// nestybox/sysbox#1072).
func inNestedUserNS(pid uint32, containerPid uint32) (bool, error) {
	return inNestedUserNSWith(pid, containerPid, userNSOfMountNS)
}

// mountNSOwnerCache memoizes the user-ns owner of a process' mount
// namespace, keyed by pid.
//
// The nested-user-ns check that guards the mount/umount hot path resolves
// the mount-ns owner of both the requesting process and the container init
// process on every request. The container init's mount namespace never
// changes while it is alive, and most processes never unshare their mount
// namespace, so the owner of their mount namespace is stable too; caching
// removes one open+ioctl+readlink from each of those per-request paths.
//
// An entry is validated by re-stat-ing the cached pid's mount-ns file: it
// must still be the same mount namespace (device/inode), i.e. the pid has
// not been reused or the process has not unshared a new mount namespace.
// Entries whose mount-ns file can't be stat'ed are dropped, so a failed
// lookup falls back to re-resolving the owner.
type mountNSOwnerCache struct {
	mu      sync.Mutex
	entries map[uint32]*mountNSOwnerEntry
}

// mountNSOwnerEntry is a cached mount-ns owner together with the identity of
// the mount namespace it was resolved from.
type mountNSOwnerEntry struct {
	owner string
	dev   uint64
	ino   uint64
}

func newMountNSOwnerCache() *mountNSOwnerCache {
	return &mountNSOwnerCache{entries: map[uint32]*mountNSOwnerEntry{}}
}

// owner returns the user-ns owner of the mount namespace of the given pid,
// looking it up in the cache first and re-resolving it if the cached entry
// is no longer valid.
func (c *mountNSOwnerCache) owner(pid uint32) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if entry, ok := c.entries[pid]; ok {
		if st, err := statNamespace(fmt.Sprintf("/proc/%d/ns/mnt", pid)); err == nil {
			if sameNamespace(entry, st) {
				return entry.owner, nil
			}
		}
		delete(c.entries, pid)
	}

	owner, err := userNSOfMountNS(fmt.Sprintf("/proc/%d/ns/mnt", pid))
	if err != nil {
		return "", err
	}

	if st, err := statNamespace(fmt.Sprintf("/proc/%d/ns/mnt", pid)); err == nil {
		c.entries[pid] = &mountNSOwnerEntry{
			owner: owner,
			dev:   st.dev,
			ino:   st.ino,
		}
	}

	return owner, nil
}

// nsIdentity identifies a namespace file (its device and inode).
type nsIdentity struct {
	dev uint64
	ino uint64
}

// statNamespace stat's a namespace file and returns the identity of the
// namespace it refers to.
func statNamespace(path string) (nsIdentity, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nsIdentity{}, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return nsIdentity{}, fmt.Errorf("unexpected stat type for %s", path)
	}
	return nsIdentity{dev: st.Dev, ino: st.Ino}, nil
}

// sameNamespace reports whether the cached entry was resolved from the same
// mount namespace that st now refers to.
func sameNamespace(e *mountNSOwnerEntry, st nsIdentity) bool {
	return e.dev == st.dev && e.ino == st.ino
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

// inNestedUserNSWithOwner is inNestedUserNS comparing the tracee's mount-ns
// owner against the user-ns owner of the container's mount namespace as
// captured at container registration time (capturedOwner), instead of the
// mount-ns owner of the container init process' CURRENT mount namespace.
//
// The registration-time reference is what makes the detection correct when
// the container init process itself unshares a nested user/mount namespace
// before doing its mounts (e.g., an "unshare -Urm" entrypoint): the init
// process' current mount-ns owner would then equal the tracee's, and the
// request would be misclassified as not nested (see nestybox/sysbox#1072).
//
// When no owner was captured at registration time (capturedOwner is empty),
// fall back to the init process' current mount-ns owner (the behavior up to
// 0.7.5).
func inNestedUserNSWithOwner(pid uint32, containerPid uint32, capturedOwner string, ownerOf func(string) (string, error)) (bool, error) {
	traceeOwner, err := ownerOf(fmt.Sprintf("/proc/%d/ns/mnt", pid))
	if err != nil {
		return false, err
	}

	ref := capturedOwner
	if ref == "" {
		ref, err = ownerOf(fmt.Sprintf("/proc/%d/ns/mnt", containerPid))
		if err != nil {
			return false, err
		}
	}

	return traceeOwner != ref, nil
}

// inNestedUserNSCached is inNestedUserNS with the mount-ns owner of both
// processes resolved through the given cache (see mountNSOwnerCache).
func inNestedUserNSCached(pid uint32, containerPid uint32, cache *mountNSOwnerCache) (bool, error) {
	traceeOwner, err := cache.owner(pid)
	if err != nil {
		return false, err
	}

	containerOwner, err := cache.owner(containerPid)
	if err != nil {
		return false, err
	}

	return traceeOwner != containerOwner, nil
}

// inNestedUserNSCachedOwner is inNestedUserNSWithOwner with the tracee's
// mount-ns owner resolved through the given cache (see mountNSOwnerCache).
func inNestedUserNSCachedOwner(pid uint32, containerPid uint32, capturedOwner string, cache *mountNSOwnerCache) (bool, error) {
	traceeOwner, err := cache.owner(pid)
	if err != nil {
		return false, err
	}

	ref := capturedOwner
	if ref == "" {
		ref, err = cache.owner(containerPid)
		if err != nil {
			return false, err
		}
	}

	return traceeOwner != ref, nil
}

// mountRequestFromNestedUserNS reports whether a mount request (op) from the
// process with the given pid must be resumed by the kernel (CONTINUE) instead
// of being dispatched to an nsenter agent, because the process' mount
// namespace is owned by a user namespace different from the one that owns the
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
	return mountRequestFromNestedUserNSSlow(pid, containerPid, op)
}

// mountRequestFromNestedUserNSCached is mountRequestFromNestedUserNS with
// the mount-ns owners resolved through the given cache (see
// mountNSOwnerCache).
func mountRequestFromNestedUserNSCached(pid uint32, containerPid uint32, op string, cache *mountNSOwnerCache) bool {
	nested, err := inNestedUserNSCached(pid, containerPid, cache)
	if err != nil {
		logrus.Debugf("Failed to determine the user-ns owner of the mount-ns of pids %d/%d: %v", pid, containerPid, err)
		return false
	}

	if !nested {
		return false
	}

	logrus.Debugf("Resuming %s with CONTINUE: the mount-ns of pid %d is owned by a user-ns different from the container's", op, pid)

	return true
}

func mountRequestFromNestedUserNSSlow(pid uint32, containerPid uint32, op string) bool {
	nested, err := inNestedUserNS(pid, containerPid)
	if err != nil {
		logrus.Debugf("Failed to determine the user-ns owner of the mount-ns of pids %d/%d: %v", pid, containerPid, err)
		return false
	}

	if !nested {
		return false
	}

	logrus.Debugf("Resuming %s with CONTINUE: the mount-ns of pid %d is owned by a user-ns different from the container's", op, pid)

	return true
}

// mountRequestFromNestedUserNSCachedOwner is
// mountRequestFromNestedUserNSCached comparing against the user-ns owner of
// the container's mount namespace as captured at container registration time
// (see inNestedUserNSWithOwner), falling back to the container init
// process' current mount-ns owner when nothing was captured.
func mountRequestFromNestedUserNSCachedOwner(pid uint32, containerPid uint32, capturedOwner, op string, cache *mountNSOwnerCache) bool {
	nested, err := inNestedUserNSCachedOwner(pid, containerPid, capturedOwner, cache)
	if err != nil {
		logrus.Debugf("Failed to determine the user-ns owner of the mount-ns of pids %d/%d: %v", pid, containerPid, err)
		return false
	}

	if !nested {
		return false
	}

	logrus.Debugf("Resuming %s with CONTINUE: the mount-ns of pid %d is owned by a user-ns different from the container's", op, pid)

	return true
}
