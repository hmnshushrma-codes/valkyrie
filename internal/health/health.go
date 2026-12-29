// Package health runs the startup checks shown on the splash screen.
package health

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/hmnshushrma-codes/valkyrie/internal/drives"
	"github.com/hmnshushrma-codes/valkyrie/internal/rules"
)

// Check IDs, in the order the splash shows them.
const (
	ConfigWritable = "config_writable"
	RulesValid     = "rules_valid"
	DatabaseOpens  = "database_opens"
	ServerLocal    = "server_local"
	DrivesListed   = "drives_listed"
)

// Check is one result.
type Check struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// Inputs are what the checks look at.
type Inputs struct {
	Home       string // VALKYRIE_HOME
	DBError    error  // the result of opening Muninn
	ListenAddr string // the server's bound address
	LocalOnly  bool   // whether that address is loopback
	DrivesRoot string // replaceable in tests
}

// Run performs every check. It never stops early, so the splash can show
// each one.
func Run(in Inputs) []Check {
	var out []Check
	add := func(id, label string, err error, ok string) {
		c := Check{ID: id, Label: label, OK: err == nil, Detail: ok}
		if err != nil {
			c.Detail = err.Error()
		}
		out = append(out, c)
	}
	add(ConfigWritable, "Settings folder is writable", writable(in.Home), in.Home)

	_, found, err := rules.LoadOrDefault(filepath.Join(in.Home, "rules.yaml"))
	detail := "using built-in rules"
	if found {
		detail = "rules.yaml is valid"
	}
	add(RulesValid, "Rules are valid", err, detail)

	add(DatabaseOpens, "Memory opens", in.DBError, "Muninn is ready")

	var localErr error
	if !in.LocalOnly {
		localErr = fmt.Errorf("listening on %s, which is not this computer only", in.ListenAddr)
	}
	add(ServerLocal, "Only this computer can connect", localErr, "listening on "+in.ListenAddr)

	ds, err := drives.List(in.DrivesRoot)
	if err == nil && len(ds) == 0 {
		err = fmt.Errorf("no drives found")
	}
	add(DrivesListed, "Drives are listed", err, fmt.Sprintf("%d found", len(ds)))
	return out
}

func writable(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".write-check-*")
	if err != nil {
		return err
	}
	name := f.Name()
	f.Close()
	return os.Remove(name)
}
