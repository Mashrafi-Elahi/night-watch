// Command replay plays a night file against a base URL and prints the diff.
//
//	go run ./cmd/replay https://<host> spec/Night_Watch_Night_0.json
package main

import (
	"fmt"
	"os"
	"time"

	"github.com/Mashrafi-Elahi/night-watch/internal/replay"
)

func main() {
	if len(os.Args) < 3 {
		fmt.Println("usage: replay <base-url> <night.json>...")
		os.Exit(2)
	}
	fail := false
	for _, f := range os.Args[2:] {
		rep, err := replay.Run(os.Args[1], f, fmt.Sprintf("-r%d", time.Now().UnixNano()))
		if err != nil {
			fmt.Println(f, "error:", err)
			fail = true
			continue
		}
		fmt.Printf("%s: %d/%d exact\n", f, rep.Passed, rep.Total)
		for _, d := range rep.Diffs {
			fmt.Println("  ", d)
		}
		if rep.Passed != rep.Total {
			fail = true
		}
	}
	if fail {
		os.Exit(1)
	}
}
