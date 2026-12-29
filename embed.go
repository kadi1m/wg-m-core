// Package wgmcore holds the files that travel inside the program, so that they
// always match it. The program itself is in cmd/wg-m-core.
package wgmcore

import "embed"

//go:embed LICENSE THIRD_PARTY_LICENSES.txt deploy/*.compose.yml
var Files embed.FS

// JoinSh and JoinPs1 are what a new machine runs to join.
var (
	//go:embed scripts/join.sh
	JoinSh string
	//go:embed scripts/join.ps1
	JoinPs1 string
)
