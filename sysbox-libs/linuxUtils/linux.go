//
// Copyright 2020 - 2023 Nestybox, Inc.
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

package linuxUtils

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	specs "github.com/opencontainers/runtime-spec/specs-go"
	"github.com/sirupsen/logrus"
	"github.com/spf13/afero"
	"golang.org/x/sys/unix"
)

// Afero FS for unit-testing purposes.
var appFs = afero.NewOsFs()

// Obtain system's linux distribution.
func GetDistro() (string, error) {

	distro, err := GetDistroPath("/")
	if err != nil {
		return "", err
	}

	return distro, nil
}

// Parse os-release lines looking for 'ID' field. Originally borrowed from
// acobaugh/osrelease lib and adjusted to extract only the os-release "ID"
// field.
func parseLineDistroId(line string) string {

	// Skip empty lines.
	if len(line) == 0 {
		return ""
	}

	// Skip comments.
	if line[0] == '#' {
		return ""
	}

	// Try to split string at the first '='.
	splitString := strings.SplitN(line, "=", 2)
	if len(splitString) != 2 {
		return ""
	}

	// Trim white space from key. Return here if we are not dealing
	// with an "ID" field.
	key := splitString[0]
	key = strings.Trim(key, " ")
	if key != "ID" {
		return ""
	}

	// Trim white space from value.
	value := splitString[1]
	value = strings.Trim(value, " ")

	// Handle double quotes.
	if strings.ContainsAny(value, `"`) {
		first := string(value[0:1])
		last := string(value[len(value)-1:])

		if first == last && strings.ContainsAny(first, `"'`) {
			value = strings.TrimPrefix(value, `'`)
			value = strings.TrimPrefix(value, `"`)
			value = strings.TrimSuffix(value, `'`)
			value = strings.TrimSuffix(value, `"`)
		}
	}

	// Expand anything else that could be escaped.
	value = strings.Replace(value, `\"`, `"`, -1)
	value = strings.Replace(value, `\$`, `$`, -1)
	value = strings.Replace(value, `\\`, `\`, -1)
	value = strings.Replace(value, "\\`", "`", -1)

	return value
}

// Obtain system's linux distribution in the passed rootfs.
func GetDistroPath(rootfs string) (string, error) {

	var (
		data []byte
		err  error
	)

	// As per os-release(5) man page both of the following paths should be taken
	// into account to find 'os-release' file.
	var osRelPaths = []string{
		filepath.Join(rootfs, "/etc/os-release"),
		filepath.Join(rootfs, "/usr/lib/os-release"),
	}

	for _, file := range osRelPaths {
		data, err = afero.ReadFile(appFs, file)
		if err != nil {
			continue
		}

		lines := strings.Split(string(data), "\n")

		// Iterate through os-release lines looking for 'ID' content.
		for _, line := range lines {
			distro := parseLineDistroId(line)
			if distro != "" {
				return distro, nil
			}
		}
	}

	return "", err
}

// GetKernelRelease returns the kernel release (e.g., "4.18")
func GetKernelRelease() (string, error) {

	var utsname unix.Utsname

	if err := unix.Uname(&utsname); err != nil {
		return "", fmt.Errorf("uname: %v", err)
	}

	n := bytes.IndexByte(utsname.Release[:], 0)

	return string(utsname.Release[:n]), nil
}

// Compares the given kernel version versus the current kernel version. Returns
// 0 if versions are equal, 1 if the current kernel has higher version than the
// given one, -1 otherwise.
func KernelCurrentVersionCmp(k1Major, k1Minor int) (int, error) {

	rel, err := GetKernelRelease()
	if err != nil {
		return 0, err
	}

	splits := strings.SplitN(rel, ".", -1)
	if len(splits) < 2 {
		return 0, fmt.Errorf("failed to parse kernel release %v", rel)
	}

	k2Major, err := strconv.Atoi(splits[0])
	if err != nil {
		return 0, fmt.Errorf("failed to parse kernel release %v", rel)
	}

	k2Minor, err := strconv.Atoi(splits[1])
	if err != nil {
		return 0, fmt.Errorf("failed to parse kernel release %v", rel)
	}

	if k2Major > k1Major {
		return 1, nil
	} else if k2Major == k1Major {
		if k2Minor > k1Minor {
			return 1, nil
		} else if k2Minor == k1Minor {
			return 0, nil
		}
	}

	return -1, nil
}

// Parses the kernel release string (obtained from GetKernelRelease()) and returns
// the major and minor numbers.
func ParseKernelRelease(rel string) (int, int, error) {
	var (
		major, minor int
		err          error
	)

	splits := strings.SplitN(rel, ".", -1)
	if len(splits) < 2 {
		return -1, -1, fmt.Errorf("failed to parse kernel release %v", rel)
	}

	major, err = strconv.Atoi(splits[0])
	if err != nil {
		return -1, -1, fmt.Errorf("failed to parse kernel release %v", rel)
	}

	minor, err = strconv.Atoi(splits[1])
	if err != nil {
		return -1, -1, fmt.Errorf("failed to parse kernel release %v", rel)
	}

	return major, minor, nil
}

// Obtain location of kernel-headers for a given linux distro.
func GetLinuxHeaderPath(distro string) (string, error) {

	var path string

	kernelRel, err := GetKernelRelease()
	if err != nil {
		return "", err
	}

	if distro == "redhat" || distro == "centos" || distro == "rocky" || distro == "almalinux" || distro == "fedora" || distro == "amzn" {
		path = filepath.Join("/usr/src/kernels", kernelRel)
	} else if distro == "arch" || distro == "flatcar" {
		path = filepath.Join("/lib/modules", kernelRel, "build")
	} else {
		// All other distros appear to be following the "/usr/src/linux-headers-rel"
		// naming convention.
		kernelHdr := "linux-headers-" + kernelRel
		path = filepath.Join("/usr/src", kernelHdr)
	}

	return path, nil
}

// KernelModSupported returns nil if the given module is loaded in the kernel.
func KernelModSupported(mod string) (bool, error) {

	// Load the module
	exec.Command("modprobe", mod).Run()

	// Check if the module is in the kernel
	filename := "/proc/modules"

	f, err := os.Open(filename)
	if err != nil {
		// A kernel built without module support (no CONFIG_MODULES) has no
		// /proc/modules at all; that means no module is loaded, not an error.
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	defer f.Close()

	s := bufio.NewScanner(f)
	for s.Scan() {
		if strings.Contains(s.Text(), mod) {
			return true, nil
		}
	}
	if err := s.Err(); err != nil {
		return false, fmt.Errorf("failed to read %s: %s", filename, err)
	}

	return false, nil
}

// CreateUsernsProcess forks the current process into a new Linux
// user-namespace, using the given the ID mapping (common to both uid and
// gid). Returns the pid of the new process and a "kill" function (so that the
// caller can kill the child when desired). The new process executes the given
// function.
//
// NOTE: adapted from github.com/containers/storage/drivers/overlay
func CreateUsernsProcess(idMap *specs.LinuxIDMapping, execFunc func(), cwd string, newMountNs bool, newIpcNs bool) (int, func(), error) {

	currCwd, err := os.Getwd()
	if err != nil {
		return 0, nil, err
	}

	if err := os.Chdir(cwd); err != nil {
		return 0, nil, err
	}
	defer os.Chdir(currCwd)

	flags := unix.CLONE_NEWUSER | uintptr(unix.SIGCHLD)
	if newMountNs {
		flags = flags | unix.CLONE_NEWNS
	}
	if newIpcNs {
		flags = flags | unix.CLONE_NEWIPC
	}

	pid, _, err2 := syscall.Syscall6(uintptr(unix.SYS_CLONE), flags, 0, 0, 0, 0, 0)
	if err2 != 0 {
		return -1, nil, err2
	}

	if pid == 0 {
		// We are in the child; if our parent dies, ask the kernel to kill us
		unix.Prctl(unix.PR_SET_PDEATHSIG, uintptr(unix.SIGKILL), 0, 0, 0)

		// Wait for the parent to do the user-ns uid & gid mappings (and timeout in 3 secs)
		readIDMapFile := func(fname string) (*specs.LinuxIDMapping, error) {
			data, err := os.ReadFile(fname)
			if err != nil {
				return nil, err
			}
			fields := strings.Fields(string(data))
			if len(fields) < 3 {
				return nil, errors.New("invalid mapping")
			}
			containerID, _ := strconv.Atoi(fields[0])
			hostID, _ := strconv.Atoi(fields[1])
			size, _ := strconv.Atoi(fields[2])

			return &specs.LinuxIDMapping{
				ContainerID: uint32(containerID),
				HostID:      uint32(hostID),
				Size:        uint32(size),
			}, nil
		}

		mapFiles := []string{"uid_map", "gid_map"}
		foundMapping := false

		for _, f := range mapFiles {
			for i := 0; i < 30; i++ {
				m, err := readIDMapFile(fmt.Sprintf("/proc/self/%s", f))
				if err != nil {
					continue
				}
				if m.ContainerID == idMap.ContainerID &&
					m.HostID == idMap.HostID &&
					m.Size == idMap.Size {
					foundMapping = true
					break
				}
				time.Sleep(100 * time.Millisecond)
			}
			if !foundMapping {
				os.Exit(1)
			}
		}

		// Now execute the function we were given
		execFunc()
	}

	childKillFunc := func() {
		unix.Kill(int(pid), unix.SIGKILL)
	}

	// Write the user-ns mappings (the child is waiting for them)
	writeMapping := func(fname string, idmap *specs.LinuxIDMapping) error {
		mapping := fmt.Sprintf("%d %d %d\n", idmap.ContainerID, idmap.HostID, idmap.Size)
		return os.WriteFile(fmt.Sprintf("/proc/%d/%s", pid, fname), []byte(mapping), 0600)
	}

	if err := writeMapping("uid_map", idMap); err != nil {
		childKillFunc()
		return -1, nil, err
	}

	if err := writeMapping("gid_map", idMap); err != nil {
		childKillFunc()
		return -1, nil, err
	}

	return int(pid), childKillFunc, nil
}

func BinfmtMiscNamespacingSupported() (bool, error) {

	// Kernel support for binfmt_misc namespacing appeared in kernel 6.7
	// via commit "21ca59b365c0 binfmt_misc: enable sandboxed mounts".
	cmp, err := KernelCurrentVersionCmp(6, 7)
	if err != nil {
		return false, err
	}

	return cmp >= 0, nil
}

// shmSysctlCheckTimeout bounds how long ShmSysctlUserNamespaced() waits for
// the check child process to exit. It is deliberately kept below systemd's
// TimeoutStartSec for sysbox-fs (10s) so that a stuck child turns into a
// safe fallback instead of getting the whole daemon killed at startup
// (nestybox/sysbox#1047).
const shmSysctlCheckTimeout = 5 * time.Second

// shmSysctlCheckIDMap is the uid/gid mapping of the user-ns the check child
// process runs in.
var shmSysctlCheckIDMap = &specs.LinuxIDMapping{
	ContainerID: 0,
	HostID:      uint32(165536),
	Size:        65536,
}

// ShmSysctlUserNamespaced checks if /proc/sys/kernel/shm* sysctls can be
// written to from within a user-ns empirically (by running an experiment).
// Support for such namespacing was added in upstream kernel 6.9 (commit
// 50ec499b9a43) but other distros (e.g., Ubuntu) may have backported to earlier
// versions so just checking for the kernel version is not sufficient.
//
// The experiment runs in a child process created with a raw clone into a new
// user/mount/ipc namespace. The child must use raw syscalls only (no Go
// runtime or allocator calls): after a fork without exec in a multi-threaded
// process only the forking thread exists in the child, so if another thread
// held a runtime or allocator lock at clone time, the child could block
// forever and hang sysbox-fs at startup until systemd killed it
// (nestybox/sysbox#1047). The parent additionally bounds how long it waits
// for the child, so that even a stuck child turns into an error (and the
// caller's safe fallback) instead of a hang.
//
// Note that the child cannot be a re-exec'd process (e.g. via
// /proc/self/exe): a process that execve()s into a user-ns whose uid/gid
// mappings haven't been written yet loses all of its capabilities (the
// kernel's execve capability rules key off make_kuid(ns, 0), which is invalid
// without mappings), and the capabilities don't come back when the parent
// writes the mappings afterwards. The check child therefore has to be the
// raw-clone child that becomes root in the user-ns itself (setresuid) before
// opening the sysctls.
func ShmSysctlUserNamespaced() (bool, error) {
	logrus.Debugf("Running /proc/sys/kernel/shm* sysctl namespacing check on host.")

	// Pipe the parent uses to signal the child that the user-ns uid/gid
	// mappings have been written.
	var pipeFds [2]int
	if err := unix.Pipe2(pipeFds[:], unix.O_CLOEXEC); err != nil {
		return false, err
	}

	// Fork the child into a new user-ns, mount ns and ipc ns. This mirrors
	// CreateUsernsProcess(), except that the child below must not make any
	// Go runtime or allocator calls (see the function doc comment).
	flags := unix.CLONE_NEWUSER | uintptr(unix.SIGCHLD)
	flags = flags | unix.CLONE_NEWNS | unix.CLONE_NEWIPC

	pid, _, cerr := syscall.Syscall6(uintptr(unix.SYS_CLONE), flags, 0, 0, 0, 0, 0)
	if cerr != 0 {
		unix.Close(pipeFds[0])
		unix.Close(pipeFds[1])
		return false, cerr
	}

	if pid == 0 {
		// We are the child: raw syscalls only from here on. Exit status:
		// 0 = the sysctls are writeable from the user-ns, 2 = they are
		// not, 1 = the check couldn't run.
		unix.Prctl(unix.PR_SET_PDEATHSIG, uintptr(unix.SIGKILL), 0, 0, 0)
		unix.Close(pipeFds[1])

		// Block until the parent signals that the mappings are in place.
		var note [1]byte
		for {
			_, rerr := unix.Read(pipeFds[0], note[:])
			if rerr == nil {
				break
			}
			if rerr != syscall.EINTR {
				unix.Exit(1)
			}
		}
		unix.Close(pipeFds[0])

		// Make ourselves root within the user ns. On kernels with
		// namespaced shm sysctls (>= 6.9) the sysctl files are owned by
		// the user-ns root, on older kernels by the global root, so only
		// the user-ns root can tell the two cases apart.
		//
		// Use the raw syscalls from golang.org/x/sys/unix: the cgo-based
		// wrappers (e.g., gopkg.in/hlandau/service.v1/daemon/setuid) may
		// take a libc/runtime lock held by another thread at clone time,
		// which is exactly the hang this fork-without-exec child must
		// avoid (nestybox/sysbox#1047).
		if unix.Setresuid(0, 0, 0) != nil {
			unix.Exit(1)
		}
		if unix.Setresgid(0, 0, 0) != nil {
			unix.Exit(1)
		}

		// Try opening the /proc/sys/kernel/shm* files for read-write
		// access; failure to do so means the sysctl is not accesible
		// from a user-ns.
		sysctls := [...]string{
			"/proc/sys/kernel/shmmni",
			"/proc/sys/kernel/shmmax",
			"/proc/sys/kernel/shmall",
		}
		for _, sysctl := range sysctls {
			fd, oerr := unix.Open(sysctl, unix.O_RDWR, 0)
			if oerr != nil {
				unix.Exit(2)
			}
			unix.Close(fd)
		}

		unix.Exit(0)
	}

	// We are the parent.
	childPid := int(pid)
	logrus.Debugf("- shm ns check: spawning child process (%d) into user-ns and ipc ns", childPid)

	childKill := func() {
		unix.Kill(childPid, unix.SIGKILL)
		// Reap non-blocking: a blocking Wait4 here would hang if the
		// child is stuck in D-state (which is what this bounded wait is
		// meant to survive). A zombie left behind is harmless and gets
		// reparented once the stuck child unwinds.
		var wstatus syscall.WaitStatus
		syscall.Wait4(childPid, &wstatus, syscall.WNOHANG, nil)
	}

	// Write the user-ns mappings (the child is waiting for them).
	writeMapping := func(fname string) error {
		mapping := fmt.Sprintf("%d %d %d\n",
			shmSysctlCheckIDMap.ContainerID,
			shmSysctlCheckIDMap.HostID,
			shmSysctlCheckIDMap.Size)
		return os.WriteFile(fmt.Sprintf("/proc/%d/%s", childPid, fname), []byte(mapping), 0600)
	}

	if err := writeMapping("uid_map"); err != nil {
		childKill()
		unix.Close(pipeFds[0])
		unix.Close(pipeFds[1])
		return false, err
	}

	if err := writeMapping("gid_map"); err != nil {
		childKill()
		unix.Close(pipeFds[0])
		unix.Close(pipeFds[1])
		return false, err
	}

	// Signal the child that the mappings are in place.
	unix.Close(pipeFds[0])
	unix.Write(pipeFds[1], []byte{1})
	unix.Close(pipeFds[1])

	// Wait for the child process to exit, bounding the wait so that a
	// stuck child can't hang the caller.
	deadline := time.Now().Add(shmSysctlCheckTimeout)
	for {
		var wstatus syscall.WaitStatus
		waitedPid, err := syscall.Wait4(childPid, &wstatus, unix.WNOHANG, nil)

		if err == nil && waitedPid == childPid {
			if !wstatus.Exited() {
				logrus.Debugf("- shm ns check: child process (%d) did not exit normally", childPid)
				return false, fmt.Errorf("shm sysctl namespacing check child did not exit normally")
			}

			switch exitStatus := wstatus.ExitStatus(); exitStatus {
			case 0:
				logrus.Debugf("- shm ns check: passed")
				return true, nil
			case 2:
				// The sysctls are not writeable from the user-ns: the
				// host doesn't support namespaced shm sysctls.
				logrus.Debugf("- shm ns check: child process failed (exit status = %d)", exitStatus)
				return false, nil
			default:
				// The check couldn't run in the child.
				return false, fmt.Errorf("shm sysctl namespacing check child failed (exit status = %d)", exitStatus)
			}
		}

		if err != nil && err == syscall.ECHILD {
			// The child is ours; ECHILD means it was already reaped or
			// is no longer our child. There is nothing left to wait for:
			// bail out instead of spinning until the timeout.
			return false, fmt.Errorf("shm sysctl namespacing check child (%d) is no longer waitable: %w", childPid, err)
		}

		if err != nil {
			childKill()
			return false, err
		}

		if time.Now().After(deadline) {
			childKill()
			return false, fmt.Errorf("shm sysctl namespacing check timed out after %s", shmSysctlCheckTimeout)
		}

		time.Sleep(100 * time.Millisecond)
	}
}
