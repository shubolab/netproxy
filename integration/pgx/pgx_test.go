package pgx_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shubolab/netproxy"
)

// Each proxy resolves exactly one name. A skipped hop or a local DNS lookup
// cannot reach the database. No process-wide DNS or proxy settings change.
func resolveOnly(name, address string) netproxy.Dialer {
	return netproxy.DialFunc(func(ctx context.Context, network, target string) (net.Conn, error) {
		if network != "tcp" || target != name {
			return nil, fmt.Errorf("expected tcp %s, got %s %s", name, network, target)
		}
		return (&net.Dialer{}).DialContext(ctx, network, address)
	})
}

func TestPostgreSQL(t *testing.T) {
	port, password := os.Getenv("NETPROXY_PG_PORT"), os.Getenv("NETPROXY_PG_PASSWORD")
	if port == "" && password == "" {
		t.Skip("set NETPROXY_PG_PORT and NETPROXY_PG_PASSWORD for a disposable loopback database")
	}
	if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 || password == "" {
		t.Fatal("expected a valid NETPROXY_PG_PORT and a nonempty NETPROXY_PG_PASSWORD")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	httpProxy := httptest.NewServer(netproxy.HTTPHandler(
		resolveOnly("db.invalid:5432", net.JoinHostPort("127.0.0.1", port)),
	))
	defer httpProxy.Close()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- netproxy.ServeSOCKS5(ctx, ln, resolveOnly("proxy.invalid:8080", httpProxy.Listener.Addr().String()))
	}()
	defer func() {
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Errorf("SOCKS5 shutdown: %v", err)
		}
	}()

	d := netproxy.Chain(
		netproxy.SOCKS5{Addr: ln.Addr().String()},
		netproxy.HTTP{Addr: "proxy.invalid:8080"},
	)
	cfg, err := pgxpool.ParseConfig("postgres://netproxy@db.invalid:5432/postgres?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 2 // One backend runs pg_sleep, the other observes it.
	cfg.ConnConfig.Password = password
	cfg.ConnConfig.DialFunc = d.DialContext
	cfg.ConnConfig.LookupFunc = func(_ context.Context, host string) ([]string, error) {
		return []string{host}, nil
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	t.Run("server acknowledges cancellation", func(t *testing.T) {
		worker, err := pool.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer worker.Release()
		backend := worker.Conn().PgConn()
		pid := backend.PID()

		// pgx opens a second TCP connection using the first connection's
		// RemoteAddr. It must target db.invalid:5432 through both hops.
		sent := make(chan error, 1)
		go func() {
			if err := waitForSleep(ctx, pool, pid); err != nil {
				sent <- err
				return
			}
			sent <- backend.CancelRequest(ctx)
		}()
		_, queryErr := worker.Exec(ctx, "select pg_sleep(10)")
		if err := <-sent; err != nil {
			t.Fatalf("send cancellation: %v", err)
		}
		var pgErr *pgconn.PgError
		if !errors.As(queryErr, &pgErr) || pgErr.Code != "57014" {
			t.Fatalf("expected PostgreSQL query_canceled (57014), got %v", queryErr)
		}
	})

	t.Run("client deadline", func(t *testing.T) {
		short, stop := context.WithTimeout(ctx, 250*time.Millisecond)
		defer stop()
		_, err := pool.Exec(short, "select pg_sleep(5)")
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected query deadline, got %v", err)
		}
	})

	t.Run("pool still serves queries", func(t *testing.T) {
		var result int
		if err := pool.QueryRow(ctx, "select 6 * 7").Scan(&result); err != nil {
			t.Fatal(err)
		}
		if result != 42 {
			t.Fatalf("expected 42, got %d", result)
		}
	})
}

// Waiting for PgSleep avoids the race where a fast cancel arrives before
// PostgreSQL starts the query and is silently ignored.
func waitForSleep(ctx context.Context, pool *pgxpool.Pool, pid uint32) error {
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		var sleeping bool
		err := pool.QueryRow(ctx, `
			select exists (
				select 1 from pg_stat_activity
				where pid = $1 and wait_event = 'PgSleep'
			)`, pid).Scan(&sleeping)
		if err != nil || sleeping {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
