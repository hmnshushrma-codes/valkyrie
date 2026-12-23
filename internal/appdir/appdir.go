// Package appdir locates Valkyrie's own data folder.
package appdir

import (
	"os"
	"path/filepath"
)

// Dir returns the data folder: $VALKYRIE_HOME if set, otherwise
// os.UserConfigDir()/valkyrie. It is not created here.
func Dir() (string, error) {
	if d := os.Getenv("VALKYRIE_HOME"); d != "" {
		return filepath.Abs(d)
	}
	c, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(c, "valkyrie"), nil
}

// RunsDir returns the folder holding run journals.
func RunsDir() (string, error) {
	d, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "runs"), nil
}
