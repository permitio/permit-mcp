// Package switches reads the file with which whoever runs the server turns off changes, says which
// organizations may use it, and shuts out an organization or a member. An edit of the file counts
// without a restart.
package switches

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"slices"
	"strings"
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
	errBlocked       = errors.New(`"blocked" is not a JSON object with no other fields than` +
		` "organizations", which is a list of ids, and "members", which is a list of texts that` +
		` are neither empty nor "*" and have no white space around them`)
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
	// These two are nil when the file does not have the field blocked.
	blockedOrganizations map[uuid.UUID]bool
	blockedMembers       map[string]bool
	// blockedIDs are those of blockedMembers that are UUIDs, as the ids of members at Permit are.
	// The nil UUID is never one of them, as it stands for an id that is not known.
	blockedIDs map[uuid.UUID]bool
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
// could turn it off any more, and whoever is blocked stays so. A File is closed once.
func (f *File) Close() {
	close(f.stop)
	<-f.ended
	last := f.now.Load()
	f.now.Store(&state{blockedMembers: last.blockedMembers, blockedIDs: last.blockedIDs})
}

// Changes reports whether changes may be planned and applied.
func (f *File) Changes() bool {
	return f.now.Load().changes
}

// Serves reports whether the members of the organization may use the server. One that is blocked
// may not, whatever the list says.
func (f *File) Serves(organization uuid.UUID) bool {
	return f.now.Load().serves(organization)
}

// Blocks reports whether a member may not use the server at all. login is the sub of their token,
// which has to match to the letter. id is theirs at Permit, which is the same with every login, or
// the nil UUID when it is not known.
func (f *File) Blocks(login string, id uuid.UUID) bool {
	return f.now.Load().blocks(login, id)
}

// MayChange reports whether one file says all of this: that changes may be planned and applied,
// that the members of the organization may use the server, and that this member is not blocked.
func (f *File) MayChange(organization uuid.UUID, login string, id uuid.UUID) bool {
	now := f.now.Load()
	return now.changes && now.serves(organization) && !now.blocks(login, id)
}

func (s *state) serves(organization uuid.UUID) bool {
	return (s.everybody || s.organizations[organization]) && !s.blockedOrganizations[organization]
}

func (s *state) blocks(login string, id uuid.UUID) bool {
	return s.blockedMembers[login] || s.blockedIDs[id]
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
	said := []any{
		"changes", s.changes,
		"organizations", len(s.organizations), "every_organization", s.everybody,
	}
	if s.blockedMembers != nil {
		// An id with a typing mistake is missing in the last number, which nothing else tells.
		said = append(said, "blocked_organizations", len(s.blockedOrganizations),
			"blocked_members", len(s.blockedMembers), "blocked_member_ids", len(s.blockedIDs))
	}
	f.logger.Info("the switches are set", said...)
}

func (s *state) equal(other *state) bool {
	return s.changes == other.changes && s.everybody == other.everybody &&
		maps.Equal(s.organizations, other.organizations) &&
		maps.Equal(s.blockedOrganizations, other.blockedOrganizations) &&
		maps.Equal(s.blockedMembers, other.blockedMembers)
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
		Changes       *bool          `json:"changes"`
		Organizations []string       `json:"organizations"`
		Blocked       jsontext.Value `json:"blocked"`
	}
	// Version 2 of the package also refuses a name that comes twice or in another case, and
	// anything after the object. Its error is dropped because it can quote the file.
	err := json.Unmarshal(text, &file, json.RejectUnknownMembers(true))
	if err != nil || file.Changes == nil || file.Organizations == nil {
		return nil, errFields
	}
	s := &state{changes: *file.Changes}
	if slices.Equal(file.Organizations, []string{everybody}) {
		s.everybody = true
	} else if s.organizations = idsOf(file.Organizations); s.organizations == nil {
		return nil, errOrganizations
	}
	if file.Blocked != nil && !s.block(file.Blocked) {
		return nil, errBlocked
	}
	return s, nil
}

// block reads the field blocked, and reports whether it is right. Each of its lists may be missing.
// A null is wrong, as nobody can tell what was meant.
func (s *state) block(field jsontext.Value) bool {
	var lists map[string][]string // A list that is null leaves a nil.
	if json.Unmarshal(field, &lists) != nil || lists == nil {
		return false
	}
	s.blockedOrganizations, s.blockedMembers = map[uuid.UUID]bool{}, map[string]bool{}
	s.blockedIDs = map[uuid.UUID]bool{}
	for name, entries := range lists {
		switch {
		case entries == nil:
			return false
		case name == "organizations":
			if s.blockedOrganizations = idsOf(entries); s.blockedOrganizations == nil {
				return false
			}
		case name == "members":
			for _, member := range entries {
				if member == "" || member == everybody || strings.TrimSpace(member) != member {
					return false
				}
				s.blockedMembers[member] = true
				// Nobody can tell a UUID that is the sub of a token from one of Permit, so it is
				// both.
				if id, err := uuid.Parse(member); err == nil && id != uuid.Nil() {
					s.blockedIDs[id] = true
				}
			}
		default:
			return false
		}
	}
	return true
}

// idsOf returns the ids of organizations, or nil when an entry is none.
func idsOf(entries []string) map[uuid.UUID]bool {
	ids := map[uuid.UUID]bool{}
	for _, entry := range entries {
		id, err := uuid.Parse(entry)
		if err != nil || id == uuid.Nil() {
			return nil
		}
		ids[id] = true
	}
	return ids
}
