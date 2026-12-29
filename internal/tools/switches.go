package tools

import (
	"errors"
	"uuid"

	"github.com/permitio/permit-mcp/v2/internal/oauth"
	"github.com/permitio/permit-mcp/v2/internal/permitapi"
)

// Switches is what whoever runs the server can turn while it runs. An answer holds for the moment
// of the question only, so ask right before what it decides.
type Switches interface {
	// Changes reports whether changes may be planned and applied.
	Changes() bool
	// Serves reports whether the members of the organization may use the server.
	Serves(organization uuid.UUID) bool
	// Blocks reports whether the member may not use the server at all. A member is named by the
	// sub of their token.
	Blocks(member string) bool
}

// What a caller is told when a switch is off.
const (
	notServed = "This server is not open to this organization. Whoever runs the server decides" +
		" which organizations may use it."
	textNotServed = notServed + " To ask them for access, call whoami for the id of the" +
		" organization."
	noteNotServed = notServed + " To ask them for access, give them its id, which is in" +
		" organizations."
	// textBlocked gives no reason, as the server knows none. It says whom to write to, as not even
	// whoami answers a member who is blocked.
	textBlocked = "This server is not open to you, and this call did nothing. Do not call it" +
		" again. Tell the person to write to Permit's support at support@permit.io."
	// textChangesOff does not say to plan again, as that is refused too. An apply can repeat a call
	// that changed something and whose answer was lost.
	textChangesOff = "Whoever runs this server has turned changes off, so it only reads for now." +
		" This call changed nothing. Tell the person, and do not plan or apply a change again" +
		" until they say that changes are back on. If an earlier call may have made this change," +
		" look for it with read."
)

var (
	// errChangesOff says that changes are turned off.
	errChangesOff = errors.New("changes are turned off")
	// errBlocked says that the member who makes the call is blocked.
	errBlocked = errors.New("the member is blocked")
)

// notServedError says that the server is not open to the organization of a session.
type notServedError struct {
	// account is that of the caller, so that whoami can still say who they are.
	account *permitapi.Account
}

// Error implements error.
func (*notServedError) Error() string { return "the server is not open to the organization" }

// blocks reports whether the caller is a member who is blocked now.
func (r *registry) blocks(caller *oauth.Caller) bool {
	return r.deps.Switches != nil && caller != nil && r.deps.Switches.Blocks(caller.Subject)
}

// serves returns an error unless the server is open to the organization of session, which the
// Permit API has confirmed, and to the caller. authorize has asked about the caller before. This
// asks again after the organization, as one edit can open that and block the caller meanwhile.
func (c *call) serves(session *permitapi.Session) error {
	switches := c.registry.deps.Switches
	if switches != nil && !switches.Serves(session.Organization().ID) {
		return &notServedError{&session.Account}
	}
	if c.registry.blocks(c.caller) {
		return errBlocked
	}
	return nil
}

// mayChange returns an error unless the caller may change something in the organization of session
// now.
func (c *call) mayChange(session *permitapi.Session) error {
	if err := c.serves(session); err != nil {
		return err
	}
	if c.registry.changesAreOff() {
		return errChangesOff
	}
	return nil
}

// changesAreOff reports whether changes are turned off now.
func (r *registry) changesAreOff() bool {
	return r.deps.Switches != nil && !r.deps.Switches.Changes()
}
