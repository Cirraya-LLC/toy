"""Produce the public, display-only report from full index check runs."""
import argparse
import hashlib
import json
import re
from datetime import datetime, timezone
from pathlib import Path

PLATFORM = re.compile(r"(?:linux|darwin)/[a-z0-9_]+(?:/[a-z0-9_]+)?")
LINK = re.compile(r"https://github\.com/[\w.-]+/[\w.-]+/(?:issues|actions/runs)/[0-9]+")
RUNNER = re.compile(r"[a-zA-Z0-9_.-]{1,40}")
TAG = re.compile(r"[a-zA-Z0-9_.+-]{0,100}")
# Runtime observations take precedence over link probes. An error on either
# runner wins a tie, so a second successful URL probe cannot hide a failure.
STATES = {"download": 1, "tested": 2, "fallback": 3, "known": 4, "failed": 5}


def digest(package):
    parts = [package["id"], package["source"], package.get("toyfile", "")]
    return hashlib.sha256("\n".join(parts).encode()).hexdigest()


def collect(packages, inputs, checked_at, run_id):
    records = {p["id"]: {"digest": digest(p), "platforms": {}} for p in packages}
    ranks = {}
    for path in sorted(inputs.glob("*.tsv")):
        runtime = path.name.startswith("runtime-")
        if not runtime and not path.name.startswith("urls-"):
            continue
        for row in path.read_text(encoding="utf-8").splitlines():
            parts = row.split("\t")
            if len(parts) != 7:
                raise ValueError(f"malformed health row in {path.name}")
            name, platform, state, tag, fallback, link, runner = parts
            if name not in records or not PLATFORM.fullmatch(platform):
                raise ValueError(f"unexpected package or platform in {path.name}")
            if state == "skip":
                continue
            if state not in STATES or (state in ("tested", "fallback") and not runtime):
                raise ValueError(f"unexpected observation in {path.name}")
            if not TAG.fullmatch(tag) or not TAG.fullmatch(fallback):
                raise ValueError(f"invalid release tag in {path.name}")
            observation = {"status": state}
            if tag:
                observation["tag"] = tag
            if fallback:
                observation["fallback_from"] = fallback
            if LINK.fullmatch(link):
                observation["issue"] = link
            if runtime and RUNNER.fullmatch(runner):
                observation["runner"] = runner
            by_platform = records[name]["platforms"]
            rank = (int(runtime), STATES[state])
            if rank <= ranks.get((name, platform), (-1, 0)):
                continue
            ranks[name, platform] = rank
            by_platform[platform] = observation
    if not ranks:
        raise ValueError("no observations to publish")
    return {"version": 1, "checked_at": checked_at, "run_id": run_id,
            "packages": {k: v for k, v in records.items() if v["platforms"]}}


def for_site(packages, report):
    # New, modified or delisted entries cannot inherit a previous result.
    if report.get("version") != 1:
        raise ValueError("unsupported report version")
    # Project the public schema again when reusing a cached report. Keep stale
    # data visible, but drop unknown fields (including raw workflow output).
    public = {"version": 1, "packages": {}}
    if not report.get("packages") and not report.get("checked_at"):
        return public
    stamp = datetime.fromisoformat(report["checked_at"].replace("Z", "+00:00"))
    if stamp.tzinfo is None:
        raise ValueError("health report timestamp requires a timezone")
    public["checked_at"] = stamp.astimezone(timezone.utc).isoformat(timespec="seconds")
    run_id = report.get("run_id")
    if isinstance(run_id, int) and run_id > 0:
        public["run_id"] = run_id
    for package in packages:
        name = package["id"]
        row = report["packages"].get(name, {})
        if row.get("digest") != digest(package):
            continue
        platforms = {}
        for platform, sample in row.get("platforms", {}).items():
            status = sample.get("status")
            if not PLATFORM.fullmatch(platform) or status not in STATES:
                continue
            clean = {"status": status}
            for key, pattern in (("tag", TAG), ("fallback_from", TAG), ("issue", LINK),
                                 ("runner", RUNNER)):
                value = sample.get(key)
                if isinstance(value, str) and value and pattern.fullmatch(value):
                    clean[key] = value
            platforms[platform] = clean
        if platforms:
            public["packages"][name] = {"digest": row["digest"], "platforms": platforms}
    return public


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("inputs", type=Path)
    parser.add_argument("output", type=Path)
    parser.add_argument("--run-id", type=int)
    parser.add_argument("--index", type=Path, default=Path("index/toy-index.json"))
    args = parser.parse_args()
    pkgs = json.loads(args.index.read_bytes())["packages"]
    now = datetime.now(timezone.utc).isoformat(timespec="seconds")
    result = collect(pkgs, args.inputs, now, args.run_id)
    args.output.parent.mkdir(parents=True, exist_ok=True)
    args.output.write_text(json.dumps(result, sort_keys=True, separators=(",", ":")) + "\n")
    print(f"Health report covers {len(result['packages'])} packages")
