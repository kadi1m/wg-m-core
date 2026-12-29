package main

import (
	"embed"
	"fmt"
	"runtime"
)

// version is set when a release is built.
var version = "dev"

// The compose files travel inside the image, so they always match it.
//
//go:embed LICENSE THIRD_PARTY_LICENSES.txt deploy/*.compose.yml
var files embed.FS

func showVersion() { fmt.Printf("wg-m-core %s (%s, %s)\n", version, runtime.GOARCH, runtime.Version()) }

func showLicenses() error {
	for _, f := range []string{"LICENSE", "THIRD_PARTY_LICENSES.txt"} {
		b, err := files.ReadFile(f)
		if err != nil {
			return err
		}
		fmt.Printf("%s\n\n", b)
	}
	return nil
}

func printCompose(name string) error {
	b, err := files.ReadFile("deploy/" + name + ".compose.yml")
	if err != nil {
		return fmt.Errorf("there is a compose file for: hub, node, sidecar")
	}
	fmt.Print(string(b))
	return nil
}
