package valkey

import (
	"context"
	"crypto/tls"
	"errors"
	"math"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"uuid"

	"github.com/permitio/permit-mcp/v2/internal/logging"
)

// open returns a Store that connects over the real network, where the timeouts of the package are
// real too. So only two tests get an answer there, one for each way to connect.
func open(t *testing.T, url string) *Store {
	t.Helper()
	store, err := Open(logging.NewSecret(url))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	return store
}

// claimInRealTime claims a new id through a Store of open. A claim that runs out of time is made
// again, as it can be the computer that is slow. The next one has all of its time.
func claimInRealTime(t *testing.T, store *Store) (first bool, err error) {
	t.Helper()
	for range 30 { // Each has a second at least.
		first, err = store.Claim(t.Context(), uuid.New(), time.Now().Add(time.Minute))
		// The second one is what a connection says that ran out of time before the claim did.
		if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, os.ErrDeadlineExceeded) {
			break
		}
	}
	return first, err
}

// claimer is what a Store and a Memory have in common.
type claimer interface {
	Claim(ctx context.Context, id uuid.UUID, until time.Time) (bool, error)
}

func wantClaim(t *testing.T, c claimer, id uuid.UUID, want bool) {
	t.Helper()
	got, err := c.Claim(t.Context(), id, time.Now().Add(time.Minute))
	if err != nil || got != want {
		t.Errorf("Claim = %t, %v, want %t", got, err, want)
	}
}

// wantOneWinner checks that of 50 claims of one id at once exactly one gets it.
func wantOneWinner(t *testing.T, c claimer) {
	t.Helper()
	id := uuid.New()
	var won atomic.Int64
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			first, err := c.Claim(t.Context(), id, time.Now().Add(time.Minute))
			if err != nil {
				t.Error(err)
			}
			if first {
				won.Add(1)
			}
		})
	}
	wg.Wait()
	if got := won.Load(); got != 1 {
		t.Errorf("%d claims of one id got it, want 1", got)
	}
}

func TestClaim(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, store := inMemory(t, "")
		id := uuid.New()
		wantClaim(t, store, id, true)
		wantClaim(t, store, id, false)
		wantClaim(t, store, uuid.New(), true)
	})
}

func TestClaimsAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, store := inMemory(t, "")
		wantOneWinner(t, store)
	})
}

func TestReplicasShareClaims(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server, store := inMemory(t, "")
		id := uuid.New()
		wantClaim(t, store, id, true)
		wantClaim(t, server.open(server.url()), id, false)
	})
}

func TestClaimSendsKeyAndExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for name, test := range map[string]struct {
			until time.Time
			want  time.Duration
		}{
			"ahead": {time.Now().Add(10 * time.Minute), 15 * time.Minute},
			"past":  {time.Now().Add(-time.Hour), 5 * time.Minute},
			"never": {time.Time{}, 5 * time.Minute},
			// Further away than a time.Duration can say.
			"far": {time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC), math.MaxInt64},
		} {
			server, store := inMemory(t, "")
			id := uuid.New()
			if first, err := store.Claim(t.Context(), id, test.until); err != nil || !first {
				t.Errorf("%s: Claim = %t, %v", name, first, err)
			}
			want := []string{
				"SET", "permit-mcp:plan:" + id.String(), "1", "NX", "PX",
				strconv.FormatInt(test.want.Milliseconds(), 10),
			}
			if sent := server.received("SET"); len(sent) != 1 || !slices.Equal(sent[0], want) {
				t.Errorf("%s: sent %q, want only %q", name, sent, want)
			}
		}
	})
}

// soon is far less than any timeout of the package.
const soon = 50 * time.Millisecond

// wantTime checks how long something took in fake time, which goes on only while everything waits.
func wantTime(t *testing.T, start time.Time, want time.Duration) {
	t.Helper()
	if took := time.Since(start); took != want {
		t.Errorf("it took %s, want %s", took, want)
	}
}

func TestOpenDoesNotConnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		server, _ := inMemory(t, "")
		synctest.Wait()
		wantTime(t, start, 0)
		if got := server.connections(); got != 0 {
			t.Errorf("Open made %d connections, want none before the first use", got)
		}
	})
}

func TestClaimWorksOnceValkeyIsThere(t *testing.T) {
	server := listenAt(t, "127.0.0.1:0", nil)
	server.stop()
	store := open(t, server.url())
	for range 2 {
		if first, err := store.Claim(t.Context(), uuid.New(), time.Now()); err == nil || first {
			t.Fatalf("Claim = %t, %v while nothing listens, want an error", first, err)
		}
	}
	listenAt(t, server.address(), nil)
	if first, err := claimInRealTime(t, store); err != nil || !first {
		t.Errorf("Claim = %t, %v once Valkey is there, want true", first, err)
	}
}

func TestClaimWorksAfterAConnectionWasLost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server, store := inMemory(t, "")
		wantClaim(t, store, uuid.New(), true)
		server.disconnect()
		// The client notices it without a command, so not even the first claim fails.
		synctest.Wait()
		wantClaim(t, store, uuid.New(), true)
	})
}

// TestAReplyThatNobodyAskedFor ends its connection only. The client of Valkey panics at one, in a
// goroutine of its own, unless the package nopanic is there. That would end this test.
func TestAReplyThatNobodyAskedFor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server, store := inMemory(t, "")
		server.answer("SET", ok+ok)
		wantClaim(t, store, uuid.New(), true)
		server.reset()
		synctest.Wait()
		wantClaim(t, store, uuid.New(), true)
		if got := server.connections(); got != 2 {
			t.Errorf("%d connections were made, want a new one after the reply", got)
		}
	})
}

// TestAReplicaIsLeft has a server that a failover made a replica. It keeps its connections, so the
// Store has to end its own, to get to the server that the name of the primary leads to now.
func TestAReplicaIsLeft(t *testing.T) {
	for reply, connections := range map[string]int{
		"-READONLY You can't write against a read only replica.\r\n": 2,
		"-OOM command not allowed.\r\n":                              1,
	} {
		synctest.Test(t, func(t *testing.T) {
			server, store := inMemory(t, "")
			wantClaim(t, store, uuid.New(), true)
			server.answer("SET", reply)
			if first, err := store.Claim(t.Context(), uuid.New(), time.Now()); err == nil || first {
				t.Errorf("Claim = %t, %v for %q, want an error", first, err, reply)
			}
			server.reset()
			synctest.Wait()
			wantClaim(t, store, uuid.New(), true)
			if got := server.connections(); got != connections {
				t.Errorf("%d connections were made after %q, want %d", got, reply, connections)
			}
		})
	}
}

func TestSilenceEndsInADeadlineError(t *testing.T) {
	for command, timeout := range map[string]time.Duration{
		"HELLO": dialTimeout, "SET": claimTimeout,
	} {
		t.Run(command, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				server, store := inMemory(t, "")
				server.hold(command, nil)
				start := time.Now()
				first, err := store.Claim(t.Context(), uuid.New(), time.Now())
				if first || !errors.Is(err, context.DeadlineExceeded) {
					t.Errorf("Claim = %t, %v, want a deadline error", first, err)
				}
				wantTime(t, start, timeout)
				// The silent connection gives way to a new one.
				server.reset()
				time.Sleep(claimTimeout)
				wantClaim(t, store, uuid.New(), true)
			})
		})
	}
}

func TestClaimEndsWithItsContext(t *testing.T) {
	t.Run("before", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			server, store := inMemory(t, "")
			wantClaim(t, store, uuid.New(), true)
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			first, err := store.Claim(ctx, uuid.New(), time.Now())
			if first || !errors.Is(err, context.Canceled) {
				t.Errorf("Claim = %t, %v, want that the context was canceled", first, err)
			}
			wantClaim(t, store, uuid.New(), true)
			if got := len(server.received("SET")); got != 2 {
				t.Errorf("%d SETs were sent, want none for the canceled context", got-2)
			}
		})
	})
	t.Run("canceled", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			server, store := inMemory(t, "")
			server.hold("SET", nil)
			ctx, cancel := context.WithCancel(t.Context())
			go func() {
				synctest.Wait()
				if got := len(server.received("SET")); got != 1 {
					t.Errorf("%d SETs were sent before the context ended, want 1", got)
				}
				cancel()
			}()
			start := time.Now()
			first, err := store.Claim(ctx, uuid.New(), time.Now())
			if first || !errors.Is(err, context.Canceled) {
				t.Errorf("Claim = %t, %v, want that the context was canceled", first, err)
			}
			wantTime(t, start, 0)
		})
	})
	t.Run("deadline", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			server, store := inMemory(t, "")
			server.hold("SET", nil)
			ctx, cancel := context.WithTimeout(t.Context(), soon)
			defer cancel()
			start := time.Now()
			first, err := store.Claim(ctx, uuid.New(), time.Now())
			if first || !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("Claim = %t, %v, want a deadline error", first, err)
			}
			wantTime(t, start, soon)
		})
	})
}

// TestCallersThatWaitForOneConnection checks that they do not share a context: the one that makes
// the connection neither keeps the others waiting nor takes the connection from them when it ends.
func TestCallersThatWaitForOneConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server, store := inMemory(t, "")
		greeting := make(chan struct{})
		server.hold("HELLO", greeting)
		start := time.Now()
		claim := func(timeout time.Duration) <-chan error {
			failed := make(chan error, 1)
			go func() {
				ctx, cancel := context.WithTimeout(t.Context(), timeout)
				defer cancel()
				_, err := store.Claim(ctx, uuid.New(), time.Now())
				failed <- err
			}()
			// Each claim waits before the next one is made.
			synctest.Wait()
			return failed
		}
		first, patient, short := claim(2*soon), claim(time.Minute), claim(soon)
		if err := <-short; !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("err = %v, want a deadline error", err)
		}
		wantTime(t, start, soon)
		if err := <-first; !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("err = %v, want a deadline error", err)
		}
		wantTime(t, start, 2*soon)
		close(greeting)
		if err := <-patient; err != nil {
			t.Errorf("a claim failed with the context of another: %v", err)
		}
		if got := server.connections(); got != 1 {
			t.Errorf("%d connections were made, want 1", got)
		}
	})
}

// sets returns how many SETs for id the server got.
func (s *standin) sets(id uuid.UUID) int {
	var count int
	for _, command := range s.received("SET") {
		if strings.HasSuffix(command[1], id.String()) {
			count++
		}
	}
	return count
}

// TestACutConnectionSendsOneSET is the most important test of the package. When the connection
// ends after the SET and before its reply, nobody knows whether the id is claimed. Sent again, the
// SET would find the key of the first one, or claim an id that expired in between.
func TestACutConnectionSendsOneSET(t *testing.T) {
	for name, before := range map[string]int{"first use": 0, "later": 3} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				// A setting in the URL does not bring the retries back.
				server, store := inMemory(t, "?max_retries=3")
				for range before {
					wantClaim(t, store, uuid.New(), true)
				}
				server.answer("SET", cut)
				id := uuid.New()
				first, err := store.Claim(t.Context(), id, time.Now())
				if err == nil || first {
					t.Errorf("Claim = %t, %v on a cut connection, want an error", first, err)
				}
				server.reset()
				synctest.Wait()
				wantClaim(t, store, uuid.New(), true)
				if got := server.sets(id); got != 1 {
					t.Errorf("%d SETs were sent for one claim, want 1", got)
				}
				// The stand-in did carry out the SET.
				wantClaim(t, store, id, false)
			})
		})
	}
	t.Run("at once", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			server, store := inMemory(t, "")
			wantClaim(t, store, uuid.New(), true)
			server.answer("SET", cut)
			ids := make([]uuid.UUID, 50)
			var wg sync.WaitGroup
			for i := range ids {
				ids[i] = uuid.New()
				wg.Go(func() {
					first, err := store.Claim(t.Context(), ids[i], time.Now())
					if err == nil || first {
						t.Errorf("Claim = %t, %v on a cut connection, want an error", first, err)
					}
				})
			}
			wg.Wait()
			for _, id := range ids {
				if got := server.sets(id); got > 1 {
					t.Errorf("%d SETs were sent for one claim, want 1 at most", got)
				}
			}
		})
	})
}

// TestLateReplyIsNotThatOfAnotherClaim checks that a reply that nobody waits for anymore is not
// taken for that of the next claim, which would then have an id that is taken.
func TestLateReplyIsNotThatOfAnotherClaim(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server, store := inMemory(t, "")
		taken := uuid.New()
		wantClaim(t, store, taken, true)

		late := make(chan struct{})
		server.hold("SET", late)
		ctx, cancel := context.WithTimeout(t.Context(), soon)
		defer cancel()
		if _, err := store.Claim(ctx, uuid.New(), time.Now()); err == nil {
			t.Fatal("a claim without a reply gave no error")
		}
		// The next claim waits by then.
		time.AfterFunc(soon, func() { close(late) })
		wantClaim(t, store, taken, false)
		wantClaim(t, store, uuid.New(), true)
		if got := server.connections(); got != 1 {
			t.Errorf("%d connections were made, want that all claims use one", got)
		}
	})
}

func TestReplyThatSaysTheKeyExists(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// The second one is that of a server that does not know HELLO.
		for _, reply := range []string{null, "$-1\r\n"} {
			server, store := inMemory(t, "")
			server.answer("SET", reply)
			wantClaim(t, store, uuid.New(), false)
		}
	})
}

func TestUnexpectedReplyIsAnError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		for _, test := range []struct{ command, reply string }{
			{"SET", ":1\r\n"},
			{"SET", ":0\r\n"},
			{"SET", "#t\r\n"},
			{"SET", "#f\r\n"},
			{"SET", "+QUEUED\r\n"},
			{"SET", "$0\r\n\r\n"},
			{"SET", "*0\r\n"},
			{"SET", "*1\r\n+OK\r\n"},
			{"SET", "HTTP/1.1 400 Bad Request\r\n"},
			// Nothing but the reply to the SET says that the key exists.
			{"HELLO", null},
			{"HELLO", ok},
			{"SELECT", null},
		} {
			server, store := inMemory(t, "/1")
			server.answer(test.command, test.reply)
			first, err := store.Claim(t.Context(), uuid.New(), time.Now())
			if err == nil || first {
				t.Errorf("Claim = %t, %v for the reply %q to %s, want an error",
					first, err, test.reply, test.command)
			}
		}
		// Not one of them ended in a timeout.
		wantTime(t, start, 0)
	})
}

const password = "permit_key_FAKEpassword" //nolint:gosec // a fake

// TestErrorReplyIsAnErrorWithoutItsText checks that of an error reply only the code is kept. The
// text can have the password: a server that does not know HELLO quotes the arguments.
func TestErrorReplyIsAnErrorWithoutItsText(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const quoted = "with args beginning with: `3` `AUTH` `default` `" + password + "` \r\n"
		for _, test := range []struct {
			answers map[string]string
			want    string
		}{
			{
				map[string]string{"SET": "-OOM command not allowed, " + password + "\r\n"},
				"an error reply from Valkey: OOM",
			},
			{
				map[string]string{"SET": "-MOVED 3999 " + password + ":6379\r\n"},
				"an error reply from Valkey: MOVED",
			},
			{
				map[string]string{"SET": "-ERR " + password + "\r\n"},
				"an error reply from Valkey",
			},
			{
				map[string]string{"SET": "-" + password + "\r\n"},
				"an error reply from Valkey",
			},
			{
				map[string]string{"HELLO": "-WRONGPASS invalid " + password + "\r\n"},
				"an error reply from Valkey: WRONGPASS",
			},
			{
				map[string]string{"HELLO": "-ERR unknown command, " + quoted},
				"an error reply from Valkey",
			},
			{
				map[string]string{
					"HELLO": "-ERR unknown command `HELLO`, " + quoted,
					"AUTH":  "-ERR invalid password " + password + "\r\n",
				},
				"an error reply from Valkey",
			},
		} {
			server := newStandin(t)
			for name, reply := range test.answers {
				server.answer(name, reply)
			}
			store := server.open("valkey://:" + password + "@" + server.address())
			first, err := store.Claim(t.Context(), uuid.New(), time.Now())
			if first || err == nil || err.Error() != test.want {
				t.Errorf("Claim = %t, %v for %q, want the error %q",
					first, err, test.answers, test.want)
			}
		}
	})
}

func TestPasswordIsSentAndInNoError(t *testing.T) {
	gone := httptest.NewServer(nil)
	gone.Close()
	synctest.Test(t, func(t *testing.T) {
		server := newStandin(t)
		store := server.open("valkey://someone:" + password + "@" + server.address())
		wantClaim(t, store, uuid.New(), true)
		want := []string{"HELLO", "3", "AUTH", "someone", password}
		if got := server.received("HELLO"); len(got) != 1 || !slices.Equal(got[0], want) {
			t.Errorf("the greeting is %q, want %q", got, want)
		}

		fails := func(what string, store *Store) {
			t.Helper()
			_, err := store.Claim(t.Context(), uuid.New(), time.Now())
			if err == nil || strings.Contains(err.Error(), password) {
				t.Errorf("%s: err = %v, want one without the password", what, err)
			}
		}
		server.answer("SET", cut)
		fails("cut", store)
		server.stop()
		fails("down", store)
		fails("never up", open(t, "valkey://:"+password+"@"+gone.Listener.Addr().String()))
	})
}

func TestURLThatCannotBeUsed(t *testing.T) {
	for _, url := range []string{
		"",
		password,
		"http://:" + password + "@127.0.0.1",
		"valkey://:" + password + "@127.0.0.1:port",
		"valkey://:" + password + "%zz@127.0.0.1",
		"valkey://127.0.0.1/" + password,
		"valkey://127.0.0.1?db=" + password,
		// These name more than one server, and only one would be used.
		"valkey://:" + password + "@127.0.0.1?addr=127.0.0.2",
		"valkey://:" + password + "@127.0.0.1?master_set=main",
		// Only the replicas on one machine could share this one.
		"unix://:" + password + "@/run/valkey.sock",
	} {
		store, err := Open(logging.NewSecret(url))
		if store != nil || !errors.Is(err, errURL) || err.Error() != errURL.Error() {
			t.Errorf("Open(%q) = %v, %v, want only %q", url, store, err, errURL)
		}
	}
}

func TestTLS(t *testing.T) {
	// A server of httptest has a certificate that nothing trusts.
	web := httptest.NewTLSServer(nil)
	defer web.Close()
	server := listenAt(t, "127.0.0.1:0", &tls.Config{
		Certificates: web.TLS.Certificates, MinVersion: tls.VersionTLS12,
	})

	first, err := claimInRealTime(t, open(t, "valkeys://:"+password+"@"+server.address()))
	if _, ok := errors.AsType[*tls.CertificateVerificationError](err); !ok || first {
		t.Errorf("Claim = %t, %v, want that the certificate is not trusted", first, err)
	}
	if got := server.received("HELLO"); len(got) != 0 {
		t.Errorf("%q was sent to a server that is not trusted", got)
	}
	first, err = claimInRealTime(t, open(t, "valkeys://"+server.address()+"?skip_verify=true"))
	if err != nil || !first {
		t.Errorf("Claim = %t, %v without a look at the certificate, want true", first, err)
	}
}

func TestClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server, store := inMemory(t, "")
		wantClaim(t, store, uuid.New(), true)
		store.Close()
		if first, err := store.Claim(t.Context(), uuid.New(), time.Now()); err == nil || first {
			t.Errorf("Claim = %t, %v after Close, want an error", first, err)
		}
		if got := server.connections(); got != 1 {
			t.Errorf("%d connections were made, want none after Close", got-1)
		}

		// A Store that was never used has nothing to close.
		server.open(server.url()).Close()
	})
}

func wantCount(t *testing.T, store *Store, key string, want int64) {
	t.Helper()
	got, err := store.Count(t.Context(), key, time.Minute)
	if err != nil || got != want {
		t.Errorf("Count(%q) = %d, %v, want %d", key, got, err, want)
	}
}

func TestCount(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server, store := inMemory(t, "")
		wantCount(t, store, "a", 1)
		wantCount(t, store, "a", 2)
		wantCount(t, store, "b", 1)
		// The replicas count together.
		wantCount(t, server.open(server.url()), "a", 3)
	})
}

func TestCountsAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, store := inMemory(t, "")
		wantCount(t, store, "first", 1)
		counts := make([]int64, 50)
		var wg sync.WaitGroup
		for i := range counts {
			wg.Go(func() {
				count, err := store.Count(t.Context(), "a", time.Minute)
				if err != nil {
					t.Error(err)
				}
				counts[i] = count
			})
		}
		wg.Wait()
		slices.Sort(counts)
		for i, count := range counts {
			if count != int64(i+1) {
				t.Fatalf("the counts are %d, want each of 1 to %d once", counts, len(counts))
			}
		}
	})
}

// TestCountSendsTheExpiryFirst checks that the key has its expiry before it is counted, so that a
// connection that is lost in between leaves no count that stays.
func TestCountSendsTheExpiryFirst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server, store := inMemory(t, "")
		wantCount(t, store, "a", 1)
		want := [][]string{
			{"SET", "permit-mcp:limit:a", "0", "NX", "PX", "60000"},
			{"INCR", "permit-mcp:limit:a"},
		}
		if got := server.received("SET", "INCR"); !slices.EqualFunc(got, want, slices.Equal) {
			t.Errorf("sent %q, want %q", got, want)
		}
	})
}

func TestACountThatExpiredStartsAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, store := inMemory(t, "")
		for range 2 {
			if count, err := store.Count(t.Context(), "a", soon); err != nil || count != 1 {
				t.Errorf("Count = %d, %v, want 1", count, err)
			}
			time.Sleep(soon)
		}
	})
}

// TestACutConnectionCountsOnce checks that a count whose reply never came is an error, and that it
// is not sent again: the call would count twice.
func TestACutConnectionCountsOnce(t *testing.T) {
	for _, command := range []string{"SET", "INCR"} {
		t.Run(command, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				server, store := inMemory(t, "?max_retries=3")
				wantCount(t, store, "a", 1)
				server.answer(command, cut)
				count, err := store.Count(t.Context(), "a", time.Minute)
				if err == nil || count != 0 {
					t.Errorf("Count = %d, %v on a cut connection, want an error", count, err)
				}
				server.reset()
				synctest.Wait()
				wantCount(t, store, "b", 1)
				sent := 0
				for _, command := range server.received("SET") {
					if command[1] == "permit-mcp:limit:a" {
						sent++
					}
				}
				if sent != 2 {
					t.Errorf("%d SETs were sent for two counts", sent)
				}
			})
		})
	}
}

func TestSilenceEndsACountInTime(t *testing.T) {
	for _, command := range []string{"HELLO", "SET", "INCR"} {
		t.Run(command, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				server, store := inMemory(t, "")
				server.hold(command, nil)
				start := time.Now()
				count, err := store.Count(t.Context(), "a", time.Minute)
				if count != 0 || !errors.Is(err, context.DeadlineExceeded) {
					t.Errorf("Count = %d, %v, want a deadline error", count, err)
				}
				// Well before a claim would give up.
				wantTime(t, start, countTimeout)
			})
		})
	}
}

func TestCountOfACanceledCallSendsNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, store := inMemory(t, "")
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		count, err := store.Count(ctx, "a", time.Minute)
		if count != 0 || !errors.Is(err, context.Canceled) {
			t.Errorf("Count = %d, %v, want that the context was canceled", count, err)
		}
		wantCount(t, store, "a", 1)
	})
}

func TestOddReplyToACountIsAnError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		for _, test := range []struct{ command, reply string }{
			{"SET", ":1\r\n"},
			{"SET", "+QUEUED\r\n"},
			{"SET", "$0\r\n\r\n"},
			{"SET", "-OOM command not allowed, " + password + "\r\n"},
			{"INCR", ok},
			{"INCR", null},
			{"INCR", "$1\r\n1\r\n"},
			{"INCR", "#t\r\n"},
			{"INCR", "*1\r\n:1\r\n"},
			{"INCR", ":0\r\n"},
			{"INCR", ":-1\r\n"},
			{"INCR", "-ERR " + password + "\r\n"},
			// A null does not say that a count is there unless it is the reply to the SET.
			{"HELLO", null},
			{"SELECT", null},
		} {
			server, store := inMemory(t, "/1")
			server.answer(test.command, test.reply)
			count, err := store.Count(t.Context(), "a", time.Minute)
			if err == nil || count != 0 || strings.Contains(err.Error(), password) {
				t.Errorf("Count = %d, %v for the reply %q to %s, want an error without the"+
					" password", count, err, test.reply, test.command)
			}
		}
		// Not one of them ended in a timeout.
		wantTime(t, start, 0)
	})
}
