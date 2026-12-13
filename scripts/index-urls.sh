#!/usr/bin/env bash
# HEAD every download URL in the index, for every platform each entry declares.
#
# index-check.sh is the stronger check -- it installs, runs and removes -- but it
# can only do that for the platform it is running on. This one covers every
# platform an entry claims, which is where a whole class of breakage lives: an
# entry generated and probed on linux can point at a darwin asset that does not
# exist, and nothing notices until a mac user tries it. That is exactly how the
# mikefarah/yq entry was broken on 5 of its 6 platforms.
#
# A 200 only says the bytes are there. It says nothing about whether they run, or
# whether the path on the right of [bin] is right inside that archive.
#
# Two kinds of missing file are upstream's, not the entry's, and are listed rather than
# counted: a release that went out half built (a workflow run on its tag failed or was
# cancelled -- toy installs the release before it), and an entry whose failure an open
# upstream issue in index/upstream-issues.txt already explains. Both are asked through
# toy-index, which may use GitHub's API; toy may not.
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
INDEX="$ROOT/index/toy-index.json"
ONLY=""
HEALTH=""
while [ $# -gt 0 ]; do
  case "$1" in
    --health) [ $# -ge 2 ] || exit 2; HEALTH="$2"; shift 2 ;;
    --index) INDEX="$2"; shift 2 ;;
    --only)  ONLY="$2";  shift 2 ;;
    -h|--help) echo "usage: index-urls.sh [--health FILE] [--index PATH] [--only id[,id...]]"; exit 0 ;;
    *) echo "unknown option: $1" >&2; exit 2 ;;
  esac
done
[ -f "$INDEX" ] || { echo "no index at $INDEX" >&2; exit 2; }
INDEX="$(cd "$(dirname "$INDEX")" && pwd)/$(basename "$INDEX")"

TOY="$(mktemp -d)/toy"
( cd "$ROOT" && go build -o "$TOY" ./cmd/toy ) || exit 2
TOYINDEX="$(dirname "$TOY")/toy-index"
( cd "$ROOT" && go build -o "$TOYINDEX" ./cmd/toy-index ) || exit 2
HOME_DIR="$(mktemp -d)"
trap 'rm -rf "$HOME_DIR" "$(dirname "$TOY")"' EXIT
export TOY_HOME="$HOME_DIR"
# Only the index under test: toy comes configured with the published one, which would
# otherwise answer first for every entry already live (same as index-check.sh).
"$TOY" index rm default >/dev/null 2>&1 || true
"$TOY" index add local "$INDEX" >/dev/null 2>&1 || { echo "cannot configure $INDEX" >&2; exit 2; }

HEALTH="$HEALTH" TOY="$TOY" TOYINDEX="$TOYINDEX" LIST="$ROOT/index/upstream-issues.txt" INDEX="$INDEX" ONLY="$ONLY" python3 - <<'PY'
import json, os, subprocess, sys, tomllib
from concurrent.futures import ThreadPoolExecutor

toy, index, only = os.environ["TOY"], os.environ["INDEX"], os.environ["ONLY"]
toyindex, upstream_list = os.environ["TOYINDEX"], os.environ["LIST"]

def ask(*args):
    return subprocess.run([toyindex, "upstream", *args], capture_output=True, text=True).stdout.strip()
wanted = {s.strip().lower() for s in only.split(",") if s.strip()}
pkgs = json.load(open(index))["packages"]
if wanted:
    pkgs = [p for p in pkgs if p["id"].lower() in wanted]

report = open(os.environ["HEALTH"], "w", encoding="utf-8") if os.environ["HEALTH"] else None
def record(plat, status, issue=""):
    if report:
        print(p["id"], plat, status, actual, tag if actual != tag else "", issue, "", sep="\t", file=report)
ok = bad = 0
no_platform = []
fails = []
excused = []   # (id, platforms, why, link): missing for a reason that is upstream's
# Keep a single bounded pool. Consume each package's results in platform
# order so the report is reproducible on both runners.
pool = ThreadPoolExecutor(max_workers=3)
for p in pkgs:
    tf = p.get("toyfile", "")
    tmpl = tomllib.loads(tf).get("artifact", {})
    if not tmpl:
        # A pointer entry: the toyfile lives upstream and this check cannot see it.
        no_platform.append(p["id"])
        continue
    r = subprocess.run([toy, "info", "--json", p["id"]], capture_output=True, text=True)
    try:
        info = json.loads(r.stdout)
    except (ValueError, TypeError):
        actual = tag = ""
        for plat in tmpl:
            record(plat, "failed")
        fails.append((p["id"], "-", "could not resolve a version"))
        bad += 1
        continue
    tag, ver = info.get("tag", ""), info.get("version", "")
    owner, repo = p["source"].split(":", 1)[1].split("/", 1)

    def check(tag, ver):
        def probe(pair):
            plat, t = pair
            asset = t.replace("{version}", ver).replace("{tag}", tag)
            url = f"https://github.com/{owner}/{repo}/releases/download/{tag}/{asset}"
            code = subprocess.run(
                ["curl", "-sSIL", "--max-time", "30", "-o", "/dev/null", "-w", "%{http_code}", url],
                capture_output=True, text=True).stdout.strip()
            return plat, code, asset
        return list(pool.map(probe, sorted(tmpl.items())))

    actual = tag
    results = check(tag, ver)
    # The client's fallback, mirrored: when nothing the newest tag should have is there,
    # it installs the release the forge marks as latest (insPerformOrPrevious). Check
    # that release instead, or every repo that tags a line it never releases fails here
    # while installing fine.
    if results and all(code == "404" for _, code, _ in results):
        loc = subprocess.run(
            ["curl", "-s", "--max-time", "30", "-o", "/dev/null", "-w", "%{redirect_url}",
             f"https://github.com/{owner}/{repo}/releases/latest"],
            capture_output=True, text=True).stdout.strip()
        latest = loc.rstrip("/").rsplit("/", 1)[-1] if "/releases/tag/" in loc else ""
        if latest and latest != tag:
            r2 = subprocess.run([toy, "info", "--json", f'{p["id"]}@{latest}'], capture_output=True, text=True)
            try:
                v2 = json.loads(r2.stdout).get("version", "")
            except Exception:
                v2 = ""
            if v2:
                print(f"  {p['id']}: {tag} has no files; checking {latest}, the release GitHub marks as latest")
                actual = latest
                results = check(latest, v2)
    missing = [plat for plat, code, _ in results if code != "200"]
    if missing:
        st = ask("release", f"{owner}/{repo}", tag)
        why, link = "", ""
        if st.startswith("incomplete "):
            why, link = f"{tag} went out half built (a release run did not finish)", st.split(" ", 1)[1]
        else:
            # A file that is not there is an entry-class failure (index-check calls a
            # 404 that); only a line for that class excuses it.
            known = ask("issue", "--list", upstream_list, p["id"]).split()
            if len(known) == 3 and known[0] in ("open", "unknown") and known[1] == "entry":
                why, link = "known upstream", known[2]
        if why:
            for plat in missing:
                record(plat, "known", link)
            excused.append((p["id"], ", ".join(missing), why, link))
            results = [r for r in results if r[1] == "200"]
    for plat, code, asset in results:
        record(plat, "download" if code == "200" else "failed")
        if code == "200":
            ok += 1
        else:
            bad += 1
            fails.append((p["id"], plat, f"HTTP {code}  {asset}"))

pool.shutdown()
if report:
    report.close()
print(f"\n════ {ok} URLs returned 200 / {bad} did not ({len(pkgs)} entries) ════")
if no_platform:
    print(f"({len(no_platform)} entries carry no inline toyfile, so their assets cannot be checked here)")
if excused:
    print("missing, but upstream's to fix (not counted):")
    for pid, plats, why, link in excused:
        print(f"  ! {pid}  {plats}  {why}  {link}")
for pid, plat, why in fails:
    print(f"  ✗ {pid}  {plat}  {why}")
sys.exit(1 if bad else 0)
PY
