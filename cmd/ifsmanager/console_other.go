//go:build !windows

package main

import (
	"fmt"
	"os"
)

func setupConsole() bool { return true }

func fatalBox(title, msg string) { fmt.Fprintf(os.Stderr, "%s: %s\n", title, msg) }
