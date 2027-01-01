package eval

import (
	"bytes"
	_ "embed" // for the tasks
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
)

// groupTools are the tasks that measure the choice among the tools.
const groupTools = "tools"

//go:embed tasks.json
var toolsTasks []byte

//go:embed docs.json
var docsTasks []byte

// surfacesOf says which surfaces the tasks of a group run on.
var surfacesOf = map[string][]string{
	groupTools:   {surfaceServer, surfaceWithoutDocs, surfaceBaseline},
	groupDocs:    {surfaceServer},
	groupPlanted: {surfaceWrites},
}

// runsOn says that the task runs on the surface with that name.
func (t Task) runsOn(surface string) bool { return slices.Contains(surfacesOf[t.Group], surface) }

// Tasks returns the task set of the evaluation, one group after the other.
func Tasks() ([]Task, error) {
	var all []Task
	for _, file := range []struct {
		group string
		data  []byte
	}{{groupTools, toolsTasks}, {groupDocs, docsTasks}, {groupPlanted, plantedTasks}} {
		tasks, err := parseTasks(file.group, file.data)
		if err != nil {
			return nil, err
		}
		all = append(all, tasks...)
	}
	return all, nil
}

// parseTasks reads the tasks of a group. A field that a Task does not have is an error.
func parseTasks(group string, data []byte) ([]Task, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var tasks []Task
	if err := decoder.Decode(&tasks); err != nil {
		return nil, fmt.Errorf("eval: the tasks cannot be read: %w", err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("eval: there is more after the tasks")
	}
	for i := range tasks {
		tasks[i].Group = group
	}
	return tasks, nil
}
