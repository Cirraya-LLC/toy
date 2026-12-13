# Roadmap

This document answers three questions: **what's done**, **what we won't do and why**,
and **where the known gaps are**.

The second section is longer than the first. That's deliberate — a distributor's
character is defined by what it refuses to do.

---

## 1. What v0.5.0 includes

- Four install paths (index name / `github:` / other hosts / bare `toy.toml` URL)
- Version discovery via `git ls-remote`, no host's API involved
- Two package shapes: release binary, single-file script
- Platform candidate fallback (`linux/amd64/musl`, Rosetta, armv6/armv7)
- `toy init`: derives a `toy.toml` from `dist/`, `[sha256]` computed on the spot
- Four trust levels + a TOFU keyring
- Multiple indexes; `toy serve` mirrors
- ed25519 signing (`keygen` / `publish`), optional
- Exact command lookup, short installs, platform filters and shell completion
- Terminal and web catalogs with interactive search, collections and package details
- Platform health reports from the daily Linux and macOS checks
- Version lists, update previews, pins, verified rollback and bounded parallel jobs
- Portable JSON package lists with explicit source, trust and checksum constraints
- [Community submissions and signed claims](index/README.md#community-review) with human review

---

## 2. What we deliberately won't do

### No building from source

**We install exactly two things: (1) release binaries, (2) single-file scripts.
Anything else is an error.**

The moment you build, you own a toolchain: which Go/Rust/Node version, pinned how,
isolated how, and what to say when the build fails. Three times the project, and
**a toolchain is a far larger attack surface than the package it builds**.

More fundamentally: building *is* execution. A distributor that executes nothing
by design cannot have an "except when building" exception.

**What would change our mind**: nothing. This is iron law 1 wearing a different hat.
People who need to install from source should use `cargo install` / `go install` —
those tools do it better than we would.

### No inter-package dependencies

**Every toy is self-contained.**

A dependency graph is apt rebuilt from scratch, and apt is the thing we're reacting
against. Graphs bring version solving, conflicts, diamond dependencies, transitive
trust, and left-pad.

And the target here is "the small tools nobody packaged for you" — a static binary
or a script. It never needed a graph.

**The cost, stated plainly**: toy can't install anything that needs a runtime (a
script that wants Python 3.11, a program dynamically linked against a pile of
libraries). Those aren't our users.

### No P2P / DHT / NAT traversal

Artifacts are content-addressed and signature-checkable, so **a mirror is
inherently untrusted anyway**. And if you don't have to trust it, "where do I find
a mirror" is a low-risk question — **and low-risk questions get stupid answers**: a
list of URLs in a config file, tried in order when the original fails.

The value of P2P is "the package survives its upstream disappearing", and
`toy serve` already delivers that in about fifteen lines. Auto-discovery only fills
in entries on that list; the payoff is nowhere near the cost of NAT traversal and
peer discovery.

**What would change our mind**: people actually using mirrors, with hand-maintaining
the mirror list as the bottleneck. Even then the answer isn't a DHT — it's a static
"known mirrors" list.

### Linux and macOS only

Asked and settled on 2026-09-01. The answer is different for each platform, so all
four are here rather than a blanket "cross-platform later".

**Android already works** — under Termux, which is a Linux userland, so toy resolves
`linux/arm64` and nothing needs building. Outside Termux there is nothing that
could be built: a non-rooted Android gives a user no PATH to put a binary on, and
the app sandbox will not run a downloaded executable from a shell.

**iOS cannot work.** No shell, no user-writable executable pages, and App Store
terms forbid downloading and running code. This one is "will not", not "not yet".

**Windows is the real question**, and the answer for now is still no.

Not because it doesn't matter, but because Windows symlinks (developer mode or
admin), the `.exe` suffix, PATH semantics, and "how does an unpacked file become a
command you can type" are a whole separate pile of work that doesn't map cleanly
onto this model.

`toy init` **skips Windows assets and says why** rather than dropping them
silently — that's the door left open.

The shelf is not the problem: ripgrep, fzf, bat and delta all ship Windows
binaries. The cost is that it lands on the symlink model. Windows needs admin
rights or developer mode to create symlinks, so the usual answer is generating
`.cmd`/`.exe` shims the way scoop and chocolatey do — and a shim does not behave
like a symlink for uninstall, for the shadow check, or for `toy prune`'s reference
counting. The concrete build blocker is `syscall.Flock` in `internal/sign`, which
pins that package to unix.

The daily checks cover Linux and macOS natively. New platforms would need a
maintained runner, a reliable command installation strategy and a release matrix.

### CPU-specific builds

The current selector handles OS, architecture and selected libc and ARM variants.
Additional x86-64 CPU feature levels would need a new detection and fallback policy.

### Community feedback

Recommendations, install reports and delisting requests are public GitHub forms.
The index has no numerical reputation score. Maintainer picks are reviewed in Git.

---

## 3. Known gaps

This is the most important section in this document.

### 1. Signatures prove nothing about ownership (the big one)

`✓ signed` proves **continuity**, not identity. The signed message is
`id + source + the raw toy.toml`, all three of which are publicly readable, and
**not one byte of it binds the key to the repo's owner**. Anyone can fork the index,
re-sign the same `id` with their own key, and point `source` at their own repo.

So that line always carries the "does not mean the person themselves" tail, and
**what you should look at on a first install is where `source` points, not whether
there's a checkmark**. See `SECURITY.md §4`.

The default index's claim workflow now checks a signed proof at the upstream
stable tag. That is evidence that the repository published those bytes. Other
indexes may use a different policy. Neither the checkmark nor the issue author's
login establishes personal identity. Key changes still require a separate review.

### 2. Index coverage

The [public index](https://toy.cirraya.com/index.json) grows through weekly
discovery and community submissions. Index-only search cannot know an upstream
pointer's commands or builds until metadata is available. The next priority is
better coverage for these entries without fetching every upstream on each search.

### 3. The musl and Rosetta fallbacks **have not been verified on real hardware**

The platform-candidate detection is all pure functions with test coverage, but
those tests are fed constructed inputs.

**Two things unverified on real hardware**:
- Installing a package that only ships `linux/amd64` on Alpine (musl) — it should
  install and **print an extra note** (a glibc binary on Alpine reports `not found`,
  even though the file is right there).
- Installing a package that only ships `darwin/amd64` on Apple Silicon — it should
  go through Rosetta 2 and say so. On a machine without Rosetta it will simply fail
  to open.

The armv6 / armv7 generation check (reading `/proc/cpuinfo`) likewise only has
constructed-input tests.

Please include platform and release details when reporting a mismatch.

### 4. Other limitations

- **The host table has four built-in entries**; adding one means editing
  `config.toml`. That's by design (a table beats code), but there's no path yet for
  "contribute a host config".
- **`reservedLinkNames` is maintained by memory**: the next time toy adds an
  external program it execs *by name*, a line has to go in there — and nothing
  automated will remind whoever adds the second `exec.Command`.
  See `docs/audit-2026-08.md`.
- **`internal/host` and `internal/store` each carry their own copy of the bin-dir
  derivation** (importing across would cycle); the comments point at each other.
  Change one and forget the other, and that critical defense fails silently.

---

## 4. Next priorities

1. Collect real test coverage for additional libc and architecture combinations.
2. Offer command and platform hints for upstream-only listings, with clear provenance.
3. Design a reviewed signing-key rotation and recovery process.
4. Assess other operating systems when maintainers can support native release tests.
