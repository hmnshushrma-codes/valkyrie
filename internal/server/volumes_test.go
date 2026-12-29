package server

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/hmnshushrma-codes/valkyrie/internal/storage"
)

// On each volume in VALKYRIE_TEST_VOLUMES (FAT32 and exFAT images in CI),
// the token file is either really owner-only or refused and removed. It is
// never written with the token and left readable by others.
func TestTokenFileOnVolumes(t *testing.T) {
	list := os.Getenv("VALKYRIE_TEST_VOLUMES")
	if list == "" {
		if os.Getenv("VALKYRIE_REQUIRE_VOLUMES") != "" {
			t.Fatal("VALKYRIE_REQUIRE_VOLUMES is set but VALKYRIE_TEST_VOLUMES is empty")
		}
		t.Skip("VALKYRIE_TEST_VOLUMES not set")
	}
	for _, vol := range filepath.SplitList(list) {
		t.Run(filepath.Base(filepath.Dir(vol))+"-"+filepath.Base(vol), func(t *testing.T) {
			v, err := storage.Local{}.Volume(vol)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(vol, "ci"+TokenFileSuffix)
			os.Remove(path)
			_, err = writeTokenFile(path, "secret-token")
			defer os.Remove(path)
			t.Logf("%s (%s): %v", vol, v.FSType, err)
			if os.Getenv("VALKYRIE_REQUIRE_VOLUMES") != "" && !v.HasNoPermissions() {
				t.Fatalf("%s is %q, not FAT or exFAT", vol, v.FSType)
			}
			if !v.HasNoPermissions() {
				if err != nil {
					t.Fatal(err)
				}
				assertOwnerOnly(t, path)
				return
			}
			if !errors.Is(err, ErrNotOwnerOnly) {
				t.Fatalf("token file on %s was not refused: %v", v.FSType, err)
			}
			if _, serr := os.Stat(path); !os.IsNotExist(serr) {
				t.Fatal("refused token file was left behind")
			}
			// Without the drive-type check, reading the permissions back
			// after creating the file must catch it too.
			err = createOwnerOnly(path, []byte("secret-token\n"))
			t.Logf("read back: %v", err)
			if !errors.Is(err, ErrNotOwnerOnly) {
				t.Fatalf("permission read-back accepted a file on %s: %v", v.FSType, err)
			}
			if _, serr := os.Stat(path); !os.IsNotExist(serr) {
				t.Fatal("refused token file was left behind")
			}
		})
	}
}
