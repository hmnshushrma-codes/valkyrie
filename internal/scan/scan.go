// Package scan walks a source folder and builds the plan: what to copy, where
// to, and what to skip and why. Scanning is read-only. It opens files only
// for reading, never follows symlinks, and only lists the destination.
package scan

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gabriel-vasile/mimetype"

	"github.com/hmnshushrma-codes/valkyrie/internal/pathsafe"
	"github.com/hmnshushrma-codes/valkyrie/internal/plan"
	"github.com/hmnshushrma-codes/valkyrie/internal/rules"
	"github.com/hmnshushrma-codes/valkyrie/internal/scan/meta"
)

// Date sources recorded for each file.
const (
	DateEXIF     = "EXIF"
	DateVideo    = "video metadata"
	DateModified = "modified time"
	DateDocument = "document metadata"
)

// History looks up earlier copies of a file by content. Muninn implements it.
type History interface {
	// CopiedTo returns destination paths a file with this SHA-256 was copied to before.
	CopiedTo(hash string) []string
}

// Options configure a scan.
type Options struct {
	Source  string
	Dest    string
	Config  rules.Config
	History History // optional
	// Progress, if set, is called as files are read: done of total files,
	// bytesDone of bytesTotal, and the file being read.
	Progress func(done, total int, bytesDone, bytesTotal int64, current string)
}

// Item is one planned row with the details behind it.
type Item struct {
	plan.Entry
	Category   string    // empty for skipped rows
	DateSource string    // empty for skipped rows
	Date       time.Time // the date used for the folder
	// GroupLeader is the source of the video this row travels with, for
	// sidecars; empty otherwise.
	GroupLeader string
	// DupOf is the source of the copy kept instead of this skipped duplicate.
	DupOf string
}

// Result is the outcome of a scan.
type Result struct {
	Roots     pathsafe.Roots
	Items     []Item
	CopyCount int
	CopyBytes int64
	SkipCount int
}

// Entries returns the manifest rows.
func (r *Result) Entries() []plan.Entry {
	out := make([]plan.Entry, len(r.Items))
	for i, it := range r.Items {
		out[i] = it.Entry
	}
	return out
}

type file struct {
	abs   string
	rel   string // relative to the source root, slash-separated
	name  string
	size  int64
	mtime time.Time
	hash  string
}

type bundle struct {
	abs     string
	name    string
	mtime   time.Time
	files   []*file
	problem string
}

type scanner struct {
	ctx     context.Context
	opt     Options
	roots   pathsafe.Roots
	files   []*file
	bundles []*bundle
	items   []Item
	dupOf   map[*file]*file   // a group leader whose content another file keeps
	keptWhy map[*file]string  // why a duplicate video was kept anyway
	groupOf map[string]string // sidecar source -> video source
	dupPath map[string]string // skipped duplicate source -> kept source
	place   *placer
}

// Run scans the source and plans the copy.
func Run(ctx context.Context, opt Options) (*Result, error) {
	if err := opt.Config.Validate(); err != nil {
		return nil, fmt.Errorf("rules: %w", err)
	}
	roots, err := pathsafe.CheckRoots(opt.Source, opt.Dest)
	if err != nil {
		return nil, err
	}
	s := &scanner{
		ctx:     ctx,
		opt:     opt,
		roots:   roots,
		dupOf:   make(map[*file]*file),
		keptWhy: make(map[*file]string),
		groupOf: make(map[string]string),
		dupPath: make(map[string]string),
		place:   newPlacer(roots.Dest),
	}
	if err := s.walk(); err != nil {
		return nil, err
	}
	if err := s.hashAll(); err != nil {
		return nil, err
	}
	if err := s.planFiles(); err != nil {
		return nil, err
	}
	s.planBundles()
	sort.SliceStable(s.items, func(i, j int) bool { return s.items[i].Source < s.items[j].Source })
	for i := range s.items {
		it := &s.items[i]
		it.GroupLeader = s.groupOf[it.Source]
		if it.Action == plan.ActionSkip {
			it.DupOf = s.dupPath[it.Source]
		}
	}
	res := &Result{Roots: roots, Items: s.items}
	for _, it := range s.items {
		if it.Action == plan.ActionCopy {
			res.CopyCount++
			res.CopyBytes += it.Size
		} else {
			res.SkipCount++
		}
	}
	return res, nil
}

func (s *scanner) skip(abs string, size int64, hash, reason string) {
	s.items = append(s.items, Item{Entry: plan.Entry{
		Source: abs, Size: size, Hash: hash,
		Action: plan.ActionSkip, Status: plan.StatusSkipped, Reason: reason,
	}})
}

// Names the walk leaves alone.
var junkFiles = map[string]bool{".ds_store": true, "thumbs.db": true, "desktop.ini": true, ".localized": true}
var systemDirs = map[string]bool{
	".spotlight-v100": true, ".trashes": true, ".fseventsd": true, ".temporaryitems": true,
	"$recycle.bin": true, "system volume information": true, ".trash": true,
}

func bundleKind(name string) string {
	l := strings.ToLower(name)
	switch {
	case strings.HasSuffix(l, ".app") && len(l) > 4:
		return ".app"
	case strings.HasSuffix(l, ".photoslibrary") && len(l) > 14:
		return ".photoslibrary"
	case l == ".git":
		return ".git"
	case l == "node_modules":
		return "node_modules"
	}
	return ""
}

func (s *scanner) walk() error {
	root := s.roots.Source
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if cerr := s.ctx.Err(); cerr != nil {
			return cerr
		}
		if err != nil {
			if p == root {
				return err
			}
			s.skip(p, 0, "", "cannot read: "+errText(err))
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if p == root {
			return nil
		}
		name := d.Name()
		typ := d.Type()
		switch {
		case typ&fs.ModeSymlink != 0:
			s.skip(p, 0, "", "symbolic link, not followed")
		case d.IsDir():
			if systemDirs[strings.ToLower(name)] {
				s.skip(p, 0, "", "system folder")
				return fs.SkipDir
			}
			if kind := bundleKind(name); kind != "" {
				s.addBundle(p, name, kind)
				return fs.SkipDir
			}
		case !typ.IsRegular():
			s.skip(p, 0, "", "not a regular file")
		case junkFiles[strings.ToLower(name)] || strings.HasPrefix(name, "._"):
			s.skip(p, 0, "", "system file")
		case strings.HasPrefix(name, ".valkyrie-tmp-"):
			s.skip(p, 0, "", "unfinished Valkyrie temporary file")
		default:
			info, err := d.Info()
			if err != nil {
				s.skip(p, 0, "", "cannot read: "+errText(err))
				return nil
			}
			s.files = append(s.files, s.newFile(p, info))
		}
		return nil
	})
}

func (s *scanner) newFile(p string, info fs.FileInfo) *file {
	rel, _ := filepath.Rel(s.roots.Source, p)
	return &file{abs: p, rel: filepath.ToSlash(rel), name: info.Name(), size: info.Size(), mtime: info.ModTime()}
}

func (s *scanner) addBundle(p, name, kind string) {
	if s.opt.Config.Bundles == rules.BundlesSkip {
		s.skip(p, 0, "", fmt.Sprintf("%s folder is kept whole; skipped (bundles: skip)", kind))
		return
	}
	b := &bundle{abs: p, name: name}
	if info, err := os.Lstat(p); err == nil {
		b.mtime = info.ModTime()
	}
	err := filepath.WalkDir(p, func(q string, d fs.DirEntry, err error) error {
		if cerr := s.ctx.Err(); cerr != nil {
			return cerr
		}
		if err != nil {
			b.problem = "cannot read " + q + ": " + errText(err)
			return fs.SkipAll
		}
		typ := d.Type()
		switch {
		case typ&fs.ModeSymlink != 0:
			b.problem = "it contains a symbolic link, which Valkyrie does not follow"
			return fs.SkipAll
		case d.IsDir():
			return nil
		case !typ.IsRegular():
			b.problem = "it contains a special file"
			return fs.SkipAll
		}
		info, err := d.Info()
		if err != nil {
			b.problem = "cannot read " + q + ": " + errText(err)
			return fs.SkipAll
		}
		b.files = append(b.files, s.newFile(q, info))
		return nil
	})
	if err != nil && s.ctx.Err() != nil {
		return
	}
	s.bundles = append(s.bundles, b)
}

func (s *scanner) hashAll() error {
	sort.Slice(s.files, func(i, j int) bool { return s.files[i].rel < s.files[j].rel })
	total, done := len(s.files), 0
	var bytesTotal, bytesDone int64
	for _, f := range s.files {
		bytesTotal += f.size
	}
	for _, b := range s.bundles {
		if b.problem == "" {
			total += len(b.files)
			for _, f := range b.files {
				bytesTotal += f.size
			}
		}
	}
	report := func(f *file) {
		if s.opt.Progress != nil {
			s.opt.Progress(done, total, bytesDone, bytesTotal, f.abs)
		}
		done++
		bytesDone += f.size
	}
	defer func() {
		if s.opt.Progress != nil {
			s.opt.Progress(done, total, bytesDone, bytesTotal, "")
		}
	}()
	kept := s.files[:0]
	for _, f := range s.files {
		report(f)
		h, err := hashFile(s.ctx, f.abs)
		if err != nil {
			if s.ctx.Err() != nil {
				return s.ctx.Err()
			}
			s.skip(f.abs, f.size, "", "cannot read: "+errText(err))
			continue
		}
		f.hash = h
		kept = append(kept, f)
	}
	s.files = kept
	for _, b := range s.bundles {
		if b.problem != "" {
			continue
		}
		for _, f := range b.files {
			report(f)
			h, err := hashFile(s.ctx, f.abs)
			if err != nil {
				if s.ctx.Err() != nil {
					return s.ctx.Err()
				}
				b.problem = "cannot read " + f.abs + ": " + errText(err)
				break
			}
			f.hash = h
		}
	}
	return nil
}

// hashFile returns the SHA-256 of a file, opened read-only.
func hashFile(ctx context.Context, p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, 1<<20)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, err := f.Read(buf)
		h.Write(buf[:n])
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// HashFile is exported for packages that verify copies.
func HashFile(ctx context.Context, p string) (string, error) { return hashFile(ctx, p) }

func errText(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}

// captureDate picks the date used for a file's folder and says where it came from.
func (s *scanner) captureDate(f *file) (time.Time, string) {
	ext := rules.Ext(f.name)
	var read func(io.ReaderAt, int64) (time.Time, error)
	video, doc := false, false
	switch ext {
	case "jpg", "jpeg", "jpe", "jfif":
		read = meta.ExifJPEG
	case "heic", "heif", "avif":
		read = meta.ExifHEIC
	case "tif", "tiff", "dng", "cr2", "nef", "nrw", "arw", "srf", "sr2", "orf", "rw2", "pef", "srw",
		"3fr", "erf", "kdc", "dcr", "mos", "iiq", "rwl":
		read = meta.ExifTIFF // these raw formats are TIFF inside
	case "png":
		read = meta.ExifPNG
	case "mp4", "mov", "m4v", "3gp", "3g2", "insv":
		read, video = meta.VideoCreationTime, true
	case "pdf":
		read, doc = meta.PDFCreated, true
	case "docx", "xlsx", "xlsm", "pptx", "odt", "ods", "odp":
		read, doc = meta.OfficeCreated, true
	}
	if read != nil {
		if fh, err := os.Open(f.abs); err == nil {
			t, err := read(fh, f.size)
			fh.Close()
			if err == nil {
				if doc {
					return t.In(time.Local), DateDocument
				}
				if !video {
					return t, DateEXIF
				}
				if s.opt.Config.VideoTime == rules.VideoTimeLocal {
					u := t.UTC()
					return time.Date(u.Year(), u.Month(), u.Day(), u.Hour(), u.Minute(), u.Second(), 0, time.Local), DateVideo
				}
				return t.In(time.Local), DateVideo
			}
		}
	}
	return f.mtime.In(time.Local), DateModified
}

func (s *scanner) folder(category string, t time.Time) string {
	return strings.NewReplacer(
		"{category}", category,
		"{year}", fmt.Sprintf("%04d", t.Year()),
		"{month}", fmt.Sprintf("%02d", int(t.Month())),
	).Replace(s.opt.Config.Pattern)
}

func isSidecarExt(ext string) bool { return ext == "lrf" || ext == "srt" }

// splitName splits a name into stem and extension (with its dot).
// Names starting with a dot and no other dot have no extension.
func splitName(name string) (string, string) {
	i := strings.LastIndexByte(name, '.')
	if i <= 0 {
		return name, ""
	}
	return name[:i], name[i:]
}

func parentRel(rel string) string {
	if i := strings.LastIndexByte(rel, '/'); i >= 0 {
		return rel[:i]
	}
	return ""
}

type classified struct {
	category string
	why      string
}

func (s *scanner) classify(f *file) classified {
	if i := s.opt.Config.MatchUser(f.name); i >= 0 {
		r := s.opt.Config.Rules[i]
		label := r.Label
		if label == "" {
			label = fmt.Sprintf("rule %d", i+1)
		}
		return classified{r.Category, fmt.Sprintf("%s by %s (%s)", r.Category, label, r.Describe())}
	}
	ext := rules.Ext(f.name)
	if rules.IsBuiltinExt(ext) {
		c := rules.CategoryForExt(ext)
		return classified{c, c + " by file type"}
	}
	// No known extension: look at the first bytes (read-only, at most 3 KiB).
	if c := sniffCategory(f.abs); c != "" {
		return classified{c, c + " by file content"}
	}
	return classified{rules.Others, rules.Others + " by file type"}
}

// sniffCategory detects a file's type from its content, for files whose
// name doesn't say. Any error just means "unknown".
func sniffCategory(path string) string {
	fh, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer fh.Close()
	mt, err := mimetype.DetectReader(fh)
	if err != nil {
		return ""
	}
	// Most specific first: a .docx is also a zip.
	for m := mt; m != nil; m = m.Parent() {
		if c := rules.CategoryForMIME(m.String()); c != "" {
			return c
		}
	}
	return ""
}

func (s *scanner) planFiles() error {
	// Index videos by folder and stem, for sidecar pairing.
	videos := make(map[string]*file)
	key := func(f *file) string {
		stem, _ := splitName(f.name)
		return pathsafe.NameKey(parentRel(f.rel)) + "/" + pathsafe.NameKey(stem)
	}
	for _, f := range s.files {
		if rules.IsVideoExt(rules.Ext(f.name)) {
			if _, taken := videos[key(f)]; !taken {
				videos[key(f)] = f
			}
		}
	}
	sidecars := make(map[*file][]*file)
	paired := make(map[*file]bool)
	defer func() {
		for v, scs := range sidecars {
			for _, sc := range scs {
				s.groupOf[sc.abs] = v.abs
			}
		}
		for f, k := range s.dupOf {
			s.dupPath[f.abs] = k.abs
		}
	}()
	for _, f := range s.files {
		if !isSidecarExt(rules.Ext(f.name)) || s.opt.Config.MatchUser(f.name) >= 0 {
			continue
		}
		if v, ok := videos[key(f)]; ok {
			sidecars[v] = append(sidecars[v], f)
			paired[f] = true
		}
	}
	var leaders []*file
	for _, f := range s.files {
		if !paired[f] {
			leaders = append(leaders, f)
		}
	}
	s.chooseKeepers(leaders, sidecars)
	for _, f := range leaders {
		if err := s.ctx.Err(); err != nil {
			return err
		}
		s.planGroup(f, sidecars[f])
	}
	return nil
}

// keepsBefore orders copies of the same content: the shortest name wins,
// then the shallowest folder, then plain sort order.
func keepsBefore(a, b *file) bool {
	la, lb := utf8.RuneCountInString(a.name), utf8.RuneCountInString(b.name)
	if la != lb {
		return la < lb
	}
	da, db := strings.Count(a.rel, "/"), strings.Count(b.rel, "/")
	if da != db {
		return da < db
	}
	return a.rel < b.rel
}

// chooseKeepers decides which copy of duplicated content is kept. A video and
// the sidecars that travel with it are one group, kept or skipped whole.
//
// Among groups whose videos are identical, the one with the most sidecars is
// kept (then shortest name, shallowest folder, sort order). Another group is
// skipped only if every sidecar it carries has the same content as a sidecar
// already kept; otherwise it is kept too, so no unique sidecar is lost.
//
// A lone file with the same content as a kept sidecar is skipped, because
// that sidecar travels with its video.
func (s *scanner) chooseKeepers(leaders []*file, sidecars map[*file][]*file) {
	travelling := func(v *file) []*file {
		var out []*file
		for _, sc := range sidecars[v] {
			if rules.Ext(sc.name) == "lrf" && s.opt.Config.LRF == rules.LRFLeave {
				continue
			}
			out = append(out, sc)
		}
		return out
	}
	byHash := make(map[string][]*file)
	for _, f := range leaders {
		byHash[f.hash] = append(byHash[f.hash], f)
	}
	var kept []*file
	for _, fs := range byHash {
		sort.SliceStable(fs, func(i, j int) bool {
			ni, nj := len(travelling(fs[i])), len(travelling(fs[j]))
			if ni != nj {
				return ni > nj
			}
			return keepsBefore(fs[i], fs[j])
		})
		first := fs[0]
		kept = append(kept, first)
		have := make(map[string]bool)
		for _, sc := range travelling(first) {
			have[sc.hash] = true
		}
		for _, g := range fs[1:] {
			var unique []string
			for _, sc := range travelling(g) {
				if !have[sc.hash] {
					unique = append(unique, sc.name)
				}
			}
			if len(unique) == 0 {
				s.dupOf[g] = first
				continue
			}
			kept = append(kept, g)
			for _, sc := range travelling(g) {
				have[sc.hash] = true
			}
			s.keptWhy[g] = fmt.Sprintf("same video as %s, kept as well because its sidecars differ (%s)",
				first.abs, strings.Join(unique, ", "))
		}
	}
	// Sidecar content kept with its video takes precedence over lone files.
	sidecarKeeper := make(map[string]*file)
	for _, k := range kept {
		for _, sc := range travelling(k) {
			if cur, ok := sidecarKeeper[sc.hash]; !ok || keepsBefore(sc, cur) {
				sidecarKeeper[sc.hash] = sc
			}
		}
	}
	for _, f := range leaders {
		if _, dup := s.dupOf[f]; dup || len(sidecars[f]) > 0 {
			continue
		}
		if sc, ok := sidecarKeeper[f.hash]; ok {
			s.dupOf[f] = sc
		}
	}
	// Point every duplicate at the copy actually kept.
	for f, k := range s.dupOf {
		for i := 0; i < 10; i++ {
			next, ok := s.dupOf[k]
			if !ok {
				break
			}
			k = next
		}
		s.dupOf[f] = k
	}
}

// planGroup plans a file and the sidecars that travel with it. Sidecars share
// the leader's date and final name, and follow its duplicate decisions.
func (s *scanner) planGroup(leader *file, sidecars []*file) {
	date, dateSrc := s.captureDate(leader)
	cls := s.classify(leader)
	dir := s.folder(cls.category, date)
	stem, ext := splitName(leader.name)
	leaderName := leader.name

	var lrfLeave, members []*file
	for _, sc := range sidecars {
		if rules.Ext(sc.name) == "lrf" && s.opt.Config.LRF == rules.LRFLeave {
			lrfLeave = append(lrfLeave, sc)
		} else {
			members = append(members, sc)
		}
	}
	for _, sc := range lrfLeave {
		s.skip(sc.abs, sc.size, sc.hash, fmt.Sprintf("preview file for %s left behind (lrf: leave)", leaderName))
	}
	sidecarDir := func(sc *file, videoDir string) string {
		if rules.Ext(sc.name) == "lrf" && s.opt.Config.LRF == rules.LRFProxies {
			return s.folder(rules.Proxies, date)
		}
		return videoDir
	}

	// 1. The same content earlier in this source.
	if keep, dup := s.dupOf[leader]; dup {
		s.skip(leader.abs, leader.size, leader.hash, "duplicate of "+keep.abs)
		for _, sc := range members {
			s.skip(sc.abs, sc.size, sc.hash, fmt.Sprintf("paired video %s is a duplicate", leaderName))
		}
		return
	}

	// 2. Already in the destination: from Muninn's history, or at the
	// planned name or one of its numbered variants.
	anchorDir, anchorStem, found, why := "", "", false, ""
	if p, ok := s.fromHistory(leader); ok {
		rel, _ := filepath.Rel(s.roots.Dest, p)
		anchorDir = filepath.ToSlash(filepath.Dir(rel))
		if anchorDir == "." {
			anchorDir = ""
		}
		anchorStem, _ = splitName(filepath.Base(p))
		found, why = true, "copied before to "+p+" (Muninn history)"
	} else if name, ok := s.place.identical(dir, stem, ext, leader); ok {
		anchorDir, anchorStem = dir, stemOf(name)
		found = true
		why = "already in destination as " + filepath.Join(s.roots.Dest, filepath.FromSlash(dir), name)
	}
	if found {
		s.skip(leader.abs, leader.size, leader.hash, why)
		for _, sc := range members {
			scDir := sidecarDir(sc, anchorDir)
			_, scExt := splitName(sc.name)
			if name, ok := s.place.identical(scDir, anchorStem, scExt, sc); ok {
				s.skip(sc.abs, sc.size, sc.hash, "already in destination as "+filepath.Join(s.roots.Dest, filepath.FromSlash(scDir), name))
				continue
			}
			s.placeAll(anchorStem, []placed{{f: sc, dir: scDir, ext: scExt}}, func(p placed, renamed bool) string {
				return fmt.Sprintf("paired with %s, which is already in the destination; date from %s", leaderName, dateSrc)
			}, date, dateSrc, cls.category)
		}
		return
	}

	// 3. Copy the leader and its sidecars together under one free name.
	group := []placed{{f: leader, dir: dir, ext: ext}}
	for _, sc := range members {
		_, scExt := splitName(sc.name)
		group = append(group, placed{f: sc, dir: sidecarDir(sc, dir), ext: scExt})
	}
	s.placeAll(stem, group, func(p placed, renamed bool) string {
		r := cls.why
		if why, ok := s.keptWhy[leader]; ok && p.f == leader {
			r += "; " + why
		}
		if p.f != leader {
			r = "paired with " + leaderName
		}
		r += "; date from " + dateSrc
		if renamed {
			r += "; renamed to avoid a name clash"
		}
		return r
	}, date, dateSrc, cls.category)
}

func stemOf(name string) string { s, _ := splitName(name); return s }

type placed struct {
	f   *file
	dir string // destination folder, relative, slash-separated
	ext string
}

// placeAll finds the first number n for which every member's name is free,
// claims those names and records the copies.
func (s *scanner) placeAll(stem string, group []placed, reason func(placed, bool) string, date time.Time, dateSrc, category string) {
	for n := 1; n <= maxVariants; n++ {
		free := true
		for _, p := range group {
			if !s.place.free(p.dir, variant(stem, p.ext, n)) {
				free = false
				break
			}
		}
		if !free {
			continue
		}
		for _, p := range group {
			name := variant(stem, p.ext, n)
			s.place.claim(p.dir, name)
			cat := category
			if p.dir != group[0].dir && rules.Ext(p.f.name) == "lrf" {
				cat = rules.Proxies
			}
			s.items = append(s.items, Item{
				Entry: plan.Entry{
					Source:      p.f.abs,
					Destination: filepath.Join(s.roots.Dest, filepath.FromSlash(p.dir), name),
					Size:        p.f.size,
					Hash:        p.f.hash,
					Action:      plan.ActionCopy,
					Status:      plan.StatusPlanned,
					Reason:      reason(p, n > 1),
				},
				Category:   cat,
				DateSource: dateSrc,
				Date:       date,
			})
		}
		return
	}
	for _, p := range group {
		s.skip(p.f.abs, p.f.size, p.f.hash, "no free name found")
	}
}

func (s *scanner) fromHistory(f *file) (string, bool) {
	if s.opt.History == nil {
		return "", false
	}
	for _, p := range s.opt.History.CopiedTo(f.hash) {
		// Only count copies inside the chosen destination, compared after
		// resolving symlinks the same way the roots were.
		r, err := pathsafe.ResolveExisting(p)
		if err != nil || !pathsafe.Within(s.roots.Dest, r) {
			continue
		}
		if s.place.matches(r, f) {
			return r, true
		}
	}
	return "", false
}

func (s *scanner) planBundles() {
	for _, b := range s.bundles {
		if b.problem != "" {
			s.skip(b.abs, 0, "", "folder is kept whole or not at all; skipped because "+b.problem)
			continue
		}
		if len(b.files) == 0 {
			s.skip(b.abs, 0, "", "empty folder")
			continue
		}
		dir := s.folder(rules.Others, b.mtime.In(time.Local))
		stem, ext := splitName(b.name)
		name := ""
		for n := 1; n <= maxVariants; n++ {
			if c := variant(stem, ext, n); s.place.free(dir, c) {
				name = c
				break
			}
		}
		if name == "" {
			s.skip(b.abs, 0, "", "no free name found")
			continue
		}
		s.place.claim(dir, name)
		reason := fmt.Sprintf("part of %s, kept whole", b.name)
		if name != b.name {
			reason += "; renamed to " + name + " to avoid a name clash"
		}
		for _, f := range b.files {
			inner, _ := filepath.Rel(b.abs, f.abs)
			s.items = append(s.items, Item{
				Entry: plan.Entry{
					Source:      f.abs,
					Destination: filepath.Join(s.roots.Dest, filepath.FromSlash(dir), name, inner),
					Size:        f.size,
					Hash:        f.hash,
					Action:      plan.ActionCopy,
					Status:      plan.StatusPlanned,
					Reason:      reason,
				},
				Category:   rules.Others,
				DateSource: DateModified,
				Date:       b.mtime,
			})
		}
	}
}
