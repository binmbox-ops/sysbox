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

package utils

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGetEnvVarInfo(t *testing.T) {

	test := []string{"a=b", "var=1", "other-var=hello", "var2="}
	name := []string{"a", "var", "other-var", "var2"}
	val := []string{"b", "1", "hello", ""}

	for i, _ := range test {
		n, v, err := GetEnvVarInfo(test[i])
		if err != nil {
			t.Errorf("GetEnvVarInfo(%s) failed: returned unexpected error %v", test[i], err)
		}
		if n != name[i] || v != val[i] {
			t.Errorf("GetEnvVarInfo(%s) failed: want %s, %s; got %s, %s", test[i], name[i], val[i], n, v)
		}
	}

	if _, _, err := GetEnvVarInfo("a=b=c"); err == nil {
		t.Errorf("GetEnvVarInfo(%s) failed: expected error, got no error.", "a=b=c")
	}
}

func TestCmdExists(t *testing.T) {
	dir := t.TempDir()

	bin := filepath.Join(dir, "sysbox-test-cmd-exists")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("failed to create test command: %v", err)
	}

	// A non-executable file must not be reported as available.
	noexec := filepath.Join(dir, "sysbox-test-cmd-noexec")
	if err := os.WriteFile(noexec, []byte("not a program\n"), 0o644); err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}

	t.Setenv("PATH", dir)

	if !CmdExists("sysbox-test-cmd-exists") {
		t.Errorf("CmdExists() failed: executable in PATH not found")
	}
	if CmdExists("sysbox-test-cmd-noexec") {
		t.Errorf("CmdExists() failed: non-executable file reported as available")
	}
	if CmdExists("sysbox-test-cmd-absent") {
		t.Errorf("CmdExists() failed: absent command reported as available")
	}
}
