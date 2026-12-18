// Copyright (c) the go-macos authors. All rights reserved.
// Use of this source code is governed by a BSD-3-Clause licence that can be
// found in the LICENSE file.

package shortcuts

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/go-macos/hotkey"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

// MaxConfigBytes bounds a settings file before it is parsed.
const MaxConfigBytes = 64 << 10

// KeysOff, as the keys of a shortcut, claims no hot key at all (when the
// [Spec] allows it).
const KeysOff = "off"

// Spec says what a settings file may contain.
//
// The file is HCL, so a person can say WHY a key was moved in a comment:
//
//	shortcut "ears" {
//	  keys = "ctrl+alt+cmd+F8"   # the legend on the key; "off" for none
//	}
//	fallback = ["ctrl", "shift", "ctrl+shift"]   # [] refuses and reports
type Spec struct {
	// Actions are the action names a `shortcut "<name>"` block may carry.
	Actions []string
	// AllowOff accepts keys = "off" as "claim nothing for this action".
	AllowOff bool
	// Wanted are the combinations the application asks for by default. They
	// are only used to refuse a fallback rung that could add nothing to any
	// of them (every shortcut already carries Command, so "cmd" is no rung).
	Wanted []hotkey.Combo
}

// Entry is one `shortcut "<action>" { keys = "..." }` block.
type Entry struct {
	Action string
	Keys   hotkey.Combo
	// Off is true when keys said [KeysOff]; Keys is then zero.
	Off bool
	// At is where the label is, for the caller's own findings.
	At hcl.Range
}

// Config is what the shortcut part of a settings file says.
type Config struct {
	Shortcuts []Entry
	// Ladder is the fallback rungs. Only meaningful when LadderSet.
	Ladder    []hotkey.Modifier
	LadderSet bool
}

// Rungs returns the fallback ladder this configuration asks for: the
// [DefaultLadder] when the file has no `fallback`, and an EMPTY non-nil list
// for `fallback = []`, which means "give me the combination I asked for or
// tell me you could not" (hotkey reads nil as ITS default, so never nil here).
func (c Config) Rungs() []hotkey.Modifier {
	if !c.LadderSet {
		return DefaultLadder()
	}
	return append([]hotkey.Modifier{}, c.Ladder...)
}

// Options is what [Claim] should be given for this configuration. OnThisKeyboard
// is always set: a key name in a settings file is the legend a person reads off
// the key in front of them, and a hotkey.Key is a position named after the ANSI
// legend for it.
func (c Config) Options() *hotkey.Options {
	return &hotkey.Options{Ladder: c.Rungs(), OnThisKeyboard: true}
}

// Apply returns base with every shortcut the file names moved to its keys,
// matching on the action returned by lookup. An action base does not list is
// appended. Entries with Off drop the action's shortcuts. A file that names one
// shortcut must not silently drop the others.
func Apply[A comparable](c Config, base []Shortcut[A], lookup func(name string) (A, bool)) []Shortcut[A] {
	out := append([]Shortcut[A](nil), base...)
	for _, e := range c.Shortcuts {
		a, ok := lookup(e.Action)
		if !ok {
			continue
		}
		if e.Off {
			kept := out[:0:0]
			for _, s := range out {
				if s.Does != a {
					kept = append(kept, s)
				}
			}
			out = kept
			continue
		}
		replaced := false
		for i := range out {
			if out[i].Does == a {
				out[i].Want, replaced = e.Keys, true
				break
			}
		}
		if !replaced {
			out = append(out, Shortcut[A]{Want: e.Keys, Does: a})
		}
	}
	return out
}

// Problem is one finding, with where it is.
type Problem struct {
	Line, Col int
	Msg       string
}

// Problems is the error of a settings file with findings: one line each,
// "path:line:column: message", in file order.
type Problems struct {
	Path string
	List []Problem
}

func (p *Problems) add(r hcl.Range, format string, a ...any) {
	p.List = append(p.List, Problem{r.Start.Line, r.Start.Column, fmt.Sprintf(format, a...)})
}

// Error implements error.
func (p *Problems) Error() string {
	list := append([]Problem(nil), p.List...) // never sort the caller's slice in place
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].Line != list[j].Line {
			return list[i].Line < list[j].Line
		}
		return list[i].Col < list[j].Col
	})
	var sb strings.Builder
	for i, q := range list {
		if i > 0 {
			sb.WriteByte('\n')
		}
		fmt.Fprintf(&sb, "%s:%d:%d: %s", p.Path, q.Line, q.Col, q.Msg)
	}
	return sb.String()
}

// Path is the settings file: $env when set, else
// <user config dir>/<dir>/<file>.
func Path(env, dir, file string) (string, error) {
	if env != "" {
		if p := os.Getenv(env); p != "" {
			return p, nil
		}
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, dir, file), nil
}

// ReadBounded reads a file of at most max bytes (MaxConfigBytes when max <= 0).
// A missing file is (nil, nil); EVERY other failure, a permission error
// included, is an error, so an unreadable file never passes for an absent one.
func ReadBounded(path string, max int) ([]byte, error) {
	if max <= 0 {
		max = MaxConfigBytes
	}
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, int64(max)+1))
	if err != nil {
		return nil, err
	}
	if len(b) > max {
		return nil, fmt.Errorf("%s is larger than %d bytes", path, max)
	}
	return b, nil
}

// Exists reports whether path exists. Unlike a bare `os.Stat(p); err == nil`,
// an error other than not-exist (permission, I/O) is returned and never read
// as "absent": a guard that says "nothing there, carry on" on a Stat it could
// not make lets the old file through.
func Exists(path string) (bool, error) {
	_, err := os.Stat(path)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return false, err
}

// Load reads path and parses it with [Parse]. An absent file is the zero
// Config.
func Load(path string, spec Spec) (Config, error) {
	b, err := ReadBounded(path, 0)
	if err != nil {
		return Config{}, err
	}
	return Parse(path, b, spec)
}

// Parse reads a settings file that holds nothing but shortcuts and a
// fallback; anything else in it is a finding. Every finding is reported at
// once, each at its own position. Empty src is the zero Config.
func Parse(path string, src []byte, spec Spec) (Config, error) {
	ps := &Problems{Path: path}
	if len(src) > MaxConfigBytes {
		ps.add(hcl.Range{Start: hcl.InitialPos}, "file is larger than %d bytes", MaxConfigBytes)
		return Config{}, ps
	}
	body, ok := parseSyntax(path, src, ps)
	if !ok {
		return Config{}, ps
	}
	known := []string{"fallback"}
	for name, a := range body.Attributes {
		if name != "fallback" {
			ps.add(a.NameRange, "unknown setting %q (known: %s)", name, strings.Join(known, ", "))
		}
	}
	for _, b := range body.Blocks {
		if b.Type != "shortcut" {
			ps.add(b.TypeRange, "unknown block %q (known: shortcut)", b.Type)
		}
	}
	c := ParseBody(body, spec, ps)
	if len(ps.List) > 0 {
		return c, ps
	}
	return c, nil
}

func parseSyntax(path string, src []byte, ps *Problems) (*hclsyntax.Body, bool) {
	file, diags := hclsyntax.ParseConfig(src, path, hcl.InitialPos)
	if diags.HasErrors() {
		for _, d := range diags {
			if d.Severity != hcl.DiagError {
				continue
			}
			r := hcl.Range{Start: hcl.InitialPos}
			if d.Subject != nil {
				r = *d.Subject
			}
			ps.add(r, "%s: %s", d.Summary, d.Detail)
		}
		// A body that did not parse says nothing reliable.
		return nil, false
	}
	body, ok := file.Body.(*hclsyntax.Body)
	if !ok {
		ps.add(hcl.Range{Start: hcl.InitialPos}, "not an HCL native-syntax body")
		return nil, false
	}
	return body, true
}

// ParseBody reads the `shortcut` blocks and the `fallback` attribute of an
// already parsed body and appends what is wrong with them to ps, leaving
// every other block and attribute to the caller. It is the entry for an
// application whose file holds more than shortcuts.
func ParseBody(body *hclsyntax.Body, spec Spec, ps *Problems) Config {
	var c Config
	names := append([]string(nil), spec.Actions...)
	sort.Strings(names)
	known := map[string]bool{}
	for _, n := range names {
		known[n] = true
	}

	seen := map[string]hcl.Range{}
	for _, b := range body.Blocks {
		if b.Type != "shortcut" {
			continue
		}
		if len(b.Labels) != 1 {
			ps.add(b.DefRange(), `a shortcut takes one label, its action: shortcut "%s" { ... }`, firstOr(names, "action"))
			continue
		}
		action := b.Labels[0]
		at := b.LabelRanges[0]
		if !known[action] {
			ps.add(at, "unknown action %q (known: %s)", action, strings.Join(names, " "))
			continue
		}
		if prev, dup := seen[action]; dup {
			ps.add(at, "shortcut %q is already set at line %d", action, prev.Start.Line)
			continue
		}
		seen[action] = at
		for _, nb := range b.Body.Blocks {
			ps.add(nb.TypeRange, "a shortcut holds no block, only keys")
		}
		for name, a := range b.Body.Attributes {
			if name != "keys" {
				ps.add(a.NameRange, "unknown setting %q (known: keys)", name)
			}
		}
		a, ok := b.Body.Attributes["keys"]
		if !ok {
			ps.add(b.DefRange(), "shortcut %q has no keys", action)
			continue
		}
		keys, isStr := literalString(a.Expr)
		if !isStr {
			ps.add(a.Expr.Range(), `keys must be a string, e.g. "ctrl+alt+cmd+F8"`)
			continue
		}
		if keys == KeysOff && spec.AllowOff {
			c.Shortcuts = append(c.Shortcuts, Entry{Action: action, Off: true, At: at})
			continue
		}
		combo, err := hotkey.ParseCombo(keys)
		if err != nil {
			ps.add(a.Expr.Range(), "keys: %v (keys: %s)", err, hotkey.KeyNames())
			continue
		}
		c.Shortcuts = append(c.Shortcuts, Entry{Action: action, Keys: combo, At: at})
	}

	if a, ok := body.Attributes["fallback"]; ok {
		c.parseFallback(a, spec, ps)
	}
	return c
}

func firstOr(s []string, def string) string {
	if len(s) > 0 {
		return s[0]
	}
	return def
}

// literalString returns the value of e when it is a quoted string made of
// literal text only. A settings file is untrusted input and HCL evaluates `for`
// expressions even with no context, at the product of their lengths: a 6 KB
// file of nested loops stalled Parse for over a minute. So no expression is
// ever evaluated; a number, a bool, a template with an interpolation, a
// function call or a loop is simply "not a string". gohcl would also have
// converted `keys = 3` to "3".
func literalString(e hclsyntax.Expression) (string, bool) {
	t, ok := e.(*hclsyntax.TemplateExpr)
	if !ok {
		return "", false
	}
	var sb strings.Builder
	for _, p := range t.Parts {
		l, ok := p.(*hclsyntax.LiteralValueExpr)
		if !ok || l.Val.IsNull() || l.Val.Type() != cty.String {
			return "", false
		}
		sb.WriteString(l.Val.AsString())
	}
	return sb.String(), true
}

const fallbackHint = `fallback must be a list of modifiers, e.g. ["ctrl", "shift", "ctrl+shift"]`

// parseFallback reads `fallback = [...]`. Each entry is reported at its OWN
// position, `null` is an error rather than "no fallback", and a rung that adds
// nothing to any combination the application can ask for is an error rather
// than a silent no-op.
func (c *Config) parseFallback(a *hclsyntax.Attribute, spec Spec, ps *Problems) {
	tup, ok := a.Expr.(*hclsyntax.TupleConsExpr)
	if !ok {
		ps.add(a.Expr.Range(), "%s", fallbackHint)
		return
	}
	var wanted []hotkey.Combo
	wanted = append(wanted, spec.Wanted...)
	for _, e := range c.Shortcuts {
		if !e.Off {
			wanted = append(wanted, e.Keys)
		}
	}
	rungs := make([]hotkey.Modifier, 0, len(tup.Exprs))
	bad, useful := false, false
	var spans []hcl.Range
	var names []string
	for _, ex := range tup.Exprs {
		s, isStr := literalString(ex)
		if !isStr {
			ps.add(ex.Range(), "fallback entry must be a string, e.g. \"ctrl+shift\"")
			bad = true
			continue
		}
		m, err := hotkey.ParseModifier(s)
		if err != nil {
			ps.add(ex.Range(), "fallback: %v", err)
			bad = true
			continue
		}
		useful = useful || len(wanted) == 0 || addsAnything(m, wanted)
		spans = append(spans, ex.Range())
		names = append(names, s)
		rungs = append(rungs, m)
	}
	if bad {
		return
	}
	// One rung that adds nothing is harmless (the default ladder starts with
	// Control, which every ⌃⌥⌘ shortcut already carries). A ladder where NO
	// rung adds anything is a fallback that silently never falls back.
	if !useful && len(rungs) > 0 {
		for i, r := range spans {
			ps.add(r, "fallback %q adds nothing: every shortcut already carries it", names[i])
		}
		return
	}
	c.Ladder, c.LadderSet = rungs, true
}

// addsAnything reports whether rung brings a modifier to at least one combo.
func addsAnything(rung hotkey.Modifier, combos []hotkey.Combo) bool {
	for _, c := range combos {
		if rung&^c.Mods != 0 {
			return true
		}
	}
	return false
}
