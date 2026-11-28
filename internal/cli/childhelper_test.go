package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

// childHelperSrc is the wrapped command the run tests execute. It is an ordinary
// compiled program, so the run, display, retrieval and diagnosis scenarios execute on
// every platform awa ships for rather than only where /bin/sh and /bin/echo exist.
// It is driven only by its argv: a wrapped command sees awa's sanitized environment,
// so an environment switch would not reach it.
//
//	echo WORD...        print the words joined by spaces, then exit 0
//	out TEXT            print TEXT on stdout
//	err TEXT            print TEXT on stderr
//	append PATH TEXT    append TEXT and a newline to PATH, creating it
//	chmod PATH MODE     set PATH's permission bits to the octal MODE
//	exit N              exit with status N once every operation has run
//
// With no arguments it does nothing and exits 0, as true does.
const childHelperSrc = `package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

func main() {
	args := os.Args[1:]
	if len(args) > 0 && args[0] == "echo" {
		fmt.Println(strings.Join(args[1:], " "))
		return
	}
	code := 0
	need := func(i, n int) {
		if i+n >= len(args) {
			fmt.Fprintf(os.Stderr, "child helper: %s needs %d argument(s)\n", args[i], n)
			os.Exit(2)
		}
	}
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "out":
			need(i, 1)
			fmt.Println(args[i+1])
			i++
		case "err":
			need(i, 1)
			fmt.Fprintln(os.Stderr, args[i+1])
			i++
		case "append":
			need(i, 2)
			f, err := os.OpenFile(args[i+1], os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
			if err == nil {
				_, err = fmt.Fprintln(f, args[i+2])
				if cerr := f.Close(); err == nil {
					err = cerr
				}
			}
			if err != nil {
				fmt.Fprintln(os.Stderr, "child helper:", err)
				os.Exit(1)
			}
			i += 2
		case "chmod":
			need(i, 2)
			mode, err := strconv.ParseUint(args[i+2], 8, 32)
			if err == nil {
				err = os.Chmod(args[i+1], os.FileMode(mode))
			}
			if err != nil {
				fmt.Fprintln(os.Stderr, "child helper:", err)
				os.Exit(1)
			}
			i += 2
		case "exit":
			need(i, 1)
			n, err := strconv.Atoi(args[i+1])
			if err != nil {
				fmt.Fprintln(os.Stderr, "child helper:", err)
				os.Exit(2)
			}
			code = n
			i++
		default:
			fmt.Fprintf(os.Stderr, "child helper: unknown operation %q\n", args[i])
			os.Exit(2)
		}
	}
	os.Exit(code)
}
`

var (
	childHelperOnce sync.Once
	childHelperBin  string
	childHelperErr  error
)

// childHelper builds the wrapped-command helper once per test binary and returns its
// absolute path.
func childHelper(t *testing.T) string {
	t.Helper()
	childHelperOnce.Do(func() {
		dir, err := os.MkdirTemp(scratchDir, "child-helper-*")
		if err != nil {
			childHelperErr = err
			return
		}
		src := filepath.Join(dir, "main.go")
		if err := os.WriteFile(src, []byte(childHelperSrc), 0o644); err != nil {
			childHelperErr = err
			return
		}
		name := "child"
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		childHelperBin = filepath.Join(dir, name)
		build := exec.Command("go", "build", "-o", childHelperBin, src)
		build.Dir = dir
		build.Stderr = os.Stderr
		childHelperErr = build.Run()
	})
	if childHelperErr != nil {
		t.Fatalf("building the child helper: %v", childHelperErr)
	}
	return childHelperBin
}

// child returns the helper's argv for ops, ready to follow "--".
func child(t *testing.T, ops ...string) []string {
	t.Helper()
	return append([]string{childHelper(t)}, ops...)
}

// childLines prints line1..line5 on stdout and exits 0.
func childLines(t *testing.T) []string {
	t.Helper()
	return child(t, "out", "line1", "out", "line2", "out", "line3", "out", "line4", "out", "line5")
}
