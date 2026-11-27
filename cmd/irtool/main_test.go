package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/banditmoscow1337/autoCode/ir"
)

func fixture(t *testing.T, n int) []byte {
	t.Helper()
	g := ir.GraphSpec{Nodes: []ir.NodeSpec{ir.InputNode("x")}}
	for i := 0; i < n; i++ {
		g.Nodes = append(g.Nodes, ir.Operation(ir.Shl1, i))
		g.Root = i + 1
	}
	p, err := ir.New(ir.Spec(g))
	if err != nil {
		t.Fatal(err)
	}
	data, err := p.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestCommands(t *testing.T) {
	data := fixture(t, 2)
	for _, cmd := range []string{"check", "normalize", "expand", "hash"} {
		t.Run(cmd, func(t *testing.T) {
			var out, errOut bytes.Buffer
			if rc := run([]string{cmd, "-"}, bytes.NewReader(data), &out, &errOut); rc != 0 {
				t.Fatalf("exit %d: %s", rc, errOut.String())
			}
			if !json.Valid(out.Bytes()) || errOut.Len() != 0 {
				t.Fatalf("unexpected output %s %s", out.String(), errOut.String())
			}
			if cmd == "normalize" || cmd == "expand" {
				if _, err := ir.Decode(out.Bytes()); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
	path := filepath.Join(t.TempDir(), "graph.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if run([]string{"check", path}, nil, &out, &errOut) != 0 {
		t.Fatal(errOut.String())
	}
}

func TestCommandFailures(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		input   []byte
		code    int
		message string
	}{
		{"usage", nil, nil, 2, "usage:"},
		{"unknown", []string{"solve", "-"}, nil, 2, "usage:"},
		{"file", []string{"check", filepath.Join(t.TempDir(), "missing.json")}, nil, 1, "error"},
		{"encoding", []string{"check", "-"}, []byte(`null`), 1, "ENCODING"},
		{"size", []string{"check", "-"}, fixture(t, 13), 1, "SIZE_LIMIT"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			if rc := run(tc.args, bytes.NewReader(tc.input), &out, &errOut); rc != tc.code || !strings.Contains(errOut.String(), tc.message) {
				t.Fatalf("exit %d stderr %s", rc, errOut.String())
			}
			if tc.name == "size" && !strings.Contains(out.String(), `"within_size_bound": false`) {
				t.Fatal("missing size diagnostic")
			}
		})
	}
	var out, errOut bytes.Buffer
	if run([]string{"expand", "-"}, bytes.NewReader(fixture(t, 13)), &out, &errOut) != 0 {
		t.Fatal("debug expansion must allow oversized valid graph")
	}
	if run([]string{"check", "-"}, brokenIO{}, &out, &errOut) != 1 {
		t.Fatal("input failure ignored")
	}
	if run([]string{"check", "-"}, bytes.NewReader(fixture(t, 2)), brokenIO{}, &errOut) != 1 {
		t.Fatal("output failure ignored")
	}
}

type brokenIO struct{}

func (brokenIO) Read([]byte) (int, error)  { return 0, errors.New("read failed") }
func (brokenIO) Write([]byte) (int, error) { return 0, errors.New("write failed") }
