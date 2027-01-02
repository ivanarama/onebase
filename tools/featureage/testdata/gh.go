// Fake gh for the CLI regression test.
package main

import (
	"fmt"
	"os"
	"strings"
)

func main() {
	path := os.Args[len(os.Args)-1]
	n := strings.TrimPrefix(path, "repos/ivanarama/onebase/issues/")
	state := "closed"
	switch n {
	case "1", "2":
	case "6":
		if os.Getenv("FEATUREAGE_TEST_MOVE_CATALOG") != "1" || os.Rename("remove-during-lookup.md", "moved.md") != nil {
			os.Exit(2)
		}
	case "7":
		revision := os.Getenv("FEATUREAGE_TEST_REVISION")
		if revision == "" || os.WriteFile("edit-during-lookup.md", []byte(revision), 0600) != nil {
			os.Exit(2)
		}
	case "3":
		state = "open"
	case "4":
		os.Exit(1)
	case "5":
		fmt.Print("bad JSON")
		return
	default:
		os.Exit(2)
	}
	fmt.Printf(`{"number":%s,"state":%q,"url":"https://api.github.com/%s"}`, n, state, path)
}
