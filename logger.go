package odxReader

import (
	"context"
	"log/slog"
	"sync/atomic"
)

// discard is a handler that is enabled for no level and so takes no record.
type discard struct{}

func (discard) Enabled(context.Context, slog.Level) bool  { return false }
func (discard) Handle(context.Context, slog.Record) error { return nil }
func (d discard) WithAttrs([]slog.Attr) slog.Handler      { return d }
func (d discard) WithGroup(string) slog.Handler           { return d }

var silent = slog.New(discard{})

// current is the logger of this package, nil for none. It is written
// by SetLogger and read by the goroutines that read files, which may run
// at the same time.
var current atomic.Pointer[slog.Logger]

// logger returns the logger of this package. It writes nothing until
// SetLogger is called, so that the package stays silent inside other
// programs.
func logger() *slog.Logger {
	if l := current.Load(); l != nil {
		return l
	}
	return silent
}

// SetLogger sets the logger of this package; nil switches logging off
// again. By default nothing is logged, and the default logger of log/slog
// is left alone.
//
// Files that cannot be read are logged at error level, and returned as
// the error of ReadFile and ReadFiles. What Database.Warnings lists is
// logged at warn level when it is found. What was read, and how long it
// took, is logged at debug level. A message that cannot be decoded or
// coded is the error of that call and is not logged: a program may well
// try messages that do not fit.
//
// It may be called at any time, also while files are read: what is
// logged after the call goes to the new logger.
func SetLogger(l *slog.Logger) { current.Store(l) }
