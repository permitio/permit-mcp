// Package audit writes one record for each call of a tool, and gives each call its trace.
package audit

import (
	"context"
	"log/slog"
	"strings"
	"time"
	"unicode"
	"uuid"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/permitio/permit-mcp/v2/internal/logging"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
)

// Outcome says how a call ended.
type Outcome string

// The outcomes of a call.
const (
	OK Outcome = "ok"
	// UnknownTool is a call of a tool that does not exist.
	UnknownTool Outcome = "unknown_tool"
	// InvalidInput is a call that is not one, or whose input the tool does not take.
	InvalidInput Outcome = "invalid_input"
	// MissingScope is a call whose token does not grant the scope of the tool.
	MissingScope Outcome = "missing_scope"
	// Limited is a call over a limit of this server or of the Permit API.
	Limited Outcome = "limited"
	// Refused is a call that the caller may not make.
	Refused Outcome = "refused"
	// Unavailable is a call that failed because another service did.
	Unavailable Outcome = "unavailable"
	// Unknown is a call that sent a change to Permit, where nobody knows whether Permit made all of
	// it, or that Permit made in another organization of the member.
	Unknown Outcome = "unknown"
	// Canceled is a call that its client gave up.
	Canceled Outcome = "canceled"
	// Failed is a call that failed in this server.
	Failed Outcome = "failed"
	// Asked is a call that ended with a question to a person. Their answer comes with another call.
	Asked Outcome = "asked"
	// Declined is a call whose change the person did not want.
	Declined Outcome = "declined"
	// Dismissed is a call whose question the person closed, or nobody answered.
	Dismissed Outcome = "dismissed"
)

// Confirmation says who agreed to the change of a call. It is empty when nobody had to, and when
// the call did not come so far.
type Confirmation string

// The confirmations.
const (
	// Confirmed says that a person answered the question of the server with yes.
	Confirmed Confirmation = "person"
	// NotConfirmed says that the server asked a person, and that no yes came that counts.
	NotConfirmed Confirmation = "asked"
	// CannotAsk says that a person should have been asked, and that the client has no way to.
	CannotAsk Confirmation = "cannot_ask"
)

// maxNameBytes is how much of a name from an access token is recorded. An identity provider may
// let a client choose its own id.
const maxNameBytes = 256

// Tool is what a record says of the tool.
type Tool struct {
	// Name is the name that clients call the tool by.
	Name string
	// Operation is what the tool does, such as "account.read". It stays when the name changes.
	Operation string
	// Tier is how much harm the tool can do.
	Tier string
}

// Log writes the records.
type Log struct {
	logger *slog.Logger
	tracer trace.Tracer
}

// New returns a Log that writes to logger, and to stderr when logger is nil. The calls get their
// traces from tracers; when it is nil they have none.
func New(logger *slog.Logger, tracers trace.TracerProvider) *Log {
	if tracers == nil {
		tracers = noop.NewTracerProvider()
	}
	return &Log{
		logger: logging.OrStderr(logger),
		tracer: tracers.Tracer("github.com/permitio/permit-mcp/v2/internal/audit"),
	}
}

// Call is a call that is under way. What runs the call fills in the fields as it learns them; End
// writes them.
type Call struct {
	// Organization is the one that the call acts in. Set it only once the Permit API has confirmed
	// it, as until then it is what the client says.
	Organization uuid.UUID
	// MemberID is the id at Permit of the member who makes the call, which is the same with each of
	// their logins. Set it only once the Permit API has said it.
	MemberID uuid.UUID
	// Operation is the one that the record names, which Begin takes from the tool. A tool that
	// runs one of several sets it to the id of that one, once it has found it. Never set it to what
	// the client wrote.
	Operation string
	// Targets are the ids of what the call is about.
	Targets []uuid.UUID
	// Outcome is how the call ended. An empty one is recorded as Failed.
	Outcome Outcome
	// Confirmation is who agreed to the change of the call.
	Confirmation Confirmation
	// Protocol is the version of the protocol that the call is served with, which its span names.
	// Never set it to what the client wrote.
	Protocol string

	log            *Log
	tool           Tool
	member, client string
	gateway        oauth.Gateway
	span           trace.Span
	begun          time.Time
}

// Begin starts the record and the trace of a call that caller makes. id is that of its JSON-RPC
// request. caller is nil when nobody signed in, and tool is empty when it does not exist: its name
// is then only what the client wrote, which has no place in the record.
//
// End the call with the context that Begin returns.
func (l *Log) Begin(
	ctx context.Context, id jsonrpc.ID, caller *oauth.Caller, tool Tool,
) (context.Context, *Call) {
	var gateway oauth.Gateway
	if pending, ok := ctx.Value(pendingKey{}).(*Pending); ok {
		pending.begun(id)
		gateway = pending.gateway
	}
	return l.begin(ctx, caller, tool, gateway)
}

func (l *Log) begin(
	ctx context.Context, caller *oauth.Caller, tool Tool, gateway oauth.Gateway,
) (context.Context, *Call) {
	name := "tools/call"
	attributes := []attribute.KeyValue{attribute.String("mcp.method.name", name)}
	if tool.Name != "" {
		name += " " + tool.Name
		attributes = append(attributes, attribute.String("gen_ai.tool.name", tool.Name))
	}
	// A trace that a client sends along is not taken over, as the client would choose the trace id
	// of the record.
	ctx, span := l.tracer.Start(ctx, name, trace.WithNewRoot(),
		trace.WithSpanKind(trace.SpanKindServer), trace.WithAttributes(attributes...))
	call := &Call{
		Operation: tool.Operation, log: l, tool: tool, gateway: gateway, span: span,
		begun: time.Now(),
	}
	if caller != nil {
		call.member, call.client = cut(caller.Subject), cut(caller.ClientID)
	}
	return ctx, call
}

// End writes the record and ends the span. Call it once.
func (c *Call) End(ctx context.Context) {
	if c.Outcome == "" {
		c.Outcome = Failed
	}
	targets := make([]string, len(c.Targets))
	for i, target := range c.Targets {
		targets[i] = target.String()
	}
	var traceID string
	if c.span.SpanContext().HasTraceID() {
		traceID = c.span.SpanContext().TraceID().String()
	}
	record := []slog.Attr{
		slog.String("organization", known(c.Organization)),
		slog.String("member", c.member),
		slog.String("member_id", known(c.MemberID)),
		slog.String("client", c.client),
		slog.String("tool", c.tool.Name),
		slog.String("operation", c.Operation),
		slog.Any("target_ids", targets),
		slog.String("tier", c.tool.Tier),
		slog.String("outcome", string(c.Outcome)),
		slog.String("confirmation", string(c.Confirmation)),
		slog.Duration("duration", time.Since(c.begun)),
		slog.String("trace_id", traceID),
	}
	c.log.logger.LogAttrs(ctx, slog.LevelInfo, "tool call",
		append(record, gatewayAttrs(c.gateway)...)...)
	if c.Protocol != "" {
		c.span.SetAttributes(attribute.String("mcp.protocol.version", c.Protocol))
	}
	if c.Outcome != OK && c.Outcome != Asked {
		c.span.SetAttributes(attribute.String("error.type", string(c.Outcome)))
		c.span.SetStatus(codes.Error, "")
	}
	c.span.End()
}

// known returns the text of id, or nothing for the nil UUID, which stands for one that nobody has
// confirmed.
func known(id uuid.UUID) string {
	if id == uuid.Nil() {
		return ""
	}
	return id.String()
}

// gatewayAttrs returns what a record says of the gateway of a call: nothing when there was none,
// and who the token names only when it is valid.
func gatewayAttrs(gateway oauth.Gateway) []slog.Attr {
	if gateway.State == "" {
		return nil
	}
	said := []slog.Attr{slog.String("gateway", string(gateway.State))}
	if gateway.State == oauth.GatewayValid {
		said = append(said,
			slog.String("gateway_host", cut(gateway.Host)),
			slog.String("gateway_person", cut(gateway.Person)),
			slog.String("gateway_token_id", cut(gateway.TokenID)),
		)
	}
	return said
}

// RequestRefused writes that a request of caller is refused, and why. It is not a record of a call,
// as nobody knows whether the request is one. The reason holds nothing that the client sent.
func (l *Log) RequestRefused(ctx context.Context, caller *oauth.Caller, reason string) {
	var member, client string
	if caller != nil {
		member, client = cut(caller.Subject), cut(caller.ClientID)
	}
	l.logger.LogAttrs(ctx, slog.LevelWarn, "refused a request", slog.String("reason", reason),
		slog.String("member", member), slog.String("client", client))
}

// cut returns the start of a name that is too long to record. What a person would not see in it is
// shown as the character for something unknown, so that no name looks like another one.
func cut(name string) string {
	if len(name) > maxNameBytes {
		name = strings.ToValidUTF8(name[:maxNameBytes], "")
	}
	return strings.Map(func(letter rune) rune {
		if logging.Unseen(letter) {
			return unicode.ReplacementChar
		}
		return letter
	}, name)
}
