package logging

import (
	"bytes"
	"fmt"
	"io"
	"sync"
	"time"
)

const (
	// maxQueued is how many lines wait to be read.
	maxQueued = 1024
	// flushTimeout is how long the end of a Queue waits until all is read.
	flushTimeout = time.Second
)

// Queue is a writer that does not wait for whoever reads, such as the other end of a pipe. When
// 1024 lines wait to be read it drops the next ones, and says how many are missing in front of the
// next line that it has room for. NewQueue returns one.
type Queue struct {
	done chan struct{}

	mu     sync.Mutex
	lines  chan queued
	closed bool
	// missing is how many lines were dropped after the last one in lines.
	missing int
}

// queued is a line, and how many were dropped in front of it.
type queued struct {
	text    []byte
	missing int
}

// NewQueue returns a Queue that writes to out. Call Close to end it.
func NewQueue(out io.Writer) *Queue {
	q := &Queue{done: make(chan struct{}), lines: make(chan queued, maxQueued)}
	go func() {
		defer close(q.done)
		for line := range q.lines {
			write(out, line)
		}
		q.mu.Lock()
		last := queued{missing: q.missing}
		q.mu.Unlock() // Before the write, which can wait for the reader.
		write(out, last)
	}()
	return q
}

// write writes a line and what is to say of the ones before it. When it fails, there is nowhere to
// say so.
func write(out io.Writer, line queued) {
	if line.missing > 0 {
		_, _ = fmt.Fprintf(out, "permit-mcp: %d lines of the log are missing here, because nobody"+
			" read it\n", line.missing)
	}
	if len(line.text) > 0 {
		_, _ = out.Write(line.text)
	}
}

// Write implements io.Writer. It takes p as one line, and never waits.
func (q *Queue) Write(p []byte) (int, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return 0, io.ErrClosedPipe
	}
	select {
	case q.lines <- queued{bytes.Clone(p), q.missing}:
		q.missing = 0
	default:
		q.missing++
	}
	return len(p), nil
}

// Close ends the queue once it has written what is left, or after a second, whether somebody reads
// or not. Call it once.
func (q *Queue) Close() {
	q.mu.Lock()
	q.closed = true
	close(q.lines)
	q.mu.Unlock()
	select {
	case <-q.done:
	case <-time.After(flushTimeout):
	}
}
