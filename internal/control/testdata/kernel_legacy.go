// A local-only version-probe fixture for TestKernelLinuxLifecycle. It cannot
// open a listener, read configuration, or forward traffic.
package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) != 2 {
		os.Exit(2)
	}
	switch os.Args[1] {
	case "--version":
		fmt.Println("realm 2.9.5 (test fixture)")
	case "-V":
		fmt.Println("gost 3.3.2 (test fixture)")
	default:
		os.Exit(2)
	}
}
