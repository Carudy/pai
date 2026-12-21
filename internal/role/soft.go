package role

import (
	"context"
	"errors"
	"io"
	"net"

	"github.com/Carudy/pai/internal/chat"
	"github.com/Carudy/pai/internal/provider"
)

// isSoftError reports whether a failed activation is the model or its transport
// misbehaving rather than a configuration or state problem a person must fix. A
// resident service retries a soft failure on its own timer: the provider returned
// a reply that could not be parsed, stalled, rate-limited, or the network dropped.
// A hard error (unknown role, bad config, a cancelled run) stops the activation.
func isSoftError(err error) bool {
	if err == nil {
		return false
	}
	// An explicit cancellation is the operator's, never retried.
	if errors.Is(err, context.Canceled) {
		return false
	}
	// The model's reply was not a usable action after the format retries.
	if errors.Is(err, chat.ErrModelReplyInvalid) || errors.Is(err, chat.ErrMissingReason) {
		return true
	}
	// The stream went silent; the request may simply be sent again.
	if errors.Is(err, provider.ErrStalled) {
		return true
	}
	// A provider HTTP error is soft only when the status says "try later".
	var he *provider.HTTPError
	if errors.As(err, &he) {
		return he.Status == 429 || he.Status >= 500
	}
	// Network failures and timeouts: the transport, not the configuration.
	var ne net.Error
	if errors.As(err, &ne) {
		return true
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	return false
}
