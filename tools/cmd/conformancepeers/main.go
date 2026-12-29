// Command conformancepeers starts the built server with stand-ins for what it calls, all on
// loopback, and runs a command against it as signed-in members. It is for the MCP conformance
// suite, which cannot send a token.
//
// Usage: conformancepeers -server PERMIT-MCP -- COMMAND [ARG...]
//
// An argument {url} of the command is the URL of the endpoint. A proxy there adds a token to each
// request and keeps its Host and Origin headers. Each request is signed in as a member of its own,
// so that the limits of one member never decide what a run of the suite gets.
//
// Exit codes: the command's, or 2 when the server or the command did not run.
package main

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const exitNotRun = 2

// How long the server has to say where it listens.
const startTimeout = 30 * time.Second

const (
	audience     = "https://permit-api.conformance.test" // of the stand-in Permit API
	clientID     = "conformance"
	clientSecret = "permit_key_FAKE" //nolint:gosec // G101: a fake key.
	orgID        = "aaaaaaaa-0000-4000-8000-00000000000a"
	projectID    = "0000000a-0000-4000-8000-0000000000aa"
	envID        = "000000ee-0000-4000-8000-0000000000ee"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("conformancepeers", flag.ContinueOnError)
	flags.SetOutput(stderr)
	server := flags.String("server", "", "the built permit-mcp")
	if err := flags.Parse(args); err != nil {
		return exitNotRun
	}
	command := flags.Args()
	if *server == "" || len(command) == 0 {
		fmt.Fprintln(stderr, "usage: conformancepeers -server PERMIT-MCP -- COMMAND [ARG...]")
		return exitNotRun
	}
	code, err := runAgainst(ctx, *server, command, stdout, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "conformancepeers: %v\n", err)
		return exitNotRun
	}
	return code
}

// runAgainst starts the stand-ins and the server, and runs the command. It returns the exit code of
// the command.
func runAgainst(
	ctx context.Context, server string, command []string, stdout, stderr io.Writer,
) (int, error) {
	peers, err := newPeers()
	if err != nil {
		return 0, err
	}
	upstream, stopUpstream, err := serve(ctx, peers.handler())
	if err != nil {
		return 0, err
	}
	defer stopUpstream()
	peers.issuer = upstream

	// The endpoint is the proxy, whose address is known before the server is started.
	var target atomic.Pointer[url.URL]
	var members atomic.Uint64
	proxy := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(target.Load())
		r.Out.Host = r.In.Host
		member := "conformance-" + strconv.FormatUint(members.Add(1), 10)
		r.Out.Header.Set("Authorization", "Bearer "+peers.token(member, peers.endpoint, "client"))
	}}
	front, stopFront, err := serve(ctx, proxy)
	if err != nil {
		return 0, err
	}
	defer stopFront()
	peers.endpoint = front + "/mcp"

	log := &serverLog{address: make(chan string, 1)}
	mcp := exec.CommandContext(ctx, server, "http")
	// The server gets these variables and no other, so that none of the caller's reach it.
	mcp.Env = []string{
		"PERMIT_MCP_URL=" + peers.endpoint,
		"PERMIT_MCP_LISTEN=127.0.0.1:0",
		"PERMIT_MCP_ISSUER=" + upstream,
		"PERMIT_MCP_JWKS_URL=" + upstream + "/keys",
		"PERMIT_MCP_TOKEN_URL=" + upstream + "/token",
		"PERMIT_MCP_ALGORITHMS=RS256",
		"PERMIT_API_URL=" + upstream,
		"PERMIT_PDP_URL=" + upstream,
		"PERMIT_API_AUDIENCE=" + audience,
		"PERMIT_MCP_CLIENT_ID=" + clientID,
		"PERMIT_MCP_CLIENT_SECRET=" + clientSecret,
	}
	mcp.Stdout, mcp.Stderr = log, log
	if startErr := mcp.Start(); startErr != nil {
		return 0, fmt.Errorf("starting the server: %w", startErr)
	}
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		// How it ended is in mcp.ProcessState.
		_ = mcp.Wait()
	}()
	// The server keeps nothing, so it is killed.
	defer func() {
		_ = mcp.Process.Kill()
		<-ended
	}()

	select {
	case address := <-log.address:
		target.Store(&url.URL{Scheme: "http", Host: address})
	case <-ended:
		return 0, fmt.Errorf("the server ended before it listened (%s):\n%s", mcp.ProcessState, log)
	case <-time.After(startTimeout):
		return 0, fmt.Errorf("the server did not listen in %v:\n%s", startTimeout, log)
	}

	code, err := runCommand(ctx, command, peers.endpoint, stdout, stderr)
	killed := mcp.Process.Kill()
	<-ended // The log is complete now.
	switch {
	case ctx.Err() != nil: // That ends the server too.
		return 0, fmt.Errorf("the run was stopped: %w", context.Cause(ctx))
	case endedEarly(killed, mcp.ProcessState):
		return 0, fmt.Errorf("the server ended during the run (%s):\n%s", mcp.ProcessState, log)
	case err != nil:
		return 0, err
	case log.panicked():
		// The command sees no more than a failure, which may be one that it expects.
		return 0, fmt.Errorf("the server panicked during the run:\n%s", log)
	}
	if code != 0 {
		fmt.Fprintf(stderr, "conformancepeers: the command exited %d; the server logged:\n%s", code,
			log)
	}
	return code, nil
}

// endedEarly reports whether the server ended before it was killed. killed is what Kill returned,
// which is an error once the server has been waited for.
func endedEarly(killed error, state *os.ProcessState) bool {
	status, _ := state.Sys().(syscall.WaitStatus)
	return killed != nil || status.Signal() != syscall.SIGKILL
}

func runCommand(
	ctx context.Context, command []string, endpoint string, stdout, stderr io.Writer,
) (int, error) {
	args := make([]string, len(command)-1)
	for i, arg := range command[1:] {
		args[i] = strings.ReplaceAll(arg, "{url}", endpoint)
	}
	//nolint:gosec // G204: the command is what the caller of this tool asks to run.
	cmd := exec.CommandContext(ctx, command[0], args...)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0, nil
	case errors.As(err, &exit) && exit.Exited():
		return exit.ExitCode(), nil
	}
	return 0, fmt.Errorf("running %s: %w", command[0], err)
}

// serve serves handler on a loopback address, and returns its URL and how to stop it.
func serve(ctx context.Context, handler http.Handler) (string, func(), error) {
	listener, err := new(net.ListenConfig).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: startTimeout}
	go func() { _ = server.Serve(listener) }()
	return "http://" + listener.Addr().String(), func() { _ = server.Close() }, nil
}

// serverLog keeps what the server writes, and tells where it listens.
type serverLog struct {
	mu      sync.Mutex
	written []byte
	read    int // the bytes of the lines that were looked at
	address chan string
	told    bool // whether the address was sent; the channel itself is read without mu
}

func (l *serverLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.written = append(l.written, p...)
	for !l.told {
		line, _, whole := strings.Cut(string(l.written[l.read:]), "\n")
		if !whole {
			break
		}
		l.read += len(line) + 1
		var record struct{ Msg, Address string }
		if json.Unmarshal([]byte(line), &record) == nil && record.Msg == "serving MCP over HTTP" {
			l.address <- record.Address
			l.told = true
		}
	}
	return len(p), nil
}

// panicked reports whether the server wrote that a method or a request panicked.
func (l *serverLog) panicked() bool {
	written := l.String()
	return strings.Contains(written, "a method panicked") ||
		strings.Contains(written, "panic serving")
}

func (l *serverLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return string(l.written)
}

// peers is the identity provider and the Permit API that the server calls.
type peers struct {
	key      *rsa.PrivateKey
	issuer   string // the URL of the identity provider
	endpoint string // the URL of the MCP endpoint
}

func newPeers() (*peers, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	return &peers{key: key}, nil
}

var encode = base64.RawURLEncoding.EncodeToString

// token returns an access token of subject for aud, which the client got.
func (p *peers) token(subject, aud, client string) string {
	header, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": "1", "typ": "JWT"})
	claims, _ := json.Marshal(map[string]any{
		"iss": p.issuer, "aud": aud, "sub": subject, "azp": client, "scope": "permit:read",
		"exp": time.Now().Add(time.Hour).Unix(),
	})
	signed := encode(header) + "." + encode(claims)
	digest := sha256.Sum256([]byte(signed))
	signature, err := rsa.SignPKCS1v15(rand.Reader, p.key, crypto.SHA256, digest[:])
	if err != nil {
		panic(err) // A key that was just made signs.
	}
	return signed + "." + encode(signature)
}

// subject is the sub claim of a token for aud, or nothing for another one. The token is not
// verified: the server has done that, or got it from here.
func subject(token, aud string) string {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims struct{ Sub, Aud string }
	if json.Unmarshal(payload, &claims) != nil || claims.Aud != aud {
		return ""
	}
	return claims.Sub
}

// handler answers as the identity provider and as the Permit API.
func (p *peers) handler() http.Handler {
	answer := func(w http.ResponseWriter, value any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(value)
	}
	named := func(id, key, name string) map[string]string {
		return map[string]string{"id": id, "key": key, "name": name}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /keys", func(w http.ResponseWriter, _ *http.Request) {
		answer(w, map[string]any{"keys": []map[string]string{{
			"kty": "RSA", "use": "sig", "alg": "RS256", "kid": "1",
			"n": encode(p.key.N.Bytes()), "e": encode(big.NewInt(int64(p.key.E)).Bytes()),
		}}})
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		member := subject(r.PostFormValue("subject_token"), p.endpoint)
		if member == "" || r.PostFormValue("audience") != audience {
			http.Error(w, "not a token exchange", http.StatusBadRequest)
			return
		}
		//nolint:gosec // G101: a token of the stand-in, which is made here.
		answer(w, map[string]string{
			"access_token": p.token(member, audience, clientID), "token_type": "Bearer",
			"issued_token_type": "urn:ietf:params:oauth:token-type:access_token",
		})
	})
	member := func(r *http.Request) string {
		return subject(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), audience)
	}
	api := http.NewServeMux()
	mux.HandleFunc("/v2/", func(w http.ResponseWriter, r *http.Request) {
		// The server has to exchange the token of its caller, and not to pass it on.
		if member(r) == "" {
			http.Error(w, "no token for the Permit API", http.StatusUnauthorized)
			return
		}
		api.ServeHTTP(w, r)
	})
	api.HandleFunc("GET /v2/members/me", func(w http.ResponseWriter, r *http.Request) {
		member := member(r)
		number, err := strconv.ParseUint(strings.TrimPrefix(member, "conformance-"), 10, 32)
		if err != nil {
			http.Error(w, "no member", http.StatusUnauthorized)
			return
		}
		answer(w, map[string]any{
			"id":    fmt.Sprintf("%08x-0000-4000-8000-%012x", number, number),
			"email": member + "@permit.test", "is_superuser": false,
			"grants": []map[string]string{{
				"object_type": "org", "access_level": "admin", "organization_id": orgID,
			}},
		})
	})
	api.HandleFunc("GET /v2/orgs/active/org", func(w http.ResponseWriter, r *http.Request) {
		answer(w, map[string]string{"id": r.Header.Get("X-Permit-Active-Org-Id")})
	})
	api.HandleFunc("GET /v2/orgs", func(w http.ResponseWriter, _ *http.Request) {
		answer(w, []any{named(orgID, "conformance", "Conformance")})
	})
	api.HandleFunc("GET /v2/projects", func(w http.ResponseWriter, _ *http.Request) {
		answer(w, []any{named(projectID, "shop", "Shop")})
	})
	api.HandleFunc("GET /v2/projects/{project}/envs", func(w http.ResponseWriter, _ *http.Request) {
		answer(w, []any{named(envID, "dev", "Development")})
	})
	return mux
}
