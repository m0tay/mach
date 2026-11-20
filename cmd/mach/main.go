package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/m0tay/mach/internal/version"
)

func main() {
	name := filepath.Base(os.Args[0])
	if name == "machctl" && len(os.Args) == 2 && (os.Args[1] == "version" || os.Args[1] == "--version") {
		fmt.Printf("machctl %s\n", version.Version)
		return
	}
	if len(os.Args) == 2 && (os.Args[1] == "version" || os.Args[1] == "--version") {
		fmt.Printf("mach %s\n", version.Version)
		return
	}
	fmt.Fprintln(os.Stderr, "Go runtime foundation only; continue the port from docs/GO_PORT_PLAN.md")
	os.Exit(5)
}
