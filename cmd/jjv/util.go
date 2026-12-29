package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"

	"golang.org/x/term"
)

// readPasswordHidden prompts on the terminal without echoing the password.
func readPasswordHidden(prompt string) (string, error) {
	fmt.Fprint(os.Stderr, prompt)
	b, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	return string(b), err
}

// trace fetches Cloudflare's trace endpoint, optionally through a proxy, and returns
// "ip (location)" plus whether it succeeded. An empty proxy bypasses any ambient proxy.
func trace(proxy string) (string, bool) {
	args := []string{"-sS", "-m", "20", "--noproxy", "*"}
	if proxy != "" {
		args = []string{"-sS", "-m", "20", "-x", proxy}
	}
	args = append(args, "https://www.cloudflare.com/cdn-cgi/trace")
	out, err := exec.Command("curl", args...).Output()
	if err != nil {
		return fmt.Sprintf("failed: %s", strings.TrimSpace(err.Error())), false
	}
	ip, loc := "", ""
	for _, line := range strings.Split(string(out), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			switch k {
			case "ip":
				ip = v
			case "loc":
				loc = v
			}
		}
	}
	if ip == "" {
		return "failed: no response", false
	}
	return fmt.Sprintf("%s (%s)", ip, loc), true
}
