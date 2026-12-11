package db

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/observability"
)

// Pool is the global database connection pool.
var Pool *pgxpool.Pool

const DefaultQueryTimeout = 3 * time.Second

type queryTraceCtxKey struct{}

type queryTraceContext struct {
	start time.Time
	sql   string
}

type slowQueryTracer struct {
	threshold time.Duration
}

func (t slowQueryTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	return context.WithValue(ctx, queryTraceCtxKey{}, queryTraceContext{
		start: time.Now(),
		sql:   strings.TrimSpace(data.SQL),
	})
}

func (t slowQueryTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryEndData) {
	v := ctx.Value(queryTraceCtxKey{})
	traceCtx, ok := v.(queryTraceContext)
	if !ok || traceCtx.start.IsZero() {
		return
	}
	elapsed := time.Since(traceCtx.start)
	if elapsed < t.threshold {
		return
	}
	op := sqlOperation(traceCtx.sql)
	observability.IncDBSlowQuery(op)
	zap.L().Warn("slow db query detected",
		zap.String("operation", op),
		zap.Duration("elapsed", elapsed),
	)
}

func sqlOperation(sql string) string {
	sql = strings.TrimSpace(sql)
	if sql == "" {
		return "unknown"
	}
	fields := strings.Fields(sql)
	if len(fields) == 0 {
		return "unknown"
	}
	return strings.ToUpper(fields[0])
}

func envInt(key string, fallback int32) int32 {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return fallback
	}
	return int32(n)
}

func envDurationMs(key string, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return fallback
	}
	return time.Duration(n) * time.Millisecond
}

func envDurationMs64(key string, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return fallback
	}
	return time.Duration(n) * time.Millisecond
}

// WithTimeout applies the standard database timeout used across request paths.
func WithTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(ctx, DefaultQueryTimeout)
}

// Connect reads DATABASE_URL from the environment and creates a pgxpool.
// Heroku Mini Postgres allows 25 connections max: we use 10.
func Connect(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return fmt.Errorf("DATABASE_URL environment variable is required")
	}

	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return fmt.Errorf("failed to parse DATABASE_URL: %w", err)
	}

	config.MaxConns = envInt("DB_POOL_MAX_CONNS", 15)
	config.MinConns = envInt("DB_POOL_MIN_CONNS", 4)
	config.MaxConnIdleTime = envDurationMs("DB_POOL_MAX_CONN_IDLE_MS", 5*time.Minute)
	config.MaxConnLifetime = envDurationMs("DB_POOL_MAX_CONN_LIFETIME_MS", 30*time.Minute)
	config.MaxConnLifetimeJitter = envDurationMs("DB_POOL_MAX_CONN_JITTER_MS", 5*time.Minute)
	config.HealthCheckPeriod = envDurationMs("DB_POOL_HEALTHCHECK_MS", 30*time.Second)
	config.ConnConfig.ConnectTimeout = envDurationMs("DB_CONNECT_TIMEOUT_MS", 5*time.Second)
	config.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeCacheStatement
	// 300*time.Millisecond, not a bare 300: the fallback parameter is typed
	// time.Duration, so an untyped 300 is 300 nanoseconds, and with
	// DB_SLOW_QUERY_MS unset nearly every query would log a "slow db query
	// detected" warning. The env-var path multiplies by time.Millisecond as well.
	config.ConnConfig.Tracer = slowQueryTracer{threshold: envDurationMs64("DB_SLOW_QUERY_MS", 300*time.Millisecond)}

	poolCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	pool, err := pgxpool.NewWithConfig(poolCtx, config)
	if err != nil {
		return fmt.Errorf("failed to create connection pool: %w", err)
	}

	// Health check ping
	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return fmt.Errorf("database health check failed: %w", err)
	}

	Pool = pool
	return nil
}

// Close shuts down the connection pool.
func Close() {
	if Pool != nil {
		Pool.Close()
		Pool = nil
	}
}
