package supervise

import (
	"fmt"
	"log/slog"
	"runtime/debug"
)

// PanicError wraps a recovered panic value together with its stack trace.
type PanicError struct {
	Name  string
	Value any
	Stack []byte
}

func (e *PanicError) Error() string {
	return fmt.Sprintf("panic in %s: %v", e.Name, e.Value)
}

// Run executes fn and converts any panic into a *PanicError, logging the panic and stack trace.
func Run(log *slog.Logger, name string, fn func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			stack := debug.Stack()
			if log != nil {
				log.Error("recovered panic", "goroutine", name, "panic", r, "stack", string(stack))
			}
			err = &PanicError{Name: name, Value: r, Stack: stack}
		}
	}()
	return fn()
}
