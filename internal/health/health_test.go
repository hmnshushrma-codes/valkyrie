package health

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func byID(cs []Check) map[string]Check {
	m := map[string]Check{}
	for _, c := range cs {
		m[c.ID] = c
	}
	return m
}

func TestAllPass(t *testing.T) {
	home := t.TempDir()
	drives := t.TempDir()
	os.Mkdir(filepath.Join(drives, "USB"), 0o755)
	cs := Run(Inputs{Home: home, ListenAddr: "127.0.0.1:1", LocalOnly: true, DrivesRoot: drives})
	if len(cs) != 5 {
		t.Fatalf("%d checks", len(cs))
	}
	for _, c := range cs {
		if !c.OK {
			t.Errorf("%s failed: %s", c.ID, c.Detail)
		}
	}
}

func TestFailures(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	os.MkdirAll(home, 0o700)
	os.WriteFile(filepath.Join(home, "rules.yaml"), []byte("pattern: nope\n"), 0o600)
	emptyDrives := t.TempDir()
	cs := byID(Run(Inputs{Home: home, DBError: errors.New("damaged"), ListenAddr: "0.0.0.0:1", LocalOnly: false, DrivesRoot: emptyDrives}))
	for _, id := range []string{RulesValid, DatabaseOpens, ServerLocal, DrivesListed} {
		if cs[id].OK {
			t.Errorf("%s should fail", id)
		}
	}
	if !cs[ConfigWritable].OK {
		t.Error("config should be writable")
	}
	// A file where the home folder should be.
	file := filepath.Join(base, "file")
	os.WriteFile(file, nil, 0o600)
	if byID(Run(Inputs{Home: file, LocalOnly: true, DrivesRoot: emptyDrives}))[ConfigWritable].OK {
		t.Error("unwritable home passed")
	}
}
