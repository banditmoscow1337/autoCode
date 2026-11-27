package experiment

import (
	"encoding/json"
	"io"
	"time"
)

type journal struct {
	encoder  *json.Encoder
	id       string
	sequence uint64
	start    time.Time
	err      error
}

func (j *journal) write(kind string, data any) error {
	if j.err != nil {
		return j.err
	}
	j.sequence++
	j.err = j.encoder.Encode(struct {
		SchemaVersion string `json:"schema_version"`
		RunID         string `json:"run_id"`
		Sequence      uint64 `json:"sequence"`
		Event         string `json:"event"`
		WallNS        int64  `json:"wall_ns"`
		Data          any    `json:"data"`
	}{"1.0.0", j.id, j.sequence, kind, time.Since(j.start).Nanoseconds(), data})
	return j.err
}
func newJournal(w io.Writer, id string, start time.Time) *journal {
	if w == nil {
		w = io.Discard
	}
	return &journal{encoder: json.NewEncoder(w), id: id, start: start}
}
