package commands

import (
	"strings"
	"testing"
)

// TestZshKeysFromTheTable: every KeyBindings row has a zsh widget (defined
// and registered with zle -N) bound in every zsh keymap, so a new key
// cannot reach bash and miss zsh.
func TestZshKeysFromTheTable(t *testing.T) {
	script := ZshShellInit("")
	for _, kb := range KeyBindings {
		if !strings.Contains(zshGlue, "\n"+kb.Fn+"() {") {
			t.Errorf("zsh glue does not define the widget %s (%s)", kb.Fn, kb.Key)
		}
		if !strings.Contains(zshGlue, "\nzle -N "+kb.Fn+"\n") {
			t.Errorf("zsh glue does not register %s with zle -N", kb.Fn)
		}
		for _, m := range zshKeymaps {
			want := "bindkey -M " + m + " '" + zshSeq(kb.Seq) + "' " + kb.Fn + "\n"
			if !strings.Contains(script, want) {
				t.Errorf("-shell-init zsh lacks %q", want)
			}
		}
	}
}

func TestZshSeq(t *testing.T) {
	for in, want := range map[string]string{`\C-xf`: "^Xf", `\C-x?`: "^X?", `\C-x\C-e`: "^X^E"} {
		if got := zshSeq(in); got != want {
			t.Errorf("zshSeq(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestZshKeyListHasNoViV: zsh keeps vi's v for visual-mode, so its key list
// names the editor key's Ctrl-X form only; bash's names both.
func TestZshKeyListHasNoViV(t *testing.T) {
	if strings.Contains(keyBindingsHelpFor("zsh"), "v in command mode") {
		t.Error("zsh's key list offers vi's v")
	}
	if !strings.Contains(KeyBindingsHelp(), "v in command mode") {
		t.Error("bash's key list lost vi's v")
	}
}
