package hotkey

import "testing"

// A claim granted on the key OnThisKeyboard moved it to is not a
// substitution (go-macos/hotkey#34): on a French keyboard A is asked for on
// the position ANSI calls Q.
func TestSubstitutedComparesWithTheTranslatedKey(t *testing.T) {
	asked := Combo{Key: KeyA, Mods: Control | Option}
	moved := Combo{Key: KeyQ, Mods: Control | Option}
	h := &Hotkey{combo: moved, wanted: asked, sought: moved}
	if h.Substituted() {
		t.Error("a claim on the translated key is reported as substituted")
	}
	taken := &Hotkey{combo: Combo{Key: KeyQ, Mods: Control | Option | Shift}, wanted: asked, sought: moved}
	if !taken.Substituted() {
		t.Error("a claim a ladder rung away from the translated key is not reported")
	}
	plain := &Hotkey{combo: asked, wanted: asked}
	if plain.Substituted() {
		t.Error("with no translation, equal combinations are substituted")
	}
}
