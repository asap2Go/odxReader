package odxReader

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
)

// logged returns a logger that writes lines of key=value pairs from the
// given level on into a buffer.
func logged(level slog.Level) (*slog.Logger, *bytes.Buffer) {
	var buf bytes.Buffer
	return slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: level})), &buf
}

// The library logs nothing on its own and leaves the default logger of
// log/slog alone, whatever happens to the files.
func TestSilentByDefault(t *testing.T) {
	SetLogger(nil)
	old := slog.Default()
	global, written := logged(slog.LevelDebug)
	slog.SetDefault(global)
	defer slog.SetDefault(old)
	demo(t)
	if _, err := ReadFiles(testDir + "FL_Demo.odx-f"); err != nil { // a file with warnings
		t.Fatal(err)
	}
	if _, err := ReadFile(testDir + "no such file.odx"); err == nil {
		t.Error("a file that is not there is read")
	}
	if written.Len() != 0 || slog.Default() != global {
		t.Errorf("the default logger was used or replaced: %.200s", written.String())
	}
	// the logger that writes nothing is enabled for no level, also behind attributes and groups
	for _, l := range []*slog.Logger{silent, silent.With("a", 1), silent.WithGroup("g")} {
		if l.Enabled(context.Background(), slog.LevelError+4) {
			t.Error("the silent logger is enabled")
		}
	}
	if err := silent.Handler().Handle(context.Background(), slog.Record{}); err != nil {
		t.Errorf("a record given to the silent handler all the same: %v", err)
	}
}

// With a logger: what was read at debug level, every warning of the
// database at warn level, a file that cannot be read at error level.
func TestSetLogger(t *testing.T) {
	defer SetLogger(nil)
	count := func(text, level string) int { return strings.Count(text, "level="+level+" ") }

	logger, buf := logged(slog.LevelDebug)
	SetLogger(logger)
	demo(t)
	if text := buf.String(); count(text, "DEBUG") != len(testFiles)+1 || count(text, "WARN")+count(text, "ERROR")+count(text, "INFO") != 0 ||
		!strings.Contains(text, `msg="ODX file parsed" file=BV_Demo.odx-d bytes=`) || !strings.Contains(text, `msg="ODX files read" files=4 warnings=0 duration=`) {
		t.Errorf("the log of the demo files:\n%s", text)
	}
	// the flash file without its layers: two links lead nowhere
	buf.Reset()
	db, err := ReadFiles(testDir + "FL_Demo.odx-f")
	if err != nil {
		t.Fatal(err)
	}
	db.MemConnectors()
	warnings := db.Warnings()
	if len(warnings) != 2 || count(buf.String(), "WARN") != 2 {
		t.Errorf("%d warnings, the log:\n%s", len(warnings), buf.String())
	}
	for _, w := range warnings {
		if !strings.Contains(buf.String(), "level=WARN msg="+quoted(w.String())) {
			t.Errorf("the warning %q is not in the log:\n%s", w, buf.String())
		}
	}
	// warnings beyond those that are kept are logged all the same
	var many strings.Builder
	for i := 0; i < maxWarnings+5; i++ {
		many.WriteString(`<X-REF ID-REF="nothing"/>`)
	}
	for _, level := range []slog.Level{slog.LevelWarn, slog.LevelError} {
		logger, buf = logged(level)
		SetLogger(logger)
		db, err = build([]document{{name: "many.odx-d", data: wrap("C", `<SDGS>`+many.String()+`</SDGS>`)}})
		if err != nil {
			t.Fatal(err)
		}
		if w := db.Warnings(); len(w) != maxWarnings || db.SkippedWarnings() != 5 {
			t.Fatalf("%d warnings, %d skipped", len(w), db.SkippedWarnings())
		}
		if want := map[slog.Level]int{slog.LevelWarn: maxWarnings + 5, slog.LevelError: 0}[level]; count(buf.String(), "WARN") != want {
			t.Errorf("%d warnings in a log from %v on, want %d", count(buf.String(), "WARN"), level, want)
		}
	}
	// a file that cannot be read
	logger, buf = logged(slog.LevelWarn)
	SetLogger(logger)
	if _, err := ReadFile(testDir + "no such file.odx"); err == nil {
		t.Error("a file that is not there is read")
	}
	if text := buf.String(); count(text, "ERROR") != 1 || !strings.Contains(text, `msg="ODX files could not be read"`) || !strings.Contains(text, "no such file.odx") || !strings.Contains(text, "err=") {
		t.Errorf("the log of a file that is not there:\n%s", text)
	}
	// nil switches the log off again
	buf.Reset()
	SetLogger(nil)
	demo(t)
	if _, err := ReadFile(testDir + "no such file.odx"); err == nil || buf.Len() != 0 {
		t.Errorf("after the log was switched off: %v, %.200s", err, buf.String())
	}
}

// The logger may be set and switched off while other goroutines read
// files; the race detector watches this test.
func TestSetLoggerWhileReading(t *testing.T) {
	defer SetLogger(nil)
	logger, _ := logged(slog.LevelDebug)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := ReadFiles(testFiles...); err != nil {
				t.Error(err)
			}
		}()
	}
	for i := 0; i < 100; i++ {
		SetLogger(logger)
		SetLogger(nil)
	}
	wg.Wait()
}

// quoted writes a text the way the text handler of log/slog writes a value
// with spaces in it.
func quoted(text string) string {
	var buf bytes.Buffer
	slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
		if a.Key != slog.MessageKey {
			return slog.Attr{}
		}
		return a
	}})).Info(text)
	return strings.TrimPrefix(strings.TrimSpace(buf.String()), "msg=")
}
