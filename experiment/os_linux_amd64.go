//go:build linux && amd64

package experiment

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
)

const osCollectorID = "linux-amd64-single-worker-rusage-proc-v1"

type usage struct{ user, system, peak int64 }

var errProcMemoryUnavailable = errors.New("proc memory unavailable (possibly exiting worker)")

func (u usage) cpu() int64 { return u.user + u.system }
func osUsage() (usage, error) {
	var r syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &r); err != nil {
		return usage{}, err
	}
	return fromUsage(&r), nil
}
func fromUsage(r *syscall.Rusage) usage {
	return usage{r.Utime.Sec*1e9 + r.Utime.Usec*1000, r.Stime.Sec*1e9 + r.Stime.Usec*1000, r.Maxrss * 1024}
}

func osObserve(identity ProcessIdentity, ticks int64) (int64, int64, error) {
	cpu, peak, err := observeProcess(identity, ticks)
	return cpu, peak, normalizeProcError(err)
}
func normalizeProcError(err error) error {
	if errors.Is(err, syscall.ESRCH) || errors.Is(err, errProcMemoryUnavailable) {
		return fmt.Errorf("worker no longer present: %w", os.ErrNotExist)
	}
	return err
}
func observeProcess(identity ProcessIdentity, ticks int64) (int64, int64, error) {
	current, err := readIdentity(fmt.Sprintf("/proc/%d", identity.ProcPID))
	if err != nil {
		return 0, 0, err
	}
	if current != identity {
		return 0, 0, fmt.Errorf("worker identity changed: %w", os.ErrNotExist)
	}
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", identity.ProcPID))
	if err != nil {
		return 0, 0, err
	}
	cpu, err := parseStat(string(stat), ticks)
	if err != nil {
		return 0, 0, err
	}
	status, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", identity.ProcPID))
	if err != nil {
		return 0, 0, err
	}
	for _, line := range strings.Split(string(status), "\n") {
		if strings.HasPrefix(line, "State:") {
			f := strings.Fields(line)
			if len(f) > 1 && (f[1] == "Z" || f[1] == "X") {
				return 0, 0, os.ErrNotExist
			}
		}
	}
	peak, err := parseMemory(string(status))
	return cpu, peak, err
}

func osSelfIdentity() (ProcessIdentity, error) {
	i, err := readIdentity("/proc/self")
	if err == nil && i.NamespacePID != os.Getpid() {
		return i, fmt.Errorf("procfs does not expose the current PID namespace")
	}
	return i, err
}
func readIdentity(prefix string) (ProcessIdentity, error) {
	var identity ProcessIdentity
	stat, err := os.ReadFile(prefix + "/stat")
	if err != nil {
		return identity, err
	}
	open := strings.IndexByte(string(stat), '(')
	close := strings.LastIndexByte(string(stat), ')')
	if open < 1 || close < open {
		return identity, fmt.Errorf("invalid process identity stat")
	}
	identity.ProcPID, err = strconv.Atoi(strings.TrimSpace(string(stat[:open])))
	if err != nil {
		return identity, err
	}
	fields := strings.Fields(string(stat[close+1:]))
	if len(fields) < 20 {
		return identity, fmt.Errorf("missing start time")
	}
	identity.StartTicks = fields[19]
	status, err := os.ReadFile(prefix + "/status")
	if err != nil {
		return identity, err
	}
	for _, line := range strings.Split(string(status), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		if f[0] == "NSpid:" {
			identity.NamespacePID, err = strconv.Atoi(f[len(f)-1])
			if err != nil {
				return identity, err
			}
		}
		if f[0] == "PPid:" {
			identity.ParentProcPID, err = strconv.Atoi(f[1])
			if err != nil {
				return identity, err
			}
		}
	}
	identity.PIDNamespace, err = os.Readlink(prefix + "/ns/pid")
	if err != nil {
		return identity, err
	}
	if identity.ProcPID <= 0 || identity.NamespacePID <= 0 {
		return identity, fmt.Errorf("missing PID namespace metadata")
	}
	return identity, nil
}
func osVerifyIdentity(claim ProcessIdentity, parent ProcessIdentity, localChild int) error {
	if claim.NamespacePID != localChild || claim.ParentProcPID != parent.ProcPID || claim.PIDNamespace != parent.PIDNamespace {
		return fmt.Errorf("worker PID/parent/namespace mismatch")
	}
	actual, err := readIdentity(fmt.Sprintf("/proc/%d", claim.ProcPID))
	if err != nil {
		return err
	}
	if actual != claim {
		return fmt.Errorf("worker identity does not match procfs")
	}
	return nil
}
func parseStat(s string, ticks int64) (int64, error) {
	// comm may contain spaces and ')' characters. Fields after the LAST ')'
	// start with field 3 (state); utime/stime are fields 14/15. No child CPU.
	i := strings.LastIndex(s, ")")
	if i < 0 || ticks <= 0 {
		return 0, fmt.Errorf("invalid proc stat")
	}
	f := strings.Fields(s[i+1:])
	if len(f) < 13 {
		return 0, fmt.Errorf("short proc stat")
	}
	u, e1 := strconv.ParseInt(f[11], 10, 64)
	v, e2 := strconv.ParseInt(f[12], 10, 64)
	if e1 != nil || e2 != nil || u < 0 || v < 0 || u > 1<<52 || v > 1<<52 {
		return 0, fmt.Errorf("invalid CPU ticks")
	}
	// Split before scaling; process CPU is far below int64 ns for a run.
	n := u + v
	if n/ticks > int64(^uint64(0)>>1)/1e9 {
		return 0, fmt.Errorf("CPU overflow")
	}
	return (n/ticks)*1e9 + (n%ticks)*1e9/ticks, nil
}
func parseMemory(s string) (int64, error) {
	var peak int64
	found := false
	for _, line := range strings.Split(s, "\n") {
		f := strings.Fields(line)
		if len(f) > 0 && (f[0] == "VmHWM:" || f[0] == "VmRSS:") {
			if len(f) != 3 {
				return 0, fmt.Errorf("invalid proc memory")
			}
			n, err := strconv.ParseInt(f[1], 10, 64)
			if err != nil || n < 0 || n > int64(^uint64(0)>>1)/1024 || f[2] != "kB" {
				return 0, fmt.Errorf("invalid proc memory")
			}
			peak = max(peak, n*1024)
			found = true
		}
	}
	if !found {
		// The address space can disappear between reading State and the memory
		// fields, before the process is reported as Z/X. The supervisor skips
		// this transient sample and still requires final Wait CPU/RSS evidence.
		return 0, errProcMemoryUnavailable
	}
	return peak, nil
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
	if previous.Max != ^uint64(0) && previous.Max < seconds {
		return fmt.Errorf("inherited CPU hard limit is below declared guard")
	}
	// Parent enforces the fine run-total limit. This is an OS fallback for the
	// worker alone; its second-resolution ceiling is recorded in the docs.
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
	// Cross-check Go's public process CPU interface with the OS record.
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
	h := Hardware{OS: runtime.GOOS, Architecture: runtime.GOARCH, GoVersion: runtime.Version(), AvailableCPUs: runtime.NumCPU(), GoMaxProcs: maxProcs, BuildRevision: "unavailable"}
	aux, err := os.ReadFile("/proc/self/auxv")
	if err != nil {
		return h, err
	}
	for i := 0; i+16 <= len(aux); i += 16 {
		if binary.LittleEndian.Uint64(aux[i:i+8]) == 17 {
			h.ClockTicksPerSecond = int64(binary.LittleEndian.Uint64(aux[i+8 : i+16]))
			break
		}
	}
	if h.ClockTicksPerSecond <= 0 || h.ClockTicksPerSecond > 1000000 {
		return h, fmt.Errorf("AT_CLKTCK missing/invalid")
	}
	data, err := os.ReadFile("/proc/sys/kernel/osrelease")
	if err != nil {
		return h, err
	}
	h.Kernel = strings.TrimSpace(string(data))
	data, err = os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return h, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "model name") {
			_, h.CPUModel, _ = strings.Cut(line, ":")
			h.CPUModel = strings.TrimSpace(h.CPUModel)
			break
		}
	}
	data, err = os.ReadFile("/proc/self/status")
	if err != nil {
		return h, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "Cpus_allowed_list:") {
			_, h.Affinity, _ = strings.Cut(line, ":")
			h.Affinity = strings.TrimSpace(h.Affinity)
		}
	}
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
	data, err = os.ReadFile(executable)
	if err != nil {
		return h, err
	}
	sum := sha256.Sum256(data)
	h.ExecutableSHA256 = hex.EncodeToString(sum[:])
	if h.CPUModel == "" || h.Affinity == "" {
		return h, fmt.Errorf("hardware metadata unavailable")
	}
	return h, nil
}
