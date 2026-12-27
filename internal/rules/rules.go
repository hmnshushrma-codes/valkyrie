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
	PatternCategoryYearMonth = "{category}/{year}/{month}"
	PatternYearMonthCategory = "{year}/{month}/{category}"
)

// LRF handling modes for DJI proxy files.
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

// Built-in category names.
const (
	Videos    = "Videos"
	Photos    = "Photos"
	Documents = "Documents"
	Audio     = "Audio"
	Others    = "Others"
	Proxies   = "Proxies"
)

var builtin = map[string]string{
	"mp4": Videos, "mov": Videos, "mkv": Videos,
	"jpg": Photos, "jpeg": Photos, "png": Photos, "heic": Photos, "dng": Photos,
	"pdf": Documents, "docx": Documents, "xlsx": Documents, "txt": Documents, "md": Documents,
	"mp3": Audio, "wav": Audio, "m4a": Audio,
}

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
	case PatternCategory, PatternCategoryYearMonth, PatternYearMonthCategory:
	default:
		errs = append(errs, fmt.Errorf("pattern %q is not supported; use %q, %q or %q",
			c.Pattern, PatternCategory, PatternCategoryYearMonth, PatternYearMonthCategory))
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
