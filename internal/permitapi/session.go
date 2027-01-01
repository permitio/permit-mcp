package permitapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"slices"
	"sync/atomic"
	"uuid"

	"github.com/permitio/permit-mcp/v2/internal/credentials/httpcall"
	"github.com/permitio/permit-mcp/v2/internal/logging"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
)

// maxAnswerBytes is the size of the longest answer that is read.
const maxAnswerBytes = 4 << 20

// ErrTooLong says that an answer of the Permit API is longer than the longest that is read. It is
// an ErrUnavailable too, but the same request never gets another answer. When it is the answer to
// the token exchange that is too long, the error is not of this kind.
var ErrTooLong = fmt.Errorf("%w: the request to the Permit API failed", ErrUnavailable)

// noAccess is the access level of a grant that lets the member do nothing. The Permit API gives it
// to a member who is known to an organization and has no role there yet.
const noAccess = "no_access"

// maxNamed is how many organizations of a superuser are looked up, as each takes a request.
const maxNamed = 20

// Session sends requests to the Permit API for one caller in one organization. Client.Open returns
// it once it has checked both.
//
// Open a session for each tool call and do not keep it. When the member loses the grant in the
// organization, the Permit API runs a request in another organization of theirs and does not say
// so. Opening a session finds that out, and Confirm, which a write needs right before it. After
// that, an answer that names another organization is refused, but a request that changes something
// has done so by then.
type Session struct {
	Account

	organization Organization
}

// Account is who the credential of a caller belongs to at Permit, and what it gives access to. It
// is the same in every organization, so it needs none.
type Account struct {
	client *Client
	caller *oauth.Caller
	member *Member
	grants []Grant
	// superuser says that the Permit API checks nothing that the member does.
	superuser bool
}

// Organization is the organization that the requests of a session run in.
type Organization struct {
	ID uuid.UUID `json:"id"`
	// Key and Name are empty for an API key, whose scope does not have them.
	Key  string `json:"key"`
	Name string `json:"name"`
	// MCPEnabled says that an owner has turned MCP on. It is false when the Permit API does not say
	// so, and for an API key.
	MCPEnabled bool `json:"mcp_enabled"`
}

// Member is a person with an account at Permit.
type Member struct {
	ID    uuid.UUID `json:"id"`
	Email string    `json:"email"`
	// Name is empty when the account has none.
	Name string `json:"name"`
}

// Grant is access to an organization, or to a project or an environment in it.
type Grant struct {
	// ObjectType says what the grant is for: "org", "project" or "env".
	ObjectType string `json:"object_type"`
	// AccessLevel is "admin", "write", "read" or "no_access". It is empty for an API key, whose
	// scope does not have it.
	AccessLevel    string    `json:"access_level"`
	OrganizationID uuid.UUID `json:"organization_id"`
	// ProjectID and EnvironmentID are the nil UUID in a grant that is not for one.
	ProjectID     uuid.UUID `json:"project_id"`
	EnvironmentID uuid.UUID `json:"environment_id"`
}

// Open returns a Session for caller, or for the API key of the server when caller is nil, as it is
// in stdio mode. organization is the id of the one to use. It may be empty for an API key and for a
// member of only one.
//
// The Permit API checks nothing that a superuser does. Here they can only read, and like any other
// member only in an organization that they have a grant in. Their access level in it does not
// matter: they can read all of it.
//
// An error is a MemberError when the Permit API has said who the member is.
func (c *Client) Open(
	ctx context.Context,
	caller *oauth.Caller,
	organization string,
) (*Session, error) {
	s := &Session{client: c, caller: caller}
	if organization != "" {
		id, err := uuid.Parse(organization)
		// The nil UUID stands for none in a session, so it would count as not asked for.
		if err != nil || id == uuid.Nil() {
			return nil, fmt.Errorf("%w: it has to be given by its id, which is a UUID",
				ErrOrganizationNotGranted)
		}
		s.organization.ID = id
	}
	open := s.openMember
	if caller == nil {
		open = s.openAPIKey
	}
	err := open(ctx)
	if hasStatus(err, http.StatusNotFound) {
		// The path has nothing that the caller gave, so the base URL must be of another server.
		err = fmt.Errorf("%w: it does not have what opens a session: %w", ErrUnavailable, err)
	}
	switch {
	case err == nil:
		return s, nil
	case s.member != nil:
		return nil, &MemberError{s.member.ID, err}
	}
	return nil, err
}

// openAPIKey takes the organization from the scope of the API key. A key has only one.
func (s *Session) openAPIKey(ctx context.Context) error {
	var scope Grant
	// The scope names the organization of the key, whichever one was asked for.
	err := s.readIn(ctx, uuid.Nil(), &scope, nil, "v2", "api-key", "scope")
	switch {
	case hasStatus(err, http.StatusForbidden):
		return fmt.Errorf("%w: it is not an API key", ErrCredentialRefused)
	case err != nil:
		return err
	case scope.OrganizationID == uuid.Nil():
		return fmt.Errorf("%w: the scope of the API key has no organization", ErrUnavailable)
	case s.organization.ID != uuid.Nil() && s.organization.ID != scope.OrganizationID:
		return fmt.Errorf("%w: the API key is for another one", ErrOrganizationNotGranted)
	}
	switch {
	case scope.EnvironmentID != uuid.Nil():
		scope.ObjectType = "env"
	case scope.ProjectID != uuid.Nil():
		scope.ObjectType = "project"
	default:
		scope.ObjectType = "org"
	}
	s.organization.ID = scope.OrganizationID
	s.grants = []Grant{scope}
	return nil
}

// openMember checks who the caller is and which organization they use.
func (s *Session) openMember(ctx context.Context) error {
	var member struct {
		Member
		// IsSuperuser is a pointer to tell a missing field from false.
		IsSuperuser *bool   `json:"is_superuser"`
		Grants      []Grant `json:"grants"`
	}
	err := s.Read(ctx, &member, nil, "v2", "members", "me")
	switch {
	case hasStatus(err, http.StatusUnauthorized):
		return ErrSignInFirst
	case err != nil:
		return err
	case member.IsSuperuser == nil:
		return fmt.Errorf("%w: it does not say whether the member is a superuser", ErrUnavailable)
	case member.ID == uuid.Nil():
		return fmt.Errorf("%w: it does not say who the member is", ErrUnavailable)
	}
	s.member, s.grants, s.superuser = &member.Member, member.Grants, *member.IsSuperuser
	asked := s.organization.ID
	granted := granted(member.Grants)
	switch {
	case slices.Contains(granted, asked):
	case asked != uuid.Nil():
		return fmt.Errorf("%w that was asked for", ErrOrganizationNotGranted)
	case len(granted) == 0:
		return ErrNoOrganization
	case len(granted) > 1:
		return &ChooseOrganizationError{Organizations: granted, Account: &s.Account}
	default:
		s.organization.ID = granted[0]
	}
	return s.confirmOrganization(ctx)
}

// granted returns the organizations that grants give access to.
func granted(grants []Grant) []uuid.UUID {
	var ids []uuid.UUID
	for _, grant := range grants {
		id := grant.OrganizationID
		if grant.AccessLevel != noAccess && id != uuid.Nil() && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// confirmOrganization asks the Permit API which organization it uses for this session. It ignores
// the header for an organization that it knows no grant for, and it remembers the grants of a
// member for a while, so the list of them does not settle this.
func (s *Session) confirmOrganization(ctx context.Context) error {
	var active Organization
	err := s.Read(ctx, &active, nil, "v2", "orgs", "active", "org")
	switch {
	case hasStatus(err, http.StatusForbidden), hasStatus(err, http.StatusNotFound):
		return fmt.Errorf("%w: it does not show it", ErrOrganizationNotActive)
	case err != nil:
		return err
	case active.ID != s.organization.ID:
		return fmt.Errorf("%w: it would use another one", ErrOrganizationNotActive)
	}
	s.organization = active
	if s.superuser {
		return s.confirmProjects(ctx)
	}
	return nil
}

// Confirm asks the Permit API again which organization it uses for this session. A member can have
// lost their grant since it was opened, and then the Permit API uses another one and does not say
// so. An API key is of one organization.
func (s *Session) Confirm(ctx context.Context) error {
	if s.caller == nil {
		return nil
	}
	return s.confirmOrganization(ctx)
}

// confirmProjects checks for a superuser that every project that the Permit API shows in the
// organization is of it. For other members the Permit API makes sure of that.
func (s *Session) confirmProjects(ctx context.Context) error {
	var projects []struct {
		OrganizationID uuid.UUID `json:"organization_id"`
	}
	if err := s.Read(ctx, &projects, nil, "v2", "projects"); err != nil {
		return err
	}
	for _, project := range projects {
		if project.OrganizationID != s.organization.ID {
			return fmt.Errorf("%w: it shows projects of another organization in this one",
				ErrUnavailable)
		}
	}
	return nil
}

// Organization returns the organization that the requests run in.
func (s *Session) Organization() Organization {
	return s.organization
}

// Get requests the path that segments name and decodes the JSON of the answer into out. An answer
// that is not a success is a StatusError.
func (s *Session) Get(ctx context.Context, out any, query url.Values, segments ...string) error {
	_, err := s.send(ctx, http.MethodGet, s.organization.ID, nil, out, query, segments...)
	return err
}

// Member returns the signed-in member, or nil for an API key.
func (a *Account) Member() *Member {
	return a.member
}

// Superuser reports whether the account is one of a Permit superuser, who can only read here.
func (a *Account) Superuser() bool { return a.superuser }

// Grants returns the grants of the member in every organization, or the one scope of the API key.
func (a *Account) Grants() []Grant {
	return a.grants
}

// Organizations asks the Permit API for the organizations that the account has access to, with
// their keys and names. One that is not there any more is left out, even with a grant in it.
//
// For a superuser the Permit API would list every organization there is, so it is asked for each
// that they have a grant in. That is done for the first 20, and the others have an id only.
func (a *Account) Organizations(ctx context.Context) ([]Organization, error) {
	var organizations []Organization
	if a.superuser {
		ids := granted(a.grants)
		for _, id := range ids[:min(len(ids), maxNamed)] {
			var found Organization
			err := a.readIn(ctx, uuid.Nil(), &found, nil, "v2", "orgs", id.String())
			if hasStatus(err, http.StatusNotFound) {
				// The organization was deleted, and the grant in it was not.
				continue
			}
			if err != nil {
				return nil, err
			}
			if found.ID != id {
				return nil, fmt.Errorf("%w: it shows another organization than the one asked for",
					ErrUnavailable)
			}
			organizations = append(organizations, found)
		}
		for _, id := range ids[min(len(ids), maxNamed):] {
			organizations = append(organizations, Organization{ID: id})
		}
		return organizations, nil
	}
	err := a.readIn(ctx, uuid.Nil(), &organizations, nil, "v2", "orgs")
	return organizations, err
}

// allows reports whether the account may send a request with that method and path. Only a superuser
// is limited here, because for them the Permit API does not do it. What is not listed is refused.
func (a *Account) allows(method string, segments []string) bool {
	if !a.superuser {
		return true
	}
	if method != http.MethodGet || len(segments) < 2 || segments[0] != "v2" {
		return false
	}
	switch segments[1] {
	case "activity", "elements", "facts", "history", "members", "pdps", "policy_guards",
		"projects", "schema":
		// The Permit API looks for these in the active organization.
		return true
	case "api-key":
		// Only the key of an environment is read, which its project and its own id name.
		return len(segments) == 4
	case "orgs":
		return a.allowsOrganization(segments[2:])
	}
	return false
}

// allowsOrganization reports whether a superuser may read what segments name below /v2/orgs. The
// Permit API lists every organization there is to them, and shows any of them by its id or key.
func (a *Account) allowsOrganization(segments []string) bool {
	if len(segments) == 0 {
		return false
	}
	if segments[0] == "active" {
		return len(segments) == 2 && segments[1] == "org"
	}
	id, err := uuid.Parse(segments[0])
	return err == nil && slices.Contains(granted(a.grants), id)
}

// send sends a request that runs in organization, or in the one that the Permit API picks when it
// is the nil UUID. Only a request whose answer is the same in each may go without it. The request
// has no body when body is empty. Any method but GET is a write, which may have an empty answer.
//
// When there is an error, sent is false only if surely nothing of the request was sent.
func (a *Account) send(
	ctx context.Context,
	method string,
	organization uuid.UUID,
	body json.RawMessage,
	out any,
	query url.Values,
	segments ...string,
) (sent bool, err error) {
	if !a.allows(method, segments) {
		return false, ErrSuperuser
	}
	var answer []byte
	ask := func() (_ []byte, err error) {
		answer, sent, err = a.answer(ctx, method, organization, body, query, segments)
		return answer, err
	}
	if method == http.MethodGet {
		err = withRoom(ctx, ask)
	} else {
		// There must be no refusal after a write. Reserve takes the room for its answer before.
		_, err = ask()
	}
	if err != nil {
		return sent, err
	}
	if method != http.MethodGet && len(answer) == 0 {
		return sent, nil
	}
	if organization != uuid.Nil() && !isOf(organization, answer) {
		return sent, errOtherOrganization
	}
	if json.Unmarshal(answer, out) != nil {
		// The error of the decoder can quote the answer.
		return sent, fmt.Errorf("%w: the answer of the Permit API cannot be read", ErrUnavailable)
	}
	return sent, nil
}

// answer sends a request, and returns the body of an answer that is a success. sent is what it is
// for send.
func (a *Account) answer(
	ctx context.Context,
	method string,
	organization uuid.UUID,
	body json.RawMessage,
	query url.Values,
	segments []string,
) (_ []byte, sent bool, err error) {
	answer, token, sent, err := a.request(ctx, method, organization, body, query, segments)
	if err == nil && answer.Status == http.StatusUnauthorized && method == http.MethodGet &&
		a.client.credentials.Refused(a.caller, token) {
		// The Permit API refuses a token before its end when it was revoked. A write is sent once
		// all the same: Confirm had an answer with the same token right before it.
		answer, _, sent, err = a.request(ctx, method, organization, body, query, segments)
	}
	if err != nil {
		return nil, sent, err
	}
	if answer.Status < 200 || answer.Status > 299 {
		return nil, sent, &StatusError{
			Code: answer.Status, ErrorCode: errorCode(answer.Body), RetryAfter: answer.RetryAfter,
		}
	}
	return answer.Body, sent, nil
}

// request sends one request, and returns the answer to it and the credential that it had. sent is
// what it is for send.
func (a *Account) request(
	ctx context.Context,
	method string,
	organization uuid.UUID,
	body json.RawMessage,
	query url.Values,
	segments []string,
) (answer httpcall.Answer, token logging.Secret, sent bool, err error) {
	token, err = a.client.credentials.Token(ctx, a.caller)
	if err != nil {
		return answer, token, false, err
	}
	ctx, cancel := httpcall.WithTimeout(ctx, a.client.timeout)
	defer cancel()
	// Only now, as getting the credential can take a connection of its own.
	var asked, connected atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GetConn: func(string) { asked.Store(true) },
		GotConn: func(httptrace.GotConnInfo) { connected.Store(true) },
	})
	req, err := a.client.newRequest(ctx, method, segments, query, body)
	if err != nil {
		return answer, token, false, err
	}
	httpClient := a.client.http
	if method != http.MethodGet {
		httpClient = a.client.writes
	}
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+token.Reveal())
	if organization != uuid.Nil() {
		req.Header.Set("X-Permit-Active-Org-Id", organization.String())
	}
	answer, err = a.client.breaker.Do(httpClient, req, "Permit API "+req.Method, maxAnswerBytes)
	// The error does not settle this: one of a handshake can come after the request went out. A
	// transport that never said that it looks for a connection may have sent the request.
	sent = !errors.Is(err, httpcall.ErrOpen) && (connected.Load() || !asked.Load())
	switch {
	case httpcall.ConnectionFailed(err), errors.Is(err, httpcall.ErrNoAnswer):
		err = fmt.Errorf("%w: %w", errConnection, err)
	case errors.Is(err, httpcall.ErrTooLong):
		err = fmt.Errorf("%w: %w", ErrTooLong, err)
	case err != nil:
		err = fmt.Errorf("%w: the request to the Permit API failed: %w", ErrUnavailable, err)
	}
	return answer, token, sent, err
}

// errOtherOrganization says that an answer names another organization than the one of the session,
// so the Permit API ran the request there.
var errOtherOrganization = fmt.Errorf("%w: the Permit API answered for another organization than"+
	" the one of the session", ErrUnavailable)

// isOf reports whether everything that an answer is about is of organization, as far as the answer
// says: an object, each item of a list, and each item of a page, which has them in data.
func isOf(organization uuid.UUID, answer []byte) bool {
	type item struct {
		OrganizationID *string `json:"organization_id"`
		// OrgID is what the logs call it.
		OrgID *string `json:"org_id"`
	}
	var page struct {
		item
		Data []item `json:"data"`
	}
	var items []item
	// An answer is one or the other at most. What has another form names no organization.
	_ = json.Unmarshal(answer, &page)
	_ = json.Unmarshal(answer, &items)
	for _, i := range append(append(items, page.Data...), page.item) {
		for _, named := range []*string{i.OrganizationID, i.OrgID} {
			if named == nil {
				continue
			}
			if id, err := uuid.Parse(*named); err != nil || id != organization {
				return false
			}
		}
	}
	return true
}

// hasStatus reports whether err is an answer of the Permit API with that status.
func hasStatus(err error, code int) bool {
	status, ok := errors.AsType[*StatusError](err)
	return ok && status.Code == code
}
