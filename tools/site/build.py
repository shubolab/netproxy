"""Render the bilingual Markdown sources into a self-contained GitHub Pages site."""
import json
import re
import shutil
import sys
from pathlib import Path
from urllib.parse import urljoin, urlparse
from xml.etree import ElementTree as ET

from bs4 import BeautifulSoup
from jinja2 import Environment, FileSystemLoader
from markdown_it import MarkdownIt
from pygments import highlight
from pygments.formatters import HtmlFormatter
from pygments.lexers import BashLexer, GoLexer, TextLexer

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]
OUT = Path(sys.argv[1]) if len(sys.argv) == 2 else ROOT / "_site"
BASE = "/netproxy/"
DOMAIN = "https://shubolab.github.io"
REPO = "https://github.com/shubolab/netproxy"
VERSION = "v0.1.1"
API = f"https://pkg.go.dev/github.com/shubolab/netproxy@{VERSION}"
POST = DOMAIN + "/posts/pgx-proxy-cancel/"
COMPARISON = DOMAIN + "/posts/go-proxy-libraries/"
PAGES = {
    "index": ("Quick start", "快速上手"),
    "tcp-over-http": ("TCP over HTTP", "TCP 走 HTTP 代理"),
    "chain": ("Proxy chains", "代理链"),
    "curl-preproxy": ("curl --preproxy", "curl 双跳代理"),
    "http-client": ("HTTP client", "HTTP 客户端"),
    "pgx": ("PostgreSQL & pgx", "PostgreSQL 与 pgx"),
    "databases": ("Redis & MySQL", "Redis 与 MySQL"),
    "ssh": ("SSH tunnels", "SSH 隧道"),
    "forward": ("TCP port forwarding", "TCP 端口转发"),
    "http-to-socks5": ("HTTP → SOCKS5", "HTTP → SOCKS5"),
    "socks5-to-http": ("SOCKS5 → HTTP", "SOCKS5 → HTTP"),
    "authentication": ("Authentication", "代理认证"),
    "troubleshooting": ("Troubleshooting", "故障排查"),
}
GROUPS = {
    "index": ("Get started", "入门"),
    "http-client": ("Integrations", "应用接入"),
    "forward": ("Local listeners", "本地入口"),
    "authentication": ("Operations", "运行与排查"),
}
ENV = Environment(loader=FileSystemLoader(HERE), autoescape=True, trim_blocks=True, lstrip_blocks=True)
MD = MarkdownIt("commonmark", {"html": False}).enable("table")


def route(lang, slug=""):
    if not slug:
        return BASE + ("zh/" if lang == "zh" else "")
    return f"{BASE}{lang}/{'start' if slug == 'index' else slug}/"


def write(name, text):
    dest = OUT / name
    dest.parent.mkdir(parents=True, exist_ok=True)
    dest.write_text(text, encoding="utf-8")


def render_code(code, lang, zh):
    lexer = {"go": GoLexer, "sh": BashLexer, "bash": BashLexer}.get(lang, TextLexer)
    html = highlight(code, lexer(), HtmlFormatter(nowrap=True))
    label = {"sh": "Shell", "go": "Go", "text": "输出" if zh else "Output"}.get(lang, lang)
    return ENV.get_template("code.html").render(html=html, label=label, zh=zh)


def parse_page(lang, slug):
    text = (ROOT / "docs" / lang / (slug + ".md")).read_text(encoding="utf-8")
    soup = BeautifulSoup(MD.render(text), "html.parser")
    title = soup.h1.extract().get_text()
    desc = soup.p.get_text()
    soup.p["class"] = "lead"
    for a in soup.select("a[href]"):
        if a["href"].endswith(".md") and "://" not in a["href"]:
            target = Path(a["href"]).stem
            if target not in PAGES:
                raise ValueError(f"Unresolved link in {slug}: {target}")
            a["href"] = route(lang, target)
    toc = []
    for i, h in enumerate(soup.select("h2"), 1):
        anchor = re.sub(r"[^a-z0-9]+", "-", h.get_text().lower()).strip("-") if lang == "en" else ""
        h["id"] = anchor or f"section-{i}"
        toc.append((h["id"], h.get_text()))
    for table in soup.select("table"):
        table.wrap(soup.new_tag("div", **{"class": "tablebox", "tabindex": 0}))
    keywords = " ".join(soup.stripped_strings)
    for pre in soup.select("pre"):
        kind = pre.code.get("class", ["language-text"])[0].removeprefix("language-")
        fragment = render_code(pre.code.get_text(), kind, lang == "zh")
        pre.replace_with(BeautifulSoup(fragment, "html.parser"))
    return dict(slug=slug, title=title, desc=desc, toc=toc, keywords=keywords, body=str(soup), text=text)


def build():
    urls, search, full = [], [], ["# netproxy " + VERSION]
    listing = ["# netproxy", "", "> Go library for TCP proxy chains with SOCKS5, HTTP CONNECT, HTTPS proxies and SSH tunnels.", "",
               f"- [Go API]({API})", f"- [Source]({REPO})", f"- [All guides in Markdown]({DOMAIN}{BASE}llms-full.txt)"]
    for lang in ("en", "zh"):
        zh = lang == "zh"
        names = {k: v[zh] for k, v in PAGES.items()}
        groups = {k: v[zh] for k, v in GROUPS.items()}
        files = {p.stem for p in (ROOT / "docs" / lang).glob("*.md")}
        if files != set(PAGES):
            raise ValueError(f"Check the navigation for {lang}: {sorted(files ^ set(PAGES))}")
        pages = [parse_page(lang, slug) for slug in PAGES]
        pages.insert(0, dict(slug="", title="Go TCP 代理库与多级代理链" if zh else "TCP proxy chains for Go",
            desc=("通过 SOCKS5、HTTP CONNECT、HTTPS 代理和 SSH 跳板机建立 TCP 连接。查看可运行的 Go 示例、pgx 接入与端口转发指南。" if zh else
                  "Compose TCP connections through SOCKS5, HTTP CONNECT, HTTPS proxies and SSH with net.Conn and DialContext. Run Go examples and integrate pgx or net/http.")))
        listing.extend(["", "## 中文指南" if zh else "## English guides", ""])
        for i, page in enumerate(pages):
            slug = page["slug"]
            url = route(lang, slug)
            urls.append(DOMAIN + url)
            if slug:
                source = f"markdown/{lang}/{slug}.md"
                # Absolute Markdown links also work for readers outside the site.
                md = re.sub(r"\]\(([a-z0-9-]+)\.md\)", lambda m: "](" + DOMAIN + route(lang, m[1]) + ")", page["text"])
                write(source, md)
                listing.append(f"- [{page['title']}]({DOMAIN}{url})")
                full.append(md)
                search.append(dict(url=url, lang=lang, label=names[slug], title=page["title"], desc=page["desc"],
                                   keywords=slug + " " + page["keywords"]))
            template = ENV.get_template("guide.html" if slug else "home.html")
            html = template.render(**page, lang=lang, zh=zh, names=names, groups=groups, base=BASE,
                canonical=DOMAIN + url, url=route, repo=REPO, api=API, version=VERSION,
                post=POST + ("" if zh else "en/"), domain=DOMAIN,
                comparison=COMPARISON + ("" if zh else "en/"),
                previous=pages[i-1]["slug"] if i > 1 else None,
                following=pages[i+1]["slug"] if i+1 < len(pages) else None,
                code=lambda s, k: render_code(s, k, zh))
            write(url.removeprefix(BASE) + "index.html", html)
    write("en/index.html", f'<html lang="en"><title>netproxy</title><link rel="canonical" href="{DOMAIN}{BASE}"><meta http-equiv="refresh" content="0;url={BASE}"><a href="{BASE}">netproxy</a></html>')
    write("search.json", json.dumps(search, ensure_ascii=False))
    write("llms.txt", "\n".join(listing) + "\n")
    write("llms-full.txt", "\n\n".join(full))
    write(".nojekyll", "")
    write("404.html", f'<html lang="en"><title>Page not found</title><h1>404</h1><a href="{BASE}">netproxy · English</a> / <a href="{BASE}zh/">中文</a></html>')
    for asset in HERE.glob("assets/*"):
        shutil.copyfile(asset, OUT / asset.name)
    xml = ET.Element("urlset", xmlns="http://www.sitemaps.org/schemas/sitemap/0.9")
    for loc in urls:
        ET.SubElement(ET.SubElement(xml, "url"), "loc").text = loc
    ET.indent(xml)
    write("sitemap.xml", ET.tostring(xml, encoding="unicode"))
    for url in urls:
        path = url.removeprefix(DOMAIN + BASE)
        page = BeautifulSoup((OUT / path / "index.html").read_text(encoding="utf-8"), "html.parser")
        if len(page.select("h1")) != 1 or page.select_one('link[rel="canonical"]')["href"] != url:
            raise ValueError(f"Invalid heading or canonical at {url}")
        for a in page.select("a[href],link[href],script[src]"):
            dest = urlparse(urljoin(url, a.get("href") or a["src"]))
            if dest.netloc == "shubolab.github.io" and dest.path.startswith(BASE):
                local = OUT / dest.path.removeprefix(BASE)
                if local.is_dir():
                    local /= "index.html"
                if not local.exists() or (dest.fragment and dest.path == BASE + path and not page.find(id=dest.fragment)):
                    raise ValueError(f"Broken link at {url}: {dest.geturl()}")
    print(f"Verified {len(urls)} pages, {len(search)} bilingual search entries and local links.")


if __name__ == "__main__":
    build()
