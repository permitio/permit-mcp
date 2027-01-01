package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/oauth"
)

// gate reads the body of a POST before the SDK does, up to limit bytes. It refuses what the server
// does not serve, and a call whose caller did not grant its scope. It gives a call that asks for
// its progress to stream, and everything else to plain. A call of a tool gets its audit record,
// whoever refuses it, and check says what that record says of a gateway, if check is set. What the
// gate refuses besides goes to refused.
func gate(
	limit int64, refused *refusals, check func(context.Context, []string) oauth.Gateway,
	scopes *scopes, plain, stream http.Handler,
) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The SDK hands the headers of a request to the tools, so the token of a gateway goes no
		// further than this.
		token := r.Header.Values(oauth.GatewayHeader)
		r.Header.Del(oauth.GatewayHeader)
		if r.Method != http.MethodPost {
			plain.ServeHTTP(w, r) // The SDK answers 405.
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
		if err != nil {
			status, reason := http.StatusBadRequest, "the body did not arrive in full"
			if tooLarge := new(http.MaxBytesError); errors.As(err, &tooLarge) {
				status, reason = http.StatusRequestEntityTooLarge, "the body is too long"
			}
			refused.add(r.Context(), signedIn(r), reason)
			http.Error(w, http.StatusText(status), status)
			return
		}
		if nestedTooDeeply(body) {
			refusal := &jsonrpc.Error{
				Code: jsonrpc.CodeInvalidRequest, Message: "the body is nested too deeply",
			}
			refused.add(r.Context(), signedIn(r), refusal.Message)
			writeRefusal(w, nil, refusal)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		// The SDK decodes with this function too, so both see the same call.
		message, err := jsonrpc.DecodeMessage(body)
		call, _ := message.(*jsonrpc.Request)
		callsTool := call != nil && call.Method == "tools/call"
		if callsTool {
			var gateway oauth.Gateway
			if check != nil {
				gateway = check(r.Context(), token)
			}
			ctx, pending := refused.log.Follow(r.Context(), signedIn(r), gateway)
			pending.Read(ctx, call)
			// The handlers of the SDK return once the call is over.
			defer pending.Close(ctx)
			r = r.WithContext(ctx)
		}
		if initializes(call) && meta(call)[mcp.MetaKeyProtocolVersion] == nil {
			// A client agrees on a version by the body of initialize. The SDK would refuse a
			// header that names a version that is not served, where the client is to be answered
			// with one that is. A request that names its version in _meta is of 2026-07-28 or
			// later, which have no initialize, and the SDK tells its client so.
			r.Header.Del("Mcp-Protocol-Version")
		}
		refusal := refuse(r.Header, call)
		switch {
		case refusal != nil:
		case !json.Valid(body):
			// DecodeMessage, and so the SDK, passes over what follows the first value of a body.
			refusal = &jsonrpc.Error{
				Code: jsonrpc.CodeParseError, Message: "the body is not one JSON value",
			}
		case err != nil:
			// A batch is one of these. The SDK would refuse them too, and log nothing.
			refusal = &jsonrpc.Error{
				Code: jsonrpc.CodeInvalidRequest, Message: "the body is not one JSON-RPC message",
			}
		}
		if refusal != nil {
			if !callsTool {
				refused.add(r.Context(), signedIn(r), refusal.Message)
			}
			writeRefusal(w, call, refusal)
			return
		}
		if scopes.refuse(w, r, call) {
			return
		}
		if wantsProgress(call) {
			stream.ServeHTTP(w, r)
			return
		}
		plain.ServeHTTP(w, r)
	})
}

// deepest is how many objects and arrays of a body may be inside one another, the message included.
const deepest = 32

// nestedTooDeeply reports whether body has more. The SDK reads a value anew for every level that it
// is in: a body of 64 KiB takes most of a second with a thousand levels, and some 20 milliseconds
// with a few. Whether body is JSON does not matter here.
func nestedTooDeeply(body []byte) bool {
	depth, inText := 0, false
	for i := 0; i < len(body); i++ {
		switch c := body[i]; {
		case inText && c == '\\':
			i++ // The next one is part of the text, even when it is a quotation mark.
		case c == '"':
			inText = !inText
		case inText:
		case c == '{', c == '[':
			if depth++; depth > deepest {
				return true
			}
		case c == '}', c == ']':
			depth--
		}
	}
	return false
}

// signedIn returns the caller that Protect let through, or nil when it did not say who that is.
func signedIn(r *http.Request) *oauth.Caller {
	//nolint:forbidigo // This is the context of the request itself, before the SDK gets it.
	caller, err := oauth.CallerFrom(auth.TokenInfoFromContext(r.Context()))
	if err != nil {
		return nil
	}
	return caller
}

// refuse returns why a request with this header and this call is not served, or nil. The call is
// nil when the body is not one request. The message of the error is a fixed text.
func refuse(header http.Header, call *jsonrpc.Request) *jsonrpc.Error {
	versions := header.Values("Mcp-Protocol-Version")
	switch {
	case len(versions) == 0 && initializes(call):
		// A client that sends initialize has agreed on no version yet.
	case len(versions) != 1 || !slices.Contains(protocolVersions(), versions[0]):
		// Without a version the SDK would serve the request as 2025-03-26, batches included.
		return unsupportedVersion(strings.Join(versions, ", "))
	}
	if call == nil {
		return nil
	}
	// The SDK would refuse a version that is not that of the body, and log nothing. It compares the
	// other two headers for 2026-07-28 only, and too late: the scope of the call is checked before.
	// A proxy that trusts them does not know that, so a false one is refused with every version.
	named, _ := meta(call)[mcp.MetaKeyProtocolVersion].(string)
	var wrong string
	switch {
	case named != "" && !slices.Equal(versions, []string{named}):
		wrong = "Mcp-Protocol-Version does not match the body"
	case !headersMatch(header, call):
		wrong = "Mcp-Method or Mcp-Name does not match the body"
	default:
		return nil
	}
	return &jsonrpc.Error{Code: mcp.CodeHeaderMismatch, Message: "header mismatch: " + wrong}
}

// initializes reports whether call is initialize.
func initializes(call *jsonrpc.Request) bool {
	return call != nil && call.IsCall() && call.Method == "initialize"
}

func unsupportedVersion(asked string) *jsonrpc.Error {
	// A struct of strings always encodes.
	data, _ := json.Marshal(mcp.UnsupportedProtocolVersionData{
		Supported: protocolVersions(), Requested: asked,
	})
	return &jsonrpc.Error{
		Code:    mcp.CodeUnsupportedProtocolVersion,
		Message: "unsupported protocol version",
		Data:    data,
	}
}

// headersMatch reports whether Mcp-Method and Mcp-Name, where they are sent, say what the call
// itself says. Nothing else reads them: the method and the name are those of the body.
func headersMatch(header http.Header, call *jsonrpc.Request) bool {
	methods := header.Values("Mcp-Method")
	if len(methods) > 1 || (len(methods) == 1 && methods[0] != call.Method) {
		return false
	}
	var named string // the parameter that Mcp-Name repeats
	switch call.Method {
	case "tools/call", "prompts/get":
		named = "name"
	case "resources/read":
		named = "uri"
	}
	names := header.Values("Mcp-Name")
	if named == "" || len(names) == 0 {
		return true
	}
	name, ok := decodeName(names[0])
	var params map[string]any
	return len(names) == 1 && ok && json.Unmarshal(call.Params, &params) == nil &&
		params[named] == name
}

// decodeName returns the name that a value of Mcp-Name stands for. A name that cannot be in a
// header as it is comes in Base64, as =?base64?...?=.
func decodeName(value string) (string, bool) {
	encoded, ok := strings.CutPrefix(value, "=?base64?")
	if ok {
		encoded, ok = strings.CutSuffix(encoded, "?=")
	}
	if !ok {
		return value, true
	}
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	return string(decoded), err == nil
}

// writeRefusal answers 400 with refusal, as the answer to call when there is one.
func writeRefusal(w http.ResponseWriter, call *jsonrpc.Request, refusal *jsonrpc.Error) {
	answer := &jsonrpc.Response{Error: refusal}
	if call != nil {
		answer.ID = call.ID
	}
	body, err := jsonrpc.EncodeMessage(answer)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadRequest)
	// A client that is gone cannot be told.
	_, _ = w.Write(body)
}

// wantsProgress reports whether call is a call of a tool that asks to be told of its progress.
// Only a stream can carry that.
func wantsProgress(call *jsonrpc.Request) bool {
	return call != nil && call.Method == "tools/call" && meta(call)["progressToken"] != nil
}

// meta returns the _meta of call, or nil when it has none that can be read.
func meta(call *jsonrpc.Request) map[string]any {
	var params struct {
		Meta map[string]any `json:"_meta"`
	}
	if json.Unmarshal(call.Params, &params) != nil {
		return nil
	}
	return params.Meta
}
