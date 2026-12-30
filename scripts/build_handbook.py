#!/usr/bin/env python3
"""Build the same navigable static HopAxis guide for Pages and offline releases."""
import argparse
import hashlib
from html import escape as esc
from html.parser import HTMLParser
import json
from pathlib import Path
import posixpath
import re
import stat
import urllib.parse as url
import zipfile

from markdown_it import MarkdownIt

ROOT = Path(__file__).resolve().parents[1]
BOOK = ROOT / "handbook"
REPO = "https://github.com/Loong1996/HopAxis"
CHAPTERS = (
    ("index", "安装面板", "Install the panel"),
    ("connect", "连接第一个节点", "Connect a node"),
    ("route", "建立转发线路", "Create a route"),
    ("access", "入站访问控制", "Control access"),
    ("plans", "套餐与自助转发", "Sell self-service plans"),
    ("extensions", "插件与主题", "Apps and themes"),
    ("maintenance", "升级与回滚", "Upgrade and roll back"),
    ("recovery", "备份与迁移", "Back up and migrate"),
    ("diagnose", "故障排查", "Troubleshoot"),
    ("reference", "参考手册", "Reference library"),
)
LANG = ("zh", "en")
md = MarkdownIt("commonmark", {"html": False, "maxNesting": 40}).enable(["table", "strikethrough"])


def slug(text):
    return re.sub(r"[^\w\u4e00-\u9fff-]", "", text.strip().lower().replace(" ", "-")) or "section"


def label(token):
    return "".join(n.content for n in (token.children or []) if n.type in ("text", "code_inline", "image"))


def local(page, target):
    return posixpath.relpath(target, posixpath.dirname(page) or ".")


def chapter(lang, name):
    return ("en/" if lang == "en" else "") + name + ".html"


def resolve(source, page, ref, version, pages, files, media=False):
    parsed = url.urlsplit(ref)
    if parsed.scheme or parsed.netloc:
        if parsed.scheme not in ("https", "http", "mailto") or media:
            raise ValueError((source, ref))
        return ref
    src = posixpath.normpath(posixpath.join(posixpath.dirname(source), url.unquote(parsed.path))) if parsed.path else source
    if src.startswith(("../", "/")):
        raise ValueError((source, ref))
    suffix = ("#" + parsed.fragment) if parsed.fragment else ""
    if src in pages:
        return local(page, pages[src]) + suffix
    if src.startswith(("docs/images/", "docs/evidence/")) and Path(src).suffix.lower() in (".png", ".jpg", ".webp"):
        origin = ROOT / src
        if not origin.is_file() or origin.is_symlink() or not origin.resolve().is_relative_to((ROOT / "docs").resolve()):
            raise ValueError((source, ref))
        dest = "media/" + src[5:]
        files[dest] = origin.read_bytes()
        return local(page, dest)
    if media:
        raise ValueError(f"Unapproved image {ref} in {source}")
    return f"{REPO}/blob/{version}/" + url.quote(src) + suffix


def render(source, page, raw, lang, version, pages, files):
    lines = md.parse(raw)
    section, title, toc, tags = [], "", [], set()
    for i, token in enumerate(lines):
        if token.type == "heading_open":
            name = label(lines[i+1]).strip()
            if not title:
                title = name
            proposed = slug(name)
            anchor, count = proposed, 0
            while anchor in tags:
                count += 1
                anchor = proposed + "-" + str(count)
            tags.add(anchor)
            token.attrSet("id", anchor)
            if token.tag == "h2":
                toc.append((name, anchor))
            section.append(name)
        elif token.type == "inline":
            for child in token.children or []:
                if child.type in ("image", "link_open"):
                    image = child.type == "image"
                    attr = "src" if image else "href"
                    child.attrSet(attr, resolve(source, page, child.attrGet(attr), version, pages, files, image))
                    if image:
                        child.attrSet("loading", "lazy")
                        child.attrSet("decoding", "async")
    if not title:
        raise ValueError(f"Missing title in {source}")
    html = md.renderer.render(lines, md.options, {})
    html = html.replace("<table>", '<div class="table-wrap" tabindex="0"><table>').replace("</table>", "</table></div>")
    html = html.replace("<pre>", '<div class="snippet"><pre tabindex="0">').replace("</pre>", "</pre></div>")
    return title, toc, section, html


def wrapper(page, name, lang, title, toc, article, version):
    zh = lang == "zh"
    def t(c, e):
        return c if zh else e
    def href(path):
        return esc(local(page, path))
    def guide(target):
        return href(chapter(lang, target))
    def navrow(row):
        key = row[0]
        state = ' aria-current="page"' if name == key else ""
        return f'<a href="{guide(key)}"{state}>{t(*row[1:])}</a>'
    def move(row, prefix, cls):
        return f'<a class="{cls}" href="{guide(row[0])}"><small>{prefix}</small>{t(*row[1:])}</a>'
    nav, paging = "", ""
    for i, row in enumerate(CHAPTERS):
        group = {0: t("快速开始", "Get started"), 3: t("配置与运营", "Operations"), 6: t("维护", "Maintenance")}
        if i in group:
            nav += "<h3>" + group[i] + "</h3>"
        nav += navrow(row)
        if row[0] == name:
            if i:
                paging += move(CHAPTERS[i-1], t("← 上一篇", "← Previous"), "prev")
            if i+1 < len(CHAPTERS):
                paging += move(CHAPTERS[i+1], t("下一篇 →", "Next →"), "next")
    if name == "details":
        paging = move(CHAPTERS[-1], t("← 返回", "← Back"), "prev")
    parts = "".join(f'<a href="#{esc(h)}">{esc(n)}</a>' for n, h in toc)
    if parts:
        parts = f'<h3>{t("本页内容","On this page")}</h3>{parts}'
    other = href(chapter("en" if zh else "zh", "reference" if name=="details" else name))
    return f"""<!doctype html>
<html lang="{t('zh-CN', 'en')}" data-base="{href('index.html')[:-10]}">
<head>
<meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="referrer" content="no-referrer">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'self'; script-src 'self'; img-src 'self'; base-uri 'none'; object-src 'none'; form-action 'none'">
<title>{esc(title)} · HopAxis {version}</title>
<link rel="icon" href="{href('mark.svg')}"><link rel="stylesheet" href="{href('manual.css')}">
<script src="{href('manual.js')}" defer></script>
</head>
<body>
<a class="skip" href="#main">{t('跳到正文','Skip to content')}</a>
<header><div class="bar">
<button id="menu" aria-label="{t('章节目录','Chapters')}" aria-controls="nav" aria-expanded="false">☰</button>
<a class="brand" href="{guide('index')}"><img src="{href('mark.svg')}" width="30" height="30" alt="">HopAxis</a>
<a class="release" href="{REPO}/releases/tag/{version}">{version}</a>
<button id="search" aria-label="{t('搜索文档','Search guides')}"><svg width="18" height="18" viewBox="0 0 20 20" aria-hidden="true"><circle cx="8" cy="8" r="6"/><path d="M12 12l6 6"/></svg>
<span>{t('搜索文档','Search guides')}</span><kbd>⌘ K</kbd></button>
<a class="lang" href="{other}" lang="{t('en','zh-CN')}">{t("English","中文")}</a>
<button id="mode" aria-label="{t('切换明暗主题','Toggle appearance')}" title="{t('切换明暗主题','Toggle appearance')}">◐</button>
<a class="repo" href="{REPO}">GitHub ↗</a>
</div></header>
<div class="layout">
<nav id="nav" aria-label="{t('指南','Guide')}">{nav}
<a class="download" href="{REPO}/releases/download/{version}/HopAxis-docs.zip">{t('离线手册','Offline guide')} ↓</a></nav>
<main id="main">
<div class="trail"><a href="{guide('index')}">{t("使用指南","Handbook")}</a><i> / </i>{t("参考手册","Reference") if name=="details" else next(t(*r[1:]) for r in CHAPTERS if r[0]==name)}</div>
<article>{article}</article><footer>{paging}</footer></main>
<aside>{parts}</aside>
</div>
<dialog id="lookup" aria-label="{t('搜索文档','Search guides')}"><div class="find">
<input type="search" id="query" autocomplete="off" placeholder="{t('搜索标题、章节、环境变量…','Find a title, heading or variable…')}" aria-label="{t('关键词','Keywords')}">
<button id="dismiss">{t('关闭','Close')}</button></div><div id="results" aria-live="polite"></div></dialog>
</body></html>"""


class Integrity(HTMLParser):
    def __init__(self):
        super().__init__()
        self.targets, self.links = set(), []

    def handle_starttag(self, kind, attrs):
        values = dict(attrs)
        if "id" in values:
            if values["id"] in self.targets:
                raise ValueError(f"duplicate id {values['id']}")
            self.targets.add(values["id"])
        for key in ("href", "src"):
            if key in values:
                self.links.append(values[key])


def verify(files):
    parsed = {}
    for name, data in files.items():
        if name.endswith(".html"):
            parser = Integrity()
            parser.feed(data.decode())
            parsed[name] = parser
    bad = []
    for name, parser in parsed.items():
        for href in parser.links:
            value = url.urlsplit(href)
            if value.scheme:
                continue
            dest = name if not value.path else posixpath.normpath(posixpath.join(posixpath.dirname(name), value.path))
            if dest not in files or (value.fragment and url.unquote(value.fragment) not in parsed[dest].targets):
                bad.append((name, href))
    if bad:
        raise ValueError(f"Broken handbook links: {bad[:18]}")


def build(version):
    pages, files, search = {}, {}, []
    for lang in LANG:
        for name, *_ in CHAPTERS:
            pages[f"handbook/{lang}/{name}.md"] = chapter(lang, name)
    docs = sorted((ROOT / "docs").glob("*.md"))
    for src in docs:
        if not re.fullmatch(r"[a-z0-9-]+\.md", src.name) or src.is_symlink():
            raise ValueError(f"Unsupported source filename: {src}")
        pages["docs/" + src.name] = "reference/" + src.stem + ".html"
    for name in ("manual.css", "manual.js"):
        files[name] = (BOOK / name).read_bytes()
    files["mark.svg"] = (ROOT / "internal/dashboard/assets/logo.svg").read_bytes()
    refs = {}
    for source, page in sorted(pages.items(), key=lambda item: item[0].startswith("handbook/")):
        lang = "en" if page.startswith("en/") else "zh"
        name = "details" if source.startswith("docs/") else Path(source).stem
        if name == "reference":
            title = "参考手册" if lang == "zh" else "Reference library"
            intro = "下列中文专题可离线阅读。按标题或关键词检索，脚本、源码和外部链接需要联网。" if lang == "zh" else "The detailed reference articles are in Chinese. Search by filename or topic. External links and source files require a connection."
            toc, section = [], [title]
            items = "".join(f'<li><a href="{local(page, dest)}">{esc(label)}<small>{Path(dest).stem}</small></a></li>' for dest, label in refs.items())
            body = f'<h1>{title}</h1><p>{intro}</p><ul class="catalog">{items}</ul>'
            raw = ""
        else:
            raw = (ROOT / source).read_text(encoding="utf-8").replace("{{version}}", version)
            title, toc, section, body = render(source, page, raw, lang, version, pages, files)
            if name == "details":
                refs[page] = title
        terms = sorted(set(re.findall(r"\bHOPAXIS_[A-Z0-9_]+", raw)))
        search.append([page, title, " ".join(section + terms)])
        files[page] = wrapper(page, name, lang, title, toc, body, version).encode()
    files["topics.js"] = ("window.HopAxisTopics=" + json.dumps(search, ensure_ascii=False) + ";\n").encode()
    verify(files)
    return files


def write_zip(dest, files):
    with zipfile.ZipFile(dest, "x") as z:
        for name, data in sorted(files.items()):
            info = zipfile.ZipInfo("HopAxis-docs/" + name)
            info.external_attr = (stat.S_IFREG | 0o644) << 16
            z.writestr(info, data, zipfile.ZIP_DEFLATED, compresslevel=7)


if __name__ == "__main__":
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--out", required=True, type=Path)
    ap.add_argument("--version", required=True)
    ap.add_argument("--zip", type=Path)
    args = ap.parse_args()
    if not re.fullmatch(r"v2\.\d{1,4}\.\d{1,4}", args.version):
        ap.error("Use a stable v2.x.y version")
    files = build(args.version)
    args.out.mkdir(parents=True, exist_ok=True)
    if args.out.is_symlink() or any(args.out.iterdir()):
        ap.error("Choose an empty output directory")
    for name, data in files.items():
        dest = args.out / name
        dest.parent.mkdir(parents=True, exist_ok=True)
        dest.write_bytes(data)
    if args.zip:
        write_zip(args.zip, files)
        print(hashlib.sha256(args.zip.read_bytes()).hexdigest(), args.zip.name)
    print("Verified", sum(p.endswith(".html") for p in files), "pages and", len(files), "files")
