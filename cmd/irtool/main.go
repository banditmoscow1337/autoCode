// irtool inspects stage-2 graphs. It does not evaluate or search for programs.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/banditmoscow1337/autoCode/ir"
)

func main() { os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)) }

func run(args []string, in io.Reader, out, errOut io.Writer) int {
	if len(args) != 2 || (args[0] != "check" && args[0] != "normalize" && args[0] != "expand" && args[0] != "hash") {
		fmt.Fprintln(errOut, "usage: irtool {check|normalize|expand|hash} FILE.json\nUse - for stdin. Only check enforces the expanded size bound.")
		return 2
	}
	var data []byte
	var err error
	if args[1] == "-" {
		data, err = io.ReadAll(in)
	} else {
		data, err = os.ReadFile(args[1])
	}
	if err != nil {
		return reportError(errOut, err)
	}
	p, err := ir.Decode(data)
	if err != nil {
		return reportError(errOut, err)
	}
	write := func(v any) int {
		e := json.NewEncoder(out)
		e.SetIndent("", "  ")
		if err := e.Encode(v); err != nil {
			return reportError(errOut, err)
		}
		return 0
	}
	switch args[0] {
	case "normalize":
		return write(p.Spec())
	case "expand":
		return write(p.ExpandedSpec())
	case "hash":
		return write(map[string]string{"structural_hash": p.StructuralHash(), "library_digest": p.LibraryDigest()})
	default:
		sizeErr := p.CheckSize()
		summary := struct {
			Schema        string `json:"schema_version"`
			Semantics     string `json:"semantics_id"`
			Valid         bool   `json:"structurally_valid"`
			Admissible    bool   `json:"within_size_bound"`
			Size          int    `json:"expanded_size"`
			Bound         int    `json:"max_expanded_size"`
			CompactNodes  int    `json:"compact_nodes"`
			ExpandedNodes int    `json:"expanded_nodes"`
			Hash          string `json:"structural_hash"`
			Library       string `json:"library_digest"`
		}{ir.SchemaVersion, ir.SemanticsID, true, sizeErr == nil, p.ExpandedSize(), ir.MaxExpandedSize, p.Compact().Len(), p.Expanded().Len(), p.StructuralHash(), p.LibraryDigest()}
		if status := write(summary); status != 0 {
			return status
		}
		if sizeErr != nil {
			return reportError(errOut, sizeErr)
		}
		return 0
	}
}

func reportError(w io.Writer, err error) int {
	var v *ir.Error
	if errors.As(err, &v) {
		_ = json.NewEncoder(w).Encode(map[string]any{"error": v})
	} else {
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
	}
	return 1
}
