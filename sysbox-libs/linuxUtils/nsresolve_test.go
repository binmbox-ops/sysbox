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
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// nsFakeProc builds a synthetic procfs tree for resolver unit-tests.
type nsFakeProc struct {
	root string
}

func newNsFakeProc(t *testing.T) *nsFakeProc {
	t.Helper()
	return &nsFakeProc{root: t.TempDir()}
}

// addProc creates a process entry with the given NSpid chain.
func (fp *nsFakeProc) addProc(t *testing.T, pid int, nspid []int, comm string) {
	t.Helper()

	dir := filepath.Join(fp.root, strconv.Itoa(pid))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}

	var ns strings.Builder
	for _, v := range nspid {
		fmt.Fprintf(&ns, "\t%d", v)
	}
	status := fmt.Sprintf("Name:\t%s\nState:\tS\nTgid:\t%d\nPid:\t%d\nNSpid:%s\n",
		comm, pid, pid, ns.String())
	if err := os.WriteFile(filepath.Join(dir, "status"), []byte(status), 0o644); err != nil {
		t.Fatalf("write status: %v", err)
	}
}

func TestParseProcNsPath(t *testing.T) {
	tests := []struct {
		name   string
		path   string
		wantPi uint32
		wantTy string
		wantOk bool
	}{
		{name: "net", path: "/proc/2591/ns/net", wantPi: 2591, wantTy: "net", wantOk: true},
		{name: "user", path: "/proc/42/ns/user", wantPi: 42, wantTy: "user", wantOk: true},
		{name: "empty", path: "", wantOk: false},
		{name: "not proc", path: "/sys/fs/cgroup/x", wantOk: false},
		{name: "no ns element", path: "/proc/2591/status", wantOk: false},
		{name: "trailing element", path: "/proc/2591/ns/net/foo", wantOk: false},
		{name: "non numeric pid", path: "/proc/self/ns/net", wantOk: false},
		{name: "empty pid", path: "/proc//ns/net", wantOk: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pid, ty, ok := parseProcNsPath(tt.path)
			if ok != tt.wantOk {
				t.Fatalf("parseProcNsPath(%q) ok = %v, want %v", tt.path, ok, tt.wantOk)
			}
			if ok && (pid != tt.wantPi || ty != tt.wantTy) {
				t.Errorf("parseProcNsPath(%q) = (%d, %q), want (%d, %q)",
					tt.path, pid, ty, tt.wantPi, tt.wantTy)
			}
		})
	}
}

func TestResolveNsPathAt(t *testing.T) {
	tests := []struct {
		name    string
		setup   func(t *testing.T, fp *nsFakeProc)
		nsPath  string
		want    string
		wantErr bool
	}{
		{
			name:   "empty path is a no-op",
			setup:  func(t *testing.T, fp *nsFakeProc) {},
			nsPath: "",
			want:   "",
		},
		{
			// Regular host: the pid in the path is already a host pid; the
			// resolver must validate it and leave the path unchanged.
			name: "regular host, pid already a host pid",
			setup: func(t *testing.T, fp *nsFakeProc) {
				fp.addProc(t, 1234, []int{1234}, "container-init")
			},
			nsPath: "/proc/1234/ns/net",
			want:   "/proc/1234/ns/net",
		},
		{
			// Sandboxed runtime (Talos sandboxd): the reported pid 300 is
			// relative to the sandbox pid namespace; the netns owner's host pid
			// is 9000.
			name: "nested pid namespace",
			setup: func(t *testing.T, fp *nsFakeProc) {
				fp.addProc(t, 9000, []int{9000, 300, 1}, "container-init")
			},
			nsPath: "/proc/300/ns/net",
			want:   "/proc/9000/ns/net",
		},
		{
			// A host process carrying the same pid number (here a kernel
			// thread, host pid 300) must NOT be picked: only the process whose
			// NSpid chain contains 300 at a nested level owns the namespace.
			name: "nested ns with host pid collision",
			setup: func(t *testing.T, fp *nsFakeProc) {
				fp.addProc(t, 9000, []int{9000, 300, 1}, "container-init")
				fp.addProc(t, 300, []int{300}, "kworker")
			},
			nsPath: "/proc/300/ns/net",
			want:   "/proc/9000/ns/net",
		},
		{
			// Container sharing the runtime's pid namespace: the owner is not
			// an init itself (2-level chain), but the reported pid still sits
			// at the runtime namespace's level.
			name: "non-init owner (shared runtime pid ns)",
			setup: func(t *testing.T, fp *nsFakeProc) {
				fp.addProc(t, 7000, []int{7000, 300}, "container-init")
			},
			nsPath: "/proc/300/ns/net",
			want:   "/proc/7000/ns/net",
		},
		{
			// The shallowest nested level wins: a deeper-level coincidence
			// (pid 300 at chain level 2 of an unrelated process) must not
			// override the real owner found at level 1.
			name: "shallowest level wins over deeper coincidence",
			setup: func(t *testing.T, fp *nsFakeProc) {
				fp.addProc(t, 9000, []int{9000, 300, 1}, "container-init")
				fp.addProc(t, 5000, []int{5000, 777, 300}, "some-process")
			},
			nsPath: "/proc/300/ns/net",
			want:   "/proc/9000/ns/net",
		},
		{
			// Unresolvable pid: no nested match and not a host pid either.
			// Must fail closed rather than hand back a foreign path.
			name:    "unresolvable pid fails closed",
			setup:   func(t *testing.T, fp *nsFakeProc) {},
			nsPath:  "/proc/9999/ns/net",
			wantErr: true,
		},
		{
			// A non /proc/<pid>/ns/<type> path carries no resolvable pid and is
			// returned untouched.
			name:   "non-ns path returned untouched",
			setup:  func(t *testing.T, fp *nsFakeProc) {},
			nsPath: "/run/netns/custom",
			want:   "/run/netns/custom",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fp := newNsFakeProc(t)
			tt.setup(t, fp)

			got, err := ResolveNsPathAt(fp.root, tt.nsPath)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ResolveNsPathAt(%q) error = %v, wantErr %v", tt.nsPath, err, tt.wantErr)
			}
			if !tt.wantErr && got != tt.want {
				t.Errorf("ResolveNsPathAt(%q) = %q, want %q", tt.nsPath, got, tt.want)
			}
		})
	}
}

func TestParseNSpidChain(t *testing.T) {
	tests := []struct {
		name   string
		status string
		want   []int64
		wantOK bool
	}{
		{
			name:   "host and nested levels",
			status: "Name:\tcontainerd\nNSpid:\t749\t8\nState:\tS\n",
			want:   []int64{749, 8},
			wantOK: true,
		},
		{
			name:   "single level",
			status: "Name:\tinit\nNSpid:\t1\n",
			want:   []int64{1},
			wantOK: true,
		},
		{
			name:   "missing NSpid",
			status: "Name:\tinit\nState:\tS\n",
			wantOK: false,
		},
		{
			name:   "malformed value",
			status: "NSpid:\tabs\n",
			wantOK: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := parseNSpidChain([]byte(tt.status))
			if ok != tt.wantOK {
				t.Fatalf("parseNSpidChain() ok = %v, want %v", ok, tt.wantOK)
			}
			if ok && fmt.Sprint(got) != fmt.Sprint(tt.want) {
				t.Errorf("parseNSpidChain() = %v, want %v", got, tt.want)
			}
		})
	}
}