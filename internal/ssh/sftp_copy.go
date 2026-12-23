package ssh

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"github.com/pkg/sftp"
)

// SftpCopy copies files and directory trees from one server into the directory
// dstDir of another, one after the other. The data passes through this machine
// without touching its disk, so the servers need no way to each other. Files
// keep their permission bits. Links inside a tree and special files are left
// out and counted in skipped.
//
// sameServer says both sessions lead to one server: a copy onto itself or into
// its own tree is refused then. Progress of one single file has FilesTotal 0.
func SftpCopy(from *Session, srcs []string, to *Session, dstDir string, sameServer bool, onProgress func(DirProgress), cancel <-chan struct{}) (skipped int, err error) {
	sc, err := from.SFTPClient()
	if err != nil {
		return 0, fmt.Errorf("source: %w", err)
	}
	dc, err := to.SFTPClient()
	if err != nil {
		return 0, fmt.Errorf("target: %w", err)
	}
	dstDir, err = dc.RealPath(dstDir)
	if err != nil {
		return 0, fmt.Errorf("target: %w", err)
	}
	var plan copyPlan
	for _, src := range srcs {
		dst := path.Join(dstDir, path.Base(src))
		fi, err := sc.Stat(src)
		if err != nil {
			return 0, fmt.Errorf("source: %s: %w", src, err)
		}
		if sameServer || from == to {
			real, err := sc.RealPath(src)
			if err != nil {
				return 0, fmt.Errorf("source: %w", err)
			}
			if real == dst || path.Clean(src) == dst {
				return 0, fmt.Errorf("%s is already there", src)
			}
			if fi.IsDir() && underRemote(real, dst) {
				return 0, fmt.Errorf("%s cannot be copied into itself", src)
			}
		}
		if !fi.IsDir() {
			if len(srcs) == 1 {
				_, err := copyFile(sc, src, dc, dst, func(w, total int64) {
					onProgress(DirProgress{BytesDone: w, BytesTotal: total})
				}, cancel)
				return 0, err
			}
			if !fi.Mode().IsRegular() {
				plan.skipped++
				continue
			}
			plan.files = append(plan.files, copyItem{src: src, dst: dst, rel: path.Base(src), size: fi.Size()})
			plan.bytes += fi.Size()
			continue
		}
		if err := plan.addTree(sc, path.Clean(src), dst, cancel); err != nil {
			return plan.skipped, err
		}
	}
	return plan.skipped, plan.run(sc, dc, onProgress, cancel)
}

// underRemote reports p strictly below root, both clean.
func underRemote(root, p string) bool {
	return strings.HasPrefix(p, strings.TrimSuffix(root, "/")+"/") && p != root
}

// copyFile is downloadFile and uploadFile end to end: concurrent reads on one
// side, concurrent writes on the other, with the same .part and resume rules.
func copyFile(sc *sftp.Client, srcPath string, dc *sftp.Client, dstPath string, onProgress func(written, total int64), cancel <-chan struct{}) (int64, error) {
	fi, err := sc.Stat(srcPath)
	if err != nil {
		return 0, fmt.Errorf("source: %w", err)
	}
	if !fi.Mode().IsRegular() {
		return 0, errors.New("source: not a regular file")
	}
	mode := fi.Mode().Perm()
	if di, err := dc.Stat(dstPath); err == nil {
		if di.IsDir() {
			return 0, errors.New("target: there is a folder with that name")
		}
		mode = di.Mode().Perm() // replaced, not changed in who may read it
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

	part := dstPath + PartSuffix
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
	// Before any content is in it: a private file must not be readable to
	// others while it is on its way. Writable, so that it can be resumed.
	if err := setMode(dc, part, pi.Mode().Perm(), mode|0o200); err != nil {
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
		dropAfterHole(dst)
		return off + n, err
	}
	closed = true
	if err := dst.Close(); err != nil {
		return off + n, fmt.Errorf("target: %w", err)
	}
	if mode&0o200 == 0 {
		if err := setMode(dc, part, mode|0o200, mode); err != nil {
			return off + n, fmt.Errorf("target: %w", err)
		}
	}
	if err := renameReplacing(dc, part, dstPath); err != nil {
		return off + n, fmt.Errorf("target: %w", err)
	}
	return off + n, nil
}

// setMode sets permission bits. A server that cannot is an error only when
// the file would be open to more people than it should be.
func setMode(cli *sftp.Client, p string, have, want os.FileMode) error {
	if have == want {
		return nil
	}
	err := cli.Chmod(p, want)
	var st *sftp.StatusError
	unsupported := errors.As(err, &st) && st.FxCode() == sftp.ErrSSHFxOpUnsupported
	if err == nil || have&^want == 0 || unsupported {
		return nil
	}
	return fmt.Errorf("set permissions on %s: %w", p, err)
}

type copyItem struct {
	src, dst, rel string
	size          int64
	mode          os.FileMode
}

// copyPlan is everything a copy will do, known before anything is written.
type copyPlan struct {
	files, dirs []copyItem
	bytes       int64
	skipped     int
}

func (c *copyPlan) addTree(sc *sftp.Client, srcRoot, dstRoot string, cancel <-chan struct{}) error {
	// "/.": a walk does not follow a link it starts at.
	walker := sc.Walk(srcRoot + "/.")
	for walker.Step() {
		select {
		case <-cancel:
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
		it := copyItem{src: p, dst: path.Join(dstRoot, sub), rel: path.Join(path.Base(srcRoot), sub), size: fi.Size(), mode: fi.Mode().Perm()}
		switch {
		case fi.IsDir():
			c.dirs = append(c.dirs, it)
		case fi.Mode().IsRegular():
			c.files = append(c.files, it)
			c.bytes += it.size
		default:
			c.skipped++
		}
	}
	return nil
}

func (c *copyPlan) run(sc, dc *sftp.Client, onProgress func(DirProgress), cancel <-chan struct{}) error {
	for _, d := range c.dirs { // parents first
		select {
		case <-cancel:
			return ErrTransferCancelled
		default:
		}
		if fi, err := dc.Stat(d.dst); err == nil {
			if !fi.IsDir() {
				return fmt.Errorf("target: %s is not a folder", d.dst)
			}
			continue // merged into, its permissions stay
		}
		if err := dc.Mkdir(d.dst); err != nil {
			return fmt.Errorf("target: create %s: %w", d.dst, err)
		}
		// 0777: what the server gave it is not known here.
		if err := setMode(dc, d.dst, 0o777, d.mode|0o700); err != nil {
			return fmt.Errorf("target: %w", err)
		}
	}
	prog := DirProgress{FilesTotal: len(c.files), BytesTotal: c.bytes}
	for i, it := range c.files {
		prog.CurrentPath, prog.FilesDone = it.rel, i
		onProgress(prog)
		base := prog.BytesDone
		n, err := copyFile(sc, it.src, dc, it.dst, func(w, _ int64) {
			prog.BytesDone = base + w
			onProgress(prog)
		}, cancel)
		prog.BytesDone = base + n
		if err != nil {
			return fmt.Errorf("%s: %w", it.rel, err)
		}
	}
	prog.CurrentPath, prog.FilesDone = "", len(c.files)
	onProgress(prog)
	return nil
}
