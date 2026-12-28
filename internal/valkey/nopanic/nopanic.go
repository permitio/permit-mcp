// Package nopanic makes the client of Valkey close the connection when a reply comes that nobody
// asked for. Else it panics in a goroutine of its own, which ends the server.
//
// The client reads this from the environment when Go initializes its package. This one is always
// initialized before: Go takes the packages whose imports are ready in the order of their paths,
// and this one imports nothing but os, which the client imports too.
package nopanic

import "os"

var _ = os.Setenv("VALKEY_NO_PROTOCOL_BUG_PANIC", "true")
