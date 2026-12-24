package catalog

import (
	_ "embed" // for the generated catalog
	"encoding/json"
	"fmt"
)

//go:embed permit-api.json
var permitAPI []byte

// PermitAPI returns the generated catalog of the Permit API.
func PermitAPI() (File, error) {
	var file File
	if err := json.Unmarshal(permitAPI, &file); err != nil {
		return File{}, fmt.Errorf("catalog: the generated catalog cannot be read: %w", err)
	}
	return file, nil
}
