package crashctl

import (
	"errors"
	"fmt"
)

// Stable error codes emitted in the envelope's error.code field.
const (
	// CodeUsage: bad or missing flags (exit 2).
	CodeUsage = "usage-error"
	// CodeNotFound: the app, issue or event does not exist (exit 3).
	CodeNotFound = "not-found"
	// CodeMissingCredentials: no Google credentials could be found.
	CodeMissingCredentials = "MISSING_CREDENTIALS"
	// CodeAuthFailed: credentials were found but Google rejected them.
	CodeAuthFailed = "AUTH_FAILED"
	// CodeHumanActionRequired: access exists in principle but a person must
	// grant a role, enable an API or register the app (see suggestion).
	CodeHumanActionRequired = "HUMAN_ACTION_REQUIRED"
	// CodeUnsupportedFirebaseCLI: the firebase-tools `crashlytics:issues:*`
	// commands crashctl used before 0.2 do not exist (firebase-tools 13+).
	// crashctl no longer calls them; diag reports this code for the CLI check.
	CodeUnsupportedFirebaseCLI = "UNSUPPORTED_FIREBASE_CLI"
	// CodeUnknownApp: --app is neither a Firebase App ID nor a registered alias.
	CodeUnknownApp = "UNKNOWN_APP"
	// CodeAPIError: the Crashlytics API returned an unexpected error.
	CodeAPIError = "CRASHLYTICS_API_ERROR"
)

// CodedError carries a stable code, a message and a concrete next step.
type CodedError struct {
	Code       string
	Message    string
	Suggestion string
}

func (e *CodedError) Error() string { return fmt.Sprintf("%s: %s", e.Code, e.Message) }

// AsCoded returns err as a *CodedError, wrapping unknown errors with fallback.
func AsCoded(err error, fallback, suggestion string) *CodedError {
	var ce *CodedError
	if errors.As(err, &ce) {
		return ce
	}
	return &CodedError{Code: fallback, Message: err.Error(), Suggestion: suggestion}
}

// FailFromError builds a failure envelope from any error.
func FailFromError(err error, fallback, suggestion string) Envelope {
	ce := AsCoded(err, fallback, suggestion)
	return NewFail(ce.Code, ce.Message, ce.Suggestion)
}

// ExitCodeFor maps an envelope to the documented process exit code:
// 0 pass, 2 usage, 3 not found, 1 everything else.
func ExitCodeFor(e Envelope) int {
	if e.Verdict == "pass" {
		return 0
	}
	if e.Error != nil {
		switch e.Error.Code {
		case CodeNotFound, CodeUnknownApp:
			return 3
		case CodeUsage:
			return 2
		}
	}
	return 1
}
