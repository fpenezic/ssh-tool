package carry

import (
	"fmt"
	"path/filepath"
	"strings"
)

// OnShare is an error for a path to another computer (\\\\host\\share\\x) or a
// device. Such a path can come with an import, and Windows signs in to
// whichever computer it names, with the user's own account. The share the
// home folder is on is all right. A drive letter for a share is, too.
func OnShare(path, home string) error {
	return onShare(filepath.VolumeName(filepath.Clean(path)), filepath.VolumeName(home), path)
}

func onShare(vol, homeVol, path string) error {
	if vol == "" || len(vol) == 2 && vol[1] == ':' || strings.EqualFold(vol, homeVol) {
		return nil
	}
	return fmt.Errorf("%s is on another computer. Give that share a drive letter, or copy the file here", path)
}
