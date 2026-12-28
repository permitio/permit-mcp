package logging_test

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/permitio/permit-mcp/v2/internal/logging"
)

// TestAQueueNeverWaits has a pipe that nobody reads until long after the queue is full.
func TestAQueueNeverWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reader, writer := io.Pipe()
		queue := logging.NewQueue(writer)
		var line []byte
		write := func(format string, args ...any) {
			// The loggers use their buffer again too.
			line = fmt.Appendf(line[:0], format, args...)
			if n, err := queue.Write(line); n != len(line) || err != nil {
				t.Errorf("wrote %d of %d bytes: %v", n, len(line), err)
			}
			synctest.Wait() // The first line does not stay in the queue.
		}
		for i := range 2000 {
			write("line %d\n", i)
		}

		lines := bufio.NewScanner(reader)
		read := func(want string) {
			t.Helper()
			if !lines.Scan() || lines.Text() != want {
				t.Fatalf("read %q, %v, want %q", lines.Text(), lines.Err(), want)
			}
		}
		for i := range 1025 {
			read(fmt.Sprintf("line %d", i))
		}
		write("line %d\n", 2000)
		read("permit-mcp: 975 lines of the log are missing here, because nobody read it")
		read("line 2000")
		write("line %d\n", 2001)
		read("line 2001")
		queue.Close()
	})
}

// TestTheEndOfAQueue checks that Close writes what is left, and that neither it nor a later line
// waits for long when the reader stops. The last line says how many are missing.
func TestTheEndOfAQueue(t *testing.T) {
	text := strings.SplitAfter(strings.Repeat("a line\n", 1025)+
		"permit-mcp: 5 lines of the log are missing here, because nobody read it\n", "\n")
	for name, tt := range map[string]struct {
		read int
		took time.Duration
	}{
		"all is read":              {1026, 0},
		"nothing is read":          {0, time.Second},
		"all but the last is read": {1025, time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				reader, writer := io.Pipe()
				queue := logging.NewQueue(writer)
				for range 1030 {
					_, _ = io.WriteString(queue, "a line\n")
					synctest.Wait()
				}
				want := strings.Join(text[:tt.read], "")
				read := make(chan string)
				go func() {
					got := make([]byte, len(want))
					_, _ = io.ReadFull(reader, got)
					read <- string(got)
				}()
				begun := time.Now()
				queue.Close()
				if took := time.Since(begun); took != tt.took {
					t.Errorf("the end took %s, want %s", took, tt.took)
				}
				if n, err := io.WriteString(queue, "too late"); n != 0 ||
					!errors.Is(err, io.ErrClosedPipe) {
					t.Errorf("a write after the end gave %d, %v", n, err)
				}
				if got := <-read; got != want {
					t.Errorf("the last of the log is %q", got[max(0, len(got)-200):])
				}
				_ = reader.Close() // It ends the goroutine that writes.
			})
		})
	}
}
