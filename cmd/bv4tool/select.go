package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/banditmoscow1337/autoCode/selection"
)

func runSelection(command string, args []string, out, errOut io.Writer) int {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(errOut)
	corpus := f.String("corpus", "", "original stage-7 corpus")
	pool := f.String("pool", "", "audited stage-8 pool directory")
	dataset := f.String("dataset", "", "corpus-bound dataset, required for D")
	config, dir := "", ""
	if command == "select" {
		f.StringVar(&config, "config", "", "selection config")
		f.StringVar(&dir, "out", "", "new output directory")
	}
	if err := f.Parse(args); err != nil {
		return 2
	}
	if *corpus == "" || *pool == "" || command == "select" && (config == "" || dir == "" || f.NArg() != 0) || command == "audit-selection" && f.NArg() != 1 {
		return reportError(errOut, fmt.Errorf("usage: bv4tool %s -corpus CORPUS -pool POOL [-dataset DATASET] %s", command, map[string]string{"select": "-config CONFIG -out NEW_DIR", "audit-selection": "SELECTION_DIR"}[command]))
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	var summary selection.Summary
	var err error
	if command == "audit-selection" {
		summary, err = selection.Audit(ctx, *corpus, *pool, *dataset, f.Arg(0))
	} else {
		var raw []byte
		raw, err = os.ReadFile(config)
		if err == nil {
			var cfg selection.Config
			cfg, err = selection.DecodeConfig(raw)
			if err == nil {
				summary, err = selection.Run(ctx, selection.Options{Config: cfg, CorpusDir: *corpus, PoolDir: *pool, DatasetDir: *dataset, OutputDir: dir, Progress: errOut})
			}
		}
	}
	if err != nil {
		return reportError(errOut, err)
	}
	if err = json.NewEncoder(out).Encode(summary); err != nil {
		return reportError(errOut, err)
	}
	return 0
}
