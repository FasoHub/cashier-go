// Package cashier provides the FasoHub Laravel Go port of laravel/cashier.
//
// It implements subscription lifecycle management, multi-item subscriptions,
// integer-only money amounts (smallest currency unit), Stripe-compatible HMAC-SHA256
// webhook verification with replay protection and atomic idempotency, parameterized
// SQL persistence with reversible migrations, and net/http middleware.
package cashier

import (
	"errors"
	"slices"
	"strings"
	"time"
)

// Version is the current semantic version of the package.
const Version = "0.1.0"

// PackageInfo describes the package metadata and Laravel PHP reference.
type PackageInfo struct {
	Name         string
	Version      string
	PHPReference string
	Target       string
}

// Info returns the static metadata for this FasoHub package.
func Info() PackageInfo {
	return PackageInfo{
		Name:         "cashier-go",
		Version:      Version,
		PHPReference: "laravel/cashier",
		Target:       "laravel-go",
	}
}

// Sentinel errors returned by Cashier operations.
var (
	ErrInvalidInput          = errors.New("cashier: invalid input")
	ErrSubscriptionNotFound  = errors.New("cashier: subscription not found")
	ErrSubscriptionRequired  = errors.New("cashier: active subscription required")
	ErrInvalidSignature      = errors.New("cashier: invalid webhook signature")
	ErrWebhookTimestampStale = errors.New("cashier: webhook timestamp outside tolerance window")
	ErrDuplicateWebhookEvent = errors.New("cashier: webhook event already processed")
	ErrInvalidState          = errors.New("cashier: invalid subscription state for operation")
	ErrProvider              = errors.New("cashier: billing provider error")
)

// DefaultSubscriptionType matches Laravel Cashier's default subscription name.
const DefaultSubscriptionType = "default"

// SubscriptionStatus mirrors Stripe / Laravel Cashier subscription states.
type SubscriptionStatus string

const (
	StatusActive            SubscriptionStatus = "active"
	StatusTrialing          SubscriptionStatus = "trialing"
	StatusPastDue           SubscriptionStatus = "past_due"
	StatusCanceled          SubscriptionStatus = "canceled"
	StatusIncomplete        SubscriptionStatus = "incomplete"
	StatusIncompleteExpired SubscriptionStatus = "incomplete_expired"
	StatusUnpaid            SubscriptionStatus = "unpaid"
	StatusPaused            SubscriptionStatus = "paused"
)

// Billable identifies an entity (user, organization, team) that can hold subscriptions.
type Billable struct {
	Type               string
	ID                 string
	Email              string
	Name               string
	ProviderCustomerID string
}

// Validate ensures the billable identity is valid for persistence.
func (b Billable) Validate() error {
	if strings.TrimSpace(b.Type) == "" || len(b.Type) > 255 {
		return errors.Join(ErrInvalidInput, errors.New("billable type must be 1..255 characters"))
	}
	if strings.TrimSpace(b.ID) == "" || len(b.ID) > 64 {
		return errors.Join(ErrInvalidInput, errors.New("billable id must be 1..64 characters"))
	}
	return nil
}

// Subscription represents a persisted customer subscription.
type Subscription struct {
	ID           int64
	BillableType string
	BillableID   string
	Type         string
	ProviderID   string
	Status       SubscriptionStatus
	PriceID      string
	Quantity     int64
	TrialEndsAt  *time.Time
	EndsAt       *time.Time
	Items        []SubscriptionItem
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// SubscriptionItem represents a line item attached to a multi-plan subscription.
type SubscriptionItem struct {
	ID             int64
	SubscriptionID int64
	ProviderID     string
	PriceID        string
	Quantity       int64
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// OnTrial reports whether the subscription is currently within its trial period.
func (s *Subscription) OnTrial(now time.Time) bool {
	if s == nil || s.TrialEndsAt == nil {
		return false
	}
	return s.TrialEndsAt.After(now)
}

// Canceled reports whether the subscription has been marked to cancel (EndsAt set).
func (s *Subscription) Canceled() bool {
	return s != nil && s.EndsAt != nil
}

// OnGracePeriod reports whether a canceled subscription has not yet reached its end date.
func (s *Subscription) OnGracePeriod(now time.Time) bool {
	if s == nil || s.EndsAt == nil {
		return false
	}
	return s.EndsAt.After(now)
}

// Ended reports whether a canceled subscription has passed its grace period.
func (s *Subscription) Ended(now time.Time) bool {
	return s != nil && s.Canceled() && !s.OnGracePeriod(now)
}

// Incomplete reports whether the subscription requires initial payment confirmation.
func (s *Subscription) Incomplete() bool {
	return s != nil && s.Status == StatusIncomplete
}

// PastDue reports whether the subscription payment is past due.
func (s *Subscription) PastDue() bool {
	return s != nil && s.Status == StatusPastDue
}

// Active reports whether the subscription is active (not ended, canceled, incomplete, or unpaid).
func (s *Subscription) Active(now time.Time) bool {
	if s == nil {
		return false
	}
	if s.Ended(now) {
		return false
	}
	switch s.Status {
	case StatusIncomplete, StatusIncompleteExpired, StatusUnpaid, StatusCanceled:
		return s.OnGracePeriod(now)
	default:
		return true
	}
}

// Recurring reports whether the subscription is active, not on trial, and not canceled.
func (s *Subscription) Recurring(now time.Time) bool {
	return s != nil && !s.OnTrial(now) && !s.Canceled() && s.Active(now)
}

// Valid reports whether the customer currently has entitlement (active, on trial, or on grace period).
func (s *Subscription) Valid(now time.Time) bool {
	return s != nil && (s.Active(now) || s.OnTrial(now) || s.OnGracePeriod(now))
}

// HasPrice reports whether the subscription or any of its items matches priceID.
func (s *Subscription) HasPrice(priceID string) bool {
	if s == nil || priceID == "" {
		return false
	}
	if s.PriceID == priceID {
		return true
	}
	for _, item := range s.Items {
		if item.PriceID == priceID {
			return true
		}
	}
	return false
}

// Clone returns a deep copy of Subscription.
func (s *Subscription) Clone() *Subscription {
	if s == nil {
		return nil
	}
	cp := *s
	if s.TrialEndsAt != nil {
		t := *s.TrialEndsAt
		cp.TrialEndsAt = &t
	}
	if s.EndsAt != nil {
		e := *s.EndsAt
		cp.EndsAt = &e
	}
	if s.Items != nil {
		cp.Items = slices.Clone(s.Items)
	}
	return &cp
}

// Money represents a currency amount strictly in integer minor units (e.g. cents or XOF).
type Money struct {
	Amount   int64
	Currency string
}

// Invoice represents a billing invoice returned by the payment provider.
type Invoice struct {
	ProviderID       string
	CustomerID       string
	Currency         string
	Subtotal         int64
	Tax              int64
	Total            int64
	AmountPaid       int64
	Status           string
	HostedInvoiceURL string
	PDFURL           string
	CreatedAt        time.Time
}

// CheckoutSession represents a hosted checkout URL session.
type CheckoutSession struct {
	ID  string
	URL string
}

// BillingPortalSession represents a self-service customer billing portal session.
type BillingPortalSession struct {
	ID  string
	URL string
}
