//go:build !darwin && !linux && !windows

package drives

func mounts() []string { return dirsIn("/mnt", "/media") }
