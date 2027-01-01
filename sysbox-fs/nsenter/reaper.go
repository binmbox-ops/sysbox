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

package nsenter

import (
	"os"
	"sync"
	"syscall"
	"time"

	"github.com/sirupsen/logrus"
)

type zombieReaper struct {
	mu     sync.RWMutex
	signal chan bool

	// pending holds the pids of nsenter parent processes that are
	// abandoned on SendRequest() error paths without any Wait() taking
	// over for them. The reaper only ever waits on these pids: a
	// process-wide wait4(-1) sweep would also collect children owned by
	// exec.Cmd — e.g. the fusermount3 helpers launched by the FUSE
	// library — making their Wait() fail with ECHILD and container
	// pre-registration fail intermittently under concurrency
	// (nestybox/sysbox#1044).
	pending   map[int]struct{}
	pendingMu sync.Mutex
}

func newZombieReaper() *zombieReaper {

	zr := &zombieReaper{
		signal:  make(chan bool),
		pending: map[int]struct{}{},
	}

	go reaper(zr.signal, &zr.mu, zr)
	return zr
}

func (zr *zombieReaper) nsenterStarted() {
	zr.mu.RLock()
}

func (zr *zombieReaper) nsenterEnded() {
	zr.mu.RUnlock()
}

func (zr *zombieReaper) nsenterReapReq() {
	select {
	case zr.signal <- true:
		logrus.Debugf("nsenter child reaping requested")
	default:
		// no action required (someone else has signaled already)
	}
}

// trackParent registers the given nsenter parent process with the reaper, so
// the reaper collects it once it turns into a zombie. Use on the SendRequest()
// error paths that abandon the process without waiting on it; the reaper only
// ever collects pids registered here (see pending).
func (zr *zombieReaper) trackParent(p *os.Process) {
	zr.trackPid(p.Pid)
}

// trackPid registers the given pid with the reaper (see trackParent). Ignores
// non-positive pids: Wait4(0) would wait on any child in the process group,
// which could steal exec.Cmd children (e.g. fusermount3; see #1044).
func (zr *zombieReaper) trackPid(pid int) {
	if pid <= 0 {
		return
	}

	zr.pendingMu.Lock()
	defer zr.pendingMu.Unlock()

	zr.pending[pid] = struct{}{}
}

func (zr *zombieReaper) untrack(pid int) {
	zr.pendingMu.Lock()
	defer zr.pendingMu.Unlock()

	delete(zr.pending, pid)
}

// reapProcessAsync waits for the given process in a background goroutine
// and triggers a reaper sweep when it exits. Use this at the end of an
// nsenter operation so the caller can release the RLock without blocking
// on a child whose exit may be delayed by fuse_flush.
func (zr *zombieReaper) reapProcessAsync(p *os.Process) {
	go func() {
		p.Wait()
		zr.nsenterReapReq()
	}()
}

// Go-routine that performs reaping
func reaper(signal chan bool, mu *sync.RWMutex, zr *zombieReaper) {
	var wstatus syscall.WaitStatus

	for {
		<-signal

		// Use TryLock instead of Lock to avoid blocking subsequent RLock
		// callers. Go's sync.RWMutex implements writer-preference: a pending
		// Lock() blocks all new RLock() calls. If an nsenter child triggers
		// a FUSE request back to sysbox-fs, the FUSE handler needs RLock to
		// start a new nsenter. A blocking Lock() here would prevent that
		// RLock, causing a deadlock. TryLock avoids this by simply skipping
		// the reap cycle when nsenters are active
		for !mu.TryLock() {
			time.Sleep(time.Millisecond * 100)
		}

		zr.pendingMu.Lock()
		pids := make([]int, 0, len(zr.pending))
		for pid := range zr.pending {
			pids = append(pids, pid)
		}
		zr.pendingMu.Unlock()

		for _, pid := range pids {
			// WNOHANG: if the process hasn't exited yet, don't block;
			// retry on a later sweep.
			wpid, err := syscall.Wait4(pid, &wstatus, syscall.WNOHANG, nil)
			if err != nil {
				// The process is no longer our child (collected elsewhere):
				// drop it from the pending set.
				logrus.Debugf("reaper: pid %d no longer waitable: %v", pid, err)
				zr.untrack(pid)
				continue
			}
			if wpid == 0 {
				continue
			}

			logrus.Infof("reaper: reaped pid %d", wpid)
			zr.untrack(pid)
		}

		mu.Unlock()
	}
}
