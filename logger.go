package odxReader

import (
	"context"
	"log/slog"
)

// discard is a handler that is enabled for no level and so takes no record.
type discard struct{}

func (discard) Enabled(context.Context, slog.Level) bool  { return false }
func (discard) Handle(context.Context, slog.Record) error { return nil }
func (d discard) WithAttrs([]slog.Attr) slog.Handler      { return d }
func (d discard) WithGroup(string) slog.Handler           { return d }

var silent = slog.New(discard{})

// log is the logger of this package. It writes nothing until SetLogger is
// called, so that the package stays silent inside other programs.
var log = silent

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
// Call it before files are read, not while they are.
func SetLogger(l *slog.Logger) {
	if l == nil {
		l = silent
	}
	log = l
}
