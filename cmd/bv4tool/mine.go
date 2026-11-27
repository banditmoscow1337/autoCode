package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/banditmoscow1337/autoCode/library"
)

func runLibrary(command string, args []string, out, errOut io.Writer) int {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(errOut)
	var config, corpus, dir, pool, block *string
	switch command {
	case "mine":
		config = f.String("config", "", "required mining config")
		corpus = f.String("corpus", "", "audited stage-7 training directory")
		dir = f.String("out", "", "new pool output directory")
	case "audit-library":
		corpus = f.String("corpus", "", "original stage-7 training directory")
	case "apply-block":
		pool = f.String("pool", "", "checked pool.json")
		block = f.String("block", "", "block ID")
		dir = f.String("out", "", "new output directory")
	case "block-demo":
		dir = f.String("out", "", "new engineering-control output directory")
	}
	if err := f.Parse(args); err != nil {
		return 2
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	var result any
	var err error
	switch command {
	case "mine":
		if f.NArg() != 0 || *config == "" || *corpus == "" || *dir == "" {
			return reportError(errOut, fmt.Errorf("usage: bv4tool mine -config CONFIG.json -corpus CORPUS_DIR -out NEW_DIR"))
		}
		var data []byte
		data, err = os.ReadFile(*config)
		if err == nil {
			var cfg library.Config
			cfg, err = library.DecodeConfig(data)
			if err == nil {
				result, err = library.Run(ctx, cfg, *corpus, *dir)
			}
		}
	case "audit-library":
		if f.NArg() != 1 || *corpus == "" {
			return reportError(errOut, fmt.Errorf("usage: bv4tool audit-library -corpus CORPUS_DIR POOL_DIR"))
		}
		result, err = library.Audit(ctx, *corpus, f.Arg(0))
	case "apply-block":
		if f.NArg() != 1 || *pool == "" || *block == "" || *dir == "" {
			return reportError(errOut, fmt.Errorf("usage: bv4tool apply-block -pool POOL.json -block ID -out NEW_DIR GRAPH.json"))
		}
		result, err = library.ApplyFile(ctx, *pool, *block, f.Arg(0), *dir)
	case "block-demo":
		if f.NArg() != 0 || *dir == "" {
			return reportError(errOut, fmt.Errorf("usage: bv4tool block-demo -out NEW_DIR"))
		}
		result, err = library.Demo(ctx, *dir)
	}
	if err != nil {
		return reportError(errOut, err)
	}
	if err = json.NewEncoder(out).Encode(result); err != nil {
		return reportError(errOut, err)
	}
	return 0
}
