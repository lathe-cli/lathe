package searchcheck

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/lathe-cli/lathe/internal/testutil"
)

func TestCaseFiles(t *testing.T) {
	dir := t.TempDir()
	want := Case{Query: "browse pets", ExpectedCommand: "pets list", MaxRank: 2}
	for name, data := range map[string]string{
		"search.yaml": "cases:\n  - query: browse pets\n    expected_command: pets list\n    max_rank: 2\n",
		"search.json": `{"cases":[{"query":"browse pets","expected_command":"pets list","max_rank":2}]}`,
	} {
		path := filepath.Join(dir, name)
		testutil.NoError(t, os.WriteFile(path, []byte(data), 0600))
		got, err := Load(path)
		testutil.NoError(t, err)
		testutil.Require(t, len(got) == 1 && got[0] == want, "%s loaded as %v", name, got)
	}
}

func TestRejectAmbiguousCases(t *testing.T) {
	dir := t.TempDir()
	for _, ext := range []string{".yml", ".json"} {
		path := filepath.Join(dir, "search"+ext)
		for _, data := range []string{
			`{"cases":[]}`,
			`{"cases":[{"query":"pets","expected_command":"pets list","max_rank":1.9}]}`,
			`{"cases":[{"query":"pets","expected_command":"pets list","max_rank":1,"max_rank":5}]}`,
			`{"cases":[{"query":"pets","expected_command":"pets list","max_rank":1,"rank":5}]}`,
		} {
			testutil.NoError(t, os.WriteFile(path, []byte(data), 0600))
			_, err := Load(path)
			testutil.Check(t, err != nil, "%s accepted %s", ext, data)
		}
	}
}

func TestRankThresholdAndBaseline(t *testing.T) {
	current := ranking{present: true, Rank: 2, Top: []candidate{{Path: "pets get"}, {Path: "pets list"}}}
	for _, tc := range []struct {
		limit    int
		previous *ranking
		pass     bool
	}{
		{1, nil, false},
		{2, nil, true},
		{3, &ranking{Rank: 1}, false},
		{3, &ranking{Rank: 2}, true},
		{3, &ranking{}, true},
		{1, &ranking{Rank: 3}, false},
	} {
		r := result{Case: Case{MaxRank: tc.limit}, Current: current, Baseline: tc.previous}
		testutil.Check(t, (r.failure() == "") == tc.pass, "rank 2, limit %d, previous %+v: %q", tc.limit, tc.previous, r.failure())
	}
}
