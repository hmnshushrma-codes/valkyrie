// Command valkyrie sorts copies of files into a destination folder, after
// you approve a manifest of exactly what will happen.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"time"

	"github.com/valkyrie-sorter/valkyrie/internal/pathsafe"
	"github.com/valkyrie-sorter/valkyrie/internal/plan"
	"github.com/valkyrie-sorter/valkyrie/internal/rules"
	"github.com/valkyrie-sorter/valkyrie/internal/scan"
)

const usage = `Valkyrie copies files into a sorted folder. It never changes your originals.

Usage:
  valkyrie scan  --source DIR --dest DIR [--rules FILE] [--out FILE]
  valkyrie apply --manifest FILE --source DIR --dest DIR
  valkyrie undo  --run ID
  valkyrie serve

scan writes a manifest (CSV) for you to review. Nothing is copied until you run apply.
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	var err error
	switch args[0] {
	case "scan":
		err = cmdScan(ctx, args[1:], stdout)
	case "apply", "undo", "serve":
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
