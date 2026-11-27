package search

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

func TestObserverPreservesSearchAndOwnsCopies(t *testing.T) {
	task := fixture(t, "add")
	cfg := DefaultConfig()
	plain, err := Solve(context.Background(), task, cfg)
	if err != nil {
		t.Fatal(err)
	}
	var events []string
	observed, err := SolveObserved(context.Background(), task, cfg, func(o Observation) error {
		events = append(events, o.Event)
		if o.Check != nil {
			o.Check.Verification.Event = "tampered"
			o.Check.Graph.Graph.Nodes[0].Input = "tampered"
		}
		return nil
	})
	if err != nil || !reflect.DeepEqual(plain, observed) {
		t.Fatal("observer changed result", err)
	}
	if len(events) < 3 {
		t.Fatal("missing observations")
	}
	r, err := SolveObserved(context.Background(), task, cfg, func(o Observation) error { return errors.New("observer failed") })
	if err == nil || r.Outcome != Failed || r.Solution != nil {
		t.Fatal("observer failure accepted")
	}
}
