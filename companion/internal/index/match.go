package index

import (
	"regexp"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/protocol"
	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/query"
)

// Matches reports whether r satisfies the AST node n.
// caseSensitive controls whether term and phrase comparisons are case-sensitive.
// Regex nodes are unaffected by caseSensitive — the pattern's own flags control case.
// mode is passed for completeness; the node shapes already encode
// wildcard/regex semantics, so branching on mode is rarely needed.
func Matches(r protocol.FileResult, n query.Node, mode query.Mode, caseSensitive bool) bool {
	switch n.Op {
	case "and":
		for _, child := range n.Nodes {
			if !Matches(r, child, mode, caseSensitive) {
				return false
			}
		}
		return true

	case "or":
		for _, child := range n.Nodes {
			if Matches(r, child, mode, caseSensitive) {
				return true
			}
		}
		return false

	case "not":
		if n.Node == nil {
			return true
		}
		return !Matches(r, *n.Node, mode, caseSensitive)

	case "term":
		field := resolveField(r, n.Field)
		if n.Wildcard != nil && *n.Wildcard {
			return globMatch(n.Value, field, caseSensitive)
		}
		if caseSensitive {
			return strings.Contains(field, n.Value)
		}
		return strings.Contains(strings.ToLower(field), strings.ToLower(n.Value))

	case "phrase":
		field := resolveField(r, n.Field)
		if caseSensitive {
			return strings.Contains(field, n.Value)
		}
		return strings.Contains(strings.ToLower(field), strings.ToLower(n.Value))

	case "regex":
		// Regex is unaffected by caseSensitive; the pattern controls its own flags.
		field := resolveField(r, n.Field)
		re := compiled(n.Value)
		if re == nil {
			return false
		}
		return re.MatchString(field)

	default:
		return false
	}
}

// resolveField returns the FileResult field value for a given field name.
// "path" maps to r.Path; all other values default to r.Name.
func resolveField(r protocol.FileResult, field string) string {
	if field == "path" {
		return r.Path
	}
	return r.Name
}

// globMatch performs an anchored glob match of pattern against s.
// Only * (match any sequence) and ? (match any single character) are wildcards;
// all other regex metacharacters in pattern are escaped.
// When caseSensitive is false (default) the match is case-insensitive via (?i).
func globMatch(pattern, s string, caseSensitive bool) bool {
	// Build an anchored regex from the glob pattern.
	var sb strings.Builder
	if caseSensitive {
		sb.WriteString("^")
	} else {
		sb.WriteString("(?i)^")
	}
	for _, ch := range pattern {
		switch ch {
		case '*':
			sb.WriteString(".*")
		case '?':
			sb.WriteByte('.')
		default:
			sb.WriteString(regexp.QuoteMeta(string(ch)))
		}
	}
	sb.WriteString("$")
	re := compiled(sb.String())
	if re == nil {
		return false
	}
	return re.MatchString(s)
}

// regexCache holds compiled patterns so a search compiles each one once, not
// once per candidate. nil is cached for a pattern that does not compile.
var regexCache sync.Map

const regexCacheMax = 256

var regexCacheSize atomic.Int64

func compiled(pattern string) *regexp.Regexp {
	if v, ok := regexCache.Load(pattern); ok {
		re, _ := v.(*regexp.Regexp)
		return re
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		re = nil
	}
	if regexCacheSize.Add(1) > regexCacheMax {
		regexCache.Range(func(k, _ any) bool { regexCache.Delete(k); return true })
		regexCacheSize.Store(1)
	}
	regexCache.Store(pattern, re)
	return re
}
