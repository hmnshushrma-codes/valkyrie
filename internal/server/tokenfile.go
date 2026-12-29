package server

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/hmnshushrma-codes/valkyrie/internal/storage"
)

// ErrNotOwnerOnly means the token file could not be made readable by the
// current user only, usually because it is on a FAT or exFAT drive.
var ErrNotOwnerOnly = errors.New("the token file cannot be made private on this drive")

// TokenFileSuffix is required for --token-file, so .gitignore covers it.
const TokenFileSuffix = ".valkyrie-token"

// writeTokenFile writes the session token to path, readable by the current
// user only. A file left by a killed server is replaced, with a warning.
func writeTokenFile(path, token string) (warning string, err error) {
	if !strings.HasSuffix(path, TokenFileSuffix) {
		return "", fmt.Errorf("the token file name must end in %s", TokenFileSuffix)
	}
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("%s exists and is not a regular file", path)
		}
		if err := os.Remove(path); err != nil {
			return "", err
		}
		warning = "replaced a token file left by a server that did not shut down cleanly"
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if v, err := (storage.Local{}).Volume(filepath.Dir(path)); err == nil && v.HasNoPermissions() {
		return "", fmt.Errorf("%w: %s is on a drive formatted as %s, which keeps no file permissions; put it on another drive", ErrNotOwnerOnly, path, v.FSType)
	}
	return warning, createOwnerOnly(path, []byte(token+"\n"))
}
