// Command pgxproxy queries PostgreSQL through SOCKS5, HTTP CONNECT, or both.
// Set DATABASE_URL to a PostgreSQL URL with a TCP host and an explicit sslmode.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/url"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shubolab/netproxy"
)

type options struct {
	socks5, http     string
	proxyDNS, single bool
}

func main() {
	var opts options
	flag.StringVar(&opts.socks5, "socks5", "", "SOCKS5 proxy host:port")
	flag.StringVar(&opts.http, "http", "", "HTTP CONNECT proxy host:port, after SOCKS5 if both are set")
	flag.BoolVar(&opts.proxyDNS, "proxy-dns", false, "let the last proxy resolve the database hostname")
	flag.BoolVar(&opts.single, "single", false, "use a single pgx connection instead of a pool")
	flag.Parse()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	n, err := query(ctx, os.Getenv("DATABASE_URL"), opts)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(n)
}

func config(dsn string, opts options) (*pgxpool.Config, error) {
	var hops []netproxy.Hop
	if opts.socks5 != "" {
		hops = append(hops, netproxy.SOCKS5{Addr: opts.socks5})
	}
	if opts.http != "" {
		hops = append(hops, netproxy.HTTP{Addr: opts.http})
	}
	if len(hops) == 0 {
		// Chain() without hops dials directly. Fail closed for this example.
		return nil, errors.New("set -socks5 or -http, or both")
	}

	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.Hostname() == "" || u.Query().Get("sslmode") == "" {
		return nil, errors.New("set DATABASE_URL to a PostgreSQL URL with a TCP host and sslmode, e.g. sslmode=verify-full")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		// A malformed connection string may contain credentials.
		return nil, errors.New("could not parse DATABASE_URL or load PostgreSQL TLS settings")
	}
	cfg.ConnConfig.DialFunc = netproxy.Chain(hops...).DialContext
	if opts.proxyDNS {
		// pgx calls LookupFunc before dialing. Keep the name for the last hop.
		cfg.ConnConfig.LookupFunc = func(_ context.Context, host string) ([]string, error) {
			return []string{host}, nil
		}
	}
	return cfg, nil
}

func query(ctx context.Context, dsn string, opts options) (int, error) {
	cfg, err := config(dsn, opts)
	if err != nil {
		return 0, err
	}
	var db interface {
		QueryRow(context.Context, string, ...any) pgx.Row
	}
	if opts.single {
		conn, err := pgx.ConnectConfig(ctx, cfg.ConnConfig)
		if err != nil {
			return 0, err
		}
		defer conn.Close(ctx)
		db = conn
	} else {
		pool, err := pgxpool.NewWithConfig(ctx, cfg)
		if err != nil {
			return 0, err
		}
		defer pool.Close()
		db = pool
	}

	var n int
	err = db.QueryRow(ctx, "select 6 * 7").Scan(&n)
	return n, err
}
