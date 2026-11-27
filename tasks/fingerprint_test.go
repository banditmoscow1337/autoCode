package tasks

import "testing"

func TestFunctionFingerprintIsSemanticAndNameIndependent(t *testing.T) {
	values := make([]int, InputCount)
	a, _ := New("train/name", values)
	b, _ := New("test/renamed", values)
	x, _ := a.FunctionFingerprint()
	y, _ := b.FunctionFingerprint()
	// Independent SHA-256 fixture: domain + semantics + 256 zero bytes.
	if x != "68caa17d31b092a7bec30bad6f7cc897fefe3c6d428392860897690187407033" || x != y {
		t.Fatal("function fingerprint depends on identity or encoding", x, y)
	}
	d1, _ := a.Digest()
	d2, _ := b.Digest()
	if d1 == d2 {
		t.Fatal("existing task digest lost task identity")
	}
	values[255] = 1
	c, _ := New("train/name", values)
	z, _ := c.FunctionFingerprint()
	if x == z {
		t.Fatal("last input omitted from function fingerprint")
	}
	for _, bad := range []*Task{nil, {}} {
		if _, err := bad.FunctionFingerprint(); err == nil {
			t.Fatal("uninitialized task accepted")
		}
	}
}
