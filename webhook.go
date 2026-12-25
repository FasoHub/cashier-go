package cashier

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// DefaultWebhookTolerance is the maximum allowed clock skew / replay window (5 minutes).
const DefaultWebhookTolerance = 5 * time.Minute

// WebhookEvent represents a verified, parsed billing provider webhook event.
type WebhookEvent struct {
	ID        string          `json:"id"`
	Type      string          `json:"type"`
	Created   int64           `json:"created"`
	Data      json.RawMessage `json:"data"`
	RawBody   []byte          `json:"-"`
	Timestamp time.Time       `json:"-"`
}

// ComputeWebhookSignature produces a Stripe-compatible "t=<unix>,v1=<hmac_sha256_hex>" header.
func ComputeWebhookSignature(payload []byte, secret string, timestamp time.Time) string {
	ts := strconv.FormatInt(timestamp.Unix(), 10)
	sig := computeHMACSHA256Hex(ts, payload, secret)
	return fmt.Sprintf("t=%s,v1=%s", ts, sig)
}

func computeHMACSHA256Hex(timestamp string, payload []byte, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp))
	mac.Write([]byte("."))
	mac.Write(payload)
	return hex.EncodeToString(mac.Sum(nil))
}

// VerifyWebhookSignature verifies a Stripe-compatible signature header against payload and secret,
// enforcing constant-time digest comparison and replay-window tolerance around `now`.
// If tolerance <= 0, timestamp freshness check is skipped.
func VerifyWebhookSignature(payload []byte, sigHeader, secret string, tolerance time.Duration, now time.Time) (time.Time, error) {
	if secret == "" || sigHeader == "" {
		return time.Time{}, ErrInvalidSignature
	}

	var (
		tsStr      string
		signatures []string
	)
	for _, part := range strings.Split(sigHeader, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch k {
		case "t":
			tsStr = v
		case "v1":
			if v != "" {
				signatures = append(signatures, v)
			}
		}
	}

	if tsStr == "" || len(signatures) == 0 {
		return time.Time{}, ErrInvalidSignature
	}

	tsUnix, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil || tsUnix <= 0 {
		return time.Time{}, ErrInvalidSignature
	}

	eventTime := time.Unix(tsUnix, 0).UTC()
	if tolerance > 0 {
		diff := now.UTC().Sub(eventTime)
		if diff < 0 {
			diff = -diff
		}
		if diff > tolerance {
			return time.Time{}, ErrWebhookTimestampStale
		}
	}

	expected := computeHMACSHA256Hex(tsStr, payload, secret)
	expectedBytes := []byte(expected)

	for _, candidate := range signatures {
		if len(candidate) == len(expected) &&
			subtle.ConstantTimeCompare([]byte(candidate), expectedBytes) == 1 {
			return eventTime, nil
		}
	}

	return time.Time{}, ErrInvalidSignature
}

// ConstructWebhookEvent verifies the HMAC signature and unmarshals the JSON event payload.
func ConstructWebhookEvent(payload []byte, sigHeader, secret string, tolerance time.Duration, now time.Time) (*WebhookEvent, error) {
	eventTime, err := VerifyWebhookSignature(payload, sigHeader, secret, tolerance, now)
	if err != nil {
		return nil, err
	}

	var evt WebhookEvent
	if err := json.Unmarshal(payload, &evt); err != nil {
		return nil, fmt.Errorf("%w: invalid webhook JSON payload: %v", ErrInvalidInput, err)
	}
	if strings.TrimSpace(evt.ID) == "" || strings.TrimSpace(evt.Type) == "" {
		return nil, fmt.Errorf("%w: webhook event missing id or type", ErrInvalidInput)
	}
	evt.RawBody = append([]byte(nil), payload...)
	evt.Timestamp = eventTime
	return &evt, nil
}
