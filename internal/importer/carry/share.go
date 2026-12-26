package carry

import (
	"fmt"
	"strings"
)

// OnShare is an error for a path that names another computer, as \\host\share
// does on Windows, which signs in there with the user's own account. For paths
// that come with an import: nobody here chose that computer. By the text, as
// what is imported here may be opened on Windows. A drive letter for a share is
// all right, and so are WSL and the share the home folder is on.
func OnShare(path, home string) error {
	p := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(path), "/", `\`))
	if strings.HasPrefix(p, `\??\`) {
		return fmt.Errorf("%s is not a plain path", path)
	}
	if !strings.HasPrefix(p, `\\`) {
		return nil
	}
	parts := strings.Split(p[2:], `\`)
	if parts[0] == "wsl.localhost" || parts[0] == "wsl$" {
		return nil
	}
	if parts[0] == "?" || parts[0] == "." { // a device path, which can lead anywhere
		return fmt.Errorf("%s is not a plain path", path)
	}
	if h := strings.Split(strings.ToLower(strings.ReplaceAll(home, "/", `\`)), `\`); len(h) > 3 && h[0] == "" && h[1] == "" && len(parts) > 1 && parts[0] == h[2] && parts[1] == h[3] {
		return nil
	}
	return fmt.Errorf("%s is on another computer. Give that share a drive letter, or copy the file here", path)
}
