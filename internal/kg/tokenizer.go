package kg

import (
	"fmt"
	"hash/fnv"
	"strings"
	"unicode"
)

// tokenizeLexical converts mixed Chinese/English text into a space-delimited lexical string
// optimized for RelateDB's `standard-folding` fulltext analyzer:
//   - Latin/digit/code tokens (including hyphen/dot/underscore compound IDs like "v1.7.1", "audit-2026")
//     are emitted both verbatim and as atomic `tk<fnv1a64_12hex>` tokens when containing separators.
//   - CJK runs emit overlapping bigrams and trigrams encoded as atomic `tk<fnv1a64_12hex>` tokens
//     (matching the proven relate-poc strategy without requiring CGO or a 20MB dictionary).
func tokenizeLexical(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	runes := []rune(text)
	seen := make(map[string]struct{}, 64)
	out := make([]string, 0, 64)

	emit := func(tok string) {
		if tok == "" {
			return
		}
		if _, dup := seen[tok]; dup {
			return
		}
		seen[tok] = struct{}{}
		out = append(out, tok)
	}

	i := 0
	n := len(runes)
	for i < n {
		r := runes[i]
		if isCJK(r) {
			start := i
			for i < n && isCJK(runes[i]) {
				i++
			}
			seg := runes[start:i]
			segLen := len(seg)
			if segLen == 1 {
				emit(string(seg))
			} else {
				// Emit bigrams (and trigrams for multi-char terms) as atomic hashes so Lucene
				// matches phrase chunks cleanly without false single-character collisions.
				for j := 0; j+2 <= segLen; j++ {
					emit(atomicHashToken(string(seg[j : j+2])))
				}
				for j := 0; j+3 <= segLen; j++ {
					emit(atomicHashToken(string(seg[j : j+3])))
				}
			}
			continue
		}
		if isASCIIWordStart(r) {
			start := i
			for i < n && isASCIIWordCont(runes[i]) {
				i++
			}
			raw := strings.Trim(strings.ToLower(string(runes[start:i])), "._-/")
			if raw == "" {
				continue
			}
			if strings.ContainsAny(raw, "._-/") {
				emit(atomicHashToken(raw))
				for _, part := range strings.FieldsFunc(raw, func(c rune) bool {
					return c == '.' || c == '_' || c == '-' || c == '/'
				}) {
					if len(part) >= 2 {
						emit(part)
					}
				}
			} else if len(raw) >= 2 {
				emit(raw)
			}
			continue
		}
		i++
	}

	return strings.Join(out, " ")
}

// buildFulltextQuery converts a user search query into a safe RelateDB Lucene query string
// over `lexical_text` using the exact same atomic token encoding as tokenizeLexical.
func buildFulltextQuery(query string) string {
	toks := strings.Fields(tokenizeLexical(query))
	if len(toks) == 0 {
		return ""
	}
	if len(toks) > 16 {
		toks = toks[:16]
	}
	return strings.Join(toks, " OR ")
}

func atomicHashToken(s string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(s))
	return fmt.Sprintf("tk%012x", h.Sum64()&0xffffffffffff)
}

func isCJK(r rune) bool {
	return unicode.Is(unicode.Han, r)
}

func isASCIIWordStart(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
}

func isASCIIWordCont(r rune) bool {
	return isASCIIWordStart(r) || r == '_' || r == '-' || r == '.' || r == '/'
}
