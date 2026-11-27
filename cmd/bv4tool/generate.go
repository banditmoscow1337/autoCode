package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"

	"github.com/banditmoscow1337/autoCode/tasks/dataset"
)

type pathsFlag []string

func (p *pathsFlag) String() string         { return strings.Join(*p, ",") }
func (p *pathsFlag) Set(value string) error { *p = append(*p, value); return nil }

func runGenerate(args []string, out, errOut io.Writer) int {
	f := flag.NewFlagSet("generate", flag.ContinueOnError)
	f.SetOutput(errOut)
	config := f.String("config", "", "strict generator config")
	dir := f.String("out", "", "new dataset directory")
	var exclude pathsFlag
	f.Var(&exclude, "exclude", "audited pilot dataset directory; repeat for every pilot version")
	if err := f.Parse(args); err != nil {
		return 2
	}
	if *config == "" || *dir == "" || f.NArg() != 0 {
		return reportError(errOut, fmt.Errorf("usage: bv4tool generate -config CONFIG.json -out NEW_DIR [-exclude PILOT_DIR ...]"))
	}
	if _, err := os.Lstat(*dir); err == nil {
		return reportError(errOut, fmt.Errorf("output directory already exists"))
	} else if !os.IsNotExist(err) {
		return reportError(errOut, err)
	}
	data, err := os.ReadFile(*config)
	if err != nil {
		return reportError(errOut, err)
	}
	c, err := dataset.DecodeConfig(data)
	if err != nil {
		return reportError(errOut, err)
	}
	pilots := []*dataset.Bundle{}
	for _, path := range exclude {
		p, err := dataset.Read(path)
		if err != nil {
			return reportError(errOut, err)
		}
		pilots = append(pilots, p)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	b, err := dataset.Generate(ctx, c, pilots...)
	if err != nil {
		return reportError(errOut, err)
	}
	audit, err := dataset.Audit(ctx, append(pilots, b)...)
	if err != nil {
		return reportError(errOut, err)
	}
	if err = dataset.Write(*dir, b); err != nil {
		return reportError(errOut, err)
	}
	return writeDatasetJSON(out, errOut, struct {
		SchemaVersion string              `json:"schema_version"`
		DatasetID     string              `json:"dataset_id"`
		BundleDigest  string              `json:"bundle_digest"`
		TaskCount     int                 `json:"task_count"`
		Audit         dataset.AuditResult `json:"audit"`
	}{dataset.SchemaVersion, c.DatasetID, b.Digest(), len(b.Records), audit})
}

func runDatasetAudit(args []string, out, errOut io.Writer) int {
	if len(args) == 0 {
		return reportError(errOut, fmt.Errorf("usage: bv4tool audit-dataset DATASET_DIR [PILOT_DIR ...]"))
	}
	bundles := []*dataset.Bundle{}
	for _, path := range args {
		b, err := dataset.Read(path)
		if err != nil {
			return reportError(errOut, err)
		}
		bundles = append(bundles, b)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	result, err := dataset.Audit(ctx, bundles...)
	if err != nil {
		return reportError(errOut, err)
	}
	return writeDatasetJSON(out, errOut, result)
}
func writeDatasetJSON(out, errOut io.Writer, value any) int {
	e := json.NewEncoder(out)
	e.SetIndent("", "  ")
	if err := e.Encode(value); err != nil {
		return reportError(errOut, err)
	}
	return 0
}
