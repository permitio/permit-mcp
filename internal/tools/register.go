// Package tools holds the tools of the server. Each is registered with add, which checks the scope
// and the limits of a call, writes its audit record and maps its error.
package tools

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"
	"uuid"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/audit"
	"github.com/permitio/permit-mcp/v2/internal/limits"
	"github.com/permitio/permit-mcp/v2/internal/logging"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
	"github.com/permitio/permit-mcp/v2/internal/permitapi"
)

// maxNameLength is the longest name of a tool that every client takes.
const maxNameLength = 64

// callTimeout is how long a call may take. Many clients and proxies give up after a minute, and the
// keys for the token can take 5 seconds of that. A call that runs into this is still answered and
// recorded, so the person hears what went wrong.
const callTimeout = 50 * time.Second

// The limits of the calls. They are far above what one person or agent needs, and keep one that
// runs wild from using up what the Permit API allows for all.
var (
	callerLimit       = limits.Limit{PerMinute: 120, Burst: 30}
	organizationLimit = limits.Limit{PerMinute: 600, Burst: 100}
)

// Tier says how much harm a tool can do.
type Tier string

// The tiers of the tools.
const (
	TierRead        Tier = "read"
	TierDataWrite   Tier = "data_write"
	TierPolicyWrite Tier = "policy_write"
	TierDelete      Tier = "delete"
	TierAdmin       Tier = "admin"
)

// Deps is what the tools work with.
type Deps struct {
	// API sends the requests of the tools to the Permit API.
	API *permitapi.Client
	// APIKey says that the server acts with an API key for one local client, so that nobody signs
	// in. Without it, a call that has no signed-in caller is refused.
	APIKey bool
	// Audit writes the record of each call. When it is nil the records go to Logger.
	Audit *audit.Log
	// Logger receives why a call failed. When it is nil that goes to stderr.
	Logger *slog.Logger
}

// Info is what the server knows of a tool besides what its clients see.
type Info struct {
	Name string
	// Scope is the one that the token of a caller must grant.
	Scope string
	// Operation is what the audit record calls the tool, whatever its name becomes.
	Operation string
	Tier      Tier
}

// Register registers the tools on s and returns what there is to know of them. Add the middleware
// that covers their calls after it, because the last one added is the first to run.
func Register(s *mcp.Server, deps Deps) []Info {
	r := newRegistry(s, deps)
	add(r, whoami())
	return r.infos
}

// definition is a tool whose input is an In and whose result is an Out. Their schemas come from
// the types: an In allows no other fields than its own, and an Out does.
type definition[In, Out any] struct {
	name, title, description string
	scope, operation         string
	tier                     Tier
	// destructive says that the tool can change or remove what is there, and idempotent that a
	// second call with the same input changes nothing more.
	destructive, idempotent bool
	// targets returns the ids in the input that say what the call is about, for the audit record.
	// What is not a UUID is left out of it, as it is any text that a client likes.
	targets func(In) []string
	// run does the work. The user sees none of the text of its error, but what explain says of it.
	run func(context.Context, *call, In) (Out, error)
}

// registry is what the calls of the tools share.
type registry struct {
	server *mcp.Server
	deps   Deps
	infos  []Info
	byName map[string]Info
	// callers bounds the calls of one caller. It is charged first, and so it is what protects the
	// requests that open a session: until the Permit API has confirmed the organization, its id is
	// only what a client says, and charging that would let anyone use up the calls of others.
	callers *limits.Limiter
	// organizations bounds the calls in one organization, by all its members together.
	organizations *limits.Limiter
}

// newRegistry returns a registry, and has s run every call through it.
func newRegistry(s *mcp.Server, deps Deps) *registry {
	deps.Logger = logging.OrStderr(deps.Logger)
	if deps.Audit == nil {
		deps.Audit = audit.New(deps.Logger, nil)
	}
	r := &registry{
		server: s, deps: deps, byName: map[string]Info{},
		callers: limits.New(callerLimit), organizations: limits.New(organizationLimit),
	}
	s.AddReceivingMiddleware(r.record)
	return r
}

// add registers a tool. It is the only way to do so. It panics when the definition is not
// complete, as mcp.AddTool does, because that is a mistake in the code.
func add[In, Out any](r *registry, d definition[In, Out]) {
	info := Info{Name: d.name, Scope: d.scope, Operation: d.operation, Tier: d.tier}
	if _, taken := r.byName[d.name]; taken {
		panic(fmt.Sprintf("tools: there are two tools named %q", d.name))
	}
	if d.targets == nil || d.run == nil || d.title == "" || d.description == "" {
		panic(fmt.Sprintf("tools: the definition of %q is not complete", d.name))
	}
	if err := check(info, d.destructive); err != nil {
		panic(fmt.Sprintf("tools: %q: %v", d.name, err))
	}
	result, err := jsonschema.For[Out](nil)
	if err != nil {
		panic(fmt.Sprintf("tools: the result of %q: %v", d.name, err))
	}
	allowMore(result)
	tool := &mcp.Tool{
		Name: d.name, Title: d.title, Description: d.description, OutputSchema: result,
		Annotations: &mcp.ToolAnnotations{
			Title:           d.title,
			ReadOnlyHint:    d.tier == TierRead,
			DestructiveHint: &d.destructive,
			IdempotentHint:  d.idempotent,
		},
	}
	//nolint:forbidigo // This is the one place that registers tools.
	mcp.AddTool(r.server, tool, func(
		ctx context.Context, req *mcp.CallToolRequest, in In,
	) (*mcp.CallToolResult, Out, error) {
		var none Out
		c, ok := ctx.Value(callKey{}).(*call)
		if !ok {
			return nil, none, errInternal
		}
		// This is what is recorded when run panics.
		c.record.Outcome = audit.Failed
		c.record.Targets = ids(d.targets(in))
		err := c.authorize(req, d.scope)
		var out Out
		if err == nil {
			out, err = d.run(ctx, c, in)
		}
		if err != nil {
			return c.refuse(ctx, err), none, nil
		}
		c.record.Outcome = audit.OK
		return nil, out, nil
	})
	r.infos = append(r.infos, info)
	r.byName[d.name] = info
}

// allowMore changes the schema of a Go type so that its objects allow other fields at any depth.
// Clients keep the schemas that they listed, and some check each result with them. Those would
// refuse every result of a tool once a new version of the server adds a field to it.
func allowMore(schema *jsonschema.Schema) {
	if schema == nil {
		return
	}
	// The schema that nothing fits is what stands for false. A map has the one of its values here.
	if others := schema.AdditionalProperties; others != nil && others.Not != nil {
		schema.AdditionalProperties = nil
	}
	allowMore(schema.AdditionalProperties)
	allowMore(schema.Items)
	for _, property := range schema.Properties {
		allowMore(property)
	}
}

// check returns what is wrong with a tool.
func check(info Info, destructive bool) error {
	switch info.Scope {
	case oauth.ScopeRead, oauth.ScopeDataWrite, oauth.ScopePolicyWrite, oauth.ScopeDelete,
		oauth.ScopeAdmin:
	default:
		return errors.New("the scope is none of this server")
	}
	switch info.Tier {
	case TierRead, TierDataWrite, TierPolicyWrite, TierDelete, TierAdmin:
	default:
		return errors.New("the tier does not exist")
	}
	switch {
	case info.Name == "" || len(info.Name) > maxNameLength:
		return fmt.Errorf("a name has 1 to %d characters", maxNameLength)
	case info.Operation == "":
		return errors.New("there is no operation")
	case (info.Tier == TierRead) != (info.Scope == oauth.ScopeRead):
		return errors.New("the tier read and the scope to read go together")
	case info.Tier == TierRead && destructive, info.Tier == TierDelete && !destructive:
		return errors.New("a tool that reads destroys nothing, and one that deletes does")
	}
	return nil
}

// ids returns the texts that are UUIDs.
func ids(texts []string) []uuid.UUID {
	var found []uuid.UUID
	for _, text := range texts {
		if id, err := uuid.Parse(text); err == nil {
			found = append(found, id)
		}
	}
	return found
}

// errInternal is what a client sees of a failure of the server.
var errInternal = &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "internal error"}

// record is a middleware that gives each call of a tool its audit record, its trace and the limit
// of its caller. It runs before the SDK looks for the tool and checks the input, so it covers the
// calls that the SDK refuses too.
func (r *registry) record(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		request, ok := req.(*mcp.CallToolRequest)
		if !ok || !mcp.HasParams(request) {
			return next(ctx, method, req)
		}
		// Nobody signs in for a server with an API key, and add refuses the call where someone has
		// to, so it does not matter here why there is no caller.
		caller, _ := callerOf(request)
		info, known := r.byName[request.Params.Name]
		ctx, record := r.deps.Audit.Begin(ctx, request.ID, caller, audit.Tool{
			Name: info.Name, Operation: info.Operation, Tier: string(info.Tier),
		})
		// A panic passes through here on its way to the guard of the server.
		defer record.End(ctx)

		c := &call{registry: r, record: record}
		if wait := r.callers.Take(caller.Key()); wait > 0 {
			return c.refuse(ctx, &limitError{"You make", wait}), nil
		}
		// This holds until the tool runs.
		record.Outcome = audit.InvalidInput
		if !known {
			record.Outcome = audit.UnknownTool
		}
		running, cancel := context.WithTimeout(ctx, callTimeout)
		defer cancel()
		res, err := next(context.WithValue(running, callKey{}, c), method, req)
		if err != nil && record.Outcome == audit.OK {
			// The result does not fit the schema of the tool. The error can quote it.
			record.Outcome = audit.Failed
			r.deps.Logger.ErrorContext(ctx, "a tool gave a result that is not valid",
				"tool", info.Name)
			return nil, errInternal
		}
		return res, err
	}
}

// callerOf returns the signed-in caller of a request.
func callerOf(req *mcp.CallToolRequest) (*oauth.Caller, error) {
	if req.Extra == nil {
		return nil, oauth.ErrNoCaller
	}
	return oauth.CallerFrom(req.Extra.TokenInfo)
}
