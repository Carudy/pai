package cli

import (
	"context"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Carudy/pai/internal/docs"
	"github.com/Carudy/pai/internal/netproxy"
	"github.com/Carudy/pai/internal/tui"
)

// docsHelp is the detailed help for `pai docs`.
func docsHelp() string {
	return `SUBCOMMANDS
  list, ls              List the user-facing docs (default)
  show, cat <name>      Print one doc by name
  path                  Print where docs are materialized on disk
  sync [--force]        Refresh the docs from this binary's release tag

The docs describe how to use PAI (loop, config, context, roles, groups and
remote mail). They ship inside the binary and are materialized to
~/.local/share/pai/docs (or $XDG_DATA_HOME/pai/docs) the first time you ask for
them, so ` + "`read`" + ` can open a page or you can annotate it. ` + "`sync`" + ` fetches the
same version's docs from the release; a page you edited is not overwritten
unless --force.`
}

// runDocs handles `pai docs [list|show|path|sync]`.
func runDocs(ctx context.Context, args []string, stdout io.Writer, log *tui.Logger) int {
	if len(args) == 0 {
		args = []string{"list"}
	}
	switch args[0] {
	case "list", "ls":
		return docsListCmd(stdout)
	case "show", "cat":
		if len(args) < 2 {
			log.Errorf("Usage: pai docs show <name>\n")
			return 1
		}
		return docsShowCmd(args[1], stdout, log)
	case "path":
		if len(args) >= 2 {
			return docsPathCmd(args[1], stdout, log)
		}
		return docsPathCmd("", stdout, log)
	case "sync":
		force := false
		for _, a := range args[1:] {
			switch a {
			case "--force", "-f":
				force = true
			default:
				log.Errorf("Unknown docs sync flag %q; try --force\n", a)
				return 1
			}
		}
		return docsSyncCmd(ctx, force, stdout, log)
	default:
		// `pai docs <name>` is the common form: a bare name that is an index
		// entry prints that doc; anything else is a usage error.
		if docsShowCmd(args[0], stdout, nil) == 0 {
			return 0
		}
		log.Errorf("Unknown docs command %q; try: list | show <name> | path | sync\n", args[0])
		return 1
	}
}

func docsListCmd(stdout io.Writer) int {
	// Make sure the on-disk copy exists so `pai docs path` and `read` agree with
	// what this command lists. A failure here must not hide the embedded list.
	_, _, _ = docs.Ensure()
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	for _, e := range docs.Entries() {
		fmt.Fprintf(tw, "%s\t%s\n", e.Name, e.Summary)
	}
	_ = tw.Flush()
	fmt.Fprintf(stdout, "\nDocs are in %s; read one with `pai docs <name>`.\n", docs.Dir())
	return 0
}

func docsShowCmd(name string, stdout io.Writer, log *tui.Logger) int {
	text, err := docs.Read(name)
	if err != nil {
		if log != nil {
			log.Errorf("%v\n", err)
		}
		return 1
	}
	fmt.Fprint(stdout, text)
	if !strings.HasSuffix(text, "\n") {
		fmt.Fprintln(stdout)
	}
	return 0
}

func docsPathCmd(name string, stdout io.Writer, log *tui.Logger) int {
	dir := docs.Dir()
	if dir == "" {
		log.Errorf("Cannot determine the data directory\n")
		return 1
	}
	if name == "" {
		fmt.Fprintln(stdout, dir)
		return 0
	}
	for _, e := range docs.Entries() {
		if e.Name == name {
			fmt.Fprintln(stdout, dir+"/"+e.File)
			return 0
		}
	}
	log.Errorf("No doc %q; try `pai docs list`\n", name)
	return 1
}

func docsSyncCmd(ctx context.Context, force bool, stdout io.Writer, log *tui.Logger) int {
	written, skipped, err := docs.Sync(ctx, netproxy.Client(30*time.Second), "", force)
	if err != nil {
		log.Errorf("docs sync: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Updated %d file(s) in %s\n", len(written), docs.Dir())
	if len(skipped) > 0 {
		fmt.Fprintf(stdout, "Left %d edited file(s) alone (use --force to overwrite): %s\n", len(skipped), strings.Join(skipped, ", "))
	}
	return 0
}
