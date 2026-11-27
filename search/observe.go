package search

// Observation reports logical milestones without changing candidate order.
// Progress is a checkpoint, not a claim that no work happened since it.
type Observation struct {
	Event string `json:"event"`
	Stats Stats  `json:"stats"`
	Check *Check `json:"check,omitempty"`
}
type Observer func(Observation) error
