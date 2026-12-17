// barn_logs reports what went wrong on a server run.
//
// It reads the JSON log a run leaves behind and prints the records worth
// reading, expanding the two things that matter and that a one-line-per-record
// view would bury: the MOO traceback and, for a panic, the Go stack.
//
//	barn_logs                 # warnings and errors from the last run
//	barn_logs --level error   # only the failures
//	barn_logs --run run-20260711-234422.jsonl
//
// It exits 1 when the run logged an error, so it can be used as a check.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/MongooseMoo/barn/engine"
	"github.com/MongooseMoo/barn/internal/cli"
)

// levels order the records; a record is shown when it is at least as severe as
// the requested level.
var levels = map[string]int{"DEBUG": 0, "INFO": 1, "WARN": 2, "ERROR": 3}

// A record is one line of the log. The fields named here are the ones this tool
// formats; everything else is preserved in Extra and printed as attributes.
type record struct {
	Time      string
	Level     string
	Msg       string
	Traceback string
	GoStack   string
	Frames    []frame
	Player    *int64
	Extra     map[string]any
}

type frame struct {
	VerbLoc int64  `json:"verbloc"`
	Verb    string `json:"verb"`
	This    int64  `json:"this"`
	Player  *int64 `json:"player"`
	Line    int    `json:"line"`
	Source  string `json:"source"`
}

func main() {
	os.Exit(cli.Execute(newRootCommand(), os.Args[1:], os.Stdout, os.Stderr))
}

// options are what the flags of one invocation set.
type options struct {
	contention, reader        string
	dir, run, level           string
	limit                     int
	raw, group, runtimeReport bool
	taskID, commandID         int64
}

func newRootCommand() *cobra.Command {
	var o options
	root := cli.NewRoot("barn_logs", "Report what went wrong on a Barn server run")
	root.Long = `Read the JSON log a Barn run leaves behind and print the records worth reading,
with the MOO traceback and, for a panic, the Go stack indented beneath each one.
Exits 1 when the run logged an error, so it can be used as a check; 2 when the
log cannot be read.`
	root.Example = `  barn_logs                 # warnings and errors from the last run
  barn_logs --level error   # only the failures
  barn_logs --group         # group repeated MOO tracebacks
  barn_logs --run list      # available runs
  barn_logs --run run-20260711-234422.jsonl -n 20`
	root.Args = cobra.NoArgs
	flags := root.Flags()
	flags.StringVar(&o.contention, "contention", "", "Read a conflict-census JSON file (- for stdin), ranked by retry ticks")
	flags.StringVar(&o.reader, "reader", "", "With --contention, select a reader root verb, for example say")
	flags.StringVar(&o.dir, "dir", "logs", "`Directory` holding the log files")
	flags.StringVar(&o.run, "run", "latest.jsonl", "Log `file` to read, or \"list\" to show available runs")
	flags.StringVarP(&o.level, "level", "l", "warn", "Minimum `level` to report: debug, info, warn, error")
	flags.IntVarP(&o.limit, "last", "n", 0, "Show only the last `N` records (0 = all)")
	flags.BoolVar(&o.raw, "json", false, "Print the matching records as JSON instead of formatting them")
	flags.BoolVar(&o.group, "group", false, "Group matching MOO traceback records by fingerprint")
	flags.BoolVar(&o.runtimeReport, "runtime", false, "Summarize runtime phases, terminal exceptions and threaded lifecycle (ignores --level and -n)")
	flags.Int64Var(&o.taskID, "task", -1, "With --runtime, select one task `id` (-1 = all)")
	flags.Int64Var(&o.commandID, "command", -1, "With --runtime, select one received command `id` (-1 = all)")
	root.MarkFlagsMutuallyExclusive("contention", "runtime")
	root.MarkFlagsMutuallyExclusive("contention", "group")
	root.RunE = cli.RunE(func(cmd *cobra.Command, _ []string) error {
		return report(o, cmd.OutOrStdout())
	})
	return root
}

func report(o options, out io.Writer) error {
	if o.contention != "" {
		return contentionReport(o, out)
	}
	if o.reader != "" {
		fmt.Fprintln(os.Stderr, "--reader requires --contention")
		return cli.Exit(2)
	}
	if o.run == "list" {
		listRuns(o.dir)
		return nil
	}
	if o.runtimeReport {
		summary, err := readRuntimeSummary(filepath.Join(o.dir, o.run), o.taskID, o.commandID)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return cli.Exit(2)
		}
		if o.raw {
			if err := json.NewEncoder(os.Stdout).Encode(summary); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return cli.Exit(2)
			}
		} else {
			printRuntimeSummary(os.Stdout, summary)
		}
		if summary.Errors != 0 {
			return cli.Exit(1)
		}
		return nil
	}

	minLevel, ok := levels[strings.ToUpper(o.level)]
	if !ok {
		return cli.UsageErrorf("unknown level %q (want debug, info, warn, or error)", o.level)
	}

	path := filepath.Join(o.dir, o.run)
	records, err := readRecords(path, minLevel)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		return cli.Exit(2)
	}

	if o.limit > 0 && len(records) > o.limit {
		records = records[len(records)-o.limit:]
	}

	if o.group {
		if err := printTracebackGroups(out, groupTracebacks(records), o.raw); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return cli.Exit(2)
		}
	}

	if len(records) == 0 && !o.group {
		fmt.Printf("nothing at or above %s in %s\n", strings.ToUpper(o.level), path)
		return nil
	}

	failed := false
	for _, rec := range records {
		if rec.Level == "ERROR" {
			failed = true
		}
		if o.group {
			continue
		}
		if o.raw {
			line, _ := json.Marshal(rec.Extra)
			fmt.Printf("%s %s %s %s\n", rec.Time, rec.Level, rec.Msg, line)
			continue
		}
		print(rec)
	}

	if failed {
		return cli.Exit(1)
	}
	return nil
}

func contentionReport(o options, out io.Writer) error {
	in := os.Stdin
	if o.contention != "-" {
		f, err := os.Open(o.contention)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return cli.Exit(2)
		}
		defer f.Close()
		in = f
	}
	var report engine.ContentionReport
	dec := json.NewDecoder(in)
	if err := dec.Decode(&report); err != nil || report.Work.CPUs <= 0 {
		fmt.Fprintln(os.Stderr, "expected a Barn conflict census with process counters")
		return cli.Exit(2)
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		fmt.Fprintln(os.Stderr, "expected a single conflict census")
		return cli.Exit(2)
	}
	if o.raw {
		if o.reader != "" || o.limit != 0 {
			fmt.Fprintln(os.Stderr, "--json outputs the full contention report without reader or count filters")
			return cli.Exit(2)
		}
		return json.NewEncoder(out).Encode(report)
	}
	for _, line := range report.Lines(o.reader, o.limit) {
		if _, err := fmt.Fprintln(out, line); err != nil {
			return err
		}
	}
	return nil
}

// print renders one record: a headline, its attributes, and then the traceback
// or Go stack indented beneath it — the detail that explains the headline.
func print(rec record) {
	fmt.Printf("%s %-5s %s", shortTime(rec.Time), rec.Level, rec.Msg)
	if attrs := formatAttrs(rec.Extra); attrs != "" {
		fmt.Printf("  %s", attrs)
	}
	fmt.Println()

	if rec.Traceback != "" {
		for _, line := range strings.Split(rec.Traceback, "\n") {
			fmt.Printf("      %s\n", line)
		}
	}
	// The frames carry the source line, which the rendered traceback does not.
	for _, f := range rec.Frames {
		if f.Source != "" {
			fmt.Printf("      #%d:%s line %d => %s\n", f.VerbLoc, f.Verb, f.Line, f.Source)
		}
	}
	if rec.GoStack != "" {
		for _, line := range strings.Split(strings.TrimRight(rec.GoStack, "\n"), "\n") {
			fmt.Printf("      %s\n", line)
		}
	}
}

func readRecords(path string, minLevel int) ([]record, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer file.Close()

	var records []record
	scanner := bufio.NewScanner(file)
	// A Go stack in a single record can exceed the default 64KB line limit.
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	for scanner.Scan() {
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(scanner.Bytes(), &raw); err != nil {
			continue // a truncated final line from a killed server is not an error
		}
		rec := parse(raw)
		if levels[rec.Level] < minLevel {
			continue
		}
		records = append(records, rec)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return records, nil
}

func parse(raw map[string]json.RawMessage) record {
	rec := record{Extra: map[string]any{}}
	for key, value := range raw {
		switch key {
		case "time":
			_ = json.Unmarshal(value, &rec.Time)
		case "level":
			_ = json.Unmarshal(value, &rec.Level)
		case "msg":
			_ = json.Unmarshal(value, &rec.Msg)
		case "traceback":
			_ = json.Unmarshal(value, &rec.Traceback)
		case "go_stack":
			_ = json.Unmarshal(value, &rec.GoStack)
		case "frames":
			_ = json.Unmarshal(value, &rec.Frames)
		default:
			var attr any
			_ = json.Unmarshal(value, &attr)
			rec.Extra[key] = attr
		}
	}
	if player, ok := raw["player"]; ok {
		if err := json.Unmarshal(player, &rec.Player); err != nil {
			rec.Player = nil
		}
	}
	return rec
}

func formatAttrs(extra map[string]any) string {
	keys := make([]string, 0, len(extra))
	for key := range extra {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, fmt.Sprintf("%s=%v", key, extra[key]))
	}
	return strings.Join(parts, " ")
}

// shortTime keeps the clock time and drops the date: a log is read while its run
// is still the thing on your mind.
func shortTime(stamp string) string {
	if _, clock, found := strings.Cut(stamp, "T"); found {
		if hms, _, ok := strings.Cut(clock, "."); ok {
			return hms
		}
		return clock
	}
	return stamp
}

func listRuns(dir string) {
	matches, err := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if err != nil || len(matches) == 0 {
		fmt.Printf("no runs in %s\n", dir)
		return
	}
	sort.Strings(matches)
	for _, path := range matches {
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		fmt.Printf("%s  %s  %d bytes\n",
			info.ModTime().Format("2006-01-02 15:04:05"), filepath.Base(path), info.Size())
	}
}
