package verify_test

import (
	"os"
	"testing"

	"github.com/banditmoscow1337/autoCode/eval"
	"github.com/banditmoscow1337/autoCode/ir"
	"github.com/banditmoscow1337/autoCode/verify"
)

func TestCompactInterpreterMatchesNestedAndSharedExpansion(t *testing.T) {
	for _, name := range []string{"max_u4", "nested_blocks", "shared_macro", "add"} {
		raw, err := os.ReadFile("../examples/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		p, err := ir.Decode(raw)
		if err != nil {
			t.Fatal(err)
		}
		a, err := verify.CompileCompact(p)
		if err != nil {
			t.Fatal(err)
		}
		b, err := eval.Compile(p)
		if err != nil {
			t.Fatal(err)
		}
		for x := 0; x < 16; x++ {
			for y := 0; y < 16; y++ {
				u, e := a.Run(x, y)
				v, f := b.Run(x, y)
				if e != nil || f != nil || u != v {
					t.Fatal(name, x, y, u, v, e, f)
				}
			}
		}
		if _, err = a.Run(-1, 0); err == nil {
			t.Fatal("input validation lost")
		}
	}
	if _, err := verify.CompileCompact(nil); err == nil {
		t.Fatal("nil program accepted")
	}
}
