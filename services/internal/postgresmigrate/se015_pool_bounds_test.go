package postgresmigrate

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestSE015OpenPoolAppliesBoundedDefaultsAndRespectsExplicitOverrides(t *testing.T) {
	ctx := context.Background()
	baseDSN := "postgres://user:pass@127.0.0.1:5432/opl_test?sslmode=disable"

	pool, db, err := OpenPool(ctx, baseDSN, nil)
	if err != nil {
		t.Fatalf("OpenPool default bounds: %v", err)
	}
	defer func() {
		_ = db.Close()
		pool.Close()
	}()
	cfg := pool.Config()
	if cfg.MaxConns != DefaultPoolMaxConns {
		t.Fatalf("expected default MaxConns=%d, got %d", DefaultPoolMaxConns, cfg.MaxConns)
	}
	if cfg.MaxConnLifetime != DefaultPoolMaxConnLifetime {
		t.Fatalf("expected default MaxConnLifetime=%v, got %v", DefaultPoolMaxConnLifetime, cfg.MaxConnLifetime)
	}
	if cfg.MaxConnIdleTime != DefaultPoolMaxConnIdleTime {
		t.Fatalf("expected default MaxConnIdleTime=%v, got %v", DefaultPoolMaxConnIdleTime, cfg.MaxConnIdleTime)
	}

	// Explicit DSN query parameter takes precedence even when configure == nil.
	dsnOverride := "postgres://user:pass@127.0.0.1:5432/opl_test?sslmode=disable&pool_max_conns=24"
	pool2, db2, err := OpenPool(ctx, dsnOverride, nil)
	if err != nil {
		t.Fatalf("OpenPool DSN override: %v", err)
	}
	defer func() {
		_ = db2.Close()
		pool2.Close()
	}()
	if pool2.Config().MaxConns != 24 {
		t.Fatalf("expected DSN pool_max_conns=24 to be preserved, got %d", pool2.Config().MaxConns)
	}

	// Explicit configure callback takes precedence.
	pool3, db3, err := OpenPool(ctx, baseDSN, func(c *pgxpool.Config) {
		c.MaxConns = 6
		c.MaxConnLifetime = 15 * time.Minute
	})
	if err != nil {
		t.Fatalf("OpenPool callback override: %v", err)
	}
	defer func() {
		_ = db3.Close()
		pool3.Close()
	}()
	if pool3.Config().MaxConns != 6 || pool3.Config().MaxConnLifetime != 15*time.Minute {
		t.Fatalf("expected callback bounds (6, 15m), got (%d, %v)", pool3.Config().MaxConns, pool3.Config().MaxConnLifetime)
	}
}
