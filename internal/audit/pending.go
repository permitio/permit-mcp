package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"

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
	calls map[jsonrpc.ID]*requests
}

// requests are the calls with one id. There is more than one when a client uses the id of a call
// that still runs. The SDK refuses the second one without an answer, so its record is written when
// the connection ends.
type requests struct {
	waiting  int // read and not begun
	begun    int // begun and not answered
	canceled bool
}

// Follow returns a Pending for the calls of caller, and the context to serve them with. gateway is
// what their records say of the gateway that they came through, and is empty when they came through
// none.
func (l *Log) Follow(
	ctx context.Context, caller *oauth.Caller, gateway oauth.Gateway,
) (context.Context, *Pending) {
	pending := &Pending{
		log: l, caller: caller, gateway: gateway, calls: map[jsonrpc.ID]*requests{},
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
	switch {
	case message.Method == "tools/call":
		with := p.calls[message.ID]
		if with == nil || (with.canceled && with.waiting == 0) {
			// The SDK may send no answer for a canceled call that ran, so the next answer with this
			// id is for the new call.
			with = new(requests)
			p.calls[message.ID] = with
		}
		with.waiting++
	case ok && p.calls[canceled] != nil:
		p.calls[canceled].canceled = true
	}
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
	if with := p.calls[id]; with != nil && with.waiting > 0 {
		with.waiting--
		with.begun++
	}
}

// Answered takes note that the answer to a request goes out. When it is that of a call that never
// began, the call gets its record.
func (p *Pending) Answered(ctx context.Context, id jsonrpc.ID) {
	p.mu.Lock()
	with := p.calls[id]
	refused := false
	switch {
	case with == nil:
	case with.begun > 0:
		with.begun--
	case with.waiting > 0:
		with.waiting--
		refused = true
	}
	var canceled bool
	if with != nil {
		canceled = with.canceled
		if with.waiting == 0 && with.begun == 0 {
			delete(p.calls, id)
		}
	}
	p.mu.Unlock()
	if refused {
		p.record(ctx, canceled)
	}
}

// Close writes the records of the calls that have none, once the SDK has ended its work on all.
func (p *Pending) Close(ctx context.Context) {
	p.mu.Lock()
	left := p.calls
	p.calls = map[jsonrpc.ID]*requests{}
	p.mu.Unlock()
	gone := errors.Is(ctx.Err(), context.Canceled)
	for _, with := range left {
		for range with.waiting {
			p.record(ctx, with.canceled || gone)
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
