package main

import (
	_ "embed"
	"strings"
)

// VERSION is the one place the version is written. A push to main that changes
// it releases that version (see .github/workflows/release.yml).
//
//go:embed VERSION
var versionFile string

func version() string { return strings.TrimSpace(versionFile) }

func isVersionCommand(args []string) bool {
	return len(args) == 1 && (args[0] == "version" || args[0] == "--version")
}
