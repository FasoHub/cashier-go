package cashier

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMigrationsEmbedded(t *testing.T) {
	for _, dialect := range []SQLDialect{DialectPostgres, DialectMySQL, DialectSQLite} {
		t.Run(string(dialect), func(t *testing.T) {
			up, err := MigrationUp(dialect)
			if err != nil {
				t.Fatalf("MigrationUp failed: %v", err)
			}
			for _, want := range []string{"subscriptions", "subscription_items", "cashier_webhook_events", "idx_sub_provider_unique", "idx_webhook_event_unique"} {
				if !strings.Contains(up, want) {
					t.Fatalf("UP migration for %s missing %q", dialect, want)
				}
			}

			down, err := MigrationDown(dialect)
			if err != nil {
				t.Fatalf("MigrationDown failed: %v", err)
			}
			if !strings.Contains(down, "DROP TABLE IF EXISTS subscriptions") {
				t.Fatalf("unexpected DOWN migration for %s", dialect)
			}
		})
	}
}

type capturedSQL struct {
	query string
	args  []driver.NamedValue
}

type stubSQLState struct {
	mu           sync.Mutex
	calls        []capturedSQL
	rows         [][]driver.Value
	rowsAffected int64
	lastInsertID int64
}

type stubSQLConn struct{ state *stubSQLState }
type stubSQLRes struct {
	id       int64
	affected int64
}
type stubSQLRows struct {
	cols []string
	data [][]driver.Value
	idx  int
}

func (c *stubSQLConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("unused") }
func (c *stubSQLConn) Close() error                        { return nil }
func (c *stubSQLConn) Begin() (driver.Tx, error)           { return nil, errors.New("unused") }

func (c *stubSQLConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.state.mu.Lock()
	defer c.state.mu.Unlock()
	c.state.calls = append(c.state.calls, capturedSQL{query: query, args: args})
	return stubSQLRes{id: c.state.lastInsertID, affected: c.state.rowsAffected}, nil
}

func (c *stubSQLConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.state.mu.Lock()
	defer c.state.mu.Unlock()
	c.state.calls = append(c.state.calls, capturedSQL{query: query, args: args})
	cols := []string{"id", "billable_type", "billable_id", "type", "provider_id", "status", "price_id", "quantity", "trial_ends_at", "ends_at", "created_at", "updated_at"}
	if strings.Contains(query, "RETURNING id") {
		cols = []string{"id"}
	}
	return &stubSQLRows{cols: cols, data: c.state.rows}, nil
}

func (r stubSQLRes) LastInsertId() (int64, error) { return r.id, nil }
func (r stubSQLRes) RowsAffected() (int64, error) { return r.affected, nil }
func (r *stubSQLRows) Columns() []string          { return r.cols }
func (r *stubSQLRows) Close() error               { return nil }
func (r *stubSQLRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.data) {
		return io.EOF
	}
	copy(dest, r.data[r.idx])
	r.idx++
	return nil
}

var (
	cashierDriverOnce sync.Once
	cashierStates     sync.Map
)

type cashierStubDriver struct{}

func (d *cashierStubDriver) Open(dsn string) (driver.Conn, error) {
	v, ok := cashierStates.Load(dsn)
	if !ok {
		return nil, errors.New("unknown dsn")
	}
	return &stubSQLConn{state: v.(*stubSQLState)}, nil
}

func openCashierStubDB(t *testing.T) (*sql.DB, *stubSQLState) {
	t.Helper()
	st := &stubSQLState{rowsAffected: 1, lastInsertID: 9}
	cashierStates.Store(t.Name(), st)
	cashierDriverOnce.Do(func() {
		sql.Register("cashier_stub", &cashierStubDriver{})
	})
	db, err := sql.Open("cashier_stub", t.Name())
	if err != nil {
		t.Fatalf("sql.Open failed: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db, st
}

func TestSQLStorePostgresAndMySQL(t *testing.T) {
	db, state := openCashierStubDB(t)
	pgStore, err := NewSQLStore(db, DialectPostgres)
	if err != nil {
		t.Fatalf("NewSQLStore failed: %v", err)
	}

	ctx := context.Background()
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)

	// Postgres CreateSubscription
	state.rows = [][]driver.Value{{int64(21)}}
	created, err := pgStore.CreateSubscription(ctx, &Subscription{
		BillableType: "User",
		BillableID:   "42",
		Type:         DefaultSubscriptionType,
		ProviderID:   "sub_21",
		Status:       StatusActive,
		PriceID:      "price_pro",
		Quantity:     1,
		CreatedAt:    now,
		UpdatedAt:    now,
	})
	if err != nil || created.ID != 21 {
		t.Fatalf("CreateSubscription failed: %+v err=%v", created, err)
	}
	if !strings.Contains(state.calls[len(state.calls)-1].query, "RETURNING id") {
		t.Fatalf("expected RETURNING id in Postgres insert")
	}

	// FindSubscriptionByProviderID
	state.rows = [][]driver.Value{{
		int64(21), "User", "42", "default", "sub_21", "active", "price_pro", int64(1), nil, nil, now, now,
	}}
	found, err := pgStore.FindSubscriptionByProviderID(ctx, "sub_21")
	if err != nil || found.ProviderID != "sub_21" || found.Status != StatusActive {
		t.Fatalf("FindSubscriptionByProviderID failed: %+v err=%v", found, err)
	}

	// UpdateSubscription
	if err := pgStore.UpdateSubscription(ctx, found); err != nil {
		t.Fatalf("UpdateSubscription failed: %v", err)
	}

	// FindSubscriptionByBillable & ListSubscriptionsByBillable
	state.rows = [][]driver.Value{{
		int64(21), "User", "42", "default", "sub_21", "active", "price_pro", int64(1), nil, nil, now, now,
	}}
	if _, err := pgStore.FindSubscriptionByBillable(ctx, Billable{Type: "User", ID: "42"}, "default"); err != nil {
		t.Fatalf("FindSubscriptionByBillable failed: %v", err)
	}
	state.rows = [][]driver.Value{{
		int64(21), "User", "42", "default", "sub_21", "active", "price_pro", int64(1), nil, nil, now, now,
	}}
	list, err := pgStore.ListSubscriptionsByBillable(ctx, Billable{Type: "User", ID: "42"})
	if err != nil || len(list) != 1 {
		t.Fatalf("ListSubscriptionsByBillable failed: %+v err=%v", list, err)
	}

	// RecordWebhookEvent idempotency (first succeeds, second rowsAffected=0 -> ErrDuplicateWebhookEvent)
	state.rowsAffected = 1
	if err := pgStore.RecordWebhookEvent(ctx, "evt_1", "invoice.paid", now); err != nil {
		t.Fatalf("RecordWebhookEvent first failed: %v", err)
	}
	state.rowsAffected = 0
	if err := pgStore.RecordWebhookEvent(ctx, "evt_1", "invoice.paid", now); !errors.Is(err, ErrDuplicateWebhookEvent) {
		t.Fatalf("expected ErrDuplicateWebhookEvent, got %v", err)
	}

	// MySQL CreateSubscription & RecordWebhookEvent
	mysqlStore, err := NewSQLStore(db, DialectMySQL)
	if err != nil {
		t.Fatalf("NewSQLStore mysql failed: %v", err)
	}
	state.rowsAffected = 1
	createdMySQL, err := mysqlStore.CreateSubscription(ctx, &Subscription{
		BillableType: "User",
		BillableID:   "7",
		Type:         "default",
		ProviderID:   "sub_mysql",
		Status:       StatusActive,
		PriceID:      "price_1",
		Quantity:     1,
		CreatedAt:    now,
		UpdatedAt:    now,
	})
	if err != nil || createdMySQL.ID != 9 {
		t.Fatalf("MySQL CreateSubscription failed: %+v err=%v", createdMySQL, err)
	}
	if err := mysqlStore.RecordWebhookEvent(ctx, "evt_m1", "invoice.paid", now); err != nil {
		t.Fatalf("MySQL RecordWebhookEvent failed: %v", err)
	}
	if !strings.Contains(state.calls[len(state.calls)-1].query, "INSERT IGNORE") {
		t.Fatalf("expected INSERT IGNORE for MySQL webhook idempotency")
	}
}
