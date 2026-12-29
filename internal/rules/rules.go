// Package rules loads and validates Valkyrie's YAML rules file and decides
// which category a file belongs to.
package rules

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Supported destination patterns.
const (
	PatternCategory          = "{category}"
	PatternCategoryYear      = "{category}/{year}"
	PatternCategoryYearMonth = "{category}/{year}/{month}"
	PatternYearMonthCategory = "{year}/{month}/{category}"
)

// LRF handling modes for the low-resolution preview files some cameras and drones write.
const (
	LRFWithVideo = "with_video"
	LRFProxies   = "proxies"
	LRFLeave     = "leave"
)

// Bundle handling modes.
const (
	BundlesSkip      = "skip"
	BundlesCopyWhole = "copy_whole"
)

// How the creation time in MP4/MOV files is interpreted.
const (
	VideoTimeUTC   = "utc"
	VideoTimeLocal = "local"
)

// Built-in category names. Each is a folder name in the destination.
const (
	Images        = "Images"
	RawPhotos     = "Raw photos"
	Videos        = "Videos"
	Audio         = "Audio"
	Documents     = "Documents"
	Spreadsheets  = "Spreadsheets"
	Presentations = "Presentations"
	Ebooks        = "eBooks"
	Archives      = "Archives"
	Installers    = "Installers"
	Code          = "Code"
	Design        = "Design"
	Fonts         = "Fonts"
	Models3D      = "3D models"
	Others        = "Others"
	Proxies       = "Proxies"
)

// Categories lists the built-in categories in the order they are shown.
var Categories = []string{Images, RawPhotos, Videos, Audio, Documents, Spreadsheets, Presentations,
	Ebooks, Archives, Installers, Code, Design, Fonts, Models3D, Others}

var builtin = func() map[string]string {
	m := map[string]string{}
	add := func(category, exts string) {
		for _, e := range strings.Fields(exts) {
			if _, dup := m[e]; dup {
				panic("extension listed twice: " + e)
			}
			m[e] = category
		}
	}
	add(Images, "jpg jpeg jpe jfif png gif webp heic heif avif bmp tif tiff svg ico jxl")
	add(RawPhotos, "dng cr2 cr3 crw nef nrw arw srf sr2 raf orf rw2 pef srw x3f 3fr iiq erf mos rwl kdc dcr mrw")
	add(Videos, "mp4 mov mkv m4v avi webm wmv flv mpg mpeg m2v mts m2ts 3gp 3g2 vob ogv insv")
	add(Audio, "mp3 wav m4a flac aac ogg oga opus wma aiff aif mid midi amr caf")
	add(Documents, "pdf doc docx odt rtf txt md markdown pages tex wpd")
	add(Spreadsheets, "xls xlsx xlsm ods csv tsv numbers")
	add(Presentations, "ppt pptx odp key")
	add(Ebooks, "epub mobi azw azw3 fb2 djvu cbz cbr")
	add(Archives, "zip rar 7z tar gz tgz bz2 tbz2 xz txz zst lz lzma cab")
	add(Installers, "dmg iso pkg exe msi msix deb rpm appimage apk")
	add(Code, "py js mjs jsx tsx go rs java kt kts c h cc cpp hpp cs rb php swift sh bash zsh ps1 bat cmd "+
		"sql html htm css scss sass less json yaml yml toml xml ipynb lua r pl dart vue svelte")
	add(Design, "psd psb ai indd sketch fig xd afdesign afphoto afpub kra xcf eps")
	add(Fonts, "ttf otf woff woff2")
	add(Models3D, "stl obj fbx blend 3mf gltf glb step stp dwg dxf usdz")
	return m
}()

// Config is the content of a rules file.
type Config struct {
	Pattern    string `yaml:"pattern"`
	LRF        string `yaml:"lrf"`
	Duplicates string `yaml:"duplicates"`
	Bundles    string `yaml:"bundles"`
	VideoTime  string `yaml:"video_time"`
	Rules      []Rule `yaml:"rules"`
}

// Rule sends matching files to a category. Every condition given must match.
type Rule struct {
	Match    Match  `yaml:"match"`
	Category string `yaml:"category"`
	// Label names a rule that did not come from the rules file, such as
	// "learned rule 3". It is never read from YAML.
	Label string `yaml:"-"`
}

// Match holds a rule's conditions.
type Match struct {
	Ext  []string `yaml:"ext"`  // extensions, without the dot, case-insensitive
	Glob string   `yaml:"glob"` // pattern for the file name, case-insensitive
}

// Default returns the built-in configuration.
func Default() Config {
	return Config{
		Pattern:    PatternCategoryYearMonth,
		LRF:        LRFWithVideo,
		Duplicates: "skip",
		Bundles:    BundlesSkip,
		VideoTime:  VideoTimeUTC,
	}
}

// LoadFile reads and validates a rules file.
func LoadFile(name string) (Config, error) {
	f, err := os.Open(name)
	if err != nil {
		return Config{}, err
	}
	defer f.Close()
	// A rules file is small; refuse anything absurd.
	data, err := io.ReadAll(io.LimitReader(f, 1<<20+1))
	if err != nil {
		return Config{}, err
	}
	if len(data) > 1<<20 {
		return Config{}, errors.New("rules file is larger than 1 MiB")
	}
	cfg, err := Parse(data)
	if err != nil {
		return Config{}, fmt.Errorf("%s: %w", name, err)
	}
	return cfg, nil
}

// LoadOrDefault reads the rules file at name. A missing file means the
// built-in defaults (found is false); an unreadable or invalid file is an error.
func LoadOrDefault(name string) (cfg Config, found bool, err error) {
	if _, err := os.Stat(name); errors.Is(err, os.ErrNotExist) {
		return Default(), false, nil
	}
	cfg, err = LoadFile(name)
	return cfg, err == nil, err
}

// Marshal writes a config as YAML that Parse reads back unchanged.
func Marshal(c Config) ([]byte, error) {
	return yaml.Marshal(c)
}

// Parse reads YAML, fills defaults for missing fields and validates the result.
func Parse(data []byte) (Config, error) {
	cfg := Default()
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
		return Config{}, err
	}
	cfg.normalize()
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (c *Config) normalize() {
	for i := range c.Rules {
		r := &c.Rules[i]
		for j, e := range r.Match.Ext {
			r.Match.Ext[j] = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(e), "."))
		}
		r.Match.Glob = strings.TrimSpace(r.Match.Glob)
		r.Category = strings.TrimSpace(r.Category)
	}
}

// Validate checks every field. Its errors name the problem plainly.
func (c Config) Validate() error {
	var errs []error
	switch c.Pattern {
	case PatternCategory, PatternCategoryYear, PatternCategoryYearMonth, PatternYearMonthCategory:
	default:
		errs = append(errs, fmt.Errorf("pattern %q is not supported; use %q, %q, %q or %q",
			c.Pattern, PatternCategory, PatternCategoryYear, PatternCategoryYearMonth, PatternYearMonthCategory))
	}
	switch c.LRF {
	case LRFWithVideo, LRFProxies, LRFLeave:
	default:
		errs = append(errs, fmt.Errorf("lrf %q is not supported; use with_video, proxies or leave", c.LRF))
	}
	if c.Duplicates != "skip" {
		errs = append(errs, fmt.Errorf("duplicates %q is not supported; v1 only supports skip", c.Duplicates))
	}
	switch c.Bundles {
	case BundlesSkip, BundlesCopyWhole:
	default:
		errs = append(errs, fmt.Errorf("bundles %q is not supported; use skip or copy_whole", c.Bundles))
	}
	switch c.VideoTime {
	case VideoTimeUTC, VideoTimeLocal:
	default:
		errs = append(errs, fmt.Errorf("video_time %q is not supported; use utc or local", c.VideoTime))
	}
	for i, r := range c.Rules {
		n := i + 1
		if len(r.Match.Ext) == 0 && r.Match.Glob == "" {
			errs = append(errs, fmt.Errorf("rule %d: match needs ext or glob", n))
		}
		for _, e := range r.Match.Ext {
			if e == "" || strings.ContainsAny(e, `/\.*?[`) {
				errs = append(errs, fmt.Errorf("rule %d: bad extension %q", n, e))
			}
		}
		if r.Match.Glob != "" {
			if strings.ContainsAny(r.Match.Glob, `/\`) {
				errs = append(errs, fmt.Errorf("rule %d: glob matches file names only and cannot contain slashes", n))
			} else if _, err := path.Match(r.Match.Glob, ""); err != nil {
				errs = append(errs, fmt.Errorf("rule %d: bad glob %q", n, r.Match.Glob))
			}
		}
		if err := ValidCategory(r.Category); err != nil {
			errs = append(errs, fmt.Errorf("rule %d: %w", n, err))
		}
	}
	return errors.Join(errs...)
}

var windowsReserved = map[string]bool{
	"con": true, "prn": true, "aux": true, "nul": true,
	"com1": true, "com2": true, "com3": true, "com4": true, "com5": true, "com6": true, "com7": true, "com8": true, "com9": true,
	"lpt1": true, "lpt2": true, "lpt3": true, "lpt4": true, "lpt5": true, "lpt6": true, "lpt7": true, "lpt8": true, "lpt9": true,
}

// ValidCategory reports whether name is safe as a single folder name on
// Linux, macOS and Windows.
func ValidCategory(name string) error {
	switch {
	case name == "":
		return errors.New("category is empty")
	case len(name) > 100:
		return fmt.Errorf("category %q is too long", name)
	case name == "." || name == "..":
		return fmt.Errorf("category %q is not a folder name", name)
	case strings.ContainsAny(name, `/\:*?"<>|`):
		return fmt.Errorf("category %q contains a character not allowed in folder names", name)
	case strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") || strings.HasPrefix(name, " "):
		return fmt.Errorf("category %q cannot start with a space or end with a space or dot", name)
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("category %q contains a control character", name)
		}
	}
	base := strings.ToLower(name)
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	if windowsReserved[base] {
		return fmt.Errorf("category %q is a reserved name on Windows", name)
	}
	return nil
}

// Ext returns the lower-case extension of a file name, without the dot.
func Ext(name string) string {
	i := strings.LastIndexByte(name, '.')
	if i <= 0 || i == len(name)-1 {
		return ""
	}
	return strings.ToLower(name[i+1:])
}

// CategoryForExt returns the built-in category for an extension, or Others.
func CategoryForExt(ext string) string {
	if c, ok := builtin[strings.ToLower(ext)]; ok {
		return c
	}
	return Others
}

// BuiltinExtensions lists the extensions with a built-in category.
func BuiltinExtensions() []string {
	out := make([]string, 0, len(builtin))
	for e := range builtin {
		out = append(out, e)
	}
	return out
}

// IsBuiltinExt reports whether ext has a built-in category.
func IsBuiltinExt(ext string) bool { _, ok := builtin[strings.ToLower(ext)]; return ok }

// IsVideoExt reports whether ext is a built-in video type.
func IsVideoExt(ext string) bool { return builtin[strings.ToLower(ext)] == Videos }

// Matches reports whether the rule applies to the file name.
func (r Rule) Matches(name string) bool {
	if len(r.Match.Ext) > 0 {
		ext := Ext(name)
		ok := false
		for _, e := range r.Match.Ext {
			if e == ext {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	if r.Match.Glob != "" {
		ok, _ := path.Match(strings.ToLower(r.Match.Glob), strings.ToLower(name))
		if !ok {
			return false
		}
	}
	return true
}

// Describe returns a short human description of the rule's conditions.
func (r Rule) Describe() string {
	var parts []string
	if len(r.Match.Ext) > 0 {
		parts = append(parts, "ext "+strings.Join(r.Match.Ext, ","))
	}
	if r.Match.Glob != "" {
		parts = append(parts, "name "+r.Match.Glob)
	}
	return strings.Join(parts, " and ")
}

// MatchUser returns the index of the first user rule that matches, or -1.
func (c Config) MatchUser(name string) int {
	for i, r := range c.Rules {
		if r.Matches(name) {
			return i
		}
	}
	return -1
}

// CategoryForMIME maps a content type detected from a file's first bytes to
// a built-in category, or "" if it says nothing useful (plain text, unknown
// binaries). Used only for files whose extension is missing or unknown.
func CategoryForMIME(mime string) string {
	mime = strings.ToLower(strings.TrimSpace(strings.SplitN(mime, ";", 2)[0]))
	if c, ok := mimeCategory[mime]; ok {
		return c
	}
	switch {
	case strings.HasPrefix(mime, "image/"):
		return Images
	case strings.HasPrefix(mime, "video/"):
		return Videos
	case strings.HasPrefix(mime, "audio/"):
		return Audio
	case strings.HasPrefix(mime, "font/"):
		return Fonts
	case strings.HasPrefix(mime, "model/"):
		return Models3D
	}
	return ""
}

var mimeCategory = map[string]string{
	"image/vnd.adobe.photoshop":               Design,
	"image/x-canon-cr2":                       RawPhotos,
	"image/x-canon-cr3":                       RawPhotos,
	"image/x-nikon-nef":                       RawPhotos,
	"image/x-sony-arw":                        RawPhotos,
	"image/x-fuji-raf":                        RawPhotos,
	"image/x-olympus-orf":                     RawPhotos,
	"image/x-panasonic-rw2":                   RawPhotos,
	"application/pdf":                         Documents,
	"application/x-pdf":                       Documents,
	"text/rtf":                                Documents,
	"application/rtf":                         Documents,
	"application/msword":                      Documents,
	"application/vnd.oasis.opendocument.text": Documents,
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document": Documents,
	"application/vnd.ms-excel":                                                  Spreadsheets,
	"application/vnd.oasis.opendocument.spreadsheet":                            Spreadsheets,
	"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":         Spreadsheets,
	"application/vnd.ms-powerpoint":                                             Presentations,
	"application/vnd.oasis.opendocument.presentation":                           Presentations,
	"application/vnd.openxmlformats-officedocument.presentationml.presentation": Presentations,
	"application/epub+zip":                                                      Ebooks,
	"application/x-mobipocket-ebook":                                            Ebooks,
	"image/vnd.djvu":                                                            Ebooks,
	"application/zip":                                                           Archives,
	"application/x-7z-compressed":                                               Archives,
	"application/x-rar-compressed":                                              Archives,
	"application/vnd.rar":                                                       Archives,
	"application/gzip":                                                          Archives,
	"application/x-gzip":                                                        Archives,
	"application/x-xz":                                                          Archives,
	"application/x-bzip2":                                                       Archives,
	"application/x-tar":                                                         Archives,
	"application/zstd":                                                          Archives,
	"application/vnd.ms-cab-compressed":                                         Archives,
	"application/x-iso9660-image":                                               Installers,
	"application/x-apple-diskimage":                                             Installers,
	"application/vnd.debian.binary-package":                                     Installers,
	"application/x-rpm":                                                         Installers,
	"application/x-msi":                                                         Installers,
	"application/vnd.android.package-archive":                                   Installers,
	"application/vnd.microsoft.portable-executable":                             Installers,
	"application/x-ms-installer":                                                Installers,
	"application/vnd.ms-fontobject":                                             Fonts,
	"application/x-font-ttf":                                                    Fonts,
	"model/gltf-binary":                                                         Models3D,
	"application/sla":                                                           Models3D,
	"application/vnd.ms-pki.stl":                                                Models3D,
	"application/x-blender":                                                     Models3D,
	"image/vnd.dwg":                                                             Models3D,
	"image/vnd.dxf":                                                             Models3D,
}
