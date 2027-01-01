package audit_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"uuid"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/permitio/permit-mcp/v2/internal/audit"
	"github.com/permitio/permit-mcp/v2/internal/logging"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
)

var (
	org    = uuid.MustParse("aaaaaaaa-0000-4000-8000-00000000000a")
	person = uuid.MustParse("11111111-0000-4000-8000-000000000001")
	caller = &oauth.Caller{
		Issuer: "https://issuer.test", Subject: "dana", ClientID: "client",
		Token: logging.NewSecret("planted-secret"),
	}
	tool = audit.Tool{Name: "a_tool", Operation: "thing.read", Tier: "read"}
)

// newLog returns a Log, and functions that return the records and the spans so far.
func newLog(t *testing.T) (*audit.Log, func() []map[string]any, func() tracetest.SpanStubs) {
	t.Helper()
	var written bytes.Buffer
	spans := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(spans))
	log := audit.New(slog.New(slog.NewJSONHandler(&written, nil)), provider)
	return log, func() []map[string]any {
		var records []map[string]any
		for line := range strings.Lines(written.String()) {
			record := map[string]any{}
			if err := json.Unmarshal([]byte(line), &record); err != nil {
				t.Fatal(err)
			}
			records = append(records, record)
		}
		return records
	}, spans.GetSpans
}

func id(t *testing.T, value any) jsonrpc.ID {
	t.Helper()
	made, err := jsonrpc.MakeID(value)
	if err != nil {
		t.Fatal(err)
	}
	return made
}

func request(t *testing.T, id jsonrpc.ID, method, params string) *jsonrpc.Request {
	t.Helper()
	return &jsonrpc.Request{ID: id, Method: method, Params: json.RawMessage(params)}
}

func TestRecordOfACall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		log, records, spans := newLog(t)
		ctx, call := log.Begin(t.Context(), id(t, "1"), caller, tool)
		call.Organization, call.MemberID = org, person
		call.Targets = []uuid.UUID{org}
		call.Outcome, call.Confirmation = audit.OK, audit.Confirmed
		call.Protocol = "2026-07-28"
		time.Sleep(1500 * time.Millisecond)
		call.End(ctx)

		got := records()
		if len(got) != 1 {
			t.Fatalf("%d records, want 1", len(got))
		}
		span := spans()[0]
		want := map[string]any{
			"level": "INFO", "msg": "tool call", "time": got[0]["time"],
			"organization": org.String(), "member": "dana", "client": "client", "tool": "a_tool",
			"member_id": person.String(),
			"operation": "thing.read", "target_ids": []any{org.String()}, "tier": "read",
			"outcome": "ok", "confirmation": "person", "duration": 1_500_000_000,
			"trace_id": span.SpanContext.TraceID().String(),
		}
		wantText, gotText := asJSON(t, want), asJSON(t, got[0])
		if gotText != wantText {
			t.Errorf("the record is\n%s, want\n%s", gotText, wantText)
		}
		if span.Name != "tools/call a_tool" || span.Status.Code == codes.Error {
			t.Errorf("the span is %q with the status %v", span.Name, span.Status)
		}
		// Nothing says who made the call, or where.
		if !slices.Equal(span.Attributes, []attribute.KeyValue{
			attribute.String("mcp.method.name", "tools/call"),
			attribute.String("gen_ai.tool.name", "a_tool"),
			attribute.String("mcp.protocol.version", "2026-07-28"),
		}) {
			t.Errorf("the span has the attributes %s", asJSON(t, span.Attributes))
		}
	})
}

func asJSON(t *testing.T, value any) string {
	t.Helper()
	text, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

// TestARecordStartsAsAFailure checks what is recorded of a call that sets nothing, as one that
// panics may.
func TestARecordStartsAsAFailure(t *testing.T) {
	log, records, spans := newLog(t)
	ctx, call := log.Begin(t.Context(), id(t, "1"), nil, audit.Tool{})
	call.End(ctx)
	got := records()[0]
	for _, name := range []string{
		"organization", "member", "member_id", "client", "tool", "operation", "tier",
		"confirmation",
	} {
		if got[name] != "" {
			t.Errorf("%s is %v", name, got[name])
		}
	}
	if targets, ok := got["target_ids"].([]any); !ok || len(targets) != 0 {
		t.Errorf("target_ids is %v, want an empty list", got["target_ids"])
	}
	if got["outcome"] != "failed" {
		t.Errorf("the outcome is %v", got["outcome"])
	}
	span := spans()[0]
	if span.Name != "tools/call" || span.Status.Code != codes.Error {
		t.Errorf("the span is %q with the status %v", span.Name, span.Status)
	}
	if want := []attribute.KeyValue{
		attribute.String("mcp.method.name", "tools/call"), attribute.String("error.type", "failed"),
	}; !slices.Equal(span.Attributes, want) {
		t.Errorf("the span has the attributes %v, want %v", span.Attributes, want)
	}
}

// TestAQuestionIsNoError has a call that ends with a question to a person, as it is meant to.
func TestAQuestionIsNoError(t *testing.T) {
	log, records, spans := newLog(t)
	ctx, call := log.Begin(t.Context(), id(t, "1"), caller, tool)
	call.Outcome = audit.Asked
	call.End(ctx)
	if got := records()[0]["outcome"]; got != "asked" {
		t.Errorf("the outcome is %v", got)
	}
	if span := spans()[0]; span.Status.Code == codes.Error || len(span.Attributes) != 2 {
		t.Errorf("the span has the status %v and the attributes %v", span.Status, span.Attributes)
	}
}

// TestWithoutTraces has a server that sends its traces nowhere.
func TestWithoutTraces(t *testing.T) {
	var written bytes.Buffer
	log := audit.New(slog.New(slog.NewJSONHandler(&written, nil)), nil)
	ctx, call := log.Begin(t.Context(), id(t, "1"), caller, tool)
	call.End(ctx)
	if !strings.Contains(written.String(), `"trace_id":""`) {
		t.Errorf("the record is %s", written.String())
	}
}

// TestLongNamesAreCut has a client whose id is a URL that it chose. It has a letter of two bytes
// where it is cut.
func TestLongNamesAreCut(t *testing.T) {
	log, records, _ := newLog(t)
	long := &oauth.Caller{
		Subject: strings.Repeat("s", 10_000), ClientID: "x" + strings.Repeat("é", 10_000),
	}
	ctx, call := log.Begin(t.Context(), id(t, "1"), long, tool)
	call.End(ctx)
	log.RequestRefused(ctx, long, "a reason")
	for _, record := range records() {
		if record["member"] != strings.Repeat("s", 256) ||
			record["client"] != "x"+strings.Repeat("é", 127) {
			t.Errorf("the record is %v", record)
		}
	}
}

// TestTheTraceIsTheServersOwn has a context with the trace of another party.
func TestTheTraceIsTheServersOwn(t *testing.T) {
	log, _, spans := newLog(t)
	outer, other := sdktrace.NewTracerProvider().Tracer("").Start(t.Context(), "outer")
	defer other.End()
	ctx, call := log.Begin(outer, id(t, "1"), caller, tool)
	call.End(ctx)
	if got := spans()[0]; got.Parent.IsValid() ||
		got.SpanContext.TraceID() == other.SpanContext().TraceID() {
		t.Error("the call is part of the other trace")
	}
}

// recordsOfGateway makes two calls that came through gateway, one that begins and one that never
// does, and returns the records and the spans.
func recordsOfGateway(
	t *testing.T, gateway oauth.Gateway,
) ([]map[string]any, tracetest.SpanStubs) {
	t.Helper()
	log, records, spans := newLog(t)
	ctx, pending := log.Follow(t.Context(), caller, gateway)
	served, refused := id(t, "1"), id(t, "2")
	pending.Read(ctx, request(t, served, "tools/call", `{}`))
	running, call := log.Begin(ctx, served, caller, tool)
	call.End(running)
	pending.Read(ctx, request(t, refused, "tools/call", `{}`))
	pending.Answered(ctx, &jsonrpc.Response{ID: refused, Error: errors.New("planted")})
	got := records()
	if len(got) != 2 {
		t.Fatalf("%d records, want 2", len(got))
	}
	return got, spans()
}

// gatewayFields returns what a record says of the gateway.
func gatewayFields(record map[string]any) map[string]any {
	fields := map[string]any{}
	for name, value := range record {
		if strings.HasPrefix(name, "gateway") {
			fields[name] = value
		}
	}
	return fields
}

func TestRecordOfAGateway(t *testing.T) {
	said := func(state oauth.GatewayState) oauth.Gateway {
		return oauth.Gateway{
			State: state, Host: "planted-host", Person: "planted-person", TokenID: "planted-id",
		}
	}
	for name, tt := range map[string]struct {
		gateway oauth.Gateway
		want    map[string]any
	}{
		"no token": {oauth.Gateway{}, map[string]any{}},
		"valid": {said(oauth.GatewayValid), map[string]any{
			"gateway": "valid", "gateway_host": "planted-host",
			"gateway_person": "planted-person", "gateway_token_id": "planted-id",
		}},
		// Nothing is taken from a token that was not found to be valid.
		"invalid":   {said(oauth.GatewayInvalid), map[string]any{"gateway": "invalid"}},
		"unchecked": {said(oauth.GatewayUnchecked), map[string]any{"gateway": "unchecked"}},
	} {
		t.Run(name, func(t *testing.T) {
			records, spans := recordsOfGateway(t, tt.gateway)
			for _, record := range records {
				if got := gatewayFields(record); !maps.Equal(got, tt.want) {
					t.Errorf("the record says %v of the gateway, want %v", got, tt.want)
				}
			}
			if text := asJSON(t, spans); strings.Contains(text, "planted") {
				t.Errorf("a span says who the gateway is: %s", text)
			}
		})
	}
}

// TestLongNamesOfAGatewayAreCut has a gateway that says more than a record takes.
func TestLongNamesOfAGatewayAreCut(t *testing.T) {
	long := strings.Repeat("é", 10_000)
	records, _ := recordsOfGateway(t, oauth.Gateway{
		State: oauth.GatewayValid, Host: long, Person: long, TokenID: long,
	})
	for _, record := range records {
		for _, name := range []string{"gateway_host", "gateway_person", "gateway_token_id"} {
			if text, ok := record[name].(string); !ok || len(text) == 0 || len(text) > 300 {
				t.Errorf("%s has %d bytes", name, len(text))
			}
		}
	}
}

// TestNamesHideNothing has names with letters that a person who reads the log would not see, or
// that would turn around what comes after them.
func TestNamesHideNothing(t *testing.T) {
	const (
		hiding = "kim\u200b\u202e\u00ad\ufe0f\u3164\n"
		shown  = "kim\ufffd\ufffd\ufffd\ufffd\ufffd\ufffd"
	)
	log, records, _ := newLog(t)
	named := &oauth.Caller{Subject: hiding, ClientID: "Zo\u00eb's " + hiding}
	ctx, call := log.Begin(t.Context(), id(t, "1"), named, tool)
	call.End(ctx)
	log.RequestRefused(ctx, named, "a reason")
	for _, record := range records() {
		if record["member"] != shown || record["client"] != "Zo\u00eb's "+shown {
			t.Errorf("the record is %q", record)
		}
	}
	ofGateway, _ := recordsOfGateway(t, oauth.Gateway{
		State: oauth.GatewayValid, Host: hiding, Person: hiding, TokenID: hiding,
	})
	for _, record := range ofGateway {
		for _, name := range []string{"gateway_host", "gateway_person", "gateway_token_id"} {
			if record[name] != shown {
				t.Errorf("%s is %q", name, record[name])
			}
		}
	}
}

// step is something that happens to the calls of a connection.
type step func(context.Context, *audit.Log, *audit.Pending)

// TestPending checks that every call that a transport reads gets one record, whatever becomes of
// it, and that a call with an answer has it by then. want has the outcomes that each case records.
func TestPending(t *testing.T) {
	one, two := id(t, "1"), id(t, float64(2))
	large := id(t, json.Number("9007199254740993")) // A float64 cannot hold it.
	read := func(method string, id jsonrpc.ID, params string) step {
		return func(ctx context.Context, _ *audit.Log, p *audit.Pending) {
			p.Read(ctx, request(t, id, method, params))
		}
	}
	call := func(id jsonrpc.ID) step {
		return read("tools/call", id, `{"name":"planted-secret","_meta":{"progressToken":1}}`)
	}
	// The SDK answers a cancelled call of 2025-11-25. That to one of 2026-07-28 it drops, unless it
	// is on its way already.
	const version = `"io.modelcontextprotocol/protocolVersion":"2026-07-28"`
	latest := func(id jsonrpc.ID) step {
		return read("tools/call", id, `{"name":"planted-secret","_meta":{`+version+`}}`)
	}
	run := func(id jsonrpc.ID) step {
		return func(ctx context.Context, log *audit.Log, _ *audit.Pending) {
			ctx, call := log.Begin(ctx, id, caller, tool)
			call.Outcome = audit.OK
			call.End(ctx)
		}
	}
	answer := func(id jsonrpc.ID) step {
		return func(ctx context.Context, _ *audit.Log, p *audit.Pending) {
			p.Answered(ctx, &jsonrpc.Response{ID: id})
		}
	}
	// What the SDK refuses gets an error. A call that ran can get one too.
	fail := func(id jsonrpc.ID) step {
		return func(ctx context.Context, _ *audit.Log, p *audit.Pending) {
			p.Answered(ctx, &jsonrpc.Response{ID: id, Error: errors.New("planted")})
		}
	}
	cancel := read("notifications/cancelled", jsonrpc.ID{}, `{"requestId":"1"}`)

	for name, tt := range map[string]struct {
		steps []step
		// open is how many calls still wait for their record when the connection ends.
		open int
		want []string
	}{
		"served":            {[]step{call(one), run(one), answer(one)}, 0, []string{"ok"}},
		"served, no answer": {[]step{call(one), run(one)}, 0, []string{"ok"}},
		"refused":           {[]step{call(one), fail(one)}, 0, []string{"invalid_input"}},
		"never answered":    {[]step{call(one)}, 1, []string{"invalid_input"}},
		"without an id":     {[]step{call(jsonrpc.ID{})}, 0, []string{"invalid_input"}},
		"cancelled before it ran": {
			[]step{call(one), cancel}, 1, []string{"canceled"},
		},
		"refused after a notification that cancels nothing": {
			[]step{
				call(one), read("notifications/progress", jsonrpc.ID{}, `{"requestId":"1"}`),
				fail(one),
			},
			0,
			[]string{"invalid_input"},
		},
		"refused with the id of a cancelled one": {
			[]step{call(one), cancel, fail(one), call(one), fail(one)},
			0,
			[]string{"canceled", "invalid_input"},
		},
		"an id that a cancelled one still waits with": {
			[]step{call(one), cancel, call(one), fail(one)},
			1,
			[]string{"canceled", "invalid_input"},
		},
		"an id that a cancelled one waits with at the end": {
			[]step{latest(one), cancel, latest(one)}, 2, []string{"canceled", "invalid_input"},
		},
		"cancelled twice before it ran": {
			[]step{latest(one), cancel, cancel, latest(one)},
			2,
			[]string{"canceled", "invalid_input"},
		},
		"cancelled after one with its id was refused": {
			[]step{call(one), call(one), fail(one), cancel},
			1,
			[]string{"invalid_input", "canceled"},
		},
		"both cancelled before they ran": {
			[]step{latest(one), cancel, latest(one), cancel},
			2,
			[]string{"canceled", "canceled"},
		},
		// The SDK is done with a cancelled one before it begins another with its id, and in
		// 2025-11-25 its answer shows that.
		"run with the id of a cancelled one that has no answer": {
			[]step{latest(one), cancel, latest(one), run(one), answer(one)},
			1,
			[]string{"ok", "canceled"},
		},
		"an id that one uses that ran although it was cancelled": {
			[]step{call(one), cancel, call(one), run(one), answer(one)},
			1,
			[]string{"ok", "invalid_input"},
		},
		"an id that one uses that is cancelled as it runs": {
			[]step{call(one), run(one), call(one), cancel, answer(one)},
			1,
			[]string{"ok", "invalid_input"},
		},
		"refused with the id of one that was cancelled as it ran": {
			[]step{latest(one), run(one), cancel, latest(one), fail(one)},
			0,
			[]string{"ok", "invalid_input"},
		},
		"refused with the id of one that ran although it was cancelled": {
			[]step{latest(one), cancel, run(one), latest(one), fail(one)},
			0,
			[]string{"ok", "invalid_input"},
		},
		"refused in a connection that named the version before": {
			[]step{
				read("tools/list", two, `{"_meta":{`+version+`}}`), answer(two),
				call(one), run(one), cancel, call(one), fail(one),
			},
			0,
			[]string{"ok", "invalid_input"},
		},
		"refused before the answer to a cancelled one with its id": {
			[]step{call(one), run(one), cancel, call(one), answer(one), fail(one)},
			0,
			[]string{"ok", "invalid_input"},
		},
		"refused before the answer to one with its id that ran although it was cancelled": {
			[]step{call(one), cancel, run(one), call(one), answer(one), fail(one)},
			0,
			[]string{"ok", "invalid_input"},
		},
		"run after the answer to a cancelled one with its id": {
			[]step{call(one), run(one), cancel, call(one), fail(one), run(one), answer(one)},
			0,
			[]string{"ok", "ok"},
		},
		"run after the answer to one with its id that ran although it was cancelled": {
			[]step{call(one), cancel, run(one), call(one), fail(one), run(one), answer(one)},
			0,
			[]string{"ok", "ok"},
		},
		// The answer was on its way already.
		"run after a late answer to a cancelled one with its id": {
			[]step{latest(one), run(one), cancel, latest(one), answer(one), run(one), answer(one)},
			0,
			[]string{"ok", "ok"},
		},
		"refused with the id of a served one": {
			[]step{call(one), run(one), answer(one), call(one), fail(one)},
			0,
			[]string{"ok", "invalid_input"},
		},
		"cancelled, with a large id": {
			[]step{
				call(large),
				read("notifications/cancelled", jsonrpc.ID{}, `{"requestId":9007199254740993}`),
			},
			1,
			[]string{"canceled"},
		},
		"cancelled as it ran": {
			[]step{call(one), run(one), cancel}, 0, []string{"ok"},
		},
		"two at once": {
			[]step{call(one), call(two), run(two), run(one), answer(one), answer(two)},
			0,
			[]string{"ok", "ok"},
		},
		"one after the other with one id": {
			[]step{call(one), run(one), answer(one), call(one), run(one), answer(one)},
			0,
			[]string{"ok", "ok"},
		},
		// The SDK does not answer the second one.
		"an id that is in use": {
			[]step{latest(one), run(one), latest(one), answer(one)},
			1,
			[]string{"ok", "invalid_input"},
		},
		"refused with the id of one that was not read": {
			[]step{run(one), call(one), fail(one)}, 0, []string{"ok", "invalid_input"},
		},
		"not a call of a tool": {
			[]step{read("tools/list", one, `{}`), answer(one), cancel}, 0, nil,
		},
		"not a call of a tool, and refused": {
			[]step{read("tools/list", one, `{}`), fail(one)}, 0, nil,
		},
	} {
		t.Run(name, func(t *testing.T) {
			log, records, _ := newLog(t)
			ctx, pending := log.Follow(t.Context(), caller, oauth.Gateway{})
			for _, do := range tt.steps {
				do(ctx, log, pending)
			}
			if got := len(tt.want) - len(records()); got != tt.open {
				t.Errorf("%d calls wait for their record, want %d", got, tt.open)
			}
			pending.Close(ctx)
			pending.Close(ctx) // It has nothing left to record.
			var got []string
			for _, record := range records() {
				if outcome, ok := record["outcome"].(string); ok {
					got = append(got, outcome)
				}
				if record["member"] != "dana" || record["trace_id"] == "" {
					t.Errorf("the record is %v", record)
				}
				if keys := slices.Sorted(maps.Keys(record)); len(keys) != 15 {
					t.Errorf("the record has the fields %q", keys)
				}
				if strings.Contains(asJSON(t, record), "planted") {
					t.Errorf("the record has what the client sent: %v", record)
				}
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("the outcomes are %q, want %q", got, tt.want)
			}
		})
	}
}

// TestACallWithoutAnIDHasItsRecordAtOnce checks that it does not wait for the end of a connection,
// which can take hours. No answer ends such a call.
func TestACallWithoutAnIDHasItsRecordAtOnce(t *testing.T) {
	log, records, _ := newLog(t)
	ctx, pending := log.Follow(t.Context(), nil, oauth.Gateway{})
	pending.Read(ctx, request(t, jsonrpc.ID{}, "tools/call", `{}`))
	if got := records(); len(got) != 1 || got[0]["outcome"] != "invalid_input" {
		t.Errorf("the records are %v", got)
	}
}

// TestPendingOfAClientThatIsGone has a call whose request ended before the call ran.
func TestPendingOfAClientThatIsGone(t *testing.T) {
	log, records, _ := newLog(t)
	ctx, cancel := context.WithCancel(t.Context())
	_, pending := log.Follow(ctx, nil, oauth.Gateway{})
	pending.Read(ctx, request(t, id(t, "1"), "tools/call", `{}`))
	cancel()
	pending.Close(ctx)
	if got := records(); len(got) != 1 || got[0]["outcome"] != "canceled" {
		t.Errorf("the records are %v", got)
	}
}
