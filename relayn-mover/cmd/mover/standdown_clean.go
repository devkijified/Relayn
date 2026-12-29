package main

// The stand-down's detached finisher.
//
// A standing-down Host cannot remove its own running exe or
// the log file it still holds open, so the last act is to hand
// a small plan to a detached copy of this same exe (the
// "standdown-clean" subcommand, dispatched in main.go): it
// waits for the Host process to exit, then removes the planned
// files and folders, then itself and the plan. The plan rides a
// JSON file in the temp dir, never in the home it empties.

import (
	"encoding/json"
	"log"
	"os"
	"time"
)

// standDownPlan is the cleaner's work order.
type standDownPlan struct {
	PID   int      `json:"pid"`
	Files []string `json:"files"`
	Dirs  []string `json:"dirs"`
}

// writeStandDownPlan persists the plan for this process and
// returns its path.
func writeStandDownPlan(files []string, dirs []string) (string, error) {
	plan := standDownPlan{PID: os.Getpid(), Files: files, Dirs: dirs}
	raw, err := json.Marshal(plan)
	if err != nil {
		return "", err
	}
	path := standDownPlanPath()
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return "", err
	}
	return path, nil
}

// runStandDownCleaner executes one plan file. It is the whole
// standdown-clean subcommand: wait for the named process to be
// gone (bounded), remove the files, remove the folders, remove
// the plan. Every step is best-effort and quiet: the Host that
// ordered this has already logged the verdict.
func runStandDownCleaner(planPath string) int {
	raw, err := os.ReadFile(planPath)
	if err != nil {
		return 1
	}
	var plan standDownPlan
	if err := json.Unmarshal(raw, &plan); err != nil {
		_ = os.Remove(planPath)
		return 1
	}
	if plan.PID > 0 {
		waitForProcessExit(plan.PID, 60*time.Second)
	}
	for _, f := range plan.Files {
		if f != "" {
			_ = os.Remove(f)
		}
	}
	for _, d := range plan.Dirs {
		if d != "" {
			_ = os.RemoveAll(d)
		}
	}
	_ = os.Remove(planPath)
	log.Printf("standdown-clean: removed the retired Host's files for process %d", plan.PID)
	return 0
}
