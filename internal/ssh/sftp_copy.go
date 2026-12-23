package ssh

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path"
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
	add(r.LostMode, "1 file or folder did not get the permissions it has at the source: the server did not set them", "%d files or folders did not get the permissions they have at the source: the server did not set them")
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

// writing holds the files being written, "<server>\x00<path>": the same copy
// started twice would write into one partial file, and of two copies from
// different sources the later would replace the earlier without a word.
var writing sync.Map

// partName is where a file is written until it is whole. The name belongs to
// this very source, in this version: an ordinary "x.part", an upload's, or what
// is left of another source or an older version is never taken for its
// beginning.
func (c *copier) partName(src string, fi os.FileInfo, dst string) string {
	h := sha256.Sum256(fmt.Appendf(nil, "%s\x00%s\x00%d\x00%d", c.source, src, fi.Size(), fi.ModTime().Unix()))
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
	key := c.server + "\x00" + dstPath
	if _, busy := writing.LoadOrStore(key, true); busy {
		return 0, errors.New("target: this file is being copied there already")
	}
	defer writing.Delete(key)
	dst, err := dc.OpenFile(part, os.O_RDWR|os.O_CREATE)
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
	lost := !keepOwner(dc, part, pi, old)
	kept, err := setMode(dc, part, pi.Mode(), mode|0o200)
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
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-cancel: // also when the source has stopped answering
			pw.CloseWithError(ErrTransferCancelled)
		case <-done:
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
	if err != nil {
		dropAfterHole(dc, dst)
		return off + n, err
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
	if mode&0o200 == 0 && kept {
		if kept, err = setMode(dc, part, mode|0o200, mode); err != nil {
			return off + n, fmt.Errorf("target: %w", err)
		}
	}
	if err := renameReplacing(dc, part, dstPath); err != nil {
		_ = dc.Chmod(part, mode|0o200) // the next try opens it again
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

// openedDir is a folder its owner may not write to, open while copies run
// into it. The last one out closes it.
type openedDir struct {
	mu    sync.Mutex
	users int
	mode  os.FileMode // what it gets back
}

var openedDirs sync.Map // "<server>\x00<path>" -> *openedDir, kept

func (c *copier) dirState(p string) *openedDir {
	e, _ := openedDirs.LoadOrStore(c.server+"\x00"+p, &openedDir{})
	return e.(*openedDir)
}

// openDir makes a folder writable for this copy; mode is what it gets back at
// the end. False when that was not needed or not possible. A folder another
// copy holds open keeps the mode noted then.
func (c *copier) openDir(p string, have, mode os.FileMode) bool {
	e := c.dirState(p)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.users == 0 {
		if mode&0o700 == 0o700 {
			return false
		}
		if set, _ := setMode(c.dc, p, have, mode|0o700); !set {
			return false
		}
		e.mode = mode
	}
	e.users++
	return true
}

func (c *copier) closeDir(p string) (set bool, err error) {
	e := c.dirState(p)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.users--; e.users > 0 {
		return true, nil
	}
	fi, err := c.dc.Stat(p)
	if err != nil {
		return false, err
	}
	return setMode(c.dc, p, fi.Mode(), e.mode)
}

// keepOwner gives a file the owner and group of the one it replaces, or the
// group alone, which is all a user other than root may do. False when the
// group could not be kept.
func keepOwner(cli *sftp.Client, p string, now os.FileInfo, old *sftp.FileStat) bool {
	cur, ok := now.Sys().(*sftp.FileStat)
	if old == nil || !ok || (cur.UID == old.UID && cur.GID == old.GID) {
		return true
	}
	if cli.Chown(p, int(old.UID), int(old.GID)) == nil {
		return true
	}
	return cur.GID == old.GID || cli.Chown(p, int(cur.UID), int(old.GID)) == nil
}

// setMode sets permission bits, and leaves a setgid bit the parent directory
// gave and a sticky one. False when the server did not set them. That is an error when it could
// have, and the file would be open to more people than it should be.
func setMode(cli *sftp.Client, p string, have, want os.FileMode) (set bool, err error) {
	if have.Perm() == want {
		return true, nil
	}
	err = cli.Chmod(p, want|have&(os.ModeSetgid|os.ModeSticky))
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

func (c *copier) run() (err error) {
	dc := c.dc
	var opened []string // folders their owner may not write to, open for the copy
	defer func() {
		// Also when the copy broke off. The inner ones first.
		for _, p := range slices.Backward(opened) {
			set, cerr := c.closeDir(p)
			if cerr != nil && err == nil {
				err = fmt.Errorf("target: %w", cerr)
			} else if cerr != nil {
				log.Printf("sftp: %s stayed writable after a broken-off copy: %v", p, cerr)
			}
			if !set {
				c.res.LostMode++
			}
		}
	}()
	for _, d := range c.dirs { // parents first
		select {
		case <-c.cancel:
			return ErrTransferCancelled
		default:
		}
		if fi, err := dc.Stat(d.dst); err == nil {
			if !fi.IsDir() {
				return fmt.Errorf("target: %s is not a folder", d.dst)
			}
			if d.fresh {
				return errAppeared(d.dst)
			}
			// Merged into, its permissions stay. Where they cannot be opened
			// for the copy, the first file says so.
			if c.openDir(d.dst, fi.Mode(), fi.Mode().Perm()) {
				opened = append(opened, d.dst)
			}
			continue
		}
		if err := dc.Mkdir(d.dst); err != nil {
			return fmt.Errorf("target: create %s: %w", d.dst, err)
		}
		fi, err := dc.Stat(d.dst)
		if err != nil {
			return fmt.Errorf("target: %w", err)
		}
		set, err := setMode(dc, d.dst, fi.Mode(), d.mode|0o700)
		if err != nil {
			return fmt.Errorf("target: %w", err)
		}
		if !set {
			c.res.LostMode++
		} else if c.openDir(d.dst, fi.Mode(), d.mode) {
			opened = append(opened, d.dst)
		}
	}
	prog := DirProgress{FilesTotal: len(c.files), BytesTotal: c.bytes}
	for i, it := range c.files {
		prog.CurrentPath, prog.FilesDone = it.rel, i
		c.onProgress(prog)
		base := prog.BytesDone
		n, err := c.file(it.src, it.dst, it.fresh, func(w, _ int64) {
			prog.BytesDone = base + w
			c.onProgress(prog)
		})
		prog.BytesDone = base + n
		if err != nil {
			return fmt.Errorf("%s: %w", it.rel, err)
		}
	}
	prog.CurrentPath, prog.FilesDone = "", len(c.files)
	c.onProgress(prog)
	return nil
}
