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
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// fakeProc builds a synthetic procfs tree for resolver unit-tests.
type fakeProc struct {
	root string
}

func newFakeProc(t *testing.T) *fakeProc {
	t.Helper()
	return &fakeProc{root: t.TempDir()}
}

// addProc creates a process entry with the given NSpid chain and start time.
func (fp *fakeProc) addProc(t *testing.T, pid int, nspid []int, startTime uint64, comm string) {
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

	// /proc/<pid>/stat layout: fields 1 (pid) and 2 (comm) come first; the
	// start time is field 22, i.e. index 19 of the fields following ") ".
	after := []string{"S", "1"}
	for i := 2; i < 19; i++ {
		after = append(after, "0")
	}
	after = append(after, strconv.FormatUint(startTime, 10), "0", "0")
	stat := fmt.Sprintf("%d (%s) %s\n", pid, comm, strings.Join(after, " "))
	if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(stat), 0o644); err != nil {
		t.Fatalf("write stat: %v", err)
	}
}

func TestParseStatStartTime(t *testing.T) {
	tests := []struct {
		name    string
		data    string
		want    uint64
		wantErr bool
	}{
		{
			name: "regular",
			data: "89653 (gunicorn: maste) S 89630 89653 89653 0 -1 4194560 29689 28896 0 3 146 32 76 19 20 0 1 0 2971844 52965376 3920 18446744073709551615 1 1 0 0 0 0 0 16781312 137447943 0 0 0 17 1 0 0 0 0 0 0 0 0 0 0 0 0 0",
			want: 2971844,
		},
		{
			name: "comm with spaces and parentheses",
			data: "1234 (my (weird) comm) S 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 4242 21 22",
			want: 4242,
		},
		{
			name:    "no closing parenthesis",
			data:    "1234 weird comm S 1 2 3",
			wantErr: true,
		},
		{
			name:    "too few fields",
			data:    "1234 (comm) S 1 2 3",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseStatStartTime([]byte(tt.data))
			if (err != nil) != tt.wantErr {
				t.Fatalf("parseStatStartTime() error = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && got != tt.want {
				t.Errorf("parseStatStartTime() = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestParseNSpid(t *testing.T) {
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
			got, ok := parseNSpid([]byte(tt.status))
			if ok != tt.wantOK {
				t.Fatalf("parseNSpid() ok = %v, want %v", ok, tt.wantOK)
			}
			if ok && fmt.Sprint(got) != fmt.Sprint(tt.want) {
				t.Errorf("parseNSpid() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestResolveHostInitPidAt(t *testing.T) {
	tests := []struct {
		name          string
		setup         func(t *testing.T, fp *fakeProc)
		initPid       uint32
		initStartTime int64
		want          uint32
		wantErr       bool
	}{
		{
			// Regular host: the reported pid is already a host pid; the
			// resolver must validate it and return it unchanged.
			name: "regular host, start time reported",
			setup: func(t *testing.T, fp *fakeProc) {
				fp.addProc(t, 1234, []int{1234, 1}, 777, "container-init")
			},
			initPid:       1234,
			initStartTime: 777,
			want:          1234,
		},
		{
			// Regular host with a runtime that doesn't report the start
			// time (older sysbox-runc): accept the pid as-is.
			name: "regular host, no start time reported",
			setup: func(t *testing.T, fp *fakeProc) {
				fp.addProc(t, 1234, []int{1234, 1}, 777, "container-init")
			},
			initPid:       1234,
			initStartTime: 0,
			want:          1234,
		},
		{
			// Sandboxed runtime (Talos sandboxd): the reported pid 300 is
			// relative to the sandbox pid namespace; the init's host pid is
			// 9000. A host process with pid 300 (kernel thread) exists and
			// must NOT be picked.
			name: "nested pid namespace, host pid collision",
			setup: func(t *testing.T, fp *fakeProc) {
				fp.addProc(t, 9000, []int{9000, 300, 1}, 555, "container-init")
				fp.addProc(t, 300, []int{300}, 111, "kworker")
			},
			initPid:       300,
			initStartTime: 555,
			want:          9000,
		},
		{
			// Container sharing the runtime's pid namespace (hostPID pod):
			// the init is not an init itself; only the start time can
			// identify it.
			name: "container sharing runtime pid ns",
			setup: func(t *testing.T, fp *fakeProc) {
				fp.addProc(t, 7000, []int{7000, 300}, 444, "container-init")
			},
			initPid:       300,
			initStartTime: 444,
			want:          7000,
		},
		{
			// Same as above but without a start time: the conservative
			// init-signature rule must not match a 2-level chain.
			name: "nested ns, no start time, conservative rule",
			setup: func(t *testing.T, fp *fakeProc) {
				fp.addProc(t, 9000, []int{9000, 300, 1}, 555, "container-init")
				fp.addProc(t, 8000, []int{8000, 300}, 666, "containerd-shim")
			},
			initPid:       300,
			initStartTime: 0,
			want:          9000,
		},
		{
			// Structural match but start time mismatch: the candidate must
			// be rejected, and the fallback must fail closed (the colliding
			// host pid has a different start time).
			name: "start time mismatch fails closed",
			setup: func(t *testing.T, fp *fakeProc) {
				fp.addProc(t, 9000, []int{9000, 300, 1}, 999, "container-init")
				fp.addProc(t, 300, []int{300}, 111, "kworker")
			},
			initPid:       300,
			initStartTime: 555,
			wantErr:       true,
		},
		{
			// Ambiguous match: fail closed rather than guess.
			name: "ambiguous candidates fail closed",
			setup: func(t *testing.T, fp *fakeProc) {
				fp.addProc(t, 9000, []int{9000, 300, 1}, 555, "container-init")
				fp.addProc(t, 9001, []int{9001, 300, 1}, 555, "container-init")
			},
			initPid:       300,
			initStartTime: 555,
			wantErr:       true,
		},
		{
			name:          "pid not found, no start time",
			setup:         func(t *testing.T, fp *fakeProc) {},
			initPid:       9999,
			initStartTime: 0,
			wantErr:       true,
		},
		{
			name:          "pid not found, with start time",
			setup:         func(t *testing.T, fp *fakeProc) {},
			initPid:       9999,
			initStartTime: 5,
			wantErr:       true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fp := newFakeProc(t)
			tt.setup(t, fp)

			got, err := resolveHostInitPidAt(fp.root, tt.initPid, tt.initStartTime)
			if (err != nil) != tt.wantErr {
				t.Fatalf("resolveHostInitPidAt() error = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && got != tt.want {
				t.Errorf("resolveHostInitPidAt() = %d, want %d", got, tt.want)
			}
		})
	}
}
