// barn_hotspots ranks where the real workload's CPU time went and finds the
// code patterns that share it.
//
// It reads what an engine test binary built with -tags opprofile writes for
// BARN_MONGOOSE_OPPROFILE: PREFIX.cpu.pprof, whose samples name the running MOO
// instruction, and PREFIX.programs.jsonl, the programs those names refer to.
// With --counts it also reports the time of one execution.
package main

import (
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/MongooseMoo/barn/internal/cli"
)

func main() {
	os.Exit(cli.Execute(newRootCommand(), os.Args[1:], os.Stdout, os.Stderr))
}

func newRootCommand() *cobra.Command {
	root := cli.NewRoot("barn_hotspots", "Rank the workload's CPU time and find the code patterns that share it")
	root.Use = "barn_hotspots PREFIX..."
	root.Args = cobra.MinimumNArgs(1)
	var counts string
	var top, minVerbs int
	root.Flags().StringVar(&counts, "counts", "", "programs file of a counting run (PREFIX.programs.jsonl)")
	root.Flags().IntVar(&top, "top", 30, "rows per table")
	root.Flags().IntVar(&minVerbs, "min-verbs", 5, "verbs a pattern must occur in with measured time")
	root.RunE = cli.RunE(func(cmd *cobra.Command, args []string) error {
		c := newCensus()
		for _, prefix := range args {
			if err := c.readProfile(prefix); err != nil {
				return fmt.Errorf("%s: %w", prefix, err)
			}
		}
		if counts != "" {
			if err := c.readCounts(counts); err != nil {
				return fmt.Errorf("%s: %w", counts, err)
			}
		}
		return c.report(cmd.OutOrStdout(), top, minVerbs)
	})
	return root
}

func (c *census) report(w io.Writer, top, minVerbs int) error {
	p := &printer{w: w, total: c.total, top: top}
	p.heading("Where the CPU time went (every sample once)")
	p.table(c.areas, nil)
	p.heading("Go work inside MOO instructions, by layer (every VM sample once)")
	p.table(c.layers, nil)
	p.heading("MOO instructions, with builtins named")
	p.table(c.byKind(), c.kindCounts())
	p.heading("Barn functions inside the costliest instructions")
	p.nested(c.byKind(), c.inside)
	p.heading("MOO verbs, own time")
	p.table(c.byVerb(), c.verbCalls())
	p.heading("MOO source lines, own time")
	p.table(c.byLine(), nil)
	p.heading("Barn functions, own time and the runtime work they called directly")
	p.table(c.owners, nil)
	p.heading("Barn functions, including everything they called")
	p.table(c.cumulative, nil)
	p.heading("Instruction sequences, found automatically (each instruction counted once)")
	p.patterns(c.sequences(minVerbs, top))
	p.heading("Statement shapes, names kept (each line counted once)")
	statements := c.shapes()
	p.patterns(statements.named.ranked(minVerbs))
	p.heading("Statement shapes, names removed (each line counted once)")
	p.patterns(statements.bare.ranked(minVerbs))
	p.heading("Expression shapes: time of the statements that contain them (rows overlap)")
	p.patterns(statements.expressions.ranked(minVerbs))
	p.heading("Loops by shape, whole body included, verbs called from it not (nested loops overlap)")
	p.patterns(statements.loops.ranked(minVerbs))
	fmt.Fprintf(w, "\nLines not matched to a statement: %s. Programs that did not parse: %d.\n",
		share(statements.unmatched, c.total), statements.unparsed)
	return p.err
}
