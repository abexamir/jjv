package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/abexamir/jjv/internal/dataplane"
	"github.com/abexamir/jjv/internal/jjvconf"
)

const ruleUsage = "usage: jjv rule list | proxy|direct|block TARGET... | rm TARGET... | clear | default proxy|direct"

// cmdRule edits the split-routing rules; the first matching rule wins.
func cmdRule(args []string) error {
	s, err := jjvconf.LoadSettings()
	if err != nil {
		return err
	}
	if len(args) == 0 || args[0] == "list" {
		for _, r := range s.Rules {
			fmt.Printf("%-7s %s\n", r.Action, r.Target)
		}
		fmt.Printf("%-7s (everything else)\n", s.Default)
		return nil
	}
	if err := editRules(&s, args[0], args[1:]); err != nil {
		return err
	}
	if err := checkRules(s); err != nil {
		return err
	}
	if err := jjvconf.SaveSettings(s); err != nil {
		return err
	}
	fmt.Printf("saved%s\n", restartHint())
	return nil
}

func editRules(s *jjvconf.Settings, op string, targets []string) error {
	has := func(t string) bool {
		return slices.ContainsFunc(s.Rules, func(r jjvconf.Rule) bool { return r.Target == t })
	}
	drop := func(t string) {
		s.Rules = slices.DeleteFunc(s.Rules, func(r jjvconf.Rule) bool { return r.Target == t })
	}
	switch op {
	case "default":
		if len(targets) != 1 || (targets[0] != "proxy" && targets[0] != "direct") {
			return errors.New("usage: jjv rule default proxy|direct")
		}
		s.Default = targets[0]
	case "clear":
		s.Rules = []jjvconf.Rule{}
	case "rm":
		if len(targets) == 0 {
			return errors.New("usage: jjv rule rm TARGET...")
		}
		for _, t := range targets {
			if !has(t) {
				return fmt.Errorf("no such rule: %s", t)
			}
		}
		for _, t := range targets {
			drop(t)
		}
	case "proxy", "direct", "block":
		if len(targets) == 0 {
			return fmt.Errorf("usage: jjv rule %s TARGET...", op)
		}
		for _, t := range targets {
			if _, _, err := dataplane.RuleKind(t); err != nil {
				return err
			}
			drop(t)
			s.Rules = append(s.Rules, jjvconf.Rule{Action: op, Target: t})
		}
	default:
		return errors.New(ruleUsage)
	}
	return nil
}

// checkRules has the embedded core parse the rules, which catches unknown geo categories,
// missing geo data and bad regexps before they are saved. It needs no saved node.
func checkRules(s jjvconf.Settings) error {
	stub := jjvconf.Node{Name: "check", Outbound: map[string]any{"protocol": "freedom"}}
	conf, err := dataplane.BuildConfig(stub, s)
	if err != nil {
		return err
	}
	if err := dataplane.Validate(conf); err != nil {
		if slices.ContainsFunc(s.Rules, func(r jjvconf.Rule) bool { return strings.HasPrefix(r.Target, "geo") }) {
			return fmt.Errorf("%w\n(run `jjv geo` to download the geo data)", err)
		}
		return err
	}
	return nil
}
