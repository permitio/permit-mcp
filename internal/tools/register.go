// Package tools holds the tools of the server. Each is registered with add, which checks the scope
// and the limits of a call, writes its audit record and maps its error.
package tools

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"runtime/debug"
	"time"
	"uuid"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/audit"
	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/limits"
	"github.com/permitio/permit-mcp/v2/internal/logging"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
	"github.com/permitio/permit-mcp/v2/internal/permitapi"
	"github.com/permitio/permit-mcp/v2/internal/plan"
)

// maxNameLength is the longest name of a tool that every client takes.
const maxNameLength = 64

// callTimeout is how long a call may take. Many clients and proxies give up after a minute, and the
// keys for the token can take 5 seconds of that. A call that runs into this is still answered and
// recorded, so the person hears what went wrong.
const callTimeout = 50 * time.Second

// askTimeout is how long a call may take in which the SDK asks a person and runs the tool again. It
// does so for a client of the older version of the protocol, and only over stdio. The answer comes
// too late when the plan has expired.
const askTimeout = plan.Lifetime + callTimeout

// The limits of the calls. They are far above what one person or agent needs, and keep one that
// runs wild from using up what the Permit API allows for all.
var (
	callerLimit       = limits.Limit{PerMinute: 120, Burst: 30}
	organizationLimit = limits.Limit{PerMinute: 600, Burst: 100}
)

// budgetSize returns how much memory the answers for all calls may take together, for a process
// with that limit of its memory: half of it, but at least the room for one plan, which is its
// answers, what it makes of them, and 4 MiB for each read that is under way. Without a limit it is
// what a process with 1 GiB has.
func budgetSize(limit int64) int64 {
	if limit == math.MaxInt64 {
		limit = 1 << 30
	}
	return max(limit/2, (1+madeOfAnswer)*maxWeight+maxReads*(4<<20))
}

// Deps is what the tools work with.
type Deps struct {
	// API sends the requests of the tools to the Permit API.
	API *permitapi.Client
	// Catalog has the operations of the Permit API. When it is nil there are none.
	Catalog *catalog.Catalog
	// PDP answers the questions of the decision tools.
	PDP *permitapi.PDP
	// Changes is what the tools need that change something. When it is nil the server only reads
	// and has none of them.
	Changes *Changes
	// Switches can turn off changes, and close the server to organizations and members, while it
	// runs. When it is nil nothing is turned off.
	Switches Switches
	// RequireEnabled closes the server to every organization that does not have MCP turned on at
	// Permit.
	RequireEnabled bool
	// APIKey says that the server acts with an API key for one local client, so that nobody signs
	// in. Without it, a call that has no signed-in caller is refused.
	APIKey bool
	// Audit writes the record of each call. When it is nil the records go to Logger.
	Audit *audit.Log
	// Logger receives why a call failed. When it is nil that goes to stderr.
	Logger *slog.Logger
	// Counter counts the calls for the limits, for all replicas together. When it is nil each
	// replica counts for itself.
	Counter limits.Counter
}

// Info is what the server knows of a tool besides what its clients see.
type Info struct {
	Name string
	// Scope is the one that the token of a caller must grant. A call can need another one, which
	// Needs returns.
	Scope string
	// Operation is what the audit record calls the tool, whatever its name becomes.
	Operation string
	Tier      catalog.Tier

	needs  func(arguments []byte, canAsk bool) (scope string, targets []uuid.UUID)
	blocks func(caller *oauth.Caller) bool
}

// Blocks reports whether the tool refuses the caller now whatever they granted, as they are a
// member whose login is blocked. Nobody is to ask them for a scope. It does not find one who is
// blocked by their id at Permit, as Permit was not asked yet who they are.
func (i Info) Blocks(caller *oauth.Caller) bool { return i.blocks(caller) }

// Needs returns the scope that a call over HTTP needs now, and the ids of what it is about. While
// changes are turned off, a call that would change something needs no more than one that reads: it
// is refused whatever its caller granted, so nobody is asked to grant more. The arguments are the
// JSON that the client sent, or empty when it sent none, and meta is the _meta of its request.
func (i Info) Needs(arguments []byte, meta mcp.Meta) (scope string, targets []uuid.UUID) {
	request := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Meta: meta}}
	return i.needs(arguments, asksForItself(request))
}

// Register registers the tools on s and returns what there is to know of them. Add the middleware
// that covers their calls after it, because the last one added is the first to run.
func Register(s *mcp.Server, deps Deps) []Info {
	r := newRegistry(s, deps)
	add(r, whoami())
	add(r, searchOperations())
	add(r, describeOperation())
	add(r, read())
	if deps.Changes != nil {
		add(r, planChange(r.deps.Catalog))
		add(r, apply(catalog.TierDataWrite))
		add(r, apply(catalog.TierPolicyWrite))
		add(r, apply(catalog.TierDelete))
		add(r, apply(catalog.TierAdmin))
	}
	add(r, checkTool())
	add(r, checkBulkTool())
	add(r, whoCanTool())
	add(r, whatCanTool())
	return r.infos
}

// definition is a tool whose input is an In and whose result is an Out. Their schemas come from
// the types: an In allows no other fields than its own, and an Out does.
type definition[In, Out any] struct {
	name, title, description string
	scope, operation         string
	tier                     catalog.Tier
	// destructive says that the tool can change or remove what is there, and idempotent that a
	// second call with the same input changes nothing more.
	destructive, idempotent bool
	// scopeOf returns the scope that a call with this input needs, or an empty string for the usual
	// one, which is scope. It is nil for a tool whose calls all need that one. canAsk says that the
	// client can show a person a form of the server. It is also asked about an input that the SDK
	// then refuses, so it must take any In. The client is told what it returns, so that is a scope
	// of the package oauth and never a text of the input.
	scopeOf func(in In, canAsk bool) string
	// targets returns the ids in the input that say what the call is about, for the audit record.
	// What is not a UUID is left out of it, as it is any text that a client likes.
	targets func(In) []string
	// run does the work. The user sees none of the text of its error, but what explain says of it.
	run func(context.Context, *call, In) (Out, error)
}

// scopeFor returns the scope that a call with this input needs.
func (d definition[In, Out]) scopeFor(in In, canAsk bool) string {
	if d.scopeOf == nil {
		return d.scope
	}
	return cmp.Or(d.scopeOf(in, canAsk), d.scope)
}

// needs says what a call needs before the SDK has read its input. It reads the input as the SDK
// does: a name matches in its own case only, the last of two values counts, and text may be cut
// off. What cannot be read needs the usual scope. The SDK refuses nearly all of it, and the handler
// checks the scope of what it takes, such as 1e1 for a whole number.
func (d definition[In, Out]) needs(
	arguments []byte, canAsk bool,
) (scope string, targets []uuid.UUID) {
	defer func() {
		// The handler runs into the same bug, where the guard of the server covers it.
		if recover() != nil {
			scope, targets = d.scope, nil
		}
	}()
	var in In
	if len(arguments) > 0 && json.Unmarshal(arguments, &in, json.RejectUnknownMembers(true),
		jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true)) != nil {
		return d.scope, nil
	}
	return d.scopeFor(in, canAsk), ids(d.targets(in))
}

// registry is what the calls of the tools share.
type registry struct {
	server *mcp.Server
	deps   Deps
	infos  []Info
	byName map[string]Info
	// caller bounds the calls of one caller. It is charged first, and so it is what protects the
	// requests that open a session: until the Permit API has confirmed the organization, its id is
	// only what a client says, and charging that would let anyone use up the calls of others.
	caller *limits.Shared
	// organization bounds the calls in one organization, by all its members together.
	organization *limits.Shared
	// budget bounds the memory that the answers for all calls take together.
	budget *limits.Budget
}

// newRegistry returns a registry, and has s run every call and every list of tools through it.
func newRegistry(s *mcp.Server, deps Deps) *registry {
	deps.Logger = logging.OrStderr(deps.Logger)
	if deps.Catalog == nil {
		deps.Catalog = new(catalog.Catalog)
	}
	if deps.Audit == nil {
		deps.Audit = audit.New(deps.Logger, nil)
	}
	r := &registry{
		server: s, deps: deps, byName: map[string]Info{},
		caller: limits.NewShared("caller", callerLimit, deps.Counter, deps.Logger),
		organization: limits.NewShared(
			"organization", organizationLimit, deps.Counter, deps.Logger),
		budget: limits.NewBudget(budgetSize(debug.SetMemoryLimit(-1))),
	}
	s.AddReceivingMiddleware(r.record, r.list)
	return r
}

// add registers a tool. It is the only way to do so. It panics when the definition is not
// complete, as mcp.AddTool does, because that is a mistake in the code.
func add[In, Out any](r *registry, d definition[In, Out]) {
	info := Info{
		Name: d.name, Scope: d.scope, Operation: d.operation, Tier: d.tier,
		needs: func(arguments []byte, canAsk bool) (string, []uuid.UUID) {
			scope, targets := d.needs(arguments, canAsk)
			if r.changesAreOff() {
				scope = oauth.ScopeRead
			}
			return scope, targets
		},
		blocks: func(caller *oauth.Caller) bool { return r.blocks(caller, uuid.Nil()) },
	}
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
			ReadOnlyHint:    d.tier.Scope() == oauth.ScopeRead,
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
		ctx, cancel := context.WithTimeout(ctx, callTimeout)
		defer cancel()
		// This covers every tool, and a panic too.
		ctx, giveBack := r.budget.Begin(ctx)
		defer giveBack()
		// This is what is recorded when run panics.
		c.record.Outcome = audit.Failed
		c.record.Targets = ids(d.targets(in))
		c.reply = replyOf(req)
		err := c.authorize(req, d.scopeFor(in, c.reply.canAsk))
		var out Out
		if err == nil {
			out, err = d.run(ctx, c, in)
		}
		if ask, ok := errors.AsType[*askError](err); ok {
			c.record.Outcome = audit.Asked
			return &mcp.CallToolResult{
				InputRequests: mcp.InputRequestMap{confirmKey: ask.form}, RequestState: ask.state,
			}, none, nil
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
	scope := info.Tier.Scope()
	switch {
	case info.Name == "" || len(info.Name) > maxNameLength:
		return fmt.Errorf("a name has 1 to %d characters", maxNameLength)
	case info.Operation == "":
		return errors.New("there is no operation")
	case scope == "":
		return errors.New("the tier does not exist")
	case info.Scope != scope:
		return errors.New("the scope is not the one of the tier")
	case scope == oauth.ScopeRead && destructive, info.Tier == catalog.TierDelete && !destructive:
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
		record.Protocol = protocolOf(request)

		c := &call{registry: r, record: record, tier: info.Tier}
		if wait := r.caller.Take(ctx, caller.Key()); wait > 0 {
			return c.refuse(ctx, &limitError{"You make", wait}), nil
		}
		// This holds until the tool runs.
		record.Outcome = audit.InvalidInput
		if !known {
			record.Outcome = audit.UnknownTool
		}
		running, cancel := context.WithTimeout(ctx, askTimeout)
		defer cancel()
		res, err := next(context.WithValue(running, callKey{}, c), method, req)
		if err != nil && record.Outcome == audit.OK {
			// The result does not fit the schema of the tool. The error can quote it.
			record.Outcome = audit.Failed
			r.deps.Logger.ErrorContext(ctx, "a tool gave a result that is not valid",
				"tool", info.Name)
			return nil, errInternal
		}
		if err != nil && record.Outcome == audit.Asked {
			// The SDK asked within the call, and got no answer or one that does not fit the form.
			if errors.Is(err, mcp.ErrConnectionClosed) {
				// Nobody could answer any more. The error can come before ctx ends.
				return c.refuse(ctx, &applyError{audit.Canceled, textCanceled, err}), nil
			}
			return c.refuse(ctx, &applyError{audit.Dismissed, textDismissed, err}), nil
		}
		return res, err
	}
}

// protocolOf returns the version of the protocol that a call is served with. A call of 2026-07-28
// names it, and any other is one of 2025-11-25. ProtocolVersion would return what the client wrote
// in initialize, which can be any text.
func protocolOf(request *mcp.CallToolRequest) string {
	const newest = "2026-07-28"
	if request.Params.Meta[mcp.MetaKeyProtocolVersion] == newest {
		return newest
	}
	return "2025-11-25"
}

// callerOf returns the signed-in caller of a request.
func callerOf(req mcp.Request) (*oauth.Caller, error) {
	extra := req.GetExtra()
	if extra == nil {
		return nil, oauth.ErrNoCaller
	}
	return oauth.CallerFrom(extra.TokenInfo)
}
