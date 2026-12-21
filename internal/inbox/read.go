package inbox

import (
	"context"
	"database/sql"
	"time"
)

// ReadStats belongs to one synchronous Inbox request. SQL covers the result
// queries through row scanning, separate from reconciliation and HTTP encoding.
type ReadStats struct {
	LockWait, PoolWait, Reconcile, SQL time.Duration
}

type readStatsKey struct{}

func WithReadStats(ctx context.Context, stats *ReadStats) context.Context {
	return context.WithValue(ctx, readStatsKey{}, stats)
}

func (s *Service) lockRead(ctx context.Context) {
	start := time.Now()
	s.mu.Lock()
	if stats, _ := ctx.Value(readStatsKey{}).(*ReadStats); stats != nil {
		stats.LockWait = time.Since(start)
	}
}

type questionRead struct {
	*sql.Conn
	stats *ReadStats
	start time.Time
}

// Called with the service lock held. Reconciliation must use the same
// connection, including when it expires stopped sessions: the pool has
// a single connection and cannot serve a nested checkout.
func (s *Service) beginRead(ctx context.Context, reconcile bool) (*questionRead, error) {
	stats, _ := ctx.Value(readStatsKey{}).(*ReadStats)
	start := time.Now()
	conn, err := s.db.Conn(ctx)
	acquired := time.Now()
	if stats != nil {
		stats.PoolWait = acquired.Sub(start)
	}
	if err != nil {
		return nil, err
	}
	if reconcile {
		err = s.reconcileOn(ctx, conn)
		if stats != nil {
			stats.Reconcile = time.Since(acquired)
		}
		if err != nil {
			conn.Close()
			return nil, err
		}
	}
	return &questionRead{Conn: conn, stats: stats, start: time.Now()}, nil
}

func (r *questionRead) finish() {
	if r.Conn == nil {
		return
	}
	if r.stats != nil {
		r.stats.SQL = time.Since(r.start)
	}
	r.Conn.Close()
	r.Conn = nil
}

func (r *questionRead) questions(ctx context.Context, query string, args ...any) ([]Question, error) {
	rows, err := r.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Question{}
	var data []questionJSON
	for rows.Next() {
		i := len(items)
		items = append(items, Question{})
		data = append(data, questionJSON{})
		if err := data[i].scan(rows, &items[i]); err != nil {
			return nil, err
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Release the single connection before decoding stored JSON, which can
	// take as much time as SQLite on a busy queue.
	r.finish()
	for i := range items {
		if err := data[i].decode(&items[i]); err != nil {
			return nil, err
		}
	}
	return items, nil
}

// Both *sql.DB (ordinary writes) and *sql.Conn (a queue read) can reconcile.
type reconcileDB interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error)
}
