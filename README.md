# toy

[![ci](https://github.com/Cirraya-LLC/toy/actions/workflows/ci.yml/badge.svg)](https://github.com/Cirraya-LLC/toy/actions/workflows/ci.yml)

**Install the small tools nobody packages for you. Nothing is executed at install time.**

```bash
toy install github:Cirraya-LLC/TinyServe   # know where the repo is? install it
tinyserve                                  # it just works
```

If all you remember is a command name, try `toy search rg` or `toy install rg`.
The [catalog](https://toy.cirraya.com/packages/) and the terminal use the same public
index. Direct host installs still work with no index configured.

[Install toy](#installing-toy-itself) · [Browse packages](#find-a-tool) ·
[Manage versions](#manage-versions) · [Move to a new machine](#move-to-a-new-machine) ·
[Submit a project](#community)

---

## Why

Because getting a small tool into someone else's hands is absurdly long today.

Debian means waiting out a 2–3 year release cycle, and
[packaging anything non-trivial can eat five days of your life](https://news.ycombinator.com/item?id=26211842).
Homebrew core means review. Opening a tap means
[running a stranger's Ruby on other people's machines](https://docs.brew.sh/Taps) —
which is exactly why Homebrew 6.0 had to bolt on Tap Trust.

So everyone falls back to `curl | bash` and hands the whole machine to a script nobody read.

toy's answer is to cut both ends off: **publishing is 8 lines of toml, and installing
executes nothing.**

## Two rules that will never change

**1. No code runs at install time.**
No install, no postinstall, no build, no hooks. Not one.
toy downloads, verifies the hash, extracts, and creates a symlink. That's the whole verb list.

This isn't laziness, it's the reason the project exists. The Shai-Hulud worm that ate
700+ npm packages spread through `preinstall` hooks. A distributor with no hook mechanism
at all doesn't have that attack surface to defend.

**2. Packages have no dependencies on each other.**
Every toy is one self-contained binary or one single-file script. No dependency graph
means no dependency hell, and no left-pad.

## Publishing a tool

Drop a `toy.toml` at the root of your repo:

```toml
name    = "tinyserve"
desc    = "a tiny single-binary HTTP file server, stub HTTP server and TCP port forwarder"
license = "MIT"

[bin]
tinyserve = "tinyserve"

[artifact]
"linux/amd64"  = "tinyserve-{version}-linux-amd64.tar.gz"
"linux/arm64"  = "tinyserve-{version}-linux-arm64.tar.gz"
"darwin/amd64" = "tinyserve-{version}-darwin-amd64.tar.gz"
"darwin/arm64" = "tinyserve-{version}-darwin-arm64.tar.gz"
```

That is [TinyServe](https://github.com/Cirraya-LLC/TinyServe)'s actual `toy.toml`, minus
comments. Push a tag, cut a release. **Done.**

Already using goreleaser? You don't have to write that file by hand:

```bash
toy init          # reads the asset filenames in ./dist and works the toy.toml out backwards
```

It rewrites the version into a `{version}` placeholder, computes `[sha256]` for you
(which upgrades the install side from trust-on-first-use to enforced verification), and
says outright at the end which parts are guesses — especially the right-hand side of
`[bin]`, the in-package path, which you'll have to fix if your archive has subdirectories
(`bin/` and friends). The case where the whole tree is wrapped in a single top-level
directory (cargo-dist's `tool-1.2.3-x86_64-unknown-linux-musl/`) needs no attention:
that layer gets stripped at extraction time. It will not overwrite an existing `toy.toml`.

No URL, no version, no host name — so the next release doesn't touch this file at all.
No registration, no review queue, nobody's permission.

```bash
toy install github:you/your-tool   # anyone can install it right now
```

Want to be searchable? Send one entry to an index. Run `toy keygen` once and you can sign
your own entries. **Both steps are optional.**

### Platform keys: two segments is enough, add a third when you need it

`[artifact]` keys are normally just `GOOS/GOARCH`. But `linux/amd64` says nothing about
libc, and a glibc build dropped into Alpine reports `not found` — with the file sitting
right there. So a key may carry one more segment, and toy tries candidates **from most
specific to most generic**, installing the first hit:

| Your machine | Tried in order |
| --- | --- |
| Ordinary Linux (glibc) | `linux/amd64/gnu` → `linux/amd64` |
| Alpine (musl) | `linux/amd64/musl` → `linux/amd64` |
| Apple Silicon | `darwin/arm64` → `darwin/amd64` (Rosetta 2) |
| Raspberry Pi 3 / Zero | `linux/armv7` / `linux/armv6` → `linux/arm` |

**As an author you can ignore all of this**: write `linux/amd64` and be done, which is what
the vast majority of projects do — a bare `linux/amd64` is almost always a glibc build.
You only need that extra `"linux/amd64/musl"` line if you **actually ship both** glibc and
musl binaries.

**When the thing installed wasn't built for this machine, toy says so** — Rosetta costs you
speed, and a glibc build on a musl box simply won't start. The reverse case stays quiet:
a package that only declares two-segment keys landing on ordinary Linux gets no extra noise,
because that build *is* the one meant for you.

## toy tells you who you're trusting

```
✓ signed · key a3f9… · registered in index community (this is not proof of github/Cirraya-LLC)
· source github.com/Cirraya-LLC · unsigned  you're trusting GitHub's account system
⚠ packaging instructions from the index · bytes come from the author's release, but which asset and which command name come from the index
⚠ unsigned · first install, sha256 pinned   you trusted nothing, but a content change gets stopped
```

A checksum mismatch means the install is refused. A changed public key or hash warns loudly
and stops. The model is copied straight from SSH's `known_hosts`.

**"✓ signed" proves continuity, not identity.** Anyone can fork an index, anyone can send a
PR, so there is no binding whatsoever between that public key and a GitHub account — someone
can fork an index, re-sign the same `id` with **their own** key, point `source` at their own
repo, and a first-time installer still sees the check mark. What it actually guarantees is:
**whatever you installed from this id last time was signed by the same person as this time**
(the key is pinned on first install; a change is refused). That's why the line always carries
the "not proof of X" tail. On a first install the thing to read is where `source` points, not
whether there's a check mark.

**What the third tier, "packaging instructions from the index", means.** Almost none of the
small tools out there have a `toy.toml` yet, so an index entry may inline one (see
"Install from anywhere" below). **The bytes are still the author's** — the download URL is
assembled from the host template plus the tag, and the index has no say in it. All the index
can change is *which asset from that release gets installed and what the command is symlinked
as*. So it sits one tier below "host account" and one above "trusted nothing", and it
**can never earn the check mark**, not even when the entry is signed: the signer is whoever
submitted that record, not the author.

The day upstream adds its own `toy.toml`, the inlined copy steps aside immediately and toy
mentions it. The other direction (last time it was the author's own declaration, this time
it's the index's) counts as a downgrade and stops for a `--force`.

## Install from anywhere

```bash
toy install Cirraya-LLC/TinyServe        # look it up in the index
toy install github:Cirraya-LLC/TinyServe # skip the index, read the repo directly
toy install gitlab:x/y                   # use another supported host
toy install https://…/toy.toml           # fully bare
```

An index entry usually points at a repository. Removing it stops discovery in
that index. Direct installation continues to work if the repository publishes a
`toy.toml` and the release files remain available.

One exception: when the upstream repo has no `toy.toml` yet, an entry may inline one
(`toy publish --inline`), so the thousands of existing small tools are installable without
waiting for their authors. The cost is stated in the open — a package installed this way
drops to the third trust tier, and the install says which half wasn't written by the author.
The moment upstream has its own `toy.toml`, the inlined copy yields unconditionally.

**toy comes configured with one index**, `default`:
[toy.cirraya.com/index.json](https://toy.cirraya.com/index.json), published straight from
`index/toy-index.json` in this repo. You can browse it on [the site](https://toy.cirraya.com).
Add more, or drop it (an index is just a JSON file; `https://` and a local path work the same):

```bash
toy index list                                       # what's configured
toy index add local ./index/toy-index.json           # any other index, here a local file
toy index rm default                                 # search nothing but your own
```

A config written by toy 0.1.0 has no index, because 0.1.0 shipped without one:
`toy index add default https://toy.cirraya.com/index.json` adds it.

Having no index doesn't stop you installing anything: `toy install github:owner/repo` never
goes through an index in the first place.

Hosts are a config table, not three implementations, and version discovery uses
`git ls-remote` — so toy depends on nobody's API and gets throttled by nobody's rate limit.
If the newest tag has no release file (still uploading, or a tag that is not a release),
toy installs the release the forge marks as latest — read from its public "latest
release" page, and only if that names a tag git listed — and says so.

## Find a tool

```bash
toy search --platform current rg
toy explore --collection picks
toy explore --collection tested --platform darwin/arm64
toy health rg
toy install --jobs 2 rg Cirraya-LLC/TinyServe
```

`search` ranks exact commands before partial matches and descriptions. A short
install accepts an exact command, tool name or repository name. If multiple
packages match, choose a full ID at the prompt. Scripts and batches require an
unambiguous name. For entries that only point upstream, the index may only know
the repository name. `toy info owner/repo` reads the upstream declaration.

In `explore`, type to filter, use the arrows to move, press Enter to inspect a tool
and press `y` to install. Escape goes back or exits. Use `--plain` for a table or
`--json` for scripts. Both `explore` and `search` accept `--category` and `--platform`.
Run the command with `--help` to see category names. Platform filters include
`current`, `linux`, `darwin` and specific keys such as `darwin/arm64`.

| Collection | Contents |
| --- | --- |
| `new` | Entries added within seven days, based on index history |
| `picks` | [Maintainer selections](index/featured.txt) |
| `gems` | Entries with 1–4,999 stars at the last metadata refresh |
| `tested` | A successful launch check on the selected platform within 72 hours, including a reported fallback |

`toy health` reads the index's [latest check results](https://toy.cirraya.com/health.json).
It works even if the upstream repository is unavailable. A **tested** package installed,
started and uninstalled on the named runner. **Download only** means a URL responded.
A **fallback** lists the tag that actually ran and the newer tag that was missing files.
Known upstream problems link to the issue when available. Missing or changed entries
remain unverified. These observations describe one run and never grant trust.

Shell completion reads local manifests and cached indexes. Generate your preferred
script after installing toy. For Zsh, load it after `compinit`.

```bash
source <(toy completion bash)
```

```zsh
source <(toy completion zsh)
```

```fish
toy completion fish | source
```

## Manage versions

```bash
toy versions rg
toy outdated
toy update --dry-run --json
toy pin rg
toy update --jobs 4
toy unpin rg
toy update rg
toy rollback rg
```

A pin holds the installed tag until you unpin it. A preview reads metadata and
checks platform support. Installation verifies the downloaded bytes and command
links. `rollback` restores the previous installed release, including its packaging
and checksums. It requires an actual previous version. With both receipts and
their cached bytes present it works offline. `toy prune` keeps the current and
previous downloads. `toy prune --all` can remove them.

`install`, `update` and `import` use up to four workers by default. Set `--jobs` to
1–16. A failed package leaves the other successful installs in place and produces
a nonzero exit. Within one batch, duplicate sources and conflicting commands are
reported before activation. Give a tag per package, e.g. `toy install rg@16.0.0`.
Use `--version` and `--force` only for a single target.

## Move to a new machine

```bash
toy export --output tools.json
```

Copy the file to the destination, configure any custom indexes and hosts you
trust, then preview and restore it.

```bash
toy import --dry-run tools.json
toy import --jobs 4 tools.json
```

`toy export` writes JSON to stdout by default. `toy import -` reads stdin.
The list records exact sources, tags, pins, trust levels, public signing keys
when available, packaging digests and asset checksums. Private keys, mirror URLs,
configuration and local paths stay on the original machine. Fixed URLs and local
files have no portable tag, so exporting those requires an explicit `--skip-urls`
to leave them out. Existing pins are preserved.

The destination resolves the same source and tag using its own configuration.
A change in source, packaging digest, signing key or a loss of trust stops that
package. An identical asset must match the recorded hash. A different platform
can require a different asset, in which case toy announces the change and applies
the normal declared checksum or first-use rules. Older install records may need
a reinstall at the original tag to capture a full receipt.

## Community

```bash
toy submit github:owner/repo
toy claim owner/repo
toy feedback owner/repo
toy feedback --kind problem owner/repo
toy feedback --kind delist owner/repo
toy report owner/repo
```

The first five commands print prefilled GitHub forms. Review and submit them
in your browser. The client needs no GitHub token. Community submissions have
no minimum star count. A maintainer approves the Linux and macOS tests and
reviews any proposed index change. [Read the submission and signing guide](index/README.md#community-review).
For suspected abuse or a security problem, use `toy report` and follow the
[private reporting instructions](SECURITY.md#6-reporting-a-vulnerability).

## Command reference

| Task | Commands |
| --- | --- |
| Discover | `search`, `explore`, `info`, `health`, `versions` |
| Install and maintain | `install`, `uninstall`, `list`, `outdated`, `update`, `pin`, `unpin`, `rollback` |
| Move tools | `export`, `import` |
| Publish and contribute | `init`, `keygen`, `publish`, `submit`, `claim`, `feedback`, `report` |
| Configure and diagnose | `index`, `completion`, `doctor`, `serve`, `prune` |

Run `toy help` for syntax. Put options before positional arguments.
`--reinstall` repeats installation with the usual checks. `--force` acknowledges
specific warnings such as command shadowing or a change of source. It never
waives a declared SHA-256 mismatch.

`toy serve` turns your local cache into a mirror. Because content is addressed by hash, a
mirror doesn't have to be trusted — anyone can run one, it's five minutes of work. Upstream
disappears, the package lives on. **If a mirror was actually used, the install says where
the bytes came from** — not needing to trust it isn't the same as not needing to know.

## What we don't do

No building from source, no inter-package dependencies, no P2P/DHT, no Windows (for now).
Every one of those was cut on purpose.

## Installing toy itself

**Let's say the awkward part first: the first package manager always has to arrive some
other way.** toy exists so you don't have to `curl | bash`, and toy can't install itself —
there's no way out of that loop, and anyone claiming to have solved it has just moved it
somewhere else. So neither option below is perfect; the difference is **who you're trusting**,
and we're spelling it out.

**Option 1: `go install`** (easiest, if you have a Go toolchain)

```bash
go install github.com/Cirraya-LLC/toy/cmd/toy@latest
```

You're trusting Go's module proxy and checksum database (`sum.golang.org`) — a public,
auditable transparency log. That's stronger than any promise we could make, so use this
one if you have Go.

**Option 2: download the release binary and verify the checksum yourself**

```bash
# pick your platform: linux_amd64 / linux_arm64 / darwin_amd64 / darwin_arm64
V=0.5.0
P=linux_amd64
BASE=https://github.com/Cirraya-LLC/toy/releases/download/v$V

curl -fLO $BASE/toy_${V}_${P}.tar.gz
curl -fLO $BASE/checksums.txt

# Verify. This step is not optional — skip it and you are trusting that download path unconditionally.
sha256sum --ignore-missing -c checksums.txt    # macOS: shasum -a 256 --ignore-missing -c

tar -xzf toy_${V}_${P}.tar.gz
mkdir -p ~/.local/bin
install -m 0755 toy ~/.local/bin/toy           # or any directory on your PATH
```

**On a Mac, download with `curl` as above, not with a browser.** A browser marks the file as
quarantined, `tar` carries that onto the extracted `toy`, and Gatekeeper refuses to run it —
the binary is signed ad hoc, not notarized. If it happened anyway:
`xattr -d com.apple.quarantine toy`. (Packages toy installs for you are fetched over HTTP and
never quarantined, the same as every other command-line installer.)

`checksums.txt` and the binary come from the same release, so it guards against "altered in
transit", not against "the publisher is the problem". **The only defense against the latter
is the signature on the release page and this repo's history** — which is exactly what toy
does for every package it installs (hash pinned on first install, refused if it changes
later), and exactly what nobody did for toy itself this one time. That's the bootstrap
paradox in its concrete form.

After installing:

```bash
export PATH="$HOME/.toy/bin:$HOME/.local/bin:$PATH"   # put this in ~/.bashrc / ~/.zshrc
toy doctor
```

`doctor` checks that the index is reachable. If it says "no index configured", nothing is
broken — that only affects search; it prints the line that adds the public one.

## License

MIT
