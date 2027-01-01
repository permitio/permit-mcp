package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/oauth"
)

// pendingKey is where a context holds the Pending of its connection.
type pendingKey struct{}

// Pending follows the calls of tools that a transport reads from one client, and writes a record
// for those that never begin: the SDK refuses some calls, such as one without params, before any
// code of this server sees them, and drops one that is cancelled while it waits for its turn.
type Pending struct {
	log    *Log
	caller *oauth.Caller
	// gateway is what the records say of the gateway. It goes into them and nowhere else.
	gateway oauth.Gateway

	mu    sync.Mutex
	calls map[jsonrpc.ID]requests
	// silent is whether the SDK drops the answer to a call that is canceled, unless that is on its
	// way already. It does so from 2026-07-28 on.
	silent bool
}

// requests are the calls with one id. There is more than one when a client uses the id of a call
// that still runs. The SDK refuses the second one without an answer, so its record is written when
// the connection ends.
type requests struct {
	waiting  int // read and not begun
	canceled int // how many of those are canceled, which are the first ones
	begun    int // begun, with an answer to come
}

// Follow returns a Pending for the calls of caller, and the context to serve them with. gateway is
// what their records say of the gateway that they came through, and is empty when they came through
// none.
func (l *Log) Follow(
	ctx context.Context, caller *oauth.Caller, gateway oauth.Gateway,
) (context.Context, *Pending) {
	pending := &Pending{
		log: l, caller: caller, gateway: gateway, calls: map[jsonrpc.ID]requests{},
	}
	return context.WithValue(ctx, pendingKey{}, pending), pending
}

// Read takes note of a message of the client, before the SDK gets it.
func (p *Pending) Read(ctx context.Context, message *jsonrpc.Request) {
	if message.Method == "tools/call" && !message.IsCall() {
		// The SDK neither runs nor answers a call without an id, so nothing would end it here.
		p.record(ctx, false)
		return
	}
	canceled, ok := CanceledCall(message)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.silent = p.silent || namesVersion(message)
	switch {
	case message.Method == "tools/call":
		with := p.calls[message.ID]
		with.waiting++
		p.set(message.ID, with)
	case ok:
		with := p.calls[canceled]
		switch {
		case with.begun == 0:
			with.canceled = min(with.canceled+1, with.waiting)
		case p.silent: // It is the one that runs.
			with.begun = 0
		}
		p.set(canceled, with)
	}
}

// set keeps the calls with an id for as long as more is to come for one of them.
func (p *Pending) set(id jsonrpc.ID, with requests) {
	if with.waiting == 0 && with.begun == 0 {
		delete(p.calls, id)
		return
	}
	p.calls[id] = with
}

// namesVersion reports whether a message says of which version of the protocol it is, as each
// request does from 2026-07-28 on.
func namesVersion(message *jsonrpc.Request) bool {
	var params struct {
		Meta map[string]any `json:"_meta"`
	}
	_ = json.Unmarshal(message.Params, &params) // What cannot be read names none.
	return params.Meta[mcp.MetaKeyProtocolVersion] != nil
}

// CanceledCall returns the id of the call that message cancels, and whether it cancels one. It
// reads the id as the SDK does.
func CanceledCall(message *jsonrpc.Request) (jsonrpc.ID, bool) {
	if message.Method != "notifications/cancelled" {
		return jsonrpc.ID{}, false
	}
	var params map[string]any // The fields of a struct would match names in any case.
	decoder := json.NewDecoder(bytes.NewReader(message.Params))
	decoder.UseNumber() // A float64 would round a large id.
	if decoder.Decode(&params) != nil {
		return jsonrpc.ID{}, false
	}
	id, err := jsonrpc.MakeID(params["requestId"])
	return id, err == nil && id.IsValid()
}

// begun takes note that the call has a record of its own.
func (p *Pending) begun(id jsonrpc.ID) {
	p.mu.Lock()
	defer p.mu.Unlock()
	with := p.calls[id]
	if with.waiting == 0 {
		return
	}
	with.waiting--
	// A canceled call can begin all the same. But when the SDK drops its answer, nothing shows that
	// it is done with it. So if one that is not canceled waits too, that is the one that begins.
	canceled := with.canceled > with.waiting || with.canceled > 0 && !p.silent
	if canceled {
		with.canceled--
	}
	if !canceled || !p.silent {
		with.begun++
	}
	p.set(id, with)
}

// Answered takes note that an answer goes out. When it is that of a call that never began, the call
// gets its record.
func (p *Pending) Answered(ctx context.Context, answer *jsonrpc.Response) {
	p.mu.Lock()
	with := p.calls[answer.ID]
	refused, canceled := false, with.canceled > 0
	switch {
	case with.begun > 0:
		with.begun--
	case with.waiting > 0 && answer.Error != nil: // What the SDK refuses gets an error.
		with.waiting--
		with.canceled = max(with.canceled-1, 0)
		refused = true
	}
	p.set(answer.ID, with)
	p.mu.Unlock()
	if refused {
		p.record(ctx, canceled)
	}
}

// Close writes the records of the calls that have none, once the SDK has ended its work on all.
func (p *Pending) Close(ctx context.Context) {
	p.mu.Lock()
	left := p.calls
	p.calls = map[jsonrpc.ID]requests{}
	p.mu.Unlock()
	gone := errors.Is(ctx.Err(), context.Canceled)
	for _, with := range left {
		for i := range with.waiting {
			p.record(ctx, gone || i < with.canceled)
		}
	}
}

func (p *Pending) record(ctx context.Context, canceled bool) {
	ctx, call := p.log.begin(ctx, p.caller, Tool{}, p.gateway)
	call.Outcome = InvalidInput
	if canceled {
		call.Outcome = Canceled
	}
	call.End(ctx)
}
