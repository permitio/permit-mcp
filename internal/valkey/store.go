// Package valkey keeps what the replicas of the server share in Valkey. It also keeps claims in
// memory, for a server that runs alone.
package valkey

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
	"uuid"

	"github.com/valkey-io/valkey-go"

	"github.com/permitio/permit-mcp/v2/internal/logging"
	_ "github.com/permitio/permit-mcp/v2/internal/valkey/nopanic" // It has to come before the client.
)

const (
	// planPrefix starts the key of a claimed plan id.
	planPrefix = "permit-mcp:plan:"
	// limitPrefix starts the key of a count.
	limitPrefix = "permit-mcp:limit:"
	// margin is how much longer than its plan a claim is kept, because the clocks of the replicas
	// differ.
	margin = 5 * time.Minute

	// claimTimeout bounds a claim, with the connection that it may have to make first. The client
	// has this long for every command, see do.
	claimTimeout = 2 * time.Second
	// dialTimeout bounds the making of a connection, and then once more the greeting on it. Both
	// fit into claimTimeout.
	dialTimeout = time.Second
	// countTimeout bounds a count. A call waits for it, so it is short.
	countTimeout = 500 * time.Millisecond
)

var (
	errURL        = errors.New("the URL of Valkey must name one server, such as valkey://host:6379")
	errReply      = errors.New("an unexpected reply from Valkey")
	errEnded      = errors.New("the connection ended")
	errUnreadable = errors.New("what came cannot be read")
)

// Store keeps claims and counts in Valkey, where all replicas see them.
type Store struct {
	client valkey.Client
	// conn is the connection that was made last.
	conn atomic.Pointer[net.Conn]
}

// Open returns a Store that uses the Valkey at url. It makes no connection: the first use does,
// and the first one after a connection was lost. So the server starts while Valkey is down.
func Open(url logging.Secret) (*Store, error) {
	return openOver(url, func(
		ctx context.Context, dialer *net.Dialer, address string,
	) (net.Conn, error) {
		return dialer.DialContext(ctx, "tcp", address)
	})
}

// openOver is Open with dial to connect without TLS. The tests that need fake time have a network
// in memory.
func openOver(
	url logging.Secret, dial func(context.Context, *net.Dialer, string) (net.Conn, error),
) (*Store, error) {
	opt, err := valkey.ParseURL(url.Reveal())
	// The error is dropped because it quotes the URL, which can have a password. The URL can also
	// name several servers, or a socket, for which ParseURL sets DialCtxFn.
	if err != nil || len(opt.InitAddress) != 1 || opt.Sentinel.MasterSet != "" ||
		opt.DialCtxFn != nil {
		return nil, errURL
	}
	// A command that was sent once more could find the key that it set itself, or set it again.
	// ConnLifetime stays unset for the same reason: commands on an expired connection are sent
	// again whatever DisableRetry says.
	opt.DisableRetry = true
	opt.DisableCache = true
	// One connection carries all commands. It is always read, so its end is noticed at once and not
	// by the next command. When Valkey says nothing for a second, it gets a PING, and when that has
	// no answer after ConnWriteTimeout, the connection is replaced.
	opt.PipelineMultiplex = -1
	opt.AlwaysPipelining = true
	opt.ConnWriteTimeout = claimTimeout
	opt.Dialer.Timeout = dialTimeout

	// NewClient makes a connection and waits for it. That one is refused here. With
	// ForceSingleClient there is a client all the same, which connects when it is used.
	opt.ForceSingleClient = true
	store := &Store{}
	opened := false
	opt.DialCtxFn = func(
		ctx context.Context, address string, dialer *net.Dialer, config *tls.Config,
	) (conn net.Conn, err error) {
		if !opened {
			return nil, valkey.ErrClosing
		}
		if config != nil {
			secure := tls.Dialer{NetDialer: dialer, Config: config}
			conn, err = secure.DialContext(ctx, "tcp", address)
		} else {
			conn, err = dial(ctx, dialer, address)
		}
		if err == nil {
			store.conn.Store(&conn)
		}
		return conn, err
	}
	client, err := valkey.NewClient(opt)
	if client == nil {
		return nil, fmt.Errorf("no client for Valkey: %w", err)
	}
	opened = true
	store.client = client
	return store, nil
}

// Close closes the connection. A Store cannot be used after it.
func (s *Store) Close() {
	s.client.Close()
}

// Claim claims the plan id, which can be done once until some time after until. It returns true
// for the first claim, and false only when Valkey says that there was one before.
//
// After an error the id may be claimed or not: Valkey can have carried out a command whose reply
// never came. No claim is sent twice.
//
// Valkey forgets claims when it evicts keys to free memory, or restarts without its data. So its
// maxmemory-policy has to be noeviction.
func (s *Store) Claim(ctx context.Context, id uuid.UUID, until time.Time) (bool, error) {
	replies, err := s.do(ctx, claimTimeout, s.client.B().Set().Key(planPrefix+id.String()).
		Value("1").Nx().Px(keepFor(until)).Build())
	if err != nil {
		return false, err
	}
	return wasSet(replies[0])
}

// Count adds one to the count under key and returns the count, which Valkey forgets keep after the
// first one.
//
// After an error it may have been counted or not, as with Claim. Nothing is counted twice.
func (s *Store) Count(ctx context.Context, key string, keep time.Duration) (int64, error) {
	key = limitPrefix + key
	// The SET gives a new count its expiry. It goes first, so that a connection that is lost in
	// between leaves no count without one.
	replies, err := s.do(ctx, countTimeout,
		s.client.B().Set().Key(key).Value("0").Nx().Px(keep).Build(),
		s.client.B().Incr().Key(key).Build())
	if err != nil {
		return 0, err
	}
	if _, err = wasSet(replies[0]); err != nil {
		return 0, err
	}
	count, err := replies[1].ToInt64()
	if err != nil || count < 1 {
		return 0, errReply
	}
	return count, nil
}

// wasSet reads the reply to a SET with NX: true when it set the key, and false when Valkey says
// with a null that the key was there.
func wasSet(reply valkey.ValkeyMessage) (bool, error) {
	if reply.IsNil() {
		return false, nil
	}
	if text, err := reply.ToString(); err != nil || text != "OK" {
		return false, errReply
	}
	return true, nil
}

// keepFor returns how long a claim is kept. The margin is added to the time and not to the
// duration, which would overflow for one that is far ahead.
func keepFor(until time.Time) time.Duration {
	return max(time.Until(until.Add(margin)), margin)
}

// do sends commands once, together and in their order, and returns their replies, which are not
// errors but can be null. It ends with ctx, and after timeout at the latest.
func (s *Store) do(
	ctx context.Context, timeout time.Duration, commands ...valkey.Completed,
) ([]valkey.ValkeyMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, unanswered(err)
	}
	// The commands that need a connection wait for the one that makes it. While they do, the
	// client ignores their contexts, and when the context of that one ends, all of them fail. So
	// the client gets a context that no caller can end, with time enough to connect, and the caller
	// stops waiting on its own.
	conn := s.conn.Load()
	results := make(chan []valkey.ValkeyResult, 1)
	go func() {
		sending, cancel := context.WithTimeout(context.WithoutCancel(ctx), claimTimeout)
		defer cancel()
		results <- s.client.DoMulti(sending, commands...)
	}()
	waiting, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	select {
	case sent := <-results:
		replies := make([]valkey.ValkeyMessage, len(sent))
		for i, result := range sent {
			// The error for a null does not show that the command had one, because a null reply
			// to the greeting gives it too. Only the reply to the command is in the message.
			reply, err := result.ToMessage()
			if err != nil && !reply.IsNil() {
				s.leaveReplica(conn, err)
				return nil, unanswered(err)
			}
			replies[i] = reply
		}
		return replies, nil
	case <-waiting.Done():
		return nil, unanswered(waiting.Err())
	}
}

// leaveReplica closes conn when err is the reply of a server that takes no writes. A failover makes
// one of the primary, which can keep its connections, and only a new one goes to the server that
// the name leads to now. conn is the one that was there before the command. It stays open when
// there is a newer one, which the reply can be from: then the next command finds out.
func (s *Store) leaveReplica(conn *net.Conn, err error) {
	reply, ok := errors.AsType[*valkey.ValkeyError](err)
	if ok && strings.HasPrefix(reply.Error(), "READONLY") && conn != nil && conn == s.conn.Load() {
		_ = (*conn).Close() // It is of no use, whether it closes well or not.
	}
}

// errorCodes is what the code at the start of an error reply looks like, such as OOM.
var errorCodes = regexp.MustCompile(`^[A-Z]+$`)

// unanswered returns the error for a command that failed with err. It passes on the errors that are
// known to say no more than the name of a host, and the text of no other. That of an error reply
// can have the password, as a server that does not know the greeting quotes it.
func unanswered(err error) error {
	if reply, ok := errors.AsType[*valkey.ValkeyError](err); ok {
		if code, _, _ := strings.Cut(reply.Error(), " "); errorCodes.MatchString(code) {
			return errors.New("an error reply from Valkey: " + code)
		}
		return errors.New("an error reply from Valkey")
	}
	return fmt.Errorf("no answer from Valkey: %w", reason(err))
}

func reason(err error) error {
	if network, ok := errors.AsType[*net.OpError](err); ok {
		return network
	}
	if certificate, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
		return certificate
	}
	for _, known := range []error{context.DeadlineExceeded, context.Canceled, valkey.ErrClosing} {
		if errors.Is(err, known) {
			return known
		}
	}
	switch {
	// This is what the client says when a PING had no answer.
	case errors.Is(err, os.ErrDeadlineExceeded):
		return context.DeadlineExceeded
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return errEnded
	}
	return errUnreadable
}
