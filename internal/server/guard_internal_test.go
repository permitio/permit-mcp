package server

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

// TestWarnings checks what reaches the log of what the SDK writes to its logger.
func TestWarnings(t *testing.T) {
	var written bytes.Buffer
	to := func(level slog.Level) *slog.Logger {
		return warnings(slog.New(slog.NewTextHandler(&written, &slog.HandlerOptions{
			Level: level,
			ReplaceAttr: func(_ []string, attr slog.Attr) slog.Attr {
				if attr.Key == slog.TimeKey {
					return slog.Attr{}
				}
				return attr
			},
		})))
	}
	longest := strings.Repeat("x", maxValueBytes)
	of := to(slog.LevelInfo).With("a", 1).WithGroup("g")
	of.Info("below a warning")
	of.Warn("a warning", "b", 2, "longest", longest)
	// The letter of two bytes is where the value is cut.
	of.Error("an error", "longer", longest[1:]+"é")
	to(slog.LevelError).Warn("a warning that nobody asked for")

	want := `level=WARN msg="a warning" a=1 g.b=2 g.longest=` + longest + "\n" +
		`level=ERROR msg="an error" a=1 g.longer=` + longest[1:] + "...\n"
	if got := written.String(); got != want {
		t.Errorf("the log has\n%swant\n%s", got, want)
	}
}
