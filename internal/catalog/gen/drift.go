package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
)

const (
	// maxReport is the size in bytes from which a report lists no more operations. An issue of
	// GitHub takes 65,536 characters.
	maxReport = 60_000
	// maxName is how much of an operation id or of a path a report has.
	maxName = 200
)

// driftCommand is the command drift PINNED PUBLISHED, which compares the specifications in two
// directories and writes the operations that differ as Markdown. It returns the exit code: 0 when
// none does, 1 when some do and 2 when it did not complete.
func driftCommand(args []string, out, errs io.Writer) int {
	if len(args) != 3 || args[0] != "drift" {
		_, _ = fmt.Fprintln(errs, "usage: gen [drift PINNED PUBLISHED]")
		return 2
	}
	report, err := drift(args[1], args[2])
	if err == nil {
		_, err = io.WriteString(out, report)
	}
	switch {
	case err != nil:
		_, _ = fmt.Fprintln(errs, "gen:", err)
		return 2
	case report != "":
		return 1
	}
	return 0
}

// drift returns the report on the specifications in the directory published, against those of the
// same names in the directory pinned. It is empty when no operation of a catalog differs. What the
// generator makes of the specifications is compared, as they also have examples, some of which are
// other values each time they are published.
func drift(pinned, published string) (string, error) {
	var out strings.Builder
	leftOut := 0
	for _, t := range targets {
		name := filepath.Base(t.spec)
		before, err := operations(filepath.Join(pinned, name), t.paths, false)
		if err != nil {
			return "", fmt.Errorf("the pinned specification %s: %w", name, err)
		}
		after, err := operations(filepath.Join(published, name), t.paths, true)
		if err != nil {
			return "", fmt.Errorf("the published specification %s: %w", name, err)
		}
		leftOut += compare(&out, name, before, after)
	}
	if leftOut > 0 {
		fmt.Fprintf(&out, "\n%d more operations are left out.\n", leftOut)
	}
	return out.String(), nil
}

// described is an operation with everything that the catalog says of it.
type described struct {
	method, path string
	// bundle is the definition as JSON, with the schemas that it reaches.
	bundle []byte
}

// operations returns what the generator makes of the specification in a file, by operation id. With
// lacking, the specification may lack some of paths.
func operations(file string, paths []string, lacking bool) (map[string]described, error) {
	spec, err := os.ReadFile(file) //nolint:gosec // G304: the caller of the command names it.
	if err != nil {
		return nil, err
	}
	if lacking && paths != nil {
		var doc document
		if err = json.Unmarshal(spec, &doc); err != nil {
			return nil, err
		}
		paths = slices.DeleteFunc(slices.Clone(paths), func(path string) bool {
			return len(doc.Paths[path]) == 0
		})
	}
	generated, err := generate(spec, paths)
	if err != nil {
		return nil, err
	}
	var from catalog.File
	if err = json.Unmarshal(generated, &from); err != nil {
		return nil, err
	}
	entries := map[string]catalog.Entry{}
	for _, definition := range from.Operations {
		// The entries play no part here, but New takes no operation without a decision.
		entries[definition.ID] = catalog.Entry{Tier: catalog.TierAdmin, Reason: "not decided here"}
	}
	c, err := catalog.New(from, entries)
	if err != nil {
		return nil, err
	}
	found := map[string]described{}
	for _, definition := range from.Operations {
		line, err := encode(definition)
		if err != nil {
			return nil, err
		}
		bundle, err := c.Bundle(line)
		if err != nil {
			return nil, fmt.Errorf("the operation %q: %w", definition.ID, err)
		}
		found[definition.ID] = described{definition.Method, definition.Path, bundle}
	}
	return found, nil
}

// compare writes to out which operations of the specification with that name differ. It returns how
// many it left out because out is full. The headings, which count the operations, are always there.
func compare(out *strings.Builder, name string, before, after map[string]described) (leftOut int) {
	// An operation that is in both is listed as it is after.
	all := maps.Clone(before)
	maps.Copy(all, after)
	differing := map[string][]string{}
	for _, id := range slices.Sorted(maps.Keys(all)) {
		was, pinned := before[id]
		is, published := after[id]
		switch {
		case !pinned:
			differing["Added"] = append(differing["Added"], id)
		case !published:
			differing["Removed"] = append(differing["Removed"], id)
		case !bytes.Equal(was.bundle, is.bundle):
			differing["Changed"] = append(differing["Changed"], id)
		}
	}
	if len(differing) == 0 {
		return 0
	}
	fmt.Fprintf(out, "\n## `%s`\n", name)
	for _, how := range []string{"Added", "Removed", "Changed"} {
		if len(differing[how]) == 0 {
			continue
		}
		fmt.Fprintf(out, "\n### %s: %d\n\n", how, len(differing[how]))
		for _, id := range differing[how] {
			line := fmt.Sprintf("- `%s`: `%s %s`\n", plain(id), all[id].method, plain(all[id].path))
			if out.Len()+len(line) > maxReport {
				leftOut++
				continue
			}
			out.WriteString(line)
		}
	}
	return leftOut
}

// plain returns an operation id or a path of a specification, which anyone could have written, as
// text that is only text between the backticks of a code span: no mention, no link, no HTML, no
// end of the span or of the line.
func plain(name string) string {
	var out strings.Builder
	for _, r := range name {
		if out.Len() == maxName {
			return out.String() + "..."
		}
		switch {
		case 'a' <= r && r <= 'z', 'A' <= r && r <= 'Z', '0' <= r && r <= '9',
			strings.ContainsRune("_-./{}", r):
			out.WriteRune(r)
		default:
			out.WriteByte('?')
		}
	}
	return out.String()
}
