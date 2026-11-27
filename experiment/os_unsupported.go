//go:build (!linux || !amd64) && !darwin

package experiment

import (
	"fmt"
	"os"
)

const osCollectorID = "unsupported"

type usage struct{ user, system, peak int64 }

func (u usage) cpu() int64 { return u.user + u.system }
func unsupported() error {
	return fmt.Errorf("stage-5 resource collector requires Linux amd64 (procfs) or macOS (libproc)")
}
func osUsage() (usage, error)                                      { return usage{}, unsupported() }
func osObserve(ProcessIdentity, int64) (int64, int64, error)       { return 0, 0, unsupported() }
func osSelfIdentity() (ProcessIdentity, error)                     { return ProcessIdentity{}, unsupported() }
func osVerifyIdentity(ProcessIdentity, ProcessIdentity, int) error { return unsupported() }
func osWorkerLimit(int64) error                                    { return unsupported() }
func osExit(*os.ProcessState) (usage, string, error)               { return usage{}, "", unsupported() }
func osHardware(string, int) (Hardware, error)                     { return Hardware{}, unsupported() }
