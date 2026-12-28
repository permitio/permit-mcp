package permitapi

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"
	"uuid"

	"github.com/permitio/permit-mcp/v2/internal/logging"
)

const (
	// keyKept is how long after its fetch a key is used again. That is long enough for the
	// questions of one conversation to share a fetch, and short enough that a member who lost
	// write access, or a key that was rotated, is out soon.
	keyKept = 5 * time.Minute
	// maxKeys bounds the keys that are kept, and so the memory. It is far more than the
	// environments that are asked about within keyKept, and few enough to go through all of them
	// each time one is added.
	maxKeys = 1000
)

// keyCache keeps the API keys of environments in memory.
type keyCache struct {
	now func() time.Time

	mu   sync.Mutex
	kept map[keyID]keptKey
}

// keyID is who fetched a key, and for what. Only the Permit API knows who may have which key, so
// nobody gets one that another caller fetched, or the same caller in another organization, where a
// project can have the same name.
type keyID struct {
	// caller is empty for the server itself. That of a member never is.
	caller       string
	organization uuid.UUID
	// project and environment are as the caller gave them, each an id or a key.
	project, environment string
}

type keptKey struct {
	key     logging.Secret
	expires time.Time
}

func newKeyCache() *keyCache {
	return &keyCache{now: time.Now, kept: map[keyID]keptKey{}}
}

// Open returns a Decider for an environment of the organization of session. project and environment
// are each an id or a key.
//
// The PDP is asked with the API key of the environment. That is the key of the server when it is
// for this very environment. Any other the Permit API has to give to the caller, which is what
// shows that they may ask.
//
// Open a Decider for each tool call and do not keep it, because its key is not fetched again.
func (p *PDP) Open(
	ctx context.Context, session *Session, project, environment string,
) (*Decider, error) {
	id := keyID{session.caller.Key(), session.organization.ID, project, environment}
	if key, ok := p.keys.get(id); ok {
		return &Decider{pdp: p, key: key, id: id}, nil
	}
	own, err := hasKeyOf(ctx, session, project, environment)
	if err != nil {
		return nil, keyError(err)
	}
	if own {
		key, failed := session.client.credentials.Token(ctx, nil)
		if failed != nil {
			return nil, failed
		}
		return &Decider{pdp: p, key: key}, nil
	}
	// The access is checked while the request runs, so the time counts from before it.
	expires := p.keys.now().Add(keyKept)
	key, err := fetchKey(ctx, session, project, environment)
	if err != nil {
		return nil, keyError(err)
	}
	p.keys.add(id, key, expires)
	return &Decider{pdp: p, key: key, id: id}, nil
}

// hasKeyOf reports whether the server acts with the API key of the environment. When it is not
// given by ids, the Permit API says which one it is.
func hasKeyOf(
	ctx context.Context, session *Session, project, environment string,
) (bool, error) {
	if session.caller != nil {
		return false, nil
	}
	// The one grant of an API key is its scope.
	scope := session.grants[0]
	if scope.ObjectType != "env" {
		return false, nil
	}
	projectID, noProjectID := uuid.Parse(project)
	environmentID, noEnvironmentID := uuid.Parse(environment)
	if noProjectID != nil || noEnvironmentID != nil {
		var found struct {
			ID             uuid.UUID `json:"id"`
			ProjectID      uuid.UUID `json:"project_id"`
			OrganizationID uuid.UUID `json:"organization_id"`
		}
		err := session.Read(ctx, &found, nil, "v2", "projects", project, "envs", environment)
		if err != nil {
			return false, err
		}
		if found.OrganizationID != session.organization.ID {
			return false, nil
		}
		projectID, environmentID = found.ProjectID, found.ID
	}
	return projectID == scope.ProjectID && environmentID == scope.EnvironmentID, nil
}

// fetchKey asks the Permit API for the API key of the environment.
func fetchKey(
	ctx context.Context, session *Session, project, environment string,
) (logging.Secret, error) {
	var answer struct {
		Grant

		Secret string `json:"secret"`
	}
	err := session.Read(ctx, &answer, nil, "v2", "api-key", project, environment)
	switch {
	case err != nil:
		return logging.Secret{}, err
	// When the member loses the grant in the organization, the Permit API runs the request in
	// another one of theirs, which can have a project and an environment of the same names. An
	// answer that names another one is refused already, and here one that names none.
	case answer.OrganizationID != session.organization.ID:
		return logging.Secret{}, fmt.Errorf("%w: the Permit API does not say which organization"+
			" the key is of", ErrUnavailable)
	case isAnother(project, answer.ProjectID), isAnother(environment, answer.EnvironmentID):
		return logging.Secret{}, fmt.Errorf("%w: the Permit API gave a key of another environment",
			ErrUnavailable)
	case answer.Secret == "":
		return logging.Secret{}, fmt.Errorf("%w: the Permit API gave no key", ErrUnavailable)
	}
	return logging.NewSecret(answer.Secret), nil
}

// isAnother reports whether given is an id and the answered one is another. The nil UUID is no
// answer.
func isAnother(given string, answered uuid.UUID) bool {
	id, err := uuid.Parse(given)
	return err == nil && answered != uuid.Nil() && answered != id
}

// keyError gives the answers of the Permit API their meaning in a request for an environment or
// its key.
func keyError(err error) error {
	switch {
	case hasStatus(err, http.StatusForbidden):
		return ErrNoKeyAccess
	case hasStatus(err, http.StatusNotFound):
		return ErrEnvironmentNotFound
	}
	return err
}

func (c *keyCache) get(id keyID) (logging.Secret, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	found, ok := c.kept[id]
	if !ok || !c.now().Before(found.expires) {
		return logging.Secret{}, false
	}
	return found.key, true
}

// add keeps key until expires. It removes the expired keys and then, when there is still no room,
// the one that expires first.
func (c *keyCache) add(id keyID, key logging.Secret, expires time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.kept, id)
	now := c.now()
	var first keyID
	var firstExpires time.Time
	for other, kept := range c.kept {
		switch {
		case !now.Before(kept.expires):
			delete(c.kept, other)
		case firstExpires.IsZero() || kept.expires.Before(firstExpires):
			first, firstExpires = other, kept.expires
		}
	}
	if len(c.kept) >= maxKeys {
		delete(c.kept, first)
	}
	c.kept[id] = keptKey{key, expires}
}

// drop removes key, unless another one has taken its place.
func (c *keyCache) drop(id keyID, key logging.Secret) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if found, ok := c.kept[id]; ok && found.key.Reveal() == key.Reveal() {
		delete(c.kept, id)
	}
}
