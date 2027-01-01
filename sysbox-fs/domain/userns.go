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

package domain

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// UserNSOfMountNS returns an identifier of the user namespace that owns the
// mount namespace referenced by the given /proc namespace path (e.g.,
// "/proc/1234/ns/mnt").
//
// The identifier is the target of the /proc/self/fd symlink pointing to a
// file descriptor referring to the owning user namespace (e.g.,
// "user:[4026531837]"), and so it uniquely identifies the user namespace.
func UserNSOfMountNS(nsPath string) (string, error) {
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
