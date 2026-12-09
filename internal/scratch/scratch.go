// Package scratch gives one simulator process a single directory for
// everything it writes to temporary storage.
//
// The simulated vCenter keeps a directory tree per datastore under the
// temporary directory, a few hundred files for a small inventory. Each
// vCenter built removes its own on Close, but a process that is killed
// removes nothing, and directories with random names pile up until the
// volume runs out of space or inodes.
//
// A Dir is named for the instance it serves (the data directory), so the
// same instance finds the same directory again: it is emptied when the
// instance starts and removed when it stops. A killed run therefore leaves
// at most this one directory, and the next start of the same instance
// cleans it.
//
// The process that owns a directory holds a lock on the directory itself,
// which the kernel drops when the process ends, however it ends. A second
// run of an instance whose directory is held gets a sibling, named for the
// instance too and locked the same way; every start removes the siblings no
// live process holds. Nothing else in the temporary directory is ever
// touched.
package scratch

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// Dir is a process's scratch directory.
type Dir struct {
	path string
	// lock is the directory, open and locked; nil where no lock can be held,
	// and then no other process can find the directory.
	lock *os.File
	once sync.Once
	err  error
}

// Open returns the scratch directory of the instance whose data directory is
// instance, under the temporary directory, emptied of whatever a killed run
// of that instance left in it. When a live process holds that directory (a
// second simulator started on the same data directory), or the name is taken
// by something this user does not own, Open returns a sibling directory
// instead, so one process never removes what another is using. Siblings
// whose process is gone are removed.
func Open(instance string) (*Dir, error) {
	abs, err := filepath.Abs(instance)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(abs))
	name := "vcsimulator-" + hex.EncodeToString(sum[:8])
	base := os.TempDir()
	path := filepath.Join(base, name)
	sibling := name + "-"
	var d *Dir
	// A stopping process removes its directory while this one opens it, and
	// a starting one may take a directory this one just made: what was
	// opened can be gone or someone else's a moment later, so try a few
	// times.
	for attempt := 0; canClaim && d == nil && attempt < 10; attempt++ {
		if err := os.Mkdir(path, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		lock, why := hold(path)
		if lock != nil {
			d = &Dir{path: path, lock: lock}
			if err := d.empty(); err != nil {
				lock.Close()
				return nil, fmt.Errorf("scratch: clean %s: %w", path, err)
			}
		} else if why != changed {
			break
		}
	}
	for attempt := 0; canClaim && d == nil && attempt < 10; attempt++ {
		own, err := os.MkdirTemp(base, sibling)
		if err != nil {
			return nil, err
		}
		lock, why := hold(own)
		if lock != nil {
			d = &Dir{path: own, lock: lock}
		} else if why == unusable {
			// no lock can be held here, so nothing else will take it either
			return &Dir{path: own}, nil
		}
		// else a start that was reclaiming took it for a dead one's and
		// removed it: make another
	}
	if d == nil {
		own, err := os.MkdirTemp(base, sibling)
		if err != nil {
			return nil, err
		}
		return &Dir{path: own}, nil
	}
	reclaim(base, sibling)
	return d, nil
}

// Why hold did not give a directory to this process.
const (
	held     = iota // a live process holds it
	changed         // it was removed or replaced meanwhile: try again
	unusable        // not a real directory of this user's, or no locks here
)

// hold opens and locks the directory at path for this process. It returns
// nil, and why, when the directory is not this process's to take.
func hold(path string) (lock *os.File, why int) {
	// The name is predictable and the temporary directory is shared: only a
	// real directory of this user's is taken, never a link to somewhere else.
	dir, err := openDir(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, changed
	}
	if err != nil {
		return nil, unusable
	}
	info, err := dir.Stat()
	if err != nil || !info.IsDir() || !ownedByUs(info) {
		dir.Close()
		return nil, unusable
	}
	locked, err := tryLock(dir)
	if err != nil {
		dir.Close()
		return nil, unusable
	}
	if !locked {
		dir.Close()
		return nil, held
	}
	// Its last owner may have removed it between the open and the lock: the
	// lock must be on the directory that is at the path now.
	now, err := os.Lstat(path)
	if err != nil || !os.SameFile(now, info) {
		dir.Close()
		return nil, changed
	}
	return dir, 0
}

// reclaim removes the instance's sibling directories that no live process
// holds: what a killed overlapping run left. A directory is removed only
// under its lock, so one a process still uses is passed over.
func reclaim(base, sibling string) {
	found, err := filepath.Glob(filepath.Join(base, sibling+"*"))
	if err != nil {
		return
	}
	for _, path := range found {
		if lock, _ := hold(path); lock != nil {
			os.RemoveAll(path)
			lock.Close()
		}
	}
}

// empty removes what a killed run left behind.
func (d *Dir) empty() error {
	names, err := d.Entries()
	if err != nil {
		return err
	}
	for _, name := range names {
		if err := os.RemoveAll(filepath.Join(d.path, name)); err != nil {
			return err
		}
	}
	return nil
}

// Entries names what the process has in the directory now.
func (d *Dir) Entries() ([]string, error) {
	entries, err := os.ReadDir(d.path)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names, nil
}

// Path is the directory.
func (d *Dir) Path() string { return d.path }

// Use makes the directory this process's temporary directory, so that what
// the embedded vCenter simulator creates with os.MkdirTemp lands inside it.
func (d *Dir) Use() error { return os.Setenv(tempEnv, d.path) }

// Close removes the directory and everything in it. It is safe to call more
// than once and from more than one goroutine.
func (d *Dir) Close() error {
	d.once.Do(func() {
		// The lock is on the directory itself and is held until the last of
		// it is gone, so a process starting meanwhile cannot take a
		// directory that is on its way out: it finds this one held and uses
		// a sibling, or finds the name free and makes a new directory.
		// Tried more than once: a vCenter still being built may add a file
		// while the tree is being removed.
		for attempt := 0; attempt < 3; attempt++ {
			if d.err = os.RemoveAll(d.path); d.err == nil {
				break
			}
		}
		if d.lock != nil {
			d.lock.Close()
		}
	})
	return d.err
}
