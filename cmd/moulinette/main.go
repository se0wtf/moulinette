// Command moulinette is the single-binary entry point.
//
// Usage:
//
//	moulinette -config <path> -validate          # validate config and exit
//	moulinette -config <path> -serve             # start web UI (Phase 4)
//	moulinette -config <path> sync --dry-run     # print sync plan (Phase 2)
//	moulinette -config <path> sync               # execute sync (Phase 3)
package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/se0wtf/moulinette/internal/config"
	"github.com/se0wtf/moulinette/internal/metadata"
	"github.com/se0wtf/moulinette/internal/server"
	"github.com/se0wtf/moulinette/internal/sync"
	"github.com/se0wtf/moulinette/internal/transcode"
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
		bind := cfg.Settings.WebBind
		if bind == "" {
			bind = "127.0.0.1"
		}
		port := cfg.Settings.WebPort
		if port == 0 {
			port = 8080
		}

		state := server.NewState(cfg, *configPath)
		srv, err := server.NewServer(state, bind, port)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}

		fmt.Printf("moulinette web UI: http://%s:%d\n", bind, port)
		if err := srv.Start(); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	// Subcommand handling.
	args := flag.Args()
	if len(args) > 0 && args[0] == "sync" {
		dryRun := false
		for _, a := range args[1:] {
			if a == "--dry-run" {
				dryRun = true
			}
		}
		runSync(cfg, dryRun)
		return
	}

	// No mode flag: show usage.
	flag.Usage()
	os.Exit(2)
}

func runSync(cfg *config.Config, dryRun bool) {
	exiftool := metadata.NewExifTool("")
	if err := exiftool.CheckVersion(); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	planner := sync.NewPlanner(cfg, exiftool)
	plan, err := planner.BuildPlan()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	printPlan(plan, dryRun)

	if dryRun {
		return
	}

	// Execute the plan.
	fmt.Println()
	fmt.Println("=== Executing ===")
	fmt.Println()

	executor := transcode.NewExecutor(cfg)
	executor.OnTranscodeStart = func(file string) {
		fmt.Printf("  [start]    %s\n", file)
	}
	executor.OnTranscodeDone = func(file string, duration time.Duration, err error) {
		if err != nil {
			fmt.Printf("  [fail]     %s (%v)\n", file, err)
		} else {
			fmt.Printf("  [done]     %s (%s)\n", file, duration.Round(time.Millisecond))
		}
	}
	executor.OnDelete = func(path string) {
		fmt.Printf("  [delete]   %s\n", path)
	}
	executor.OnLog = func(msg string) {
		fmt.Printf("  [log]      %s\n", msg)
	}

	// Clean up stale temp files before starting.
	for _, dest := range cfg.Destinations {
		destPath := cfg.ResolvePath(dest.Path)
		executor.CleanupTempFiles(destPath)
	}

	result, err := executor.Execute(plan, false)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	fmt.Println()
	fmt.Printf("=== Result ===\n")
	fmt.Printf("  Transcoded: %d\n", result.Transcoded)
	fmt.Printf("  Failed:     %d\n", result.Failed)
	fmt.Printf("  Deleted:    %d\n", result.Deleted)
	fmt.Printf("  Skipped:    %d\n", result.Skipped)
	if len(result.Errors) > 0 {
		fmt.Printf("\nErrors:\n")
		for _, e := range result.Errors {
			fmt.Printf("  ! %s\n", e)
		}
	}
}

func printPlan(plan *sync.SyncPlan, dryRun bool) {
	mode := "EXECUTE"
	if dryRun {
		mode = "DRY-RUN"
	}
	fmt.Printf("=== Sync Plan (%s) ===\n\n", mode)

	// Destination statuses.
	fmt.Println("Destinations:")
	for _, ds := range plan.DestStatuses {
		status := "ONLINE "
		if !ds.Online {
			status = "OFFLINE"
		}
		fmt.Printf("  %s %s", status, ds.Name)
		if ds.Reason != "" {
			fmt.Printf(" (%s)", ds.Reason)
		}
		fmt.Println()
	}
	fmt.Println()

	// File plans.
	fmt.Printf("Files: %d transcode, %d skip, %d errors\n",
		plan.TranscodeCount(), countAction(plan, sync.ActionSkip), plan.ErrorCount())
	for _, fp := range plan.FilePlans {
		switch fp.Action {
		case sync.ActionTranscode:
			rule := fp.RuleName
			if rule == "" {
				rule = "default"
			}
			fmt.Printf("  [transcode] %s → %s:%s (rule: %s", fp.SourceRel, fp.DestName, fp.OutputRel, rule)
			if fp.Params.ApplyLUT != "" {
				fmt.Printf(", lut")
			}
			if fp.Params.ApplyDenoise {
				fmt.Printf(", denoise")
			}
			fmt.Println(")")
		case sync.ActionSkip:
			fmt.Printf("  [skip]      %s → %s (%s)\n", fp.SourceRel, fp.DestName, fp.Reason)
		case sync.ActionError:
			fmt.Printf("  [error]     %s → %s (%s)\n", fp.SourceRel, fp.DestName, fp.Reason)
		}
	}
	fmt.Println()

	// Deletions.
	if len(plan.Deletes) > 0 {
		fmt.Printf("Deletions: %d\n", len(plan.Deletes))
		for _, d := range plan.Deletes {
			fmt.Printf("  [delete]    %s:%s\n", d.DestName, d.RelPath)
		}
		if plan.MassDeleteRequired {
			fmt.Println("  *** MASS DELETE — confirmation required ***")
		}
		fmt.Println()
	}

	// Warnings.
	if len(plan.Warnings) > 0 {
		fmt.Println("Warnings:")
		for _, w := range plan.Warnings {
			fmt.Printf("  ! %s\n", w)
		}
		fmt.Println()
	}
}

func countAction(plan *sync.SyncPlan, action sync.Action) int {
	n := 0
	for _, fp := range plan.FilePlans {
		if fp.Action == action {
			n++
		}
	}
	return n
}
