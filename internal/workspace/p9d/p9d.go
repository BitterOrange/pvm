// Package p9d implements a pure-Go 9P2000.L server confined to a single
// host directory via os.Root, designed to run over the daemon's
// virtio-serial stream channel.
package p9d

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"io/fs"
	"log"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	maxInFlight      = 64
	hostStatCacheTTL = 10 * time.Millisecond
	maxStatEntries   = 16384
)

// Options configures a p9d server instance.
type Options struct {
	ReadOnly    bool
	UID         uint32
	GID         uint32
	DeriveModes *bool
	OnAttached  func()
}

type fidState struct {
	mu         sync.Mutex
	path       string
	file       *os.File
	writable   bool
	isDir      bool
	dirEntries []dirEntry
	closed     bool
}

type dirEntry struct {
	qid   qid
	dtype uint8
	name  string
	fi    os.FileInfo
}

type statCacheEntry struct {
	fi      os.FileInfo
	expires time.Time
}

type inflightEntry struct {
	cancel context.CancelFunc
	done   chan struct{}
}

type server struct {
	root        *os.Root
	rootPath    string
	rw          io.ReadWriteCloser
	opts        Options
	deriveModes bool
	uid         uint32
	gid         uint32
	msize       atomic.Uint32

	writeMu sync.Mutex

	fidMu sync.Mutex
	fids  map[uint32]*fidState

	openWriteCount atomic.Int32
	openWriteMu    sync.RWMutex
	openWrites     map[string][]*os.File

	statMu sync.Mutex
	stats  map[string]statCacheEntry

	inFlightMu sync.Mutex
	inFlight   map[uint16]*inflightEntry

	execMu sync.Mutex
	exec   map[string]execEntry

	attachedOnce sync.Once
	wg           sync.WaitGroup
}

// Serve handles 9P2000.L requests on rw for root until EOF, ctx cancellation,
// or a fatal framing error. It closes rw before returning.
func Serve(ctx context.Context, rw io.ReadWriteCloser, root string, opts Options) error {
	defer rw.Close()

	r, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer r.Close()

	deriveModes := runtime.GOOS == "windows"
	if opts.DeriveModes != nil {
		deriveModes = *opts.DeriveModes
	}
	uid, gid := opts.UID, opts.GID
	if deriveModes && uid == 0 && gid == 0 {
		uid, gid = 1000, 1000
	}

	s := &server{
		root:        r,
		rootPath:    root,
		rw:          rw,
		opts:        opts,
		deriveModes: deriveModes,
		uid:         uid,
		gid:         gid,
		fids:        make(map[uint32]*fidState),
		inFlight:    make(map[uint16]*inflightEntry),
	}
	s.msize.Store(MaxMSize)

	stop := context.AfterFunc(ctx, func() {
		_ = rw.Close()
	})
	defer stop()

	br := bufio.NewReaderSize(rw, 2*MaxMSize)
	sem := make(chan struct{}, maxInFlight)
	var hdr [headerSize]byte

	defer func() {
		s.wg.Wait()
		s.closeAllFids()
	}()

	for {
		if _, err := io.ReadFull(br, hdr[:]); err != nil {
			if ctx.Err() != nil || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return nil
			}
			return err
		}

		size := binary.LittleEndian.Uint32(hdr[0:4])
		typ := hdr[4]
		tag := binary.LittleEndian.Uint16(hdr[5:7])
		maxSize := s.msize.Load()
		if size < headerSize || size > maxSize {
			return fmt.Errorf("p9d: invalid message size %d (max %d)", size, maxSize)
		}

		payload := make([]byte, size-headerSize)
		if len(payload) > 0 {
			if _, err := io.ReadFull(br, payload); err != nil {
				if ctx.Err() != nil || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
					return nil
				}
				return err
			}
		}

		if typ == msgTversion {
			s.wg.Wait()
			s.closeAllFids()
			s.handleVersion(tag, payload)
			continue
		}

		if typ == msgTflush {
			s.handleFlush(ctx, tag, payload)
			continue
		}

		// Handle FID lifecycle operations synchronously in wire order to avoid
		// goroutine scheduling overhead and ensure Tclunk closes Windows file
		// handles before a subsequent Tunlinkat runs.
		if typ == msgTattach || typ == msgTwalk || typ == msgTclunk {
			s.dispatch(ctx, typ, tag, payload)
			continue
		}

		reqCtx, cancel := context.WithCancel(ctx)
		entry := &inflightEntry{cancel: cancel, done: make(chan struct{})}
		s.inFlightMu.Lock()
		s.inFlight[tag] = entry
		s.inFlightMu.Unlock()

		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			cancel()
			s.removeInFlight(tag, entry)
			close(entry.done)
			return nil
		}

		s.wg.Add(1)
		go func(typ uint8, tag uint16, payload []byte, reqCtx context.Context, entry *inflightEntry) {
			defer s.wg.Done()
			defer func() {
				<-sem
				s.removeInFlight(tag, entry)
				entry.cancel()
				close(entry.done)
			}()
			s.dispatch(reqCtx, typ, tag, payload)
		}(typ, tag, payload, reqCtx, entry)
	}
}

func (s *server) removeInFlight(tag uint16, entry *inflightEntry) {
	s.inFlightMu.Lock()
	if s.inFlight[tag] == entry {
		delete(s.inFlight, tag)
	}
	s.inFlightMu.Unlock()
}

func (s *server) writeFrame(typ uint8, tag uint16, payload []byte) {
	frame := buildFrame(typ, tag, payload)
	s.writeMu.Lock()
	_, _ = s.rw.Write(frame)
	s.writeMu.Unlock()
}

func (s *server) writeError(tag uint16, errno uint32) {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], errno)
	s.writeFrame(msgRlerror, tag, b[:])
}

func (s *server) handleVersion(tag uint16, payload []byte) {
	d := newDec(payload)
	reqMSize := d.u32()
	ver := d.str()
	if d.err != nil {
		s.writeError(tag, eProto)
		return
	}
	msize := reqMSize
	if msize > MaxMSize {
		msize = MaxMSize
	}
	if msize < minMSize {
		msize = minMSize
	}
	s.msize.Store(msize)

	respVer := unknownVersion
	if ver == versionString {
		respVer = versionString
	}
	out := make([]byte, 0, 6+len(respVer))
	out = binary.LittleEndian.AppendUint32(out, msize)
	out = appendStr(out, respVer)
	s.writeFrame(msgRversion, tag, out)
}

func (s *server) handleFlush(ctx context.Context, tag uint16, payload []byte) {
	d := newDec(payload)
	oldtag := d.u16()
	if d.err != nil {
		s.writeError(tag, eProto)
		return
	}
	s.inFlightMu.Lock()
	entry := s.inFlight[oldtag]
	if entry != nil {
		entry.cancel()
	}
	s.inFlightMu.Unlock()

	if entry == nil {
		s.writeFrame(msgRflush, tag, nil)
		return
	}

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		select {
		case <-entry.done:
		case <-ctx.Done():
		}
		s.writeFrame(msgRflush, tag, nil)
	}()
}

func (s *server) dispatch(ctx context.Context, typ uint8, tag uint16, payload []byte) {
	defer func() {
		if p := recover(); p != nil {
			log.Printf("p9d: request type=%d tag=%d panicked: %v\n%s", typ, tag, p, debug.Stack())
			if ctx.Err() == nil {
				s.writeError(tag, eIO)
			}
		}
	}()

	if ctx.Err() != nil {
		return
	}

	respTyp, respPayload, err := s.handle(typ, payload)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		s.writeError(tag, mapErrno(err))
		return
	}
	s.writeFrame(respTyp, tag, respPayload)
}

func (s *server) handle(typ uint8, payload []byte) (uint8, []byte, error) {
	d := newDec(payload)
	switch typ {
	case msgTauth:
		return 0, nil, p9Error(eOpNotSupp)
	case msgTattach:
		return s.handleAttach(d)
	case msgTwalk:
		return s.handleWalk(d)
	case msgTlopen:
		return s.handleLopen(d)
	case msgTlopenread:
		return s.handleLopenread(d)
	case msgTlcreate:
		return s.handleLcreate(d)
	case msgTread:
		return s.handleRead(d)
	case msgTwrite:
		return s.handleWrite(d)
	case msgTreaddir:
		return s.handleReaddir(d)
	case msgTreaddirplus:
		return s.handleReaddirplus(d)
	case msgTgetattr:
		return s.handleGetattr(d)
	case msgTsetattr:
		return s.handleSetattr(d)
	case msgTfsync:
		return s.handleFsync(d)
	case msgTclunk:
		return s.handleClunk(d)
	case msgTremove:
		return s.handleRemove(d)
	case msgTunlinkat:
		return s.handleUnlinkat(d)
	case msgTmkdir:
		return s.handleMkdir(d)
	case msgTrename:
		return s.handleRename(d)
	case msgTrenameat:
		return s.handleRenameat(d)
	case msgTsymlink:
		return s.handleSymlink(d)
	case msgTreadlink:
		return s.handleReadlink(d)
	case msgTlink:
		return s.handleLink(d)
	case msgTmknod:
		return 0, nil, p9Error(ePerm)
	case msgTxattrwalk, msgTxattrcreate:
		return 0, nil, p9Error(eOpNotSupp)
	case msgTlock:
		return s.handleLock(d)
	case msgTgetlock:
		return s.handleGetlock(d)
	case msgTstatfs:
		return s.handleStatfs(d)
	default:
		return 0, nil, p9Error(eOpNotSupp)
	}
}

func (s *server) closeAllFids() {
	s.fidMu.Lock()
	fids := s.fids
	s.fids = make(map[uint32]*fidState)
	s.fidMu.Unlock()

	for _, f := range fids {
		s.closeFid(f)
	}
}

func (s *server) registerOpenWrite(p string, file *os.File) {
	if file == nil {
		return
	}
	s.openWriteMu.Lock()
	if s.openWrites == nil {
		s.openWrites = make(map[string][]*os.File)
	}
	s.openWrites[p] = append(s.openWrites[p], file)
	s.openWriteMu.Unlock()
	s.openWriteCount.Add(1)
}

func (s *server) unregisterOpenWrite(p string, file *os.File) {
	if file == nil {
		return
	}
	s.openWriteMu.Lock()
	list := s.openWrites[p]
	removed := false
	for i, f := range list {
		if f == file {
			last := len(list) - 1
			list[i] = list[last]
			list[last] = nil
			list = list[:last]
			removed = true
			break
		}
	}
	if len(list) == 0 {
		delete(s.openWrites, p)
	} else {
		s.openWrites[p] = list
	}
	s.openWriteMu.Unlock()
	if removed {
		s.openWriteCount.Add(-1)
	}
}

func (s *server) renameOpenWrites(src, dst string) {
	if s.openWriteCount.Load() == 0 {
		return
	}
	prefix := src + "/"
	s.openWriteMu.Lock()
	for k, files := range s.openWrites {
		var nk string
		if k == src {
			nk = dst
		} else if strings.HasPrefix(k, prefix) {
			nk = dst + k[len(src):]
		} else {
			continue
		}
		delete(s.openWrites, k)
		s.openWrites[nk] = append(s.openWrites[nk], files...)
	}
	s.openWriteMu.Unlock()
}

func (s *server) lstatCached(p string) (os.FileInfo, error) {
	now := time.Now()
	s.statMu.Lock()
	if e, ok := s.stats[p]; ok && now.Before(e.expires) {
		s.statMu.Unlock()
		return e.fi, nil
	}
	s.statMu.Unlock()

	fi, err := s.root.Lstat(p)
	if err != nil {
		return nil, err
	}
	s.storeStat(p, fi)
	return fi, nil
}

func (s *server) storeStat(p string, fi os.FileInfo) {
	if fi == nil {
		return
	}
	now := time.Now()
	s.statMu.Lock()
	if s.stats == nil {
		s.stats = make(map[string]statCacheEntry)
	}
	if len(s.stats) >= maxStatEntries {
		target := maxStatEntries / 2
		for k := range s.stats {
			delete(s.stats, k)
			if len(s.stats) <= target {
				break
			}
		}
	}
	s.stats[p] = statCacheEntry{fi: fi, expires: now.Add(hostStatCacheTTL)}
	s.statMu.Unlock()
}

func (s *server) invalidateStat(p string) {
	s.statMu.Lock()
	delete(s.stats, p)
	s.statMu.Unlock()
}

func (s *server) invalidateStatTree(prefix string) {
	p := prefix + "/"
	s.statMu.Lock()
	for k := range s.stats {
		if k == prefix || strings.HasPrefix(k, p) {
			delete(s.stats, k)
		}
	}
	s.statMu.Unlock()
}

func (s *server) closeFid(f *fidState) {
	f.mu.Lock()
	f.closed = true
	file := f.file
	writable := f.writable
	p := f.path
	f.file = nil
	f.writable = false
	f.dirEntries = nil
	f.mu.Unlock()
	if file != nil {
		if writable {
			s.unregisterOpenWrite(p, file)
		}
		_ = file.Close()
	}
}

func (s *server) getFid(fid uint32) (*fidState, error) {
	s.fidMu.Lock()
	f := s.fids[fid]
	s.fidMu.Unlock()
	if f == nil {
		return nil, p9Error(eBadF)
	}
	return f, nil
}

func (s *server) setFid(fid uint32, f *fidState) {
	s.fidMu.Lock()
	old := s.fids[fid]
	s.fids[fid] = f
	s.fidMu.Unlock()
	if old != nil && old != f {
		s.closeFid(old)
	}
}

func (s *server) takeFid(fid uint32) *fidState {
	s.fidMu.Lock()
	f := s.fids[fid]
	delete(s.fids, fid)
	s.fidMu.Unlock()
	return f
}

func (f *fidState) getPath() string {
	f.mu.Lock()
	p := f.path
	f.mu.Unlock()
	return p
}

func (f *fidState) close() {
	f.mu.Lock()
	f.closed = true
	file := f.file
	f.file = nil
	f.dirEntries = nil
	f.mu.Unlock()
	if file != nil {
		_ = file.Close()
	}
}

func (s *server) iounit() uint32 {
	m := s.msize.Load()
	if m <= iounitOverhead {
		return minMSize - iounitOverhead
	}
	return m - iounitOverhead
}

func joinRel(dir, name string) string {
	if dir == "." || dir == "" {
		return name
	}
	return dir + "/" + name
}

func (s *server) makeQid(p string, fi os.FileInfo) qid {
	typ := qtFile
	m := fi.Mode()
	switch {
	case m.IsDir():
		typ = qtDir
	case m&fs.ModeSymlink != 0:
		typ = qtSymlink
	}
	var pathID uint64 = 1
	if p != "." {
		key := p
		if runtime.GOOS == "windows" {
			key = strings.ToLower(p)
		}
		h := fnv.New64a()
		_, _ = h.Write([]byte(key))
		pathID = h.Sum64()
		if pathID <= 1 {
			pathID += 2
		}
	}
	return qid{
		typ:     typ,
		version: 0,
		path:    pathID,
	}
}

func (s *server) handleAttach(d *dec) (uint8, []byte, error) {
	fid := d.u32()
	_ = d.u32() // afid
	_ = d.str() // uname
	_ = d.str() // aname
	_ = d.u32() // n_uname
	if d.err != nil {
		return 0, nil, d.err
	}

	if _, err := s.root.Lstat("."); err != nil {
		return 0, nil, err
	}
	s.setFid(fid, &fidState{path: "."})
	if s.opts.OnAttached != nil {
		s.attachedOnce.Do(s.opts.OnAttached)
	}
	q := qid{typ: qtDir, version: 0, path: 1}
	out := make([]byte, 0, 13)
	out = q.appendTo(out)
	return msgRattach, out, nil
}

func (s *server) handleWalk(d *dec) (uint8, []byte, error) {
	fid := d.u32()
	newfid := d.u32()
	nwname := int(d.u16())
	if d.err != nil {
		return 0, nil, d.err
	}
	if nwname > maxWalkElems {
		return 0, nil, p9Error(eInval)
	}
	wnames := make([]string, nwname)
	for i := range nwname {
		wnames[i] = d.str()
	}
	if d.err != nil {
		return 0, nil, d.err
	}

	src, err := s.getFid(fid)
	if err != nil {
		return 0, nil, err
	}
	cur := src.getPath()

	if nwname == 0 {
		if newfid != fid {
			s.setFid(newfid, &fidState{path: cur})
		}
		var out [2]byte
		return msgRwalk, out[:], nil
	}

	wqids := make([]qid, 0, nwname)
	for i, name := range wnames {
		var next string
		switch name {
		case ".":
			next = cur
		case "..":
			next = path.Dir(cur)
		default:
			if !validName(name) {
				if i == 0 {
					return 0, nil, p9Error(eAcces)
				}
				return msgRwalk, encodeWalk(wqids), nil
			}
			next = joinRel(cur, name)
		}
		fi, err := s.lstatCached(next)
		if err != nil {
			if i == 0 {
				return 0, nil, err
			}
			return msgRwalk, encodeWalk(wqids), nil
		}
		wqids = append(wqids, s.makeQid(next, fi))
		cur = next
	}

	s.setFid(newfid, &fidState{path: cur})
	return msgRwalk, encodeWalk(wqids), nil
}

func encodeWalk(wqids []qid) []byte {
	out := make([]byte, 0, 2+13*len(wqids))
	out = binary.LittleEndian.AppendUint16(out, uint16(len(wqids)))
	for _, q := range wqids {
		out = q.appendTo(out)
	}
	return out
}

func dotlToHostFlags(flags uint32) (hostFlags int, isWrite bool) {
	acc := flags & p9DotlAccMode
	switch acc {
	case p9DotlWronly:
		hostFlags = os.O_WRONLY
		isWrite = true
	case p9DotlRdwr:
		hostFlags = os.O_RDWR
		isWrite = true
	default:
		hostFlags = os.O_RDONLY
	}
	// Never pass os.O_APPEND so WriteAt always writes at explicit offsets.
	if flags&p9DotlCreate != 0 {
		hostFlags |= os.O_CREATE
		isWrite = true
	}
	if flags&p9DotlExcl != 0 {
		hostFlags |= os.O_EXCL
	}
	if flags&p9DotlTrunc != 0 {
		hostFlags |= os.O_TRUNC
		isWrite = true
	}
	if flags&p9DotlAppend != 0 {
		isWrite = true
	}
	return hostFlags, isWrite
}

func (s *server) handleLopen(d *dec) (uint8, []byte, error) {
	fid := d.u32()
	flags := d.u32()
	if d.err != nil {
		return 0, nil, d.err
	}

	f, err := s.getFid(fid)
	if err != nil {
		return 0, nil, err
	}
	p := f.getPath()

	hostFlags, isWrite := dotlToHostFlags(flags)
	if isWrite && s.opts.ReadOnly {
		return 0, nil, p9Error(eRofs)
	}
	if isWrite && underVCSMeta(p) {
		return 0, nil, p9Error(eAcces)
	}

	fi, err := s.lstatCached(p)
	if err != nil {
		return 0, nil, err
	}
	if flags&p9DotlNofollow != 0 && fi.Mode()&fs.ModeSymlink != 0 {
		return 0, nil, p9Error(eLoop)
	}
	if fi.Mode()&fs.ModeSymlink != 0 {
		fi, err = s.root.Stat(p)
		if err != nil {
			return 0, nil, err
		}
	}
	if flags&p9DotlDirectory != 0 && !fi.IsDir() {
		return 0, nil, p9Error(eNotDir)
	}

	if fi.IsDir() {
		if isWrite {
			return 0, nil, p9Error(eIsDir)
		}
		f.mu.Lock()
		old := f.file
		oldWritable := f.writable
		oldPath := f.path
		f.file = nil
		f.writable = false
		f.isDir = true
		f.dirEntries = nil
		f.mu.Unlock()
		if old != nil {
			if oldWritable {
				s.unregisterOpenWrite(oldPath, old)
			}
			_ = old.Close()
		}
		return msgRlopen, encodeOpen(s.makeQid(p, fi), s.iounit()), nil
	}

	file, err := s.root.OpenFile(p, hostFlags, 0o644)
	if err != nil {
		return 0, nil, err
	}
	if st, serr := file.Stat(); serr == nil {
		fi = st
	}
	if isWrite {
		s.invalidateStat(p)
		s.registerOpenWrite(p, file)
	} else {
		s.storeStat(p, fi)
	}

	f.mu.Lock()
	old := f.file
	oldWritable := f.writable
	oldPath := f.path
	f.file = file
	f.writable = isWrite
	f.isDir = false
	f.dirEntries = nil
	f.mu.Unlock()
	if old != nil {
		if oldWritable {
			s.unregisterOpenWrite(oldPath, old)
		}
		_ = old.Close()
	}

	return msgRlopen, encodeOpen(s.makeQid(p, fi), s.iounit()), nil
}

func (s *server) handleLopenread(d *dec) (uint8, []byte, error) {
	fid := d.u32()
	flags := d.u32()
	if d.err != nil {
		return 0, nil, d.err
	}

	f, err := s.getFid(fid)
	if err != nil {
		return 0, nil, err
	}
	p := f.getPath()

	hostFlags, isWrite := dotlToHostFlags(flags)
	if isWrite && s.opts.ReadOnly {
		return 0, nil, p9Error(eRofs)
	}
	if isWrite && underVCSMeta(p) {
		return 0, nil, p9Error(eAcces)
	}

	fi, err := s.lstatCached(p)
	if err != nil {
		return 0, nil, err
	}
	if flags&p9DotlNofollow != 0 && fi.Mode()&fs.ModeSymlink != 0 {
		return 0, nil, p9Error(eLoop)
	}
	if fi.Mode()&fs.ModeSymlink != 0 {
		fi, err = s.root.Stat(p)
		if err != nil {
			return 0, nil, err
		}
	}
	if flags&p9DotlDirectory != 0 && !fi.IsDir() {
		return 0, nil, p9Error(eNotDir)
	}

	iounit := s.iounit()
	if fi.IsDir() {
		if isWrite {
			return 0, nil, p9Error(eIsDir)
		}
		f.mu.Lock()
		old := f.file
		oldWritable := f.writable
		oldPath := f.path
		f.file = nil
		f.writable = false
		f.isDir = true
		f.dirEntries = nil
		f.mu.Unlock()
		if old != nil {
			if oldWritable {
				s.unregisterOpenWrite(oldPath, old)
			}
			_ = old.Close()
		}
		out := encodeOpen(s.makeQid(p, fi), iounit)
		out = append(out, 0, 0) // attrKnown=0, hasInline=0
		return msgRlopenread, out, nil
	}

	file, err := s.root.OpenFile(p, hostFlags, 0o644)
	if err != nil {
		return 0, nil, err
	}
	if st, serr := file.Stat(); serr == nil {
		fi = st
	}
	if isWrite {
		s.invalidateStat(p)
		s.registerOpenWrite(p, file)
	} else {
		s.storeStat(p, fi)
	}

	f.mu.Lock()
	old := f.file
	oldWritable := f.writable
	oldPath := f.path
	f.file = file
	f.writable = isWrite
	f.isDir = false
	f.dirEntries = nil
	f.mu.Unlock()
	if old != nil {
		if oldWritable {
			s.unregisterOpenWrite(oldPath, old)
		}
		_ = old.Close()
	}

	out := encodeOpen(s.makeQid(p, fi), iounit)
	if isWrite {
		out = append(out, 0, 0)
		return msgRlopenread, out, nil
	}

	linuxMode := fileModeToLinux(s.derive(p, fi, file))
	size := uint64(max(fi.Size(), 0))
	mt := fi.ModTime()
	out = append(out, 1) // attrKnown=1
	out = binary.LittleEndian.AppendUint32(out, linuxMode)
	out = binary.LittleEndian.AppendUint32(out, s.uid)
	out = binary.LittleEndian.AppendUint32(out, s.gid)
	out = binary.LittleEndian.AppendUint64(out, size)
	out = binary.LittleEndian.AppendUint64(out, uint64(iounit))
	out = binary.LittleEndian.AppendUint64(out, uint64(mt.Unix()))
	out = binary.LittleEndian.AppendUint64(out, uint64(mt.Nanosecond()))

	inlineCap := min(maxInlineOpenRead, int(s.msize.Load())-headerSize-70)
	if fi.Mode().IsRegular() && inlineCap >= 0 && fi.Size() >= 0 && fi.Size() <= int64(inlineCap) {
		buf := make([]byte, fi.Size())
		n := 0
		var rerr error
		if fi.Size() > 0 {
			n, rerr = file.ReadAt(buf, 0)
		}
		if rerr == nil || (errors.Is(rerr, io.EOF) && int64(n) == fi.Size()) {
			out = append(out, 1) // hasInline=1
			out = binary.LittleEndian.AppendUint32(out, uint32(n))
			out = append(out, buf[:n]...)
			return msgRlopenread, out, nil
		}
	}

	out = append(out, 0) // hasInline=0
	return msgRlopenread, out, nil
}

func (s *server) handleLcreate(d *dec) (uint8, []byte, error) {
	dfid := d.u32()
	name := d.str()
	flags := d.u32()
	mode := d.u32()
	_ = d.u32() // gid
	if d.err != nil {
		return 0, nil, d.err
	}

	if s.opts.ReadOnly {
		return 0, nil, p9Error(eRofs)
	}
	if !validName(name) {
		return 0, nil, p9Error(eAcces)
	}

	f, err := s.getFid(dfid)
	if err != nil {
		return 0, nil, err
	}
	child := joinRel(f.getPath(), name)
	if underVCSMeta(child) {
		return 0, nil, p9Error(eAcces)
	}
	if err := s.realParents(child); err != nil {
		return 0, nil, err
	}

	hostFlags, _ := dotlToHostFlags(flags)
	hostFlags |= os.O_CREATE
	perm := fs.FileMode(mode) & 0o777
	if perm == 0 {
		perm = 0o644
	}

	file, err := s.root.OpenFile(child, hostFlags, perm)
	if err != nil {
		return 0, nil, err
	}
	fi, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return 0, nil, err
	}
	s.invalidateExec(child)
	s.storeStat(child, fi)
	s.registerOpenWrite(child, file)

	f.mu.Lock()
	old := f.file
	oldWritable := f.writable
	oldPath := f.path
	f.path = child
	f.file = file
	f.writable = true
	f.isDir = false
	f.dirEntries = nil
	f.mu.Unlock()
	if old != nil {
		if oldWritable {
			s.unregisterOpenWrite(oldPath, old)
		}
		_ = old.Close()
	}

	return msgRlcreate, encodeOpen(s.makeQid(child, fi), s.iounit()), nil
}

func encodeOpen(q qid, iounit uint32) []byte {
	out := make([]byte, 0, 17)
	out = q.appendTo(out)
	out = binary.LittleEndian.AppendUint32(out, iounit)
	return out
}

func (s *server) handleRead(d *dec) (uint8, []byte, error) {
	fid := d.u32()
	offset := d.u64()
	count := d.u32()
	if d.err != nil {
		return 0, nil, d.err
	}

	f, err := s.getFid(fid)
	if err != nil {
		return 0, nil, err
	}
	f.mu.Lock()
	file := f.file
	isDir := f.isDir
	f.mu.Unlock()
	if isDir {
		return 0, nil, p9Error(eIsDir)
	}
	if file == nil {
		return 0, nil, p9Error(eBadF)
	}

	maxData := int(s.msize.Load()) - readWriteOverhead
	if maxData < 0 {
		maxData = 0
	}
	n := min(int(count), maxData)
	buf := make([]byte, n)
	got, err := file.ReadAt(buf, int64(offset))
	if err != nil && !errors.Is(err, io.EOF) {
		return 0, nil, err
	}
	out := make([]byte, 4+got)
	binary.LittleEndian.PutUint32(out[0:4], uint32(got))
	copy(out[4:], buf[:got])
	return msgRread, out, nil
}

func (s *server) handleWrite(d *dec) (uint8, []byte, error) {
	fid := d.u32()
	offset := d.u64()
	count := d.u32()
	data := d.bytes(int(count))
	if d.err != nil {
		return 0, nil, d.err
	}

	if s.opts.ReadOnly {
		return 0, nil, p9Error(eRofs)
	}

	f, err := s.getFid(fid)
	if err != nil {
		return 0, nil, err
	}
	f.mu.Lock()
	p := f.path
	file := f.file
	f.mu.Unlock()

	if underVCSMeta(p) {
		return 0, nil, p9Error(eAcces)
	}
	if file == nil {
		return 0, nil, p9Error(eBadF)
	}

	got, err := file.WriteAt(data, int64(offset))
	s.invalidateExec(p)
	s.invalidateStat(p)
	if err != nil {
		return 0, nil, err
	}
	var out [4]byte
	binary.LittleEndian.PutUint32(out[:], uint32(got))
	return msgRwrite, out[:], nil
}

func (s *server) snapshotDir(dir string) ([]dirEntry, error) {
	dotFi, err := s.lstatCached(dir)
	if err != nil {
		return nil, err
	}
	parent := path.Dir(dir)
	dotDotFi, err := s.lstatCached(parent)
	if err != nil {
		dotDotFi = dotFi
	}

	df, err := s.root.Open(dir)
	if err != nil {
		return nil, err
	}
	fis, err := df.Readdir(-1)
	_ = df.Close()
	if err != nil {
		return nil, err
	}

	entries := make([]dirEntry, 0, len(fis)+2)
	entries = append(entries,
		dirEntry{qid: s.makeQid(dir, dotFi), dtype: dtDir, name: ".", fi: dotFi},
		dirEntry{qid: s.makeQid(parent, dotDotFi), dtype: dtDir, name: "..", fi: dotDotFi},
	)
	for _, fi := range fis {
		name := fi.Name()
		child := joinRel(dir, name)
		s.storeStat(child, fi)
		dtype := dtUnknown
		m := fi.Mode()
		switch {
		case m.IsDir():
			dtype = dtDir
		case m&fs.ModeSymlink != 0:
			dtype = dtLnk
		case m.IsRegular():
			dtype = dtReg
		}
		entries = append(entries, dirEntry{
			qid:   s.makeQid(child, fi),
			dtype: dtype,
			name:  name,
			fi:    fi,
		})
	}
	return entries, nil
}

func (s *server) handleReaddir(d *dec) (uint8, []byte, error) {
	fid := d.u32()
	offset := d.u64()
	count := d.u32()
	if d.err != nil {
		return 0, nil, d.err
	}

	f, err := s.getFid(fid)
	if err != nil {
		return 0, nil, err
	}

	f.mu.Lock()
	dir := f.path
	entries := f.dirEntries
	f.mu.Unlock()

	if offset == 0 || entries == nil {
		entries, err = s.snapshotDir(dir)
		if err != nil {
			return 0, nil, err
		}
		f.mu.Lock()
		f.dirEntries = entries
		f.mu.Unlock()
	}

	maxData := int(s.msize.Load()) - readWriteOverhead
	if maxData < 0 {
		maxData = 0
	}
	limit := min(int(count), maxData)

	out := make([]byte, 4, 4+min(limit, 4096))
	if offset < uint64(len(entries)) {
		for idx := int(offset); idx < len(entries); idx++ {
			e := entries[idx]
			entryLen := 13 + 8 + 1 + 2 + len(e.name)
			if len(out)-4+entryLen > limit {
				break
			}
			out = e.qid.appendTo(out)
			out = binary.LittleEndian.AppendUint64(out, uint64(idx+1))
			out = append(out, e.dtype)
			out = appendStr(out, e.name)
		}
	}
	binary.LittleEndian.PutUint32(out[0:4], uint32(len(out)-4))
	return msgRreaddir, out, nil
}

func (s *server) handleReaddirplus(d *dec) (uint8, []byte, error) {
	fid := d.u32()
	offset := d.u64()
	count := d.u32()
	if d.err != nil {
		return 0, nil, d.err
	}

	f, err := s.getFid(fid)
	if err != nil {
		return 0, nil, err
	}

	f.mu.Lock()
	dir := f.path
	entries := f.dirEntries
	f.mu.Unlock()

	if offset == 0 || entries == nil {
		entries, err = s.snapshotDir(dir)
		if err != nil {
			return 0, nil, err
		}
		f.mu.Lock()
		f.dirEntries = entries
		f.mu.Unlock()
	}

	maxStd := int(s.msize.Load()) - readWriteOverhead
	if maxStd < 0 {
		maxStd = 0
	}
	stdLimit := min(int(count), maxStd)
	wireLimit := int(s.msize.Load()) - headerSize
	if wireLimit < 4 {
		wireLimit = 4
	}
	blksize := uint64(s.iounit())

	stdUsed := 0
	out := make([]byte, 4, 4+min(stdLimit, 4096))
	if offset < uint64(len(entries)) {
		for idx := int(offset); idx < len(entries); idx++ {
			e := entries[idx]
			stdLen := 13 + 8 + 1 + 2 + len(e.name)
			if stdUsed+stdLen > stdLimit {
				break
			}
			attrKnown := false
			var linuxMode uint32
			if e.fi != nil {
				m := e.fi.Mode()
				child := dir
				if e.name == ".." {
					child = path.Dir(dir)
				} else if e.name != "." {
					child = joinRel(dir, e.name)
				}
				switch {
				case !s.deriveModes:
					attrKnown = true
					linuxMode = fileModeToLinux(m)
				case m.IsDir():
					attrKnown = true
					perm := uint32(0o755)
					if m&0o200 == 0 {
						perm &^= 0o222
					}
					linuxMode = sIFDIR | perm
				case m&fs.ModeSymlink != 0:
					attrKnown = true
					linuxMode = sIFLNK | 0o777
				case m.IsRegular():
					if e.fi.Size() < 2 || hasNonExecutableExt(child) {
						attrKnown = true
						perm := uint32(0o644)
						if m&0o200 == 0 {
							perm &^= 0o222
						}
						linuxMode = sIFREG | perm
					} else if exec, ok := s.hasCachedExec(child, e.fi); ok {
						attrKnown = true
						perm := uint32(0o644)
						if exec {
							perm = 0o755
						}
						if m&0o200 == 0 {
							perm &^= 0o222
						}
						linuxMode = sIFREG | perm
					}
				}
			}
			wireLen := stdLen + 1
			if attrKnown {
				wireLen += 44
			}
			if len(out)+wireLen > wireLimit {
				if attrKnown && len(out)+stdLen+1 <= wireLimit {
					attrKnown = false
				} else {
					break
				}
			}
			out = e.qid.appendTo(out)
			out = binary.LittleEndian.AppendUint64(out, uint64(idx+1))
			out = append(out, e.dtype)
			out = appendStr(out, e.name)
			if !attrKnown {
				out = append(out, 0)
			} else {
				out = append(out, 1)
				size := uint64(max(e.fi.Size(), 0))
				mt := e.fi.ModTime()
				out = binary.LittleEndian.AppendUint32(out, linuxMode)
				out = binary.LittleEndian.AppendUint32(out, s.uid)
				out = binary.LittleEndian.AppendUint32(out, s.gid)
				out = binary.LittleEndian.AppendUint64(out, size)
				out = binary.LittleEndian.AppendUint64(out, blksize)
				out = binary.LittleEndian.AppendUint64(out, uint64(mt.Unix()))
				out = binary.LittleEndian.AppendUint64(out, uint64(mt.Nanosecond()))
			}
			stdUsed += stdLen
		}
	}
	binary.LittleEndian.PutUint32(out[0:4], uint32(len(out)-4))
	return msgRreaddirplus, out, nil
}

func fileModeToLinux(dm fs.FileMode) uint32 {
	switch {
	case dm.IsDir():
		return sIFDIR | uint32(dm.Perm())
	case dm&fs.ModeSymlink != 0:
		return sIFLNK | 0o777
	default:
		return sIFREG | uint32(dm.Perm())
	}
}

// statPath prefers Stat on an open file handle for p so Windows NTFS reports
// uncommitted WriteAt size changes before fsync or close.
func (s *server) statPath(p string, f *fidState) (os.FileInfo, *os.File, error) {
	if f != nil {
		f.mu.Lock()
		file := f.file
		f.mu.Unlock()
		if file != nil {
			if fi, err := file.Stat(); err == nil {
				return fi, file, nil
			}
		}
	}
	if s.openWriteCount.Load() > 0 {
		s.openWriteMu.RLock()
		list := s.openWrites[p]
		var wf *os.File
		if len(list) > 0 {
			wf = list[len(list)-1]
		}
		s.openWriteMu.RUnlock()
		if wf != nil {
			if fi, err := wf.Stat(); err == nil {
				return fi, wf, nil
			}
		}
	}
	fi, err := s.lstatCached(p)
	return fi, nil, err
}

func (s *server) handleGetattr(d *dec) (uint8, []byte, error) {
	fid := d.u32()
	_ = d.u64() // request_mask
	if d.err != nil {
		return 0, nil, d.err
	}

	f, err := s.getFid(fid)
	if err != nil {
		return 0, nil, err
	}
	p := f.getPath()

	fi, openFile, err := s.statPath(p, f)
	if err != nil {
		return 0, nil, err
	}
	dm := s.derive(p, fi, openFile)
	linuxMode := fileModeToLinux(dm)

	nlink := uint64(1)
	if fi.IsDir() {
		nlink = 2
	}
	size := uint64(max(fi.Size(), 0))
	blksize := uint64(s.iounit())
	blocks := (size + 511) / 512
	mt := fi.ModTime()
	sec := uint64(mt.Unix())
	nsec := uint64(mt.Nanosecond())

	q := s.makeQid(p, fi)
	out := make([]byte, 0, 153)
	out = binary.LittleEndian.AppendUint64(out, p9GetattrBasic) // valid[8]
	out = q.appendTo(out)                                      // qid[13]
	out = binary.LittleEndian.AppendUint32(out, linuxMode)     // mode[4]
	out = binary.LittleEndian.AppendUint32(out, s.uid)         // uid[4]
	out = binary.LittleEndian.AppendUint32(out, s.gid)         // gid[4]
	out = binary.LittleEndian.AppendUint64(out, nlink)         // nlink[8]
	out = binary.LittleEndian.AppendUint64(out, 0)             // rdev[8]
	out = binary.LittleEndian.AppendUint64(out, size)          // size[8]
	out = binary.LittleEndian.AppendUint64(out, blksize)       // blksize[8]
	out = binary.LittleEndian.AppendUint64(out, blocks)        // blocks[8]
	out = binary.LittleEndian.AppendUint64(out, sec)           // atime_sec[8]
	out = binary.LittleEndian.AppendUint64(out, nsec)          // atime_nsec[8]
	out = binary.LittleEndian.AppendUint64(out, sec)           // mtime_sec[8]
	out = binary.LittleEndian.AppendUint64(out, nsec)          // mtime_nsec[8]
	out = binary.LittleEndian.AppendUint64(out, sec)           // ctime_sec[8]
	out = binary.LittleEndian.AppendUint64(out, nsec)          // ctime_nsec[8]
	out = binary.LittleEndian.AppendUint64(out, 0)             // btime_sec[8]
	out = binary.LittleEndian.AppendUint64(out, 0)             // btime_nsec[8]
	out = binary.LittleEndian.AppendUint64(out, 0)             // gen[8]
	out = binary.LittleEndian.AppendUint64(out, 0)             // data_version[8]
	return msgRgetattr, out, nil
}

func (s *server) handleSetattr(d *dec) (uint8, []byte, error) {
	fid := d.u32()
	valid := d.u32()
	mode := d.u32()
	_ = d.u32() // uid
	_ = d.u32() // gid
	size := d.u64()
	atimeSec := d.u64()
	atimeNsec := d.u64()
	mtimeSec := d.u64()
	mtimeNsec := d.u64()
	if d.err != nil {
		return 0, nil, d.err
	}

	if s.opts.ReadOnly {
		return 0, nil, p9Error(eRofs)
	}

	f, err := s.getFid(fid)
	if err != nil {
		return 0, nil, err
	}
	f.mu.Lock()
	p := f.path
	file := f.file
	f.mu.Unlock()

	if underVCSMeta(p) {
		return 0, nil, p9Error(eAcces)
	}

	if valid&p9AttrSize != 0 {
		if file != nil {
			if err := file.Truncate(int64(size)); err != nil {
				return 0, nil, err
			}
		} else {
			tf, err := s.root.OpenFile(p, os.O_WRONLY, 0)
			if err != nil {
				return 0, nil, err
			}
			err = tf.Truncate(int64(size))
			if cerr := tf.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return 0, nil, err
			}
		}
		s.invalidateExec(p)
		s.invalidateStat(p)
	}

	if valid&p9AttrMode != 0 {
		if err := s.root.Chmod(p, fs.FileMode(mode)&0o777); err != nil {
			return 0, nil, err
		}
		s.invalidateStat(p)
	}

	if valid&(p9AttrAtime|p9AttrMtime) != 0 {
		fi, err := s.root.Lstat(p)
		if err != nil {
			return 0, nil, err
		}
		now := time.Now()
		atime := fi.ModTime()
		mtime := fi.ModTime()
		if valid&p9AttrAtime != 0 {
			if valid&p9AttrAtimeSet != 0 {
				atime = time.Unix(int64(atimeSec), int64(atimeNsec))
			} else {
				atime = now
			}
		}
		if valid&p9AttrMtime != 0 {
			if valid&p9AttrMtimeSet != 0 {
				mtime = time.Unix(int64(mtimeSec), int64(mtimeNsec))
			} else {
				mtime = now
			}
		}
		if err := s.root.Chtimes(p, atime, mtime); err != nil {
			return 0, nil, err
		}
		s.invalidateStat(p)
	}

	// p9AttrUID and p9AttrGID are silently accepted.
	return msgRsetattr, nil, nil
}

func (s *server) handleFsync(d *dec) (uint8, []byte, error) {
	fid := d.u32()
	if d.err != nil {
		return 0, nil, d.err
	}
	f, err := s.getFid(fid)
	if err != nil {
		return 0, nil, err
	}
	f.mu.Lock()
	file := f.file
	f.mu.Unlock()
	if file != nil {
		if err := file.Sync(); err != nil {
			return 0, nil, err
		}
	}
	return msgRfsync, nil, nil
}

func (s *server) handleClunk(d *dec) (uint8, []byte, error) {
	fid := d.u32()
	if d.err != nil {
		return 0, nil, d.err
	}
	if f := s.takeFid(fid); f != nil {
		s.closeFid(f)
	}
	return msgRclunk, nil, nil
}

func (s *server) handleRemove(d *dec) (uint8, []byte, error) {
	fid := d.u32()
	if d.err != nil {
		return 0, nil, d.err
	}
	f := s.takeFid(fid)
	if f == nil {
		return 0, nil, p9Error(eBadF)
	}
	p := f.getPath()
	s.closeFid(f)

	if s.opts.ReadOnly {
		return 0, nil, p9Error(eRofs)
	}
	if p == "." || underVCSMeta(p) {
		return 0, nil, p9Error(eAcces)
	}
	if err := s.root.Remove(p); err != nil {
		return 0, nil, err
	}
	s.invalidateExecTree(p)
	s.invalidateStatTree(p)
	return msgRremove, nil, nil
}

func (s *server) handleUnlinkat(d *dec) (uint8, []byte, error) {
	dirfid := d.u32()
	name := d.str()
	flags := d.u32()
	if d.err != nil {
		return 0, nil, d.err
	}

	if s.opts.ReadOnly {
		return 0, nil, p9Error(eRofs)
	}
	if !validName(name) {
		return 0, nil, p9Error(eAcces)
	}
	df, err := s.getFid(dirfid)
	if err != nil {
		return 0, nil, err
	}
	target := joinRel(df.getPath(), name)
	if underVCSMeta(target) {
		return 0, nil, p9Error(eAcces)
	}

	fi, err := s.lstatCached(target)
	if err != nil {
		return 0, nil, err
	}
	if flags&atRemoveDir != 0 {
		if !fi.IsDir() {
			return 0, nil, p9Error(eNotDir)
		}
	} else {
		if fi.IsDir() {
			return 0, nil, p9Error(eIsDir)
		}
	}
	if err := s.root.Remove(target); err != nil {
		return 0, nil, err
	}
	s.invalidateExecTree(target)
	s.invalidateStatTree(target)
	return msgRunlinkat, nil, nil
}

func (s *server) handleMkdir(d *dec) (uint8, []byte, error) {
	dfid := d.u32()
	name := d.str()
	mode := d.u32()
	_ = d.u32() // gid
	if d.err != nil {
		return 0, nil, d.err
	}

	if s.opts.ReadOnly {
		return 0, nil, p9Error(eRofs)
	}
	if !validName(name) {
		return 0, nil, p9Error(eAcces)
	}
	df, err := s.getFid(dfid)
	if err != nil {
		return 0, nil, err
	}
	child := joinRel(df.getPath(), name)
	if underVCSMeta(child) {
		return 0, nil, p9Error(eAcces)
	}
	if err := s.realParents(child); err != nil {
		return 0, nil, err
	}

	perm := fs.FileMode(mode) & 0o777
	if perm == 0 {
		perm = 0o755
	}
	if err := s.root.Mkdir(child, perm); err != nil {
		return 0, nil, err
	}
	fi, err := s.root.Lstat(child)
	if err != nil {
		return 0, nil, err
	}
	s.storeStat(child, fi)
	return msgRmkdir, s.makeQid(child, fi).appendTo(make([]byte, 0, 13)), nil
}

func (s *server) doRename(src, dst string) error {
	if s.opts.ReadOnly {
		return p9Error(eRofs)
	}
	if src == "." || dst == "." || underVCSMeta(src) || underVCSMeta(dst) {
		return p9Error(eAcces)
	}
	if err := s.checkMove(src, dst); err != nil {
		return err
	}
	if err := s.root.Rename(src, dst); err != nil {
		return err
	}
	s.invalidateExecTree(src)
	s.invalidateExecTree(dst)
	s.invalidateStatTree(src)
	s.invalidateStatTree(dst)
	s.renameOpenWrites(src, dst)

	prefix := src + "/"
	s.fidMu.Lock()
	for _, f := range s.fids {
		f.mu.Lock()
		if f.path == src {
			f.path = dst
		} else if strings.HasPrefix(f.path, prefix) {
			f.path = dst + f.path[len(src):]
		}
		f.mu.Unlock()
	}
	s.fidMu.Unlock()
	return nil
}

func (s *server) handleRename(d *dec) (uint8, []byte, error) {
	fid := d.u32()
	dfid := d.u32()
	name := d.str()
	if d.err != nil {
		return 0, nil, d.err
	}
	if !validName(name) {
		return 0, nil, p9Error(eAcces)
	}
	f, err := s.getFid(fid)
	if err != nil {
		return 0, nil, err
	}
	df, err := s.getFid(dfid)
	if err != nil {
		return 0, nil, err
	}
	if err := s.doRename(f.getPath(), joinRel(df.getPath(), name)); err != nil {
		return 0, nil, err
	}
	return msgRrename, nil, nil
}

func (s *server) handleRenameat(d *dec) (uint8, []byte, error) {
	olddirfid := d.u32()
	oldname := d.str()
	newdirfid := d.u32()
	newname := d.str()
	if d.err != nil {
		return 0, nil, d.err
	}
	if !validName(oldname) || !validName(newname) {
		return 0, nil, p9Error(eAcces)
	}
	odf, err := s.getFid(olddirfid)
	if err != nil {
		return 0, nil, err
	}
	ndf, err := s.getFid(newdirfid)
	if err != nil {
		return 0, nil, err
	}
	if err := s.doRename(joinRel(odf.getPath(), oldname), joinRel(ndf.getPath(), newname)); err != nil {
		return 0, nil, err
	}
	return msgRrenameat, nil, nil
}

func (s *server) handleSymlink(d *dec) (uint8, []byte, error) {
	dfid := d.u32()
	name := d.str()
	symtgt := d.str()
	_ = d.u32() // gid
	if d.err != nil {
		return 0, nil, d.err
	}

	if s.opts.ReadOnly {
		return 0, nil, p9Error(eRofs)
	}
	if !validName(name) || symtgt == "" || strings.HasPrefix(symtgt, "/") || isHiddenLinkTarget(symtgt) {
		return 0, nil, p9Error(eAcces)
	}
	df, err := s.getFid(dfid)
	if err != nil {
		return 0, nil, err
	}
	child := joinRel(df.getPath(), name)
	if underVCSMeta(child) || escapes(path.Dir(child), symtgt) {
		return 0, nil, p9Error(eAcces)
	}
	for c := range strings.SplitSeq(symtgt, "/") {
		if c != "" && c != "." && c != ".." && !validName(c) {
			return 0, nil, p9Error(eAcces)
		}
	}
	if err := s.realParents(child); err != nil {
		return 0, nil, err
	}
	if err := s.root.Symlink(symtgt, child); err != nil {
		return 0, nil, err
	}
	fi, err := s.root.Lstat(child)
	if err != nil {
		return 0, nil, err
	}
	s.storeStat(child, fi)
	return msgRsymlink, s.makeQid(child, fi).appendTo(make([]byte, 0, 13)), nil
}

func (s *server) handleReadlink(d *dec) (uint8, []byte, error) {
	fid := d.u32()
	if d.err != nil {
		return 0, nil, d.err
	}
	f, err := s.getFid(fid)
	if err != nil {
		return 0, nil, err
	}
	target, err := s.root.Readlink(f.getPath())
	if err != nil {
		return 0, nil, err
	}
	if isHiddenLinkTarget(target) {
		return 0, nil, p9Error(eAcces)
	}
	return msgRreadlink, appendStr(nil, filepath.ToSlash(target)), nil
}

func (s *server) handleLink(d *dec) (uint8, []byte, error) {
	dfid := d.u32()
	fid := d.u32()
	name := d.str()
	if d.err != nil {
		return 0, nil, d.err
	}
	if s.opts.ReadOnly {
		return 0, nil, p9Error(eRofs)
	}
	if !validName(name) {
		return 0, nil, p9Error(eAcces)
	}
	df, err := s.getFid(dfid)
	if err != nil {
		return 0, nil, err
	}
	f, err := s.getFid(fid)
	if err != nil {
		return 0, nil, err
	}
	src := f.getPath()
	dst := joinRel(df.getPath(), name)
	if src == "." || dst == "." || underVCSMeta(src) || underVCSMeta(dst) {
		return 0, nil, p9Error(eAcces)
	}
	if err := s.checkMove(src, dst); err != nil {
		return 0, nil, err
	}
	if err := s.root.Link(src, dst); err != nil {
		return 0, nil, err
	}
	s.invalidateStat(dst)
	return msgRlink, nil, nil
}

func (s *server) handleLock(d *dec) (uint8, []byte, error) {
	_ = d.u32() // fid
	_ = d.u8()  // type
	_ = d.u32() // flags
	_ = d.u64() // start
	_ = d.u64() // length
	_ = d.u32() // proc_id
	_ = d.str() // client_id
	if d.err != nil {
		return 0, nil, d.err
	}
	return msgRlock, []byte{p9LockSuccess}, nil
}

func (s *server) handleGetlock(d *dec) (uint8, []byte, error) {
	_ = d.u32() // fid
	_ = d.u8()  // type
	start := d.u64()
	length := d.u64()
	procID := d.u32()
	clientID := d.str()
	if d.err != nil {
		return 0, nil, d.err
	}
	out := make([]byte, 0, 23+len(clientID))
	out = append(out, p9LockTypeUnlck)
	out = binary.LittleEndian.AppendUint64(out, start)
	out = binary.LittleEndian.AppendUint64(out, length)
	out = binary.LittleEndian.AppendUint32(out, procID)
	out = appendStr(out, clientID)
	return msgRgetlock, out, nil
}

func (s *server) handleStatfs(d *dec) (uint8, []byte, error) {
	fid := d.u32()
	if d.err != nil {
		return 0, nil, d.err
	}
	if _, err := s.getFid(fid); err != nil {
		return 0, nil, err
	}
	bsize := s.iounit()
	st, err := statfsRoot(s.rootPath, bsize)
	if err != nil {
		return 0, nil, err
	}
	out := make([]byte, 0, 60)
	out = binary.LittleEndian.AppendUint32(out, p9StatfsType) // type[4]
	out = binary.LittleEndian.AppendUint32(out, bsize)        // bsize[4]
	out = binary.LittleEndian.AppendUint64(out, st.blocks)    // blocks[8]
	out = binary.LittleEndian.AppendUint64(out, st.bfree)     // bfree[8]
	out = binary.LittleEndian.AppendUint64(out, st.bavail)    // bavail[8]
	out = binary.LittleEndian.AppendUint64(out, st.files)     // files[8]
	out = binary.LittleEndian.AppendUint64(out, st.ffree)     // ffree[8]
	out = binary.LittleEndian.AppendUint64(out, 1)            // fsid[8]
	out = binary.LittleEndian.AppendUint32(out, 255)          // namelen[4]
	return msgRstatfs, out, nil
}
