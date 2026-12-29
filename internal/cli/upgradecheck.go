package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/huangzheng2016/pvm/internal/buildinfo"
	"github.com/huangzheng2016/pvm/internal/config"
	"github.com/huangzheng2016/pvm/internal/fsutil"
	"github.com/huangzheng2016/pvm/internal/paths"
)

// ReleaseInfo caches the latest release metadata and bilingual release notes
// in version-check.json while keeping checked_at and latest backward-compatible.
type ReleaseInfo struct {
	CheckedAt   time.Time `json:"checked_at"`
	Latest      string    `json:"latest"`
	PublishedAt string    `json:"published_at,omitempty"`
	ReleaseURL  string    `json:"release_url,omitempty"`
	NotesEN     string    `json:"notes_en,omitempty"`
	NotesZH     string    `json:"notes_zh,omitempty"`
}

var (
	releaseAPIBase = "https://api.github.com/repos/" + upgradeRepo + "/releases"
	rawContentBase = "https://raw.githubusercontent.com/" + upgradeRepo
)

// Update checks must not delay or disrupt routine commands.
func MaybeNotifyUpgrade() {
	if os.Getenv("PVM_NO_UPDATE_CHECK") == "1" || buildinfo.Version == "dev" {
		return
	}
	p, err := paths.Default()
	if err != nil {
		return
	}
	cfg, err := config.Load(p.ConfigFile())
	if err != nil || (os.Getenv("PVM_UPDATE_CHECK") != "1" && !cfg.UpdateCheck) {
		return
	}
	cacheFile := filepath.Join(p.Run, "version-check.json")
	cache := refreshUpgradeCheck(cacheFile, time.Now(), func() (string, error) { return latestReleaseTag(&http.Client{Timeout: 3 * time.Second}) })
	if cache.Latest != "" && versionNewer(cache.Latest, buildinfo.Version) {
		fmt.Fprintf(os.Stderr, "pvm %s is available (current %s); run `pvm upgrade` to update\n", cache.Latest, buildinfo.Version)
	}
}

func refreshUpgradeCheck(cacheFile string, now time.Time, fetch func() (string, error)) ReleaseInfo {
	var cache ReleaseInfo
	if data, err := os.ReadFile(cacheFile); err == nil {
		_ = json.Unmarshal(data, &cache)
	}
	if now.Sub(cache.CheckedAt) > 24*time.Hour {
		latest, err := fetch()
		cache.CheckedAt = now
		if err == nil {
			if cache.Latest != latest {
				cache.PublishedAt = ""
				cache.ReleaseURL = ""
				cache.NotesEN = ""
				cache.NotesZH = ""
			}
			cache.Latest = latest
		}
		if data, err := json.Marshal(cache); err == nil {
			_ = os.MkdirAll(filepath.Dir(cacheFile), 0o700)
			_ = fsutil.AtomicWrite(cacheFile, data, 0o600)
		}
	}
	return cache
}

// stripReleaseNotesHeader normalizes line endings and removes the leading
// language-switcher line when present (e.g. "English | [简体中文](...)").
func stripReleaseNotesHeader(md string) string {
	s := strings.ReplaceAll(md, "\r\n", "\n")
	s = strings.TrimLeft(s, " \t\n")
	first, rest, hasNL := strings.Cut(s, "\n")
	if strings.Contains(first, "English") && strings.Contains(first, "简体中文") && strings.Contains(first, "|") {
		if !hasNL {
			return ""
		}
		s = strings.TrimLeft(rest, "\n")
	}
	return strings.TrimSpace(s)
}

func fetchReleaseNotesZH(ctx context.Context, client *http.Client, tag, body string) string {
	if client == nil {
		client = http.DefaultClient
	}
	subCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	urls := []string{
		rawContentBase + "/" + tag + "/docs/release-notes/" + tag + ".zh-CN.md",
	}
	if strings.Contains(body, ".zh-CN.md") {
		urls = append(urls, rawContentBase+"/master/docs/release-notes/"+tag+".zh-CN.md")
	}
	for _, u := range urls {
		req, err := http.NewRequestWithContext(subCtx, http.MethodGet, u, nil)
		if err != nil {
			continue
		}
		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			continue
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
		resp.Body.Close()
		if err == nil && len(data) > 0 {
			return stripReleaseNotesHeader(string(data))
		}
	}
	return ""
}

func fetchReleaseByURL(ctx context.Context, client *http.Client, apiURL string) (ReleaseInfo, error) {
	if client == nil {
		client = http.DefaultClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return ReleaseInfo{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := client.Do(req)
	if err != nil {
		return ReleaseInfo{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ReleaseInfo{}, fmt.Errorf("github api: %s", resp.Status)
	}
	var rel ghRelease
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return ReleaseInfo{}, err
	}
	if !releaseTagPattern.MatchString(rel.TagName) {
		return ReleaseInfo{}, fmt.Errorf("invalid tag_name in release")
	}
	releaseURL := rel.HTMLURL
	if releaseURL == "" {
		releaseURL = "https://github.com/" + upgradeRepo + "/releases/tag/" + rel.TagName
	}
	return ReleaseInfo{
		CheckedAt:   time.Now(),
		Latest:      rel.TagName,
		PublishedAt: rel.PublishedAt,
		ReleaseURL:  releaseURL,
		NotesEN:     stripReleaseNotesHeader(rel.Body),
		NotesZH:     fetchReleaseNotesZH(ctx, client, rel.TagName, rel.Body),
	}, nil
}

// A release outranks a pre-release with the same numeric version.
func versionNewer(a, b string) bool {
	at, apre := parseVersion(a)
	bt, bpre := parseVersion(b)
	if at != bt {
		return at > bt
	}
	return bpre && !apre
}

func parseVersion(v string) (int, bool) {
	v = strings.TrimPrefix(v, "v")
	pre := false
	if i := strings.IndexByte(v, '-'); i >= 0 {
		pre = true
		v = v[:i]
	}
	var n int
	for _, part := range strings.Split(v, ".") {
		num, err := strconv.Atoi(part)
		if err != nil {
			return 0, false
		}
		n = n*1000 + num
	}
	return n, pre
}

func saveReleaseInfoCache(p *paths.Paths, info ReleaseInfo) {
	if p == nil || info.Latest == "" {
		return
	}
	if info.CheckedAt.IsZero() {
		info.CheckedAt = time.Now()
	}
	cacheFile := filepath.Join(p.Run, "version-check.json")
	if data, err := json.Marshal(info); err == nil {
		_ = os.MkdirAll(filepath.Dir(cacheFile), 0o700)
		_ = fsutil.AtomicWrite(cacheFile, data, 0o600)
	}
}

// saveUpgradeCheckCache records the latest release tag discovered by an
// explicit `pvm upgrade --check` so Desktop can read it without another query.
func saveUpgradeCheckCache(p *paths.Paths, latest string) {
	saveReleaseInfoCache(p, ReleaseInfo{CheckedAt: time.Now(), Latest: latest})
}

// CachedReleaseInfo returns the raw cached release metadata from
// version-check.json without fetching.
func CachedReleaseInfo(p *paths.Paths) (ReleaseInfo, bool) {
	if p == nil {
		return ReleaseInfo{}, false
	}
	var cache ReleaseInfo
	data, err := os.ReadFile(filepath.Join(p.Run, "version-check.json"))
	if err != nil || json.Unmarshal(data, &cache) != nil || cache.Latest == "" {
		return ReleaseInfo{}, false
	}
	return cache, true
}

// CachedUpgrade returns the release the last update check found when it
// is newer than this pvm, or "". It never fetches.
func CachedUpgrade(p *paths.Paths) string {
	cache, ok := CachedReleaseInfo(p)
	if !ok || buildinfo.Version == "dev" {
		return ""
	}
	if versionNewer(cache.Latest, buildinfo.Version) {
		return cache.Latest
	}
	return ""
}

// CheckDesktopRelease returns cached release metadata if it is fresh (within
// 24h) and already contains release notes when a newer release exists;
// otherwise it fetches the latest release and updates version-check.json.
func CheckDesktopRelease(ctx context.Context, p *paths.Paths, force bool) (ReleaseInfo, error) {
	var cache ReleaseInfo
	hasCache := false
	if p != nil {
		cache, hasCache = CachedReleaseInfo(p)
	}
	now := time.Now()
	needsNotes := hasCache && versionNewer(cache.Latest, buildinfo.Version) && cache.NotesEN == "" && cache.NotesZH == ""
	if !force && hasCache && now.Sub(cache.CheckedAt) <= 24*time.Hour && !needsNotes {
		return cache, nil
	}
	client, closeClient := upgradeHTTPClient(ctx, p, 15*time.Second)
	defer closeClient()
	info, err := fetchReleaseByURL(ctx, client, releaseAPIBase+"/latest")
	if err != nil {
		if hasCache {
			cache.CheckedAt = now
			saveReleaseInfoCache(p, cache)
		}
		return ReleaseInfo{}, err
	}
	info.CheckedAt = now
	if p != nil {
		saveReleaseInfoCache(p, info)
	}
	return info, nil
}

// EnsureReleaseNotes returns cached bilingual release notes for tag when
// available, otherwise fetches them from the release tag API and updates the
// cache when it matches the cached or empty latest tag.
func EnsureReleaseNotes(ctx context.Context, p *paths.Paths, tag string) (ReleaseInfo, error) {
	if !releaseTagPattern.MatchString(tag) {
		return ReleaseInfo{}, fmt.Errorf("invalid release tag %q", tag)
	}
	var cache ReleaseInfo
	if p != nil {
		cache, _ = CachedReleaseInfo(p)
		if cache.Latest == tag && (cache.NotesEN != "" || cache.NotesZH != "") {
			return cache, nil
		}
	}
	client, closeClient := upgradeHTTPClient(ctx, p, 15*time.Second)
	defer closeClient()
	info, err := fetchReleaseByURL(ctx, client, releaseAPIBase+"/tags/"+tag)
	if err != nil {
		return ReleaseInfo{}, err
	}
	if p != nil && (cache.Latest == tag || cache.Latest == "") {
		if !cache.CheckedAt.IsZero() {
			info.CheckedAt = cache.CheckedAt
		}
		saveReleaseInfoCache(p, info)
	}
	return info, nil
}
