package slacksrc

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/slack-go/slack"

	"github.com/peter-trerotola/monitaurus/internal/source"
)

// kind is how a Slack failure should be treated.
type kind int

const (
	// kindOther is every failure that waiting might fix: a network error,
	// a 5xx, an unrecognised Slack error code.
	kindOther kind = iota
	// kindAuth is a refused credential, which is worth one re-resolution
	// and is fatal after that.
	kindAuth
	// kindChannel is a channel that cannot be read: it does not exist, the
	// bot is not in it, or it is archived.
	kindChannel
	// kindRate is an exhausted rate limit, which is retryable and carries
	// Slack's own Retry-After in its message.
	kindRate
	// kindRequest is a request Slack will refuse however often it is sent:
	// a missing scope, a malformed argument.
	kindRequest
)

// authCodes are the Slack error codes that mean the token was refused.
var authCodes = map[string]bool{
	"invalid_auth":     true,
	"not_authed":       true,
	"account_inactive": true,
	"token_revoked":    true,
	"token_expired":    true,
}

// channelCodes are the Slack error codes that mean the conversation cannot be
// read as configured.
var channelCodes = map[string]bool{
	"channel_not_found": true,
	"not_in_channel":    true,
	"is_archived":       true,
}

// requestCodes are the Slack error codes that mean the request itself is
// wrong, so repeating it cannot help.
var requestCodes = map[string]bool{
	"missing_scope":                         true,
	"not_allowed_token_type":                true,
	"invalid_arguments":                     true,
	"invalid_arg_name":                      true,
	"thread_not_found":                      true,
	"method_not_supported_for_channel_type": true,
}

// classify reads a Slack failure.
//
// slack-go surfaces an API error as the bare error string Slack sent, so the
// code is matched against the error text rather than against a typed value;
// the one exception is the rate limit, which has a type because it carries a
// duration.
func classify(err error) kind {
	if err == nil {
		return kindOther
	}
	var rle *slack.RateLimitedError
	if errors.As(err, &rle) {
		return kindRate
	}
	code := strings.ToLower(strings.TrimSpace(err.Error()))
	switch {
	case containsCode(code, authCodes):
		return kindAuth
	case containsCode(code, channelCodes):
		return kindChannel
	case containsCode(code, requestCodes):
		return kindRequest
	case strings.Contains(code, "ratelimited") || strings.Contains(code, "rate_limited") ||
		strings.Contains(code, "rate limit") || strings.Contains(code, "too many requests"):
		return kindRate
	default:
		return kindOther
	}
}

// containsCode reports whether an error message names one of the codes. Slack
// sends the code alone, but it may arrive wrapped, so a substring match is used
// rather than equality.
func containsCode(msg string, codes map[string]bool) bool {
	for code := range codes {
		if msg == code || strings.Contains(msg, code) {
			return true
		}
	}
	return false
}

// wrap turns a Slack failure into the error the engine should see: fatal for
// anything no amount of waiting fixes, plain for everything else.
//
// A credential error reaching here has already had its one re-resolution, so it
// is fatal by the time it is wrapped.
func (s *Source) wrap(what string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	switch classify(err) {
	case kindAuth:
		return source.Fatal(fmt.Errorf("slacksrc: %s: slack refused the bot token: %w", what, err))
	case kindChannel:
		return source.Fatal(fmt.Errorf(
			"slacksrc: %s: slack cannot read this conversation (%w); invite the bot to the channel (/invite @yourbot) and check the name", what, err))
	case kindRequest:
		return source.Fatal(fmt.Errorf("slacksrc: %s: slack rejected the request: %w", what, err))
	case kindRate:
		return fmt.Errorf("slacksrc: %s: rate limited by slack%s: %w", what, retryHint(err), err)
	default:
		return fmt.Errorf("slacksrc: %s: %w", what, err)
	}
}

// retryHint reports what Slack said about when to come back, so the message
// carries the advice even though this package never sleeps on it.
func retryHint(err error) string {
	var rle *slack.RateLimitedError
	if errors.As(err, &rle) && rle.RetryAfter > 0 {
		return "; retry after " + rle.RetryAfter.String()
	}
	return ""
}
