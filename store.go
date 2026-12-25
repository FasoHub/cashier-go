package cashier

import (
	"context"
	"slices"
	"sync"
	"time"
)

// BillingStore persists subscriptions, items, and processed webhook event IDs.
type BillingStore interface {
	CreateSubscription(ctx context.Context, sub *Subscription) (*Subscription, error)
	UpdateSubscription(ctx context.Context, sub *Subscription) error
	FindSubscriptionByProviderID(ctx context.Context, providerID string) (*Subscription, error)
	FindSubscriptionByBillable(ctx context.Context, billable Billable, subType string) (*Subscription, error)
	ListSubscriptionsByBillable(ctx context.Context, billable Billable) ([]Subscription, error)

	// RecordWebhookEvent atomically records providerEventID to enforce webhook idempotency.
	// Returns ErrDuplicateWebhookEvent if the event was already recorded.
	RecordWebhookEvent(ctx context.Context, providerEventID, eventType string, processedAt time.Time) error
}

// MemoryStore is a concurrency-safe in-memory BillingStore.
type MemoryStore struct {
	mu           sync.RWMutex
	nextID       int64
	byID         map[int64]*Subscription
	byProviderID map[string]int64
	events       map[string]time.Time
}

// NewMemoryStore initializes a new MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		nextID:       1,
		byID:         make(map[int64]*Subscription),
		byProviderID: make(map[string]int64),
		events:       make(map[string]time.Time),
	}
}

// CreateSubscription stores a subscription and assigns an ID.
func (s *MemoryStore) CreateSubscription(ctx context.Context, sub *Subscription) (*Subscription, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if sub == nil {
		return nil, ErrInvalidInput
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.byProviderID[sub.ProviderID]; exists {
		return nil, ErrInvalidInput
	}

	cp := sub.Clone()
	cp.ID = s.nextID
	s.nextID++
	s.byID[cp.ID] = cp
	s.byProviderID[cp.ProviderID] = cp.ID
	return cp.Clone(), nil
}

// UpdateSubscription updates an existing subscription record.
func (s *MemoryStore) UpdateSubscription(ctx context.Context, sub *Subscription) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if sub == nil {
		return ErrInvalidInput
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.byID[sub.ID]; !ok {
		return ErrSubscriptionNotFound
	}
	cp := sub.Clone()
	s.byID[cp.ID] = cp
	s.byProviderID[cp.ProviderID] = cp.ID
	return nil
}

// FindSubscriptionByProviderID retrieves a subscription by provider ID.
func (s *MemoryStore) FindSubscriptionByProviderID(ctx context.Context, providerID string) (*Subscription, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	id, ok := s.byProviderID[providerID]
	if !ok {
		return nil, ErrSubscriptionNotFound
	}
	return s.byID[id].Clone(), nil
}

// FindSubscriptionByBillable retrieves the latest subscription of subType for billable.
func (s *MemoryStore) FindSubscriptionByBillable(ctx context.Context, billable Billable, subType string) (*Subscription, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	var latest *Subscription
	for _, sub := range s.byID {
		if sub.BillableType == billable.Type && sub.BillableID == billable.ID && sub.Type == subType {
			if latest == nil || sub.ID > latest.ID {
				latest = sub
			}
		}
	}
	if latest == nil {
		return nil, ErrSubscriptionNotFound
	}
	return latest.Clone(), nil
}

// ListSubscriptionsByBillable returns all subscriptions owned by billable ordered newest first.
func (s *MemoryStore) ListSubscriptionsByBillable(ctx context.Context, billable Billable) ([]Subscription, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]Subscription, 0)
	for _, sub := range s.byID {
		if sub.BillableType == billable.Type && sub.BillableID == billable.ID {
			out = append(out, *sub.Clone())
		}
	}
	slices.SortFunc(out, func(a, b Subscription) int {
		if a.ID > b.ID {
			return -1
		}
		if a.ID < b.ID {
			return 1
		}
		return 0
	})
	return out, nil
}

// RecordWebhookEvent atomically records providerEventID or returns ErrDuplicateWebhookEvent.
func (s *MemoryStore) RecordWebhookEvent(ctx context.Context, providerEventID, _ string, processedAt time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.events[providerEventID]; exists {
		return ErrDuplicateWebhookEvent
	}
	s.events[providerEventID] = processedAt.UTC()
	return nil
}
