package cashier

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// WebhookHandlerFunc handles a verified, deduplicated webhook event.
type WebhookHandlerFunc func(ctx context.Context, event *WebhookEvent) error

// SubscribeOption customizes subscription creation.
type SubscribeOption func(*subscribeConfig)

type subscribeConfig struct {
	subType   string
	quantity  int64
	trialDays int
	couponID  string
	metadata  map[string]string
}

// WithSubscriptionType sets the subscription name (defaults to "default").
func WithSubscriptionType(subType string) SubscribeOption {
	return func(c *subscribeConfig) {
		if strings.TrimSpace(subType) != "" {
			c.subType = strings.TrimSpace(subType)
		}
	}
}

// WithQuantity sets the seat/unit quantity for the subscription (must be >= 1).
func WithQuantity(qty int64) SubscribeOption {
	return func(c *subscribeConfig) {
		if qty > 0 {
			c.quantity = qty
		}
	}
}

// WithTrialDays sets a trial period in days on the new subscription.
func WithTrialDays(days int) SubscribeOption {
	return func(c *subscribeConfig) {
		if days > 0 {
			c.trialDays = days
		}
	}
}

// WithCoupon applies a promotion/coupon identifier to the new subscription.
func WithCoupon(couponID string) SubscribeOption {
	return func(c *subscribeConfig) {
		c.couponID = strings.TrimSpace(couponID)
	}
}

// ManagerOption configures a Cashier Manager.
type ManagerOption func(*Manager)

// WithWebhookSecret sets the signing secret used to verify incoming webhooks.
func WithWebhookSecret(secret string) ManagerOption {
	return func(m *Manager) {
		m.webhookSecret = secret
	}
}

// WithWebhookTolerance configures the webhook anti-replay timestamp window (default 5 min).
func WithWebhookTolerance(d time.Duration) ManagerOption {
	return func(m *Manager) {
		m.webhookTolerance = d
	}
}

// WithClock overrides the time source (useful for deterministic tests).
func WithClock(clock func() time.Time) ManagerOption {
	return func(m *Manager) {
		if clock != nil {
			m.clock = clock
		}
	}
}

// Manager coordinates billing provider operations, local subscription synchronization,
// webhook verification/idempotency, and entitlement checks.
type Manager struct {
	store            BillingStore
	provider         BillingProvider
	webhookSecret    string
	webhookTolerance time.Duration
	clock            func() time.Time

	hooksMu sync.RWMutex
	hooks   map[string][]WebhookHandlerFunc
}

// NewManager creates a Cashier Manager backed by store and provider.
func NewManager(store BillingStore, provider BillingProvider, opts ...ManagerOption) (*Manager, error) {
	if store == nil {
		return nil, fmt.Errorf("%w: BillingStore must not be nil", ErrInvalidInput)
	}
	if provider == nil {
		return nil, fmt.Errorf("%w: BillingProvider must not be nil", ErrInvalidInput)
	}
	m := &Manager{
		store:            store,
		provider:         provider,
		webhookTolerance: DefaultWebhookTolerance,
		clock:            func() time.Time { return time.Now().UTC() },
		hooks:            make(map[string][]WebhookHandlerFunc),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	return m, nil
}

// OnWebhook registers a custom listener invoked whenever a verified event of eventType arrives.
func (m *Manager) OnWebhook(eventType string, fn WebhookHandlerFunc) {
	if eventType == "" || fn == nil {
		return
	}
	m.hooksMu.Lock()
	defer m.hooksMu.Unlock()
	m.hooks[eventType] = append(m.hooks[eventType], fn)
}

// Subscribe creates a new subscription with the provider and persists it locally.
func (m *Manager) Subscribe(ctx context.Context, billable Billable, priceID string, opts ...SubscribeOption) (*Subscription, error) {
	if err := billable.Validate(); err != nil {
		return nil, err
	}
	priceID = strings.TrimSpace(priceID)
	if priceID == "" {
		return nil, fmt.Errorf("%w: priceID must not be empty", ErrInvalidInput)
	}

	cfg := subscribeConfig{
		subType:  DefaultSubscriptionType,
		quantity: 1,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	customerID := billable.ProviderCustomerID
	if customerID == "" {
		var err error
		customerID, err = m.provider.CreateCustomer(ctx, billable)
		if err != nil {
			return nil, fmt.Errorf("%w: create customer: %v", ErrProvider, err)
		}
	}

	provSub, err := m.provider.CreateSubscription(ctx, CreateSubscriptionRequest{
		CustomerID: customerID,
		PriceID:    priceID,
		Quantity:   cfg.quantity,
		TrialDays:  cfg.trialDays,
		CouponID:   cfg.couponID,
		Metadata:   cfg.metadata,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: create subscription: %v", ErrProvider, err)
	}

	now := m.clock().UTC()
	record := &Subscription{
		BillableType: billable.Type,
		BillableID:   billable.ID,
		Type:         cfg.subType,
		ProviderID:   provSub.ProviderID,
		Status:       provSub.Status,
		PriceID:      provSub.PriceID,
		Quantity:     provSub.Quantity,
		TrialEndsAt:  provSub.TrialEndsAt,
		EndsAt:       provSub.EndsAt,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	return m.store.CreateSubscription(ctx, record)
}

// Swap changes the plan/price (and optionally quantity) of an existing subscription.
func (m *Manager) Swap(ctx context.Context, billable Billable, subType, newPriceID string, quantity int64) (*Subscription, error) {
	sub, err := m.Subscription(ctx, billable, subType)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(newPriceID) == "" {
		return nil, fmt.Errorf("%w: newPriceID must not be empty", ErrInvalidInput)
	}
	provSub, err := m.provider.SwapSubscription(ctx, sub.ProviderID, newPriceID, quantity)
	if err != nil {
		return nil, fmt.Errorf("%w: swap subscription: %v", ErrProvider, err)
	}
	sub.Status = provSub.Status
	sub.PriceID = provSub.PriceID
	sub.Quantity = provSub.Quantity
	sub.UpdatedAt = m.clock().UTC()
	if err := m.store.UpdateSubscription(ctx, sub); err != nil {
		return nil, err
	}
	return sub, nil
}

// Cancel cancels a subscription at period end (grace period) or immediately.
func (m *Manager) Cancel(ctx context.Context, billable Billable, subType string, immediately bool) (*Subscription, error) {
	sub, err := m.Subscription(ctx, billable, subType)
	if err != nil {
		return nil, err
	}
	provSub, err := m.provider.CancelSubscription(ctx, sub.ProviderID, immediately)
	if err != nil {
		return nil, fmt.Errorf("%w: cancel subscription: %v", ErrProvider, err)
	}
	sub.Status = provSub.Status
	sub.EndsAt = provSub.EndsAt
	sub.UpdatedAt = m.clock().UTC()
	if err := m.store.UpdateSubscription(ctx, sub); err != nil {
		return nil, err
	}
	return sub, nil
}

// Resume reactivates a canceled subscription that is still inside its grace period.
func (m *Manager) Resume(ctx context.Context, billable Billable, subType string) (*Subscription, error) {
	sub, err := m.Subscription(ctx, billable, subType)
	if err != nil {
		return nil, err
	}
	if !sub.OnGracePeriod(m.clock().UTC()) {
		return nil, ErrInvalidState
	}
	provSub, err := m.provider.ResumeSubscription(ctx, sub.ProviderID)
	if err != nil {
		return nil, fmt.Errorf("%w: resume subscription: %v", ErrProvider, err)
	}
	sub.Status = provSub.Status
	sub.EndsAt = provSub.EndsAt
	sub.UpdatedAt = m.clock().UTC()
	if err := m.store.UpdateSubscription(ctx, sub); err != nil {
		return nil, err
	}
	return sub, nil
}

// Subscription returns the latest subscription of subType (defaults to "default") for billable.
func (m *Manager) Subscription(ctx context.Context, billable Billable, subType string) (*Subscription, error) {
	if err := billable.Validate(); err != nil {
		return nil, err
	}
	if subType == "" {
		subType = DefaultSubscriptionType
	}
	return m.store.FindSubscriptionByBillable(ctx, billable, subType)
}

// Subscribed reports whether billable currently holds a valid subscription of subType.
// If priceID is non-empty, also checks that the subscription matches priceID.
func (m *Manager) Subscribed(ctx context.Context, billable Billable, subType, priceID string) (bool, error) {
	sub, err := m.Subscription(ctx, billable, subType)
	if errors.Is(err, ErrSubscriptionNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !sub.Valid(m.clock().UTC()) {
		return false, nil
	}
	if priceID != "" && !sub.HasPrice(priceID) {
		return false, nil
	}
	return true, nil
}

// Invoices returns all provider invoices for a customer ID.
func (m *Manager) Invoices(ctx context.Context, customerID string) ([]Invoice, error) {
	if strings.TrimSpace(customerID) == "" {
		return nil, fmt.Errorf("%w: customerID must not be empty", ErrInvalidInput)
	}
	return m.provider.ListInvoices(ctx, customerID)
}

// Checkout creates a hosted checkout session via the billing provider.
func (m *Manager) Checkout(ctx context.Context, req CheckoutRequest) (*CheckoutSession, error) {
	if strings.TrimSpace(req.PriceID) == "" || strings.TrimSpace(req.SuccessURL) == "" || strings.TrimSpace(req.CancelURL) == "" {
		return nil, fmt.Errorf("%w: checkout requires priceID, successURL, and cancelURL", ErrInvalidInput)
	}
	if req.Quantity <= 0 {
		req.Quantity = 1
	}
	if req.Mode == "" {
		req.Mode = "subscription"
	}
	return m.provider.CreateCheckoutSession(ctx, req)
}

// BillingPortal creates a customer self-service billing portal session.
func (m *Manager) BillingPortal(ctx context.Context, customerID, returnURL string) (*BillingPortalSession, error) {
	if strings.TrimSpace(customerID) == "" || strings.TrimSpace(returnURL) == "" {
		return nil, fmt.Errorf("%w: customerID and returnURL are required", ErrInvalidInput)
	}
	return m.provider.CreateBillingPortalSession(ctx, customerID, returnURL)
}

// ProcessWebhook verifies the signature, enforces idempotency, synchronizes local subscription state,
// and dispatches registered hooks. Returns (event, duplicate, err).
func (m *Manager) ProcessWebhook(ctx context.Context, payload []byte, sigHeader string) (*WebhookEvent, bool, error) {
	now := m.clock().UTC()
	event, err := ConstructWebhookEvent(payload, sigHeader, m.webhookSecret, m.webhookTolerance, now)
	if err != nil {
		return nil, false, err
	}

	if err := m.store.RecordWebhookEvent(ctx, event.ID, event.Type, now); err != nil {
		if errors.Is(err, ErrDuplicateWebhookEvent) {
			return event, true, nil
		}
		return nil, false, err
	}

	if err := m.syncSubscriptionFromWebhook(ctx, event, now); err != nil {
		return event, false, err
	}

	m.hooksMu.RLock()
	listeners := append([]WebhookHandlerFunc(nil), m.hooks[event.Type]...)
	m.hooksMu.RUnlock()

	for _, fn := range listeners {
		if err := fn(ctx, event); err != nil {
			return event, false, err
		}
	}
	return event, false, nil
}

type webhookSubPayload struct {
	Object struct {
		ID         string `json:"id"`
		Status     string `json:"status"`
		PriceID    string `json:"price_id"`
		Quantity   int64  `json:"quantity"`
		TrialEnd   *int64 `json:"trial_end"`
		CancelAt   *int64 `json:"cancel_at"`
		CanceledAt *int64 `json:"canceled_at"`
	} `json:"object"`
}

func (m *Manager) syncSubscriptionFromWebhook(ctx context.Context, event *WebhookEvent, now time.Time) error {
	switch event.Type {
	case "customer.subscription.updated", "customer.subscription.deleted":
		var body webhookSubPayload
		if err := json.Unmarshal(event.Data, &body); err != nil || body.Object.ID == "" {
			return nil
		}
		sub, err := m.store.FindSubscriptionByProviderID(ctx, body.Object.ID)
		if errors.Is(err, ErrSubscriptionNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if body.Object.Status != "" {
			sub.Status = SubscriptionStatus(body.Object.Status)
		}
		if event.Type == "customer.subscription.deleted" {
			sub.Status = StatusCanceled
			end := now
			sub.EndsAt = &end
		}
		if body.Object.PriceID != "" {
			sub.PriceID = body.Object.PriceID
		}
		if body.Object.Quantity > 0 {
			sub.Quantity = body.Object.Quantity
		}
		if body.Object.TrialEnd != nil {
			t := time.Unix(*body.Object.TrialEnd, 0).UTC()
			sub.TrialEndsAt = &t
		}
		if body.Object.CancelAt != nil {
			e := time.Unix(*body.Object.CancelAt, 0).UTC()
			sub.EndsAt = &e
		}
		sub.UpdatedAt = now
		return m.store.UpdateSubscription(ctx, sub)
	default:
		return nil
	}
}
