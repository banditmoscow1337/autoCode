package verify

import "github.com/banditmoscow1337/autoCode/tasks"

// Example is an observation supplied by the checker, not a reference program.
type Example struct {
	X        int `json:"x"`
	Y        int `json:"y"`
	Expected int `json:"expected"`
}

// InitialExamples fixes the same eight inputs for every stage-4 search.
func InitialExamples(task *tasks.Task) ([]Example, error) {
	outputs, err := task.Outputs()
	if err != nil {
		return nil, err
	}
	pairs := [][2]int{{0, 0}, {15, 15}, {0, 15}, {15, 0}, {1, 1}, {7, 8}, {8, 7}, {1, 15}}
	result := make([]Example, 0, len(pairs))
	for _, p := range pairs {
		result = append(result, Example{p[0], p[1], int(outputs[16*p[0]+p[1]])})
	}
	return result, nil
}
