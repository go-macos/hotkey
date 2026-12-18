// Copyright (c) the go-macos authors. All rights reserved.
// Use of this source code is governed by a BSD-3-Clause licence that can be
// found in the LICENSE file.

// Package shortcuts is the layer an application needs between "these are the
// global shortcuts I want" and [github.com/go-macos/hotkey]'s one-key
// Register: claiming shortcuts that belong together on ONE rung of the
// fallback ladder, saying afterwards what was granted and what moved, and
// reading the person's own choices from an HCL file.
//
// The claiming half needs nothing but the hotkey package, so its policy is
// tested on every operating system; only the final registration is AppKit.
package shortcuts

import (
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/go-macos/hotkey"
)

// Shortcut is one system-wide combination and what pressing it does. A is the
// application's own action type, a name or an enum.
type Shortcut[A comparable] struct {
	Want hotkey.Combo
	Does A

	// Group ties this shortcut to the ones it is only meaningful beside. Empty
	// means it stands alone.
	//
	// A SHORTCUT THAT MOVED ALONE READS AS A BROKEN APPLICATION: "previous" on
	// the plain prefix and "next" on the first fallback, so a person presses
	// the opposite of what just worked and gets nothing. A group lands whole on
	// one rung of the ladder or, when no rung holds all of it, on the rung that
	// holds most.
	Group string
}

// claimed is the part of *hotkey.Hotkey this package uses.
type claimed interface {
	Combo() hotkey.Combo
	Wanted() hotkey.Combo
	Substituted() bool
	C() <-chan hotkey.Event
	Close() error
}

// register is the platform call, replaced in tests.
var register = func(want hotkey.Combo, opts *hotkey.Options) (claimed, error) {
	return hotkey.Register(want, opts)
}

// charOf is what the keyboard prints on a key, replaced in tests.
var charOf = hotkey.Key.Char

// Set is a group of claimed global shortcuts, feeding one channel of actions.
type Set[A comparable] struct {
	// Hint, when set, ends the [Set.Moved] notice after a dash: where a person
	// can see the whole list, e.g. "the settings window lists them". Set it
	// before the notice is read.
	Hint string

	held  []claimed
	does  []A
	asked []hotkey.Combo
	ch    chan A
	wg    sync.WaitGroup
	once  sync.Once
	unmet []error
}

type held[A comparable] struct {
	key   claimed
	does  A
	asked hotkey.Combo
}

// DefaultOptions are the options Claim uses when given none: the
// [DefaultLadder] and OnThisKeyboard, because a shortcut a person is TOLD
// about is the legend on a key and never a position.
func DefaultOptions() *hotkey.Options {
	return &hotkey.Options{Ladder: DefaultLadder(), OnThisKeyboard: true}
}

// DefaultLadder is what is added to a taken combination, in order: Control,
// then Shift, then both. Control before Shift because it is easier to hold
// with three other modifiers down. A fresh slice each call.
func DefaultLadder() []hotkey.Modifier {
	return []hotkey.Modifier{hotkey.Control, hotkey.Shift, hotkey.Control | hotkey.Shift}
}

// Claim claims each shortcut, substituting when it has to.
//
// It returns a usable set even when nothing could be claimed: a platform with
// no global shortcuts, or a desktop where every candidate is spoken for, is a
// reason to run without them. What went unclaimed is in [Set.Describe].
// Nil opts means [DefaultOptions].
func Claim[A comparable](shortcuts []Shortcut[A], opts *hotkey.Options) *Set[A] {
	if opts == nil {
		opts = DefaultOptions()
	}
	s := &Set[A]{ch: make(chan A, len(shortcuts)+1)}
	for _, g := range groupsOf(shortcuts) {
		for _, c := range claimTogether(g, opts, s) {
			s.held = append(s.held, c.key)
			s.does = append(s.does, c.does)
			s.asked = append(s.asked, c.asked)
			s.wg.Add(1)
			go s.pump(c.key, c.does)
		}
	}
	return s
}

// groupsOf splits the shortcuts into the sets that must land on one rung,
// keeping the order given. Every ungrouped shortcut is a group of one.
func groupsOf[A comparable](shortcuts []Shortcut[A]) [][]Shortcut[A] {
	var out [][]Shortcut[A]
	at := map[string]int{}
	for _, s := range shortcuts {
		if s.Group == "" {
			out = append(out, []Shortcut[A]{s})
			continue
		}
		if i, seen := at[s.Group]; seen {
			out[i] = append(out[i], s)
			continue
		}
		at[s.Group] = len(out)
		out = append(out, []Shortcut[A]{s})
	}
	return out
}

// claimTogether grants a whole group at ONE rung of the ladder, or as much of
// it as any single rung allows.
//
// Each rung is tried for EVERY member, and a rung that cannot hold all of them
// is released whole before the next is tried: a claim left behind would make
// the next rung compete with this function's own leftovers. The last rung is
// kept even when incomplete -- a group nobody can claim entirely is still worth
// what can be had, and by then there is no rung left to split across.
func claimTogether[A comparable](group []Shortcut[A], opts *hotkey.Options, s *Set[A]) []held[A] {
	rungs := append([]hotkey.Modifier{0}, ladderOf(opts)...)
	// One rung at a time and no fallback inside it: the fallback is this loop.
	rung := &hotkey.Options{
		Ladder:         []hotkey.Modifier{},
		Reserved:       opts.Reserved,
		OnThisKeyboard: opts.OnThisKeyboard,
		BareKey:        opts.BareKey,
	}
	bestAt, bestN, bestErrs := 0, -1, []error(nil)
	for at, extra := range rungs {
		got, errs := probe(group, extra, rung)
		if len(got) == len(group) {
			s.unmet = append(s.unmet, errs...)
			return got
		}
		release(got)
		if len(got) > bestN {
			bestAt, bestN, bestErrs = at, len(got), errs
		}
	}
	got, errs := probe(group, rungs[bestAt], rung)
	if len(errs) > 0 {
		bestErrs = errs
	}
	s.unmet = append(s.unmet, bestErrs...)
	return got
}

func probe[A comparable](group []Shortcut[A], extra hotkey.Modifier, opts *hotkey.Options) ([]held[A], []error) {
	var got []held[A]
	var errs []error
	for _, s := range group {
		want := s.Want
		want.Mods |= extra
		k, err := register(want, opts)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s (%v): %w", s.Want, s.Does, err))
			continue
		}
		got = append(got, held[A]{key: k, does: s.Does, asked: s.Want})
	}
	return got, errs
}

func release[A comparable](got []held[A]) {
	for _, c := range got {
		_ = c.key.Close()
	}
}

// ladderOf is the rungs above the wanted combination. Nil means the default;
// an empty list means no fallback.
func ladderOf(opts *hotkey.Options) []hotkey.Modifier {
	if opts == nil || opts.Ladder == nil {
		return hotkey.DefaultLadder
	}
	return opts.Ladder
}

// pump forwards one claim's presses as actions. A press is DROPPED rather than
// queued when the reader is behind: holding a key down would otherwise keep
// the application acting long after the finger came off.
func (s *Set[A]) pump(k claimed, a A) {
	defer s.wg.Done()
	for range k.C() {
		select {
		case s.ch <- a:
		default:
		}
	}
}

// C is the actions the claimed shortcuts produce. It closes when the set is
// closed.
func (s *Set[A]) C() <-chan A { return s.ch }

// Close releases every claim and closes C. It is safe to call twice.
func (s *Set[A]) Close() error {
	var errs []error
	s.once.Do(func() {
		for _, k := range s.held {
			if err := k.Close(); err != nil {
				errs = append(errs, err)
			}
		}
		s.wg.Wait()
		close(s.ch)
	})
	return errors.Join(errs...)
}

// Describe says what was claimed and what was not, in the glyphs a Mac prints,
// with the legend of the key as the keyboard prints it.
func (s *Set[A]) Describe() string { return s.describe(hotkey.Combo.Glyphs) }

// DescribeNames is the same, spelled out: "Option-Command-Left" rather than
// "⌥⌘←", for a place whose font does not hold the glyphs.
func (s *Set[A]) DescribeNames() string { return s.describe(SpelledLegend) }

// SpelledLegend is a combination with its modifiers in words and its key as
// the keyboard prints it. The last "-" is always the separator, because
// hotkey spells Minus, Equal and the brackets as words.
func SpelledLegend(c hotkey.Combo) string {
	s := c.Names()
	ch := []rune(charOf(c.Key))
	if len(ch) != 1 || ch[0] <= ' ' || ch[0] >= 0x7F {
		return s
	}
	if i := strings.LastIndex(s, "-"); i >= 0 {
		return s[:i+1] + string(ch)
	}
	return string(ch)
}

// movedFrom reports whether claim i is on another combination than the one its
// shortcut asked for, and which. Either the library substituted (reserved
// shortcut, taken key) or the group walked up a rung.
func (s *Set[A]) movedFrom(i int) (hotkey.Combo, bool) {
	k := s.held[i]
	sub, wanted := k.Substituted(), k.Wanted()
	if i < len(s.asked) && s.asked[i] != (hotkey.Combo{}) && s.asked[i] != k.Combo() {
		// A group rung or the legend translation: only a claim whose library
		// report says "moved" or whose rung differs counts. The library's
		// Substituted is translation-aware, so compare rungs by modifiers.
		if sub || s.asked[i].Mods != k.Combo().Mods {
			sub, wanted = true, s.asked[i]
		}
	}
	return wanted, sub
}

func (s *Set[A]) describe(render func(hotkey.Combo) string) string {
	var b strings.Builder
	for i, k := range s.held {
		fmt.Fprintf(&b, "%v: %s", s.does[i], render(k.Combo()))
		if wanted, moved := s.movedFrom(i); moved {
			fmt.Fprintf(&b, " (asked for %s, it was taken)", render(wanted))
		}
		b.WriteByte('\n')
	}
	for _, err := range s.unmet {
		fmt.Fprintf(&b, "no global shortcut for %v\n", err)
	}
	return b.String()
}

// Granted is the combination each action ended up with. What was CLAIMED, not
// what was asked for; an action nothing was granted for is absent. Nil for an
// empty or nil set. When an action holds several claims the last is reported.
func (s *Set[A]) Granted() map[A]hotkey.Combo {
	if s == nil || len(s.held) == 0 {
		return nil
	}
	out := make(map[A]hotkey.Combo, len(s.held))
	for i, k := range s.held {
		out[s.does[i]] = k.Combo()
	}
	return out
}

// AskedFor is the combinations a shortcut list NAMES, by action: a reminder
// for a menu that has no session yet. The first one naming an action wins.
func AskedFor[A comparable](all []Shortcut[A]) map[A]hotkey.Combo {
	m := make(map[A]hotkey.Combo, len(all))
	for _, s := range all {
		if _, seen := m[s.Does]; !seen {
			m[s.Does] = s.Want
		}
	}
	return m
}

// movedEnoughToName is how many moved shortcuts are named one by one before
// the notice counts them instead.
const movedEnoughToName = 2

// Moved is what to SAY OUT LOUD about shortcuts that are not the ones asked
// for. It is empty when every one was granted as requested.
//
// A claim is not a grant: when a combination is held by something else the
// ladder substitutes and the key a person believes they have does nothing.
// The notice is said once, when the substitution becomes true, because a key
// the application does not hold produces no event at the moment of pressing.
func (s *Set[A]) Moved() string {
	var moved []string
	for i, k := range s.held {
		if wanted, m := s.movedFrom(i); m {
			moved = append(moved, fmt.Sprintf("%v is on %s, not %s",
				s.does[i], k.Combo().Glyphs(), wanted.Glyphs()))
		}
	}
	if len(moved) == 0 && len(s.unmet) == 0 {
		return ""
	}
	var b strings.Builder
	switch {
	case len(moved) == 0:
	case len(moved) <= movedEnoughToName:
		b.WriteString(strings.Join(moved, ", and "))
	default:
		fmt.Fprintf(&b, "%d shortcuts moved because something else holds them", len(moved))
	}
	if n := len(s.unmet); n > 0 {
		if b.Len() > 0 {
			b.WriteString("; ")
		}
		if n == 1 {
			b.WriteString("1 has no key at all")
		} else {
			fmt.Fprintf(&b, "%d have no key at all", n)
		}
	}
	if s.Hint != "" {
		b.WriteString(" — " + s.Hint)
	}
	return b.String()
}
