package leaktest

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func captureStderr(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stderr
	os.Stderr = w
	done := make(chan string)
	go func() {
		var b bytes.Buffer
		io.Copy(&b, r)
		done <- b.String()
	}()
	func() {
		defer func() { os.Stderr = orig }()
		f()
	}()
	w.Close()
	return <-done
}

func isolatedTemp(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	t.Setenv("TMPDIR", base)
	t.Setenv("TMP", base)
	return base
}

func TestRunFailsWhenATestLeavesSomethingBehind(t *testing.T) {
	base := isolatedTemp(t)
	var code int
	out := captureStderr(t, func() {
		code = run(func() int {
			if err := os.WriteFile(filepath.Join(os.TempDir(), "leftover.txt"), []byte("x"), 0o600); err != nil {
				t.Error(err)
			}
			return 0
		})
	})
	if code != 1 {
		t.Errorf("run returned %d, want 1 when a test left a file in the temporary directory", code)
	}
	if !strings.Contains(out, "leftover.txt") {
		t.Errorf("run did not report the leftover file; stderr:\n%s", out)
	}
	rest, err := os.ReadDir(base)
	if err != nil {
		t.Fatal(err)
	}
	if len(rest) != 0 {
		t.Errorf("run left %d entries in the base temporary directory", len(rest))
	}
}

func TestRunPassesWhenATestLeavesNothing(t *testing.T) {
	base := isolatedTemp(t)
	code := run(func() int {
		dir := filepath.Join(os.TempDir(), "scratch")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Error(err)
		}
		os.RemoveAll(dir)
		return 0
	})
	if code != 0 {
		t.Errorf("run returned %d, want 0 when a test left nothing behind", code)
	}
	rest, err := os.ReadDir(base)
	if err != nil {
		t.Fatal(err)
	}
	if len(rest) != 0 {
		t.Errorf("run left %d entries in the base temporary directory", len(rest))
	}
}

func TestRunKeepsTheTestsFailure(t *testing.T) {
	isolatedTemp(t)
	if code := run(func() int { return 3 }); code != 3 {
		t.Errorf("run returned %d, want the tests' own exit code 3", code)
	}
}
