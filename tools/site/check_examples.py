"""Check bilingual Go examples against published modules, outside the checkout."""

import os
from pathlib import Path
import re
import subprocess
import tempfile

# Only these first blocks are self-contained programs. The getting-started
# example and the client helpers require real upstreams and are compile-only.
LOOPBACK = {
    "tcp-over-http-1": "hello over CONNECT",
    "authentication-1": "authenticated tunnel open",
    "forward-1": "hello from the fixed target",
    "http-to-socks5-1": "204 No Content",
    "socks5-to-http-1": "ready",
}

# Go's scanner ignores comments and formatting but preserves literal contents
# (including URLs) and semicolons inserted at significant line breaks.
COMPARE = r'''package main

import (
    "go/scanner"
    "go/token"
    "log"
    "os"
    "slices"
)

func tokens(path string) []string {
    src, err := os.ReadFile(path)
    if err != nil { log.Fatal(err) }
    var s scanner.Scanner
    s.Init(token.NewFileSet().AddFile(path, -1, len(src)), src, nil, 0)
    var out []string
    for {
        _, tok, lit := s.Scan()
        if tok == token.EOF { return out }
        if tok == token.SEMICOLON { lit = "" }
        out = append(out, tok.String(), lit)
    }
}

func main() {
    for _, name := range os.Args[1:] {
        en, zh := "en-"+name+"/main.go", "zh-"+name+"/main.go"
        if !slices.Equal(tokens(en), tokens(zh)) {
            log.Fatalf("Go example mismatch in %s and %s", en, zh)
        }
    }
}
'''


def go_blocks(page):
    """Skip other code fences, including Markdown examples containing Go."""
    lines = enumerate(page.read_text(encoding="utf-8").splitlines(keepends=True), 1)
    for start, line in lines:
        opening = re.match(r"^ {0,3}(`{3,}|~{3,})(.*)", line)
        if not opening:
            continue
        fence, info = opening.groups()
        closing = re.compile(r"^ {0,3}" + fence + fence[0] + r"*[ \t]*$")
        source = []
        for _, line in lines:
            if closing.match(line):
                break
            source.append(line)
        else:
            raise SystemExit(f"{page}:{start}: unclosed code fence")
        if info.lower().split()[:1] == ["go"]:
            yield "".join(source)


def extract(lang, root):
    names = set()
    for page in sorted(Path("docs", lang).glob("*.md")):
        for number, source in enumerate(go_blocks(page), 1):
            name = f"{page.stem}-{number}"
            folder = root / f"{lang}-{name}"
            folder.mkdir()
            (folder / "main.go").write_text(source, encoding="utf-8")
            names.add(name)
    return names


def check(root):
    def run(*cmd, timeout=180):
        return subprocess.run(
            cmd, cwd=root, env={**os.environ, "GOWORK": "off"},
            check=True, timeout=timeout, text=True, stdout=subprocess.PIPE,
        ).stdout

    en, zh = extract("en", root), extract("zh", root)
    if en != zh:
        raise SystemExit(f"Unpaired Go examples: {sorted(en ^ zh)}")
    if missing := LOOPBACK.keys() - en:
        raise SystemExit(f"Missing loopback examples: {sorted(missing)}")

    run("go", "mod", "init", "example.org/netproxy-guides")
    (root / "compare.go").write_text(COMPARE, encoding="utf-8")
    run("go", "run", "compare.go", *sorted(en))
    run(
        "go", "get", "github.com/shubolab/netproxy/sshproxy@v0.1.0",
        "github.com/jackc/pgx/v5/pgxpool@v5.9.2",
        "github.com/redis/go-redis/v9@v9.24.1",
        "github.com/go-sql-driver/mysql@v1.11.0",
    )
    run("go", "vet", "./...")
    (root / "bin").mkdir()
    run("go", "build", "-o", "bin/", "./...")
    print(f"Verified {len(en)} matching Go examples per language ({len(en) * 2} builds).")

    for lang in ("en", "zh"):
        for name, expected in LOOPBACK.items():
            program = root / "bin" / f"{lang}-{name}"
            actual = run(str(program), timeout=15).strip()
            if actual != expected:
                raise SystemExit(f"{program.name}: expected {expected!r}, got {actual!r}")
            print(f"{program.name}: {actual}")


if __name__ == "__main__":
    with tempfile.TemporaryDirectory(prefix="netproxy-guides-") as temp:
        check(Path(temp))
