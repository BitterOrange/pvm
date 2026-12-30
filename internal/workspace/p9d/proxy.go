package p9d

import (
	"bufio"
	"encoding/binary"
	"io"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// DefaultGuestCacheTTL matches PVM's established short-TTL coherent cache
	// window for attributes and directory entries.
	DefaultGuestCacheTTL = 1500 * time.Millisecond
	// DefaultGuestNegCacheTTL bounds negative lookup caching.
	DefaultGuestNegCacheTTL = 1000 * time.Millisecond

	maxProxyCacheEntries = 16384
	maxProxyDirEntries   = 2048
)

// GuestBackend is a bidirectional byte transport supporting half-close.
type GuestBackend interface {
	io.ReadWriteCloser
	CloseWrite() error
}

type proxyFid struct {
	path        string
	remote      bool
	openedWrite bool
	hasInline   bool
	inlineData  []byte
}

type proxyCacheEntry struct {
	qid      qid
	hasAttr  bool
	attrBody [153]byte
	neg      bool
	expires  time.Time
}

type proxyDirCache struct {
	names   map[string]struct{}
	expires time.Time
}

type dirScanState struct {
	path    string
	gen     uint64
	names   map[string]struct{}
	nextOff uint64
}

type pendingReq struct {
	typ           uint8
	clientTag     uint16
	internal      bool
	isMat         bool
	matFid        uint32
	matPath       string
	depTag        uint16
	hasDep        bool
	matErr        uint32
	fid           uint32
	newfid        uint32
	oldDirFid     uint32
	newDirFid     uint32
	srcPath       string
	dstPath       string
	childName     string
	walkStartPath string
	walkNames     []string
	openWrite     bool
	dirScan       *dirScanState
	dirOffset     uint64
}

// GuestProxy sits between the Linux kernel 9P client socketpair and the host
// stream, adding short-TTL coherent dentry/attr/negative caching, lazy FID
// materialization, and Treaddir->Treaddirplus upgrades.
type GuestProxy struct {
	kernel GuestBackend
	ttl    time.Duration
	negTTL time.Duration

	kernelWriteMu sync.Mutex

	// Host-facing outbound queue (Read reads frames bound for host p9d).
	outMu     sync.Mutex
	outCond   *sync.Cond
	outQueue  [][]byte
	outOff    int
	outClosed bool

	// Host-facing inbound pipe (Write feeds bytes coming from host p9d).
	inR *io.PipeReader
	inW *io.PipeWriter

	msize atomic.Uint32

	mu            sync.Mutex
	rootFid       uint32
	hasRoot       bool
	fids          map[uint32]*proxyFid
	cache         map[string]proxyCacheEntry
	dirs          map[string]proxyDirCache
	dirScans      map[uint32]*dirScanState
	dirGen        uint64
	nextHostTag   uint16
	pending       map[uint16]*pendingReq
	clientToHost  map[uint16]uint16
	pendingClunks []uint32

	closed    atomic.Bool
	closeOnce sync.Once
	wg        sync.WaitGroup
}

// NewGuestProxy wraps kernel with a coherent short-TTL 9P2000.L proxy.
// The returned GuestBackend faces the host stream (Read returns T-frames
// going to host p9d; Write accepts R-frames coming from host p9d).
func NewGuestProxy(kernel GuestBackend, ttl time.Duration) GuestBackend {
	if ttl <= 0 {
		ttl = DefaultGuestCacheTTL
	}
	negTTL := DefaultGuestNegCacheTTL
	if negTTL > ttl {
		negTTL = ttl
	}
	inR, inW := io.Pipe()
	gp := &GuestProxy{
		kernel:       kernel,
		ttl:          ttl,
		negTTL:       negTTL,
		inR:          inR,
		inW:          inW,
		fids:         make(map[uint32]*proxyFid),
		cache:        make(map[string]proxyCacheEntry),
		dirs:         make(map[string]proxyDirCache),
		dirScans:     make(map[uint32]*dirScanState),
		pending:      make(map[uint16]*pendingReq),
		clientToHost: make(map[uint16]uint16),
	}
	gp.outCond = sync.NewCond(&gp.outMu)
	gp.msize.Store(MaxMSize)

	gp.wg.Add(2)
	go gp.kernelReadLoop()
	go gp.hostReadLoop()
	return gp
}

// Read returns T-frames destined for the host p9d server.
func (gp *GuestProxy) Read(p []byte) (int, error) {
	gp.outMu.Lock()
	defer gp.outMu.Unlock()
	for len(gp.outQueue) == 0 && !gp.outClosed {
		gp.outCond.Wait()
	}
	if len(gp.outQueue) == 0 {
		return 0, io.EOF
	}
	n := 0
	for len(gp.outQueue) > 0 && n < len(p) {
		head := gp.outQueue[0]
		copied := copy(p[n:], head[gp.outOff:])
		n += copied
		gp.outOff += copied
		if gp.outOff >= len(head) {
			gp.outQueue[0] = nil
			gp.outQueue = gp.outQueue[1:]
			gp.outOff = 0
		}
	}
	if len(gp.outQueue) == 0 {
		gp.outQueue = nil
	}
	return n, nil
}

// Write delivers R-frame bytes received from the host p9d server.
func (gp *GuestProxy) Write(p []byte) (int, error) {
	if gp.closed.Load() {
		return 0, io.ErrClosedPipe
	}
	return gp.inW.Write(p)
}

func (gp *GuestProxy) CloseWrite() error {
	return gp.inW.Close()
}

func (gp *GuestProxy) Close() error {
	gp.closeOnce.Do(func() {
		gp.closed.Store(true)
		_ = gp.inW.Close()
		_ = gp.inR.Close()
		gp.closeOutQueue()
		_ = gp.kernel.Close()
		gp.wg.Wait()
	})
	return nil
}

func (gp *GuestProxy) closeOutQueue() {
	gp.outMu.Lock()
	gp.outClosed = true
	gp.outCond.Broadcast()
	gp.outMu.Unlock()
}

func (gp *GuestProxy) enqueueHost(data []byte) {
	if len(data) == 0 {
		return
	}
	gp.outMu.Lock()
	if !gp.outClosed {
		gp.outQueue = append(gp.outQueue, data)
		gp.outCond.Signal()
	}
	gp.outMu.Unlock()
}

func (gp *GuestProxy) writeKernel(frame []byte) error {
	gp.kernelWriteMu.Lock()
	_, err := gp.kernel.Write(frame)
	gp.kernelWriteMu.Unlock()
	return err
}

func (gp *GuestProxy) writeKernelFrame(typ uint8, tag uint16, payload []byte) error {
	return gp.writeKernel(buildFrame(typ, tag, payload))
}

func (gp *GuestProxy) writeKernelErr(tag uint16, errno uint32) error {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], errno)
	return gp.writeKernelFrame(msgRlerror, tag, b[:])
}

func (gp *GuestProxy) allocHostTagLocked() uint16 {
	for {
		tag := gp.nextHostTag
		gp.nextHostTag++
		if tag == 0xffff { // NOTAG
			continue
		}
		if _, used := gp.pending[tag]; !used {
			return tag
		}
	}
}

func splitRel(p string) []string {
	if p == "" || p == "." {
		return nil
	}
	return strings.Split(p, "/")
}

func pathDepth(p string) int {
	if p == "" || p == "." {
		return 0
	}
	return strings.Count(p, "/") + 1
}

func (gp *GuestProxy) evictCacheLocked() {
	if len(gp.cache) < maxProxyCacheEntries {
		return
	}
	target := maxProxyCacheEntries / 2
	for k := range gp.cache {
		delete(gp.cache, k)
		if len(gp.cache) <= target {
			break
		}
	}
}

func (gp *GuestProxy) evictDirsLocked() {
	if len(gp.dirs) < maxProxyDirEntries {
		return
	}
	target := maxProxyDirEntries / 2
	for k := range gp.dirs {
		delete(gp.dirs, k)
		if len(gp.dirs) <= target {
			break
		}
	}
}

func (gp *GuestProxy) setCacheQidLocked(p string, q qid, ttl time.Duration) {
	gp.evictCacheLocked()
	now := time.Now()
	e := gp.cache[p]
	if e.neg || !now.Before(e.expires) {
		e = proxyCacheEntry{}
	}
	e.qid = q
	e.neg = false
	e.expires = now.Add(ttl)
	gp.cache[p] = e
}

func (gp *GuestProxy) setCacheAttrLocked(p string, q qid, attr [153]byte, ttl time.Duration) {
	gp.evictCacheLocked()
	gp.cache[p] = proxyCacheEntry{
		qid:      q,
		hasAttr:  true,
		attrBody: attr,
		neg:      false,
		expires:  time.Now().Add(ttl),
	}
}

func (gp *GuestProxy) setCacheNegLocked(p string) {
	gp.evictCacheLocked()
	gp.cache[p] = proxyCacheEntry{
		neg:     true,
		expires: time.Now().Add(gp.negTTL),
	}
}

func (gp *GuestProxy) clearInlineForPathLocked(p string) {
	for _, f := range gp.fids {
		if f.path == p && f.hasInline {
			f.hasInline = false
			f.inlineData = nil
		}
	}
}

func (gp *GuestProxy) clearInlineTreeLocked(prefix string) {
	p := prefix + "/"
	for _, f := range gp.fids {
		if (f.path == prefix || strings.HasPrefix(f.path, p)) && f.hasInline {
			f.hasInline = false
			f.inlineData = nil
		}
	}
}

func (gp *GuestProxy) dirAddEntryLocked(childPath string) {
	if childPath == "" || childPath == "." {
		return
	}
	parent := path.Dir(childPath)
	dc, ok := gp.dirs[parent]
	if ok && time.Now().Before(dc.expires) {
		dc.names[path.Base(childPath)] = struct{}{}
	}
}

func (gp *GuestProxy) dirRemoveEntryLocked(childPath string) {
	if childPath == "" || childPath == "." {
		return
	}
	parent := path.Dir(childPath)
	dc, ok := gp.dirs[parent]
	if ok && time.Now().Before(dc.expires) {
		delete(dc.names, path.Base(childPath))
	}
}

func (gp *GuestProxy) invalidateParentDirLocked(childPath string) {
	if childPath == "" || childPath == "." {
		return
	}
	delete(gp.dirs, path.Dir(childPath))
	gp.dirGen++
}

func (gp *GuestProxy) invalidatePathLocked(p string) {
	delete(gp.cache, p)
	delete(gp.dirs, p)
	gp.clearInlineForPathLocked(p)
	gp.dirGen++
}

func (gp *GuestProxy) invalidateTreeLocked(prefix string) {
	p := prefix + "/"
	for k := range gp.cache {
		if k == prefix || strings.HasPrefix(k, p) {
			delete(gp.cache, k)
		}
	}
	for k := range gp.dirs {
		if k == prefix || strings.HasPrefix(k, p) {
			delete(gp.dirs, k)
		}
	}
	gp.clearInlineTreeLocked(prefix)
	gp.dirGen++
}

func (gp *GuestProxy) appendPendingClunksLocked(buf []byte) []byte {
	for _, fid := range gp.pendingClunks {
		var p [4]byte
		binary.LittleEndian.PutUint32(p[:], fid)
		htag := gp.allocHostTagLocked()
		gp.pending[htag] = &pendingReq{typ: msgTclunk, internal: true}
		buf = append(buf, buildFrame(msgTclunk, htag, p[:])...)
	}
	gp.pendingClunks = nil
	return buf
}

func (gp *GuestProxy) appendMatWalkLocked(buf []byte, fid uint32, depTag uint16) ([]byte, bool) {
	f := gp.fids[fid]
	if f == nil || f.remote || !gp.hasRoot {
		return buf, true
	}
	elems := splitRel(f.path)
	if len(elems) > maxWalkElems {
		return buf, false
	}
	var p []byte
	p = binary.LittleEndian.AppendUint32(p, gp.rootFid)
	p = binary.LittleEndian.AppendUint32(p, fid)
	p = binary.LittleEndian.AppendUint16(p, uint16(len(elems)))
	for _, name := range elems {
		p = appendStr(p, name)
	}
	htag := gp.allocHostTagLocked()
	gp.pending[htag] = &pendingReq{
		typ:      msgTwalk,
		internal: true,
		isMat:    true,
		matFid:   fid,
		matPath:  f.path,
		depTag:   depTag,
		hasDep:   true,
	}
	f.remote = true
	buf = append(buf, buildFrame(msgTwalk, htag, p)...)
	return buf, true
}

func (gp *GuestProxy) kernelReadLoop() {
	defer gp.wg.Done()
	defer gp.closeOutQueue()

	br := bufio.NewReaderSize(gp.kernel, 2*MaxMSize)
	var hdr [headerSize]byte

	for {
		if _, err := io.ReadFull(br, hdr[:]); err != nil {
			return
		}
		size := binary.LittleEndian.Uint32(hdr[0:4])
		typ := hdr[4]
		tag := binary.LittleEndian.Uint16(hdr[5:7])
		maxSize := gp.msize.Load()
		if size < headerSize || size > maxSize {
			return
		}
		payload := make([]byte, size-headerSize)
		if len(payload) > 0 {
			if _, err := io.ReadFull(br, payload); err != nil {
				return
			}
		}
		if err := gp.handleKernelMsg(typ, tag, payload); err != nil {
			return
		}
	}
}

func (gp *GuestProxy) handleKernelMsg(typ uint8, tag uint16, payload []byte) error {
	d := newDec(payload)
	now := time.Now()

	switch typ {
	case msgTversion:
		reqMSize := d.u32()
		if d.err == nil {
			if reqMSize > MaxMSize {
				reqMSize = MaxMSize
			}
			if reqMSize >= minMSize {
				gp.msize.Store(reqMSize)
			}
		}
		gp.mu.Lock()
		gp.hasRoot = false
		gp.fids = make(map[uint32]*proxyFid)
		gp.cache = make(map[string]proxyCacheEntry)
		gp.dirs = make(map[string]proxyDirCache)
		gp.dirScans = make(map[uint32]*dirScanState)
		gp.pendingClunks = nil
		gp.dirGen++
		htag := gp.allocHostTagLocked()
		gp.pending[htag] = &pendingReq{typ: typ, clientTag: tag}
		gp.clientToHost[tag] = htag
		gp.mu.Unlock()
		gp.enqueueHost(buildFrame(typ, htag, payload))
		return nil

	case msgTattach:
		fid := d.u32()
		gp.mu.Lock()
		var buf []byte
		buf = gp.appendPendingClunksLocked(buf)
		gp.rootFid = fid
		gp.hasRoot = true
		gp.fids[fid] = &proxyFid{path: ".", remote: true}
		htag := gp.allocHostTagLocked()
		gp.pending[htag] = &pendingReq{typ: typ, clientTag: tag, fid: fid}
		gp.clientToHost[tag] = htag
		gp.mu.Unlock()
		buf = append(buf, buildFrame(typ, htag, payload)...)
		gp.enqueueHost(buf)
		return nil

	case msgTwalk:
		fid := d.u32()
		newfid := d.u32()
		nwname := int(d.u16())
		if d.err != nil || nwname > maxWalkElems {
			return gp.forwardRaw(typ, tag, payload, nil, nil)
		}
		wnames := make([]string, nwname)
		for i := range nwname {
			wnames[i] = d.str()
		}
		if d.err != nil {
			return gp.forwardRaw(typ, tag, payload, nil, nil)
		}

		gp.mu.Lock()
		src := gp.fids[fid]
		if src != nil {
			if nwname == 0 {
				if newfid != fid {
					if old := gp.fids[newfid]; old != nil && old.remote {
						gp.pendingClunks = append(gp.pendingClunks, newfid)
					}
					gp.fids[newfid] = &proxyFid{path: src.path, remote: false}
				}
				gp.mu.Unlock()
				var out [2]byte
				return gp.writeKernelFrame(msgRwalk, tag, out[:])
			}

			cur := src.path
			wqids := make([]qid, 0, nwname)
			allHit := true
			for i, name := range wnames {
				var next string
				switch name {
				case ".":
					next = cur
				case "..":
					next = path.Dir(cur)
				default:
					if !validName(name) {
						gp.mu.Unlock()
						if i == 0 {
							return gp.writeKernelErr(tag, eAcces)
						}
						return gp.writeKernelFrame(msgRwalk, tag, encodeWalk(wqids))
					}
					next = joinRel(cur, name)
				}

				if e, ok := gp.cache[next]; ok && now.Before(e.expires) {
					if e.neg {
						gp.mu.Unlock()
						if i == 0 {
							return gp.writeKernelErr(tag, eNoEnt)
						}
						return gp.writeKernelFrame(msgRwalk, tag, encodeWalk(wqids))
					}
					wqids = append(wqids, e.qid)
					cur = next
					continue
				}

				if name != "." && name != ".." {
					if dc, ok := gp.dirs[cur]; ok && now.Before(dc.expires) {
						if _, exists := dc.names[name]; !exists {
							gp.mu.Unlock()
							if i == 0 {
								return gp.writeKernelErr(tag, eNoEnt)
							}
							return gp.writeKernelFrame(msgRwalk, tag, encodeWalk(wqids))
						}
					}
				}

				allHit = false
				break
			}

			if allHit && pathDepth(cur) <= maxWalkElems {
				if newfid == fid {
					if src.remote && cur != src.path {
						gp.pendingClunks = append(gp.pendingClunks, fid)
					}
					if cur == src.path && src.remote {
						// Keep existing remote fid as-is.
					} else {
						gp.fids[fid] = &proxyFid{path: cur, remote: false}
					}
				} else {
					if old := gp.fids[newfid]; old != nil && old.remote {
						gp.pendingClunks = append(gp.pendingClunks, newfid)
					}
					gp.fids[newfid] = &proxyFid{path: cur, remote: false}
				}
				gp.mu.Unlock()
				return gp.writeKernelFrame(msgRwalk, tag, encodeWalk(wqids))
			}
		}

		// Cache miss: forward Twalk to host, materializing src if needed.
		var buf []byte
		buf = gp.appendPendingClunksLocked(buf)
		htag := gp.allocHostTagLocked()
		req := &pendingReq{
			typ:       typ,
			clientTag: tag,
			fid:       fid,
			newfid:    newfid,
			walkNames: wnames,
		}
		if src != nil {
			req.walkStartPath = src.path
			buf, _ = gp.appendMatWalkLocked(buf, fid, htag)
		}
		gp.pending[htag] = req
		gp.clientToHost[tag] = htag
		gp.mu.Unlock()
		buf = append(buf, buildFrame(typ, htag, payload)...)
		gp.enqueueHost(buf)
		return nil

	case msgTgetattr:
		fid := d.u32()
		if d.err == nil {
			gp.mu.Lock()
			if f := gp.fids[fid]; f != nil && !f.openedWrite {
				if e, ok := gp.cache[f.path]; ok && !e.neg && e.hasAttr && now.Before(e.expires) {
					body := e.attrBody
					gp.mu.Unlock()
					return gp.writeKernelFrame(msgRgetattr, tag, body[:])
				}
			}
			var buf []byte
			buf = gp.appendPendingClunksLocked(buf)
			htag := gp.allocHostTagLocked()
			req := &pendingReq{typ: typ, clientTag: tag, fid: fid}
			if f := gp.fids[fid]; f != nil {
				req.srcPath = f.path
				buf, _ = gp.appendMatWalkLocked(buf, fid, htag)
			}
			gp.pending[htag] = req
			gp.clientToHost[tag] = htag
			gp.mu.Unlock()
			buf = append(buf, buildFrame(typ, htag, payload)...)
			gp.enqueueHost(buf)
			return nil
		}
		return gp.forwardRaw(typ, tag, payload, nil, nil)

	case msgTclunk:
		fid := d.u32()
		if d.err == nil {
			gp.mu.Lock()
			f := gp.fids[fid]
			delete(gp.fids, fid)
			delete(gp.dirScans, fid)
			if fid == gp.rootFid {
				gp.hasRoot = false
			}
			if f == nil || f.remote {
				gp.pendingClunks = append(gp.pendingClunks, fid)
			}
			var buf []byte
			if len(gp.pendingClunks) > 0 {
				buf = gp.appendPendingClunksLocked(buf)
			}
			gp.mu.Unlock()
			if len(buf) > 0 {
				gp.enqueueHost(buf)
			}
			return gp.writeKernelFrame(msgRclunk, tag, nil)
		}
		return gp.forwardRaw(typ, tag, payload, nil, nil)

	case msgTflush:
		oldClientTag := d.u16()
		if d.err != nil {
			return gp.writeKernelErr(tag, eProto)
		}
		gp.mu.Lock()
		htagTarget, ok := gp.clientToHost[oldClientTag]
		if !ok {
			gp.mu.Unlock()
			return gp.writeKernelFrame(msgRflush, tag, nil)
		}
		htag := gp.allocHostTagLocked()
		gp.pending[htag] = &pendingReq{typ: typ, clientTag: tag}
		gp.clientToHost[tag] = htag
		gp.mu.Unlock()
		var p [2]byte
		binary.LittleEndian.PutUint16(p[:], htagTarget)
		gp.enqueueHost(buildFrame(msgTflush, htag, p[:]))
		return nil

	case msgTreaddir:
		fid := d.u32()
		offset := d.u64()
		if d.err != nil {
			return gp.forwardRaw(typ, tag, payload, nil, nil)
		}
		gp.mu.Lock()
		var buf []byte
		buf = gp.appendPendingClunksLocked(buf)
		htag := gp.allocHostTagLocked()
		req := &pendingReq{typ: msgTreaddirplus, clientTag: tag, fid: fid, dirOffset: offset}
		if f := gp.fids[fid]; f != nil {
			req.srcPath = f.path
			if offset == 0 {
				ds := &dirScanState{path: f.path, gen: gp.dirGen, names: make(map[string]struct{})}
				gp.dirScans[fid] = ds
				req.dirScan = ds
			} else if ds := gp.dirScans[fid]; ds != nil && ds.path == f.path && ds.nextOff == offset {
				req.dirScan = ds
			}
			buf, _ = gp.appendMatWalkLocked(buf, fid, htag)
		}
		gp.pending[htag] = req
		gp.clientToHost[tag] = htag
		gp.mu.Unlock()
		buf = append(buf, buildFrame(msgTreaddirplus, htag, payload)...)
		gp.enqueueHost(buf)
		return nil

	case msgTlopen:
		fid := d.u32()
		flags := d.u32()
		if d.err != nil {
			return gp.forwardRaw(typ, tag, payload, nil, nil)
		}
		_, isWrite := dotlToHostFlags(flags)
		sendTyp := uint8(msgTlopen)
		if !isWrite && flags&p9DotlDirectory == 0 {
			sendTyp = msgTlopenread
		}
		return gp.forwardRaw(sendTyp, tag, payload, []uint32{fid}, func(req *pendingReq) {
			req.fid = fid
			req.openWrite = isWrite
			if f := gp.fids[fid]; f != nil {
				req.srcPath = f.path
				f.hasInline = false
				f.inlineData = nil
				if isWrite {
					f.openedWrite = true
					gp.invalidatePathLocked(f.path)
				}
			}
		})

	case msgTlcreate:
		dfid := d.u32()
		name := d.str()
		if d.err != nil {
			return gp.forwardRaw(typ, tag, payload, nil, nil)
		}
		return gp.forwardRaw(typ, tag, payload, []uint32{dfid}, func(req *pendingReq) {
			req.fid = dfid
			req.childName = name
			if f := gp.fids[dfid]; f != nil {
				req.srcPath = f.path
				child := joinRel(f.path, name)
				req.dstPath = child
				gp.invalidatePathLocked(child)
			}
		})

	case msgTwrite, msgTsetattr:
		fid := d.u32()
		if d.err != nil {
			return gp.forwardRaw(typ, tag, payload, nil, nil)
		}
		return gp.forwardRaw(typ, tag, payload, []uint32{fid}, func(req *pendingReq) {
			req.fid = fid
			if f := gp.fids[fid]; f != nil {
				req.srcPath = f.path
				gp.invalidatePathLocked(f.path)
			}
		})

	case msgTmkdir, msgTsymlink:
		dfid := d.u32()
		name := d.str()
		if d.err != nil {
			return gp.forwardRaw(typ, tag, payload, nil, nil)
		}
		return gp.forwardRaw(typ, tag, payload, []uint32{dfid}, func(req *pendingReq) {
			req.fid = dfid
			req.childName = name
			if f := gp.fids[dfid]; f != nil {
				child := joinRel(f.path, name)
				req.dstPath = child
				gp.invalidatePathLocked(child)
			}
		})

	case msgTunlinkat:
		dfid := d.u32()
		name := d.str()
		if d.err != nil {
			return gp.forwardRaw(typ, tag, payload, nil, nil)
		}
		return gp.forwardRaw(typ, tag, payload, []uint32{dfid}, func(req *pendingReq) {
			req.fid = dfid
			req.childName = name
			if f := gp.fids[dfid]; f != nil {
				target := joinRel(f.path, name)
				req.srcPath = target
				gp.invalidateTreeLocked(target)
			}
		})

	case msgTremove:
		fid := d.u32()
		if d.err != nil {
			return gp.forwardRaw(typ, tag, payload, nil, nil)
		}
		return gp.forwardRaw(typ, tag, payload, []uint32{fid}, func(req *pendingReq) {
			req.fid = fid
			if f := gp.fids[fid]; f != nil {
				req.srcPath = f.path
				gp.invalidateTreeLocked(f.path)
			}
		})

	case msgTrename:
		fid := d.u32()
		dfid := d.u32()
		name := d.str()
		if d.err != nil {
			return gp.forwardRaw(typ, tag, payload, nil, nil)
		}
		return gp.forwardRaw(typ, tag, payload, []uint32{fid, dfid}, func(req *pendingReq) {
			req.fid = fid
			req.newDirFid = dfid
			req.childName = name
			if f := gp.fids[fid]; f != nil {
				req.srcPath = f.path
				gp.invalidateTreeLocked(f.path)
			}
			if df := gp.fids[dfid]; df != nil {
				req.dstPath = joinRel(df.path, name)
				gp.invalidateTreeLocked(req.dstPath)
			}
		})

	case msgTrenameat:
		odfid := d.u32()
		oldname := d.str()
		ndfid := d.u32()
		newname := d.str()
		if d.err != nil {
			return gp.forwardRaw(typ, tag, payload, nil, nil)
		}
		return gp.forwardRaw(typ, tag, payload, []uint32{odfid, ndfid}, func(req *pendingReq) {
			req.oldDirFid = odfid
			req.newDirFid = ndfid
			if odf := gp.fids[odfid]; odf != nil {
				req.srcPath = joinRel(odf.path, oldname)
				gp.invalidateTreeLocked(req.srcPath)
			}
			if ndf := gp.fids[ndfid]; ndf != nil {
				req.dstPath = joinRel(ndf.path, newname)
				gp.invalidateTreeLocked(req.dstPath)
			}
		})

	case msgTlink:
		dfid := d.u32()
		fid := d.u32()
		name := d.str()
		if d.err != nil {
			return gp.forwardRaw(typ, tag, payload, nil, nil)
		}
		return gp.forwardRaw(typ, tag, payload, []uint32{dfid, fid}, func(req *pendingReq) {
			req.fid = fid
			req.newDirFid = dfid
			if df := gp.fids[dfid]; df != nil {
				req.dstPath = joinRel(df.path, name)
				gp.invalidatePathLocked(req.dstPath)
			}
		})

	case msgTread:
		fid := d.u32()
		offset := d.u64()
		count := d.u32()
		if d.err != nil {
			return gp.forwardRaw(typ, tag, payload, nil, nil)
		}
		gp.mu.Lock()
		if f := gp.fids[fid]; f != nil && f.hasInline && !f.openedWrite {
			maxData := max(int(gp.msize.Load())-readWriteOverhead, 0)
			limit := min(int(count), maxData)
			var chunk []byte
			if offset < uint64(len(f.inlineData)) && limit > 0 {
				end := min(len(f.inlineData), int(offset)+limit)
				chunk = make([]byte, end-int(offset))
				copy(chunk, f.inlineData[int(offset):end])
			}
			gp.mu.Unlock()
			out := make([]byte, 4+len(chunk))
			binary.LittleEndian.PutUint32(out[0:4], uint32(len(chunk)))
			copy(out[4:], chunk)
			return gp.writeKernelFrame(msgRread, tag, out)
		}
		var buf []byte
		buf = gp.appendPendingClunksLocked(buf)
		htag := gp.allocHostTagLocked()
		req := &pendingReq{typ: typ, clientTag: tag, fid: fid}
		buf, _ = gp.appendMatWalkLocked(buf, fid, htag)
		gp.pending[htag] = req
		gp.clientToHost[tag] = htag
		gp.mu.Unlock()
		buf = append(buf, buildFrame(typ, htag, payload)...)
		gp.enqueueHost(buf)
		return nil

	case msgTfsync, msgTreadlink, msgTstatfs, msgTlock, msgTgetlock:
		fid := d.u32()
		if d.err != nil {
			return gp.forwardRaw(typ, tag, payload, nil, nil)
		}
		return gp.forwardRaw(typ, tag, payload, []uint32{fid}, func(req *pendingReq) {
			req.fid = fid
		})

	default:
		return gp.forwardRaw(typ, tag, payload, nil, nil)
	}
}

func (gp *GuestProxy) forwardRaw(typ uint8, tag uint16, payload []byte, fids []uint32, initReq func(*pendingReq)) error {
	gp.mu.Lock()
	var buf []byte
	buf = gp.appendPendingClunksLocked(buf)
	htag := gp.allocHostTagLocked()
	req := &pendingReq{typ: typ, clientTag: tag}
	if initReq != nil {
		initReq(req)
	}
	for _, fid := range fids {
		buf, _ = gp.appendMatWalkLocked(buf, fid, htag)
	}
	gp.pending[htag] = req
	gp.clientToHost[tag] = htag
	gp.mu.Unlock()
	buf = append(buf, buildFrame(typ, htag, payload)...)
	gp.enqueueHost(buf)
	return nil
}

func (gp *GuestProxy) hostReadLoop() {
	defer gp.wg.Done()
	defer func() {
		_ = gp.kernel.Close()
	}()

	br := bufio.NewReaderSize(gp.inR, 2*MaxMSize)
	var hdr [headerSize]byte

	for {
		if _, err := io.ReadFull(br, hdr[:]); err != nil {
			return
		}
		size := binary.LittleEndian.Uint32(hdr[0:4])
		typ := hdr[4]
		htag := binary.LittleEndian.Uint16(hdr[5:7])
		maxSize := gp.msize.Load()
		if size < headerSize || size > maxSize {
			return
		}
		payload := make([]byte, size-headerSize)
		if len(payload) > 0 {
			if _, err := io.ReadFull(br, payload); err != nil {
				return
			}
		}
		if err := gp.handleHostMsg(typ, htag, payload); err != nil {
			return
		}
	}
}

func (gp *GuestProxy) handleHostMsg(typ uint8, htag uint16, payload []byte) error {
	gp.mu.Lock()
	req := gp.pending[htag]
	delete(gp.pending, htag)
	if req == nil {
		gp.mu.Unlock()
		return nil
	}
	if !req.internal {
		if cur, ok := gp.clientToHost[req.clientTag]; ok && cur == htag {
			delete(gp.clientToHost, req.clientTag)
		}
	}

	if req.internal {
		if req.isMat && typ == msgRlerror && len(payload) == 4 {
			errno := binary.LittleEndian.Uint32(payload)
			if f := gp.fids[req.matFid]; f != nil && f.path == req.matPath {
				f.remote = false
			}
			gp.invalidatePathLocked(req.matPath)
			if errno == eNoEnt {
				gp.setCacheNegLocked(req.matPath)
			}
			if req.hasDep {
				if dep := gp.pending[req.depTag]; dep != nil && dep.matErr == 0 {
					dep.matErr = errno
				}
			}
		}
		gp.mu.Unlock()
		return nil
	}

	clientTag := req.clientTag
	if typ == msgRlerror && len(payload) == 4 {
		errno := binary.LittleEndian.Uint32(payload)
		if errno == eBadF && req.matErr != 0 {
			errno = req.matErr
			var b [4]byte
			binary.LittleEndian.PutUint32(b[:], errno)
			payload = b[:]
		}
		if errno == eNoEnt && req.typ == msgTwalk && req.walkStartPath != "" && len(req.walkNames) > 0 {
			n := req.walkNames[0]
			if n != "." && n != ".." && validName(n) {
				gp.setCacheNegLocked(joinRel(req.walkStartPath, n))
			}
		}
		if errno == eNoEnt && (req.typ == msgTlopen || req.typ == msgTlopenread || req.typ == msgTgetattr) && req.srcPath != "" {
			gp.setCacheNegLocked(req.srcPath)
		}
		if (req.typ == msgTlcreate || req.typ == msgTmkdir || req.typ == msgTsymlink || req.typ == msgTlink) && req.dstPath != "" {
			gp.invalidateParentDirLocked(req.dstPath)
		}
		if (req.typ == msgTunlinkat || req.typ == msgTremove) && req.srcPath != "" {
			gp.invalidateParentDirLocked(req.srcPath)
		}
		if req.typ == msgTremove && req.srcPath != "" {
			// Keep invalidated.
		}
		gp.mu.Unlock()
		return gp.writeKernelFrame(msgRlerror, clientTag, payload)
	}

	switch typ {
	case msgRversion:
		d := newDec(payload)
		ms := d.u32()
		if d.err == nil && ms >= minMSize && ms <= MaxMSize {
			gp.msize.Store(ms)
		}
		gp.mu.Unlock()
		return gp.writeKernelFrame(typ, clientTag, payload)

	case msgRwalk:
		if req.walkStartPath != "" {
			d := newDec(payload)
			nq := int(d.u16())
			if d.err == nil && nq <= len(req.walkNames) {
				cur := req.walkStartPath
				for i := range nq {
					qb := d.bytes(13)
					if d.err != nil {
						break
					}
					name := req.walkNames[i]
					switch name {
					case ".":
					case "..":
						cur = path.Dir(cur)
					default:
						cur = joinRel(cur, name)
					}
					q := qid{
						typ:     qb[0],
						version: binary.LittleEndian.Uint32(qb[1:5]),
						path:    binary.LittleEndian.Uint64(qb[5:13]),
					}
					gp.setCacheQidLocked(cur, q, gp.ttl)
				}
				if d.err == nil {
					if nq == len(req.walkNames) {
						gp.fids[req.newfid] = &proxyFid{path: cur, remote: true}
					} else {
						miss := req.walkNames[nq]
						if miss != "." && miss != ".." && validName(miss) {
							gp.setCacheNegLocked(joinRel(cur, miss))
						}
					}
				}
			}
		}
		gp.mu.Unlock()
		return gp.writeKernelFrame(typ, clientTag, payload)

	case msgRgetattr:
		if len(payload) == 153 && req.srcPath != "" {
			var attr [153]byte
			copy(attr[:], payload)
			q := qid{
				typ:     attr[8],
				version: binary.LittleEndian.Uint32(attr[9:13]),
				path:    binary.LittleEndian.Uint64(attr[13:21]),
			}
			gp.setCacheAttrLocked(req.srcPath, q, attr, gp.ttl)
		}
		gp.mu.Unlock()
		return gp.writeKernelFrame(typ, clientTag, payload)

	case msgRlcreate:
		if len(payload) >= 13 && req.dstPath != "" {
			q := qid{
				typ:     payload[0],
				version: binary.LittleEndian.Uint32(payload[1:5]),
				path:    binary.LittleEndian.Uint64(payload[5:13]),
			}
			gp.fids[req.fid] = &proxyFid{path: req.dstPath, remote: true, openedWrite: true}
			gp.invalidatePathLocked(req.dstPath)
			gp.setCacheQidLocked(req.dstPath, q, gp.ttl)
			gp.dirAddEntryLocked(req.dstPath)
		}
		gp.mu.Unlock()
		return gp.writeKernelFrame(typ, clientTag, payload)

	case msgRlopen:
		if len(payload) >= 13 && req.srcPath != "" {
			q := qid{
				typ:     payload[0],
				version: binary.LittleEndian.Uint32(payload[1:5]),
				path:    binary.LittleEndian.Uint64(payload[5:13]),
			}
			if !req.openWrite {
				gp.setCacheQidLocked(req.srcPath, q, gp.ttl)
			}
		}
		gp.mu.Unlock()
		return gp.writeKernelFrame(typ, clientTag, payload)

	case msgRlopenread:
		if len(payload) < 17 {
			gp.mu.Unlock()
			return gp.writeKernelFrame(msgRlopen, clientTag, payload)
		}
		openReply := payload[:17]
		sub := newDec(payload[17:])
		attrKnown := sub.u8()
		if sub.err == nil && attrKnown == 1 && req.srcPath != "" {
			linuxMode := sub.u32()
			uid := sub.u32()
			gid := sub.u32()
			size := sub.u64()
			blksize := sub.u64()
			sec := sub.u64()
			nsec := sub.u64()
			if sub.err == nil {
				q := qid{
					typ:     payload[0],
					version: binary.LittleEndian.Uint32(payload[1:5]),
					path:    binary.LittleEndian.Uint64(payload[5:13]),
				}
				var attr [153]byte
				nlink := uint64(1)
				if q.typ == qtDir {
					nlink = 2
				}
				blocks := (size + 511) / 512
				binary.LittleEndian.PutUint64(attr[0:8], p9GetattrBasic)
				copy(attr[8:21], payload[0:13])
				binary.LittleEndian.PutUint32(attr[21:25], linuxMode)
				binary.LittleEndian.PutUint32(attr[25:29], uid)
				binary.LittleEndian.PutUint32(attr[29:33], gid)
				binary.LittleEndian.PutUint64(attr[33:41], nlink)
				binary.LittleEndian.PutUint64(attr[41:49], 0)
				binary.LittleEndian.PutUint64(attr[49:57], size)
				binary.LittleEndian.PutUint64(attr[57:65], blksize)
				binary.LittleEndian.PutUint64(attr[65:73], blocks)
				binary.LittleEndian.PutUint64(attr[73:81], sec)
				binary.LittleEndian.PutUint64(attr[81:89], nsec)
				binary.LittleEndian.PutUint64(attr[89:97], sec)
				binary.LittleEndian.PutUint64(attr[97:105], nsec)
				binary.LittleEndian.PutUint64(attr[105:113], sec)
				binary.LittleEndian.PutUint64(attr[113:121], nsec)
				gp.setCacheAttrLocked(req.srcPath, q, attr, gp.ttl)
			}
		}
		if sub.err == nil {
			hasInline := sub.u8()
			if sub.err == nil && hasInline == 1 {
				n := int(sub.u32())
				data := sub.bytes(n)
				if sub.err == nil {
					if f := gp.fids[req.fid]; f != nil && !f.openedWrite && f.path == req.srcPath {
						cp := make([]byte, n)
						copy(cp, data)
						f.inlineData = cp
						f.hasInline = true
					}
				}
			}
		}
		gp.mu.Unlock()
		return gp.writeKernelFrame(msgRlopen, clientTag, openReply)

	case msgRmkdir:
		if len(payload) >= 13 && req.dstPath != "" {
			q := qid{
				typ:     payload[0],
				version: binary.LittleEndian.Uint32(payload[1:5]),
				path:    binary.LittleEndian.Uint64(payload[5:13]),
			}
			gp.invalidatePathLocked(req.dstPath)
			gp.setCacheQidLocked(req.dstPath, q, gp.ttl)
			gp.dirAddEntryLocked(req.dstPath)
			gp.evictDirsLocked()
			gp.dirs[req.dstPath] = proxyDirCache{
				names:   make(map[string]struct{}),
				expires: time.Now().Add(gp.ttl),
			}
		}
		gp.mu.Unlock()
		return gp.writeKernelFrame(typ, clientTag, payload)

	case msgRsymlink:
		if len(payload) >= 13 && req.dstPath != "" {
			q := qid{
				typ:     payload[0],
				version: binary.LittleEndian.Uint32(payload[1:5]),
				path:    binary.LittleEndian.Uint64(payload[5:13]),
			}
			gp.invalidatePathLocked(req.dstPath)
			gp.setCacheQidLocked(req.dstPath, q, gp.ttl)
			gp.dirAddEntryLocked(req.dstPath)
		}
		gp.mu.Unlock()
		return gp.writeKernelFrame(typ, clientTag, payload)

	case msgRlink:
		if req.dstPath != "" {
			gp.invalidatePathLocked(req.dstPath)
			gp.dirAddEntryLocked(req.dstPath)
		}
		gp.mu.Unlock()
		return gp.writeKernelFrame(typ, clientTag, payload)

	case msgRremove:
		delete(gp.fids, req.fid)
		delete(gp.dirScans, req.fid)
		if req.srcPath != "" {
			gp.invalidateTreeLocked(req.srcPath)
			gp.setCacheNegLocked(req.srcPath)
			gp.dirRemoveEntryLocked(req.srcPath)
		}
		gp.mu.Unlock()
		return gp.writeKernelFrame(typ, clientTag, payload)

	case msgRunlinkat:
		if req.srcPath != "" {
			gp.invalidateTreeLocked(req.srcPath)
			gp.setCacheNegLocked(req.srcPath)
			gp.dirRemoveEntryLocked(req.srcPath)
		}
		gp.mu.Unlock()
		return gp.writeKernelFrame(typ, clientTag, payload)

	case msgRrename, msgRrenameat:
		if req.srcPath != "" && req.dstPath != "" {
			gp.invalidateTreeLocked(req.srcPath)
			gp.invalidateTreeLocked(req.dstPath)
			gp.invalidateParentDirLocked(req.srcPath)
			gp.invalidateParentDirLocked(req.dstPath)
			prefix := req.srcPath + "/"
			for _, f := range gp.fids {
				if f.path == req.srcPath {
					f.path = req.dstPath
				} else if strings.HasPrefix(f.path, prefix) {
					f.path = req.dstPath + f.path[len(req.srcPath):]
				}
			}
		}
		gp.mu.Unlock()
		return gp.writeKernelFrame(typ, clientTag, payload)

	case msgRreaddirplus:
		stdPayload := gp.decodeReaddirplusLocked(payload, req)
		gp.mu.Unlock()
		return gp.writeKernelFrame(msgRreaddir, clientTag, stdPayload)

	default:
		gp.mu.Unlock()
		return gp.writeKernelFrame(typ, clientTag, payload)
	}
}

func (gp *GuestProxy) decodeReaddirplusLocked(payload []byte, req *pendingReq) []byte {
	d := newDec(payload)
	cnt := int(d.u32())
	if d.err != nil || cnt < 0 || d.off+cnt > len(d.b) {
		return payload
	}
	sub := newDec(d.b[d.off : d.off+cnt])
	out := make([]byte, 4, 4+cnt)
	entries := 0
	var lastOff uint64

	for sub.off < len(sub.b) {
		qb := sub.bytes(13)
		nextOff := sub.u64()
		dtype := sub.u8()
		name := sub.str()
		attrKnown := sub.u8()
		if sub.err != nil {
			break
		}
		q := qid{
			typ:     qb[0],
			version: binary.LittleEndian.Uint32(qb[1:5]),
			path:    binary.LittleEndian.Uint64(qb[5:13]),
		}

		var linuxMode, uid, gid uint32
		var size, blksize, sec, nsec uint64
		if attrKnown == 1 {
			linuxMode = sub.u32()
			uid = sub.u32()
			gid = sub.u32()
			size = sub.u64()
			blksize = sub.u64()
			sec = sub.u64()
			nsec = sub.u64()
			if sub.err != nil {
				break
			}
		}

		entries++
		lastOff = nextOff

		// Write standard Rreaddir entry for kernel.
		out = q.appendTo(out)
		out = binary.LittleEndian.AppendUint64(out, nextOff)
		out = append(out, dtype)
		out = appendStr(out, name)

		if req.srcPath != "" {
			if name != "." && name != ".." {
				child := joinRel(req.srcPath, name)
				if attrKnown == 1 {
					var attr [153]byte
					nlink := uint64(1)
					if q.typ == qtDir {
						nlink = 2
					}
					blocks := (size + 511) / 512
					binary.LittleEndian.PutUint64(attr[0:8], p9GetattrBasic)
					copy(attr[8:21], qb)
					binary.LittleEndian.PutUint32(attr[21:25], linuxMode)
					binary.LittleEndian.PutUint32(attr[25:29], uid)
					binary.LittleEndian.PutUint32(attr[29:33], gid)
					binary.LittleEndian.PutUint64(attr[33:41], nlink)
					binary.LittleEndian.PutUint64(attr[41:49], 0)
					binary.LittleEndian.PutUint64(attr[49:57], size)
					binary.LittleEndian.PutUint64(attr[57:65], blksize)
					binary.LittleEndian.PutUint64(attr[65:73], blocks)
					binary.LittleEndian.PutUint64(attr[73:81], sec)
					binary.LittleEndian.PutUint64(attr[81:89], nsec)
					binary.LittleEndian.PutUint64(attr[89:97], sec)
					binary.LittleEndian.PutUint64(attr[97:105], nsec)
					binary.LittleEndian.PutUint64(attr[105:113], sec)
					binary.LittleEndian.PutUint64(attr[113:121], nsec)
					gp.setCacheAttrLocked(child, q, attr, gp.ttl)
				} else {
					gp.setCacheQidLocked(child, q, gp.ttl)
				}
				if req.dirScan != nil && req.dirScan.gen == gp.dirGen {
					req.dirScan.names[name] = struct{}{}
				}
			}
		}
	}

	if req.dirScan != nil && req.dirScan.gen == gp.dirGen {
		if entries == 0 {
			gp.evictDirsLocked()
			gp.dirs[req.dirScan.path] = proxyDirCache{
				names:   req.dirScan.names,
				expires: time.Now().Add(gp.negTTL),
			}
			delete(gp.dirScans, req.fid)
		} else {
			req.dirScan.nextOff = lastOff
		}
	}

	binary.LittleEndian.PutUint32(out[0:4], uint32(len(out)-4))
	return out
}
