//
// Copyright 2019-2027 Nestybox, Inc.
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
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// procFSRoot is the procfs mount used to resolve runtime namespace pids.
const procFSRoot = "/proc"

// ResolveNsPath translates the pid embedded in a namespace path reported by
// sysbox-runc (e.g. /proc/2591/ns/net) into the host pid namespace.
//
// On a regular host the pid in the path is already a host pid and the path is
// returned unchanged. However, with Talos v1.15 workload isolation (sandboxd)
// the entire k8s stack -- including containerd, the shim and sysbox-runc -- runs
// inside a nested pid namespace, while the sysbox daemons (sysbox-mgr,
// sysbox-fs) run in the host pid namespace. A path reported by sysbox-runc then
// carries a sandbox-relative pid that means nothing to a host-namespace daemon:
// stat()-ing it there fails with ENOENT, or -- worse -- silently resolves to an
// unrelated host process that happens to carry the same pid number.
//
// The translation scans the host procfs for the process whose NSpid chain (see
// proc(5)) contains the reported pid at a nested level; that process owns the
// namespace, and its host-level pid replaces the reported one in the returned
// path. The shallowest nested level wins: the reported pid is the owner's pid in
// the runtime's pid namespace, which is the shallowest namespace the owner is
// visible from, and pids are unique within a namespace so that level identifies
// a single owner.
//
// If no nested-level match is found the reported pid is assumed to already be a
// host pid (the regular-host case) and is validated to exist in the host pid
// namespace. Empty paths are returned unchanged, as are paths that are not of
// the form /proc/<pid>/ns/<type>. An unresolvable pid is reported as an error so
// that the caller fails closed instead of operating on a wrong process.
//
// This mirrors the NSpid-chain approach of the sysbox-fs CRI nested-pidns
// init-pid fix (sysbox-fs/ipc/hostpid.go). Unlike that resolver, no start-time
// disambiguation is needed here: the reported pid is matched at the runtime
// namespace's level, where pids are unique, rather than searched for across all
// nested levels.
func ResolveNsPath(nsPath string) (string, error) {
	return ResolveNsPathAt(procFSRoot, nsPath)
}

// ResolveNsPathAt is ResolveNsPath with an explicit procfs root; it exists so
// the resolver can be unit-tested against a synthetic procfs tree.
func ResolveNsPathAt(procRoot string, nsPath string) (string, error) {
	if nsPath == "" {
		return "", nil
	}

	pid, nsType, ok := parseProcNsPath(nsPath)
	if !ok {
		// Not a /proc/<pid>/ns/<type> path (e.g. an fd or abstract reference):
		// there is no pid to translate, so hand the path back untouched.
		return nsPath, nil
	}

	hostPid, err := resolveRuntimePidAt(procRoot, pid)
	if err != nil {
		return "", fmt.Errorf("unable to resolve runtime pid %d in %s: %v", pid, nsPath, err)
	}

	if hostPid == pid {
		return nsPath, nil
	}

	return fmt.Sprintf("/proc/%d/ns/%s", hostPid, nsType), nil
}

// parseProcNsPath splits a /proc/<pid>/ns/<type> path into its pid and the
// namespace type. It reports ok == false for any other path.
func parseProcNsPath(nsPath string) (uint32, string, bool) {
	const prefix = "/proc/"
	const mid = "/ns/"

	if !strings.HasPrefix(nsPath, prefix) {
		return 0, "", false
	}

	rest := nsPath[len(prefix):]

	i := strings.Index(rest, mid)
	if i <= 0 {
		return 0, "", false
	}

	pidStr := rest[:i]
	nsType := rest[i+len(mid):]

	// Reject trailing path elements (e.g. /proc/<pid>/ns/net/foo): only the
	// canonical /proc/<pid>/ns/<type> form carries a single resolvable pid.
	if nsType == "" || strings.Contains(nsType, "/") {
		return 0, "", false
	}

	pid, err := strconv.ParseUint(pidStr, 10, 32)
	if err != nil {
		return 0, "", false
	}

	return uint32(pid), nsType, true
}

// runtimePidCandidate is a host process that could own the namespace referenced
// by a runtime (nested-ns) pid, along with the NSpid chain level at which the
// reported pid was found.
type runtimePidCandidate struct {
	pid   uint32
	level int
}

// resolveRuntimePidAt translates a pid relative to a nested (runtime) pid
// namespace into the equivalent pid in the procfs's (host) pid namespace.
func resolveRuntimePidAt(procRoot string, runtimePid uint32) (uint32, error) {
	candidates, err := runtimePidCandidates(procRoot, runtimePid)
	if err != nil {
		return 0, err
	}

	if len(candidates) == 0 {
		// No nested-level match: assume the reported pid is already a host pid,
		// but validate that it exists before using it.
		if _, err := os.Stat(filepath.Join(procRoot, strconv.FormatUint(uint64(runtimePid), 10))); err != nil {
			if os.IsNotExist(err) {
				return 0, fmt.Errorf("runtime pid %d not found in host pid namespace", runtimePid)
			}
			return 0, fmt.Errorf("error validating runtime pid %d: %v", runtimePid, err)
		}

		return runtimePid, nil
	}

	// Pick the candidate whose NSpid chain places the reported pid at the
	// shallowest nested level: that is the runtime namespace the reported pid
	// belongs to. Deeper-level matches would be coincidental pid collisions in
	// unrelated nested namespaces.
	best := candidates[0]
	for _, c := range candidates[1:] {
		if c.level < best.level {
			best = c
		}
	}

	// Pids are unique within a namespace, so two host processes cannot both
	// carry the reported pid at the same chain level. Guard anyway and fail
	// closed rather than guess.
	for _, c := range candidates[1:] {
		if c.level == best.level && c.pid != best.pid {
			return 0, fmt.Errorf("runtime pid %d matches multiple host processes at ns level %d: refusing to guess",
				runtimePid, best.level)
		}
	}

	return best.pid, nil
}

// runtimePidCandidates scans procRoot for processes whose NSpid chain contains
// runtimePid at a nested level, recording the shallowest level at which it
// appears for each such process.
func runtimePidCandidates(procRoot string, runtimePid uint32) ([]runtimePidCandidate, error) {
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return nil, fmt.Errorf("error reading %s: %v", procRoot, err)
	}

	var candidates []runtimePidCandidate

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		hostPid, err := strconv.ParseUint(entry.Name(), 10, 32)
		if err != nil {
			continue
		}

		level, ok := chainContainsPid(procRoot, hostPid, runtimePid)
		if !ok {
			continue
		}

		candidates = append(candidates, runtimePidCandidate{pid: uint32(hostPid), level: level})
	}

	return candidates, nil
}

// chainContainsPid reports the shallowest nested level (chain index >= 1) of the
// process's NSpid chain at which pid appears, or ok == false if the process has
// no readable NSpid chain or the chain does not contain pid at a nested level.
func chainContainsPid(procRoot string, hostPid uint64, pid uint32) (int, bool) {
	status, err := os.ReadFile(filepath.Join(procRoot, strconv.FormatUint(hostPid, 10), "status"))
	if err != nil {
		// Process gone (or unreadable): cannot be a candidate.
		return 0, false
	}

	chain, ok := parseNSpidChain(status)
	if !ok {
		return 0, false
	}

	for i := 1; i < len(chain); i++ {
		if uint32(chain[i]) == pid {
			return i, true
		}
	}

	return 0, false
}

// parseNSpidChain extracts the NSpid chain from /proc/<pid>/status data. The
// chain holds the process's pid in each pid namespace it belongs to, from the
// procfs's namespace down to the process's own (innermost) namespace.
func parseNSpidChain(status []byte) ([]int64, bool) {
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