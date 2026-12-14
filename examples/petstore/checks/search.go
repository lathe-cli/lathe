package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
)

type command struct {
	Path []string
}

type cli struct {
	binary string
	paths  map[string]bool
}

func (c cli) read(dst any, args ...string) {
	out, err := exec.Command(c.binary, args...).Output()
	if err != nil {
		log.Fatalf("%q %s failed: %v", c.binary, args[0], err)
	}
	if err := json.Unmarshal(out, dst); err != nil {
		log.Fatalf("%q %s returned invalid JSON: %v", c.binary, args[0], err)
	}
}

func loadCLI(binary string) cli {
	c := cli{binary: binary, paths: make(map[string]bool)}
	var catalog struct{ Commands []command }
	c.read(&catalog, "commands", "--json")
	for _, entry := range catalog.Commands {
		c.paths[strings.Join(entry.Path, " ")] = true
	}
	if len(c.paths) == 0 {
		log.Fatalf("%q has no visible commands", binary)
	}
	return c
}

type result struct {
	rank int
	top  []string
}

func (c cli) search(query, want string) result {
	var hits []struct {
		Command command
		Score   int
	}
	c.read(&hits, "search", "--json", "--limit", strconv.Itoa(len(c.paths)), "--", query)
	var r result
	for i, hit := range hits {
		path := strings.Join(hit.Command.Path, " ")
		if !c.paths[path] {
			log.Fatalf("%q returned a search result outside its catalog", c.binary)
		}
		if path == want {
			r.rank = i + 1
		}
		if i < 5 {
			r.top = append(r.top, fmt.Sprintf("#%d %q (%d)", i+1, path, hit.Score))
		}
	}
	return r
}

func (r result) position() string {
	if r.rank == 0 {
		return "unranked"
	}
	return fmt.Sprintf("#%d", r.rank)
}

func main() {
	log.SetFlags(0)
	if len(os.Args) != 3 && len(os.Args) != 4 {
		log.Fatal("Usage: go run ./checks/search.go <cli> <cases.csv> [previous-cli]")
	}
	data, err := os.ReadFile(os.Args[2])
	if err != nil {
		log.Fatal(err)
	}
	rows, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	if err != nil {
		log.Fatal(err)
	}
	if len(rows) < 2 || !slices.Equal(rows[0], []string{"query", "expected_command", "max_rank"}) {
		log.Fatal("Use the header query,expected_command,max_rank and at least one case.")
	}
	current := loadCLI(os.Args[1])
	var previous cli
	if len(os.Args) == 4 {
		previous = loadCLI(os.Args[3])
	}
	failed := 0
	for i, row := range rows[1:] {
		query, want := row[0], row[1]
		limit, err := strconv.Atoi(row[2])
		if err != nil || limit < 1 || strings.TrimSpace(query) == "" || strings.TrimSpace(want) == "" {
			log.Fatalf("Case %d needs a query, an expected command and a positive max_rank.", i+1)
		}
		now := current.search(query, want)
		position := now.position()
		var before result
		if previous.binary != "" {
			before = previous.search(query, want)
			position = before.position() + " -> " + position
		}
		reason := ""
		switch {
		case !current.paths[want]:
			reason = "command missing from the visible catalog"
		case len(now.top) == 0:
			reason = "no matches"
		case now.rank == 0:
			reason = "another command matched, but the expected command did not"
		case before.rank > 0 && now.rank > before.rank:
			reason = "rank dropped"
		case now.rank > limit:
			reason = "rank exceeds max_rank"
		}
		status := "PASS"
		if reason != "" {
			failed++
			status = "FAIL"
			reason = " " + reason
		}
		fmt.Printf("%s %q -> %q  %s (max %d)%s\n", status, query, want, position, limit, reason)
		if reason != "" && len(before.top) > 0 {
			fmt.Println("  Previous  " + strings.Join(before.top, "  "))
		}
		if len(now.top) > 0 {
			fmt.Println("  Current   " + strings.Join(now.top, "  "))
		}
	}
	fmt.Printf("%d of %d search cases failed.\n", failed, len(rows)-1)
	if failed > 0 {
		os.Exit(1)
	}
}
