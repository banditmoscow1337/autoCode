package ir

import (
	"bytes"
	"encoding/json"
	"testing"
)

func FuzzDecode(f *testing.F) {
	d := doubleBlock()
	for _, s := range []ProgramSpec{
		addition(),
		Spec(graph(Word(0))),
		Spec(graph(InputNode("x"), CallNode(ref(d), BV4, 0)), d),
		Spec(chain(13, InputNode("x"))),
	} {
		data, _ := json.Marshal(s)
		f.Add(data)
	}
	f.Add([]byte(`{"graph":{"root":0,"root":1}}`))
	f.Add([]byte(`null`))
	f.Fuzz(func(t *testing.T, data []byte) {
		// Harness budget only; this is not an IR language or file-size limit.
		if len(data) > 65536 {
			return
		}
		p, err := Decode(data)
		if err != nil {
			return
		}
		encoded, err := p.Encode()
		if err != nil {
			t.Fatal(err)
		}
		q, err := Decode(encoded)
		if err != nil {
			t.Fatal(err)
		}
		again, err := q.Encode()
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(encoded, again) || p.StructuralHash() != q.StructuralHash() || p.LibraryDigest() != q.LibraryDigest() || p.ExpandedSize() != q.ExpandedSize() {
			t.Fatal("roundtrip invariant failed")
		}
		expanded, err := New(p.ExpandedSpec())
		if err != nil {
			t.Fatal(err)
		}
		if expanded.StructuralHash() != p.StructuralHash() || expanded.ExpandedSize() != p.ExpandedSize() {
			t.Fatal("expansion invariant failed")
		}
	})
}
