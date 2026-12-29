package connectors

import "errors"

const ActionVersion = "1"

type AuthorizationAttempt struct{ ID, URL string }

type AuthorizationEnded string

func (s AuthorizationEnded) Error() string { return string(s) }

// A protocol refusal or failure before submission confirms that no action was sent.
type Rejected struct{ Cause error }

func (e Rejected) Error() string { return e.Cause.Error() }

var ErrRevocationPending = errors.New("Disabled on this device. Provider revocation needs to be retried.")
