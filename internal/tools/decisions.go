package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/permitio/permit-mcp/v2/internal/audit"
	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/credentials/httpcall"
	"github.com/permitio/permit-mcp/v2/internal/limits"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
	"github.com/permitio/permit-mcp/v2/internal/permitapi"
)

// The bounds of one call, which keep its result small enough for a model to read. A list ends
// earlier when it gets longer than maxDataBytes.
const (
	maxQuestions   = 100
	maxUsers       = 100
	maxGrants      = 10
	maxObjects     = 50
	maxPermissions = 100
	maxRoles       = 20
)

// The notes of the decision tools. They are fixed: nothing that a customer wrote has a place in
// them.
const (
	noteCloudPDP = "When the cloud PDP of Permit answers, it evaluates no ABAC rules and no" +
		" custom Rego. Where a policy has those, a PDP that the organization runs itself can" +
		" answer otherwise, in both directions."
	noteDenied = "A denial can also mean that the user, action, resource type, resource or tenant" +
		" does not exist, that the resource is in another tenant, or that the PDP could not work" +
		" the answer out. Check the keys before you rely on it."
	noteNoKey = "Without a resource_key only roles in the tenant count, and roles on single" +
		" resources do not."
	noteLeftOut = "This leaves out what only ABAC rules or custom Rego allow, whichever PDP" +
		" answers."
	noteNoUsers = "An empty list is not certain: the PDP answers the same when something that" +
		" was asked about does not exist, and when it could not work the answer out. Ask check" +
		" about one user to compare."
	noteNoObjects = "An empty list is not certain: the PDP answers the same when the user or a" +
		" tenant does not exist, and when it could not work the answer out. Ask check about one" +
		" action and resource to compare."
	noteCutUsers = "Not all is listed. Ask check about one user, or read list_role_assignments," +
		" which has pages, for who has which role."
	noteCutObjects = "Not all is listed. Give tenants to narrow the question, or ask check about" +
		" one action and resource."
)

// place says which environment a call is about.
type place struct {
	OrganizationID string `json:"organization_id,omitempty" jsonschema:"The id (a UUID) of the organization, as whoami shows it. It can be left out when there is only one."`
	Project        string `json:"project"                   jsonschema:"The id or the key of the project, as whoami shows it"`
	Environment    string `json:"environment"               jsonschema:"The id or the key of the environment, as whoami shows it"`
}

func (p place) targets() []string {
	return []string{p.OrganizationID, p.Project, p.Environment}
}

// invalid returns what is wrong with the place. A project and an environment go into the path of
// a request, which takes no text that could name another one.
func (p place) invalid() error {
	for _, field := range []struct{ name, what, value string }{
		{"project", "a project", p.Project},
		{"environment", "an environment", p.Environment},
	} {
		switch value := field.value; {
		case value == "", value == ".", value == "..", strings.Contains(value, "/"):
			return inputError(field.name + " has to be the id or the key of " + field.what +
				", as whoami shows them.")
		}
	}
	return nil
}

// open returns what asks the PDP about the place. The input has to be checked before, so that
// wrong input costs no request.
func (p place) open(ctx context.Context, c *call) (*permitapi.Decider, error) {
	session, err := c.open(ctx, p.OrganizationID)
	if err != nil {
		return nil, err
	}
	return c.registry.deps.PDP.Open(ctx, session, p.Project, p.Environment)
}

// about is what is asked about: an action on a resource in a tenant.
type about struct {
	Action       string `json:"action"                 jsonschema:"The key of the action, such as read"`
	ResourceType string `json:"resource_type"          jsonschema:"The key of the type of the resource, such as document"`
	ResourceKey  string `json:"resource_key,omitempty" jsonschema:"The key of one resource. Leave it out to ask about every resource of the type. Then only roles in the tenant count, and roles on single resources do not."`
	Tenant       string `json:"tenant"                 jsonschema:"The key of the tenant that the resource is in. The PDP does not check that, so look it up when you do not know it. An environment without tenants of its own has one with the key \"default\"."`
}

func (a about) resource() permitapi.Resource {
	return permitapi.Resource{Type: a.ResourceType, Key: a.ResourceKey, Tenant: a.Tenant}
}

// invalid returns what is wrong with what is asked about. prefix says where its fields are.
func (a about) invalid(prefix string) error {
	switch {
	case a.Action == "":
		return empty(prefix + "action")
	case a.ResourceType == "":
		return empty(prefix + "resource_type")
	case a.Tenant == "":
		return inputError(prefix + "tenant is empty. An environment without tenants of its own" +
			` has one with the key "default".`)
	case strings.HasPrefix(a.ResourceKey, a.ResourceType+":"):
		// Permit shows a resource like this in many places. No key has a colon, and the PDP does
		// not say that there is no such resource.
		return inputError(prefix + "resource_key has to be the key alone, without the type and" +
			" the colon before it.")
	}
	return nil
}

// empty says that a field, which is needed, is empty. The PDP would deny such a question.
func empty(field string) error {
	return inputError(field + " is empty. Give it a value.")
}

// question is whether a user may do an action.
type question struct {
	User string `json:"user" jsonschema:"The key of the user that the question is about. It is not who asks, and it changes nothing about whom the tools act as."`
	about
}

func (q question) query() permitapi.Question {
	return permitapi.Question{User: q.User, Action: q.Action, Resource: q.resource()}
}

func (q question) invalid(prefix string) error {
	if q.User == "" {
		return empty(prefix + "user")
	}
	return q.about.invalid(prefix)
}

type checkInput struct {
	place
	question
}

type checkOutput struct {
	Allowed bool `json:"allowed" jsonschema:"Whether the user may do the action"`
	question
	Note string `json:"note"    jsonschema:"What to keep in mind about the answer"`
}

type checkBulkInput struct {
	place
	Questions []question `json:"questions" jsonschema:"The questions, 1 to 100 of them"`
}

type checkBulkOutput struct {
	Answers []bulkAnswer `json:"answers" jsonschema:"One for each question, in the order asked"`
	Note    string       `json:"note"    jsonschema:"What to keep in mind about the answers"`
}

type bulkAnswer struct {
	Allowed bool `json:"allowed" jsonschema:"Whether the user may do the action"`
	question
}

type whoCanInput struct {
	place
	about
}

type whoCanOutput struct {
	about
	Users      []whoCanUser `json:"users"       jsonschema:"The users who may do the action, sorted by their keys"`
	TotalUsers int          `json:"total_users" jsonschema:"How many users may, listed here or not"`
	Cut        bool         `json:"cut"         jsonschema:"Whether users or grants are left out"`
	Note       string       `json:"note"        jsonschema:"What to keep in mind about the list"`
}

type whoCanUser struct {
	User      string                `json:"user"       jsonschema:"The key of the user"`
	GrantedBy []permitapi.RoleGrant `json:"granted_by" jsonschema:"The roles, and the resources that they are on, that let the user. A role can come as type#key: __tenant#admin is the role admin in the tenant."`
}

type whatCanInput struct {
	place
	User    string   `json:"user"              jsonschema:"The key of the user that the question is about. It is not who asks, and it changes nothing about whom the tools act as."`
	Tenants []string `json:"tenants,omitempty" jsonschema:"The keys of the tenants to look in. Leave it out to look in every tenant."`
}

type whatCanOutput struct {
	User         string          `json:"user"          jsonschema:"The user that the question was about"`
	Objects      []whatCanObject `json:"objects"       jsonschema:"Where the user has permissions, sorted by object"`
	TotalObjects int             `json:"total_objects" jsonschema:"How many objects there are, listed here or not"`
	Cut          bool            `json:"cut"           jsonschema:"Whether objects, permissions or roles are left out"`
	Note         string          `json:"note"          jsonschema:"What to keep in mind about the list"`
}

type whatCanObject struct {
	Object      string   `json:"object"           jsonschema:"__tenant:<key> is everything of a type in that tenant, and <type>:<key> is one resource"`
	Tenant      string   `json:"tenant,omitempty" jsonschema:"The key of the tenant of the object"`
	Permissions []string `json:"permissions"      jsonschema:"What the user may do there, each as type:action"`
	Roles       []string `json:"roles"            jsonschema:"The roles that the user has there"`
}

// checkTool returns the tool that asks one question.
func checkTool() definition[checkInput, checkOutput] {
	return definition[checkInput, checkOutput]{
		name:  "check",
		title: "Check a permission",
		description: "Asks Permit whether a user may do an action on a resource, or on a type of" +
			" resource, in a tenant. user is whom the question is about, not who asks. Get" +
			" project and environment from whoami. It changes no data and no policy. A change to" +
			" roles or policies takes a while to reach the PDP, which answers.",
		scope: oauth.ScopeRead, operation: "decision.check", tier: catalog.TierDecide,
		idempotent: true,
		targets:    func(in checkInput) []string { return in.targets() },
		run:        runCheck,
	}
}

func runCheck(ctx context.Context, c *call, in checkInput) (checkOutput, error) {
	if err := cmp.Or(in.place.invalid(), in.question.invalid("")); err != nil {
		return checkOutput{}, err
	}
	decider, err := in.open(ctx, c)
	if err != nil {
		return checkOutput{}, err
	}
	allowed, err := decider.Check(ctx, in.query())
	if err != nil {
		return checkOutput{}, err
	}
	out := checkOutput{Allowed: allowed, question: in.question, Note: noteCloudPDP}
	if !allowed {
		out.Note += " " + noteDenied
		if in.ResourceKey == "" {
			out.Note += " " + noteNoKey
		}
	}
	return out, nil
}

// checkBulkTool returns the tool that asks many questions at once.
func checkBulkTool() definition[checkBulkInput, checkBulkOutput] {
	return definition[checkBulkInput, checkBulkOutput]{
		name:  "check_bulk",
		title: "Check many permissions",
		description: "Asks Permit up to " + strconv.Itoa(maxQuestions) + " questions like those" +
			" of check at once, and answers them in the order asked. In each, user is whom the" +
			" question is about, not who asks. Get project and environment from whoami. It" +
			" changes no data and no policy, but Permit counts each user asked about as active" +
			" in this month, which plans limit. A change to roles or policies takes a while to" +
			" reach the PDP, which answers.",
		scope: oauth.ScopeRead, operation: "decision.check_bulk", tier: catalog.TierDecide,
		idempotent: true,
		targets:    func(in checkBulkInput) []string { return in.targets() },
		run:        runCheckBulk,
	}
}

func runCheckBulk(ctx context.Context, c *call, in checkBulkInput) (checkBulkOutput, error) {
	var none checkBulkOutput
	if err := in.invalid(); err != nil {
		return none, err
	}
	if len(in.Questions) == 0 || len(in.Questions) > maxQuestions {
		return none, inputError(fmt.Sprintf("questions has to hold 1 to %d questions.",
			maxQuestions))
	}
	queries := make([]permitapi.Question, len(in.Questions))
	for i, one := range in.Questions {
		if err := one.invalid(fmt.Sprintf("questions[%d].", i)); err != nil {
			return none, err
		}
		queries[i] = one.query()
	}
	decider, err := in.open(ctx, c)
	if err != nil {
		return none, err
	}
	allowed, err := decider.CheckBulk(ctx, queries)
	if err != nil {
		return none, err
	}
	out := checkBulkOutput{Answers: make([]bulkAnswer, len(allowed)), Note: noteCloudPDP}
	for i, one := range allowed {
		out.Answers[i] = bulkAnswer{Allowed: one, question: in.Questions[i]}
	}
	if slices.Contains(allowed, false) {
		out.Note += " " + noteDenied
	}
	if slices.ContainsFunc(out.Answers, func(answer bulkAnswer) bool {
		return !answer.Allowed && answer.ResourceKey == ""
	}) {
		out.Note += " " + noteNoKey
	}
	return out, nil
}

// whoCanTool returns the tool that lists who may do an action.
func whoCanTool() definition[whoCanInput, whoCanOutput] {
	return definition[whoCanInput, whoCanOutput]{
		name:  "who_can",
		title: "Who can do it",
		description: "Lists the users who may do an action on a resource, or on a type of" +
			" resource, in a tenant, with the roles that let them. At most " +
			strconv.Itoa(maxUsers) + " users are listed. Get project and environment from" +
			" whoami. It changes no data and no policy. A change to roles or policies takes a" +
			" while to reach the PDP, which answers.",
		scope: oauth.ScopeRead, operation: "decision.who_can", tier: catalog.TierDecide,
		idempotent: true,
		targets:    func(in whoCanInput) []string { return in.targets() },
		run:        runWhoCan,
	}
}

func runWhoCan(ctx context.Context, c *call, in whoCanInput) (whoCanOutput, error) {
	var none whoCanOutput
	if err := cmp.Or(in.place.invalid(), in.about.invalid("")); err != nil {
		return none, err
	}
	decider, err := in.open(ctx, c)
	if err != nil {
		return none, err
	}
	found, err := decider.WhoCan(ctx, in.Action, in.resource())
	if err != nil {
		return none, err
	}
	users, cut := first(slices.Collect(maps.Keys(found)), maxUsers, strings.Compare)
	out := whoCanOutput{
		about: in.about, Users: make([]whoCanUser, len(users)), TotalUsers: len(found),
		Cut: cut, Note: noteLeftOut,
	}
	for i, user := range users {
		grants, more := first(found[user], maxGrants, func(a, b permitapi.RoleGrant) int {
			return cmp.Or(strings.Compare(a.Role, b.Role), strings.Compare(a.Resource, b.Resource))
		})
		out.Users[i] = whoCanUser{user, grants}
		out.Cut = out.Cut || more
	}
	var tooLong bool
	out.Users, tooLong = fitting(out.Users)
	out.Cut = out.Cut || tooLong
	if in.ResourceKey == "" {
		out.Note += " " + noteNoKey
	}
	if len(found) == 0 {
		out.Note += " " + noteNoUsers
	}
	if out.Cut {
		out.Note += " " + noteCutUsers
	}
	return out, nil
}

// whatCanTool returns the tool that lists what a user may do.
func whatCanTool() definition[whatCanInput, whatCanOutput] {
	return definition[whatCanInput, whatCanOutput]{
		name:  "what_can",
		title: "What a user can do",
		description: "Lists what a user may do: the tenants and resources where they have" +
			" permissions, with those and their roles. user is whom the question is about, not" +
			" who asks. At most " + strconv.Itoa(maxObjects) + " of them are listed. Get project" +
			" and environment from whoami. It changes no data and no policy. A change to roles" +
			" or policies takes a while to reach the PDP, which answers.",
		scope: oauth.ScopeRead, operation: "decision.what_can", tier: catalog.TierDecide,
		idempotent: true,
		targets:    func(in whatCanInput) []string { return in.targets() },
		run:        runWhatCan,
	}
}

func runWhatCan(ctx context.Context, c *call, in whatCanInput) (whatCanOutput, error) {
	var none whatCanOutput
	if err := in.invalid(); err != nil {
		return none, err
	}
	if in.User == "" {
		return none, empty("user")
	}
	if slices.Contains(in.Tenants, "") {
		return none, inputError("tenants has an empty key. Leave tenants out to look in every" +
			" tenant.")
	}
	decider, err := in.open(ctx, c)
	if err != nil {
		return none, err
	}
	found, err := decider.WhatCan(ctx, in.User, in.Tenants)
	if err != nil {
		return none, err
	}
	objects, cut := first(slices.Collect(maps.Keys(found)), maxObjects, strings.Compare)
	out := whatCanOutput{
		User: in.User, Objects: make([]whatCanObject, len(objects)), TotalObjects: len(found),
		Cut: cut, Note: noteLeftOut,
	}
	for i, object := range objects {
		can := found[object]
		permissions, morePermissions := first(can.Permissions, maxPermissions, strings.Compare)
		roles, moreRoles := first(can.Roles, maxRoles, strings.Compare)
		out.Objects[i] = whatCanObject{object, can.Tenant, permissions, roles}
		out.Cut = out.Cut || morePermissions || moreRoles
	}
	var tooLong bool
	out.Objects, tooLong = fitting(out.Objects)
	out.Cut = out.Cut || tooLong
	if len(found) == 0 {
		out.Note += " " + noteNoObjects
	}
	if out.Cut {
		out.Note += " " + noteCutObjects
	}
	return out, nil
}

// first returns the first most entries of list, sorted and without duplicates, and whether some
// are left out. It is never nil, so that it is [] in a result.
func first[T comparable](list []T, most int, compare func(a, b T) int) ([]T, bool) {
	sorted := append([]T{}, list...)
	slices.SortFunc(sorted, compare)
	sorted = slices.Compact(sorted)
	if len(sorted) > most {
		return sorted[:most], true
	}
	return sorted, false
}

// fitting returns the entries of list, from the first one on, that fit into maxDataBytes as JSON,
// and whether some are left out.
func fitting[T any](list []T) ([]T, bool) {
	size := len("[")
	for i, entry := range list {
		encoded, err := json.Marshal(entry)
		// A comma or the closing bracket comes after it.
		size += len(encoded) + 1
		if err != nil || size > maxDataBytes {
			return list[:i], true
		}
	}
	return list, false
}

// undecided makes text, which says why a decision tool failed, say that this is no denial. A text
// for every tool, such as that there is no access to an organization, reads like an answer.
func undecided(text string) string {
	if strings.Contains(text, "this is not a denial") {
		return text // It is one of explainDecision.
	}
	return "There is no decision, and this is not a denial. " + strings.TrimSuffix(text, readLess)
}

// explainDecision is explain for the errors that only the decision tools have. None of them is a
// denial, and each text says so.
func explainDecision(err error, apiKey bool) (outcome audit.Outcome, text string, ok bool) {
	failed, decided := errors.AsType[*permitapi.PDPError](err)
	switch {
	case decided && failed.Status == http.StatusTooManyRequests:
		return audit.Limited, "The PDP allows no more questions now, so there is no decision:" +
			" this is not a denial. It counts them by IP address, which all who use this server" +
			" share, and check_bulk asks many at once. " + tryAgain(failed.RetryAfter), true
	case decided && (failed.Status == http.StatusUnauthorized ||
		failed.Status == http.StatusForbidden):
		return audit.Unavailable, "The PDP did not accept the API key of the environment, so" +
			" there is no decision: this is not a denial. Try again once. If it goes on, tell" +
			" whoever runs the server: a PDP that they run themselves accepts only the key that" +
			" it was started with.", true
	case decided && errors.Is(err, limits.ErrNoRoom):
		return audit.Limited, "This server has no room left for the answer of the PDP right now," +
			" so there is no decision: this is not a denial. " + tryAgain(roomAfter), true
	case decided && errors.Is(err, httpcall.ErrTooLong):
		return audit.InvalidInput, "The answer of the PDP is too long to be read, so there is" +
			" no decision: this is not a denial. Ask a narrower question: check about one user" +
			" instead of who_can, what_can with tenants, or check_bulk with fewer questions.", true
	case decided:
		return audit.Unavailable, "The PDP gave no decision, so nothing is known: this is not a" +
			" denial, and it is not an allow either. Try again in a minute.", true
	case errors.Is(err, permitapi.ErrNoKeyAccess) && apiKey:
		return audit.Refused, "There is no decision, and this is not a denial. Decisions are" +
			" made with the API key of the environment, and Permit does not give it to the API" +
			" key of this server. To ask about this environment, set PERMIT_API_KEY to an API key" +
			" of it and start the server again.", true
	case errors.Is(err, permitapi.ErrNoKeyAccess):
		return audit.Refused, "There is no decision, and this is not a denial. Decisions are" +
				" made with the API key of the environment, and Permit gives it only with write" +
				" access to the environment, in some older environments only with admin access." +
				" Reading is not enough. Ask an administrator of the organization for the access.",
			true
	case errors.Is(err, permitapi.ErrEnvironmentNotFound):
		return audit.Refused, "There is no such project or environment that you can see, so" +
			" there is no decision: this is not a denial. Call whoami to see the projects and" +
			" environments and their keys.", true
	}
	return "", "", false
}
