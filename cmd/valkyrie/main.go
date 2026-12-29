// Command valkyrie sorts copies of files into a destination folder, after
// you approve a manifest of exactly what will happen.
package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/hmnshushrma-codes/valkyrie/internal/appdir"
	"github.com/hmnshushrma-codes/valkyrie/internal/apply"
	"github.com/hmnshushrma-codes/valkyrie/internal/muninn"
	"github.com/hmnshushrma-codes/valkyrie/internal/pathsafe"
	"github.com/hmnshushrma-codes/valkyrie/internal/plan"
	"github.com/hmnshushrma-codes/valkyrie/internal/rules"
	"github.com/hmnshushrma-codes/valkyrie/internal/scan"
)

// version is set at release build time with -ldflags "-X main.version=…".
var version = "dev"

const usage = `Valkyrie copies files into a sorted folder. It never changes your originals.

Usage:
  valkyrie scan  --source DIR --dest DIR [--rules FILE] [--out FILE]
  valkyrie apply --manifest FILE --source DIR --dest DIR [--yes]
  valkyrie undo  [--run ID] [--yes]
  valkyrie memory                                  what Valkyrie remembers
  valkyrie memory learn --name FILE --category CAT [--yes]
  valkyrie memory forget --rule ID [--yes]
  valkyrie --version
  valkyrie serve [--port N] [--no-open] [--token-file NAME.valkyrie-token]

scan writes a manifest (CSV) for you to review. Nothing is copied until you run apply.
If apply is interrupted, run the same command again to resume.
undo without --run lists past runs.
serve opens the app in your browser. It listens on this computer only.
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	var err error
	switch args[0] {
	case "scan":
		err = cmdScan(ctx, args[1:], stdout)
	case "apply":
		err = cmdApply(ctx, args[1:], stdin, stdout)
	case "undo":
		err = cmdUndo(ctx, args[1:], stdin, stdout)
	case "memory":
		err = cmdMemory(ctx, args[1:], stdin, stdout)
	case "serve":
		err = cmdServe(ctx, args[1:], stdin, stdout, stderr)
	case "--version", "version":
		fmt.Fprintf(stdout, "valkyrie %s (%s/%s, %s)\n", version, runtime.GOOS, runtime.GOARCH, runtime.Version())
		return 0
	case "-h", "--help", "help":
		fmt.Fprint(stdout, usage)
		return 0
	default:
		fmt.Fprintf(stderr, "unknown command %q\n\n%s", args[0], usage)
		return 2
	}
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		fmt.Fprintln(stderr, "valkyrie:", err)
		return 1
	}
	return 0
}

func cmdScan(ctx context.Context, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("scan", flag.ContinueOnError)
	fs.SetOutput(stdout)
	source := fs.String("source", "", "folder to copy from (read only)")
	dest := fs.String("dest", "", "folder to copy into")
	rulesFile := fs.String("rules", "", "rules file (YAML); default VALKYRIE_HOME/rules.yaml, or built-in rules if that does not exist")
	out := fs.String("out", "", "manifest to write (default valkyrie-manifest-<time>.csv here)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if *source == "" || *dest == "" {
		return errors.New("scan needs --source and --dest")
	}
	var cfg rules.Config
	if *rulesFile != "" {
		var err error
		if cfg, err = rules.LoadFile(*rulesFile); err != nil {
			return err
		}
	} else {
		dir, err := appdir.Dir()
		if err != nil {
			return err
		}
		if cfg, _, err = rules.LoadOrDefault(filepath.Join(dir, "rules.yaml")); err != nil {
			return fmt.Errorf("%w (fix it, or pass --rules)", err)
		}
	}
	if *out == "" {
		*out = "valkyrie-manifest-" + time.Now().Format("20060102-150405") + ".csv"
	}
	roots, err := pathsafe.CheckRoots(*source, *dest)
	if err != nil {
		return err
	}
	// The manifest must not be written into the source: scan is read-only.
	outResolved, err := pathsafe.ResolveExisting(*out)
	if err != nil {
		return fmt.Errorf("manifest path: %w", err)
	}
	if pathsafe.Within(roots.Source, outResolved) {
		return fmt.Errorf("the manifest cannot be written inside the source folder (%s); choose another --out", roots.Source)
	}
	if _, err := os.Lstat(outResolved); err == nil {
		return fmt.Errorf("%s already exists; Valkyrie does not overwrite files", outResolved)
	}

	mem, err := openMemory()
	if err != nil {
		return err
	}
	defer mem.Close()
	learned, err := mem.LearnedRules()
	if err != nil {
		return err
	}
	// Rules file first, then learned rules: both come before file types.
	cfg.Rules = append(cfg.Rules, learned...)
	res, err := scan.Run(ctx, scan.Options{Source: roots.Source, Dest: roots.Dest, Config: cfg, History: mem})
	if err != nil {
		return err
	}
	seen := map[string]string{}
	for _, it := range res.Items {
		if it.Action == plan.ActionCopy && it.Category != "" {
			seen[rules.Ext(filepath.Base(it.Source))] = it.Category
		}
	}
	if err := mem.NoteSeen(seen); err != nil {
		return fmt.Errorf("updating Muninn: %w", err)
	}
	if err := plan.WriteFile(outResolved, res.Entries()); err != nil {
		return fmt.Errorf("writing manifest: %w", err)
	}
	fmt.Fprintf(stdout, "Source:      %s\nDestination: %s\n", res.Roots.Source, res.Roots.Dest)
	fmt.Fprintf(stdout, "To copy:     %d files, %s\n", res.CopyCount, humanBytes(res.CopyBytes))
	fmt.Fprintf(stdout, "To skip:     %d (see the reason column)\n", res.SkipCount)
	fmt.Fprintf(stdout, "Manifest:    %s\n", outResolved)
	fmt.Fprintln(stdout, "Nothing has been copied. Review the manifest, then run apply.")
	return nil
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

// confirm asks a yes/no question on stdin.
func confirm(stdin io.Reader, stdout io.Writer, question string) bool {
	fmt.Fprintf(stdout, "%s Type yes to continue: ", question)
	line, _ := bufio.NewReader(stdin).ReadString('\n')
	return strings.EqualFold(strings.TrimSpace(line), "yes")
}

func cmdApply(ctx context.Context, args []string, stdin io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("apply", flag.ContinueOnError)
	fs.SetOutput(stdout)
	manifest := fs.String("manifest", "", "manifest written by scan, as you approved it")
	source := fs.String("source", "", "the source folder given to scan")
	dest := fs.String("dest", "", "the destination folder given to scan")
	yes := fs.Bool("yes", false, "do not ask for confirmation")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if *manifest == "" || *source == "" || *dest == "" {
		return errors.New("apply needs --manifest, --source and --dest")
	}
	data, err := os.ReadFile(*manifest)
	if err != nil {
		return err
	}
	rows, err := plan.Read(bytes.NewReader(data))
	if err != nil {
		return err
	}
	var n int
	var size int64
	for _, r := range rows {
		if r.Action == plan.ActionCopy {
			n++
			size += r.Size
		}
	}
	if !*yes && !confirm(stdin, stdout, fmt.Sprintf("Copy %d files (%s) into %s? Originals are not changed.", n, humanBytes(size), *dest)) {
		return errors.New("cancelled; nothing was copied")
	}
	runs, err := appdir.RunsDir()
	if err != nil {
		return err
	}
	mem, err := openMemory()
	if err != nil {
		return err
	}
	defer mem.Close()
	rep, err := apply.Apply(ctx, apply.Options{ManifestData: data, Source: *source, Dest: *dest, RunsDir: runs, History: mem})
	if rep != nil {
		if rep.Resumed {
			fmt.Fprintf(stdout, "Resumed run %s.\n", rep.RunID)
		}
		fmt.Fprintf(stdout, "Run:     %s\nCopied:  %d\n", rep.RunID, rep.Copied)
		if rep.AlreadyDone > 0 {
			fmt.Fprintf(stdout, "Already done before resuming: %d\n", rep.AlreadyDone)
		}
		fmt.Fprintf(stdout, "Skipped: %d\nFailed:  %d\n", rep.Skipped, rep.Failed)
		for _, r := range rep.Rows {
			if r.Status == plan.StatusFailed {
				fmt.Fprintf(stdout, "  not copied: %s: %s\n", r.Source, r.Reason)
			}
		}
		for _, w := range rep.Warnings {
			fmt.Fprintln(stdout, "Warning:", w)
		}
		if rep.ResultPath != "" {
			fmt.Fprintf(stdout, "Results: %s\n", rep.ResultPath)
			fmt.Fprintf(stdout, "To undo: valkyrie undo --run %s\n", rep.RunID)
		}
	}
	return err
}

func cmdUndo(ctx context.Context, args []string, stdin io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("undo", flag.ContinueOnError)
	fs.SetOutput(stdout)
	id := fs.String("run", "", "run to undo; omit to list runs")
	yes := fs.Bool("yes", false, "do not ask for confirmation")
	if err := fs.Parse(args); err != nil {
		return err
	}
	runs, err := appdir.RunsDir()
	if err != nil {
		return err
	}
	if *id == "" {
		list, err := apply.ListRuns(runs)
		if err != nil {
			return err
		}
		if len(list) == 0 {
			fmt.Fprintln(stdout, "No runs yet.")
			return nil
		}
		for _, r := range list {
			state := "finished"
			switch {
			case r.Undone:
				state = "undone"
			case !r.Finished:
				state = "interrupted"
			}
			fmt.Fprintf(stdout, "%s  %-24s  %s -> %s\n", r.ID, runResult(state, r.Copied), r.Source, r.Dest)
		}
		return nil
	}
	if !*yes && !confirm(stdin, stdout, fmt.Sprintf("Remove the files run %s copied, if unchanged?", *id)) {
		return errors.New("cancelled; nothing was removed")
	}
	mem, err := openMemory()
	if err != nil {
		return err
	}
	defer mem.Close()
	rep, err := apply.Undo(ctx, runs, *id, mem)
	if rep != nil {
		fmt.Fprintf(stdout, "Removed: %d files, %d empty folders\n", rep.Removed, rep.DirsRemoved)
		if rep.Missing > 0 {
			fmt.Fprintf(stdout, "Already gone: %d\n", rep.Missing)
		}
		for _, k := range rep.Kept {
			fmt.Fprintln(stdout, "Kept:", k)
		}
	}
	return err
}

// openMemory opens Muninn. A damaged or newer database stops the command.
func openMemory() (*muninn.DB, error) {
	dir, err := appdir.Dir()
	if err != nil {
		return nil, err
	}
	return muninn.Open(filepath.Join(dir, muninn.FileName))
}

func cmdMemory(ctx context.Context, args []string, stdin io.Reader, stdout io.Writer) error {
	sub := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet("memory "+sub, flag.ContinueOnError)
	fs.SetOutput(stdout)
	name := fs.String("name", "", "a file name you want sorted differently")
	category := fs.String("category", "", "the category it belongs in")
	id := fs.Int64("rule", 0, "learned rule id")
	yes := fs.Bool("yes", false, "do not ask for confirmation")
	if err := fs.Parse(args); err != nil {
		return err
	}
	mem, err := openMemory()
	if err != nil {
		return err
	}
	defer mem.Close()
	switch sub {
	case "":
		return showMemory(ctx, mem, stdout)
	case "learn":
		if *name == "" || *category == "" {
			return errors.New("memory learn needs --name and --category")
		}
		s, err := muninn.Suggest(*name, rules.CategoryForExt(rules.Ext(*name)), *category)
		if err != nil {
			return err
		}
		if !*yes && !confirm(stdin, stdout, s.Describe()+"?") {
			return errors.New("not saved")
		}
		r, err := mem.Confirm(s)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Saved as learned rule %d.\n", r.ID)
		return nil
	case "forget":
		if *id == 0 {
			return errors.New("memory forget needs --rule ID (see valkyrie memory)")
		}
		if !*yes && !confirm(stdin, stdout, fmt.Sprintf("Forget learned rule %d?", *id)) {
			return errors.New("nothing forgotten")
		}
		if err := mem.Forget(*id); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Forgot learned rule %d.\n", *id)
		return nil
	}
	return fmt.Errorf("unknown memory command %q", sub)
}

func showMemory(ctx context.Context, mem *muninn.DB, stdout io.Writer) error {
	rs, err := mem.Rules()
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, "Learned rules:")
	if len(rs) == 0 {
		fmt.Fprintln(stdout, "  none")
	}
	for _, r := range rs {
		what := "." + r.Pattern + " files"
		if r.Kind == "glob" {
			what = fmt.Sprintf("files named %q", r.Pattern)
		}
		fmt.Fprintf(stdout, "  %d  %s -> %s  (confirmed %s)\n", r.ID, what, r.Category, r.ConfirmedAt)
	}
	types, err := mem.FileTypes()
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, "Known file types:")
	for _, t := range types {
		fmt.Fprintf(stdout, "  .%-6s %-12s %s\n", t.Ext, t.Category, t.Origin)
	}
	runs, err := mem.Runs(ctx)
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, "Past runs:")
	if len(runs) == 0 {
		fmt.Fprintln(stdout, "  none")
	}
	for _, r := range runs {
		fmt.Fprintf(stdout, "  %s  %-24s  %s -> %s\n", r.ID, runResult(r.Status, r.Copied), r.Source, r.Dest)
	}
	return nil
}

// runResult describes a run in one phrase. An undone run says "undone"
// rather than "0 copied", which would read as if nothing had happened.
func runResult(status string, copied int) string {
	switch status {
	case "undone":
		return "undone"
	case "interrupted":
		return fmt.Sprintf("interrupted after %d", copied)
	case "running":
		return fmt.Sprintf("running, %d so far", copied)
	}
	return fmt.Sprintf("%d copied", copied)
}
