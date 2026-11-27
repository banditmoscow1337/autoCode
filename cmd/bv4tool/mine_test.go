package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/banditmoscow1337/autoCode/library"
)

func TestBlockDemoAndApplyCLI(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "demo")
	var out, stderr bytes.Buffer
	if code := run([]string{"block-demo", "-out", dir}, &out, &stderr); code != 0 {
		t.Fatal(code, stderr.String())
	}
	var demo library.DemoResult
	if err := json.Unmarshal(out.Bytes(), &demo); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(t.TempDir(), "applied")
	out.Reset()
	args := []string{"apply-block", "-pool", filepath.Join(dir, "pool.json"), "-block", demo.ExtractedBlock, "-out", output, filepath.Join(dir, "target.json")}
	if code := run(args, &out, &stderr); code != 0 {
		t.Fatal(code, stderr.String())
	}
	a, _ := os.ReadFile(filepath.Join(output, "expanded.json"))
	b, _ := os.ReadFile(filepath.Join(dir, "target.json"))
	if !bytes.Equal(a, b) {
		t.Fatal("expanded graph differs")
	}
	out.Reset()
	if code := run(args, &out, &stderr); code != 2 {
		t.Fatal("overwrote existing output", code)
	}
	for _, args := range [][]string{{"mine"}, {"audit-library"}, {"apply-block"}, {"block-demo"}, {"mine", "-unknown"}} {
		out.Reset()
		stderr.Reset()
		if code := run(args, &out, &stderr); code != 2 || out.Len() != 0 {
			t.Fatal(args, code)
		}
	}
}
