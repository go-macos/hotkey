package shortcuts

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/go-macos/hotkey"
)

var spec = Spec{
	Actions:  []string{"ears", "mute"},
	AllowOff: true,
	Wanted:   []hotkey.Combo{{Key: hotkey.KeyF8, Mods: hotkey.Control | hotkey.Option | hotkey.Command}},
}

func problems(t *testing.T, src string) string {
	t.Helper()
	_, err := Parse("n.hcl", []byte(src), spec)
	if err == nil {
		t.Fatalf("no finding for:\n%s", src)
	}
	return err.Error()
}

func TestParseGood(t *testing.T) {
	c, err := Parse("n.hcl", []byte(`
shortcut "ears" {
  keys = "ctrl+alt+cmd+F9" # why
}
shortcut "mute" {
  keys = "off"
}
fallback = ["shift", "ctrl+shift"]
`), spec)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Shortcuts) != 2 || c.Shortcuts[0].Keys.Key != hotkey.KeyF9 || !c.Shortcuts[1].Off {
		t.Errorf("%+v", c.Shortcuts)
	}
	if !c.LadderSet || len(c.Rungs()) != 2 || !c.Options().OnThisKeyboard {
		t.Errorf("ladder %+v", c)
	}
}

func TestParseEmptyAndDefaults(t *testing.T) {
	c, err := Parse("n.hcl", nil, spec)
	if err != nil || c.LadderSet || len(c.Rungs()) != 3 {
		t.Fatalf("%v %+v", err, c)
	}
}

func TestEmptyFallbackRefuses(t *testing.T) {
	c, err := Parse("n.hcl", []byte("fallback = []\n"), spec)
	if err != nil || !c.LadderSet || c.Rungs() == nil || len(c.Rungs()) != 0 {
		t.Fatalf("%v %+v", err, c)
	}
	if c.Options().Ladder == nil {
		t.Error("an empty ladder must not be nil: hotkey reads nil as its default")
	}
}

func TestFallbackNullIsAnError(t *testing.T) { // reviewer nit, notchd#14
	if got := problems(t, "fallback = null\n"); !strings.Contains(got, "n.hcl:1:12:") {
		t.Errorf("%s", got)
	}
	problems(t, "fallback = \"ctrl\"\n")
	problems(t, "fallback = [null]\n")
}

func TestFallbackThatAddsNothingIsAnError(t *testing.T) { // reviewer nit, notchd#14
	got := problems(t, `fallback = ["cmd"]`+"\n")
	if !strings.Contains(got, "adds nothing") {
		t.Errorf("%s", got)
	}
	// One useless rung among useful ones is the default ladder's own shape.
	if _, err := Parse("n.hcl", []byte(`fallback = ["ctrl", "shift"]`), spec); err != nil {
		t.Error(err)
	}
}

func TestBadFallbackEntryIsAtItsOwnPosition(t *testing.T) { // reviewer nit, notchd#14
	got := problems(t, "fallback = [\"shift\",\n  \"bogus\",\n  3]\n")
	if !strings.Contains(got, "n.hcl:2:3:") || !strings.Contains(got, "n.hcl:3:3:") {
		t.Errorf("%s", got)
	}
	if strings.Contains(got, "n.hcl:1:") {
		t.Errorf("reported at the list start:\n%s", got)
	}
}

func TestFindings(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{`shortcut "nope" { keys = "ctrl+F1" }`, "unknown action"},
		{`shortcut "ears" { keys = "ctrl+F1" }` + "\n" + `shortcut "ears" { keys = "ctrl+F2" }`, "already set at line 1"},
		{`shortcut "ears" {}`, "has no keys"},
		{`shortcut { keys = "ctrl+F1" }`, "takes one label"},
		{`shortcut "ears" { keys = 3 }`, "keys must be a string"},
		{`shortcut "ears" { keys = null }`, "keys must be a string"},
		{`shortcut "ears" { keys = "bogus+F1" }`, "keys:"},
		{"shortcut \"ears\" {\n keys = \"ctrl+F1\"\n x = 1\n}", "unknown setting"},
		{"shortcut \"ears\" {\n b {}\n keys = \"ctrl+F1\"\n}", "holds no block"},
		{`bogus = 1`, "unknown setting"},
		{`bogus {}`, "unknown block"},
		{`shortcut "ears" {`, "n.hcl:"},
		{strings.Repeat("#", MaxConfigBytes+1), "larger than"},
	} {
		if got := problems(t, tc.src); !strings.Contains(got, tc.want) {
			t.Errorf("%q: want %q in\n%s", tc.src, tc.want, got)
		}
	}
}

func TestOffNeedsAllowOff(t *testing.T) {
	s := spec
	s.AllowOff = false
	if _, err := Parse("n.hcl", []byte(`shortcut "ears" { keys = "off" }`), s); err == nil {
		t.Error("off accepted without AllowOff")
	}
}

func TestProblemsAreSortedByPosition(t *testing.T) {
	got := problems(t, "fallback = [\"bogus\"]\nshortcut \"zzz\" { keys = \"ctrl+F1\" }\nbogus = 1\n")
	lines := strings.Split(got, "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "n.hcl:1:") || !strings.HasPrefix(lines[2], "n.hcl:3:") {
		t.Errorf("%s", got)
	}
}

func TestApply(t *testing.T) {
	base := []Shortcut[string]{
		{Want: hotkey.Combo{Key: hotkey.KeyF8}, Does: "ears", Group: "g"},
		{Want: hotkey.Combo{Key: hotkey.KeyF1}, Does: "mute"},
	}
	c, err := Parse("n.hcl", []byte(`shortcut "ears" { keys = "ctrl+F9" }`), spec)
	if err != nil {
		t.Fatal(err)
	}
	lookup := func(n string) (string, bool) { return n, n == "ears" || n == "mute" }
	out := Apply(c, base, lookup)
	if out[0].Want.Key != hotkey.KeyF9 || out[0].Group != "g" || out[1].Want.Key != hotkey.KeyF1 {
		t.Errorf("%v", out)
	}
	if base[0].Want.Key != hotkey.KeyF8 {
		t.Error("Apply wrote into base")
	}
	off, _ := Parse("n.hcl", []byte(`shortcut "mute" { keys = "off" }`), spec)
	if out := Apply(off, base, lookup); len(out) != 1 || out[0].Does != "ears" {
		t.Errorf("%v", out)
	}
	added, _ := Parse("n.hcl", []byte(`shortcut "mute" { keys = "ctrl+F5" }`), spec)
	if out := Apply(added, base[:1], lookup); len(out) != 2 || out[1].Does != "mute" {
		t.Errorf("%v", out)
	}
	skip := Config{Shortcuts: []Entry{{Action: "x"}}}
	if out := Apply(skip, base, lookup); len(out) != 2 {
		t.Errorf("%v", out)
	}
}

func TestPath(t *testing.T) {
	t.Setenv("HK_TEST_CONFIG", "/x/y.hcl")
	if p, _ := Path("HK_TEST_CONFIG", "d", "f.hcl"); p != "/x/y.hcl" {
		t.Error(p)
	}
	t.Setenv("HK_TEST_CONFIG", "")
	p, err := Path("HK_TEST_CONFIG", "d", "f.hcl")
	if err != nil || !strings.HasSuffix(p, filepath.Join("d", "f.hcl")) {
		t.Error(p, err)
	}
	if p, _ := Path("", "d", "f.hcl"); !strings.HasSuffix(p, filepath.Join("d", "f.hcl")) {
		t.Error(p)
	}
}

func TestReadBoundedAndLoad(t *testing.T) {
	dir := t.TempDir()
	if b, err := ReadBounded(filepath.Join(dir, "none"), 0); b != nil || err != nil {
		t.Errorf("missing file: %v %v", b, err)
	}
	big := filepath.Join(dir, "big.hcl")
	if err := os.WriteFile(big, make([]byte, 20), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadBounded(big, 10); err == nil {
		t.Error("oversize file read")
	}
	if b, err := ReadBounded(big, 20); err != nil || len(b) != 20 {
		t.Errorf("%d %v", len(b), err)
	}
	if _, err := ReadBounded(dir, 0); err == nil {
		t.Error("a directory read as a file")
	}
	good := filepath.Join(dir, "good.hcl")
	if err := os.WriteFile(good, []byte(`shortcut "ears" { keys = "ctrl+F9" }`), 0o600); err != nil {
		t.Fatal(err)
	}
	if c, err := Load(good, spec); err != nil || len(c.Shortcuts) != 1 {
		t.Errorf("%v %+v", err, c)
	}
	if c, err := Load(filepath.Join(dir, "none"), spec); err != nil || c.LadderSet {
		t.Errorf("%v %+v", err, c)
	}
	if _, err := Load(dir, spec); err == nil {
		t.Error("a directory loaded")
	}
}

// A Stat error other than not-exist must not read as "absent" (reviewer nit,
// notchd#14): a file under a directory that cannot be searched.
func TestExistsReportsStatErrors(t *testing.T) {
	if os.Getuid() == 0 || runtime.GOOS == "windows" {
		t.Skip("root can search any directory, and Windows has no mode bits to deny it")
	}
	dir := t.TempDir()
	locked := filepath.Join(dir, "locked")
	if err := os.Mkdir(locked, 0o700); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(locked, "old.hcl")
	if err := os.WriteFile(f, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if ok, err := Exists(f); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, err := Exists(filepath.Join(dir, "none")); ok || err != nil {
		t.Fatal(ok, err)
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	if ok, err := Exists(f); ok || err == nil {
		t.Errorf("Stat error read as absent: %v %v", ok, err)
	}
}

// A settings file is untrusted: HCL evaluates `for` expressions even with no
// context, and nested loops over a 1000-element list cost 10^9 steps from a
// 6 KB file. Parse must refuse it at once, never evaluate it.
func TestExpressionBombIsRefusedNotEvaluated(t *testing.T) {
	list := "[" + strings.Repeat("1,", 1000) + "1]"
	bomb := "[for x in " + list + ": [for y in " + list + ": [for z in " + list + ": 1]]]"
	for _, src := range []string{
		"shortcut \"ears\" {\n keys = " + bomb + "\n}\n",
		"fallback = [" + bomb + "]\n",
		"shortcut \"ears\" {\n keys = \"${" + bomb + "}\"\n}\n",
	} {
		done := make(chan error, 1)
		go func() { _, err := Parse("n.hcl", []byte(src), spec); done <- err }()
		select {
		case err := <-done:
			if err == nil {
				t.Error("a loop was accepted as a string")
			}
		case <-time.After(10 * time.Second):
			t.Fatal("Parse evaluates the file's expressions")
		}
	}
}

func FuzzParse(f *testing.F) {
	for _, s := range []string{
		"", `fallback = []`, `fallback = null`, `fallback = ["cmd"]`,
		`shortcut "ears" { keys = "ctrl+alt+cmd+F9" }`,
		`shortcut "ears" { keys = "off" }`, "shortcut \"ears\" {\n keys = 3\n}",
		`fallback = ["ctrl", 1, null]`, `shortcut {`, "\x00\xff", `a = "${x}"`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, src []byte) {
		c, err := Parse("f.hcl", src, spec)
		if err == nil {
			// An accepted file must be usable: Rungs never nil.
			if c.Rungs() == nil || c.Options().Ladder == nil {
				t.Fatal("nil ladder")
			}
			return
		}
		if err.Error() == "" {
			t.Fatal("empty error")
		}
	})
}
