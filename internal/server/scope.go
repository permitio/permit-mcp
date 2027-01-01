package server

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"

	"github.com/permitio/permit-mcp/v2/internal/audit"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
	"github.com/permitio/permit-mcp/v2/internal/tools"
)

// scopes answers the calls whose caller did not grant the scope that they need, before the SDK gets
// them: only the status and the header of the response make a client ask its user for the scope.
// The handler of a tool checks the scope again, so what is let through here is not served without
// it.
type scopes struct {
	tools     map[string]tools.Info
	log       *audit.Log
	challenge func(w http.ResponseWriter, caller *oauth.Caller, scope string)
}

func newScopes(
	registered []tools.Info, log *audit.Log,
	challenge func(http.ResponseWriter, *oauth.Caller, string),
) *scopes {
	s := &scopes{tools: map[string]tools.Info{}, log: log, challenge: challenge}
	for _, tool := range registered {
		s.tools[tool.Name] = tool
	}
	return s
}

// refuse reports whether it answered the request, whose body is call. It leaves to the SDK and the
// tool what is no call of a known tool, and a call of nobody who signed in.
func (s *scopes) refuse(w http.ResponseWriter, r *http.Request, call *jsonrpc.Request) bool {
	caller := signedIn(r)
	// The SDK does not run a call without an id, and it has its record.
	if caller == nil || call == nil || call.Method != "tools/call" || !call.IsCall() {
		return false
	}
	// This reads the call as the SDK does: a name matches in its own case only, the last of two
	// values counts, and text may be cut off.
	var params struct {
		Name      string         `json:"name"`
		Arguments jsontext.Value `json:"arguments"`
		Meta      map[string]any `json:"_meta"`
	}
	if json.Unmarshal(call.Params, &params,
		jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true)) != nil {
		return false
	}
	tool, known := s.tools[params.Name]
	if !known {
		return false
	}
	scope, targets := tool.Needs(params.Arguments, params.Meta)
	// The tool tells a member who is blocked that they are. No scope would change that.
	if caller.HasScope(scope) || tool.Blocks(caller) {
		return false
	}
	ctx, record := s.log.Begin(r.Context(), call.ID, caller, audit.Tool{
		Name: tool.Name, Operation: tool.Operation, Tier: string(tool.Tier),
	})
	record.Outcome, record.Targets = audit.MissingScope, targets
	// The gate has found it to be one that the server serves.
	record.Protocol = r.Header.Get("Mcp-Protocol-Version")
	record.End(ctx)
	s.challenge(w, caller, scope)
	return true
}
