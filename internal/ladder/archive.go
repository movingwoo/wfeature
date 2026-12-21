package ladder

import (
	"path/filepath"
	"strings"
)

// VisibleZIP selects the filenames that get acceptance subtests. The inventory
// and every probe must skip dot files, including macOS metadata like ._a.zip.
func VisibleZIP(name string) bool {
	return !strings.HasPrefix(name, ".") && strings.EqualFold(filepath.Ext(name), ".zip")
}
