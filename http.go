package cashier

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

// MaxWebhookBodyBytes limits incoming webhook payloads to 1 MiB to prevent memory exhaustion DoS.
const MaxWebhookBodyBytes int64 = 1 << 20

// BillableResolver resolves the current authenticated Billable from an HTTP request.
type BillableResolver func(r *http.Request) (Billable, bool)

// WebhookHandler returns a net/http.Handler that reads a bounded request body,
// verifies the Stripe-Signature header in constant time, enforces idempotency,
// syncs local subscription state, and returns 200 OK on success or duplicate events.
func (m *Manager) WebhookHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"message": "method not allowed"})
			return
		}

		r.Body = http.MaxBytesReader(w, r.Body, MaxWebhookBodyBytes)
		payload, err := io.ReadAll(r.Body)
		if err != nil {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"message": "payload too large"})
			return
		}

		sigHeader := r.Header.Get("Stripe-Signature")
		evt, duplicate, err := m.ProcessWebhook(r.Context(), payload, sigHeader)
		if err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, ErrInvalidSignature) || errors.Is(err, ErrWebhookTimestampStale) {
				status = http.StatusUnauthorized
			}
			writeJSON(w, status, map[string]string{"message": http.StatusText(status)})
			return
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"received":  true,
			"event_id":  evt.ID,
			"duplicate": duplicate,
		})
	})
}

// RequireSubscribed returns a net/http middleware enforcing that the resolved Billable
// holds a valid subscription of subType (and optional priceID).
// Returns 401 if unauthenticated or 402 Payment Required if not subscribed.
func (m *Manager) RequireSubscribed(resolve BillableResolver, subType, priceID string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if resolve == nil {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"message": "Unauthorized"})
				return
			}
			billable, ok := resolve(r)
			if !ok {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"message": "Unauthorized"})
				return
			}
			subscribed, err := m.Subscribed(r.Context(), billable, subType, priceID)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"message": "Internal Server Error"})
				return
			}
			if !subscribed {
				writeJSON(w, http.StatusPaymentRequired, map[string]string{"message": "Active subscription required"})
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
