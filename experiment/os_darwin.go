//go:build darwin

package experiment

/*
#include <errno.h>
#include <libproc.h>
#include <mach/mach_time.h>
#include <sys/proc.h>
#include <sys/proc_info.h>
#include <unistd.h>

static int darwin_proc_taskallinfo(int pid, struct proc_taskallinfo *info) {
	errno = 0;
	int ret = proc_pidinfo(pid, PROC_PIDTASKALLINFO, 0, info, (int)sizeof(*info));
	if (ret <= 0) {
		if (errno != 0) {
			return -errno;
		}
		return -ESRCH;
	}
	if (ret < (int)sizeof(*info)) {
		return -ESRCH;
	}
	return 0;
}

static int darwin_mach_timebase(uint32_t *numer, uint32_t *denom) {
	mach_timebase_info_data_t tb;
	if (mach_timebase_info(&tb) != KERN_SUCCESS || tb.denom == 0) {
		return -1;
	}
	*numer = tb.numer;
	*denom = tb.denom;
	return 0;
}
*/
import "C"

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"os"
	"runtime"
	"runtime/debug"
	"strings"
	"syscall"
)

var osCollectorID = "darwin-" + runtime.GOARCH + "-single-worker-rusage-libproc-v1"

type usage struct{ user, system, peak int64 }

func (u usage) cpu() int64 { return u.user + u.system }

func osUsage() (usage, error) {
	var r syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &r); err != nil {
		return usage{}, err
	}
	return fromUsage(&r), nil
}

func fromUsage(r *syscall.Rusage) usage {
	// On macOS, ru_maxrss is already reported in bytes (unlike Linux KiB).
	return usage{
		user:   r.Utime.Sec*1e9 + int64(r.Utime.Usec)*1000,
		system: r.Stime.Sec*1e9 + int64(r.Stime.Usec)*1000,
		peak:   r.Maxrss,
	}
}

func machTicksToNS(ticks uint64) (int64, error) {
	var numer, denom C.uint32_t
	if C.darwin_mach_timebase(&numer, &denom) != 0 {
		return 0, fmt.Errorf("mach_timebase_info unavailable")
	}
	n, d := uint64(numer), uint64(denom)
	q, r := ticks/d, ticks%d
	if q > math.MaxInt64/n {
		return 0, fmt.Errorf("CPU time overflow")
	}
	ns := q*n + (r*n)/d
	if ns > math.MaxInt64 {
		return 0, fmt.Errorf("CPU time overflow")
	}
	return int64(ns), nil
}

func queryTaskAllInfo(pid int) (C.struct_proc_taskallinfo, error) {
	var info C.struct_proc_taskallinfo
	if pid <= 0 {
		return info, fmt.Errorf("invalid pid %d", pid)
	}
	if rc := int(C.darwin_proc_taskallinfo(C.int(pid), &info)); rc != 0 {
		errno := syscall.Errno(-rc)
		if errno == syscall.ESRCH {
			return info, fmt.Errorf("worker no longer present: %w", os.ErrNotExist)
		}
		return info, fmt.Errorf("proc_pidinfo(%d): %w", pid, errno)
	}
	return info, nil
}

func identityFromInfo(info C.struct_proc_taskallinfo) (ProcessIdentity, error) {
	pid := int(info.pbsd.pbi_pid)
	ppid := int(info.pbsd.pbi_ppid)
	if pid <= 0 {
		return ProcessIdentity{}, fmt.Errorf("invalid darwin process identity")
	}
	return ProcessIdentity{
		NamespacePID:  pid,
		ProcPID:       pid,
		ParentProcPID: ppid,
		PIDNamespace:  "darwin-host",
		StartTicks:    fmt.Sprintf("%d.%06d", uint64(info.pbsd.pbi_start_tvsec), uint64(info.pbsd.pbi_start_tvusec)),
	}, nil
}

func osObserve(identity ProcessIdentity, _ int64) (int64, int64, error) {
	info, err := queryTaskAllInfo(identity.ProcPID)
	if err != nil {
		return 0, 0, err
	}
	current, err := identityFromInfo(info)
	if err != nil {
		return 0, 0, err
	}
	if current != identity {
		return 0, 0, fmt.Errorf("worker identity changed: %w", os.ErrNotExist)
	}
	if info.pbsd.pbi_status == C.SZOMB {
		return 0, 0, os.ErrNotExist
	}
	cpuNS, err := machTicksToNS(uint64(info.ptinfo.pti_total_user) + uint64(info.ptinfo.pti_total_system))
	if err != nil {
		return 0, 0, err
	}
	rss := uint64(info.ptinfo.pti_resident_size)
	if rss > math.MaxInt64 {
		return 0, 0, fmt.Errorf("invalid RSS observation")
	}
	return cpuNS, int64(rss), nil
}

func osSelfIdentity() (ProcessIdentity, error) {
	info, err := queryTaskAllInfo(os.Getpid())
	if err != nil {
		return ProcessIdentity{}, err
	}
	return identityFromInfo(info)
}

func osVerifyIdentity(claim ProcessIdentity, parent ProcessIdentity, localChild int) error {
	if claim.NamespacePID != localChild || claim.ParentProcPID != parent.ProcPID || claim.PIDNamespace != parent.PIDNamespace {
		return fmt.Errorf("worker PID/parent/namespace mismatch")
	}
	info, err := queryTaskAllInfo(claim.ProcPID)
	if err != nil {
		return err
	}
	actual, err := identityFromInfo(info)
	if err != nil {
		return err
	}
	if actual != claim {
		return fmt.Errorf("worker identity does not match libproc")
	}
	return nil
}

func osWorkerLimit(cpuNS int64) error {
	seconds := uint64(cpuNS / 1e9)
	if cpuNS%1e9 != 0 {
		seconds++
	}
	seconds = max(seconds, 1)
	var previous syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_CPU, &previous); err != nil {
		return err
	}
	if previous.Max != syscall.RLIM_INFINITY && previous.Max < seconds {
		return fmt.Errorf("inherited CPU hard limit is below declared guard")
	}
	return syscall.Setrlimit(syscall.RLIMIT_CPU, &syscall.Rlimit{Cur: seconds, Max: seconds})
}

func osExit(p *os.ProcessState) (usage, string, error) {
	if p == nil {
		return usage{}, "", fmt.Errorf("worker state missing")
	}
	r, ok := p.SysUsage().(*syscall.Rusage)
	if !ok {
		return usage{}, "", fmt.Errorf("rusage unavailable")
	}
	u := fromUsage(r)
	if u.user != p.UserTime().Nanoseconds() || u.system != p.SystemTime().Nanoseconds() {
		return usage{}, "", fmt.Errorf("process CPU accounting mismatch")
	}
	signal := ""
	if w, ok := p.Sys().(syscall.WaitStatus); ok && w.Signaled() {
		signal = w.Signal().String()
	}
	return u, signal, nil
}

func osHardware(executable string, maxProcs int) (Hardware, error) {
	h := Hardware{
		OS:            runtime.GOOS,
		Architecture:  runtime.GOARCH,
		GoVersion:     runtime.Version(),
		AvailableCPUs: runtime.NumCPU(),
		GoMaxProcs:    maxProcs,
		Affinity:      "unpinned",
		BuildRevision: "unavailable",
	}
	ticks := int64(C.sysconf(C._SC_CLK_TCK))
	if ticks <= 0 || ticks > 1000000 {
		return h, fmt.Errorf("CLK_TCK missing/invalid")
	}
	h.ClockTicksPerSecond = ticks
	kernel, err := syscall.Sysctl("kern.osrelease")
	if err != nil {
		return h, err
	}
	h.Kernel = strings.TrimSpace(kernel)
	model, err := syscall.Sysctl("machdep.cpu.brand_string")
	if err != nil || strings.TrimSpace(model) == "" {
		model, err = syscall.Sysctl("hw.model")
		if err != nil {
			return h, err
		}
	}
	h.CPUModel = strings.TrimSpace(model)
	if b, ok := debug.ReadBuildInfo(); ok {
		for _, v := range b.Settings {
			switch v.Key {
			case "vcs.revision":
				h.BuildRevision = v.Value
			case "vcs.modified":
				h.BuildModified = v.Value == "true"
			}
		}
	}
	data, err := os.ReadFile(executable)
	if err != nil {
		return h, err
	}
	sum := sha256.Sum256(data)
	h.ExecutableSHA256 = hex.EncodeToString(sum[:])
	if h.CPUModel == "" || h.Kernel == "" {
		return h, fmt.Errorf("hardware metadata unavailable")
	}
	return h, nil
}
