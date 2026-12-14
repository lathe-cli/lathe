package searchcheck

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

type command struct {
	Path []string
}

type binary struct {
	name  string
	paths map[string]bool
}

func Run(ctx context.Context, cases []Case, currentPath, baselinePath string) (Report, error) {
	current, err := openBinary(ctx, currentPath)
	if err != nil {
		return Report{}, fmt.Errorf("current CLI: %w", err)
	}
	var baseline binary
	if baselinePath != "" {
		baseline, err = openBinary(ctx, baselinePath)
		if err != nil {
			return Report{}, fmt.Errorf("baseline CLI: %w", err)
		}
	}
	var report Report
	for i, c := range cases {
		now, err := current.search(ctx, c)
		if err != nil {
			return Report{}, fmt.Errorf("case %d, current CLI: %w", i+1, err)
		}
		check := result{Case: c, Current: now}
		if baselinePath != "" {
			before, err := baseline.search(ctx, c)
			if err != nil {
				return Report{}, fmt.Errorf("case %d, baseline CLI: %w", i+1, err)
			}
			check.Baseline = &before
		}
		check.Failure = check.failure()
		if check.Failure != "" {
			report.Failed++
		}
		report.Cases = append(report.Cases, check)
	}
	return report, nil
}

func (b binary) read(ctx context.Context, dst any, args ...string) error {
	out, err := exec.CommandContext(ctx, b.name, args...).Output()
	if err != nil {
		return fmt.Errorf("run %q %s: %w", b.name, args[0], err)
	}
	if err := json.Unmarshal(out, dst); err != nil {
		return fmt.Errorf("%q %s returned invalid JSON", b.name, args[0])
	}
	return nil
}

func openBinary(ctx context.Context, name string) (binary, error) {
	b := binary{name: name, paths: make(map[string]bool)}
	var catalog struct{ Commands []command }
	if err := b.read(ctx, &catalog, "commands", "--json"); err != nil {
		return binary{}, err
	}
	for _, entry := range catalog.Commands {
		path := strings.Join(entry.Path, " ")
		if strings.TrimSpace(path) == "" || b.paths[path] {
			return binary{}, fmt.Errorf("%q returned an empty or duplicate command path", name)
		}
		b.paths[path] = true
	}
	if len(b.paths) == 0 {
		return binary{}, fmt.Errorf("%q has no visible commands", name)
	}
	return b, nil
}

func (b binary) search(ctx context.Context, c Case) (ranking, error) {
	var hits []struct {
		Command command
		Score   *int
	}
	if err := b.read(ctx, &hits, "search", "--json", "--limit", strconv.Itoa(len(b.paths)), "--", c.Query); err != nil {
		return ranking{}, err
	}
	if hits == nil {
		return ranking{}, fmt.Errorf("%q search did not return an array", b.name)
	}
	r := ranking{present: b.paths[c.ExpectedCommand]}
	seen := make(map[string]bool, len(hits))
	for i, hit := range hits {
		path := strings.Join(hit.Command.Path, " ")
		if !b.paths[path] || seen[path] || hit.Score == nil {
			return ranking{}, fmt.Errorf("%q returned an invalid search result at rank %d", b.name, i+1)
		}
		seen[path] = true
		if path == c.ExpectedCommand {
			r.Rank = i + 1
		}
		if i < 5 {
			r.Top = append(r.Top, candidate{Path: path, Score: *hit.Score})
		}
	}
	return r, nil
}
