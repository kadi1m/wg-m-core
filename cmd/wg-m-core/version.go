package main

import (
	"fmt"
	"regexp"
	"runtime"
	"strconv"

	wgmcore "github.com/kadi1m/wg-m-core"
)

// version is set when a release is built.
var version = "dev"

var releaseRe = regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)$`)

// olderVersion compares two releases. Anything else, such as "dev", is never
// older.
func olderVersion(a, b string) bool {
	x, y := releaseRe.FindStringSubmatch(a), releaseRe.FindStringSubmatch(b)
	if x == nil || y == nil {
		return false
	}
	for i := 1; i < len(x); i++ {
		m, _ := strconv.Atoi(x[i])
		n, _ := strconv.Atoi(y[i])
		if m != n {
			return m < n
		}
	}
	return false
}

func showVersion() { fmt.Printf("wg-m-core %s (%s, %s)\n", version, runtime.GOARCH, runtime.Version()) }

func showLicenses() error {
	for _, f := range []string{"LICENSE", "THIRD_PARTY_LICENSES.txt"} {
		b, err := wgmcore.Files.ReadFile(f)
		if err != nil {
			return err
		}
		fmt.Printf("%s\n\n", b)
	}
	return nil
}

func printCompose(name string) error {
	b, err := wgmcore.Files.ReadFile("deploy/" + name + ".compose.yml")
	if err != nil {
		return fmt.Errorf("there is a compose file for: hub, node, sidecar")
	}
	fmt.Print(string(b))
	return nil
}
