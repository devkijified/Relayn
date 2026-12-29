//go:build !windows

package inventory

import (
	"os"
	"path/filepath"
)

// ResolveFolders is the non-Windows fallback (development and test
// machines): the conventional home-directory layout. There is no
// AppData concept here, so Roaming and Local are left empty and the
// scan records that honestly in diagnostics.
func ResolveFolders() FolderSet {
	home, _ := os.UserHomeDir()
	fs := FolderSet{Profile: home}
	if home != "" {
		fs.Documents = filepath.Join(home, "Documents")
		fs.Desktop = filepath.Join(home, "Desktop")
		fs.Downloads = filepath.Join(home, "Downloads")
		fs.Pictures = filepath.Join(home, "Pictures")
		fs.Videos = filepath.Join(home, "Videos")
		fs.Music = filepath.Join(home, "Music")
	}
	return fs
}
