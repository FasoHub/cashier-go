package cashier

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// CreateSubscriptionRequest defines parameters sent to a BillingProvider when creating a subscription.
type CreateSubscriptionRequest struct {
	CustomerID string
	PriceID    string
	Quantity   int64
	TrialDays  int
	CouponID   string
	Metadata   map[string]string
}

// ProviderSubscription is the normalized subscription snapshot returned by a BillingProvider.
type ProviderSubscription struct {
	ProviderID  string
	Status      SubscriptionStatus
	PriceID     string
	Quantity    int64
	TrialEndsAt *time.Time
	EndsAt      *time.Time
}

// CheckoutRequest configures a hosted checkout session.
type CheckoutRequest struct {
	CustomerID string
	PriceID    string
	Quantity   int64
	Mode       string // "subscription" or "payment"
	SuccessURL string
	CancelURL  string
}

// BillingProvider abstracts external PSP operations (Stripe, Paddle, Mobile Money PSP, etc.).
type BillingProvider interface {
	CreateCustomer(ctx context.Context, billable Billable) (string, error)
	CreateSubscription(ctx context.Context, req CreateSubscriptionRequest) (*ProviderSubscription, error)
	SwapSubscription(ctx context.Context, providerSubID, newPriceID string, quantity int64) (*ProviderSubscription, error)
	CancelSubscription(ctx context.Context, providerSubID string, immediately bool) (*ProviderSubscription, error)
	ResumeSubscription(ctx context.Context, providerSubID string) (*ProviderSubscription, error)
	ListInvoices(ctx context.Context, customerID string) ([]Invoice, error)
	CreateCheckoutSession(ctx context.Context, req CheckoutRequest) (*CheckoutSession, error)
	CreateBillingPortalSession(ctx context.Context, customerID, returnURL string) (*BillingPortalSession, error)
}

// MockProvider is a deterministic, thread-safe in-memory BillingProvider for tests and local dev.
type MockProvider struct {
	mu       sync.Mutex
	seq      int64
	clock    func() time.Time
	subs     map[string]*ProviderSubscription
	invoices map[string][]Invoice
}

// NewMockProvider returns a ready-to-use MockProvider.
func NewMockProvider(clock func() time.Time) *MockProvider {
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &MockProvider{
		clock:    clock,
		subs:     make(map[string]*ProviderSubscription),
		invoices: make(map[string][]Invoice),
	}
}

func (p *MockProvider) nextID(prefix string) string {
	p.seq++
	return fmt.Sprintf("%s_mock_%d", prefix, p.seq)
}

// CreateCustomer creates a synthetic provider customer ID.
func (p *MockProvider) CreateCustomer(ctx context.Context, _ Billable) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.nextID("cus"), nil
}

// CreateSubscription creates an active or trialing subscription snapshot.
func (p *MockProvider) CreateSubscription(ctx context.Context, req CreateSubscriptionRequest) (*ProviderSubscription, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	qty := req.Quantity
	if qty <= 0 {
		qty = 1
	}

	now := p.clock().UTC()
	status := StatusActive
	var trialEnds *time.Time
	if req.TrialDays > 0 {
		status = StatusTrialing
		t := now.Add(time.Duration(req.TrialDays) * 24 * time.Hour)
		trialEnds = &t
	}

	sub := &ProviderSubscription{
		ProviderID:  p.nextID("sub"),
		Status:      status,
		PriceID:     req.PriceID,
		Quantity:    qty,
		TrialEndsAt: trialEnds,
	}
	p.subs[sub.ProviderID] = sub

	p.invoices[req.CustomerID] = append(p.invoices[req.CustomerID], Invoice{
		ProviderID:       p.nextID("in"),
		CustomerID:       req.CustomerID,
		Currency:         "usd",
		Subtotal:         1900 * qty,
		Total:            1900 * qty,
		AmountPaid:       1900 * qty,
		Status:           "paid",
		HostedInvoiceURL: "https://billing.fasohub.dev/invoices/mock",
		CreatedAt:        now,
	})

	cp := *sub
	return &cp, nil
}

// SwapSubscription updates the price and quantity of an existing mock subscription.
func (p *MockProvider) SwapSubscription(ctx context.Context, providerSubID, newPriceID string, quantity int64) (*ProviderSubscription, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	sub, ok := p.subs[providerSubID]
	if !ok {
		return nil, ErrSubscriptionNotFound
	}
	sub.PriceID = newPriceID
	if quantity > 0 {
		sub.Quantity = quantity
	}
	cp := *sub
	return &cp, nil
}

// CancelSubscription marks a subscription as canceled either immediately or at period end (+30 days).
func (p *MockProvider) CancelSubscription(ctx context.Context, providerSubID string, immediately bool) (*ProviderSubscription, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	sub, ok := p.subs[providerSubID]
	if !ok {
		return nil, ErrSubscriptionNotFound
	}
	now := p.clock().UTC()
	if immediately {
		sub.Status = StatusCanceled
		ends := now
		sub.EndsAt = &ends
	} else {
		ends := now.Add(30 * 24 * time.Hour)
		sub.EndsAt = &ends
	}
	cp := *sub
	return &cp, nil
}

// ResumeSubscription clears EndsAt on a subscription still in its grace period.
func (p *MockProvider) ResumeSubscription(ctx context.Context, providerSubID string) (*ProviderSubscription, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	sub, ok := p.subs[providerSubID]
	if !ok {
		return nil, ErrSubscriptionNotFound
	}
	sub.Status = StatusActive
	sub.EndsAt = nil
	cp := *sub
	return &cp, nil
}

// ListInvoices returns recorded mock invoices for customerID.
func (p *MockProvider) ListInvoices(ctx context.Context, customerID string) ([]Invoice, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	invs := p.invoices[customerID]
	out := make([]Invoice, len(invs))
	copy(out, invs)
	return out, nil
}

// CreateCheckoutSession returns a mock checkout session URL.
func (p *MockProvider) CreateCheckoutSession(ctx context.Context, _ CheckoutRequest) (*CheckoutSession, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	id := p.nextID("cs")
	return &CheckoutSession{
		ID:  id,
		URL: "https://checkout.fasohub.dev/" + id,
	}, nil
}

// CreateBillingPortalSession returns a mock customer billing portal URL.
func (p *MockProvider) CreateBillingPortalSession(ctx context.Context, _, returnURL string) (*BillingPortalSession, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	id := p.nextID("bps")
	return &BillingPortalSession{
		ID:  id,
		URL: "https://portal.fasohub.dev/" + id + "?return_url=" + returnURL,
	}, nil
}
