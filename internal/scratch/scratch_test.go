//go:build unix

package scratch

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func entries(t *testing.T, dir string) []string {
	t.Helper()
	list, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range list {
		out = append(out, e.Name())
	}
	return out
}

func open(t *testing.T, instance string) *Dir {
	t.Helper()
	d, err := Open(instance)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

// The directory is the instance's: the same data directory gets the same
// one, and Close removes it.
func TestSameInstanceSameDirectoryRemovedOnClose(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	data := t.TempDir()
	d := open(t, data)
	if filepath.Dir(d.Path()) != tmp {
		t.Fatalf("directory %s is not in the temporary directory %s", d.Path(), tmp)
	}
	if err := os.WriteFile(filepath.Join(d.Path(), "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	if left := entries(t, tmp); len(left) != 0 {
		t.Fatalf("left after Close: %v", left)
	}
	again := open(t, data)
	if again.Path() != d.Path() {
		t.Fatalf("the same instance got %s, then %s", d.Path(), again.Path())
	}
	if other := open(t, t.TempDir()); other.Path() == again.Path() {
		t.Fatal("two instances share a directory")
	}
}

// What a killed run left is removed by the next Open of that instance, and
// nothing beside the instance's directory is touched.
func TestOpenEmptiesWhatAKilledRunLeft(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	data := t.TempDir()
	d := open(t, data)
	path := d.Path()
	if err := os.MkdirAll(filepath.Join(path, "govcsim-1", "datastore"), 0o700); err != nil {
		t.Fatal(err)
	}
	// a kill: the lock goes with the process, the files stay
	d.lock.Close()
	bystander := filepath.Join(tmp, "vcsimulator-someone-elses")
	if err := os.Mkdir(bystander, 0o700); err != nil {
		t.Fatal(err)
	}

	next := open(t, data)
	if next.Path() != path {
		t.Fatalf("the next start used %s, want the killed run's %s", next.Path(), path)
	}
	if got := entries(t, path); len(got) != 0 {
		t.Fatalf("the killed run's files were kept: %v", got)
	}
	if _, err := os.Stat(bystander); err != nil {
		t.Fatalf("another process's directory was removed: %v", err)
	}
}

// A directory a live process holds is left alone: the second process gets
// its own, and closing that one removes only that one.
func TestLiveDirectoryIsNotTakenOver(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	data := t.TempDir()
	first := open(t, data)
	keep := filepath.Join(first.Path(), "in-use")
	if err := os.WriteFile(keep, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	second := open(t, data)
	if second.Path() == first.Path() {
		t.Fatal("a directory in use was handed to a second process")
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("the first process's file was removed: %v", err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("closing the second removed the first's file: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if left := entries(t, tmp); len(left) != 0 {
		t.Fatalf("left after both closed: %v", left)
	}
}

// The directory's name can be guessed, so something else may be sitting at
// it. A link is never followed: what it points at is not emptied.
func TestLinkAtTheNameIsNotFollowed(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	data := t.TempDir()
	d := open(t, data)
	path := d.Path()
	d.Close()

	target := t.TempDir()
	precious := filepath.Join(target, "precious")
	if err := os.WriteFile(precious, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	got := open(t, data)
	if got.Path() == path {
		t.Fatal("a link was taken as the scratch directory")
	}
	if _, err := os.Stat(precious); err != nil {
		t.Fatalf("the link's target was emptied: %v", err)
	}
}

// Use points the process's temporary directory at the scratch directory.
func TestUse(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	d := open(t, t.TempDir())
	if err := d.Use(); err != nil {
		t.Fatal(err)
	}
	if os.TempDir() != d.Path() {
		t.Fatalf("temporary directory is %s, want %s", os.TempDir(), d.Path())
	}
}

// Starts that overlap a stop of the same instance never receive the
// directory the stop is still removing: what each is given stays, with what
// it wrote there, after the stop has finished.
func TestOpenDuringCloseGetsADirectoryThatStays(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	data := t.TempDir()
	for round := 0; round < 30; round++ {
		old := open(t, data)
		// enough of a tree that removing it takes a while
		for i := 0; i < 200; i++ {
			sub := filepath.Join(old.Path(), fmt.Sprintf("govcsim-%03d", i))
			if err := os.MkdirAll(sub, 0o700); err != nil {
				t.Fatal(err)
			}
			for j := 0; j < 5; j++ {
				if err := os.WriteFile(filepath.Join(sub, fmt.Sprint(j)), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
		closed := make(chan error, 1)
		go func() { closed <- old.Close() }()
		// start after start for as long as the stop is running
		type started struct {
			dir  *Dir
			mine string
		}
		var starts []started
		for done := false; !done; {
			select {
			case err := <-closed:
				if err != nil {
					t.Fatal(err)
				}
				done = true
			default:
			}
			next, err := Open(data)
			if err != nil {
				t.Fatal(err)
			}
			mine := filepath.Join(next.Path(), "mine")
			if err := os.WriteFile(mine, nil, 0o600); err != nil {
				t.Fatalf("round %d: the directory handed out was already going: %v", round, err)
			}
			starts = append(starts, started{next, mine})
		}
		for _, s := range starts {
			if _, err := os.Stat(s.mine); err != nil {
				t.Fatalf("round %d: the stop removed a later start's file: %v", round, err)
			}
		}
		for _, s := range starts {
			if err := s.dir.Close(); err != nil {
				t.Fatal(err)
			}
		}
		if left := entries(t, tmp); len(left) != 0 {
			t.Fatalf("round %d: left after all closed: %v", round, left)
		}
	}
}

// The directory a second, overlapping run was given is reclaimed too: when
// that run is killed, the next start of the instance removes it, while the
// directory of a run still alive is left alone.
func TestKilledOverlappingRunIsReclaimed(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	data := t.TempDir()
	first := open(t, data)
	killed := open(t, data)
	alive := open(t, data)
	for _, d := range []*Dir{first, killed, alive} {
		if err := os.MkdirAll(filepath.Join(d.Path(), "govcsim-1", "datastore"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// a kill: the lock goes with the process, the files stay
	killed.lock.Close()

	next := open(t, data)
	if _, err := os.Stat(killed.Path()); !os.IsNotExist(err) {
		t.Fatalf("the killed overlapping run's directory was not reclaimed: %v", err)
	}
	for _, d := range []*Dir{first, alive} {
		if _, err := os.Stat(filepath.Join(d.Path(), "govcsim-1", "datastore")); err != nil {
			t.Fatalf("a live run's files were removed: %v", err)
		}
	}
	for _, d := range []*Dir{next, alive, first} {
		if err := d.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if left := entries(t, tmp); len(left) != 0 {
		t.Fatalf("left after every live run closed: %v", left)
	}
}
