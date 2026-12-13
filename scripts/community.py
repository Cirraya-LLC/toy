"""Parse only the package ID on a GitHub issue. Never evaluate form text."""
import json
import os
from pathlib import Path
import re

# Restrict these to public GitHub owner and repository names. The generator
# also validates each ID with the exact same parser as the installer.
PACKAGE = re.compile(r"[a-zA-Z0-9][a-zA-Z0-9-]{0,38}/[a-zA-Z0-9_.-]{1,100}")


def parse(event):
    issue = event["issue"]
    if issue.get("pull_request") is not None or issue.get("state") != "open":
        return None
    match = re.fullmatch(r"toy (submit|claim):\s*(\S*)", issue["title"].strip())
    if not match:
        return None
    kind, title_id = match.groups()
    fields = re.findall(r"^### Package\s*\n+([^\n]+)", (issue["body"] or "").replace("\r", ""), re.M)
    if len(fields) > 1:
        raise ValueError("provide one package per issue")
    name = fields[0].strip() if fields else title_id
    if (title_id and name != title_id) or not PACKAGE.fullmatch(name) or name.split("/")[1] in (".", ".."):
        raise ValueError("use the same GitHub owner/repo in the title and Package field")
    review = "comment" in event
    if review and event["comment"]["body"].strip() != "/toy review " + name:
        raise ValueError("review requires the exact current owner/repo")
    return {"kind": kind, "package": name, "review": "yes" if review else "no"}


if __name__ == "__main__":
    data = parse(json.loads(Path(os.environ["GITHUB_EVENT_PATH"]).read_bytes()))
    if data:
        with open(os.environ["GITHUB_OUTPUT"], "a", encoding="utf-8") as stream:
            for key, value in data.items():
                print(f"{key}={value}", file=stream)
