package muninn

import (
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/hmnshushrma-codes/valkyrie/internal/rules"
)

func seedSQL() string {
	exts := rules.BuiltinExtensions()
	sort.Strings(exts)
	var b strings.Builder
	b.WriteString("INSERT INTO file_types (ext, category, origin) VALUES ")
	for i, e := range exts {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "('%s', '%s', 'builtin')", e, strings.ReplaceAll(rules.CategoryForExt(e), "'", "''"))
	}
	// Re-running it refreshes the built-in types; a type the user set with a
	// rule keeps the user's category.
	b.WriteString(" ON CONFLICT (ext) DO UPDATE SET category = excluded.category, origin = 'builtin'" +
		" WHERE file_types.origin <> 'rule'")
	return b.String()
}

// FileType is one known extension.
type FileType struct {
	Ext      string
	Category string
	Origin   string // builtin, rule or seen
	LastSeen string
}

// FileTypes lists every known extension.
func (m *DB) FileTypes() ([]FileType, error) {
	rows, err := m.db.Query("SELECT ext, category, origin, COALESCE(last_seen, '') FROM file_types ORDER BY category, ext")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FileType
	for rows.Next() {
		var t FileType
		if err := rows.Scan(&t.Ext, &t.Category, &t.Origin, &t.LastSeen); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// NoteSeen records the category each extension was sorted into by a scan.
// Built-in entries keep their origin; others are marked as seen.
func (m *DB) NoteSeen(seen map[string]string) error {
	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	now := m.stamp()
	for ext, cat := range seen {
		if ext == "" {
			continue
		}
		_, err := tx.Exec(`INSERT INTO file_types (ext, category, origin, last_seen) VALUES (?, ?, 'seen', ?)
			ON CONFLICT (ext) DO UPDATE SET category = excluded.category, last_seen = excluded.last_seen`, ext, cat, now)
		if err != nil {
			tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

// Rule is a learned rule the user confirmed.
type Rule struct {
	ID          int64
	Kind        string // ext or glob
	Pattern     string
	Category    string
	ConfirmedAt string
	Note        string
}

// Suggestion is a rule Valkyrie proposes after a correction. It is not saved
// until passed to Confirm.
type Suggestion struct {
	Kind     string
	Pattern  string
	Category string
	Note     string // what the user corrected, for display
}

// Describe says what the suggestion would do, in plain words.
func (s Suggestion) Describe() string {
	if s.Kind == "ext" {
		return fmt.Sprintf("Always sort .%s files into %s", s.Pattern, s.Category)
	}
	return fmt.Sprintf("Always sort files named %q into %s", s.Pattern, s.Category)
}

// Suggest turns a correction (a file the user moved to another category)
// into a proposed rule. It writes nothing.
func Suggest(fileName, fromCategory, toCategory string) (Suggestion, error) {
	if err := rules.ValidCategory(toCategory); err != nil {
		return Suggestion{}, err
	}
	if toCategory == fromCategory {
		return Suggestion{}, errors.New("the category did not change")
	}
	s := Suggestion{Category: toCategory, Note: fmt.Sprintf("%s: %s -> %s", fileName, fromCategory, toCategory)}
	if ext := rules.Ext(fileName); ext != "" {
		s.Kind, s.Pattern = "ext", ext
	} else {
		// No extension: match this exact name. A name containing glob
		// characters cannot be matched exactly, so no rule is offered.
		if strings.ContainsAny(fileName, `*?[]\/`) {
			return Suggestion{}, fmt.Errorf("cannot make a rule from the name %q", fileName)
		}
		s.Kind, s.Pattern = "glob", fileName
	}
	return s, s.validate()
}

func (s Suggestion) rule() rules.Rule {
	r := rules.Rule{Category: s.Category}
	if s.Kind == "ext" {
		r.Match.Ext = []string{s.Pattern}
	} else {
		r.Match.Glob = s.Pattern
	}
	return r
}

func (s Suggestion) validate() error {
	if s.Kind != "ext" && s.Kind != "glob" {
		return fmt.Errorf("unknown rule kind %q", s.Kind)
	}
	cfg := rules.Default()
	cfg.Rules = []rules.Rule{s.rule()}
	return cfg.Validate()
}

// Confirm saves a suggestion the user approved. If a rule for the same
// pattern exists, its category is replaced, because the user just said so.
func (m *DB) Confirm(s Suggestion) (Rule, error) {
	if err := s.validate(); err != nil {
		return Rule{}, err
	}
	now := m.stamp()
	_, err := m.db.Exec(`INSERT INTO user_rules (kind, pattern, category, confirmed_at, note) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (kind, pattern) DO UPDATE SET category = excluded.category, confirmed_at = excluded.confirmed_at, note = excluded.note`,
		s.Kind, s.Pattern, s.Category, now, s.Note)
	if err != nil {
		return Rule{}, err
	}
	var r Rule
	err = m.db.QueryRow("SELECT id, kind, pattern, category, confirmed_at, note FROM user_rules WHERE kind = ? AND pattern = ?", s.Kind, s.Pattern).
		Scan(&r.ID, &r.Kind, &r.Pattern, &r.Category, &r.ConfirmedAt, &r.Note)
	if err == nil && s.Kind == "ext" {
		_, err = m.db.Exec(`INSERT INTO file_types (ext, category, origin) VALUES (?, ?, 'rule')
			ON CONFLICT (ext) DO UPDATE SET category = excluded.category, origin = 'rule'`, s.Pattern, s.Category)
	}
	return r, err
}

// Rules lists learned rules, oldest first.
func (m *DB) Rules() ([]Rule, error) {
	rows, err := m.db.Query("SELECT id, kind, pattern, category, confirmed_at, note FROM user_rules ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Rule
	for rows.Next() {
		var r Rule
		if err := rows.Scan(&r.ID, &r.Kind, &r.Pattern, &r.Category, &r.ConfirmedAt, &r.Note); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ErrNoRule means there is no learned rule with that id.
var ErrNoRule = errors.New("no learned rule with that id")

// Forget deletes a learned rule. An extension it set goes back to its
// built-in category, or Others.
func (m *DB) Forget(id int64) error {
	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var kind, pattern string
	err = tx.QueryRow("SELECT kind, pattern FROM user_rules WHERE id = ?", id).Scan(&kind, &pattern)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: %d", ErrNoRule, id)
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM user_rules WHERE id = ?", id); err != nil {
		return err
	}
	if kind == "ext" {
		origin := "seen"
		if rules.IsBuiltinExt(pattern) {
			origin = "builtin"
		}
		if _, err := tx.Exec("UPDATE file_types SET category = ?, origin = ? WHERE ext = ? AND origin = 'rule'",
			rules.CategoryForExt(pattern), origin, pattern); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// LearnedRules returns the learned rules in the form scan uses, labelled so
// the manifest can say which rule applied.
func (m *DB) LearnedRules() ([]rules.Rule, error) {
	rs, err := m.Rules()
	if err != nil {
		return nil, err
	}
	out := make([]rules.Rule, 0, len(rs))
	for _, r := range rs {
		rr := Suggestion{Kind: r.Kind, Pattern: r.Pattern, Category: r.Category}.rule()
		rr.Label = fmt.Sprintf("learned rule %d", r.ID)
		out = append(out, rr)
	}
	return out, nil
}
