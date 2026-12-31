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
	// Blocks reports whether a member may not use the server at all. login is the sub of their
	// token, and id is theirs at Permit, or the nil UUID as long as Permit has not said it.
	Blocks(login string, id uuid.UUID) bool
	// MayChange reports whether this member may change something in the organization: changes are
	// on, the organization is served, and they are not blocked. It answers from one state, as an
	// edit between two questions could make a change possible that the switches allow neither
	// before nor after it.
	MayChange(organization uuid.UUID, login string, id uuid.UUID) bool
}

// What a caller is told when a switch is off.
const (
	notServed = "This server is not open to this organization. Whoever runs the server decides" +
		" which organizations may use it."
	textNotServed = notServed + " To ask them for access, call whoami for the id of the" +
		" organization."
	noteNotServed = notServed + " To ask them for access, give them its id, which is in" +
		" organizations."
	mcpOff     = "MCP is turned off for this organization"
	turnMCPOn  = " An owner can turn it on in Permit, under Settings, MCP."
	textMCPOff = mcpOff + ", and this call did nothing." + turnMCPOn + " Tell the person, and do" +
		" not call again for this organization until they say that it is on."
	noteMCPOff = mcpOff + "." + turnMCPOn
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

// mcpOffError says that the organization of a session does not have MCP turned on.
type mcpOffError struct {
	// account is what it is for a notServedError.
	account *permitapi.Account
}

// Error implements error.
func (*mcpOffError) Error() string { return "MCP is turned off for the organization" }

// blocks reports whether the caller is a member who is blocked now, by the sub of their token or by
// id, which is theirs at Permit, or the nil UUID as long as Permit has not said it.
func (r *registry) blocks(caller *oauth.Caller, id uuid.UUID) bool {
	return r.deps.Switches != nil && caller != nil && r.deps.Switches.Blocks(caller.Subject, id)
}

// blocked reports whether the caller is blocked now, by what is known of them at this point.
func (c *call) blocked() bool {
	return c.registry.blocks(c.caller, c.record.MemberID)
}

// serves returns an error unless the server is open to the caller, and to the organization of
// session, which the Permit API has confirmed. open has asked about the caller right before. This
// asks again after the organization, as one edit can open that and block the caller meanwhile. But
// they are told that they are blocked before all else, as whoami still answers a member of an
// organization that is not served.
//
// Whether MCP is on comes with the answer that confirmed the organization, so it is as new as that.
func (c *call) serves(session *permitapi.Session) error {
	switches := c.registry.deps.Switches
	served := switches == nil || switches.Serves(session.Organization().ID)
	switch {
	case c.blocked():
		return errBlocked
	case !served:
		return &notServedError{&session.Account}
	case c.registry.deps.RequireEnabled && !session.Organization().MCPEnabled:
		return &mcpOffError{&session.Account}
	}
	return nil
}

// mayChange returns an error unless the caller may change something in the organization of session
// now.
func (c *call) mayChange(session *permitapi.Session) error {
	login := ""
	if c.caller != nil {
		login = c.caller.Subject
	}
	switches := c.registry.deps.Switches
	may := switches == nil ||
		switches.MayChange(session.Organization().ID, login, c.record.MemberID)
	// This says why not, and also asks what is no switch: whether MCP is on for the organization.
	if err := c.serves(session); err != nil {
		return err
	}
	if !may {
		return errChangesOff
	}
	return nil
}

// changesAreOff reports whether changes are turned off now.
func (r *registry) changesAreOff() bool {
	return r.deps.Switches != nil && !r.deps.Switches.Changes()
}
