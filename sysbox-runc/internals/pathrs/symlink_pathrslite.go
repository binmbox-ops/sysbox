// SPDX-License-Identifier: Apache-2.0
/*
 * Copyright (C) 2024-2025 Aleksa Sarai <cyphar@cyphar.com>
 * Copyright (C) 2024-2025 SUSE LLC
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package pathrs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	pathrslite "github.com/cyphar/filepath-securejoin/pathrs-lite"
	"golang.org/x/sys/unix"
)

// SplitPath splits an unsafe path into its parent directory path and trailing
// component (the filename part, which is guaranteed to contain no path
// separators).
func SplitPath(path string) (dirPath, filename string, err error) {
	dirPath, filename = filepath.Split(path)
	if filepath.Join("/", filename) == "/" {
		return "", "", fmt.Errorf("root subpath %q has bad trailing component %q", path, filename)
	}
	return dirPath, filename, nil
}

// MkdirAllParentInRoot creates all missing parent directories of unsafePath
// inside the given root, returning a handle to the parent directory (which the
// caller is responsible for closing) and the trailing component, so the caller
// has more flexibility around constructing the final inode.
func MkdirAllParentInRoot(root *os.File, unsafePath string, mode os.FileMode) (*os.File, string, error) {
	if unsafePath == "" {
		return nil, "", fmt.Errorf("empty path for MkdirAllParentInRoot")
	}

	dirPath, filename, err := SplitPath(unsafePath)
	if err != nil {
		return nil, "", fmt.Errorf("split path %q for mkdir parent: %w", unsafePath, err)
	}

	// Create the parent directory (scoped to the root, without following
	// any symlinks in the components).
	dirFd, err := pathrslite.MkdirAllHandle(root, dirPath, mode)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, "", fmt.Errorf("make parent dir of %q: %w", unsafePath, err)
		}
		// The pathrs-lite implementation can fail with ErrNotExist when a
		// component exists as a non-directory; re-open to surface the real
		// error.
		dirFd, err = pathrslite.OpenatInRoot(root, dirPath)
		if err != nil {
			return nil, "", fmt.Errorf("make parent dir of %q: %w", unsafePath, err)
		}
	}

	return dirFd, filename, nil
}

// UnlinkInRoot deletes the inode specified at the given subpath relative to
// the given root handle. If you pass [unix.AT_REMOVEDIR] it will remove
// directories, otherwise it will remove non-directory inodes.
func UnlinkInRoot(root *os.File, subpath string, flags int) error {
	dirPath, filename, err := SplitPath(subpath)
	if err != nil {
		return fmt.Errorf("split path %q for unlink: %w", subpath, err)
	}

	dirFd := root
	if dirPath != "" && dirPath != "./" {
		newDirFd, err := pathrslite.OpenatInRoot(root, dirPath)
		if err != nil {
			return fmt.Errorf("failed to open parent directory %q for unlink: %w", dirPath, err)
		}
		dirFd = newDirFd
		defer dirFd.Close()
	}

	err = unix.Unlinkat(int(dirFd.Fd()), filename, flags)
	if err != nil {
		err = &os.PathError{Op: "unlinkat", Path: subpath, Err: err}
	}
	return err
}

// SymlinkInRoot creates a symlink inside the given root with the given target
// (creating any missing parent directories along the way). If the subpath
// already exists, an error wrapping os.ErrExist is returned.
func SymlinkInRoot(linktarget string, root *os.File, subpath string) error {
	// The fork's rootfs paths can carry a leading "/" (e.g. "/dev/fd"), but
	// the *at()-scoped helpers take paths relative to the root handle.
	subpath = strings.TrimPrefix(subpath, "/")

	dirFd, filename, err := MkdirAllParentInRoot(root, subpath, 0o755)
	if err != nil {
		return err
	}
	defer dirFd.Close()

	err = unix.Symlinkat(linktarget, int(dirFd.Fd()), filename)
	if err != nil {
		err = &os.PathError{Op: "symlinkat", Path: subpath, Err: err}
	}
	return err
}
