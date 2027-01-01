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

package ipc

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

// procFSRoot is the procfs mount used to resolve container init pids.
const procFSRoot = "/proc"

// resolveHostInitPid translates an init pid reported by sysbox-runc into the
// equivalent pid in the host (initial) pid namespace.
//
// On a regular host, sysbox-runc and its container's init process live in the
// same pid namespace as sysbox-fs, so the reported pid needs no translation.
// However, with Talos v1.15 workload isolation (sandboxd), the entire k8s
// stack -- including containerd, the shim and sysbox-runc -- runs inside a
// nested pid namespace, while sysbox-fs runs in the host pid namespace. The
// pid reported by sysbox-runc is then relative to the sandbox pid namespace
// and meaningless to sysbox-fs.
//
// The translation works as follows: the container's init process is pid 1 of
// its own (innermost) pid namespace, so as seen from the host pid namespace
// its NSpid chain (see proc(5)) reads [hostPid, sandboxPid, 1]. We scan the
// host procfs for the process whose NSpid chain contains the reported pid at
// a nested level; that process is the container's init, and its host-level
// pid is the value sysbox-fs needs.
//
// To rule out false matches, the candidate must additionally match the init
// process's start time (field 22 of /proc/<pid>/stat, in clock ticks since
// boot), which sysbox-runc reports alongside the pid. The start time is a
// property of the task and is invariant across pid namespaces.
//
// If no process matches, the reported pid is assumed to already be a host
// pid (the regular-host case). In that case it is validated: it must exist
// in the host pid namespace, and, when a start time was reported, it must
// match the reported one. Any inconsistency is treated as an error so that
// registration fails closed rather than operating on a wrong process.
func resolveHostInitPid(initPid uint32, initStartTime int64) (uint32, error) {
	return resolveHostInitPidAt(procFSRoot, initPid, initStartTime)
}

func resolveHostInitPidAt(procRoot string, initPid uint32, initStartTime int64) (uint32, error) {
	candidates, err := initPidCandidates(procRoot, initPid, initStartTime)
	if err != nil {
		return 0, err
	}

	switch len(candidates) {
	case 1:
		return candidates[0], nil

	case 0:
		// No nested-namespace match: assume the reported pid is already a
		// host pid, but validate it before using it.
		return verifyHostInitPid(procRoot, initPid, initStartTime)

	default:
		return 0, fmt.Errorf("init pid %d matches multiple host processes %v: refusing to guess",
			initPid, candidates)
	}
}

// initPidCandidates scans procRoot for processes that could be the container
// init identified by the reported (possibly nested-namespace) initPid.
func initPidCandidates(procRoot string, initPid uint32, initStartTime int64) ([]uint32, error) {
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return nil, fmt.Errorf("error reading %s: %v", procRoot, err)
	}

	var candidates []uint32

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		pid, err := strconv.ParseUint(entry.Name(), 10, 32)
		if err != nil {
			continue
		}

		if !procMatchesInitPid(procRoot, pid, initPid, initStartTime) {
			continue
		}

		candidates = append(candidates, uint32(pid))
	}

	return candidates, nil
}

// procMatchesInitPid reports whether the process pid could be the container
// init identified by the reported initPid/initStartTime.
func procMatchesInitPid(procRoot string, pid uint64, initPid uint32, initStartTime int64) bool {
	status, err := os.ReadFile(filepath.Join(procRoot, strconv.FormatUint(pid, 10), "status"))
	if err != nil {
		// Process gone (or unreadable): cannot be our candidate.
		return false
	}

	chain, ok := parseNSpid(status)
	if !ok {
		return false
	}

	if !chainMatchesInitPid(chain, initPid, initStartTime) {
		return false
	}

	if initStartTime != 0 {
		startTime, err := procStartTime(procRoot, pid)
		if err != nil {
			return false
		}
		if int64(startTime) != initStartTime {
			return false
		}
	}

	return true
}

// chainMatchesInitPid checks an NSpid chain (proc(5)) against the reported
// init pid. Chain element 0 is the pid in the procfs's (host) pid namespace;
// the reported pid -- when it comes from a nested namespace -- must appear at
// a nested level (element >= 1).
func chainMatchesInitPid(chain []int64, initPid uint32, initStartTime int64) bool {
	if len(chain) < 2 {
		return false
	}

	if initStartTime == 0 {
		// No start time to verify: apply the conservative container-init
		// signature -- the process must be an init (last NSpid element is
		// 1) and the reported pid must appear at an intermediate level.
		if chain[len(chain)-1] != 1 {
			return false
		}
		for _, v := range chain[1 : len(chain)-1] {
			if uint32(v) == initPid {
				return true
			}
		}
		return false
	}

	// Start time will be verified separately, so accept the reported pid at
	// any nested level. This also covers containers that share the runtime's
	// pid namespace (e.g., hostPID pods), whose init is not an init itself.
	for _, v := range chain[1:] {
		if uint32(v) == initPid {
			return true
		}
	}

	return false
}

// verifyHostInitPid validates that initPid is a plausible host pid for the
// container init, for the (regular-host) case where no nested-namespace
// match was found.
func verifyHostInitPid(procRoot string, initPid uint32, initStartTime int64) (uint32, error) {
	startTime, err := procStartTime(procRoot, uint64(initPid))
	if err != nil {
		if os.IsNotExist(err) {
			return 0, fmt.Errorf("init pid %d not found in host pid namespace", initPid)
		}
		return 0, fmt.Errorf("error reading init pid %d: %v", initPid, err)
	}

	if initStartTime != 0 && int64(startTime) != initStartTime {
		return 0, fmt.Errorf(
			"init pid %d start time (%d) does not match reported start time (%d): "+
				"the reported pid does not belong to the container's init process",
			initPid, startTime, initStartTime)
	}

	return initPid, nil
}

// procStartTime returns the process's start time in clock ticks since boot
// (field 22 of /proc/<pid>/stat).
func procStartTime(procRoot string, pid uint64) (uint64, error) {
	data, err := os.ReadFile(filepath.Join(procRoot, strconv.FormatUint(pid, 10), "stat"))
	if err != nil {
		return 0, err
	}

	return parseStatStartTime(data)
}

// parseStatStartTime parses field 22 (starttime) of /proc/<pid>/stat data.
func parseStatStartTime(data []byte) (uint64, error) {
	// Field 2 (comm) may contain spaces and parentheses, so locate the last
	// closing parenthesis and parse the fields that follow it. Field 3
	// (state) is the first field after ") "; field N (N >= 3) is then at
	// index N-3 of the remaining fields.
	i := bytes.LastIndexByte(data, ')')
	if i < 0 || i >= len(data)-1 {
		return 0, fmt.Errorf("invalid stat data: malformed comm field")
	}

	fields := bytes.Fields(data[i+2:])
	if len(fields) < 22-3+1 {
		return 0, fmt.Errorf("invalid stat data: too few fields")
	}

	startTime, err := strconv.ParseUint(string(fields[22-3]), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid stat data: malformed start time: %v", err)
	}

	return startTime, nil
}

// parseNSpid extracts the NSpid chain from /proc/<pid>/status data. The
// chain holds the process's pid in each pid namespace it belongs to, from
// the procfs's namespace down to the process's own (innermost) namespace.
func parseNSpid(status []byte) ([]int64, bool) {
	for _, line := range bytes.Split(status, []byte("\n")) {
		if !bytes.HasPrefix(line, []byte("NSpid:")) {
			continue
		}

		var chain []int64

		for _, field := range bytes.Fields(line[len("NSpid:"):]) {
			v, err := strconv.ParseInt(string(field), 10, 64)
			if err != nil {
				return nil, false
			}
			chain = append(chain, v)
		}

		return chain, len(chain) > 0
	}

	return nil, false
}
