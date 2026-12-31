package tools

import (
	"errors"
	"uuid"

	"github.com/permitio/permit-mcp/v2/internal/permitapi"
)

// Switches is what whoever runs the server can turn while it runs. An answer holds for the moment
// of the question only, so ask right before what it decides.
type Switches interface {
	// Changes reports whether changes may be planned and applied.
	Changes() bool
	// Serves reports whether the members of the organization may use the server.
	Serves(organization uuid.UUID) bool
	// MayChange reports whether both hold. It answers from one state, as an edit between two
	// questions could make a change possible that the switches allow neither before nor after it.
	MayChange(organization uuid.UUID) bool
}

// What a caller is told when a switch is off.
const (
	notServed = "This server is not open to this organization. Whoever runs the server decides" +
		" which organizations may use it."
	textNotServed = notServed + " To ask them for access, call whoami for the id of the" +
		" organization."
	noteNotServed = notServed + " To ask them for access, give them its id, which is in" +
		" organizations."
	// textChangesOff does not say to plan again, as that is refused too. An apply can repeat a call
	// that changed something and whose answer was lost.
	textChangesOff = "Whoever runs this server has turned changes off, so it only reads for now." +
		" This call changed nothing. Tell the person, and do not plan or apply a change again" +
		" until they say that changes are back on. If an earlier call may have made this change," +
		" look for it with read."
)

// errChangesOff says that changes are turned off.
var errChangesOff = errors.New("changes are turned off")

// notServedError says that the server is not open to the organization of a session.
type notServedError struct {
	// account is that of the caller, so that whoami can still say who they are.
	account *permitapi.Account
}

// Error implements error.
func (*notServedError) Error() string { return "the server is not open to the organization" }

// serves returns an error unless the server is open to the organization of session, which the
// Permit API has confirmed.
func (r *registry) serves(session *permitapi.Session) error {
	switches := r.deps.Switches
	if switches != nil && !switches.Serves(session.Organization().ID) {
		return &notServedError{&session.Account}
	}
	return nil
}

// mayChange returns an error unless the server may change something in the organization of session
// now.
func (r *registry) mayChange(session *permitapi.Session) error {
	switches := r.deps.Switches
	if switches == nil || switches.MayChange(session.Organization().ID) {
		return nil
	}
	if err := r.serves(session); err != nil {
		return err
	}
	return errChangesOff
}

// changesAreOff reports whether changes are turned off now.
func (r *registry) changesAreOff() bool {
	return r.deps.Switches != nil && !r.deps.Switches.Changes()
}
