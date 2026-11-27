package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"time"

	"github.com/banditmoscow1337/autoCode/search"
	"github.com/banditmoscow1337/autoCode/tasks"
)

func runSolve(args []string, out, errOut io.Writer) int {
	f := flag.NewFlagSet("solve", flag.ContinueOnError)
	f.SetOutput(errOut)
	configFile := f.String("config", "", "strict JSON search configuration")
	maxOps := f.Int("max-ops", -1, "override maximum primitive operations (0..12; default 3)")
	wall := f.Duration("wall-timeout", 30*time.Second, "wall-clock safeguard, NOT a CPU limit")
	dir := f.String("out", "", "new output directory for result, log and solution")
	if err := f.Parse(args); err != nil {
		return 2
	}
	if f.NArg() != 1 {
		return reportError(errOut, fmt.Errorf("usage: bv4tool solve [flags] TASK.json"))
	}
	cfg := search.DefaultConfig()
	if *configFile != "" {
		data, err := os.ReadFile(*configFile)
		if err != nil {
			return reportError(errOut, err)
		}
		cfg, err = search.DecodeConfig(data)
		if err != nil {
			return reportError(errOut, err)
		}
	}
	maxOpsProvided := false
	f.Visit(func(f *flag.Flag) {
		if f.Name == "max-ops" {
			maxOpsProvided = true
		}
	})
	if maxOpsProvided {
		cfg.MaxOperations = *maxOps
	}
	if err := cfg.Validate(); err != nil {
		return reportError(errOut, err)
	}
	if *wall <= 0 {
		return reportError(errOut, fmt.Errorf("wall-timeout must be positive"))
	}
	data, err := os.ReadFile(f.Arg(0))
	if err != nil {
		return reportError(errOut, err)
	}
	task, err := tasks.Decode(data)
	if err != nil {
		return reportError(errOut, err)
	}
	// Exclusive directory creation avoids mistaking an old graph for a new
	// stopped run's solution. Interrupted/error runs still get result evidence.
	if *dir != "" {
		if err := os.Mkdir(*dir, 0755); err != nil {
			return reportError(errOut, err)
		}
	}
	parent, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(parent, *wall)
	defer cancel()
	result, solveErr := search.Solve(ctx, task, cfg)
	envelope := struct {
		WallTimeoutNS int64 `json:"wall_timeout_ns"`
		search.Result
	}{int64(*wall), result}
	encoded, err := json.Marshal(envelope)
	if err != nil {
		return reportError(errOut, err)
	}
	encoded = append(encoded, '\n')
	if *dir != "" {
		if err = os.WriteFile(filepath.Join(*dir, "result.json"), encoded, 0644); err != nil {
			return reportError(errOut, err)
		}
		log, err := os.Create(filepath.Join(*dir, "search.jsonl"))
		if err != nil {
			return reportError(errOut, err)
		}
		logErr := search.WriteLog(log, result)
		closeErr := log.Close()
		if logErr != nil {
			return reportError(errOut, logErr)
		}
		if closeErr != nil {
			return reportError(errOut, closeErr)
		}
		if result.Solution != nil {
			graph, err := json.Marshal(result.Solution)
			if err != nil {
				return reportError(errOut, err)
			}
			if err = os.WriteFile(filepath.Join(*dir, "solution.json"), append(graph, '\n'), 0644); err != nil {
				return reportError(errOut, err)
			}
		}
	}
	if _, err = out.Write(encoded); err != nil {
		return reportError(errOut, err)
	}
	if solveErr != nil {
		return reportError(errOut, solveErr)
	}
	if result.Outcome == search.Found {
		return 0
	}
	return 1
}
