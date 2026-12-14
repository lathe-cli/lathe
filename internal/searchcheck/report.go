package searchcheck

import (
	"fmt"
	"io"
	"strings"
)

type candidate struct {
	Path  string
	Score int
}

type ranking struct {
	Rank    int
	Top     []candidate
	present bool
}

func (r ranking) position() string {
	if r.Rank == 0 {
		return "unranked"
	}
	return fmt.Sprintf("#%d", r.Rank)
}

type result struct {
	Case
	Current  ranking
	Baseline *ranking
	Failure  string
}

func (r result) failure() string {
	switch {
	case !r.Current.present:
		return "command missing from the visible catalog"
	case len(r.Current.Top) == 0:
		return "no matches"
	case r.Current.Rank == 0:
		return "expected command did not match"
	case r.Baseline != nil && r.Baseline.Rank > 0 && r.Current.Rank > r.Baseline.Rank:
		return "rank dropped"
	case r.Current.Rank > r.MaxRank:
		return "rank exceeds max_rank"
	}
	return ""
}

type Report struct {
	Failed int
	Cases  []result
}

func (r Report) WriteText(out io.Writer) error {
	var text strings.Builder
	for _, c := range r.Cases {
		status, position := "PASS", c.Current.position()
		if c.Baseline != nil {
			position = c.Baseline.position() + " -> " + position
		}
		if c.Failure != "" {
			status = "FAIL"
		}
		fmt.Fprintf(&text, "%s %q -> %q  %s (max %d)", status, c.Query, c.ExpectedCommand, position, c.MaxRank)
		if c.Failure != "" {
			fmt.Fprintf(&text, "  %s", c.Failure)
		}
		text.WriteByte('\n')
		if c.Failure != "" && c.Baseline != nil {
			writeCandidates(&text, "Previous", c.Baseline.Top)
		}
		writeCandidates(&text, "Current", c.Current.Top)
	}
	fmt.Fprintf(&text, "%d of %d search cases failed.\n", r.Failed, len(r.Cases))
	_, err := io.WriteString(out, text.String())
	return err
}

func writeCandidates(text *strings.Builder, label string, top []candidate) {
	if len(top) == 0 {
		return
	}
	fmt.Fprintf(text, "  %-8s", label)
	for i, hit := range top {
		fmt.Fprintf(text, "  #%d %q (%d)", i+1, hit.Path, hit.Score)
	}
	text.WriteByte('\n')
}
