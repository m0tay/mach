package main

import (
	"fmt"
	"os"

	"github.com/m0tay/mach/internal/version"
)

func main() {
	if len(os.Args) == 2 && (os.Args[1] == "version" || os.Args[1] == "--version") {
		fmt.Printf("mach-agent %s\n", version.Version)
		return
	}
	fmt.Fprintln(os.Stderr, "guest agent transport is not implemented yet")
	os.Exit(5)
}
