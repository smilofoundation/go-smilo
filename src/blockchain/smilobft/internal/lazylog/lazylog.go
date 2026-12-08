// Package lazylog gives a value to a log call which is computed only if the line is written.
//
// The logger of go-ethereum before 1.13.6 had log.Lazy for it; the one built on log/slog has none:
// its handlers format a fmt.Stringer when they write the line, and the handlers of the standard
// library resolve a slog.LogValuer, so a value which is both costs nothing when the level is off.
package lazylog

import (
	"fmt"
	"log/slog"
	"reflect"
)

// Lazy holds a function without arguments and with one result. The result is what the log shows.
type Lazy struct {
	Fn interface{}
}

func (l Lazy) value() interface{} {
	v := reflect.ValueOf(l.Fn)
	if v.Kind() != reflect.Func || v.Type().NumIn() != 0 || v.Type().NumOut() != 1 {
		return fmt.Sprintf("lazylog: %T is not a function without arguments and with one result", l.Fn)
	}
	return v.Call(nil)[0].Interface()
}

// String is what a handler writes (after the level was checked).
func (l Lazy) String() string {
	return fmt.Sprint(l.value())
}

// LogValue is what the handlers of log/slog write.
func (l Lazy) LogValue() slog.Value {
	return slog.AnyValue(l.value())
}
