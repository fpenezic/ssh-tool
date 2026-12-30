package ssh

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/pkg/sftp"
)

// SftpCopy copies files and directory trees from one server into the directory
// dstDir of another, one after the other. The data passes through this machine
// without touching its disk, so the servers need no way to each other. Files
// keep their permission bits. Links inside a tree and special files are left
// out and counted.
//
// replace are the names in dstDir the user agreed to replace or merge into;
// another one that is there stops the copy before anything is written.
//
// fromServer and toServer name the servers. Equal ones are one server: a copy
// onto itself or into its own tree is refused then. Progress of one single file has FilesTotal 0.
func SftpCopy(from *Session, srcs []string, to *Session, dstDir string, replace []string, fromServer, toServer string, onProgress func(DirProgress), cancel <-chan struct{}) (CopyResult, error) {
	c := &copier{source: fromServer, server: toServer, replace: replace, onProgress: onProgress, cancel: cancel}
	err := c.copy(from, srcs, to, dstDir, from == to || fromServer == toServer)
	return c.res, err
}

// CopyResult counts what a copy could not do as asked.
type CopyResult struct {
	Skipped   int // links and special files
	LostMode  int // files and folders whose permissions the server did not set
	LostGroup int // a replaced file belongs to another group now
}

// Notes says it in words, nothing when all went as asked.
func (r CopyResult) Notes() []string {
	var out []string
	add := func(n int, one, many string) {
		if n == 1 {
			out = append(out, one)
		} else if n > 1 {
			out = append(out, fmt.Sprintf(many, n))
		}
	}
	add(r.Skipped, "1 link or special file was not copied", "%d links or special files were not copied")
	add(r.LostMode, "1 file or folder did not get the permissions it has at the source", "%d files or folders did not get the permissions they have at the source")
	add(r.LostGroup, "1 replaced file belongs to your group now, its old group could not be kept", "%d replaced files belong to your group now, their old group could not be kept")
	return out
}

type copier struct {
	sc, dc     *sftp.Client
	source     string // names of the two servers
	server     string
	replace    []string
	onProgress func(DirProgress)
	cancel     <-chan struct{}
	res        CopyResult

	files, dirs []copyItem
	bytes       int64
}

// writing holds the files that transfers of any kind are writing (remoteFile,
// localFile): two into one file would write into one partial file, and of two
// from different sources the later would replace the earlier without a word.
var writing sync.Map

// reserve takes files for one transfer until done is called: where it goes, and
// a partial file of a name that could be another one's destination.
func reserve(files ...string) (done func(), err error) {
	n := 0
	done = func() {
		for _, f := range files[:n] {
			writing.Delete(f)
		}
	}
	for _, f := range files {
		if _, busy := writing.LoadOrStore(f, true); busy {
			done()
			return nil, errors.New("another transfer is writing this file already")
		}
		n++
	}
	return done, nil
}

// remoteFile names a file on a server for reserve. server is the name the caller
// has for it, the same one for every session to it. The folder may be a link.
func remoteFile(cli *sftp.Client, server, p string) string {
	p = path.Clean(p)
	if dir, err := cli.RealPath(path.Dir(p)); err == nil {
		p = path.Join(dir, path.Base(p))
	}
	return server + "\x00" + p
}

// localFile does so for one on this machine. Names that differ in case only are
// one file on Windows and usually on macOS.
func localFile(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if dir, err := filepath.EvalSymlinks(filepath.Dir(p)); err == nil {
		p = filepath.Join(dir, filepath.Base(p))
	}
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		p = strings.ToLower(p)
	}
	return "\x00" + p // no server has an empty name
}

// partName is where a file is written until it is whole. The name belongs to
// this very source, in this version: an ordinary "x.part", an upload's, or what
// is left of another source or an older version is never taken for its
// beginning. And to the login on the target, which may not write what another
// one left.
func (c *copier) partName(src string, fi os.FileInfo, dst string) string {
	h := sha256.Sum256(fmt.Appendf(nil, "%s\x00%s\x00%s\x00%d\x00%d", c.source, c.server, src, fi.Size(), fi.ModTime().Unix()))
	return fmt.Sprintf("%s.%x%s", shortName(dst), h[:5], PartSuffix)
}

// shortName leaves room in a path's last name for an addition: file names end
// at 255 bytes.
func shortName(p string) string {
	dir, base := path.Split(p)
	if len(base) > 200 {
		base = strings.ToValidUTF8(base[:200], "")
	}
	return dir + base
}

func (c *copier) copy(from *Session, srcs []string, to *Session, dstDir string, sameServer bool) error {
	sc, err := from.SFTPClient()
	if err != nil {
		return fmt.Errorf("source: %w", err)
	}
	dc, err := to.SFTPClient()
	if err != nil {
		return fmt.Errorf("target: %w", err)
	}
	dstDir, err = dc.RealPath(dstDir)
	if err != nil {
		return fmt.Errorf("target: %w", err)
	}
	c.sc, c.dc = sc, dc
	for _, src := range srcs {
		if err := c.nameFits(path.Base(src), dstDir); err != nil {
			return err
		}
		dst := path.Join(dstDir, path.Base(src))
		fi, err := sc.Stat(src)
		if err != nil {
			return fmt.Errorf("source: %s: %w", src, err)
		}
		_, err = dc.Lstat(dst)
		fresh := err != nil
		if !fresh && !slices.Contains(c.replace, path.Base(src)) && !(sameServer && path.Clean(src) == dst) {
			return fmt.Errorf("target: %s appeared there meanwhile, nothing was copied", dst)
		}
		if sameServer {
			real, err := sc.RealPath(src)
			if err != nil {
				return fmt.Errorf("source: %w", err)
			}
			if real == dst || path.Clean(src) == dst {
				return fmt.Errorf("%s is already there", src)
			}
			if fi.IsDir() && underRemote(real, dst) {
				return fmt.Errorf("%s cannot be copied into itself", src)
			}
		}
		if !fi.IsDir() {
			if len(srcs) == 1 {
				_, err := c.file(src, dst, fresh, func(w, total int64) {
					c.onProgress(DirProgress{BytesDone: w, BytesTotal: total})
				})
				return err
			}
			if !fi.Mode().IsRegular() {
				c.res.Skipped++
				continue
			}
			c.files = append(c.files, copyItem{src: src, dst: dst, rel: path.Base(src), size: fi.Size(), fresh: fresh})
			c.bytes += fi.Size()
			continue
		}
		if err := c.addTree(path.Clean(src), dst, fresh); err != nil {
			return err
		}
	}
	return c.run()
}

// nameFits refuses a name that a Windows server would take for a path: there a
// backslash parts folders and a colon ends a drive. Elsewhere both are plain
// signs (systemd has "dev-disk\x2d1.device"), but "..\x" is no name anybody
// needs, and the server may be Windows without telling.
func (c *copier) nameFits(name, dir string) error {
	// OpenSSH for Windows says /C:/Users/x.
	d := strings.TrimPrefix(dir, "/")
	windows := len(d) > 1 && d[1] == ':' && (len(d) == 2 || d[2] == '/' || d[2] == '\\') && (d[0]|0x20 >= 'a' && d[0]|0x20 <= 'z')
	if windows && strings.ContainsAny(name, `\:`) || strings.Contains(name, `\`) && slices.Contains(strings.FieldsFunc(name, func(r rune) bool { return r == '\\' || r == '/' }), "..") {
		return fmt.Errorf("refusing %q: the target server could take the name for a path", name)
	}
	return nil
}

// underRemote reports p strictly below root, both clean.
func underRemote(root, p string) bool {
	return strings.HasPrefix(p, strings.TrimSuffix(root, "/")+"/") && p != root
}

// file is downloadFile and uploadFile end to end: concurrent reads on one
// side, concurrent writes on the other, with the same .part and resume rules.
// fresh: dstPath was not there when the copy began, so nobody agreed to
// replace it.
func (c *copier) file(srcPath, dstPath string, fresh bool, onProgress func(written, total int64)) (int64, error) {
	sc, dc, cancel := c.sc, c.dc, c.cancel
	fi, err := sc.Stat(srcPath)
	if err != nil {
		return 0, fmt.Errorf("source: %w", err)
	}
	if !fi.Mode().IsRegular() {
		return 0, errors.New("source: not a regular file")
	}
	mode := fi.Mode().Perm()
	var old *sftp.FileStat
	if fresh {
		if err := c.appeared(dstPath); err != nil {
			return 0, err
		}
	}
	if di, err := dc.Stat(dstPath); err == nil {
		if di.IsDir() {
			return 0, errors.New("target: there is a folder with that name")
		}
		mode = di.Mode().Perm() // replaced, not changed in who may read it
		old, _ = di.Sys().(*sftp.FileStat)
	}
	src, err := sc.Open(srcPath)
	if err != nil {
		return 0, fmt.Errorf("source: %w", err)
	}
	srcBusy := false
	defer func() {
		if !srcBusy {
			src.Close()
		}
	}()

	part := c.partName(srcPath, fi, dstPath)
	done, err := reserve(remoteFile(dc, c.server, dstPath))
	if err != nil {
		return 0, fmt.Errorf("target: %w", err)
	}
	defer done()
	dst, err := openPart(dc, part, true)
	if err != nil {
		return 0, fmt.Errorf("target: %w", err)
	}
	closed := false
	defer func() {
		if !closed {
			dst.Close()
		}
	}()
	pi, err := dst.Stat()
	if err != nil {
		return 0, fmt.Errorf("target: %w", err)
	}
	// Before any content is in it, group first: a private file must not be
	// readable to others while it is on its way. Writable, so that it can be
	// resumed.
	lost := !keepOwner(dst, pi, old)
	kept, err := setMode(dst.Chmod, part, pi.Mode(), mode|0o200)
	if err != nil {
		return 0, fmt.Errorf("target: %w", err)
	}
	off := resumeOffset(pi.Size(), fi.Size(), src, dst)
	if err := dst.Truncate(off); err != nil {
		return 0, fmt.Errorf("target: %w", err)
	}
	if _, err := dst.Seek(off, io.SeekStart); err != nil {
		return 0, fmt.Errorf("target: %w", err)
	}
	if _, err := src.Seek(off, io.SeekStart); err != nil {
		return 0, fmt.Errorf("source: %w", err)
	}

	pr, pw := io.Pipe()
	readErr := make(chan error, 1)
	srcBusy = true
	go func() {
		// Closed here: on a stalled source this outlives the copy.
		defer src.Close()
		_, err := src.WriteTo(pw)
		readErr <- err
		pw.CloseWithError(err)
	}()
	ended := make(chan struct{})
	defer close(ended)
	go func() {
		select {
		case <-cancel: // also when the source has stopped answering
			pw.CloseWithError(ErrTransferCancelled)
		case <-ended:
		}
	}()
	prog := newProgress(fi.Size(), onProgress)
	prog.bytes = off
	n, err := dst.ReadFromWithConcurrency(&progressReader{r: pr, p: prog, cancel: cancel}, 0)
	pr.CloseWithError(io.ErrClosedPipe)
	if err == nil {
		// The library takes an "unexpected EOF" for the end of the file, so
		// a source that broke off would pass for a complete copy.
		select {
		case rerr := <-readErr:
			if rerr != nil {
				err = fmt.Errorf("source: %w", rerr)
			}
		case <-cancel:
			err = ErrTransferCancelled
		}
	} else if !errors.Is(err, ErrTransferCancelled) {
		select {
		case rerr := <-readErr:
			if rerr != nil && !errors.Is(rerr, io.ErrClosedPipe) {
				err = fmt.Errorf("source: %w", rerr)
			} else {
				err = fmt.Errorf("target: %w", err)
			}
		default:
			err = fmt.Errorf("target: %w", err)
		}
	}
	if err == nil && off+n < fi.Size() {
		err = errors.New("source: the file became shorter while it was copied, start again")
	}
	if err != nil {
		dropAfterHole(dc, dst)
		return off + n, err
	}
	// On the open file, as all of it: whoever may write to the directory can
	// put a link to another file under this name.
	if mode&0o200 == 0 && kept {
		if kept, err = setMode(dst.Chmod, part, mode|0o200, mode); err != nil {
			return off + n, fmt.Errorf("target: %w", err)
		}
	}
	closed = true
	if err := dst.Close(); err != nil {
		return off + n, fmt.Errorf("target: %w", err)
	}
	if fresh {
		if err := c.appeared(dstPath); err != nil {
			return off + n, err
		}
	}
	publish := renameReplacing
	if fresh { // the plain rename refuses a name that is taken
		publish = (*sftp.Client).Rename
	}
	if err := publish(dc, part, dstPath); err != nil {
		return off + n, fmt.Errorf("target: %w", err)
	}
	if !kept {
		c.res.LostMode++
	}
	if lost {
		c.res.LostGroup++
	}
	return off + n, nil
}

// appeared is the error for a file or folder that is there now and was not
// when the copy began.
func (c *copier) appeared(p string) error {
	if _, err := c.dc.Lstat(p); err != nil {
		return nil
	}
	return errAppeared(p)
}

func errAppeared(p string) error {
	return fmt.Errorf("target: %s appeared there meanwhile and was not replaced", p)
}

// keepOwner gives a file the owner and group of the one it replaces, or the
// group alone, which is all a user other than root may do. False when the
// group could not be kept.
func keepOwner(f *sftp.File, now os.FileInfo, old *sftp.FileStat) bool {
	cur, ok := now.Sys().(*sftp.FileStat)
	if old == nil || !ok || (cur.UID == old.UID && cur.GID == old.GID) {
		return true
	}
	if f.Chown(int(old.UID), int(old.GID)) == nil {
		return true
	}
	return cur.GID == old.GID || f.Chown(int(cur.UID), int(old.GID)) == nil
}

// setMode sets permission bits, and leaves a setgid bit the parent directory
// gave and a sticky one. False when the server did not set them. That is an error when it could
// have, and the file would be open to more people than it should be.
func setMode(chmod func(os.FileMode) error, p string, have, want os.FileMode) (set bool, err error) {
	if have.Perm() == want {
		return true, nil
	}
	err = chmod(want | have&(os.ModeSetgid|os.ModeSticky))
	if err == nil {
		return true, nil
	}
	var st *sftp.StatusError
	unsupported := errors.As(err, &st) && st.FxCode() == sftp.ErrSSHFxOpUnsupported
	if unsupported || have.Perm()&^want == 0 {
		return false, nil
	}
	return false, fmt.Errorf("set permissions on %s: %w", p, err)
}

type copyItem struct {
	src, dst, rel string
	size          int64
	mode          os.FileMode
	fresh         bool // what it came with was not there when the copy began
}

// addTree plans a whole tree, before anything is written.
func (c *copier) addTree(srcRoot, dstRoot string, fresh bool) error {
	// "/.": a walk does not follow a link it starts at.
	walker := c.sc.Walk(srcRoot + "/.")
	for walker.Step() {
		select {
		case <-c.cancel:
			return ErrTransferCancelled
		default:
		}
		p := path.Clean(walker.Path())
		if err := walker.Err(); err != nil {
			return fmt.Errorf("source: %s: %w", p, err)
		}
		// The names come from the server: "../x" must not lead out of the
		// target folder.
		if p != srcRoot && !underRemote(srcRoot, p) {
			return fmt.Errorf("refusing %q: outside the copied folder", p)
		}
		sub := strings.TrimPrefix(strings.TrimPrefix(p, srcRoot), "/")
		if err := c.nameFits(sub, dstRoot); err != nil {
			return err
		}
		fi := walker.Stat()
		it := copyItem{src: p, dst: path.Join(dstRoot, sub), rel: path.Join(path.Base(srcRoot), sub), size: fi.Size(), mode: fi.Mode().Perm(), fresh: fresh}
		switch {
		case fi.IsDir():
			c.dirs = append(c.dirs, it)
		case fi.Mode().IsRegular():
			c.files = append(c.files, it)
			c.bytes += it.size
		default:
			c.res.Skipped++
		}
	}
	return nil
}

// bothListed tells two files from one that answers to both names.
func bothListed(names []string, a, b string) bool {
	return slices.Contains(names, a) && slices.Contains(names, b)
}

// onlyOne refuses a planned path that the target takes for an earlier one in
// this copy: "A" and "a" where case is ignored. The later would replace the
// earlier. done holds what is there by now, by folder and lower-case name.
func (c *copier) onlyOne(done map[string]string, dst string) error {
	low := path.Join(path.Dir(dst), strings.ToLower(path.Base(dst)))
	other, met := done[low]
	done[low] = dst
	if !met || other == dst {
		return nil
	}
	if _, err := c.dc.Lstat(dst); err != nil {
		return nil // two names there
	}
	list, err := c.dc.ReadDir(path.Dir(dst))
	if err != nil {
		return fmt.Errorf("target: %w", err)
	}
	names := make([]string, len(list))
	for i, e := range list {
		names[i] = e.Name()
	}
	if bothListed(names, path.Base(other), path.Base(dst)) {
		return nil
	}
	return fmt.Errorf("target: the server takes %s and %s for one name", path.Base(other), path.Base(dst))
}

func (c *copier) run() (err error) {
	dc := c.dc
	var closing []copyItem // new folders their owner may not write to in the end
	defer func() {
		// The inner ones first. After a broken-off copy they stay open, so
		// that the next try can go on, and that is said.
		for _, d := range slices.Backward(closing) {
			if err != nil {
				c.res.LostMode++
				continue
			}
			set := false
			fi, cerr := dc.Lstat(d.dst)
			if cerr == nil && !fi.IsDir() {
				cerr = fmt.Errorf("%s is not the folder it was", d.dst)
			}
			if cerr == nil {
				set, cerr = setMode(func(m os.FileMode) error { return dc.Chmod(d.dst, m) }, d.dst, fi.Mode(), d.mode)
			}
			if cerr != nil {
				err = fmt.Errorf("target: %w", cerr)
			}
			if !set {
				c.res.LostMode++
			}
		}
	}()
	done := map[string]string{}
	for _, d := range c.dirs { // parents first
		select {
		case <-c.cancel:
			return ErrTransferCancelled
		default:
		}
		if err := c.onlyOne(done, d.dst); err != nil {
			return err
		}
		if fi, err := dc.Stat(d.dst); err == nil {
			if !fi.IsDir() {
				return fmt.Errorf("target: %s is not a folder", d.dst)
			}
			if d.fresh {
				return errAppeared(d.dst)
			}
			continue // merged into, its permissions stay
		}
		if err := dc.Mkdir(d.dst); err != nil {
			return fmt.Errorf("target: create %s: %w", d.dst, err)
		}
		fi, err := dc.Lstat(d.dst)
		if err == nil && !fi.IsDir() {
			err = fmt.Errorf("%s is not the folder it was", d.dst)
		}
		if err != nil {
			return fmt.Errorf("target: %w", err)
		}
		set, err := setMode(func(m os.FileMode) error { return dc.Chmod(d.dst, m) }, d.dst, fi.Mode(), d.mode|0o700)
		if err != nil {
			return fmt.Errorf("target: %w", err)
		}
		if !set {
			c.res.LostMode++
		} else if d.mode&0o700 != 0o700 {
			closing = append(closing, d)
		}
	}
	onProgress, stop := perFolder(c.onProgress)
	defer stop()
	prog := DirProgress{FilesTotal: len(c.files), BytesTotal: c.bytes}
	for i, it := range c.files {
		prog.CurrentPath, prog.FilesDone = it.rel, i
		onProgress(prog)
		if err := c.onlyOne(done, it.dst); err != nil {
			return err
		}
		base := prog.BytesDone
		n, err := c.file(it.src, it.dst, it.fresh, func(w, _ int64) {
			prog.BytesDone = base + w
			onProgress(prog)
		})
		prog.BytesDone = base + n
		if err != nil {
			return fmt.Errorf("%s: %w", it.rel, err)
		}
	}
	prog.CurrentPath, prog.FilesDone = "", len(c.files)
	onProgress(prog)
	return nil
}
