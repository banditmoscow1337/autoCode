package tasks

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func fixture(t *testing.T) *Task {
	t.Helper()
	v := make([]int, 256)
	v[0] = 7
	task, err := New("fixture", v)
	if err != nil {
		t.Fatal(err)
	}
	return task
}
func TestCompleteImmutableTask(t *testing.T) {
	v := make([]int, 256)
	for i := range v {
		v[i] = (i/16 + i%16) % 16
	}
	task, err := New("sum", v)
	if err != nil {
		t.Fatal(err)
	}
	before, _ := task.Encode()
	digest, _ := task.Digest()
	v[0] = 15
	copy, _ := task.Outputs()
	copy[0] = 15
	s, _ := task.Spec()
	s.ExpectedOutputs[0] = 15
	after, _ := task.Encode()
	if !bytes.Equal(before, after) {
		t.Fatal("external mutation")
	}
	q, err := Decode(before)
	if err != nil {
		t.Fatal(err)
	}
	again, _ := q.Encode()
	qd, _ := q.Digest()
	if !bytes.Equal(before, again) || digest != qd || len(digest) != 64 || q.ID() != "sum" {
		t.Fatal("roundtrip")
	}
	values, _ := q.Outputs()
	for x := 0; x < 16; x++ {
		for y := 0; y < 16; y++ {
			if int(values[16*x+y]) != (x+y)%16 {
				t.Fatal("indexing")
			}
		}
	}
}
func TestInvalidTaskSpecifications(t *testing.T) {
	for _, size := range []int{0, 1, 255, 257} {
		if _, err := New("bad", make([]int, size)); err == nil {
			t.Fatal("length accepted", size)
		}
	}
	for _, value := range []int{-1, 16, 1 << 30} {
		v := make([]int, 256)
		v[255] = value
		if _, err := New("bad", v); err == nil {
			t.Fatal("range accepted")
		}
	}
	if _, err := New(" \n", make([]int, 256)); err == nil {
		t.Fatal("blank ID")
	}
	base, _ := fixture(t).Spec()
	for i := 0; i < 4; i++ {
		s := base
		switch i {
		case 0:
			s.SchemaVersion = "2"
		case 1:
			s.ProtocolID = "other"
		case 2:
			s.ProtocolVersion = "2"
		case 3:
			s.SemanticsID = "other"
		}
		if _, err := FromSpec(s); err == nil {
			t.Fatal("unknown version")
		}
	}
	for _, task := range []*Task{nil, {}} {
		if task.Validate() == nil {
			t.Fatal("uninitialized task")
		}
		if _, err := task.Outputs(); err == nil {
			t.Fatal("outputs")
		}
		if _, err := task.Spec(); err == nil {
			t.Fatal("spec")
		}
		if _, err := task.Encode(); err == nil {
			t.Fatal("encode")
		}
		if _, err := task.Digest(); err == nil {
			t.Fatal("digest")
		}
	}
}
func TestStrictTaskJSON(t *testing.T) {
	b, _ := fixture(t).Encode()
	base := string(b)
	cases := []string{"", `null`, `[]`, base + ` {}`, strings.Replace(base, `"task_id":"fixture",`, "", 1), strings.Replace(base, `"task_id":"fixture"`, `"task_id":"fixture","task_id":"duplicate"`, 1), strings.Replace(base, `"task_id"`, `"Task_ID"`, 1), strings.Replace(base, `"task_id":"fixture"`, `"task_id":null`, 1), strings.Replace(base, `"task_id":"fixture"`, `"task_id":"fixture","unknown":1`, 1)}
	for _, bad := range []string{"true", "7.0", "7e0", "\"7\"", "null", "-1", "16"} {
		cases = append(cases, strings.Replace(base, `"expected_outputs":[7`, `"expected_outputs":[`+bad, 1))
	}
	for _, data := range cases {
		if _, err := Decode([]byte(data)); err == nil {
			t.Fatal("accepted malformed task:", data)
		}
	}
}
func FuzzTaskDecode(f *testing.F) {
	v := make([]int, 256)
	task, _ := New("zero", v)
	data, _ := task.Encode()
	f.Add(data)
	f.Add([]byte(`null`))
	f.Add([]byte(`{"expected_outputs":[0]}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 65536 {
			return
		}
		task, err := Decode(data)
		if err != nil {
			return
		}
		b, err := task.Encode()
		if err != nil {
			t.Fatal(err)
		}
		if !json.Valid(b) {
			t.Fatal("invalid encoding")
		}
		q, err := Decode(b)
		if err != nil {
			t.Fatal(err)
		}
		again, _ := q.Encode()
		a, _ := task.Digest()
		c, _ := q.Digest()
		if !bytes.Equal(b, again) || a != c {
			t.Fatal("roundtrip changed task")
		}
	})
}
