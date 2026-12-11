package canonical

import (
	"fmt"
	"time"
)

// ErrorKind classifies a vendor failure by what should happen next and who
// fixes it. Adapters translate vendor errors into these.
type ErrorKind string

const (
	ErrRetryable     ErrorKind = "RETRYABLE"
	ErrPermission    ErrorKind = "PERMISSION"
	ErrPicklist      ErrorKind = "PICKLIST"
	ErrDuplicateRule ErrorKind = "DUPLICATE_RULE"
	ErrValidation    ErrorKind = "VALIDATION"
	ErrValue         ErrorKind = "VALUE"
	ErrNotFound      ErrorKind = "NOT_FOUND"
)

// VendorError is a classified failure from a connected system.
type VendorError struct {
	Kind       ErrorKind
	Status     int
	RetryAfter time.Duration
	Message    string
}

func (e *VendorError) Error() string {
	return fmt.Sprintf("%s (status %d): %s", e.Kind, e.Status, e.Message)
}
