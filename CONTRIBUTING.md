# Testing and contributing

Use a current patch release of Go 1.26 or newer. The root tests open loopback sockets on OS-assigned ports and generate ephemeral SSH keys. They need no SSH daemon, system proxy, database, or external target. The Go tool may fetch modules on first use.

## Run from the repository root

```sh
go run ./examples/chain
go vet ./...
go test -shuffle=on -timeout=1m ./...
```

On a platform with Go's race detector and a C compiler, reproduce the Linux coverage check:

```sh
go test -race -shuffle=on -timeout=1m \
  -coverpkg=.,./sshproxy,./internal/... -coverprofile=coverage.out ./...
go tool cover -func=coverage.out
```

Use the last `total` line for the combined statement coverage. The profile measures the library and the internal handshake helper. The demo command and the independent pgx module are outside the denominator.

## What the tests establish

| Evidence | Checks |
| --- | --- |
| [Client wire tests](client_test.go) | Scripted peers independent of our own servers, hop order, malformed replies, TLS identity and credential negotiation |
| [Proxy combinations](netproxy_test.go) | Two-way conversion, several hops, IPv4 and IPv6 encoding, hostname preservation, half-closes, deadlines and shutdown |
| [Server tests](server_test.go) | Rejecting credentials before dialing, separation of proxy and origin headers, pipelined CONNECT bytes and active stream cleanup |
| [SSH tests](sshproxy/ssh_test.go) | Real SSH handshakes, host key mismatch, refused forwarding, owned transports and shared channels |
| [PostgreSQL integration](integration/pgx/README.md) | PostgreSQL acknowledges an explicit cancellation over a second tunnel, a separate client timeout fires, and the pool still serves queries |

Run the PostgreSQL test separately using its [disposable database instructions](integration/pgx/README.md). A plain `go test ./...` from the root does not enter nested modules. The [workflow](.github/workflows/test.yml) provisions PostgreSQL 17 and runs the integration test on each push and pull request.

## Additional checks

```sh
go test -run '^$' -fuzz '^FuzzSOCKS5Reply$' -parallel=2 -fuzztime=10s .
go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...
```

Fuzzing exercises the boundary between the SOCKS5 reply and application bytes. Its seed corpus runs with the normal tests. A clean vulnerability scan reflects the toolchain, reachable code and advisory database at scan time. It cannot establish that the code is free of defects.

## Preview the documentation

Edit matching pages in [docs/en](docs/en) and [docs/zh](docs/zh). From the repository root, use Python 3.12 in a virtual environment and a current Go toolchain.

```sh
python -m pip install -r tools/site/requirements.txt
python tools/site/check_examples.py
python tools/site/build.py _site/netproxy
python -m http.server 8000 --bind 127.0.0.1 --directory _site
```

Open [the local preview](http://127.0.0.1:8000/netproxy/). The example check compares Go tokens across translations. It vets and builds both versions of every example in a temporary directory and runs the five loopback programs in each language. It checks both the first published release (v0.1.0) and the current checkout. After publishing a tag, run `python tools/site/check_examples.py --version v0.1.1` with that tag to verify the new module download too. With curl installed, `go test -v -count=1 ./examples/chain` compares its `--preproxy` route with the Go dialer. The [documentation workflow](.github/workflows/docs.yml) checks links and examples on pull requests and publishes from main.

## Sending a change

Use `gofmt`, keep the root package free of external imports, and pair behavioral changes with a failing regression test. Keep the two READMEs and Go examples consistent when changing the API. Test both directions of a tunnel, including EOF and cancellation, when changing relay behavior.

In a [bug report](https://github.com/shubolab/netproxy/issues/new), include the netproxy version, `go version`, the hop order and a minimal reproducer. Replace real hosts and credentials with placeholders. Never post DSNs with passwords, proxy authorization headers or private keys.
