package cli

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

var (
	codeSpan = regexp.MustCompile("`([^`\n]+)`")
	fence    = regexp.MustCompile("(?s)```[a-z]*\n(.*?)```")
	aCall    = regexp.MustCompile(`(?:^|[\s(])apograph((?: +[^\s"]+)+)`)
	aFlag    = regexp.MustCompile(`(?:^|[\s"\[(])--([a-z][a-z0-9-]*)`)
)

// A model acts on what llm/ says, so what it names must exist.
func TestLLMDocsNameRealCommands(t *testing.T) {
	root := NewRootCmd("test", "", "")
	root.InitDefaultHelpCmd()
	flags := map[string]bool{"help": true}
	var learn func(*cobra.Command)
	learn = func(c *cobra.Command) {
		for _, set := range []*pflag.FlagSet{c.Flags(), c.PersistentFlags()} {
			set.VisitAll(func(f *pflag.Flag) { flags[f.Name] = true })
		}
		for _, sub := range c.Commands() {
			learn(sub)
		}
	}
	learn(root)
	calls := 0
	err := filepath.WalkDir(filepath.Join("..", "..", "llm"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		text := strings.ReplaceAll(string(data), "\r\n", "\n")
		code := []string{text}
		if filepath.Ext(p) == ".md" {
			code = nil
			for _, m := range append(fence.FindAllStringSubmatch(text, -1), codeSpan.FindAllStringSubmatch(fence.ReplaceAllString(text, ""), -1)...) {
				code = append(code, m[1])
			}
		}
		for _, c := range code {
			for _, m := range aFlag.FindAllStringSubmatch(c, -1) {
				if !flags[m[1]] {
					t.Errorf("%s: no command has --%s", p, m[1])
				}
			}
			if filepath.Ext(p) != ".md" {
				continue
			}
			for _, m := range aCall.FindAllStringSubmatch(c, -1) {
				calls++
				checkCall(t, root, p, strings.Fields(m[1]))
			}
		}
		return nil
	})
	if err != nil || calls < 10 {
		t.Errorf("%d commands found, %v", calls, err)
	}

	data, err := os.ReadFile(filepath.Join("..", "..", "llm", "skills", "apograph", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	head := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	if len(head) < 4 || head[0] != "---" || head[1] != "name: apograph" || !strings.HasPrefix(head[2], "description: ") || head[3] != "---" ||
		len(head[2]) > 1024 || strings.ContainsAny(head[2], "<>") {
		t.Errorf("the skill's header: %q", head[:min(4, len(head))])
	}
}

func checkCall(t *testing.T, root *cobra.Command, file string, args []string) {
	t.Helper()
	if args[0] == "<command>" {
		return
	}
	var words []string
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			break
		}
		words = append(words, a)
	}
	cmd, rest, err := root.Find(words)
	switch {
	case err != nil || cmd == root:
		t.Errorf("%s: apograph %s is no command", file, strings.Join(args, " "))
	case len(rest) > 0 && cmd.HasSubCommands():
		t.Errorf("%s: %s has no %s", file, cmd.CommandPath(), rest[0])
	}
	for _, m := range aFlag.FindAllStringSubmatch(strings.Join(args, " "), -1) {
		if cmd.Flags().Lookup(m[1]) == nil && cmd.InheritedFlags().Lookup(m[1]) == nil && m[1] != "help" {
			t.Errorf("%s: %s has no --%s", file, cmd.CommandPath(), m[1])
		}
	}
}
