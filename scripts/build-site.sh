#!/usr/bin/env bash
# Two jobs:
#   1. Copy index/toy-index.json to site/index.json (**the same bytes** — never hand-copy
#      a second version; the two would inevitably drift, and drift means the site lists
#      packages that cannot be installed).
#   2. Generate three static pages from site/index.template.html + site/i18n.json
#      (English at the site root, Simplified Chinese at /zh-Hans/, Traditional at /zh-Hant/).
#      **No hand-maintaining three HTML files** (they would drift), and **no pure
#      client-side switching** either: with JS disabled only one language would survive,
#      SEO would only ever see one, and this site's no-JS degradation is tested.
#
# Published by .github/workflows/pages.yml to GitHub Pages at https://toy.cirraya.com.
set -euo pipefail

cd "$(dirname "$0")/.."

src=index/toy-index.json
dst=site/index.json

[ -f "$src" ] || { echo "✗ cannot find $src"; exit 1; }

# Validate before copying: better to publish nothing than to publish an index that blows
# up in the client that downloads it.
read -r version packages < <(
  python3 - "$src" <<'PY'
import json, sys
d = json.load(open(sys.argv[1], encoding="utf-8"))
print(d.get("version"), len(d.get("packages") or []))
PY
)

[ "$version" = "1" ]  || { echo "✗ $src has version $version, not 1"; exit 1; }
[ "$packages" -gt 0 ] || { echo "✗ $src holds no packages at all"; exit 1; }

cp "$src" "$dst"
cmp -s "$src" "$dst" || { echo "✗ bytes differ after the copy"; exit 1; }

echo "✓ $dst — version $version, $packages entries, byte-identical to $src"

python3 -B scripts/build_site.py
