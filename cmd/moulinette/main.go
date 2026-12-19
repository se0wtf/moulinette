// Command moulinette is the single-binary entry point.
//
// Usage:
//
//	moulinette -config <path> -validate   # validate config and exit
//	moulinette -config <path> -serve      # start web UI (Phase 4)
//	moulinette -config <path> sync        # run a sync pass (Phase 2/3)
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/se0wtf/moulinette/internal/config"
)

func main() {
	configPath := flag.String("config", "", "path to YAML config file (required)")
	validate := flag.Bool("validate", false, "validate config and exit")
	serve := flag.Bool("serve", false, "start the web server (Phase 4, not yet implemented)")
	flag.Parse()

	if *configPath == "" {
		fmt.Fprintln(os.Stderr, "error: -config <path> is required")
		flag.Usage()
		os.Exit(2)
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	if err := cfg.Validate(); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	if *validate {
		fmt.Printf("config OK: %s\n", *configPath)
		os.Exit(0)
	}

	if *serve {
		fmt.Fprintln(os.Stderr, "error: -serve is not yet implemented (Phase 4)")
		os.Exit(1)
	}

	// No mode flag: show usage.
	flag.Usage()
	os.Exit(2)
}
