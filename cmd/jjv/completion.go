package main

import (
	"errors"
	"fmt"
	"strings"
)

// subcommands maps each public command to the words that can follow it.
var subcommands = []struct{ name, next string }{
	{"login", ""}, {"whoami", ""}, {"logout", ""}, {"servers", ""}, {"ping", ""}, {"connect", "--fastest"}, {"up", ""},
	{"down", ""}, {"restart", ""}, {"mode", "proxy tun"}, {"status", ""}, {"test", ""}, {"use", ""}, {"nodes", ""},
	{"rule", "list proxy direct block rm clear default"}, {"bundle", "export import"}, {"geo", ""},
	{"autostart", "on off"}, {"env", ""}, {"bootstrap", ""}, {"update", ""},
	{"completion", "bash zsh fish"}, {"version", ""}, {"help", ""},
}

const savedNodes = `jjv nodes 2>/dev/null | awk '$NF !~ /\)$/ {print $NF}'`

// cmdCompletion prints a completion script for the given shell.
func cmdCompletion(args []string) error {
	if len(args) == 1 {
		if script := completionScript(args[0]); script != "" {
			fmt.Print(script)
			return nil
		}
	}
	return errors.New("usage: jjv completion bash|zsh|fish")
}

func completionScript(shell string) string {
	var names []string
	var b strings.Builder
	for _, c := range subcommands {
		names = append(names, c.name)
	}
	all := strings.Join(names, " ")
	switch shell {
	case "bash":
		fmt.Fprintf(&b, "_jjv() {\n  local cur=\"${COMP_WORDS[COMP_CWORD]}\" words=\"\"\n"+
			"  if [ \"$COMP_CWORD\" -eq 1 ]; then\n    words=%q\n"+
			"  elif [ \"$COMP_CWORD\" -eq 2 ]; then\n    case \"${COMP_WORDS[1]}\" in\n", all)
		for _, c := range subcommands {
			if c.next != "" {
				fmt.Fprintf(&b, "      %s) words=%q ;;\n", c.name, c.next)
			}
		}
		fmt.Fprintf(&b, "      use) words=\"$(%s)\" ;;\n    esac\n  fi\n"+
			"  COMPREPLY=($(compgen -W \"$words\" -- \"$cur\"))\n}\ncomplete -o default -F _jjv jjv\n", savedNodes)
	case "zsh":
		fmt.Fprintf(&b, "#compdef jjv\n_jjv() {\n  if (( CURRENT == 2 )); then\n    compadd -- %s\n"+
			"  elif (( CURRENT == 3 )); then\n    case $words[2] in\n", all)
		for _, c := range subcommands {
			if c.next != "" {
				fmt.Fprintf(&b, "      %s) compadd -- %s ;;\n", c.name, c.next)
			}
		}
		fmt.Fprintf(&b, "      use) compadd -- ${(f)\"$(%s)\"} ;;\n    esac\n"+
			"  else\n    _files\n  fi\n}\n"+
			"if [ \"$funcstack[1]\" = _jjv ]; then _jjv \"$@\"; else compdef _jjv jjv; fi\n", savedNodes)
	case "fish":
		fmt.Fprintf(&b, "complete -c jjv -n __fish_use_subcommand -f -a %q\n", all)
		for _, c := range subcommands {
			if c.next != "" {
				fmt.Fprintf(&b, "complete -c jjv -n '__fish_seen_subcommand_from %s; and test (count (commandline -opc)) -eq 2' -f -a %q\n", c.name, c.next)
			}
		}
		fmt.Fprintf(&b, "complete -c jjv -n '__fish_seen_subcommand_from use' -f -a \"(%s)\"\n",
			strings.ReplaceAll(savedNodes, "$", `\$`))
	}
	return b.String()
}
