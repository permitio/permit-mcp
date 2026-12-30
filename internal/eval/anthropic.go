package eval

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/permitio/permit-mcp/v2/internal/logging"
)

// The Claude API over plain net/http, as a run needs two endpoints of it: one that answers and one
// that counts tokens, which costs nothing.
//
// No request names fallbacks: a server-side fallback would switch the model in the middle of a
// measurement, so a model that refuses fails the trial.

// ClaudeURL is where the Claude API is.
const ClaudeURL = "https://api.anthropic.com"

const (
	apiVersion = "2026-10-21"
	// maxTokens is the most that one answer can have, thinking included.
	maxTokens      = 8000
	messagesPath   = "/v1/messages"
	countPath      = "/v1/messages/count_tokens"
	retries        = 3
	requestTimeout = 10 * time.Minute
	// maxAnswer bounds what is read of one answer.
	maxAnswer = 16 << 20
)

// retried are the statuses after which a request is sent again. An answer with one of them counts
// as free. No page of Anthropic says so of those from 500 on: if they are billed, a run can cost
// more than its bound by what they cost.
var retried = []int{429, 500, 502, 503, 504, 529}

// spendCap is the code of the 429 of an organization that has spent what it may in a month.
const spendCap = "enforced_spend_limit_reached"

// ModelAPI says where the model API is, and has the key for it.
type ModelAPI struct {
	// URL is ClaudeURL, but in tests. No flag and no environment variable sets it, so that the
	// key cannot be sent elsewhere.
	URL string
	Key logging.Secret
	// pause waits between tries. It is nil but in tests.
	pause func(context.Context, time.Duration) error
}

// cacheControl asks the model API to cache what is up to here.
type cacheControl struct {
	Type string `json:"type"`
}

var ephemeral = cacheControl{"ephemeral"}

type textBlock struct {
	Type         string        `json:"type"`
	Text         string        `json:"text"`
	CacheControl *cacheControl `json:"cache_control,omitempty"`
}

type message struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type toolResult struct {
	Type    string `json:"type"`
	ToolUse string `json:"tool_use_id"`
	Content string `json:"content"`
	IsError bool   `json:"is_error"`
}

// messagesRequest is what both endpoints take. Counting takes the model, the system text, the
// tools and the messages only.
type messagesRequest struct {
	Model     string `json:"model"`
	MaxTokens int    `json:"max_tokens,omitempty"`
	// InferenceGeo is where the model runs. Without it, the default of the workspace decides.
	InferenceGeo string            `json:"inference_geo,omitempty"`
	OutputConfig map[string]string `json:"output_config,omitempty"`
	CacheControl *cacheControl     `json:"cache_control,omitempty"`
	System       []textBlock       `json:"system,omitempty"`
	Tools        []tool            `json:"tools,omitempty"`
	Messages     []message         `json:"messages"`
}

type messagesResponse struct {
	// Content is kept as it came, to be sent back unchanged, as thinking blocks have to be.
	Content    []json.RawMessage `json:"content"`
	StopReason string            `json:"stop_reason"`
	Usage      struct {
		Input      int `json:"input_tokens"`
		CacheWrite int `json:"cache_creation_input_tokens"`
		CacheRead  int `json:"cache_read_input_tokens"`
		Output     int `json:"output_tokens"`
	} `json:"usage"`
}

// apiError is a refusal of the model API.
type apiError struct {
	status int
	// code tells apart errors of one status. Most have none.
	code    string
	message string
}

func (e *apiError) Error() string {
	return fmt.Sprintf("the model API answered %d: %s", e.status, e.message)
}

// lostError is a request whose answer did not arrive, so that it is not known what it cost.
type lostError struct{ err error }

func (e lostError) Error() string {
	return "the answer of the model API was lost: " + e.err.Error()
}

func (e lostError) Unwrap() error { return e.err }

// unreached says that err is a connection that could not be made, so that no request was sent.
func unreached(err error) bool {
	op, ok := errors.AsType[*net.OpError](err)
	return ok && op.Op == "dial"
}

// endsRun says that err is one that every trial would end with.
func endsRun(err error) bool {
	refusal, ok := errors.AsType[*apiError](err)
	return unreached(err) || ok && (refusal.code == spendCap || slices.Contains([]int{
		http.StatusBadRequest, http.StatusUnauthorized, http.StatusPaymentRequired,
		http.StatusForbidden, http.StatusNotFound,
	}, refusal.status))
}

// claude sends requests to the model API.
type claude struct {
	api  ModelAPI
	http *http.Client
}

func newClaude(api ModelAPI) *claude {
	if api.pause == nil {
		api.pause = pause
	}
	return &claude{api, &http.Client{
		Timeout: requestTimeout,
		// A redirect would take the key along.
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}
}

// pause waits for d, or until ctx ends, which is its error.
func pause(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// post sends body to path and reads the answer into into. It sends it again when the API says to
// try again or cannot be reached, and returns how many times it tried.
func (c *claude) post(ctx context.Context, path string, body, into any) (int, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	for sent := 1; ; sent++ {
		status, header, answer, err := c.send(ctx, path, data)
		switch {
		case err != nil:
			if sent > retries || !unreached(err) {
				return sent, err
			}
		case status == http.StatusOK:
			if err := json.Unmarshal(answer, into); err != nil {
				return sent, lostError{err}
			}
			return sent, nil
		default:
			refusal := c.refusal(status, answer)
			if sent > retries || !slices.Contains(retried, status) || refusal.code == spendCap {
				return sent, refusal
			}
		}
		// 1, 2 and 4 seconds, unless the API says how long.
		delay := time.Second << (sent - 1)
		if seconds, err := strconv.Atoi(header.Get("Retry-After")); err == nil && seconds >= 0 {
			delay = time.Duration(seconds) * time.Second
		}
		if err := c.api.pause(ctx, delay); err != nil {
			return sent, err
		}
	}
}

// send sends one request.
func (c *claude) send(
	ctx context.Context, path string, data []byte,
) (status int, header http.Header, answer []byte, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.api.URL+path,
		bytes.NewReader(data))
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("X-Api-Key", c.api.Key.Reveal())
	req.Header.Set("Anthropic-Version", apiVersion)
	req.Header.Set("Content-Type", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		// A request that never left cost nothing.
		if unreached(err) {
			return 0, nil, nil, err
		}
		return 0, nil, nil, lostError{err}
	}
	defer func() { _ = res.Body.Close() }()
	answer, err = io.ReadAll(io.LimitReader(res.Body, maxAnswer))
	if err != nil {
		return 0, nil, nil, lostError{err}
	}
	return res.StatusCode, res.Header, answer, nil
}

// refusal is the error of an answer that is no success.
func (c *claude) refusal(status int, answer []byte) *apiError {
	var said struct {
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
			Details struct {
				Code string `json:"error_code"`
			} `json:"details"`
		} `json:"error"`
	}
	text := http.StatusText(status)
	if json.Unmarshal(answer, &said) == nil && said.Error.Message != "" {
		text = said.Error.Type + ": " + said.Error.Message
	}
	// The API can quote what it was sent.
	if key := c.api.Key.Reveal(); key != "" {
		text = strings.ReplaceAll(text, key, "[the API key]")
	}
	return &apiError{status, said.Error.Details.Code, text}
}

// count returns how many input tokens a request has.
func (c *claude) count(ctx context.Context, request messagesRequest) (int, error) {
	var counted struct {
		Tokens int `json:"input_tokens"`
	}
	if _, err := c.post(ctx, countPath, request, &counted); err != nil {
		return 0, fmt.Errorf("counting tokens: %w", err)
	}
	return counted.Tokens, nil
}
