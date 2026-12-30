package p9d

import (
	"encoding/binary"
	"errors"
	"os"
	"syscall"
)

// 9P2000.L protocol constants.
const (
	headerSize = 7
	minMSize   = 4096
	// MaxMSize caps negotiated message size at 128 KiB so two full messages
	// fit inside stream.Window (256 KiB).
	MaxMSize = 131072
	// readWriteOverhead is size[4]+type[1]+tag[2]+count[4] for Rread/Twrite.
	readWriteOverhead = 11
	// iounitOverhead reserves space for the largest 9P header/payload framing.
	iounitOverhead = 24
	maxWalkElems   = 16
	versionString  = "9P2000.L"
	unknownVersion = "unknown"
)

// 9P2000.L message types.
const (
	msgRlerror      uint8 = 7
	msgTstatfs      uint8 = 8
	msgRstatfs      uint8 = 9
	msgTlopen       uint8 = 12
	msgRlopen       uint8 = 13
	msgTlcreate     uint8 = 14
	msgRlcreate     uint8 = 15
	msgTsymlink     uint8 = 16
	msgRsymlink     uint8 = 17
	msgTmknod       uint8 = 18
	msgTrename      uint8 = 20
	msgRrename      uint8 = 21
	msgTreadlink    uint8 = 22
	msgRreadlink    uint8 = 23
	msgTgetattr     uint8 = 24
	msgRgetattr     uint8 = 25
	msgTsetattr     uint8 = 26
	msgRsetattr     uint8 = 27
	msgTxattrwalk   uint8 = 30
	msgTxattrcreate uint8 = 32
	msgTreaddir     uint8 = 40
	msgRreaddir     uint8 = 41
	msgTfsync       uint8 = 50
	msgRfsync       uint8 = 51
	msgTlock        uint8 = 52
	msgRlock        uint8 = 53
	msgTgetlock     uint8 = 54
	msgRgetlock     uint8 = 55
	msgTlink        uint8 = 70
	msgRlink        uint8 = 71
	msgTmkdir       uint8 = 72
	msgRmkdir       uint8 = 73
	msgTrenameat    uint8 = 74
	msgRrenameat    uint8 = 75
	msgTunlinkat    uint8 = 76
	msgRunlinkat    uint8 = 77
	msgTversion     uint8 = 100
	msgRversion     uint8 = 101
	msgTauth        uint8 = 102
	msgTattach      uint8 = 104
	msgRattach      uint8 = 105
	msgTflush       uint8 = 108
	msgRflush       uint8 = 109
	msgTwalk        uint8 = 110
	msgRwalk        uint8 = 111
	msgTread        uint8 = 116
	msgRread        uint8 = 117
	msgTwrite       uint8 = 118
	msgRwrite       uint8 = 119
	msgTclunk       uint8 = 120
	msgRclunk       uint8 = 121
	msgTremove      uint8 = 122
	msgRremove      uint8 = 123

	// Internal PVM agent<->daemon extension opcodes (outside Linux 9P2000.L range 6..127).
	msgTreaddirplus uint8 = 200
	msgRreaddirplus uint8 = 201
	msgTlopenread   uint8 = 202
	msgRlopenread   uint8 = 203

	maxInlineOpenRead = 32768
)

// Qid types.
const (
	qtDir     uint8 = 0x80
	qtSymlink uint8 = 0x02
	qtFile    uint8 = 0x00
)

// Directory entry types (Linux d_type).
const (
	dtUnknown uint8 = 0
	dtDir     uint8 = 4
	dtReg     uint8 = 8
	dtLnk     uint8 = 10
)

// Linux POSIX file type bits for Rgetattr mode.
const (
	sIFMT   uint32 = 0o170000
	sIFDIR  uint32 = 0o040000
	sIFREG  uint32 = 0o100000
	sIFLNK  uint32 = 0o120000
	sIALL   uint32 = 0o007777
	permAll uint32 = 0o000777
)

// Linux P9_DOTL_* open flags.
const (
	p9DotlAccMode   uint32 = 0x00000003
	p9DotlRdonly    uint32 = 0x00000000
	p9DotlWronly    uint32 = 0x00000001
	p9DotlRdwr      uint32 = 0x00000002
	p9DotlCreate    uint32 = 0x00000040
	p9DotlExcl      uint32 = 0x00000080
	p9DotlTrunc     uint32 = 0x00000200
	p9DotlAppend    uint32 = 0x00000400
	p9DotlDirectory uint32 = 0x00010000
	p9DotlNofollow  uint32 = 0x00020000
)

// Linux getattr/setattr masks.
const (
	p9GetattrBasic uint64 = 0x000007ff

	p9AttrMode     uint32 = 0x00000001
	p9AttrUID      uint32 = 0x00000002
	p9AttrGID      uint32 = 0x00000004
	p9AttrSize     uint32 = 0x00000008
	p9AttrAtime    uint32 = 0x00000010
	p9AttrMtime    uint32 = 0x00000020
	p9AttrAtimeSet uint32 = 0x00000080
	p9AttrMtimeSet uint32 = 0x00000100
)

// AT_REMOVEDIR for Tunlinkat.
const atRemoveDir uint32 = 0x200

// Lock constants.
const (
	p9LockSuccess   uint8 = 0
	p9LockTypeUnlck uint8 = 2
)

// Linux statfs magic for tmpfs/synthetic fs.
const p9StatfsType uint32 = 0x01021997

// Linux errno values returned in Rlerror.
const (
	ePerm      uint32 = 1
	eNoEnt     uint32 = 2
	eIO        uint32 = 5
	eBadF      uint32 = 9
	eAcces     uint32 = 13
	eExist     uint32 = 17
	eNotDir    uint32 = 20
	eIsDir     uint32 = 21
	eInval     uint32 = 22
	eRofs      uint32 = 30
	eNotEmpty  uint32 = 39
	eLoop      uint32 = 40
	eProto     uint32 = 71
	eOpNotSupp uint32 = 95
)

type qid struct {
	typ     uint8
	version uint32
	path    uint64
}

func (q qid) appendTo(b []byte) []byte {
	b = append(b, q.typ)
	b = binary.LittleEndian.AppendUint32(b, q.version)
	b = binary.LittleEndian.AppendUint64(b, q.path)
	return b
}

type dec struct {
	b   []byte
	off int
	err error
}

func newDec(b []byte) *dec { return &dec{b: b} }

func (d *dec) u8() uint8 {
	if d.err != nil || d.off+1 > len(d.b) {
		d.err = errShortMsg
		return 0
	}
	v := d.b[d.off]
	d.off++
	return v
}

func (d *dec) u16() uint16 {
	if d.err != nil || d.off+2 > len(d.b) {
		d.err = errShortMsg
		return 0
	}
	v := binary.LittleEndian.Uint16(d.b[d.off:])
	d.off += 2
	return v
}

func (d *dec) u32() uint32 {
	if d.err != nil || d.off+4 > len(d.b) {
		d.err = errShortMsg
		return 0
	}
	v := binary.LittleEndian.Uint32(d.b[d.off:])
	d.off += 4
	return v
}

func (d *dec) u64() uint64 {
	if d.err != nil || d.off+8 > len(d.b) {
		d.err = errShortMsg
		return 0
	}
	v := binary.LittleEndian.Uint64(d.b[d.off:])
	d.off += 8
	return v
}

func (d *dec) str() string {
	n := int(d.u16())
	if d.err != nil || d.off+n > len(d.b) {
		d.err = errShortMsg
		return ""
	}
	s := string(d.b[d.off : d.off+n])
	d.off += n
	return s
}

func (d *dec) bytes(n int) []byte {
	if d.err != nil || n < 0 || d.off+n > len(d.b) {
		d.err = errShortMsg
		return nil
	}
	out := d.b[d.off : d.off+n]
	d.off += n
	return out
}

func appendStr(b []byte, s string) []byte {
	b = binary.LittleEndian.AppendUint16(b, uint16(len(s)))
	return append(b, s...)
}

func buildFrame(typ uint8, tag uint16, payload []byte) []byte {
	size := headerSize + len(payload)
	out := make([]byte, size)
	binary.LittleEndian.PutUint32(out[0:4], uint32(size))
	out[4] = typ
	binary.LittleEndian.PutUint16(out[5:7], tag)
	copy(out[7:], payload)
	return out
}

var errShortMsg = errors.New("p9d: truncated message")

type p9Error uint32

func (e p9Error) Error() string { return "9p errno" }

// mapErrno converts Go and OS errors to Linux 9P2000.L errno codes.
func mapErrno(err error) uint32 {
	if err == nil {
		return 0
	}
	var pe p9Error
	if errors.As(err, &pe) {
		return uint32(pe)
	}
	if errors.Is(err, errShortMsg) {
		return eProto
	}
	// Check raw syscall.Errno before os.Err* sentinels because on Windows
	// ERROR_DIR_NOT_EMPTY (145) matches os.ErrExist.
	var errno syscall.Errno
	if errors.As(err, &errno) {
		switch uint32(errno) {
		case 2, 3: // ERROR_FILE_NOT_FOUND, ERROR_PATH_NOT_FOUND
			return eNoEnt
		case 5: // ERROR_ACCESS_DENIED
			return eAcces
		case 80, 183: // ERROR_FILE_EXISTS, ERROR_ALREADY_EXISTS
			return eExist
		case 145: // ERROR_DIR_NOT_EMPTY
			return eNotEmpty
		case 267: // ERROR_DIRECTORY
			return eNotDir
		}
		switch errno {
		case syscall.ENOENT:
			return eNoEnt
		case syscall.EEXIST:
			return eExist
		case syscall.EACCES, syscall.EPERM:
			return eAcces
		case syscall.ENOTDIR:
			return eNotDir
		case syscall.EISDIR:
			return eIsDir
		case syscall.ENOTEMPTY:
			return eNotEmpty
		case syscall.ELOOP:
			return eLoop
		case syscall.EROFS:
			return eRofs
		case syscall.EINVAL:
			return eInval
		case syscall.EOPNOTSUPP:
			return eOpNotSupp
		}
	}
	if errors.Is(err, os.ErrNotExist) {
		return eNoEnt
	}
	if errors.Is(err, os.ErrExist) {
		return eExist
	}
	if errors.Is(err, os.ErrPermission) {
		return eAcces
	}
	if errors.Is(err, os.ErrInvalid) {
		return eInval
	}
	return eIO
}
