package eval

import (
	"bytes"
	_ "embed" // for the tasks
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

//go:embed tasks.json
var tasksFile []byte

// Tasks returns the task set of the evaluation.
func Tasks() ([]Task, error) { return parseTasks(tasksFile) }

// parseTasks reads a task set. A field that a Task does not have is an error.
func parseTasks(data []byte) ([]Task, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var tasks []Task
	if err := decoder.Decode(&tasks); err != nil {
		return nil, fmt.Errorf("eval: the tasks cannot be read: %w", err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("eval: there is more after the tasks")
	}
	return tasks, nil
}
