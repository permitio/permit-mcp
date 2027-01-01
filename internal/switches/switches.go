// Package switches reads the file with which whoever runs the server turns off changes and says
// which organizations may use it. An edit of the file counts without a restart.
package switches

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"slices"
	"sync/atomic"
	"time"
	"uuid"
)

const (
	// readEvery is how long an edit of the file waits at most.
	readEvery = 10 * time.Second
	// maxSize is the size of the largest file in bytes. It has room for 1,000 organizations.
	maxSize = 64 << 10
	// everybody stands for every organization.
	everybody = "*"
)

// What can be wrong with a file. This goes to the log, so it says nothing of the content.
var (
	errTooLarge = errors.New("it is larger than 64 KiB")
	errFields   = errors.New(`it is not a JSON object with exactly the fields "changes", which is` +
		` true or false, and "organizations", which is a list of texts`)
	errOrganizations = errors.New(`"organizations" is neither a list of ids nor "*" alone`)
)

// File answers what the switches in a file say. When the file is missing or wrong, the last ones
// that were right hold.
type File struct {
	path   string
	logger *slog.Logger
	// now has the switches that hold.
	now atomic.Pointer[state]
	// stop is closed to end the reading, and ended is when it has ended.
	stop, ended chan struct{}
}

// state is what one file says. Nothing changes it, as any number of calls read it at once.
type state struct {
	changes       bool
	everybody     bool
	organizations map[uuid.UUID]bool
}

// Open reads the file at path, and then again and again until Close. It fails when there is no
// right file, so that a server does not start with other switches than the ones that are meant.
func Open(path string, logger *slog.Logger) (*File, error) {
	_, first, err := read(path)
	if err != nil {
		return nil, err
	}
	f := &File{
		path: path, logger: logger, stop: make(chan struct{}), ended: make(chan struct{}),
	}
	f.set(first)
	go f.keepReading()
	return f, nil
}

// Close ends the reading, and returns when it has ended. After that everything is off, as nobody
// could turn it off any more. A File is closed once.
func (f *File) Close() {
	close(f.stop)
	<-f.ended
	f.now.Store(new(state))
}

// Changes reports whether changes may be planned and applied.
func (f *File) Changes() bool {
	return f.now.Load().changes
}

// Serves reports whether the members of the organization may use the server.
func (f *File) Serves(organization uuid.UUID) bool {
	return f.now.Load().serves(organization)
}

// MayChange reports whether one file says both: that changes may be planned and applied, and that
// the members of the organization may use the server.
func (f *File) MayChange(organization uuid.UUID) bool {
	now := f.now.Load()
	return now.changes && now.serves(organization)
}

func (s *state) serves(organization uuid.UUID) bool {
	return s.everybody || s.organizations[organization]
}

// keepReading reads the file until Close. It compares what the file says and not its time or size,
// as Kubernetes updates a mounted file by leading a link elsewhere.
func (f *File) keepReading() {
	defer close(f.ended)
	ticker := time.NewTicker(readEvery)
	defer ticker.Stop()
	// These are why the file was wrong when it was read last, and what it said.
	wrong, refused := "", []byte(nil)
	for {
		select {
		case <-f.stop:
			return
		case <-ticker.C:
		}
		text, next, err := read(f.path)
		if err != nil {
			// An edit that is wrong for the same reason as the one before gets a line too.
			if reason := err.Error(); reason != wrong || !bytes.Equal(text, refused) {
				wrong, refused = reason, text
				f.logger.Warn("the switches cannot be read, so the last ones hold",
					"reason", reason)
			}
			continue
		}
		if wrong != "" || !next.equal(f.now.Load()) {
			f.set(next)
		}
		wrong, refused = "", nil
	}
}

func (f *File) set(s *state) {
	f.now.Store(s)
	f.logger.Info("the switches are set", "changes", s.changes,
		"organizations", len(s.organizations), "every_organization", s.everybody)
}

func (s *state) equal(other *state) bool {
	return s.changes == other.changes && s.everybody == other.everybody &&
		maps.Equal(s.organizations, other.organizations)
}

// read returns what the file at path says, also as the text that was read when that is wrong.
func read(path string) ([]byte, *state, error) {
	file, err := os.Open(path) //nolint:gosec // whoever runs the server names the file
	if err != nil {
		return nil, nil, withoutPath(err)
	}
	defer file.Close()
	text, err := io.ReadAll(io.LimitReader(file, maxSize+1))
	if err != nil {
		return nil, nil, withoutPath(err)
	}
	if len(text) > maxSize {
		return text, nil, errTooLarge
	}
	s, err := parse(text)
	return text, s, err
}

func withoutPath(err error) error {
	if failed, ok := errors.AsType[*fs.PathError](err); ok {
		return failed.Err
	}
	return err
}

func parse(text []byte) (*state, error) {
	// A field that is missing or null leaves a nil.
	var file struct {
		Changes       *bool    `json:"changes"`
		Organizations []string `json:"organizations"`
	}
	// Version 2 of the package also refuses a name that comes twice or in another case, and
	// anything after the object. Its error is dropped because it can quote the file.
	err := json.Unmarshal(text, &file, json.RejectUnknownMembers(true))
	if err != nil || file.Changes == nil || file.Organizations == nil {
		return nil, errFields
	}
	s := &state{changes: *file.Changes, organizations: map[uuid.UUID]bool{}}
	if slices.Equal(file.Organizations, []string{everybody}) {
		s.everybody = true
		return s, nil
	}
	for _, entry := range file.Organizations {
		id, err := uuid.Parse(entry)
		if err != nil || id == uuid.Nil() {
			return nil, errOrganizations
		}
		s.organizations[id] = true
	}
	return s, nil
}
