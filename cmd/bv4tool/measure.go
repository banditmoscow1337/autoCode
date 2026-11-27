package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"github.com/banditmoscow1337/autoCode/experiment"
	"io"
	"os"
	"os/signal"
	"path/filepath"
)

func runMeasured(args []string, out, errOut io.Writer) int {
	f := flag.NewFlagSet("run", flag.ContinueOnError)
	f.SetOutput(errOut)
	configPath := f.String("config", "", "required resource/search configuration")
	dir := f.String("out", "", "required NEW output directory")
	if err := f.Parse(args); err != nil {
		return 2
	}
	if f.NArg() != 1 || *dir == "" {
		return reportError(errOut, fmt.Errorf("usage: bv4tool run -config CONFIG.json -out NEW_DIR TASK.json"))
	}
	if err := os.Mkdir(*dir, 0755); err != nil {
		return reportError(errOut, err)
	}
	journal, err := os.Create(filepath.Join(*dir, "events.jsonl"))
	if err != nil {
		return reportError(errOut, err)
	}
	options := experiment.Options{}
	data, err := os.ReadFile(*configPath)
	if err != nil {
		options.InputFailureReason = "INVALID_RUN_CONFIGURATION"
		options.InputFailureDetail = err.Error()
	} else {
		options.Config, err = experiment.DecodeConfig(data)
		if err != nil {
			options.InputFailureReason = "INVALID_RUN_CONFIGURATION"
			options.InputFailureDetail = err.Error()
		}
	}
	options.TaskJSON, err = os.ReadFile(f.Arg(0))
	if err != nil && options.InputFailureReason == "" {
		options.InputFailureReason = "INVALID_TASK"
		options.InputFailureDetail = err.Error()
	}
	options.Executable, err = os.Executable()
	if err != nil {
		options.InputFailureReason = "WORKER_FAILURE"
		options.InputFailureDetail = err.Error()
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	result := experiment.Run(ctx, options, journal)
	if err := journal.Close(); err != nil {
		return reportError(errOut, err)
	}
	if err := experiment.Export(*dir, result); err != nil {
		return reportError(errOut, err)
	}
	if err := json.NewEncoder(out).Encode(result); err != nil {
		return reportError(errOut, err)
	}
	if !result.JournalComplete {
		return 2
	}
	switch result.Terminal.Status {
	case experiment.Solved:
		return 0
	case experiment.Error:
		return 2
	default:
		return 1
	}
}
