// Command deploy is the in-repo deployment lever for the three-service stack.
// It renders the out-of-repo Compose templates, validates the artifact and the
// shared lock volume, checks the recovery summary and updates one service
// without touching the others. Every check exits non-zero on a missing,
// restricted or failed state; HTTP 200 alone never passes.
package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "image":
		err = runImage(os.Args[2:])
	case "compose":
		err = runCompose(os.Args[2:])
	case "volume":
		err = runVolume(os.Args[2:])
	case "recovery":
		err = runRecovery(os.Args[2:])
	case "handoff":
		err = runHandoff(os.Args[2:])
	case "update-service":
		err = runUpdateService(os.Args[2:])
	case "self-test":
		err = runSelfTest(os.Args[2:])
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "deploy: "+err.Error())
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `usage:
  deploy image check --image <ref>
  deploy compose render --out <dir> --sha <sha> [options]
  deploy compose check --files <f1,f2,...> [--services <s1,s2,...>]
  deploy volume init --dir <dir> --volume-id <id> --deployment <id> [--deployment <id>...]
  deploy volume check --dir <dir> --volume-id <id> --deployment <id> [--deployment <id>...]
  deploy handoff --dir <dir> --account-key <key> --from <id> --to <id> --handoff-id <id> --evidence <file>
  deploy recovery check --url <url> [--token <token>] [--timeout 10s]
  deploy update-service --compose-files <f1,f2> --project <name> --service <svc> --new-image <ref> [--write-image-to <file>] [--coordinated] [--dry-run]
  deploy self-test
`)
}
