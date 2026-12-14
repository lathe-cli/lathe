package runtime

import (
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/spf13/cobra"
)

func SearchCatalog(root *cobra.Command, query string, opts SearchOptions) []SearchResult {
	limit := opts.Limit
	if limit <= 0 {
		limit = DefaultSearchLimit
	}
	tokens := searchTokens(query)
	if len(tokens) == 0 {
		return []SearchResult{}
	}
	stems := stemTokens(tokens)
	fullQuery := strings.ToLower(query)
	normalizedQuery := normalizeSearchText(query)
	results := make([]SearchResult, 0)
	for _, cmd := range BuildCatalog(root, opts.CatalogOptions).Commands {
		view := newSearchView(cmd)
		score, ok := scoreCatalogCommand(view, tokens, stems, fullQuery, normalizedQuery)
		if !ok {
			continue
		}
		results = append(results, SearchResult{Score: score, Command: cmd})
	}
	sort.Slice(results, func(i, j int) bool {
		if results[i].Score != results[j].Score {
			return results[i].Score > results[j].Score
		}
		readI, readJ := results[i].Command.Mutation == MutationRead, results[j].Command.Mutation == MutationRead
		if readI != readJ {
			return readI
		}
		return slices.Compare(results[i].Command.Path, results[j].Command.Path) < 0
	})
	if len(results) > limit {
		results = results[:limit]
	}
	return results
}

type matchKind int

const (
	matchNone matchKind = iota
	matchSubstring
	matchTypo
	matchStemPrefix
	matchStemExact
	matchPrefix
	matchExact
)

const minPrefixMatchLen = 2

const minStemPrefixMatchLen = 3

type searchField struct {
	tokens []string
	stems  []string
	weight int
}

type searchView struct {
	name        searchField
	path        searchField
	identity    []searchField
	descriptive []searchField
	fullPath    string
	use         string
	operationID string
	aliases     []string
}

func newSearchView(cmd CatalogCommand) searchView {
	path := strings.Join(cmd.Path, " ")
	view := searchView{
		name:        newSearchField(cmd.Use, weightUse),
		path:        newSearchField(path, weightPath),
		fullPath:    strings.ToLower(path),
		use:         strings.ToLower(cmd.Use),
		operationID: strings.ToLower(cmd.OperationID),
	}
	view.identity = appendSearchField(view.identity, cmd.OperationID, weightOperationID)
	for _, alias := range cmd.Aliases {
		view.aliases = append(view.aliases, normalizeSearchText(alias))
		view.identity = appendSearchField(view.identity, alias, weightAlias)
	}
	for _, shortcut := range cmd.Shortcuts {
		view.aliases = append(view.aliases, normalizeSearchText(shortcut.Use))
		view.identity = appendSearchField(view.identity, shortcut.Use, weightAlias)
	}
	view.identity = appendSearchField(view.identity, cmd.HTTP.PathTemplate, weightPathTemplate)
	for _, term := range cmd.SearchTerms {
		view.identity = appendSearchField(view.identity, term, weightText)
	}

	view.descriptive = appendSearchField(view.descriptive, cmd.Summary, weightText)
	view.descriptive = appendSearchField(view.descriptive, cmd.Description, weightText)
	view.descriptive = appendSearchField(view.descriptive, cmd.Service, weightText)
	view.descriptive = appendSearchField(view.descriptive, cmd.Group, weightText)
	view.descriptive = appendSearchField(view.descriptive, cmd.HTTP.Method, weightText)
	for _, flag := range cmd.Flags {
		view.descriptive = appendSearchField(view.descriptive, flag.Flag, weightFlag)
		view.descriptive = appendSearchField(view.descriptive, flag.Name, weightFlag)
		view.descriptive = appendSearchField(view.descriptive, flag.Help, weightFlagHelp)
	}
	return view
}

const (
	weightOperationID  = 90
	weightUse          = 80
	weightAlias        = 80
	weightPath         = 60
	weightPathTemplate = 45
	weightText         = 30
	weightFlag         = 25
	weightFlagHelp     = 10
)

func newSearchField(text string, weight int) searchField {
	tokens := searchTokens(text)
	return searchField{tokens: tokens, stems: stemTokens(tokens), weight: weight}
}

func appendSearchField(fields []searchField, text string, weight int) []searchField {
	field := newSearchField(text, weight)
	if len(field.tokens) == 0 {
		return fields
	}
	return append(fields, field)
}

func scoreCatalogCommand(view searchView, tokens []string, stems []string, fullQuery string, normalizedQuery string) (int, bool) {
	score := 0
	nameScore := 0
	matches := 0
	identity := false
	uncasedMatch := false
	for i, token := range tokens {
		name := scoreField(view.name, token, stems[i])
		path := scoreField(view.path, token, stems[i])
		identity = identity || name > 0 || path > 0
		if name == 0 && (len(tokens) > 1 || len(token) >= 5) {
			name = scoreTypo(view.name, token)
			if name == 0 && path == 0 {
				path = scoreTypo(view.path, token)
			}
			identity = identity || len(tokens) == 1 && (name > 0 || path > 0)
		}
		nameScore += name
		best := max(name, path)
		for _, field := range view.identity {
			if value := scoreField(field, token, stems[i]); value > 0 {
				identity = true
				best = max(best, value)
			}
		}
		for _, field := range view.descriptive {
			value := scoreField(field, token, stems[i])
			uncasedMatch = uncasedMatch || (value > 0 && hasUncasedLetter(token))
			best = max(best, value)
		}
		if best == 0 {
			continue
		}
		matches++
		score += best
	}
	if matches == 0 || (!identity && !uncasedMatch && matches < 2) {
		return 0, false
	}
	if len(view.name.tokens) > 0 {
		score += min(weightUse, nameScore/len(view.name.tokens))
	}
	score = score * matches / len(tokens)
	if fullQuery == view.fullPath || fullQuery == view.operationID || fullQuery == view.use ||
		normalizedQuery == normalizeSearchText(view.fullPath) ||
		normalizedQuery == normalizeSearchText(view.operationID) ||
		normalizedQuery == normalizeSearchText(view.use) ||
		slices.Contains(view.aliases, normalizedQuery) {
		score += 100
	}
	return score, true
}

func scoreField(field searchField, token string, stem string) int {
	best := matchNone
	for i, candidate := range field.tokens {
		kind := matchToken(candidate, field.stems[i], token, stem)
		if kind > best {
			best = kind
		}
		if best == matchExact {
			break
		}
	}
	return scaleWeight(field.weight, best)
}

func scoreTypo(field searchField, token string) int {
	for _, word := range field.tokens {
		if matchesTypo(word, token) {
			return scaleWeight(field.weight, matchTypo)
		}
	}
	return 0
}

func matchesTypo(a, b string) bool {
	if len(a) < len(b) {
		a, b = b, a
	}
	if len(a) < 4 || len(b) < 3 || len(a)-len(b) > 1 || !asciiWord(a) || !asciiWord(b) {
		return false
	}
	for i := range len(b) {
		if a[i] == b[i] {
			continue
		}
		if len(a) != len(b) {
			if a[i+1:] == b[i:] {
				return true
			}
			if a[len(b)] != 's' {
				return false
			}
			a = a[:len(b)]
		} else if a[i+1:] == b[i+1:] {
			return true
		}
		return i+1 < len(b) && a[i] == b[i+1] && a[i+1] == b[i] && a[i+2:] == b[i+2:]
	}
	return len(a) != len(b)
}

func asciiWord(s string) bool {
	for i := range len(s) {
		if s[i] < 'a' || s[i] > 'z' {
			return false
		}
	}
	return true
}

func matchToken(candidate string, candidateStem string, token string, stem string) matchKind {
	if candidate == token {
		return matchExact
	}
	if len(token) >= minPrefixMatchLen && strings.HasPrefix(candidate, token) {
		return matchPrefix
	}
	if candidateStem == stem {
		return matchStemExact
	}
	if len(stem) >= minStemPrefixMatchLen && strings.HasPrefix(candidateStem, stem) {
		return matchStemPrefix
	}
	if strings.Contains(candidate, token) && hasUncasedLetter(token) {
		return matchSubstring
	}
	return matchNone
}

func hasUncasedLetter(token string) bool {
	return strings.ContainsFunc(token, func(r rune) bool { return unicode.Is(unicode.Lo, r) })
}

func scaleWeight(weight int, kind matchKind) int {
	switch kind {
	case matchExact:
		return weight
	case matchPrefix:
		return weight * 75 / 100
	case matchStemExact:
		return weight * 45 / 100
	case matchStemPrefix:
		return weight * 28 / 100
	case matchTypo:
		return weight * 24 / 100
	case matchSubstring:
		return weight * 10 / 100
	default:
		return 0
	}
}

func searchTokens(query string) []string {
	return strings.Fields(normalizeSearchText(query))
}

func stemTokens(tokens []string) []string {
	stems := make([]string, len(tokens))
	for i, token := range tokens {
		stems[i] = stemToken(token)
	}
	return stems
}

// stemToken strips a small set of English inflections so queries like "revoking"
// or "runs" can still reach "revoke-token" and "run-job". It is deliberately not
// a full Porter stemmer: stems only feed the two lowest scoring layers, so a
// missed inflection costs little while an over-stemmed token would pull
// unrelated commands into every result set. Length guards exist for that reason
// ("ping" must not become "p", "string" must not become "str").
func stemToken(token string) string {
	if len(token) < 4 {
		return token
	}
	switch {
	case strings.HasSuffix(token, "ss"), strings.HasSuffix(token, "us"), strings.HasSuffix(token, "is"):
		return token
	case strings.HasSuffix(token, "ies") && len(token) >= 5:
		return token[:len(token)-3] + "y"
	case strings.HasSuffix(token, "sses"), strings.HasSuffix(token, "xes"),
		strings.HasSuffix(token, "zes"), strings.HasSuffix(token, "ches"), strings.HasSuffix(token, "shes"):
		return token[:len(token)-2]
	case strings.HasSuffix(token, "s"):
		return token[:len(token)-1]
	case strings.HasSuffix(token, "ing") && len(token) >= 7:
		return undoubleFinalConsonant(token[:len(token)-3])
	case strings.HasSuffix(token, "ed") && len(token) >= 6:
		return undoubleFinalConsonant(token[:len(token)-2])
	}
	return token
}

func undoubleFinalConsonant(stem string) string {
	if len(stem) < 3 {
		return stem
	}
	last := stem[len(stem)-1]
	if stem[len(stem)-2] != last || strings.ContainsRune("aeioulsz", rune(last)) {
		return stem
	}
	return stem[:len(stem)-1]
}

func normalizeSearchText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	var prev rune
	for _, r := range s {
		letterOrDigit := unicode.IsLetter(r) || unicode.IsDigit(r)
		if letterOrDigit || unicode.IsMark(r) {
			if b.Len() > 0 && unicode.IsUpper(r) && (unicode.IsLower(prev) || unicode.IsDigit(prev)) {
				b.WriteByte(' ')
			}
			b.WriteRune(unicode.ToLower(r))
			if letterOrDigit {
				prev = r
			}
			continue
		}
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		prev = 0
	}
	return strings.Join(strings.Fields(b.String()), " ")
}
