package permitapi

import (
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"
	"slices"

	"github.com/permitio/permit-mcp/v2/internal/credentials/httpcall"
	"github.com/permitio/permit-mcp/v2/internal/logging"
)

// errUnclear says that the PDP answered something else than what it answers to such a question. It
// does not say what, because that is about the customer.
var errUnclear = errors.New("its answer cannot be read")

// PDP is a policy decision point, which knows who may do what.
type PDP struct {
	client *Client
	keys   *keyCache
}

// Decider asks the PDP about one environment, with the API key of that environment.
//
// Only an answer that is exactly understood is a decision. Everything else is a PDPError.
type Decider struct {
	pdp *PDP
	key logging.Secret
	// id is what the cache may have key under. It is empty for the key of the server.
	id keyID
}

// Resource is what a question is about: one resource, or its type as such when Key is empty.
type Resource struct {
	Type   string `json:"type"`
	Key    string `json:"key,omitempty"`
	Tenant string `json:"tenant"`
}

// Question is whether User may do Action on Resource.
type Question struct {
	// User is the key of the user that the question is about, never of the one who asks.
	User     string
	Action   string
	Resource Resource
}

// RoleGrant is a role on a resource, which lets a user do what was asked about.
type RoleGrant struct {
	Role     string `json:"role"`
	Resource string `json:"resource"`
}

// Permissions are what a user may do with one object.
type Permissions struct {
	// Tenant is the key of the tenant of the object. It is empty when the PDP does not say.
	Tenant string
	// Permissions are pairs of a type and an action, such as "document:read".
	Permissions []string
	// Roles are the roles that the user has there, if the PDP says.
	Roles []string
}

// The JSON of the PDP. What it answers besides, such as the attributes of a user, has no field
// here, so nobody gets to see it.
type (
	keyed struct {
		Key string `json:"key"`
	}
	allowedQuery struct {
		User     keyed    `json:"user"`
		Action   string   `json:"action"`
		Resource Resource `json:"resource"`
	}
	allowedResult struct {
		// Allow is a pointer to tell a missing field from false.
		Allow *bool `json:"allow"`
	}
)

// NewPDP returns the PDP at baseURL. Requests are sent with a copy of httpClient that keeps no
// cookies and follows no redirect: net/http would leave the question out of most of them, and what
// comes back would be no answer to it.
func NewPDP(baseURL string, httpClient *http.Client) (*PDP, error) {
	client, err := newBareClient(baseURL, httpClient)
	if err != nil {
		return nil, err
	}
	client.http.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &PDP{client: client, keys: newKeyCache()}, nil
}

// Check returns the answer to question.
func (d *Decider) Check(ctx context.Context, question Question) (bool, error) {
	var result allowedResult
	if err := d.ask(ctx, question.query(), &result, "allowed"); err != nil {
		return false, err
	}
	if result.Allow == nil {
		return false, &PDPError{reason: errUnclear}
	}
	return *result.Allow, nil
}

// CheckBulk returns the answers to questions, in their order. It needs at least one: no answers
// at all could be taken for nothing being denied.
func (d *Decider) CheckBulk(ctx context.Context, questions []Question) ([]bool, error) {
	if len(questions) == 0 {
		return nil, &PDPError{reason: errors.New("it was asked nothing")}
	}
	queries := make([]allowedQuery, len(questions))
	for i, question := range questions {
		queries[i] = question.query()
	}
	var result struct {
		Allow []allowedResult `json:"allow"`
	}
	if err := d.ask(ctx, queries, &result, "allowed", "bulk"); err != nil {
		return nil, err
	}
	// An answer says which question it is for by its place alone.
	if len(result.Allow) != len(questions) {
		return nil, &PDPError{reason: errUnclear}
	}
	allowed := make([]bool, len(questions))
	for i, one := range result.Allow {
		if one.Allow == nil {
			return nil, &PDPError{reason: errUnclear}
		}
		allowed[i] = *one.Allow
	}
	return allowed, nil
}

// WhoCan returns the users who may do action on resource, by their keys, with the grants that let
// them. The tenant of resource must be set: without one the PDP fails or leaves users out.
func (d *Decider) WhoCan(
	ctx context.Context, action string, resource Resource,
) (map[string][]RoleGrant, error) {
	query := struct {
		Action   string   `json:"action"`
		Resource Resource `json:"resource"`
	}{action, resource}
	var result struct {
		Users map[string][]RoleGrant `json:"users"`
	}
	if err := d.ask(ctx, query, &result, "authorized_users"); err != nil {
		return nil, err
	}
	if result.Users == nil {
		return nil, &PDPError{reason: errUnclear}
	}
	for _, grants := range result.Users {
		// A grant that is null reads as one without a role.
		if grants == nil || slices.ContainsFunc(grants, func(g RoleGrant) bool {
			return g.Role == "" || g.Resource == ""
		}) {
			return nil, &PDPError{reason: errUnclear}
		}
	}
	return result.Users, nil
}

// WhatCan returns what user may do in tenants, or in every tenant when there are none. The keys are
// the objects: "__tenant:" and the key of a tenant, or the type of a resource, ":" and its key.
func (d *Decider) WhatCan(
	ctx context.Context, user string, tenants []string,
) (map[string]Permissions, error) {
	query := struct {
		User    keyed    `json:"user"`
		Tenants []string `json:"tenants,omitempty"`
	}{keyed{user}, tenants}
	var result map[string]struct {
		Tenant      keyed    `json:"tenant"`
		Permissions []string `json:"permissions"`
		Roles       []string `json:"roles"`
	}
	if err := d.ask(ctx, query, &result, "user-permissions"); err != nil {
		return nil, err
	}
	if result == nil {
		return nil, &PDPError{reason: errUnclear}
	}
	objects := make(map[string]Permissions, len(result))
	for object, can := range result {
		// An entry that is null reads as an empty one.
		if can.Permissions == nil || slices.Contains(can.Permissions, "") ||
			slices.Contains(can.Roles, "") {
			return nil, &PDPError{reason: errUnclear}
		}
		objects[object] = Permissions{can.Tenant.Key, can.Permissions, can.Roles}
	}
	return objects, nil
}

func (q Question) query() allowedQuery {
	return allowedQuery{keyed{q.User}, q.Action, q.Resource}
}

// ask sends query to the path that segments name and decodes the answer into result. The caller
// still has to check that nothing is missing in it. Each error is a PDPError.
func (d *Decider) ask(ctx context.Context, query, result any, segments ...string) error {
	// Version 2 of the package refuses text that is not UTF-8. Version 1 would replace the bad
	// bytes, and so ask about somebody else.
	body, err := json.Marshal(query)
	if err != nil {
		// The error of the encoder can quote the question.
		return &PDPError{reason: errors.New("the question cannot be written as JSON")}
	}
	var answer []byte
	err = withRoom(ctx, func() (_ []byte, err error) {
		answer, err = d.answer(ctx, body, segments)
		return answer, err
	})
	if errors.Is(err, ErrTooLong) {
		// That one is about the Permit API.
		err = httpcall.ErrTooLong
	}
	if _, known := errors.AsType[*PDPError](err); err != nil && !known {
		err = &PDPError{reason: err}
	}
	if err != nil {
		return err
	}
	// Version 2 also matches names exactly and refuses one that comes twice. Version 1 would read
	// {"allow": false, "ALLOW": true} as an allow.
	if json.Unmarshal(answer, result) != nil {
		// The error of the decoder can quote the answer.
		return &PDPError{reason: errUnclear}
	}
	return nil
}

// answer sends a question, and returns the body of the answer when that is a success.
func (d *Decider) answer(ctx context.Context, body []byte, segments []string) ([]byte, error) {
	client := d.pdp.client
	ctx, cancel := httpcall.WithTimeout(ctx, client.timeout)
	defer cancel()
	req, err := client.newRequest(ctx, http.MethodPost, segments, nil, body)
	if err != nil {
		return nil, &PDPError{reason: err}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+d.key.Reveal())
	answer, err := client.breaker.Do(client.http, req, "PDP POST", maxAnswerBytes)
	if err != nil {
		return nil, &PDPError{reason: err}
	}
	if answer.Status == http.StatusUnauthorized || answer.Status == http.StatusForbidden {
		// The key may have been rotated since it was fetched. The next call fetches it again.
		d.pdp.keys.drop(d.id, d.key)
	}
	if answer.Status != http.StatusOK {
		return nil, &PDPError{Status: answer.Status, RetryAfter: answer.RetryAfter}
	}
	return answer.Body, nil
}
