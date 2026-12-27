// Package fuzzy provides fast local subsequence scoring and folded text
// normalization for PaperForge Desktop's <20ms citation and library search.
package fuzzy

import (
	"slices"
	"strings"
	"unicode"
)

// FoldHook optionally expands or normalizes text during folding (for example,
// appending Chinese pinyin syllables/initials when a shared pinyin table is linked).
type FoldHook func(raw string) string

// FoldText normalizes raw text into a lowercase, punctuation-stripped search key
// that preserves ASCII alphanumerics and Unicode letters (including CJK runes).
func FoldText(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// ScoreText computes an fzf-inspired subsequence match score for query against text.
// Returns (score, true) when every rune of query matches in order, or (0, false).
func ScoreText(text, query string) (int, bool) {
	q := strings.TrimSpace(query)
	if q == "" {
		return 0, true
	}
	textRunes := []rune(text)
	lowerText := []rune(strings.ToLower(text))
	queryRunes := []rune(strings.ToLower(q))
	if len(queryRunes) > len(lowerText) {
		return 0, false
	}

	// Fast path: exact match or prefix match.
	lowStr := string(lowerText)
	qStr := string(queryRunes)
	if lowStr == qStr {
		return 2000 + len(queryRunes)*20, true
	}
	if strings.HasPrefix(lowStr, qStr) {
		return 1500 + len(queryRunes)*18, true
	}
	if idx := strings.Index(lowStr, qStr); idx >= 0 {
		bonus := 900 + len(queryRunes)*14 - idx*2
		if idx == 0 || isWordBoundary(textRunes, idx) {
			bonus += 120
		}
		return bonus, true
	}

	// Try starting at every occurrence of the first query rune and keep best score.
	best := -1
	matched := false
	first := queryRunes[0]
	for start := 0; start <= len(lowerText)-len(queryRunes); start++ {
		if lowerText[start] != first {
			continue
		}
		if sc, ok := scoreFrom(textRunes, lowerText, queryRunes, start); ok {
			if !matched || sc > best {
				best = sc
				matched = true
			}
		}
	}
	if !matched {
		return 0, false
	}
	return best, true
}

func scoreFrom(orig, lower, query []rune, start int) (int, bool) {
	score := 100
	ti := start
	prevMatch := -1
	consecutive := 0

	for qi, qr := range query {
		found := -1
		for ti < len(lower) {
			if lower[ti] == qr {
				found = ti
				break
			}
			ti++
		}
		if found < 0 {
			return 0, false
		}
		if qi == 0 {
			if found == 0 {
				score += 80
			} else if isWordBoundary(orig, found) {
				score += 55
			}
		} else {
			gap := found - prevMatch - 1
			if gap == 0 {
				consecutive++
				score += 40 + consecutive*12
			} else {
				consecutive = 0
				score -= gap * 3
				if isWordBoundary(orig, found) {
					score += 45
				}
			}
		}
		prevMatch = found
		ti = found + 1
	}

	// Prefer tighter spans and slightly shorter targets on tie.
	span := prevMatch - start + 1
	score -= (span - len(query)) * 2
	score -= len(lower) / 8
	return score, true
}

func isWordBoundary(runes []rune, idx int) bool {
	if idx <= 0 || idx >= len(runes) {
		return true
	}
	prev := runes[idx-1]
	cur := runes[idx]
	if !unicode.IsLetter(prev) && !unicode.IsDigit(prev) {
		return true
	}
	// camelCase boundary (e.g. hydroGel -> G)
	if unicode.IsLower(prev) && unicode.IsUpper(cur) {
		return true
	}
	return false
}

// MatchFields evaluates a multi-term whitespace-separated query across multiple
// weighted candidate fields (such as cite_key, title, authors, journal, doi).
// Every term must match at least one field (raw or folded).
func MatchFields(query string, fields []string, weights []int, hook FoldHook) (int, bool) {
	terms := strings.Fields(strings.TrimSpace(query))
	if len(terms) == 0 {
		return 0, true
	}
	if len(fields) == 0 {
		return 0, false
	}

	foldedFields := make([]string, len(fields))
	for i, f := range fields {
		base := FoldText(f)
		if hook != nil {
			if extra := strings.TrimSpace(hook(f)); extra != "" {
				base += " " + FoldText(extra)
			}
		}
		foldedFields[i] = base
	}

	totalScore := 0
	for _, term := range terms {
		foldedTerm := FoldText(term)
		termBest := 0
		termMatched := false
		for i, raw := range fields {
			w := 1
			if i < len(weights) && weights[i] > 0 {
				w = weights[i]
			}
			if sc, ok := ScoreText(raw, term); ok {
				weighted := sc * w
				if !termMatched || weighted > termBest {
					termBest = weighted
					termMatched = true
				}
			}
			if foldedTerm != "" {
				if sc, ok := ScoreText(foldedFields[i], foldedTerm); ok {
					// Slight discount vs direct raw match so exact punctuation/spacing wins.
					weighted := (sc * w * 9) / 10
					if !termMatched || weighted > termBest {
						termBest = weighted
						termMatched = true
					}
				}
			}
		}
		if !termMatched {
			return 0, false
		}
		totalScore += termBest
	}
	return totalScore, true
}

// RankedItem pairs an arbitrary candidate with its fuzzy score.
type RankedItem[T any] struct {
	Item  T
	Score int
}

// Rank filters and sorts candidates descending by fuzzy score (stable on ties).
func Rank[T any](items []T, query string, extract func(T) (fields []string, weights []int), hook FoldHook, limit int) []RankedItem[T] {
	out := make([]RankedItem[T], 0, len(items))
	for _, item := range items {
		fields, weights := extract(item)
		if sc, ok := MatchFields(query, fields, weights, hook); ok {
			out = append(out, RankedItem[T]{Item: item, Score: sc})
		}
	}
	slices.SortStableFunc(out, func(a, b RankedItem[T]) int {
		switch {
		case a.Score > b.Score:
			return -1
		case a.Score < b.Score:
			return 1
		default:
			return 0
		}
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}
