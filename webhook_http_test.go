package cashier

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestWebhookSignatureVerification(t *testing.T) {
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	payload := []byte(`{"id":"evt_1","type":"invoice.paid","data":{}}`)
	secret := "whsec_test_secret"
	validHeader := ComputeWebhookSignature(payload, secret, now)

	t.Run("valid signature succeeds", func(t *testing.T) {
		evt, err := ConstructWebhookEvent(payload, validHeader, secret, DefaultWebhookTolerance, now)
		if err != nil {
			t.Fatalf("expected valid webhook, got %v", err)
		}
		if evt.ID != "evt_1" || evt.Type != "invoice.paid" {
			t.Fatalf("unexpected event: %+v", evt)
		}
	})

	t.Run("tampered payload fails", func(t *testing.T) {
		tampered := []byte(`{"id":"evt_1","type":"invoice.paid","data":{"tampered":true}}`)
		if _, err := VerifyWebhookSignature(tampered, validHeader, secret, DefaultWebhookTolerance, now); !errors.Is(err, ErrInvalidSignature) {
			t.Fatalf("expected ErrInvalidSignature, got %v", err)
		}
	})

	t.Run("stale timestamp rejected against replay", func(t *testing.T) {
		oldHeader := ComputeWebhookSignature(payload, secret, now.Add(-10*time.Minute))
		if _, err := VerifyWebhookSignature(payload, oldHeader, secret, DefaultWebhookTolerance, now); !errors.Is(err, ErrWebhookTimestampStale) {
			t.Fatalf("expected ErrWebhookTimestampStale, got %v", err)
		}
	})

	t.Run("wrong secret rejected", func(t *testing.T) {
		if _, err := VerifyWebhookSignature(payload, validHeader, "whsec_wrong", DefaultWebhookTolerance, now); !errors.Is(err, ErrInvalidSignature) {
			t.Fatalf("expected ErrInvalidSignature, got %v", err)
		}
	})
}

func TestWebhookHTTPHandlerSyncAndIdempotency(t *testing.T) {
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	secret := "whsec_handler_secret"

	store := NewMemoryStore()
	mgr, err := NewManager(
		store,
		NewMockProvider(clock),
		WithWebhookSecret(secret),
		WithClock(clock),
	)
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}

	user := Billable{Type: "User", ID: "99"}
	sub, err := mgr.Subscribe(context.Background(), user, "price_basic")
	if err != nil {
		t.Fatalf("Subscribe failed: %v", err)
	}

	var hookCalls atomic.Int32
	mgr.OnWebhook("customer.subscription.updated", func(_ context.Context, _ *WebhookEvent) error {
		hookCalls.Add(1)
		return nil
	})

	payload := []byte(fmt.Sprintf(
		`{"id":"evt_sync_1","type":"customer.subscription.updated","data":{"object":{"id":%q,"status":"past_due","price_id":"price_enterprise","quantity":10}}}`,
		sub.ProviderID,
	))
	sig := ComputeWebhookSignature(payload, secret, now)

	// 1. First delivery syncs local subscription and invokes hook once
	req := httptest.NewRequest(http.MethodPost, "/webhooks/stripe", bytes.NewReader(payload))
	req.Header.Set("Stripe-Signature", sig)
	rec := httptest.NewRecorder()
	mgr.WebhookHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}

	updated, err := mgr.Subscription(context.Background(), user, DefaultSubscriptionType)
	if err != nil {
		t.Fatalf("Subscription lookup failed: %v", err)
	}
	if !updated.PastDue() || updated.PriceID != "price_enterprise" || updated.Quantity != 10 {
		t.Fatalf("webhook did not sync subscription: %+v", updated)
	}

	// 2. Duplicate delivery returns 200 idempotently WITHOUT re-invoking hook
	req2 := httptest.NewRequest(http.MethodPost, "/webhooks/stripe", bytes.NewReader(payload))
	req2.Header.Set("Stripe-Signature", sig)
	rec2 := httptest.NewRecorder()
	mgr.WebhookHandler().ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK || !strings.Contains(rec2.Body.String(), `"duplicate":true`) {
		t.Fatalf("expected 200 duplicate response, got %d (%s)", rec2.Code, rec2.Body.String())
	}
	if hookCalls.Load() != 1 {
		t.Fatalf("expected hook called once (idempotent), got %d", hookCalls.Load())
	}

	// 3. Invalid signature returns 401
	req3 := httptest.NewRequest(http.MethodPost, "/webhooks/stripe", bytes.NewReader(payload))
	req3.Header.Set("Stripe-Signature", "t=123,v1=bad")
	rec3 := httptest.NewRecorder()
	mgr.WebhookHandler().ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for bad signature, got %d", rec3.Code)
	}

	// 4. Non-POST returns 405
	req4 := httptest.NewRequest(http.MethodGet, "/webhooks/stripe", nil)
	rec4 := httptest.NewRecorder()
	mgr.WebhookHandler().ServeHTTP(rec4, req4)
	if rec4.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for GET, got %d", rec4.Code)
	}

	// 5. Subscription deleted webhook marks subscription canceled & ended
	delPayload := []byte(fmt.Sprintf(
		`{"id":"evt_del_1","type":"customer.subscription.deleted","data":{"object":{"id":%q,"status":"canceled"}}}`,
		sub.ProviderID,
	))
	delReq := httptest.NewRequest(http.MethodPost, "/webhooks/stripe", bytes.NewReader(delPayload))
	delReq.Header.Set("Stripe-Signature", ComputeWebhookSignature(delPayload, secret, now))
	delRec := httptest.NewRecorder()
	mgr.WebhookHandler().ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on delete webhook, got %d", delRec.Code)
	}
	afterDel, _ := mgr.Subscription(context.Background(), user, DefaultSubscriptionType)
	if !afterDel.Ended(now) {
		t.Fatalf("expected subscription ended after deletion webhook: %+v", afterDel)
	}
}

func TestRequireSubscribedMiddleware(t *testing.T) {
	mgr, err := NewManager(NewMemoryStore(), NewMockProvider(nil))
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}

	activeUser := Billable{Type: "User", ID: "paid-1"}
	freeUser := Billable{Type: "User", ID: "free-1"}
	if _, err := mgr.Subscribe(context.Background(), activeUser, "price_pro"); err != nil {
		t.Fatalf("Subscribe failed: %v", err)
	}

	protected := func(user *Billable) http.Handler {
		mw := mgr.RequireSubscribed(func(_ *http.Request) (Billable, bool) {
			if user == nil {
				return Billable{}, false
			}
			return *user, true
		}, DefaultSubscriptionType, "price_pro")
		return mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
	}

	// Unauthenticated -> 401
	rec := httptest.NewRecorder()
	protected(nil).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/pro", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec.Code)
	}

	// Free user -> 402 Payment Required
	rec2 := httptest.NewRecorder()
	protected(&freeUser).ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/pro", nil))
	if rec2.Code != http.StatusPaymentRequired {
		t.Fatalf("expected 402, got %d", rec2.Code)
	}

	// Subscribed user -> 200 OK
	rec3 := httptest.NewRecorder()
	protected(&activeUser).ServeHTTP(rec3, httptest.NewRequest(http.MethodGet, "/pro", nil))
	if rec3.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec3.Code)
	}
}
