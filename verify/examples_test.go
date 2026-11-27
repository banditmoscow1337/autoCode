package verify

import (
	"github.com/banditmoscow1337/autoCode/tasks"
	"testing"
)

func TestStartingExamples(t *testing.T) {
	values := make([]int, 256)
	for i := range values {
		values[i] = (i/16 + i%16) & 15
	}
	task, err := tasks.New("add", values)
	if err != nil {
		t.Fatal(err)
	}
	examples, err := InitialExamples(task)
	if err != nil {
		t.Fatal(err)
	}
	pairs := [][2]int{{0, 0}, {15, 15}, {0, 15}, {15, 0}, {1, 1}, {7, 8}, {8, 7}, {1, 15}}
	if len(examples) != len(pairs) {
		t.Fatal(examples)
	}
	for i, p := range pairs {
		if examples[i] != (Example{p[0], p[1], (p[0] + p[1]) & 15}) {
			t.Fatal(examples)
		}
	}
	examples[0].Expected = 12
	again, _ := InitialExamples(task)
	if again[0].Expected != 0 {
		t.Fatal("mutable shared examples")
	}
	if _, err := InitialExamples(nil); err == nil {
		t.Fatal("accepted nil task")
	}
}
