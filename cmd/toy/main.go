// Command toy installs the small tools nobody packaged for you, and never runs a
// line of their code while doing it.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/Cirraya-LLC/toy/internal/ui"
)

// issueURL is where a user reports an index entry that has gone stale. It lives
// here rather than in a doc because the one moment it is useful is the moment an
// install fails, and by then nobody is reading docs.
const issueURL = "https://github.com/Cirraya-LLC/toy/issues"

// Version is injected with -ldflags by the release build.
var Version = "dev"

// `go install` never runs the release build, so without this every user who
// installed the way the README calls easiest would report "toy dev" -- in bug
// reports too, where the version is the first thing anyone asks for. Go already
// records the module version in the binary; read it back.
func init() {
	if Version != "dev" {
		return
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		Version = strings.TrimPrefix(bi.Main.Version, "v")
	}
}

type command struct {
	name    string
	usage   string
	summary string
	run     func(ctx context.Context, args []string) error
}

// errUsage lets a subcommand ask for its own usage line without formatting it itself.
var errUsage = errors.New("usage")

// In these usage strings the options ALWAYS come BEFORE the positional arguments:
// Go's flag package stops parsing at the first non-flag argument, so the --force in
// `toy install foo --force` becomes a second positional argument (and then a usage
// error). These lines are the only syntax reference a user ever sees — writing
// `<ref> [--force]` here would be teaching an order that does not work.
func commands() []command {
	return []command{
		{"init", "[--dist ./dist] [--name x] [--version v] [--force] [dir]", "write a toy.toml from the asset names in dist", runInit},
		{"install", "[--jobs n] [--reinstall] [--force] [--version v] <ref>...", "install one or more packages", runInstall},
		{"uninstall", "<name>", "remove an installed package", runUninstall},
		{"versions", "[--json] [--pre] [--limit n] <ref>", "list version tags in this project's release family", runVersions},
		{"pin", "<name>", "hold the installed version", runPin},
		{"unpin", "<name>", "allow this package to update again", runUnpin},
		{"rollback", "<name>", "restore the previous installed version", runRollback},
		{"outdated", "[--jobs n] [--json] [name]", "preview available updates", runOutdated},
		{"update", "[--dry-run] [--jobs n] [--json] [name]", "upgrade installed packages", runUpdate},
		{"export", "[--output path] [--skip-urls]", "save a portable package list with versions, pins and checksums", runExport},
		{"import", "[--dry-run] [--jobs n] [--json] <file|->", "restore a package list using this machine's configuration", runImport},
		{"list", "[--json]", "list what is installed", runList},
		{"search", "[--platform key] [--category name] [--limit n] [--json] <query>", "search the indexes for a tool", runSearch},
		{"explore", "[--platform key] [--category name] [--collection name] [--plain] [--json] [--limit n] [query]", "browse packages, then confirm an install", runExplore},
		{"health", "[--json] <name>", "see the latest checks without contacting upstream", runHealth},
		{"info", "[--json] <ref>", "show a package's details and trust status", runInfo},
		{"index", "add <name> <url> | rm <name> | list", "manage indexes", runIndex},
		{"submit", "[--json] <github:owner/repo>", "prepare a community index submission", community("submit")},
		{"claim", "[--json] <owner/repo>", "prepare a signed maintainer claim", community("claim")},
		{"feedback", "[--json] [--kind recommend|problem|delist] <owner/repo>", "recommend a package, flag an issue or request removal", community("feedback")},
		{"report", "[--json] <owner/repo>", "find the private reporting channel", community("report")},
		{"keygen", "", "generate an ed25519 key pair", runKeygen},
		{"publish", "[--inline] [--source github:owner/repo] [dir]", "read toy.toml, sign it, print an index entry", runPublish},
		{"serve", "[--addr host:port]", "serve the local cache as a mirror", runServe},
		{"prune", "[--all] [--dry-run]", "reclaim the download cache", runPrune},
		{"completion", "<bash|zsh|fish>", "print a shell completion script", runCompletion},
		{"doctor", "", "check PATH, directory permissions and index reachability", runDoctor},
	}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	flag.Usage = usage
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}

	name := os.Args[1]
	switch name {
	case "__complete":
		complete(os.Args[2:])
		return
	case "-h", "--help", "help":
		usage()
		return
	case "-v", "--version", "version":
		fmt.Println("toy", Version)
		return
	}

	for _, c := range commands() {
		if c.name != name {
			continue
		}
		err := c.run(ctx, os.Args[2:])
		switch {
		case err == nil:
			return
		case errors.Is(err, errUsage):
			// Subcommands that take no arguments (list / doctor / keygen) have
			// an empty usage string, and concatenating it leaves a trailing space.
			fmt.Fprintln(ui.Output(), strings.TrimSpace("usage: toy "+c.name+" "+c.usage))
			os.Exit(2)
		case errors.Is(err, context.Canceled):
			ui.Warn("cancelled")
			os.Exit(130)
		default:
			ui.Error("%v", err)
			os.Exit(1)
		}
	}

	ui.Error("no such command %q — run `toy help` for the list", name)
	os.Exit(2)
}

func usage() {
	fmt.Fprintf(ui.Output(), "toy %s — install the small tools nobody packaged for you. Nothing in a package is ever executed.\n\nusage:\n  toy <command> [args]\n\ncommands:\n", Version)
	w := tabwriter.NewWriter(ui.Output(), 0, 0, 2, ' ', 0)
	for _, c := range commands() {
		fmt.Fprintf(w, "  %s %s\t%s\n", c.name, c.usage, c.summary)
	}
	w.Flush()
	fmt.Fprintf(ui.Output(), "\na package reference can be written as:\n  rg                             resolve an exact command or package name\n  Cirraya-LLC/TinyServe          look it up in the indexes\n  github:Cirraya-LLC/TinyServe   go straight to that host\n  https://…/toy.toml             a plain URL, nothing vouched for\n")
}

// newFlagSet is flag.NewFlagSet with its usage output pointed at ui. Spec §9 says
// human-readable text goes to stderr through ui; flag writes straight to
// os.Stderr by default, which put `toy install -h` outside the one place that
// decides where such text lands.
func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(ui.Output())
	return fs
}
