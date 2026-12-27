package drives

import (
	"os"
	"os/user"
	"path/filepath"
)

func mounts() []string {
	var parents []string
	if u, err := user.Current(); err == nil {
		parents = append(parents, filepath.Join("/media", u.Username), filepath.Join("/run/media", u.Username))
	}
	parents = append(parents, "/mnt")
	out := dirsIn(parents...)
	if _, err := os.Stat("/media"); err == nil {
		// Some distributions mount straight under /media.
		for _, d := range dirsIn("/media") {
			if u, err := user.Current(); err != nil || filepath.Base(d) != u.Username {
				out = append(out, d)
			}
		}
	}
	return out
}
