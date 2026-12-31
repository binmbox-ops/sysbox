//
// Copyright 2023 Nestybox, Inc.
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

package overlayUtils

import (
	"reflect"
	"strings"
	"testing"

	"github.com/nestybox/sysbox-libs/mount"
)

// selinuxCtx is the overlay SELinux context option Docker generates on
// SELinux-enabled hosts: the MCS category pair puts a comma inside the
// quoted label (nestybox/sysbox#1071).
const selinuxCtx = `context="system_u:object_r:container_file_t:s0:c283,c828"`

func TestSplitOpts(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want []string
	}{
		{
			name: "plain options",
			in:   "rw,relatime,lowerdir=/a:/b",
			want: []string{"rw", "relatime", "lowerdir=/a:/b"},
		},
		{
			name: "quoted comma kept intact",
			in:   selinuxCtx + ",relatime",
			want: []string{selinuxCtx, "relatime"},
		},
		{
			name: "full overlay options with SELinux context",
			in:   "rw," + selinuxCtx + ",relatime,lowerdir=/a:/b,upperdir=/c,workdir=/d",
			want: []string{"rw", selinuxCtx, "relatime", "lowerdir=/a:/b", "upperdir=/c", "workdir=/d"},
		},
		{
			name: "empty string",
			in:   "",
			want: []string{""},
		},
		{
			name: "unbalanced quote swallows the rest",
			in:   `context="unclear,still-one`,
			want: []string{`context="unclear,still-one`},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := SplitOpts(tt.in)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("SplitOpts(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestGetMountOptSelinuxContext(t *testing.T) {
	mi := &mount.Info{
		Opts:     "rw,relatime",
		VfsOpts:  "rw," + selinuxCtx + ",relatime,lowerdir=/var/lib/docker/overlay2/l/AAA:/var/lib/docker/overlay2/l/BBB,upperdir=/var/lib/docker/overlay2/CCC/diff,workdir=/var/lib/docker/overlay2/CCC/work",
		Optional: "shared",
	}

	mo := GetMountOpt(mi)

	// The quoted context label must survive option parsing intact.
	if !strings.Contains(mo.Opts, selinuxCtx) {
		t.Fatalf("GetMountOpt lost the SELinux context: %q", mo.Opts)
	}

	// No option may contain a dangling quote (a fragment of a split label).
	for _, opt := range SplitOpts(mo.Opts) {
		if strings.Count(opt, `"`) == 1 {
			t.Fatalf("broken quoted option %q in %q", opt, mo.Opts)
		}
	}

	lower := GetLowerLayers(mo)
	if len(lower) != 2 ||
		lower[0] != "/var/lib/docker/overlay2/l/AAA" ||
		lower[1] != "/var/lib/docker/overlay2/l/BBB" {
		t.Errorf("GetLowerLayers = %q, want the two layers intact", lower)
	}

	if got := GetUpperLayer(mo); got != "/var/lib/docker/overlay2/CCC/diff" {
		t.Errorf("GetUpperLayer = %q, want /var/lib/docker/overlay2/CCC/diff", got)
	}

	if got := GetWorkLayer(mo); got != "/var/lib/docker/overlay2/CCC/work" {
		t.Errorf("GetWorkLayer = %q, want /var/lib/docker/overlay2/CCC/work", got)
	}

	if GetVolatile(mo) {
		t.Errorf("GetVolatile = true, want false")
	}
}