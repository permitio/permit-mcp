package docs

import (
	"embed"
	"io/fs"
	"sync"
)

// content has a file for each page of the docs, about.json and the license of the text.
//
//go:embed content
var content embed.FS

// Load returns the Index of the embedded docs. The first call builds it, which takes a few hundred
// milliseconds, and the others return the same one.
func Load() (*Index, error) { return load() }

var load = sync.OnceValues(func() (*Index, error) {
	files, err := fs.Sub(content, "content")
	if err != nil {
		return nil, err
	}
	return New(files)
})
