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
	"strings"
	"time"

	"github.com/valkyrie-sorter/valkyrie/internal/appdir"
	"github.com/valkyrie-sorter/valkyrie/internal/apply"
	"github.com/valkyrie-sorter/valkyrie/internal/pathsafe"
	"github.com/valkyrie-sorter/valkyrie/internal/plan"
	"github.com/valkyrie-sorter/valkyrie/internal/rules"
	"github.com/valkyrie-sorter/valkyrie/internal/scan"
)

const usage = `Valkyrie copies files into a sorted folder. It never changes your originals.

Usage:
  valkyrie scan  --source DIR --dest DIR [--rules FILE] [--out FILE]
  valkyrie apply --manifest FILE --source DIR --dest DIR [--yes]
  valkyrie undo  [--run ID] [--yes]
  valkyrie serve

scan writes a manifest (CSV) for you to review. Nothing is copied until you run apply.
If apply is interrupted, run the same command again to resume.
undo without --run lists past runs.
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
	case "serve":
		err = fmt.Errorf("%s is not built yet", args[0])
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
	rulesFile := fs.String("rules", "", "rules file (YAML); built-in defaults if empty")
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
	cfg := rules.Default()
	if *rulesFile != "" {
		var err error
		if cfg, err = rules.LoadFile(*rulesFile); err != nil {
			return err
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

	res, err := scan.Run(ctx, scan.Options{Source: roots.Source, Dest: roots.Dest, Config: cfg})
	if err != nil {
		return err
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
	rep, err := apply.Apply(ctx, apply.Options{ManifestData: data, Source: *source, Dest: *dest, RunsDir: runs})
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
			fmt.Fprintf(stdout, "%s  %-11s  %4d files  %s -> %s\n", r.ID, state, r.Copied, r.Source, r.Dest)
		}
		return nil
	}
	if !*yes && !confirm(stdin, stdout, fmt.Sprintf("Remove the files run %s copied, if unchanged?", *id)) {
		return errors.New("cancelled; nothing was removed")
	}
	rep, err := apply.Undo(ctx, runs, *id)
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
