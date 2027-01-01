package tools

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/audit"
	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/plan"
)

// approval says how a change gets the yes of a person.
type approval int

// The approvals.
const (
	// approvalRefused is for a change that is not made, as the client cannot ask a person.
	approvalRefused approval = iota
	// approvalAsked is for one that is made after a person confirmed it.
	approvalAsked
	// approvalMissing is for one that a person should confirm, and that is made without them
	// because the client cannot ask.
	approvalMissing
	// approvalNotNeeded is for one that nobody has to confirm.
	approvalNotNeeded
)

// approvalOf returns how the change of a write gets the yes of a person. canAsk says that its
// client can show them a form of the server.
func approvalOf(write catalog.Operation, canAsk bool) approval {
	switch {
	case write.Tier == catalog.TierDataWrite && !write.Change.Access:
		return approvalNotNeeded
	case canAsk:
		return approvalAsked
	case write.Tier == catalog.TierDataWrite || write.Tier == catalog.TierPolicyWrite:
		return approvalMissing
	}
	return approvalRefused
}

// purpose returns what the id of a plan is signed for.
func (a approval) purpose() plan.Purpose {
	if a == approvalMissing {
		return plan.PurposeUnasked
	}
	return plan.PurposePlan
}

// The texts about the yes of a person.
const (
	noteWillAsk = "The apply tool asks the person at this client, and makes the change only if" +
		" they confirm it."
	noteWillNotAsk = "A person should confirm this change, and this client cannot show them a" +
		" question of the server. Show them the plan, and apply it only after they said yes."
	textCannotAsk = "A person has to confirm this change, and this client cannot show them a" +
		" question of the server, so the server does not make it. Use a client that supports" +
		" elicitation with forms, or make the change in the Permit dashboard. The Permit MCP" +
		" Gateway does not pass the question on, so with it only the dashboard is left."
	textDeclined = "The person declined this change, and this call changed nothing. Do not ask" +
		" them again, and do not make the change in another way, unless they tell you to."
	textDismissed = "No person confirmed this change, and this call changed nothing. Do not ask" +
		" again unless they tell you to."
	errAnswerInvalid = inputError("The answer is not to a question about this plan." + earlierCall)
)

// Why a change was not made, for the log.
var (
	errCannotAsk = errors.New("the client cannot ask a person")
	errNotAgreed = errors.New("no person agreed to the change")
)

// note returns what a plan says of the yes of a person.
func (a approval) note() string {
	switch a {
	case approvalAsked:
		return noteWillAsk
	case approvalMissing:
		return noteWillNotAsk
	case approvalNotNeeded:
		return ""
	case approvalRefused:
	}
	return textCannotAsk
}

// confirmKey names the question, its answer and the one field of its form.
const confirmKey = "confirm"

// confirmForm is the form of the question. Its field has no default, because a client can accept a
// form without showing it to anybody.
const confirmForm = `{"type": "object", "required": ["confirm"], "properties": {
	"confirm": {"type": "boolean", "title": "Make this change"}}}`

// reply is what a request says about the person at its client.
type reply struct {
	// canAsk says that the client can show them a form of the server.
	canAsk bool
	// answer is theirs to the question that the server gave state for. Before a question both are
	// empty.
	answer *mcp.ElicitResult
	state  string
}

// replyOf returns the reply in a request.
func replyOf(req *mcp.CallToolRequest) reply {
	found := reply{state: req.Params.RequestState}
	found.answer, _ = req.Params.InputResponses[confirmKey].(*mcp.ElicitResult)
	// What the client said when it connected counts, and no call takes it back. Over HTTP one of
	// the older version says nothing then, as the server cannot ask there.
	if client := req.Session.InitializeParams(); client != nil {
		found.canAsk = showsForms(client.Capabilities)
	}
	found.canAsk = found.canAsk || asksForItself(req)
	return found
}

// asksForItself reports whether a request says that its client can show a person a form of the
// server. In the newer version each one does, and over stdio only the first connects.
func asksForItself(req *mcp.CallToolRequest) bool {
	return req.ProtocolVersion() >= "2026-07-28" && showsForms(req.ClientCapabilities())
}

// showsForms reports whether a client says that it can show a form of the server.
func showsForms(can *mcp.ClientCapabilities) bool {
	if can == nil || can.Elicitation == nil {
		return false
	}
	// A client that names neither kind of question is older than the other one.
	return can.Elicitation.Form != nil || can.Elicitation.URL == nil
}

// askError ends a call whose tool needs the answer of a person before it goes on. The answer comes
// with a call that sends state back. It is not a failure.
type askError struct {
	form  *mcp.ElicitParams
	state string
}

// Error implements error.
func (*askError) Error() string { return "a person has to answer first" }

// confirm returns nil when the change of a plan can be made: when nobody has to confirm it, when a
// person has, or when the client cannot ask them and the change goes on without. In the call before
// the question it returns an askError. ticket is what the plan id holds. How a client answers a
// form is up to the client, but the answer counts for nothing without a question of this server
// about the same plan.
func (c *call) confirm(how approval, about planQuestion, ticket plan.Ticket) error {
	switch how {
	case approvalNotNeeded:
		return nil
	case approvalMissing:
		c.record.Confirmation = audit.CannotAsk
		return nil
	case approvalAsked, approvalRefused:
	}
	signer, binding := c.registry.deps.Changes.Plans, about.planned.binding
	if c.reply.state == "" {
		c.record.Confirmation = audit.NotConfirmed
		return &askError{
			form: &mcp.ElicitParams{
				Mode: "form", Message: about.text(),
				RequestedSchema: json.RawMessage(confirmForm),
			},
			state: signer.Sign(plan.PurposeConfirm, binding, ticket),
		}
	}
	asked, err := signer.Verify(plan.PurposeConfirm, binding, c.reply.state, time.Now())
	switch {
	case errors.Is(err, plan.ErrExpired):
		return errPlanExpired
	case err != nil, asked.ID != ticket.ID:
		return errAnswerInvalid
	}
	c.record.Confirmation = audit.NotConfirmed
	answer := c.reply.answer
	if answer == nil {
		answer = new(mcp.ElicitResult)
	}
	confirmed, isAnswer := answer.Content[confirmKey].(bool)
	accepted := answer.Action == "accept"
	switch {
	case accepted && confirmed:
		c.record.Confirmation = audit.Confirmed
		return nil
	case accepted && isAnswer, answer.Action == "decline":
		return &applyError{audit.Declined, textDeclined, errNotAgreed}
	}
	return &applyError{audit.Dismissed, textDismissed, errNotAgreed}
}
