package shortcuts

import (
	"errors"
	"strings"
	"testing"

	"github.com/go-macos/hotkey"
)

// fake is a keyboard that holds some combinations already.
type fake struct {
	taken map[hotkey.Combo]bool
	open  map[hotkey.Combo]bool
	// subst makes the "library" report a substitution for these wanted combos.
	subst map[hotkey.Combo]bool
}

type fakeKey struct {
	f             *fake
	combo, wanted hotkey.Combo
	substituted   bool
	ch            chan hotkey.Event
	closed        bool
}

func (k *fakeKey) Combo() hotkey.Combo    { return k.combo }
func (k *fakeKey) Wanted() hotkey.Combo   { return k.wanted }
func (k *fakeKey) Substituted() bool      { return k.substituted }
func (k *fakeKey) C() <-chan hotkey.Event { return k.ch }
func (k *fakeKey) Close() error {
	if !k.closed {
		k.closed = true
		if k.f != nil {
			delete(k.f.open, k.combo)
		}
		close(k.ch)
	}
	return nil
}

func install(t *testing.T, f *fake) {
	t.Helper()
	was := register
	t.Cleanup(func() { register = was })
	f.open = map[hotkey.Combo]bool{}
	register = func(want hotkey.Combo, _ *hotkey.Options) (claimed, error) {
		if f.taken[want] || f.open[want] {
			return nil, errors.New("taken")
		}
		f.open[want] = true
		return &fakeKey{f: f, combo: want, wanted: want, ch: make(chan hotkey.Event)}, nil
	}
}

const base = hotkey.Option | hotkey.Command

func combo(k hotkey.Key, m hotkey.Modifier) hotkey.Combo { return hotkey.Combo{Key: k, Mods: m} }

func TestGroupLandsOnOneRung(t *testing.T) {
	// "next" is taken at the base rung; "previous" is free there. A lone
	// ladder would split them; the group must move together to Shift.
	f := &fake{taken: map[hotkey.Combo]bool{combo(hotkey.KeyRightArrow, base): true}}
	install(t, f)
	s := Claim([]Shortcut[string]{
		{Want: combo(hotkey.KeyLeftArrow, base), Does: "previous", Group: "band"},
		{Want: combo(hotkey.KeyRightArrow, base), Does: "next", Group: "band"},
	}, &hotkey.Options{Ladder: []hotkey.Modifier{hotkey.Shift}})
	defer s.Close()
	g := s.Granted()
	if g["previous"].Mods != base|hotkey.Shift || g["next"].Mods != base|hotkey.Shift {
		t.Fatalf("group split: %v", g)
	}
	if got := s.Describe(); !strings.Contains(got, "asked for") {
		t.Errorf("Describe does not say it moved:\n%s", got)
	}
	if got := s.Moved(); !strings.Contains(got, "previous is on") || !strings.Contains(got, "next is on") {
		t.Errorf("Moved = %q", got)
	}
}

func TestUngroupedStandAlone(t *testing.T) {
	f := &fake{taken: map[hotkey.Combo]bool{combo(hotkey.KeyF3, base): true}}
	install(t, f)
	s := Claim([]Shortcut[string]{
		{Want: combo(hotkey.KeyF3, base), Does: "a"},
		{Want: combo(hotkey.KeyF4, base), Does: "b"},
	}, &hotkey.Options{Ladder: []hotkey.Modifier{hotkey.Shift}})
	defer s.Close()
	g := s.Granted()
	if g["a"].Mods != base|hotkey.Shift || g["b"].Mods != base {
		t.Fatalf("%v", g)
	}
}

func TestNoRungHoldsAllKeepsBest(t *testing.T) {
	f := &fake{taken: map[hotkey.Combo]bool{
		combo(hotkey.KeyF3, base): true, combo(hotkey.KeyF3, base|hotkey.Shift): true,
		combo(hotkey.KeyF4, base|hotkey.Shift): true,
	}}
	install(t, f)
	s := Claim([]Shortcut[string]{
		{Want: combo(hotkey.KeyF3, base), Does: "a", Group: "g"},
		{Want: combo(hotkey.KeyF4, base), Does: "b", Group: "g"},
	}, &hotkey.Options{Ladder: []hotkey.Modifier{hotkey.Shift}})
	defer s.Close()
	if len(s.Granted()) != 1 || len(f.open) != 1 {
		t.Fatalf("granted %v, open %v (probe rungs must be released)", s.Granted(), f.open)
	}
	if !strings.Contains(s.Moved(), "1 has no key at all") {
		t.Errorf("Moved = %q", s.Moved())
	}
	if !strings.Contains(s.Describe(), "no global shortcut for") {
		t.Errorf("Describe = %q", s.Describe())
	}
}

func TestEmptyLadderRefuses(t *testing.T) {
	f := &fake{taken: map[hotkey.Combo]bool{combo(hotkey.KeyF3, base): true}}
	install(t, f)
	s := Claim([]Shortcut[string]{{Want: combo(hotkey.KeyF3, base), Does: "a"}},
		&hotkey.Options{Ladder: []hotkey.Modifier{}})
	defer s.Close()
	if s.Granted() != nil || s.Moved() == "" {
		t.Errorf("an empty ladder must refuse and say so: %v %q", s.Granted(), s.Moved())
	}
}

// OnThisKeyboard moves the key without the ladder: the library reports a
// translated claim as not substituted, and it must not be called moved.
func TestTranslationAloneIsNotMoved(t *testing.T) {
	asked, got := combo(hotkey.KeyA, base), combo(hotkey.KeyQ, base)
	was := register
	t.Cleanup(func() { register = was })
	register = func(hotkey.Combo, *hotkey.Options) (claimed, error) {
		return &fakeKey{combo: got, wanted: asked, ch: make(chan hotkey.Event)}, nil
	}
	s := Claim([]Shortcut[string]{{Want: asked, Does: "apps"}}, nil)
	defer s.Close()
	if s.Moved() != "" || strings.Contains(s.Describe(), "asked for") {
		t.Errorf("a translated claim is reported as taken: %q / %q", s.Moved(), s.Describe())
	}
}

func TestLibrarySubstitutionIsMoved(t *testing.T) {
	asked, got := combo(hotkey.KeyF3, base), combo(hotkey.KeyF3, base|hotkey.Shift)
	was := register
	t.Cleanup(func() { register = was })
	register = func(hotkey.Combo, *hotkey.Options) (claimed, error) {
		return &fakeKey{combo: got, wanted: asked, substituted: true, ch: make(chan hotkey.Event)}, nil
	}
	s := Claim([]Shortcut[string]{{Want: asked, Does: "a"}}, nil)
	defer s.Close()
	if !strings.Contains(s.Moved(), "a is on") {
		t.Errorf("Moved = %q", s.Moved())
	}
}

func TestMovedCountsPastTwo(t *testing.T) {
	f := &fake{taken: map[hotkey.Combo]bool{}}
	var all []Shortcut[int]
	for i, k := range []hotkey.Key{hotkey.KeyF1, hotkey.KeyF2, hotkey.KeyF3} {
		f.taken[combo(k, base)] = true
		all = append(all, Shortcut[int]{Want: combo(k, base), Does: i})
	}
	install(t, f)
	s := Claim(all, &hotkey.Options{Ladder: []hotkey.Modifier{hotkey.Shift}})
	defer s.Close()
	if !strings.HasPrefix(s.Moved(), "3 shortcuts moved") {
		t.Errorf("Moved = %q", s.Moved())
	}
}

func TestPressesAreForwardedAndDropped(t *testing.T) {
	was := register
	t.Cleanup(func() { register = was })
	key := &fakeKey{combo: combo(hotkey.KeyF3, base), wanted: combo(hotkey.KeyF3, base), ch: make(chan hotkey.Event)}
	register = func(hotkey.Combo, *hotkey.Options) (claimed, error) { return key, nil }
	s := Claim([]Shortcut[string]{{Want: key.combo, Does: "a"}}, nil)
	key.ch <- hotkey.Event{}
	if got := <-s.C(); got != "a" {
		t.Fatalf("got %q", got)
	}
	// Nobody reads: further presses must not block the key.
	for range 10 {
		key.ch <- hotkey.Event{}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal("second Close:", err)
	}
}

func TestNilLadderIsTheDefaultAndCloseJoinsErrors(t *testing.T) {
	if got := ladderOf(&hotkey.Options{}); len(got) != len(hotkey.DefaultLadder) {
		t.Errorf("%v", got)
	}
	if got := ladderOf(nil); len(got) != len(hotkey.DefaultLadder) {
		t.Errorf("%v", got)
	}
	was := register
	t.Cleanup(func() { register = was })
	register = func(hotkey.Combo, *hotkey.Options) (claimed, error) {
		return &badClose{fakeKey{combo: combo(hotkey.KeyF3, base), wanted: combo(hotkey.KeyF3, base), ch: make(chan hotkey.Event)}}, nil
	}
	s := Claim([]Shortcut[string]{{Want: combo(hotkey.KeyF3, base), Does: "a"}}, nil)
	if err := s.Close(); err == nil {
		t.Error("a Close error is lost")
	}
}

type badClose struct{ fakeKey }

func (b *badClose) Close() error { _ = b.fakeKey.Close(); return errors.New("boom") }

func TestUnmetCountsAndHint(t *testing.T) {
	f := &fake{taken: map[hotkey.Combo]bool{}}
	var all []Shortcut[int]
	for i, k := range []hotkey.Key{hotkey.KeyF1, hotkey.KeyF2} {
		f.taken[combo(k, base)] = true
		all = append(all, Shortcut[int]{Want: combo(k, base), Does: i})
	}
	install(t, f)
	s := Claim(all, &hotkey.Options{Ladder: []hotkey.Modifier{}})
	defer s.Close()
	if got := s.Moved(); got != "2 have no key at all" {
		t.Errorf("%q", got)
	}
	s.Hint = "see the list"
	if got := s.Moved(); !strings.HasSuffix(got, " — see the list") {
		t.Errorf("%q", got)
	}
	if !strings.Contains(s.DescribeNames(), "no global shortcut for") {
		t.Errorf("%q", s.DescribeNames())
	}
}

func TestAskedForFirstWins(t *testing.T) {
	m := AskedFor([]Shortcut[string]{
		{Want: combo(hotkey.KeyF3, base), Does: "a"},
		{Want: combo(hotkey.KeyF4, base), Does: "a"},
	})
	if m["a"].Key != hotkey.KeyF3 {
		t.Errorf("%v", m)
	}
}

func TestGrantedNilSet(t *testing.T) {
	var s *Set[string]
	if s.Granted() != nil {
		t.Error("nil set grants something")
	}
}

func TestSpelledLegend(t *testing.T) {
	was := charOf
	t.Cleanup(func() { charOf = was })
	charOf = func(k hotkey.Key) string {
		if k == hotkey.KeyEqual {
			return "-"
		}
		return ""
	}
	got := SpelledLegend(combo(hotkey.KeyEqual, base))
	if !strings.HasSuffix(got, "-") || strings.HasSuffix(got, "Equal") {
		t.Errorf("legend not used: %q", got)
	}
	if got := SpelledLegend(combo(hotkey.KeyF3, base)); !strings.HasSuffix(got, "F3") {
		t.Errorf("spelled name lost: %q", got)
	}
	charOf = func(hotkey.Key) string { return "x" }
	if got := SpelledLegend(hotkey.Combo{Key: hotkey.KeyF3}); got != "x" {
		t.Errorf("bare key: %q", got)
	}
}

func TestDefaultLadderIsFresh(t *testing.T) {
	a := DefaultLadder()
	a[0] = 0
	if DefaultLadder()[0] != hotkey.Control {
		t.Error("DefaultLadder shares storage")
	}
}
