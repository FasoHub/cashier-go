package cashier

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestInfo(t *testing.T) {
	info := Info()
	if info.Name != "cashier-go" || info.PHPReference != "laravel/cashier" || info.Target != "laravel-go" || info.Version == "" {
		t.Fatalf("unexpected Info(): %+v", info)
	}
}

func TestSubscriptionLifecycleAndStates(t *testing.T) {
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	store := NewMemoryStore()
	provider := NewMockProvider(clock)
	mgr, err := NewManager(store, provider, WithClock(clock))
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}

	ctx := context.Background()
	user := Billable{Type: "User", ID: "42", Email: "ada@fasohub.dev", Name: "Ada"}

	// 1. Subscribe with 14-day trial
	sub, err := mgr.Subscribe(ctx, user, "price_starter", WithTrialDays(14), WithQuantity(3), WithCoupon("LAUNCH20"))
	if err != nil {
		t.Fatalf("Subscribe failed: %v", err)
	}
	if !sub.OnTrial(now) || !sub.Valid(now) || sub.Recurring(now) || !sub.HasPrice("price_starter") {
		t.Fatalf("unexpected trialing state: %+v", sub)
	}

	subscribed, err := mgr.Subscribed(ctx, user, DefaultSubscriptionType, "price_starter")
	if err != nil || !subscribed {
		t.Fatalf("expected user subscribed to price_starter, got %v (err=%v)", subscribed, err)
	}

	// 2. Advance past trial -> recurring active
	now = now.Add(15 * 24 * time.Hour)
	sub.Status = StatusActive
	if err := store.UpdateSubscription(ctx, sub); err != nil {
		t.Fatalf("UpdateSubscription failed: %v", err)
	}
	if sub.OnTrial(now) || !sub.Recurring(now) || !sub.Active(now) {
		t.Fatalf("expected recurring active subscription after trial")
	}

	// 3. Swap plan
	swapped, err := mgr.Swap(ctx, user, DefaultSubscriptionType, "price_pro", 5)
	if err != nil {
		t.Fatalf("Swap failed: %v", err)
	}
	if swapped.PriceID != "price_pro" || swapped.Quantity != 5 {
		t.Fatalf("unexpected swapped sub: %+v", swapped)
	}

	// 4. Cancel at period end (enters grace period)
	canceled, err := mgr.Cancel(ctx, user, DefaultSubscriptionType, false)
	if err != nil {
		t.Fatalf("Cancel failed: %v", err)
	}
	if !canceled.Canceled() || !canceled.OnGracePeriod(now) || canceled.Ended(now) || !canceled.Valid(now) {
		t.Fatalf("expected valid grace period after soft cancel: %+v", canceled)
	}

	// 5. Resume while on grace period
	resumed, err := mgr.Resume(ctx, user, DefaultSubscriptionType)
	if err != nil {
		t.Fatalf("Resume failed: %v", err)
	}
	if resumed.Canceled() || !resumed.Recurring(now) {
		t.Fatalf("expected resumed recurring subscription: %+v", resumed)
	}

	// Resume when NOT on grace period must fail with ErrInvalidState
	if _, err := mgr.Resume(ctx, user, DefaultSubscriptionType); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("expected ErrInvalidState when resuming active sub, got %v", err)
	}

	// 6. Cancel immediately -> ended & not valid
	ended, err := mgr.Cancel(ctx, user, DefaultSubscriptionType, true)
	if err != nil {
		t.Fatalf("immediate Cancel failed: %v", err)
	}
	if !ended.Ended(now) || ended.Valid(now) {
		t.Fatalf("expected ended invalid subscription: %+v", ended)
	}

	subscribed, err = mgr.Subscribed(ctx, user, DefaultSubscriptionType, "")
	if err != nil || subscribed {
		t.Fatalf("expected Subscribed=false after immediate cancel, got %v (err=%v)", subscribed, err)
	}
}

func TestCheckoutPortalAndInvoices(t *testing.T) {
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	mgr, err := NewManager(NewMemoryStore(), NewMockProvider(func() time.Time { return now }))
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}

	ctx := context.Background()
	user := Billable{Type: "User", ID: "7", ProviderCustomerID: "cus_fixed_7"}
	if _, err := mgr.Subscribe(ctx, user, "price_pro", WithQuantity(2)); err != nil {
		t.Fatalf("Subscribe failed: %v", err)
	}

	invoices, err := mgr.Invoices(ctx, "cus_fixed_7")
	if err != nil || len(invoices) != 1 || invoices[0].Total != 3800 {
		t.Fatalf("unexpected invoices: %+v (err=%v)", invoices, err)
	}

	cs, err := mgr.Checkout(ctx, CheckoutRequest{
		CustomerID: "cus_fixed_7",
		PriceID:    "price_pro",
		SuccessURL: "https://app.fasohub.dev/success",
		CancelURL:  "https://app.fasohub.dev/cancel",
	})
	if err != nil || cs.URL == "" {
		t.Fatalf("Checkout failed: %+v (err=%v)", cs, err)
	}

	portal, err := mgr.BillingPortal(ctx, "cus_fixed_7", "https://app.fasohub.dev/billing")
	if err != nil || portal.URL == "" {
		t.Fatalf("BillingPortal failed: %+v (err=%v)", portal, err)
	}
}

func TestConcurrentSubscriptionsAndWebhooks(t *testing.T) {
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	mgr, err := NewManager(
		NewMemoryStore(),
		NewMockProvider(func() time.Time { return now }),
		WithWebhookSecret("whsec_concurrent_test"),
		WithClock(func() time.Time { return now }),
	)
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}

	ctx := context.Background()
	var wg sync.WaitGroup
	errCh := make(chan error, 16)

	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			user := Billable{Type: "User", ID: fmt.Sprintf("u-%d", idx)}
			if _, err := mgr.Subscribe(ctx, user, "price_pro", WithSubscriptionType("pro")); err != nil {
				errCh <- err
				return
			}
			ok, err := mgr.Subscribed(ctx, user, "pro", "price_pro")
			if err != nil || !ok {
				errCh <- fmt.Errorf("expected subscribed for u-%d", idx)
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent error: %v", err)
	}
}

func BenchmarkVerifyWebhookSignature(b *testing.B) {
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	payload := []byte(`{"id":"evt_bench","type":"customer.subscription.updated","data":{"object":{"id":"sub_1","status":"active"}}}`)
	secret := "whsec_benchmark_secret"
	header := ComputeWebhookSignature(payload, secret, now)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := VerifyWebhookSignature(payload, header, secret, DefaultWebhookTolerance, now); err != nil {
			b.Fatal(err)
		}
	}
}
