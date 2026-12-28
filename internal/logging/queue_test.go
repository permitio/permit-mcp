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

// TestTheEndOfAQueue checks that Close writes what is left, and that it does not wait for long when
// nobody reads.
func TestTheEndOfAQueue(t *testing.T) {
	for name, read := range map[string]bool{"read": true, "not read": false} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				reader, writer := io.Pipe()
				queue := logging.NewQueue(writer)
				for range 1030 {
					_, _ = io.WriteString(queue, "a line\n")
					synctest.Wait()
				}
				text := make(chan string)
				if read {
					go func() {
						got, _ := io.ReadAll(reader)
						text <- string(got)
					}()
				}
				begun := time.Now()
				queue.Close()
				took := time.Since(begun)
				if n, err := io.WriteString(queue, "too late"); n != 0 ||
					!errors.Is(err, io.ErrClosedPipe) {
					t.Errorf("a write after the end gave %d, %v", n, err)
				}
				if !read {
					if took != time.Second {
						t.Errorf("the end took %s", took)
					}
					_ = reader.Close() // It ends the goroutine that writes.
					return
				}
				_ = writer.Close()
				want := strings.Repeat("a line\n", 1025) +
					"permit-mcp: 5 lines of the log are missing here, because nobody read it\n"
				if got := <-text; got != want || took != 0 {
					t.Errorf("the end took %s, and the last of the log is %q", took,
						got[max(0, len(got)-200):])
				}
			})
		})
	}
}
