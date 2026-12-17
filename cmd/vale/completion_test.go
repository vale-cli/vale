package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Every script offers what the help lists, and nothing it leaves out.
func TestCompletionScriptsFollowTheHelp(t *testing.T) {
	for shell, script := range completionScripts {
		var b bytes.Buffer
		script(&b, completedCommands(), completedFlags())
		out := b.String()

		for _, want := range []string{"sync", "ls-config", "completion", "output", "minAlertLevel", "no-color", "suggestion", "JSON"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: no %q", shell, want)
			}
		}
		for _, hid := range []string{"mode-compat", "mode-rev-compat", "transform", "ls-path"} {
			if strings.Contains(out, hid) {
				t.Errorf("%s: offers the hidden %q", shell, hid)
			}
		}
	}
}

func TestCompletionNeedsAShell(t *testing.T) {
	for _, args := range [][]string{nil, {"tcsh"}, {"bash", "zsh"}} {
		if err := completion(args, &Flags); err == nil {
			t.Errorf("%v: expected an error", args)
		}
	}
}

// The bash script is run by bash: a command, a flag, a flag's value given
// both ways, and a file.
func TestBashCompletion(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	dir := t.TempDir()
	var b bytes.Buffer
	bashCompletion(&b, completedCommands(), completedFlags())
	b.WriteString(`
try() { COMP_WORDS=("$@"); COMP_CWORD=$((${#COMP_WORDS[@]}-1)); COMPREPLY=(); _vale; echo "${COMPREPLY[*]}"; }
try vale sy
try vale --ou
try vale --output li
try vale --output = J
try vale --minAlertLevel =
try vale help au
try vale docu
try vale sync --if
`)
	for path, body := range map[string]string{"c.bash": b.String(), "document.md": ""} {
		if err = os.WriteFile(filepath.Join(dir, path), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	cmd := exec.Command(bash, "--noprofile", "--norc", "c.bash")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	want := "sync\n--output\nline\nJSON\nsuggestion warning error\naudit\ndocument.md\n--if-needed\n"
	if got := strings.ReplaceAll(string(out), "\r\n", "\n"); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

// The zsh script parses.
func TestZshCompletionParses(t *testing.T) {
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("no zsh")
	}
	path := filepath.Join(t.TempDir(), "_vale")
	var b bytes.Buffer
	zshCompletion(&b, completedCommands(), completedFlags())
	if err = os.WriteFile(path, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(zsh, "-n", path).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
