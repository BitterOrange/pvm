package workspace

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

const (
	defaultPreflightMaxEntries = 5000
	maxPreflightHits           = 8
	suggestIDBaseMax           = 58
	maxWorkspaceIDLen          = 63
)

var vcsDirNames = map[string]bool{
	".git": true,
	".hg":  true,
	".jj":  true,
	".sl":  true,
}

var errScanLimit = errors.New("preflight scan entry limit reached")

// Match describes a workspace whose HostPath contains a queried host directory.
type Match struct {
	Workspace       *Workspace
	RelPath         string
	GuestTargetPath string
	Exact           bool
}

// FolderPreflight summarizes host-folder eligibility and credential exposure
// before creating a workspace.
type FolderPreflight struct {
	ResolvedPath        string
	Exists              bool
	IsDir               bool
	BlockedReason       string
	MountCredentialHits []string
	SyncCredentialHits  []string
	ScanTruncated       bool
}

// RelInsideHostPath reports whether targetDir is equal to or strictly inside
// hostRoot, returning the slash-separated relative path preserving targetDir's
// spelling. Lexical matching runs first (exact case, then case-folded when the
// filesystem folds names), falling back to symlink resolution on both paths.
func RelInsideHostPath(hostRoot, targetDir string) (rel string, ok bool) {
	if hostRoot == "" || targetDir == "" {
		return "", false
	}
	root := absClean(hostRoot)
	target := absClean(targetDir)
	if r, ok := relInsideFold(root, target, false); ok {
		return r, true
	}
	if folds(root) {
		if r, ok := relInsideFold(root, target, true); ok {
			return r, true
		}
	}
	realRoot, err1 := filepath.EvalSymlinks(root)
	realTarget, err2 := filepath.EvalSymlinks(target)
	if err1 != nil || err2 != nil {
		return "", false
	}
	if r, ok := relInsideFold(realRoot, realTarget, false); ok {
		return r, true
	}
	if folds(realRoot) {
		if r, ok := relInsideFold(realRoot, realTarget, true); ok {
			return r, true
		}
	}
	return "", false
}

func absClean(p string) string {
	if !filepath.IsAbs(p) {
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
	}
	return filepath.Clean(p)
}

func relInsideFold(root, target string, fold bool) (string, bool) {
	root = filepath.Clean(root)
	target = filepath.Clean(target)
	if root == target || (fold && strings.EqualFold(root, target)) {
		return "", true
	}
	if len(target) <= len(root) {
		return "", false
	}
	prefix := target[:len(root)]
	if fold {
		if !strings.EqualFold(prefix, root) {
			return "", false
		}
	} else if prefix != root {
		return "", false
	}
	if strings.HasSuffix(root, string(filepath.Separator)) {
		return filepath.ToSlash(target[len(root):]), true
	}
	if target[len(root)] != filepath.Separator {
		return "", false
	}
	return filepath.ToSlash(target[len(root)+1:]), true
}

// FindByHostDir returns every workspace whose HostPath contains hostDir.
// Exact matches come first, then shallower relative paths (innermost
// HostPath), then workspace ID ascending. Always returns a non-nil slice.
func FindByHostDir(all []*Workspace, hostDir string) []Match {
	out := []Match{}
	if hostDir == "" {
		return out
	}
	for _, ws := range all {
		if ws == nil || ws.HostPath == "" {
			continue
		}
		rel, ok := RelInsideHostPath(ws.HostPath, hostDir)
		if !ok {
			continue
		}
		gt := ""
		if ws.GuestPath != "" {
			if rel == "" {
				gt = ws.GuestPath
			} else {
				gt = path.Join(ws.GuestPath, rel)
			}
		}
		out = append(out, Match{
			Workspace:       ws,
			RelPath:         rel,
			GuestTargetPath: gt,
			Exact:           rel == "",
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Exact != out[j].Exact {
			return out[i].Exact
		}
		di := relDepth(out[i].RelPath)
		dj := relDepth(out[j].RelPath)
		if di != dj {
			return di < dj
		}
		return out[i].Workspace.ID < out[j].Workspace.ID
	})
	return out
}

func relDepth(rel string) int {
	if rel == "" {
		return 0
	}
	return strings.Count(rel, "/") + 1
}

// SuggestID derives a valid, unused workspace ID from a host directory path.
func SuggestID(dir string, taken []string) string {
	cleaned := cleanForBase(dir)
	name := filepath.Base(cleaned)
	if name == "" || name == "." || name == "/" || name == `\` || name == filepath.VolumeName(cleaned) {
		name = "workspace"
	}
	var b strings.Builder
	prevDash := false
	for _, r := range name {
		switch {
		case r >= 'A' && r <= 'Z':
			b.WriteRune(r + ('a' - 'A'))
			prevDash = false
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			prevDash = false
		case r == '-':
			if b.Len() > 0 && !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
		default:
			if b.Len() > 0 && !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
		}
	}
	base := strings.Trim(b.String(), "-")
	if len(base) > suggestIDBaseMax {
		base = strings.TrimRight(base[:suggestIDBaseMax], "-")
	}
	if base == "" {
		base = "workspace"
	}
	used := make(map[string]bool, len(taken))
	for _, id := range taken {
		used[id] = true
	}
	if !used[base] {
		return base
	}
	for n := 2; ; n++ {
		suffix := fmt.Sprintf("-%d", n)
		stem := base
		if len(stem)+len(suffix) > maxWorkspaceIDLen {
			stem = strings.TrimRight(stem[:maxWorkspaceIDLen-len(suffix)], "-")
			if stem == "" {
				stem = "w"
			}
		}
		cand := stem + suffix
		if !used[cand] {
			return cand
		}
	}
}

func cleanForBase(dir string) string {
	trimmed := strings.TrimRight(dir, `/\`)
	for strings.HasSuffix(trimmed, "/.") || strings.HasSuffix(trimmed, `\.`) {
		trimmed = strings.TrimRight(trimmed[:len(trimmed)-2], `/\`)
	}
	if trimmed == "" {
		return filepath.Clean(dir)
	}
	return filepath.Clean(trimmed)
}

// PreflightFolder inspects dir using the same blocking rules as
// CheckUploadSource and scans for credential entries for both mount (all
// files) and sync (respecting .gitignore/.pvmignore) modes.
func PreflightFolder(dir string, homes []string, pvmHome string, maxEntries int) FolderPreflight {
	res := FolderPreflight{
		MountCredentialHits: []string{},
		SyncCredentialHits:  []string{},
	}
	if maxEntries <= 0 {
		maxEntries = defaultPreflightMaxEntries
	}
	abs := absClean(dir)
	res.ResolvedPath = abs
	fi, err := os.Stat(abs)
	if err != nil {
		return res
	}
	res.Exists = true
	res.IsDir = fi.IsDir()
	if !fi.IsDir() {
		return res
	}
	resolved := abs
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		resolved = real
	}
	res.ResolvedPath = resolved

	if filepath.Dir(resolved) == resolved || inWSL() && wslDriveRoot.MatchString(resolved) {
		res.BlockedReason = "it is a file system root"
		return res
	}
	for _, home := range homes {
		h := resolve(home)
		if samePath(resolved, h) {
			res.BlockedReason = "it is your home directory"
			return res
		}
		if within(h, resolved) {
			res.BlockedReason = "it contains your home directory"
			return res
		}
	}
	if pvmHome != "" {
		p := resolve(pvmHome)
		if within(resolved, p) {
			res.BlockedReason = "it is inside pvm's data directory " + p
			return res
		}
		if within(p, resolved) {
			res.BlockedReason = "it contains pvm's data directory " + p
			return res
		}
	}
	fold := folds(resolved)
	baseName := filepath.Base(resolved)
	if isCredentialName(baseName, fold) || isCredentialPath(filepath.ToSlash(resolved), fold) {
		res.BlockedReason = "it is a credential directory"
		return res
	}

	ig, _ := LoadMatcher(resolved)
	mountSeen := map[string]bool{}
	syncSeen := map[string]bool{}
	recordHit := func(rel string, isDir bool) {
		if !mountSeen[rel] && len(res.MountCredentialHits) < maxPreflightHits {
			mountSeen[rel] = true
			res.MountCredentialHits = append(res.MountCredentialHits, rel)
		}
		if (ig == nil || !ig.Excluded(rel, isDir)) && !syncSeen[rel] && len(res.SyncCredentialHits) < maxPreflightHits {
			syncSeen[rel] = true
			res.SyncCredentialHits = append(res.SyncCredentialHits, rel)
		}
	}

	isCred := func(name, rel string) bool {
		return isCredentialName(name, fold) ||
			isCredentialPath(rel, fold) ||
			isCredentialPath(filepath.ToSlash(filepath.Join(baseName, rel)), fold)
	}

	topCredDirs := map[string]bool{}
	if ents, err := os.ReadDir(resolved); err == nil {
		for _, d := range ents {
			name := d.Name()
			isDir := d.IsDir()
			if isCred(name, name) {
				recordHit(name, isDir)
				if isDir {
					topCredDirs[name] = true
				}
			}
		}
	}

	visited := 0
	err = filepath.WalkDir(resolved, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if p == resolved {
			return nil
		}
		rel, err := filepath.Rel(resolved, p)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if vcsDirNames[d.Name()] || topCredDirs[rel] {
				return filepath.SkipDir
			}
		}
		visited++
		if visited > maxEntries {
			res.ScanTruncated = true
			return errScanLimit
		}
		if isCred(d.Name(), rel) {
			recordHit(rel, d.IsDir())
			if d.IsDir() {
				return filepath.SkipDir
			}
		}
		return nil
	})
	if err != nil && !errors.Is(err, errScanLimit) {
		return res
	}
	return res
}
