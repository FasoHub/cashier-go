package cashier

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// SQLDialect selects placeholder syntax and migration scripts.
type SQLDialect string

const (
	DialectPostgres SQLDialect = "postgres"
	DialectMySQL    SQLDialect = "mysql"
	DialectSQLite   SQLDialect = "sqlite"
)

// SQLStore persists subscriptions and webhook idempotency records via parameterized database/sql.
type SQLStore struct {
	db      *sql.DB
	dialect SQLDialect
}

// NewSQLStore builds a SQLStore backed by db.
func NewSQLStore(db *sql.DB, dialect SQLDialect) (*SQLStore, error) {
	if db == nil {
		return nil, fmt.Errorf("%w: sql.DB must not be nil", ErrInvalidInput)
	}
	switch dialect {
	case DialectPostgres, DialectMySQL, DialectSQLite:
	default:
		return nil, fmt.Errorf("%w: unsupported SQL dialect %q", ErrInvalidInput, dialect)
	}
	return &SQLStore{db: db, dialect: dialect}, nil
}

func (s *SQLStore) ph(index int) string {
	if s.dialect == DialectPostgres {
		return fmt.Sprintf("$%d", index)
	}
	return "?"
}

// CreateSubscription inserts a subscription using strictly parameterized SQL.
func (s *SQLStore) CreateSubscription(ctx context.Context, sub *Subscription) (*Subscription, error) {
	if sub == nil {
		return nil, ErrInvalidInput
	}
	cp := sub.Clone()
	if s.dialect == DialectPostgres {
		query := fmt.Sprintf(
			`INSERT INTO subscriptions (billable_type, billable_id, type, provider_id, status, price_id, quantity, trial_ends_at, ends_at, created_at, updated_at)
			 VALUES (%s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s)
			 RETURNING id`,
			s.ph(1), s.ph(2), s.ph(3), s.ph(4), s.ph(5), s.ph(6), s.ph(7), s.ph(8), s.ph(9), s.ph(10), s.ph(11),
		)
		err := s.db.QueryRowContext(
			ctx, query,
			cp.BillableType, cp.BillableID, cp.Type, cp.ProviderID, string(cp.Status),
			cp.PriceID, cp.Quantity, cp.TrialEndsAt, cp.EndsAt, cp.CreatedAt, cp.UpdatedAt,
		).Scan(&cp.ID)
		if err != nil {
			return nil, fmt.Errorf("cashier: insert subscription: %w", err)
		}
		return cp, nil
	}

	query := fmt.Sprintf(
		`INSERT INTO subscriptions (billable_type, billable_id, type, provider_id, status, price_id, quantity, trial_ends_at, ends_at, created_at, updated_at)
		 VALUES (%s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s)`,
		s.ph(1), s.ph(2), s.ph(3), s.ph(4), s.ph(5), s.ph(6), s.ph(7), s.ph(8), s.ph(9), s.ph(10), s.ph(11),
	)
	res, err := s.db.ExecContext(
		ctx, query,
		cp.BillableType, cp.BillableID, cp.Type, cp.ProviderID, string(cp.Status),
		cp.PriceID, cp.Quantity, cp.TrialEndsAt, cp.EndsAt, cp.CreatedAt, cp.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("cashier: insert subscription: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("cashier: read subscription insert id: %w", err)
	}
	cp.ID = id
	return cp, nil
}

// UpdateSubscription updates status, price, quantity, trial_ends_at, ends_at, and updated_at.
func (s *SQLStore) UpdateSubscription(ctx context.Context, sub *Subscription) error {
	if sub == nil {
		return ErrInvalidInput
	}
	query := fmt.Sprintf(
		`UPDATE subscriptions
		 SET status = %s, price_id = %s, quantity = %s, trial_ends_at = %s, ends_at = %s, updated_at = %s
		 WHERE id = %s`,
		s.ph(1), s.ph(2), s.ph(3), s.ph(4), s.ph(5), s.ph(6), s.ph(7),
	)
	res, err := s.db.ExecContext(
		ctx, query,
		string(sub.Status), sub.PriceID, sub.Quantity, sub.TrialEndsAt, sub.EndsAt, sub.UpdatedAt.UTC(), sub.ID,
	)
	if err != nil {
		return fmt.Errorf("cashier: update subscription %d: %w", sub.ID, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("cashier: update subscription rows affected: %w", err)
	}
	if affected == 0 {
		return ErrSubscriptionNotFound
	}
	return nil
}

// FindSubscriptionByProviderID uses idx_sub_provider_unique for O(log N) lookup.
func (s *SQLStore) FindSubscriptionByProviderID(ctx context.Context, providerID string) (*Subscription, error) {
	query := fmt.Sprintf(
		`SELECT id, billable_type, billable_id, type, provider_id, status, price_id, quantity, trial_ends_at, ends_at, created_at, updated_at
		 FROM subscriptions WHERE provider_id = %s`,
		s.ph(1),
	)
	return scanSubscription(s.db.QueryRowContext(ctx, query, providerID))
}

// FindSubscriptionByBillable uses idx_sub_billable for O(log N) lookup.
func (s *SQLStore) FindSubscriptionByBillable(ctx context.Context, billable Billable, subType string) (*Subscription, error) {
	query := fmt.Sprintf(
		`SELECT id, billable_type, billable_id, type, provider_id, status, price_id, quantity, trial_ends_at, ends_at, created_at, updated_at
		 FROM subscriptions WHERE billable_type = %s AND billable_id = %s AND type = %s
		 ORDER BY id DESC LIMIT 1`,
		s.ph(1), s.ph(2), s.ph(3),
	)
	return scanSubscription(s.db.QueryRowContext(ctx, query, billable.Type, billable.ID, subType))
}

// ListSubscriptionsByBillable lists all subscriptions for billable using idx_sub_billable.
func (s *SQLStore) ListSubscriptionsByBillable(ctx context.Context, billable Billable) ([]Subscription, error) {
	query := fmt.Sprintf(
		`SELECT id, billable_type, billable_id, type, provider_id, status, price_id, quantity, trial_ends_at, ends_at, created_at, updated_at
		 FROM subscriptions WHERE billable_type = %s AND billable_id = %s
		 ORDER BY id DESC`,
		s.ph(1), s.ph(2),
	)
	rows, err := s.db.QueryContext(ctx, query, billable.Type, billable.ID)
	if err != nil {
		return nil, fmt.Errorf("cashier: list subscriptions: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]Subscription, 0)
	for rows.Next() {
		sub, err := scanSubscriptionRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *sub)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("cashier: iterate subscriptions: %w", err)
	}
	return out, nil
}

// RecordWebhookEvent inserts provider_event_id with unique constraint idempotency.
func (s *SQLStore) RecordWebhookEvent(ctx context.Context, providerEventID, eventType string, processedAt time.Time) error {
	var query string
	switch s.dialect {
	case DialectPostgres:
		query = `INSERT INTO cashier_webhook_events (provider_event_id, event_type, processed_at)
		         VALUES ($1, $2, $3) ON CONFLICT (provider_event_id) DO NOTHING`
	case DialectMySQL:
		query = `INSERT IGNORE INTO cashier_webhook_events (provider_event_id, event_type, processed_at)
		         VALUES (?, ?, ?)`
	default:
		query = `INSERT OR IGNORE INTO cashier_webhook_events (provider_event_id, event_type, processed_at)
		         VALUES (?, ?, ?)`
	}

	res, err := s.db.ExecContext(ctx, query, providerEventID, eventType, processedAt.UTC())
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") || strings.Contains(strings.ToLower(err.Error()), "duplicate") {
			return ErrDuplicateWebhookEvent
		}
		return fmt.Errorf("cashier: record webhook event: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("cashier: webhook event rows affected: %w", err)
	}
	if affected == 0 {
		return ErrDuplicateWebhookEvent
	}
	return nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanSubscription(row rowScanner) (*Subscription, error) {
	sub, err := scanSubscriptionRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrSubscriptionNotFound
	}
	return sub, err
}

func scanSubscriptionRow(row rowScanner) (*Subscription, error) {
	var (
		sub         Subscription
		status      string
		trialEndsAt sql.NullTime
		endsAt      sql.NullTime
	)
	err := row.Scan(
		&sub.ID,
		&sub.BillableType,
		&sub.BillableID,
		&sub.Type,
		&sub.ProviderID,
		&status,
		&sub.PriceID,
		&sub.Quantity,
		&trialEndsAt,
		&endsAt,
		&sub.CreatedAt,
		&sub.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	sub.Status = SubscriptionStatus(status)
	if trialEndsAt.Valid {
		t := trialEndsAt.Time.UTC()
		sub.TrialEndsAt = &t
	}
	if endsAt.Valid {
		e := endsAt.Time.UTC()
		sub.EndsAt = &e
	}
	sub.CreatedAt = sub.CreatedAt.UTC()
	sub.UpdatedAt = sub.UpdatedAt.UTC()
	return &sub, nil
}
