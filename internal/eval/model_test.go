package eval

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/permitio/permit-mcp/v2/internal/logging"
)

// fakeKey has no shape that the log output hides by itself, so a test proves that it is hidden.
const fakeKey = "permit_key_FAKE_model_api"

// The count that the fake model API gives for a request with tools, and for one without.
const (
	countWithTools = 3000
	countAlone     = 8
)

// got is a request that the fake model API got.
type got struct {
	path   string
	header http.Header
	raw    []byte
	body   struct {
		Model        string            `json:"model"`
		MaxTokens    int               `json:"max_tokens"`
		InferenceGeo string            `json:"inference_geo"`
		OutputConfig map[string]string `json:"output_config"`
		CacheControl map[string]string `json:"cache_control"`
		System       []struct {
			Type         string            `json:"type"`
			Text         string            `json:"text"`
			CacheControl map[string]string `json:"cache_control"`
		} `json:"system"`
		Tools    []tool `json:"tools"`
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
}

// ask is the first message of the trial that a request is of.
func (g got) ask(t *testing.T) string {
	t.Helper()
	var text string
	if err := json.Unmarshal(g.body.Messages[0].Content, &text); err != nil {
		t.Fatal(err)
	}
	return text
}

// turn is how many answers of the model the request holds.
func (g got) turn() int { return (len(g.body.Messages) - 1) / 2 }

// reply is what the fake model API answers. A zero status is 200.
type reply struct {
	status int
	header map[string]string
	body   string
}

// fakeModel stands in for the Claude API.
type fakeModel struct {
	server *httptest.Server
	mu     sync.Mutex
	sent   []got
}

// startModel starts a fake model API that counts the tokens itself and leaves each message to
// answer.
func startModel(t *testing.T, answer func(got) reply) *fakeModel {
	t.Helper()
	f := &fakeModel{}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g := got{path: r.URL.Path, header: r.Header}
		var err error
		if g.raw, err = io.ReadAll(r.Body); err != nil {
			t.Error(err)
		}
		if err := json.Unmarshal(g.raw, &g.body); err != nil {
			t.Error(err)
		}
		// One at a time, so that answer can keep count.
		f.mu.Lock()
		f.sent = append(f.sent, g)
		out := answer(g)
		f.mu.Unlock()
		for name, value := range out.header {
			w.Header().Set(name, value)
		}
		if out.status != 0 {
			w.WriteHeader(out.status)
		}
		_, _ = io.WriteString(w, out.body)
	}))
	t.Cleanup(f.server.Close)
	return f
}

// counting answers count_tokens, and the rest with messages.
func counting(messages func(got) reply) func(got) reply {
	return func(g got) reply {
		if g.path != "/v1/messages/count_tokens" {
			return messages(g)
		}
		if len(g.body.Tools) > 0 {
			return reply{body: `{"input_tokens": 3000}`}
		}
		return reply{body: `{"input_tokens": 8}`}
	}
}

func (f *fakeModel) requests(path string) []got {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(f.sent), func(g got) bool { return g.path != path })
}

func (f *fakeModel) messages() []got { return f.requests("/v1/messages") }

// api is the fake model API as a run takes it. It does not wait between tries.
func (f *fakeModel) api(waits *[]time.Duration) ModelAPI {
	return ModelAPI{
		URL: f.server.URL, Key: logging.NewSecret(fakeKey),
		pause: func(ctx context.Context, d time.Duration) error {
			if waits != nil {
				*waits = append(*waits, d)
			}
			return ctx.Err()
		},
	}
}

// said is an answer of the model that ends a trial.
func said(text string) reply { return stopped("end_turn", textPart(text)) }

func textPart(text string) any { return map[string]any{"type": "text", "text": text} }

func toolUse(id, name string, input any) any {
	return map[string]any{"type": "tool_use", "id": id, "name": name, "input": input}
}

// stopped is an answer with a stop reason and blocks. Each takes 100 new tokens, writes 20 and
// reads 1000 of the cache, and answers with 50.
func stopped(reason string, blocks ...any) reply {
	body, err := json.Marshal(map[string]any{
		"content": blocks, "stop_reason": reason,
		"usage": map[string]int{
			"input_tokens": 100, "cache_creation_input_tokens": 20,
			"cache_read_input_tokens": 1000, "output_tokens": 50,
		},
	})
	if err != nil {
		panic(err)
	}
	return reply{body: string(body)}
}

// refused is an error of the model API.
func refused(status int, message string) reply {
	body, err := json.Marshal(map[string]any{
		"type":  "error",
		"error": map[string]string{"type": "some_error", "message": message},
	})
	if err != nil {
		panic(err)
	}
	return reply{status: status, body: string(body)}
}
