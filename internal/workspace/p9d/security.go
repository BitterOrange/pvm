package p9d

import (
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// validName rejects names Windows would reinterpret: stream suffixes,
// device names and the dots and spaces Win32 strips. The checks apply on
// every OS so the behavior is the same wherever it is tested.
func validName(c string) bool {
	if c == "" || c == "." || c == ".." || strings.HasSuffix(c, ".") || strings.HasSuffix(c, " ") {
		return false
	}
	for _, r := range c {
		if r < 0x20 || r == 0x7f || strings.ContainsRune(`\:<>"|?*`, r) {
			return false
		}
	}
	base, _, _ := strings.Cut(c, ".")
	switch base = strings.ToUpper(strings.TrimRight(base, " ")); base {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return false
	}
	if len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '0' && base[3] <= '9' {
		return false
	}
	return true
}

var vcsMetaNames = []string{".git", ".hg", ".jj", ".sl"}

// underVCSMeta blocks guest writes to repository metadata (.git/hooks,
// .git/config, etc.) so a shared project cannot plant commands that run on
// the host's next git invocation.
func underVCSMeta(name string) bool {
	for c := range strings.SplitSeq(name, "/") {
		for _, v := range vcsMetaNames {
			if strings.EqualFold(c, v) {
				return true
			}
		}
	}
	return false
}

// escapes reports whether target, relative to dir, can resolve outside
// the root: by climbing above it, or by a ".." after a name, which could
// climb out through a symlink that name resolves to.
func escapes(dir, target string) bool {
	depth := 0
	if dir != "." {
		depth = strings.Count(dir, "/") + 1
	}
	leading := true
	for c := range strings.SplitSeq(target, "/") {
		switch c {
		case "", ".":
		case "..":
			if depth--; !leading || depth < 0 {
				return true
			}
		default:
			leading = false
		}
	}
	return false
}

// realParents denies paths below a symlink: os.Root would follow it, so a
// relative link target would be judged at the wrong depth.
func (s *server) realParents(name string) error {
	for d := path.Dir(name); d != "."; d = path.Dir(d) {
		fi, err := s.root.Lstat(d)
		if err != nil {
			return err
		}
		if !fi.IsDir() {
			return p9Error(eAcces)
		}
	}
	return nil
}

// checkMove denies a rename or hard link that would put a relative
// symlink, or one inside a moved directory, where its target escapes.
func (s *server) checkMove(from, to string) error {
	if err := s.realParents(to); err != nil {
		return err
	}
	fi, err := s.root.Lstat(from)
	if err != nil {
		return err
	}
	if fi.Mode()&fs.ModeSymlink != 0 {
		return s.checkLinkAt(from, to)
	}
	if !fi.IsDir() {
		return nil
	}
	return fs.WalkDir(s.root.FS(), from, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return s.checkLinkAt(p, to+p[len(from):])
		}
		return nil
	})
}

func (s *server) checkLinkAt(link, at string) error {
	target, err := s.root.Readlink(link)
	if err != nil {
		return err
	}
	target = filepath.ToSlash(target)
	if filepath.IsAbs(target) || filepath.VolumeName(target) != "" || strings.HasPrefix(target, "/") {
		return nil // a move does not change where it points
	}
	if escapes(path.Dir(at), target) {
		return p9Error(eAcces)
	}
	return nil
}

// isHiddenLinkTarget reports whether a symlink/junction target is absolute or
// points outside the root namespace (such as Windows junctions).
func isHiddenLinkTarget(target string) bool {
	return filepath.IsAbs(target) || filepath.VolumeName(target) != "" || strings.HasPrefix(target, `\`) || strings.HasPrefix(target, "/")
}

// maxExecEntries bounds the executable-bit cache; when full, half the
// entries are evicted to preserve hot lookups.
const maxExecEntries = 16384

type execEntry struct {
	size  int64
	mtime time.Time
	exec  bool
}

// hasNonExecutableExt reports whether name has an extension that is
// never probed for a shebang or ELF header. Extensionless names and
// script/binary extensions are intentionally excluded.
func hasNonExecutableExt(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".ico", ".svg", ".tif", ".tiff", ".avif", ".heic",
		".mp4", ".mkv", ".avi", ".mov", ".webm", ".mp3", ".wav", ".ogg", ".flac", ".m4a",
		".pdf", ".doc", ".docx", ".xls", ".xlsx", ".ppt", ".pptx",
		".zip", ".tar", ".gz", ".tgz", ".bz2", ".xz", ".zst", ".7z", ".rar",
		".woff", ".woff2", ".ttf", ".otf",
		".safetensors", ".pt", ".pth", ".onnx", ".gguf", ".npy", ".npz", ".parquet",
		".db", ".sqlite", ".sqlite3",
		".json", ".jsonl", ".yaml", ".yml", ".toml", ".xml", ".csv", ".tsv",
		".md", ".rst", ".txt", ".log", ".css", ".scss", ".less", ".html", ".htm", ".map", ".lock",
		".go", ".c", ".h", ".cc", ".cpp", ".hpp", ".rs", ".java", ".kt", ".cs", ".zig",
		".ts", ".tsx", ".jsx", ".mjs", ".cjs", ".vue", ".svelte", ".sql", ".proto", ".graphql",
		".mod", ".sum", ".ini", ".cfg", ".conf", ".env",
		".o", ".a", ".d":
		return true
	}
	return false
}

// hasCachedExec reports whether name's executable bit is cached for fi without opening it.
func (s *server) hasCachedExec(name string, fi os.FileInfo) (exec bool, ok bool) {
	s.execMu.Lock()
	e, ok := s.exec[name]
	s.execMu.Unlock()
	if ok && e.size == fi.Size() && e.mtime.Equal(fi.ModTime()) {
		return e.exec, true
	}
	return false, false
}

// derive reports directories as 755 and regular files as 755 when they
// start with an ELF header or "#!", else 644, the way Cygwin does: Windows
// keeps no execute bit, so a binary built in the guest would otherwise
// not run. The read-only attribute clears the write bits.
func (s *server) derive(name string, fi os.FileInfo, openFile *os.File) fs.FileMode {
	m := fi.Mode()
	if !s.deriveModes {
		return m
	}
	perm := fs.FileMode(0o755)
	switch {
	case m.IsDir():
	case m.IsRegular():
		if !s.executable(name, fi, openFile) {
			perm = 0o644
		}
	default:
		return m
	}
	if m&0o200 == 0 {
		perm &^= 0o222
	}
	return m&^fs.ModePerm | perm
}

func (s *server) executable(name string, fi os.FileInfo, openFile *os.File) bool {
	if fi.Size() < 2 || hasNonExecutableExt(name) {
		return false
	}
	if exec, ok := s.hasCachedExec(name, fi); ok {
		return exec
	}
	var head [4]byte
	n := 0
	if openFile != nil {
		n, _ = openFile.ReadAt(head[:], 0)
	} else if f, err := s.root.Open(name); err == nil {
		n, _ = io.ReadFull(f, head[:])
		f.Close()
	}
	exec := n >= 2 && string(head[:2]) == "#!" || n == 4 && string(head[:]) == "\x7fELF"
	s.execMu.Lock()
	if s.exec == nil {
		s.exec = make(map[string]execEntry)
	}
	if len(s.exec) >= maxExecEntries {
		target := maxExecEntries / 2
		for k := range s.exec {
			delete(s.exec, k)
			if len(s.exec) <= target {
				break
			}
		}
	}
	s.exec[name] = execEntry{fi.Size(), fi.ModTime(), exec}
	s.execMu.Unlock()
	return exec
}

func (s *server) invalidateExec(name string) {
	s.execMu.Lock()
	delete(s.exec, name)
	s.execMu.Unlock()
}

func (s *server) invalidateExecTree(prefix string) {
	p := prefix + "/"
	s.execMu.Lock()
	for k := range s.exec {
		if k == prefix || strings.HasPrefix(k, p) {
			delete(s.exec, k)
		}
	}
	s.execMu.Unlock()
}
