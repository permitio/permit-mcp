package permitapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"uuid"

	"github.com/permitio/permit-mcp/v2/internal/credentials/httpcall"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
)

// maxAnswerBytes is the size of the longest answer that is read.
const maxAnswerBytes = 4 << 20

// noAccess is the access level of a grant that lets the member do nothing. The Permit API gives it
// to a member who is known to an organization and has no role there yet.
const noAccess = "no_access"

// Session sends requests to the Permit API for one caller in one organization. Client.Open returns
// it once it has checked both.
//
// Open a session for each tool call and do not keep it. When the member loses the grant in the
// organization, the Permit API runs a request in another organization of theirs and does not say
// so, and only opening a session finds that out.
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
}

// Organization is the organization that the requests of a session run in.
type Organization struct {
	ID uuid.UUID `json:"id"`
	// Key and Name are empty for an API key, whose scope does not have them.
	Key  string `json:"key"`
	Name string `json:"name"`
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
// A superuser is refused, because the Permit API checks nothing that they do.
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
		return nil, fmt.Errorf("%w: it does not have what opens a session: %w", ErrUnavailable, err)
	}
	if err != nil {
		return nil, err
	}
	return s, nil
}

// openAPIKey takes the organization from the scope of the API key. A key has only one.
func (s *Session) openAPIKey(ctx context.Context) error {
	var scope Grant
	err := s.Get(ctx, &scope, nil, "v2", "api-key", "scope")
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
	err := s.Get(ctx, &member, nil, "v2", "members", "me")
	switch {
	case hasStatus(err, http.StatusUnauthorized):
		return ErrSignInFirst
	case err != nil:
		return err
	case member.IsSuperuser == nil:
		return fmt.Errorf("%w: the Permit API does not say whether the member is one", ErrSuperuser)
	case *member.IsSuperuser:
		return ErrSuperuser
	}
	s.member, s.grants = &member.Member, member.Grants
	asked := s.organization.ID
	granted := granted(member.Grants)
	switch {
	case slices.Contains(granted, asked):
	case asked != uuid.Nil():
		return fmt.Errorf("%w that was asked for", ErrOrganizationNotGranted)
	case len(granted) == 0:
		return fmt.Errorf("%w: the member has none", ErrOrganizationNotGranted)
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
	err := s.Get(ctx, &active, nil, "v2", "orgs", "active", "org")
	switch {
	case hasStatus(err, http.StatusForbidden), hasStatus(err, http.StatusNotFound):
		return fmt.Errorf("%w: the Permit API does not show it to the member",
			ErrOrganizationNotGranted)
	case err != nil:
		return err
	case active.ID != s.organization.ID:
		return fmt.Errorf("%w: the Permit API would use another one", ErrOrganizationNotGranted)
	}
	s.organization = active
	return nil
}

// Organization returns the organization that the requests run in.
func (s *Session) Organization() Organization {
	return s.organization
}

// Get requests the path that segments name and decodes the JSON of the answer into out. An answer
// that is not a success is a StatusError.
func (s *Session) Get(ctx context.Context, out any, query url.Values, segments ...string) error {
	return s.get(ctx, s.organization.ID, out, query, segments...)
}

// Member returns the signed-in member, or nil for an API key.
func (a *Account) Member() *Member {
	return a.member
}

// Grants returns the grants of the member in every organization, or the one scope of the API key.
func (a *Account) Grants() []Grant {
	return a.grants
}

// Organizations asks the Permit API for the organizations that the account has access to, with
// their keys and names.
func (a *Account) Organizations(ctx context.Context) ([]Organization, error) {
	var organizations []Organization
	err := a.get(ctx, uuid.Nil(), &organizations, nil, "v2", "orgs")
	return organizations, err
}

// get sends a request that runs in organization, or in the one that the Permit API picks when it
// is the nil UUID. Only a request whose answer is the same in each may go without it.
func (a *Account) get(
	ctx context.Context,
	organization uuid.UUID,
	out any,
	query url.Values,
	segments ...string,
) error {
	token, err := a.client.credentials.Token(ctx, a.caller)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, a.client.timeout)
	defer cancel()
	req, err := a.client.newRequest(ctx, http.MethodGet, segments, query, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+token.Reveal())
	if organization != uuid.Nil() {
		req.Header.Set("X-Permit-Active-Org-Id", organization.String())
	}
	answer, err := httpcall.Do(a.client.http, req, "Permit API "+req.Method, maxAnswerBytes)
	switch {
	case httpcall.ConnectionFailed(err):
		return fmt.Errorf("%w: %w", errConnection, err)
	case err != nil:
		return fmt.Errorf("%w: the request to the Permit API failed: %w", ErrUnavailable, err)
	}
	if answer.Status < 200 || answer.Status > 299 {
		return &StatusError{
			Code: answer.Status, ErrorCode: errorCode(answer.Body), RetryAfter: answer.RetryAfter,
		}
	}
	if json.Unmarshal(answer.Body, out) != nil {
		// The error of the decoder can quote the answer.
		return fmt.Errorf("%w: the answer of the Permit API cannot be read", ErrUnavailable)
	}
	return nil
}

// hasStatus reports whether err is an answer of the Permit API with that status.
func hasStatus(err error, code int) bool {
	status, ok := errors.AsType[*StatusError](err)
	return ok && status.Code == code
}
