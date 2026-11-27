//go:build linux && amd64

package experiment

import (
	"errors"
	"os"
	"strings"
	"syscall"
	"testing"
)

func TestMemoryDisappearingDuringExitIsTransient(t *testing.T) {
	// State can still precede Z while the mm-dependent fields are absent.
	_, err := parseMemory("Name:\tbv4tool\nState:\tR (running)\nThreads:\t1\n")
	if !errors.Is(normalizeProcError(err), os.ErrNotExist) {
		t.Fatalf("exit sample became a fatal collector error: %v", err)
	}
	for _, malformed := range []string{"VmRSS: 12", "VmRSS: -1 kB", "VmHWM: bad kB", "VmHWM: 12 MB", "VmRSS: 1 kB extra"} {
		_, err := parseMemory(malformed)
		if err == nil || errors.Is(normalizeProcError(err), os.ErrNotExist) {
			t.Fatalf("malformed memory must remain a collector error: %q, %v", malformed, err)
		}
	}
}

func TestLinuxProcParsers(t *testing.T) {
	if !errors.Is(normalizeProcError(&os.PathError{Op: "read", Path: "/proc/exited/stat", Err: syscall.ESRCH}), os.ErrNotExist) {
		t.Fatal("ESRCH must be treated as a reaped worker")
	}
	if errors.Is(normalizeProcError(os.ErrPermission), os.ErrNotExist) {
		t.Fatal("permission errors must not be hidden")
	}
	fields := make([]string, 13)
	for i := range fields {
		fields[i] = "0"
	}
	fields[0] = "R"
	fields[11] = "12"
	fields[12] = "3"
	n, err := parseStat("123 (name ) with spaces) "+strings.Join(fields, " "), 100)
	if err != nil || n != 150e6 {
		t.Fatal(n, err)
	}
	if _, err := parseStat("bad", 100); err == nil {
		t.Fatal("bad stat")
	}
	n, err = parseMemory("VmRSS: 1024 kB\nVmHWM: 2048 kB\n")
	if err != nil || n != 2<<20 {
		t.Fatal(n, err)
	}
	if _, err := parseMemory("VmRSS: -3 kB"); err == nil {
		t.Fatal("negative RSS")
	}
}
