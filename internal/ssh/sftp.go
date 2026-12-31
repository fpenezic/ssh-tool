// SFTP client wrapper. We keep one *sftp.Client per session, lazily
// initialised on the first SFTP call. The underlying transport is the
// existing target ssh.Client at the end of the jump chain.
//
// Concurrent SFTP calls on the same session share the client (pkg/sftp
// is safe for concurrent use). Closing the client is deferred to session
// teardown; SetOnClose in session.go would normally take care of that,
// but we expose CloseSFTP for explicit cleanup paths too.

package ssh

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/pkg/sftp"
)

// SftpEntry is the wire format we hand back to the frontend. Mirrors
// sftp.FileInfo just enough to render a row.
type SftpEntry struct {
	Name    string `json:"name"`
	Path    string `json:"path"` // absolute path on the remote
	IsDir   bool   `json:"is_dir"`
	IsLink  bool   `json:"is_link"`
	Size    int64  `json:"size"`
	Mode    uint32 `json:"mode"`             // unix-style permission bits
	ModeStr string `json:"mode_str"`         // e.g. "-rw-r--r--"
	ModTime int64  `json:"mod_time"`         // unix seconds
	Target  string `json:"target,omitempty"` // symlink target if IsLink
	// UID/GID come from the raw SFTP attrs. Protocol v3 carries numbers
	// only - there is no name lookup over SFTP - so the UI shows the ids.
	// -1 means the server did not report them (some non-POSIX servers).
	UID int64 `json:"uid"`
	GID int64 `json:"gid"`
	// Owner/Group are resolved from the host's /etc/passwd and /etc/group
	// (see idnames.go) and are empty when the id is not in those files -
	// LDAP/SSSD accounts, or a server that refuses to serve them.
	Owner string `json:"owner,omitempty"`
	Group string `json:"group,omitempty"`
}

// sftpClient lazily creates and caches the *sftp.Client. Held as a value
// inside Session so callers can reuse one open SFTP session across many
// IPC calls.
type sftpHolder struct {
	mu     sync.Mutex
	client *sftp.Client
}

// SFTPClient returns a *sftp.Client for this session, creating one on
// first use. The client is closed when the session closes (the wait
// goroutine in session.go calls CloseSFTP via the onClose hook installed
// by app startup; see app.go).
func (s *Session) SFTPClient() (*sftp.Client, error) {
	h := s.sftpH()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.client != nil {
		return h.client, nil
	}
	tgt := s.TargetClient()
	if tgt == nil {
		return nil, errors.New("session has no target client")
	}
	cli, err := sftp.NewClient(tgt)
	if err != nil {
		return nil, explainSFTPOpenError(err)
	}
	h.client = cli
	return cli, nil
}

// ErrNoSFTPSubsystem marks an SFTP open that failed because the server has
// no working sftp subsystem, as opposed to a network or auth problem.
var ErrNoSFTPSubsystem = errors.New("the server has no working SFTP subsystem")

// explainSFTPOpenError names the two shapes of "SSH works, SFTP does not"
// for what they are. The raw errors - "subsystem request failed", or
// "error receiving version packet from server: server unexpectedly closed
// connection: unexpected EOF" - read like a network fault, and send people
// debugging their connection when the cause is one line of server config.
//
// The second shape is the common one on NAS firmware: sshd_config names an
// sftp-server binary the vendor did not ship, so sshd accepts the subsystem,
// fails to exec it, and closes the channel before the version packet.
func explainSFTPOpenError(err error) error {
	rejected := strings.Contains(err.Error(), "subsystem request failed")
	closed := errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF)
	if !rejected && !closed {
		return fmt.Errorf("open sftp: %w", err)
	}
	what := "closed"
	if rejected {
		what = "refused"
	}
	return fmt.Errorf("%w: SSH works, but the server %s the SFTP channel (open sftp: %v)",
		ErrNoSFTPSubsystem, what, err)
}

// CloseSFTP releases the cached SFTP client if one exists. Safe to call
// multiple times. Called from the session-close path.
func (s *Session) CloseSFTP() {
	h := s.sftpH()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.client != nil {
		_ = h.client.Close()
		h.client = nil
	}
}

// sftpH is the session's one SFTP holder, created once: two first callers
// (the SFTP browser and a fleet transfer) used to make one each and leak
// the client of the holder that lost.
func (s *Session) sftpH() *sftpHolder {
	s.sftpOnce.Do(func() {
		if s.sftp == nil { // tests hand in a ready holder
			s.sftp = &sftpHolder{}
		}
	})
	return s.sftp
}

// SftpList returns the directory at remotePath. If remotePath is empty,
// the user's home directory is listed. Symlinks are not followed for
// the entries themselves (so the user sees them as links), but the
// target is resolved into Target for display.
func (s *Session) SftpList(remotePath string) (string, []SftpEntry, error) {
	cli, err := s.SFTPClient()
	if err != nil {
		return "", nil, err
	}
	// pkg/sftp doesn't expand ~; Getwd returns the CWD which is the user's
	// home after a default OpenSSH login. "~/sub" has to be rewritten too,
	// not just a bare "~" - the path bar lets one be pasted straight in.
	if remotePath == "" || remotePath == "~" || strings.HasPrefix(remotePath, "~/") {
		home, err := cli.Getwd()
		if err != nil {
			return "", nil, fmt.Errorf("getwd: %w", err)
		}
		if strings.HasPrefix(remotePath, "~/") {
			remotePath = path.Join(home, remotePath[2:])
		} else {
			remotePath = home
		}
	}
	infos, err := cli.ReadDir(remotePath)
	if err != nil {
		return remotePath, nil, fmt.Errorf("readdir %s: %w", remotePath, err)
	}
	out := make([]SftpEntry, 0, len(infos))
	for _, fi := range infos {
		entry := fileInfoToEntry(fi, path.Join(remotePath, fi.Name()))
		if entry.IsLink {
			if tgt, err := cli.ReadLink(entry.Path); err == nil {
				entry.Target = tgt
			}
		}
		out = append(out, entry)
	}
	s.ResolveIDNames(out)
	return remotePath, out, nil
}

func fileInfoToEntry(fi os.FileInfo, fullPath string) SftpEntry {
	mode := fi.Mode()
	// Sys() is *sftp.FileStat for entries that came off the wire; anything
	// else (or a server that omitted the attrs) leaves the ids unknown.
	uid, gid := int64(-1), int64(-1)
	if st, ok := fi.Sys().(*sftp.FileStat); ok && st != nil {
		uid, gid = int64(st.UID), int64(st.GID)
	}
	return SftpEntry{
		Name:    fi.Name(),
		Path:    fullPath,
		IsDir:   fi.IsDir(),
		IsLink:  mode&os.ModeSymlink != 0,
		Size:    fi.Size(),
		Mode:    uint32(mode.Perm()),
		ModeStr: mode.String(),
		ModTime: fi.ModTime().Unix(),
		UID:     uid,
		GID:     gid,
	}
}

// SftpStat stat()s a single path. Used to refresh one row after a rename
// or upload without re-reading the whole directory.
func (s *Session) SftpStat(remotePath string) (*SftpEntry, error) {
	cli, err := s.SFTPClient()
	if err != nil {
		return nil, err
	}
	fi, err := cli.Stat(remotePath)
	if err != nil {
		return nil, err
	}
	e := fileInfoToEntry(fi, remotePath)
	return &e, nil
}

// SftpMkdir creates a directory; parents must already exist (matches
// `mkdir`, not `mkdir -p`).
func (s *Session) SftpMkdir(remotePath string) error {
	cli, err := s.SFTPClient()
	if err != nil {
		return err
	}
	return cli.Mkdir(remotePath)
}

// SftpRemove removes a file or empty directory. For non-empty directories
// the caller must walk children first; we don't recurse by accident.
func (s *Session) SftpRemove(remotePath string) error {
	cli, err := s.SFTPClient()
	if err != nil {
		return err
	}
	fi, err := cli.Lstat(remotePath) // a link itself goes, not what it leads to
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return cli.Remove(remotePath)
	}
	err = cli.RemoveDirectory(remotePath)
	if err != nil { // the server only says "Failure"
		if in, rerr := cli.ReadDir(remotePath); rerr == nil && len(in) > 0 {
			return fmt.Errorf("the folder %s is not empty", path.Base(remotePath))
		}
	}
	return err
}

// SftpRename moves / renames a remote path.
func (s *Session) SftpRename(oldPath, newPath string) error {
	cli, err := s.SFTPClient()
	if err != nil {
		return err
	}
	return cli.Rename(oldPath, newPath)
}

// SftpReadAll reads the entire remote file into memory. Capped by the
// caller - small previews only. Use SftpDownload for large files.
func (s *Session) SftpReadAll(remotePath string, maxBytes int64) ([]byte, error) {
	cli, err := s.SFTPClient()
	if err != nil {
		return nil, err
	}
	f, err := cli.Open(remotePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if maxBytes <= 0 {
		return io.ReadAll(f)
	}
	return io.ReadAll(io.LimitReader(f, maxBytes))
}

// SftpWriteFile replaces a remote file's contents in place, preserving its
// permission bits. Used by the quick-view editor, which only ever saves a
// file the user already opened.
//
// Why not reuse SftpUpload: it calls Create(), which truncates and applies
// the server's default mode. Saving /etc/nginx/nginx.conf that way would
// silently relax it to 0644. Here we stat first, write, then restore the
// mode we saw.
//
// expectedModTime guards against a lost update: the caller passes the
// mod-time it read the file at, and a mismatch aborts rather than
// overwriting whatever changed underneath. Pass 0 to skip the check.
//
// The write is not atomic - there is no rename dance, because a temp file
// next to the target would need the same ownership to be safe, and SFTP
// gives us no way to set that as a non-root user. A failed write mid-way
// therefore leaves a truncated file, same as any editor writing in place
// over SFTP.
func (s *Session) SftpWriteFile(remotePath string, data []byte, expectedModTime int64) error {
	cli, err := s.SFTPClient()
	if err != nil {
		return err
	}
	fi, statErr := cli.Stat(remotePath)
	if statErr != nil {
		return fmt.Errorf("stat %s: %w", remotePath, statErr)
	}
	if fi.IsDir() {
		return fmt.Errorf("%s is a directory", remotePath)
	}
	if expectedModTime != 0 && fi.ModTime().Unix() != expectedModTime {
		return fmt.Errorf(
			"file changed on the server since it was opened (modified %s) - reopen it before saving",
			fi.ModTime().Format(time.RFC3339),
		)
	}
	mode := fi.Mode().Perm()

	f, err := cli.OpenFile(remotePath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return fmt.Errorf("open %s for writing: %w", remotePath, err)
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return fmt.Errorf("write %s: %w", remotePath, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close %s: %w", remotePath, err)
	}
	// Restore the mode we found. OpenFile above does not change it on an
	// existing file, but a server that created it fresh would apply its own
	// default, so set it back explicitly.
	if err := cli.Chmod(remotePath, mode); err != nil {
		return fmt.Errorf("restore mode on %s: %w", remotePath, err)
	}
	return nil
}

// TransferProgress is a chunk of progress info emitted during up/down.
type TransferProgress struct {
	TransferID string `json:"transfer_id"`
	Bytes      int64  `json:"bytes"`
	Total      int64  `json:"total"`
	Done       bool   `json:"done"`
	Err        string `json:"err,omitempty"`
	// Recursive transfer fields (zero for single-file transfers).
	FilesDone   int    `json:"files_done,omitempty"`
	FilesTotal  int    `json:"files_total,omitempty"`
	CurrentPath string `json:"current_path,omitempty"`
	// Notes: what a finished server to server copy could not do as asked.
	Notes []string `json:"notes,omitempty"`
}

// progressEvery is the time between two progress callbacks; the tests want each.
var progressEvery = 100 * time.Millisecond

// progress throttles progress callbacks to one every progressEvery, besides the
// first (where a resumed one starts) and the one at the end. By time only:
// by amount as well, a fast network sent over a thousand a second and the
// window did nothing but draw them. Shared by the download side
// (counts bytes written locally) and the upload side (counts bytes read
// from the local file).
type progress struct {
	bytes    int64
	total    int64
	onChunk  func(written, total int64)
	lastEmit time.Time
}

func newProgress(total int64, onChunk func(written, total int64)) *progress {
	return &progress{
		total:   total,
		onChunk: onChunk,
	}
}

func (p *progress) add(n int) {
	p.bytes += int64(n)
	now := time.Now()
	if now.Sub(p.lastEmit) >= progressEvery || p.bytes == p.total {
		p.onChunk(p.bytes, p.total)
		p.lastEmit = now
	}
}

// progressWriter is the download-side sink: counts what lands locally
// and aborts the transfer by failing the next write once cancel closes.
type progressWriter struct {
	w      io.Writer
	p      *progress
	cancel <-chan struct{}
}

func (w *progressWriter) Write(b []byte) (int, error) {
	select {
	case <-w.cancel:
		return 0, ErrTransferCancelled
	default:
	}
	n, err := w.w.Write(b)
	w.p.add(n)
	return n, err
}

// progressReader is the upload-side source, same contract as
// progressWriter. It counts bytes handed to the SFTP client, which runs
// up to maxConcurrentRequests packets ahead of the server's acks, so the
// figure leads the wire by a couple of MB at most.
type progressReader struct {
	r      io.Reader
	p      *progress
	cancel <-chan struct{}
}

func (r *progressReader) Read(b []byte) (int, error) {
	select {
	case <-r.cancel:
		return 0, ErrTransferCancelled
	default:
	}
	n, err := r.r.Read(b)
	r.p.add(n)
	return n, err
}

// Transfers write to "<dest>.part" and rename onto the destination only
// once every byte is there. A cancelled or dropped transfer used to leave
// a truncated file under the real name, indistinguishable from a complete
// one; now it leaves a .part, and the next transfer of the same file
// picks up from it.
const PartSuffix = ".part"

// resumeCheckBytes is how much of a .part's tail is compared against the
// source before resuming from it. A .part is only ever ours, but the
// source can change between attempts (a log that rotated, a rebuilt
// artifact under the same name); appending to a prefix of a different
// file would produce a corrupt result that looks complete. Comparing the
// tail catches that for the price of one small read on each side. It is
// not a full hash - that needs sha256sum on the host, which SFTP-only
// accounts do not have.
const resumeCheckBytes = 64 * 1024

// resumeOffset decides where a transfer into an existing .part starts:
// its size when that is a proper prefix-or-whole of the source and the
// tails match, otherwise 0 (start over, truncating the .part).
func resumeOffset(partSize, srcSize int64, src, part io.ReaderAt) int64 {
	if partSize <= 0 || partSize > srcSize {
		return 0
	}
	n := int64(resumeCheckBytes)
	if n > partSize {
		n = partSize
	}
	a := make([]byte, n)
	b := make([]byte, n)
	if _, err := src.ReadAt(a, partSize-n); err != nil && err != io.EOF {
		return 0
	}
	if _, err := part.ReadAt(b, partSize-n); err != nil && err != io.EOF {
		return 0
	}
	if !bytes.Equal(a, b) {
		return 0
	}
	return partSize
}

// SftpDownload streams a remote file to a local path. Progress is
// reported via onProgress; the caller is responsible for routing those
// to the frontend. cancel may be closed to abort the transfer mid-way.
// The returned count is the file's bytes now on disk, resumed ones
// included.
//
// File.WriteTo, not a Read loop: pkg/sftp's Read with a 64 KB buffer
// keeps two 32 KB packets in flight, so throughput is bound by RTT, not
// the link - measured at about half of OpenSSH scp on the same host.
// WriteTo pipelines up to the client's 64 concurrent requests.
func (s *Session) SftpDownload(remotePath, localPath string, onProgress func(written, total int64), cancel <-chan struct{}) (int64, error) {
	cli, err := s.SFTPClient()
	if err != nil {
		return 0, err
	}
	return downloadFile(cli, remotePath, localPath, onProgress, cancel)
}

// downloadFile is SftpDownload on any SFTP client (see uploadFile).
func downloadFile(cli *sftp.Client, remotePath, localPath string, onProgress func(written, total int64), cancel <-chan struct{}) (int64, error) {
	fi, err := cli.Stat(remotePath)
	if err != nil {
		return 0, err
	}
	if fi.IsDir() {
		return 0, errors.New("download: source is a directory")
	}
	src, err := cli.Open(remotePath)
	if err != nil {
		return 0, err
	}
	defer src.Close()

	done, err := reserve(localFile(localPath), localFile(localPath+PartSuffix))
	if err != nil {
		return 0, err
	}
	defer done()
	part := localPath + PartSuffix
	dst, err := os.OpenFile(part, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return 0, err
	}
	var off int64
	if pi, err := dst.Stat(); err == nil {
		off = resumeOffset(pi.Size(), fi.Size(), src, dst)
	}
	if err := dst.Truncate(off); err != nil {
		dst.Close()
		return 0, err
	}
	if _, err := dst.Seek(off, io.SeekStart); err != nil {
		dst.Close()
		return 0, err
	}
	if _, err := src.Seek(off, io.SeekStart); err != nil {
		dst.Close()
		return 0, err
	}
	prog := newProgress(fi.Size(), onProgress)
	prog.bytes = off
	n, err := src.WriteTo(&progressWriter{w: dst, p: prog, cancel: cancel})
	if err == nil {
		err = wholeFile(src, fi, off+n)
	}
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return off + n, err
	}
	// os.Rename replaces an existing file on Windows too (MoveFileEx
	// with REPLACE_EXISTING); the Save dialog already asked about it.
	if err := os.Rename(part, localPath); err != nil {
		return off + n, err
	}
	return off + n, nil
}

// SftpUpload streams a local file to the remote. Progress, cancel, the
// .part and the resume rules match SftpDownload. It goes through
// ReadFromWithConcurrency rather than a Write loop for the same reason;
// plain ReadFrom would not do: it only pipelines when the client was
// built with UseConcurrentWrites, and it sizes the pipeline from the
// reader, which the progress wrapper hides.
//
// server names the server, the same for every session to it (see SftpCopy).
func (s *Session) SftpUpload(server, localPath, remotePath string, onProgress func(written, total int64), cancel <-chan struct{}) (int64, error) {
	cli, err := s.SFTPClient()
	if err != nil {
		return 0, err
	}
	return uploadFile(cli, server, localPath, remotePath, onProgress, cancel)
}

// wholeFile checks what a transfer read, got bytes in all, against the file as it
// was at the start: one that is cut while it is read ends early without an error,
// and must not pass for all of it. Some files are shorter than they say (those in
// /sys report a page), so one that has not changed is fine.
func wholeFile(src interface{ Stat() (os.FileInfo, error) }, was os.FileInfo, got int64) error {
	if got >= was.Size() {
		return nil
	}
	now, err := src.Stat()
	if err != nil {
		return fmt.Errorf("the file ended early: %w", err)
	}
	if now.Size() == was.Size() && now.ModTime().Equal(was.ModTime()) {
		return nil
	}
	return errors.New("the file became shorter while it was transferred, start again")
}

// uploadFile is SftpUpload on any SFTP client - the session's cached one,
// or a fleet upload's own per-host client.
func uploadFile(cli *sftp.Client, server, localPath, remotePath string, onProgress func(written, total int64), cancel <-chan struct{}) (int64, error) {
	src, err := os.Open(localPath)
	if err != nil {
		return 0, err
	}
	defer src.Close()
	fi, err := src.Stat()
	if err != nil {
		return 0, err
	}

	place := remoteFile(cli, server, remotePath)
	done, err := reserve(place, place+PartSuffix)
	if err != nil {
		return 0, err
	}
	defer done()
	part := remotePath + PartSuffix
	dst, err := openPart(cli, part, false)
	if err != nil {
		return 0, err
	}
	var off int64
	if pi, err := dst.Stat(); err == nil {
		off = resumeOffset(pi.Size(), fi.Size(), src, dst)
	}
	if err := dst.Truncate(off); err != nil {
		dst.Close()
		return 0, err
	}
	if _, err := dst.Seek(off, io.SeekStart); err != nil {
		dst.Close()
		return 0, err
	}
	if _, err := src.Seek(off, io.SeekStart); err != nil {
		dst.Close()
		return 0, err
	}
	prog := newProgress(fi.Size(), onProgress)
	prog.bytes = off
	// 0 = the client's maximum (64 requests in flight).
	n, err := dst.ReadFromWithConcurrency(&progressReader{r: src, p: prog, cancel: cancel}, 0)
	if err != nil {
		dropAfterHole(cli, dst)
	} else {
		err = wholeFile(src, fi, off+n)
	}
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return off + n, err
	}
	return off + n, renameReplacing(cli, part, remotePath)
}

// openPart opens a partial file to go on with it, or makes a new one. A link
// under the name goes, it would lead the content to another file. ours: the
// name is one only this app gives, so a file left read-only there goes too (one
// that somebody else is writing is not read-only for its owner).
// SFTP cannot open without following links, so a swap between the look and the
// open is still possible for one that is resumed.
func openPart(cli *sftp.Client, part string, ours bool) (*sftp.File, error) {
	if fi, err := cli.Lstat(part); err == nil {
		if fi.Mode()&os.ModeSymlink == 0 {
			f, err := cli.OpenFile(part, os.O_RDWR)
			if !ours || !fi.Mode().IsRegular() || fi.Mode().Perm()&0o200 != 0 || !errors.Is(err, os.ErrPermission) {
				return f, err
			}
		}
		if err := cli.Remove(part); err != nil {
			return nil, err
		}
	}
	return cli.OpenFile(part, os.O_RDWR|os.O_CREATE|os.O_EXCL)
}

// dropAfterHole cuts a .part after a failed concurrent write to what is there
// without a gap: writes behind the failed one may have landed, and a resume
// compares only the tail. The library leaves the offset at the first error.
// One that cannot be cut goes altogether. With the connection gone neither
// works, but then no write behind a failed one landed either: servers take
// them in order.
func dropAfterHole(cli *sftp.Client, part *sftp.File) {
	safe, err := part.Seek(0, io.SeekCurrent)
	if err == nil {
		err = part.Truncate(safe)
	}
	if err != nil {
		if rerr := cli.Remove(part.Name()); rerr != nil {
			log.Printf("sftp: %s may have a gap and could not be removed: %v", part.Name(), rerr)
		}
	}
}

// renameReplacing moves a finished .part onto its destination. Plain
// SFTP v3 RENAME fails when the target exists (OpenSSH follows the spec
// there), so the posix-rename extension goes first: atomic, and it
// replaces. On servers without it the old file steps aside first, which
// leaves a short window with no file under the name, and comes back when the
// new one cannot take its place.
func renameReplacing(cli *sftp.Client, from, to string) error {
	if err := cli.PosixRename(from, to); err == nil {
		return nil
	}
	there, err := cli.Lstat(to)
	if err != nil {
		return cli.Rename(from, to)
	}
	if there.IsDir() {
		return fmt.Errorf("there is a folder named %s", to)
	}
	aside := shortName(to) + "." + uuid.NewString()[:8] + ".old"
	if err := cli.Rename(to, aside); err != nil {
		return err
	}
	if err := cli.Rename(from, to); err != nil {
		if berr := cli.Rename(aside, to); berr != nil {
			return fmt.Errorf("%w; the file that was there is now %s", err, aside)
		}
		return err
	}
	if err := cli.Remove(aside); err != nil {
		log.Printf("sftp: the replaced %s stayed as %s: %v", to, aside, err)
	}
	return nil
}

// ErrTransferCancelled is returned when the cancel channel fires mid-copy.
var ErrTransferCancelled = errors.New("transfer cancelled")

// DirProgress is the aggregate state of a recursive transfer.
type DirProgress struct {
	FilesDone   int    `json:"files_done"`
	FilesTotal  int    `json:"files_total"`
	BytesDone   int64  `json:"bytes_done"`
	BytesTotal  int64  `json:"bytes_total"`
	CurrentPath string `json:"current_path"`
}

// perFolder limits what a folder reports to one every progressEvery, besides
// the first and the one at the end: every file brings events of its own, and
// small ones come by the hundred in a second. What is held back follows when
// the time is up, or the window would name the file before for as long as a
// large one takes. After stop nothing is reported any more.
func perFolder(onProgress func(DirProgress)) (report func(DirProgress), stop func()) {
	var (
		mu    sync.Mutex // also keeps the reports in order
		last  time.Time
		held  *DirProgress
		timer *time.Timer
		over  bool
	)
	send := func(p DirProgress) {
		held, last = nil, time.Now()
		onProgress(p)
	}
	report = func(p DirProgress) {
		mu.Lock()
		defer mu.Unlock()
		wait := progressEvery - time.Since(last)
		if wait <= 0 || p.FilesDone == p.FilesTotal {
			send(p)
			return
		}
		held = &p
		if timer == nil {
			timer = time.AfterFunc(wait, func() {
				mu.Lock()
				defer mu.Unlock()
				timer = nil
				if held != nil && !over {
					send(*held)
				}
			})
		}
	}
	stop = func() {
		mu.Lock()
		defer mu.Unlock()
		over = true
		if timer != nil {
			timer.Stop()
		}
	}
	return report, stop
}

// SftpDownloadDir mirrors a remote directory tree into a local one.
// Walks the remote tree first to learn the total file count + byte
// count for accurate progress, then downloads sequentially. Symlinks
// are skipped (we don't recreate them locally). cancel aborts mid-
// transfer; partial files are left as-is for the caller to clean.
func (s *Session) SftpDownloadDir(remoteRoot, localRoot string, onProgress func(DirProgress), cancel <-chan struct{}) error {
	cli, err := s.SFTPClient()
	if err != nil {
		return err
	}
	// Canonicalise localRoot so the boundary check below compares
	// against an absolute, lexical form. EvalSymlinks would be nicer
	// but fails if the dir doesn't exist yet (it usually does - the
	// user picked it - but be conservative).
	rootAbs, err := filepath.Abs(localRoot)
	if err != nil {
		return fmt.Errorf("resolve local root: %w", err)
	}
	rootAbs = filepath.Clean(rootAbs)

	// safeJoin returns the local path for `rel` only if the joined
	// result stays underneath localRoot. A hostile SFTP server could
	// otherwise feed a Walk that emits paths whose Rel-to-remoteRoot
	// contains `..` (or absolute paths altogether), and Join would
	// happily resolve to ~/.ssh/authorized_keys, ~/.bashrc, etc.
	// This is the C2 fix from the security audit.
	safeJoin := func(rel string) (string, bool) {
		if rel == "" || rel == "." {
			return rootAbs, true
		}
		// Reject absolute paths outright - Rel between two unrelated
		// paths can return them. The downloaded tree only ever uses
		// paths relative to remoteRoot.
		if filepath.IsAbs(rel) {
			return "", false
		}
		joined := filepath.Clean(filepath.Join(rootAbs, rel))
		// joined must be rootAbs itself OR be inside it. Boundary
		// check uses the trailing separator to avoid the classic
		// prefix-match false positive (`/foo` vs `/foobar`).
		if joined == rootAbs {
			return joined, true
		}
		sep := string(filepath.Separator)
		if !strings.HasPrefix(joined, rootAbs+sep) {
			return "", false
		}
		return joined, true
	}

	// Walk + plan.
	type item struct {
		Remote string
		Local  string
		Size   int64
	}
	var items []item
	var dirs []string
	var totalBytes int64

	walker := cli.Walk(remoteRoot)
	for walker.Step() {
		if werr := walker.Err(); werr != nil {
			return fmt.Errorf("walk %s: %w", walker.Path(), werr)
		}
		fi := walker.Stat()
		if fi == nil {
			continue
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			continue
		}
		rel, _ := filepath.Rel(remoteRoot, walker.Path())
		if rel == "." {
			rel = ""
		}
		local, ok := safeJoin(rel)
		if !ok {
			return fmt.Errorf("refusing %q: resolves outside download root", walker.Path())
		}
		if fi.IsDir() {
			dirs = append(dirs, local)
		} else {
			items = append(items, item{Remote: walker.Path(), Local: local, Size: fi.Size()})
			totalBytes += fi.Size()
		}
	}
	// Create local directory skeleton up front.
	if err := os.MkdirAll(rootAbs, 0o755); err != nil {
		return err
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}

	onProgress, stop := perFolder(onProgress)
	defer stop()
	prog := DirProgress{FilesTotal: len(items), BytesTotal: totalBytes}
	for i, it := range items {
		select {
		case <-cancel:
			return ErrTransferCancelled
		default:
		}
		// Use the path validated at walk-time, not a re-derived one.
		rel, _ := filepath.Rel(rootAbs, it.Local)
		prog.CurrentPath = rel
		prog.FilesDone = i
		onProgress(prog)
		_ = os.MkdirAll(filepath.Dir(it.Local), 0o755)
		base := prog.BytesDone
		n, derr := s.SftpDownload(it.Remote, it.Local, func(w, _ int64) {
			prog.BytesDone = base + w
			onProgress(prog)
		}, cancel)
		prog.BytesDone = base + n
		if derr != nil {
			return fmt.Errorf("download %s: %w", rel, derr)
		}
	}
	prog.FilesDone = len(items)
	prog.CurrentPath = ""
	onProgress(prog)
	return nil
}

// SftpUploadDir mirrors a local directory tree into a remote one.
// Mirror logic + symlink rules match SftpDownloadDir.
func (s *Session) SftpUploadDir(server, localRoot, remoteRoot string, onProgress func(DirProgress), cancel <-chan struct{}) error {
	cli, err := s.SFTPClient()
	if err != nil {
		return err
	}
	_, err = uploadDir(cli, server, localRoot, remoteRoot, onProgress, cancel, nil)
	return err
}

// uploadPolicy lets a caller of uploadDir leave some files alone and act
// on each one written. Both are optional.
type uploadPolicy struct {
	// skip reports that the remote file should be left as it is.
	skip func(local os.FileInfo, remotePath string) bool
	// after runs once a file is in place (chmod, mtime).
	after func(local os.FileInfo, remotePath string) error
}

// uploadDir mirrors a local tree into remoteRoot on cli. Returns how many
// files the policy skipped; skipped bytes still count as done, so the
// progress bar reaches the end.
func uploadDir(cli *sftp.Client, server, localRoot, remoteRoot string, onProgress func(DirProgress), cancel <-chan struct{}, pol *uploadPolicy) (int, error) {
	type item struct {
		Local string
		Size  int64
	}
	var items []item
	var dirs []string
	var totalBytes int64

	werr := filepath.Walk(localRoot, func(p string, info os.FileInfo, e error) error {
		if e != nil {
			return e
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		rel, _ := filepath.Rel(localRoot, p)
		if rel == "." {
			rel = ""
		}
		remote := path.Join(remoteRoot, filepath.ToSlash(rel))
		if info.IsDir() {
			dirs = append(dirs, remote)
		} else {
			items = append(items, item{Local: p, Size: info.Size()})
			totalBytes += info.Size()
		}
		return nil
	})
	if werr != nil {
		return 0, werr
	}
	// Make remote dirs (parents before children - Walk returns parents
	// first so the order is already correct).
	if err := cli.MkdirAll(remoteRoot); err != nil && !strings.Contains(err.Error(), "exists") {
		return 0, err
	}
	for _, d := range dirs {
		if err := cli.MkdirAll(d); err != nil && !strings.Contains(err.Error(), "exists") {
			return 0, err
		}
	}

	skipped := 0
	onProgress, stop := perFolder(onProgress)
	defer stop()
	prog := DirProgress{FilesTotal: len(items), BytesTotal: totalBytes}
	for i, it := range items {
		select {
		case <-cancel:
			return skipped, ErrTransferCancelled
		default:
		}
		rel, _ := filepath.Rel(localRoot, it.Local)
		remotePath := path.Join(remoteRoot, filepath.ToSlash(rel))
		prog.CurrentPath = rel
		prog.FilesDone = i
		onProgress(prog)
		// Parent might not exist if a stray top-level file landed first;
		// safe to attempt.
		_ = cli.MkdirAll(path.Dir(remotePath))
		var fi os.FileInfo
		if pol != nil {
			var serr error
			if fi, serr = os.Stat(it.Local); serr != nil {
				return skipped, fmt.Errorf("upload %s: %w", rel, serr)
			}
			if pol.skip != nil && pol.skip(fi, remotePath) {
				skipped++
				prog.BytesDone += it.Size
				continue
			}
		}
		base := prog.BytesDone
		n, uerr := uploadFile(cli, server, it.Local, remotePath, func(w, _ int64) {
			prog.BytesDone = base + w
			onProgress(prog)
		}, cancel)
		prog.BytesDone = base + n
		if uerr != nil {
			return skipped, fmt.Errorf("upload %s: %w", rel, uerr)
		}
		if pol != nil && pol.after != nil {
			if err := pol.after(fi, remotePath); err != nil {
				return skipped, fmt.Errorf("upload %s: %w", rel, err)
			}
		}
	}
	prog.FilesDone = len(items)
	prog.CurrentPath = ""
	onProgress(prog)
	return skipped, nil
}
