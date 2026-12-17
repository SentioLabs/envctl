package resolve

import (
	"context"
	"errors"
	"fmt"

	envctlerrors "github.com/sentiolabs/envctl/internal/errors"
)

// Sentinel errors. Secret returns an *Error that matches at most one of them
// under errors.Is.
var (
	// ErrInvalidRef means the Ref is malformed or names an unknown backend.
	ErrInvalidRef = errors.New("invalid secret reference")
	// ErrNotFound means the secret, item or vault doesn't exist.
	ErrNotFound = errors.New("secret not found")
	// ErrKeyNotFound means the secret exists but has no such key or field.
	ErrKeyNotFound = errors.New("key not found in secret")
	// ErrKeyRequired means a 1Password Ref names a whole item and no field.
	ErrKeyRequired = errors.New("1Password reference needs a field")
	// ErrNotSignedIn means credentials are missing or expired, such as an
	// expired AWS SSO session or a locked 1Password app.
	ErrNotSignedIn = errors.New("not signed in")
	// ErrAccessDenied means the credentials work but may not read the secret.
	ErrAccessDenied = errors.New("access denied")
	// ErrBackendUnavailable means the backend's tooling is missing, such as
	// the op CLI not being on PATH.
	ErrBackendUnavailable = errors.New("backend unavailable")
)

// Error is the error type Secret returns.
type Error struct {
	// Ref is the reference that failed.
	Ref Ref
	// Kind is one of the sentinel errors, or nil when the failure fits none
	// of them (a network error, or a canceled context).
	Kind error
	// Err is the underlying cause.
	Err error
}

func (e *Error) Error() string {
	return fmt.Sprintf("resolve %s: %v", e.Ref, e.Err)
}

// Unwrap exposes both Kind and Err to errors.Is and errors.As.
func (e *Error) Unwrap() []error {
	if e.Kind == nil {
		return []error{e.Err}
	}
	return []error{e.Kind, e.Err}
}

// newError wraps err in an *Error with its Kind set.
func newError(ref Ref, err error) *Error {
	return &Error{Ref: ref, Kind: kindOf(err), Err: err}
}

// kindOf maps an error from envctl's backends to a sentinel.
func kindOf(err error) error {
	for _, sentinel := range []error{ErrInvalidRef, ErrKeyRequired} {
		if errors.Is(err, sentinel) {
			return sentinel
		}
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return nil
	}

	switch {
	case isType[*envctlerrors.SecretNotFoundError](err):
		return ErrNotFound
	case isType[*envctlerrors.KeyNotFoundError](err):
		return ErrKeyNotFound
	case isType[*envctlerrors.CredentialsError](err):
		return ErrNotSignedIn
	case isType[*envctlerrors.AccessDeniedError](err):
		return ErrAccessDenied
	case isType[*envctlerrors.BackendUnavailableError](err):
		return ErrBackendUnavailable
	}
	return nil
}

func isType[T error](err error) bool {
	_, ok := errors.AsType[T](err)
	return ok
}
