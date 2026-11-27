package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/banditmoscow1337/autoCode/training"
)

func runTraining(args []string, out, errOut io.Writer) int {
	f := flag.NewFlagSet("train", flag.ContinueOnError)
	f.SetOutput(errOut)
	config := f.String("config", "", "required fixed training recipe and A resource limits")
	dataset := f.String("dataset", "", "public dataset directory")
	dir := f.String("out", "", "new corpus/model output directory")
	seed := f.Int64("seed", -1, "override train seed from the dataset")
	if err := f.Parse(args); err != nil {
		return 2
	}
	if f.NArg() != 0 || *config == "" || *dataset == "" || *dir == "" {
		return reportError(errOut, fmt.Errorf("usage: bv4tool train -config CONFIG.json -dataset DATASET_DIR -out NEW_DIR [-seed N]"))
	}
	data, err := os.ReadFile(*config)
	if err != nil {
		return reportError(errOut, err)
	}
	c, err := training.DecodeConfig(data)
	if err != nil {
		return reportError(errOut, err)
	}
	f.Visit(func(flag *flag.Flag) {
		if flag.Name == "seed" {
			c.Run.Seed = *seed
		}
	})
	exe, err := os.Executable()
	if err != nil {
		return reportError(errOut, err)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	r, err := training.Run(ctx, training.Options{Config: c, DatasetDir: *dataset, OutputDir: *dir, Executable: exe, Progress: errOut})
	if encodeErr := json.NewEncoder(out).Encode(r); encodeErr != nil {
		return reportError(errOut, encodeErr)
	}
	if err != nil {
		return reportError(errOut, err)
	}
	return 0
}

func runTrainingAudit(args []string, out, errOut io.Writer) int {
	if len(args) != 1 {
		return reportError(errOut, fmt.Errorf("usage: bv4tool audit-training CORPUS_DIR"))
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	r, err := training.Audit(ctx, args[0])
	if err != nil {
		return reportError(errOut, err)
	}
	if err = json.NewEncoder(out).Encode(r); err != nil {
		return reportError(errOut, err)
	}
	return 0
}
