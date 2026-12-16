// Package fault defines safe public error codes; upstream payloads stay private.
package fault

import "fmt"

// Error carries a stable code and optional private cause.
type Error struct {
	Code  string
	Cause error
}

func (e *Error) Error() string {
	if e.Cause != nil {
		return fmt.Sprintf("%s: %v", e.Code, e.Cause)
	}

	return e.Code
}
func (e *Error) Unwrap() error { return e.Cause }

// New wraps an error without exposing its details in REST responses.
func New(code string, cause error) error { return &Error{code, cause} }
