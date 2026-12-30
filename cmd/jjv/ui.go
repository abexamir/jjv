package main

import (
	"fmt"
	"os"
	"runtime"
	"time"

	"golang.org/x/term"
)

const (
	bold   = "1"
	dim    = "2"
	red    = "31"
	green  = "32"
	yellow = "33"
)

var colors = term.IsTerminal(int(os.Stdout.Fd())) && os.Getenv("NO_COLOR") == "" &&
	os.Getenv("TERM") != "dumb" && (runtime.GOOS != "windows" || os.Getenv("WT_SESSION") != "")

// paint colors s when stdout is a terminal. Pad s first: the codes have no width.
func paint(code, s string) string {
	if !colors {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

// working shows a spinner on a terminal until the returned function is called.
func working(what string) (stop func()) {
	if !colors || !term.IsTerminal(int(os.Stderr.Fd())) {
		return func() {}
	}
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		frames := []rune("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏")
		for i := 0; ; i++ {
			fmt.Fprintf(os.Stderr, "\r\x1b[K%s %s", paint(green, string(frames[i%len(frames)])), what)
			select {
			case <-quit:
				fmt.Fprint(os.Stderr, "\r\x1b[K")
				return
			case <-time.After(80 * time.Millisecond):
			}
		}
	}()
	return func() { close(quit); <-done }
}

func latency(d time.Duration) string {
	s := fmt.Sprintf("%5d ms", d.Milliseconds())
	switch {
	case d < 300*time.Millisecond:
		return paint(green, s)
	case d < 800*time.Millisecond:
		return paint(yellow, s)
	}
	return paint(red, s)
}
