"""Render the multilingual static catalog. Run from the repository root."""
import html
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tomllib
from datetime import datetime, timedelta, timezone
from urllib.parse import urlencode

from health import for_site, LINK

LANGS = ["en", "zh-Hans", "zh-Hant"]          # the first is the default, served at the site root
OUT   = {"en": ".", "zh-Hans": "zh-Hans", "zh-Hant": "zh-Hant"}
# hreflang wants fully qualified URLs; the language switcher and everything else stay
# relative, so a local preview still navigates locally.
SITE  = "https://toy.cirraya.com"
# Endonyms on purpose: a reader looking for their own language scans for the name written
# in that language, not for an English label they may not read.
NAME  = {"en": "English", "zh-Hans": "简体", "zh-Hant": "繁體"}
HREF  = {l: "/" if OUT[l] == "." else "/" + OUT[l] + "/" for l in LANGS}
# Shared routes precede the individual detail pages.
PAGES = {"home": ("index.template.html", ""), "packages": ("packages.template.html", "packages/")}
TOP   = 12   # packages shown on the home page; the rest are one link away

i18n = json.load(open("site/i18n.json", encoding="utf-8"))
index = json.load(open("site/index.json", encoding="utf-8"))

# All three languages must be present — a missing string fails the whole build rather
# than shipping a page with holes in it.
for k, v in i18n.items():
    if k.startswith("_"):
        continue
    missing = [l for l in LANGS if not (isinstance(v, dict) and v.get(l))]
    if missing:
        sys.exit(f"✗ {k} in i18n.json is missing {missing}")

def esc(s):
    return html.escape(s, quote=True)

# {{>name}} pulls in site/partials/name.html, so both pages share one header and footer
# instead of two copies that drift.
def include(tpl):
    return re.sub(r"\{\{>(\w+)\}\}",
                  lambda m: open(f"site/partials/{m.group(1)}.html", encoding="utf-8").read(), tpl)

# ---- the package list, written into the pages at build time --------------------------
#
# These rows come from site/index.json, the very bytes the same build has just copied
# and checked, and both are published in the same deploy -- so the list cannot drift
# from the index, which is what kept it out of the HTML before (it used to be fetched
# at runtime). Written out, every package is on the page without JavaScript and for
# search engines too; app.js only filters and sorts what is already there.

UPSTREAM = {"github": "github.com", "gitlab": "gitlab.com", "codeberg": "codeberg.org"}

def upstream(source):
    m = re.fullmatch(r"([a-z]+):([^/\s]+/[^/\s]+)", source or "")
    if m and m.group(1) in UPSTREAM:
        return f"https://{UPSTREAM[m.group(1)]}/{m.group(2)}"
    return source if (source or "").startswith("https://") else ""


FORGE = "https://github.com/Cirraya-LLC/toy"
ISSUES = FORGE + "/issues/new?"
CATEGORIES = json.loads(Path("internal/index/categories.json").read_bytes())
NOW = datetime.now(timezone.utc)
PACKAGES = sorted(index["packages"], key=lambda p: (-(p.get("stars") or 0), p["id"].lower()))


def valid_id(name):
    # The ID becomes a directory name and a copyable shell argument.
    return (re.fullmatch(r"[A-Za-z0-9_.-]{1,100}/[A-Za-z0-9_.-]{1,100}", name)
            and not name.startswith("-") and not {".", ".."}.intersection(name.split("/")))


def dates():
    # One walk over just the index diff. A source archive or shallow clone
    # has no reliable dates; in that case leave them unknown.
    try:
        if subprocess.check_output(["git", "rev-parse", "--is-shallow-repository"],
                                   stderr=subprocess.DEVNULL).strip() != b"false":
            return {}
        history = subprocess.check_output(
            ["git", "log", "--format=@%ct", "-U0", "--no-renames", "--", "index/toy-index.json"],
            text=True, errors="replace")
    except (OSError, subprocess.CalledProcessError):
        return {}
    added = {}
    for line in history.splitlines():
        if re.fullmatch(r"@\d+", line):
            when = datetime.fromtimestamp(int(line[1:]), timezone.utc)
        elif m := re.match(r'^\+\s+"id"\s*:\s*"([^"]+)"', line):
            added[m[1]] = when  # newest-first git log: retain the first addition
    return added


def categories(p):
    desc = " ".join([p["id"].split("/")[1], p.get("desc", ""), *p.get("tags", [])])
    words = set(re.findall(r"[^\W_]+", desc.lower()))
    return sorted(k for k, terms in CATEGORIES.items() if words.intersection(terms)) or ["other"]


def write_json(name, value):
    Path("site", name).write_text(json.dumps(value, sort_keys=True, separators=(",", ":")) + "\n")


def metadata():
    featured = {s.strip() for s in Path("index/featured.txt").read_text().splitlines()
                if s.strip() and not s.startswith("#")}
    added = dates()
    output = {}
    ids = set()
    for p in PACKAGES:
        name = p["id"]
        if not valid_id(name) or name.lower() in ids:
            sys.exit(f"invalid or duplicate ID {name!r}")
        ids.add(name.lower())
        output[name] = {"featured": name in featured}
        if name in added:
            output[name]["added_at"] = added[name].isoformat(timespec="seconds")
    write_json("catalog.json", {"version": 1, "packages": output})
    return output


def load_health():
    source = Path(os.environ.get("TOY_HEALTH_REPORT", "report/health.json"))
    if source.is_file():
        report = for_site(PACKAGES, json.loads(source.read_bytes()))
    else:
        report = {"version": 1, "packages": {}}
    write_json("health.json", report)
    return report


META = metadata()
HEALTH = load_health()
CHECKED = HEALTH.get("checked_at", "")
FRESH = CHECKED and (NOW - timedelta(hours=72) <= datetime.fromisoformat(CHECKED) <= NOW + timedelta(minutes=5))


def facts(p):
    ident = p["id"]
    tf = tomllib.loads(p.get("toyfile", ""))
    names = sorted(tf.get("bin") or tf.get("script") or {})
    builds = sorted(tf.get("artifact", {}))
    oses = {"macos" if key.startswith("darwin/") else "linux" for key in builds}
    platforms = {"/".join(key.split("/")[:2]) for key in builds}
    if tf.get("script"):
        oses = {"linux", "macos"}
        platforms.add("script")
    checks = HEALTH["packages"].get(ident, {}).get("platforms", {})
    added = META[ident].get("added_at", "")
    collections = []
    if META[ident]["featured"]:
        collections.append("picks")
    if added and NOW - timedelta(days=7) <= datetime.fromisoformat(added) <= NOW:
        collections.append("new")
    if 0 < p.get("stars", 0) < 5000:
        collections.append("gems")
    tested = [k for k, v in checks.items() if v["status"] in ("tested", "fallback")]
    if FRESH and tested:
        collections.append("tested")
    return {"commands": names, "display": names[0] if names else ident.split("/")[1],
            "builds": builds, "oses": sorted(oses), "platforms": sorted(platforms | oses),
            "licence": tf.get("license", ""), "categories": categories(p),
            "checks": checks, "added": added[:10], "collections": collections, "tested": tested}


FACTS = {p["id"]: facts(p) for p in PACKAGES}


def link(href, label, cls=""):
    return f'<a class="{cls}" href="{esc(href)}">{esc(label)}</a>'


def origin(p, t):
    style, key = ("inline", "js_inline") if p.get("toyfile") else ("own", "pkgs_own")
    return (f'<span class="tag-{style}" title="{esc(t(key + "_title"))}">'
            f'{esc(t(key + "_tag"))}</span>')


def row(p, t, base):
    name = p["id"]
    f = FACTS[name]
    path = f"{base}p/{name}/"
    stars = int(p.get("stars", 0))
    line = "toy install " + name
    hay = [name, *f["commands"], p.get("desc", ""), *p.get("tags", []), *f["categories"]]
    data = {
        "id": name.lower(), "name": f["display"].lower(), "stars": str(stars),
        "hay": " ".join(hay).lower(), "os": " ".join(f["platforms"]),
        "commands": " ".join(f["commands"]).lower(), "added": f["added"],
        "category": " ".join(f["categories"]), "collection": " ".join(f["collections"]),
        "tested": " ".join(f["tested"]) if FRESH else "",
    }
    attrs = " ".join(f'data-{k}="{esc(v)}"' for k, v in data.items())
    meta = [t("pkgs_os_" + k) for k in f["oses"]] or [t("pkgs_os_unknown")]
    if f["licence"]:
        meta.append(f["licence"])
    meta += [t("category_" + k) for k in f["categories"][:2]]
    badges = "".join(f"<span>{esc(label)}</span>" for label in meta)
    for state in ("failed", "known", "fallback"):
        if any(v["status"] == state for v in f["checks"].values()):
            badges += f'<span class="attention">{esc(t("health_" + state))}</span>'
            break
    star_text = f'<span class="pkg-stars">★ {stars:,}</span>' if stars else ""
    return (f'<li class="pkg" {attrs}>'
            f'<div class="pkg-head">{link(path, f["display"], "pkg-cmd")}'
            f'{link(path, name, "pkg-id")}{origin(p,t)}{star_text}</div>'
            f'<p class="pkg-desc" dir="auto">{esc(p.get("desc", ""))}</p>'
            f'<div class="pkg-meta">{badges}</div>'
            f'<div class="pkg-foot"><pre><code>{esc(line)}</code></pre>'
            f'<button class="copy" data-copy="{esc(line)}" aria-label="{esc(t("js_copy_aria")+line)}">'
            f'{esc(t("js_copy"))}</button>{link(path, t("details")+" →", "details-link")}</div></li>')


def rows(pkgs, t, home=False):
    attrs = "" if home else ' id="pkglist"'
    base = "packages/" if home else "./"
    return f'<ul class="pkgs"{attrs}>' + "".join(row(p, t, base) for p in pkgs) + "</ul>"


def checks(f, t):
    platforms = sorted(set(f["builds"]) | set(f["checks"]))
    if not platforms:
        return f'<p class="fine">{esc(t("health_unverified"))}</p>', ""
    heading = "".join(f'<th scope="col">{esc(t("health_"+key))}</th>' for key in ("platform", "status", "tag"))
    lines = []
    for platform in platforms:
        sample = f["checks"].get(platform, {})
        state = sample.get("status", "unverified")
        label = esc(t("health_" + state))
        tag = sample.get("tag", "")
        if sample.get("fallback_from"):
            tag = sample["fallback_from"] + " → " + tag
        if sample.get("runner"):
            label += " · " + esc(sample["runner"])
        issue = sample.get("issue", "")
        if LINK.fullmatch(issue):
            label += " · " + link(issue, t("health_issue")+" ↗")
        platform_html = esc(platform).replace("/", "/<wbr>")
        lines.append(f'<tr><th scope="row">{platform_html}</th><td class="state-{state}">{label}</td>'
                     f'<td>{esc(tag or "—")}</td></tr>')
    caption = ""
    if f["checks"] and CHECKED:
        caption = esc(t("health_checked") + " " + CHECKED.replace("T", " ").replace("+00:00", " UTC"))
        if not FRESH:
            caption += " · " + esc(t("health_stale"))
        if HEALTH.get("run_id"):
            caption += " · " + link(f'{FORGE}/actions/runs/{int(HEALTH["run_id"])}', t("health_run")+" ↗")
    return (f'<table class="checks"><thead><tr>{heading}</tr></thead>'
            f'<tbody>{"".join(lines)}</tbody></table>'), caption


def detail(p, t):
    name = p["id"]
    f = FACTS[name]
    line = "toy install " + name
    url = upstream(p["source"])
    issue_links = [
        ("good", ISSUES + urlencode({"template": "feedback.yml", "package": name, "title": "recommend: "+name})),
        ("bad", ISSUES + urlencode({"template": "stale-entry.yml", "package": name, "title": "stale entry: "+name})),
        ("claim", ISSUES + urlencode({"template": "claim.yml", "package": name, "title": "toy claim: "+name})),
        ("report", FORGE + "/blob/main/SECURITY.md#6-reporting-a-vulnerability"),
        ("delist", ISSUES + urlencode({"template": "delist.yml", "package": name, "title": "delist: "+name})),
    ]
    table, caption = checks(f, t)
    raw = {"origin": origin(p, t), "checks": table, "health_caption": caption,
           "source_link": link(url, p["source"]+" ↗") if url else esc(p["source"]),
           "community_links": "".join(link(href, t("feedback_"+key)) for key, href in issue_links)}
    txt = {"pkg_id": name, "pkg_desc": p.get("desc", ""), "install_cmd": line,
           "copy_label": t("js_copy_aria")+line, "added": f["added"] or t("detail_unknown"),
           "origin_note": t("detail_inline" if p.get("toyfile") else "detail_author"),
           "commands": ", ".join(f["commands"]) or t("detail_see_upstream"),
           "license": f["licence"] or t("detail_see_upstream"),
           "category_names": " · ".join(t("category_"+k) for k in f["categories"])}
    return raw, txt


def render(page, template, sub, lang, pkg=None):
    n = str(len(PACKAGES))
    def t(k):
        return i18n[k][lang].replace("{n}", n)
    depth = sub.count("/")
    home = "../" * depth if depth else "./"
    pkgs = "./" if page == "packages" else home+"packages/"
    a = home if lang == LANGS[0] else home + "../"
    alt = "\n".join(f'<link rel="alternate" hreflang="{l}" href="{SITE}{HREF[l]}{sub}">' for l in LANGS)
    alt += f'\n<link rel="alternate" hreflang="x-default" href="{SITE}/{sub}">'
    nav = []
    for l in LANGS:
        on = ' class="is-on" aria-current="page"' if l == lang else ""
        nav.append(f'<a href="{HREF[l]}{sub}" hreflang="{l}" lang="{l}"{on}>{NAME[l]}</a>')
    js = {k[3:]: v[lang] for k, v in i18n.items() if k.startswith("js_")}
    raw = {"hreflang": alt, "langnav": ('<nav class="langnav" aria-label="%s">%s</nav>'
                                       % (esc(t("langnav_label")), "".join(nav)))}
    txt = {"a": a, "home": home, "pkgs": pkgs, "pkg_count": t("js_count_all"),
           "jsdata": json.dumps(js, ensure_ascii=False, sort_keys=True),
           "pkg_all": t("pkg_all_link"), "submit_url": ISSUES+"template=submit.yml"}
    if pkg is not None:
        markup, content = detail(pkg, t)
        raw.update(markup)
        txt.update(content, page_title=pkg["id"]+" · toy", page_desc=pkg.get("desc", ""))
    elif page == "packages":
        txt.update(page_title=t("pkgs_title"), page_desc=t("pkgs_desc"))
        raw["pkgrows"] = rows(PACKAGES, t)
        raw["category_options"] = "".join(
            f'<option value="{k}">{esc(t("category_"+k))}</option>' for k in [*CATEGORIES, "other"])
    else:
        txt.update(page_title=t("title"), page_desc=t("desc"))
        raw["pkgtop"] = rows(PACKAGES[:TOP], t, home=True)

    def expand(m):
        key = m.group(1)
        if key in raw:
            return raw[key]
        if key in txt:
            return esc(txt[key])
        return t(key) if key.endswith("_html") else esc(t(key))

    output = re.sub(r"\{\{(\w+)\}\}", expand, template)
    dest = Path("site", OUT[lang], sub, "index.html")
    dest.parent.mkdir(parents=True, exist_ok=True)
    dest.write_text(output, encoding="utf-8")


detail_template = include(Path("site/detail.template.html").read_text())
for lang in LANGS:
    for page, (file, sub) in PAGES.items():
        render(page, include(Path("site", file).read_text()), sub, lang)
    for p in PACKAGES:
        render("detail", detail_template, "packages/p/"+p["id"]+"/", lang, p)
    print(f"✓ {lang}: home, catalog and {len(PACKAGES)} package pages")
