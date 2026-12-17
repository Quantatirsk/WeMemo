package engine

import (
	"strings"
	"sync"
	"unicode"

	"github.com/mozillazg/go-pinyin"
)

// pinyinMatchKind describes how strongly a normalized ASCII pinyin query matches a string.
type pinyinMatchKind int

const (
	pinyinNoMatch pinyinMatchKind = iota
	pinyinSubstring               // matches starting after token 0
	pinyinPrefix                  // matches starting at token 0
	pinyinExact                   // matches starting at token 0 and covering all tokens
)

// pinyinIndex stores precomputed, deduplicated lowercase syllable alternatives for each
// searchable token (Han rune or ASCII alphanumeric char) in a string.
type pinyinIndex struct {
	tokens [][]string
}

var (
	pinyinArgsNormal = func() pinyin.Args {
		a := pinyin.NewArgs()
		a.Style = pinyin.Normal
		a.Heteronym = true
		return a
	}()
	hanSyllableCache sync.Map // map[rune][]string
)

func hanSyllables(r rune) []string {
	if cached, ok := hanSyllableCache.Load(r); ok {
		return cached.([]string)
	}

	raw := pinyin.SinglePinyin(r, pinyinArgsNormal)
	if len(raw) == 0 {
		hanSyllableCache.Store(r, []string(nil))
		return nil
	}

	seen := make(map[string]struct{}, len(raw)+1)
	out := make([]string, 0, len(raw)+1)
	add := func(s string) {
		s = strings.ToLower(strings.TrimSpace(s))
		if s == "" {
			return
		}
		if _, dup := seen[s]; !dup {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}

	for _, s := range raw {
		add(s)
		// Support both "lv"/"nv" and "lu"/"nu" input habits for ü-containing syllables.
		if strings.Contains(s, "v") {
			add(strings.ReplaceAll(s, "v", "u"))
		}
	}

	// go-pinyin Normal style emits "lu"/"nu" for 吕/女 while Tone/PinyinDict distinguishes ü.
	// Inspect Tone3 / raw dict to also expose the conventional "v" alias ("lv", "nv", etc.).
	if dictStr, ok := pinyin.PinyinDict[int(r)]; ok && (strings.ContainsRune(dictStr, 'ü') ||
		strings.ContainsRune(dictStr, 'ǖ') || strings.ContainsRune(dictStr, 'ǘ') ||
		strings.ContainsRune(dictStr, 'ǚ') || strings.ContainsRune(dictStr, 'ǜ')) {
		for _, s := range raw {
			if strings.HasPrefix(s, "lu") {
				add("lv" + s[2:])
			} else if strings.HasPrefix(s, "nu") {
				add("nv" + s[2:])
			}
		}
	}

	hanSyllableCache.Store(r, out)
	return out
}

// buildPinyinIndex builds a compact syllable-sequence index for a name, group title, or remark.
func buildPinyinIndex(text string) *pinyinIndex {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	var tokens [][]string
	for _, r := range text {
		switch {
		case r >= 'A' && r <= 'Z':
			tokens = append(tokens, []string{string(r + ('a' - 'A'))})
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			tokens = append(tokens, []string{string(r)})
		case unicode.Is(unicode.Han, r):
			if syls := hanSyllables(r); len(syls) > 0 {
				tokens = append(tokens, syls)
			}
		}
	}
	if len(tokens) == 0 {
		return nil
	}
	return &pinyinIndex{tokens: tokens}
}

// normalizePinyinQuery returns a whitespace-stripped lowercase ASCII query if raw is suitable
// for pinyin initial / full-pinyin matching (ASCII alphanumerics with at least one letter).
func normalizePinyinQuery(raw string) (string, bool) {
	if raw == "" {
		return "", false
	}
	var b strings.Builder
	b.Grow(len(raw))
	hasLetter := false
	for _, r := range raw {
		if unicode.IsSpace(r) {
			continue
		}
		switch {
		case r >= 'A' && r <= 'Z':
			b.WriteByte(byte(r + ('a' - 'A')))
			hasLetter = true
		case r >= 'a' && r <= 'z':
			b.WriteByte(byte(r))
			hasLetter = true
		case r >= '0' && r <= '9':
			b.WriteByte(byte(r))
		default:
			return "", false
		}
	}
	if !hasLetter || b.Len() == 0 {
		return "", false
	}
	return b.String(), true
}

// match checks whether a normalized ASCII pinyin query q matches this index via initials,
// full pinyin, mixed pinyin+initials (e.g. "wangxg"), or final-syllable prefix.
func (p *pinyinIndex) match(q string) pinyinMatchKind {
	if p == nil || len(p.tokens) == 0 || q == "" {
		return pinyinNoMatch
	}
	nTok := len(p.tokens)
	qLen := len(q)
	stride := qLen + 1

	// Quick filter: first query byte must appear as the first byte of at least one token syllable.
	firstByte := q[0]
	var visited []uint8

	for start := 0; start < nTok; start++ {
		if !tokenStartsWith(p.tokens[start], firstByte) {
			continue
		}

		// Allocate/reuse small memo table for O(nTok * qLen) worst-case matching.
		need := (nTok - start + 1) * stride
		if cap(visited) < need {
			visited = make([]uint8, need)
		} else {
			visited = visited[:need]
			clear(visited)
		}

		// Return codes: 0 = no match, 1 = partial end, 2 = full end (reached nTok).
		var dfs func(ti, qi int) uint8
		dfs = func(ti, qi int) uint8 {
			if qi == qLen {
				if ti == nTok {
					return 2
				}
				return 1
			}
			if ti >= nTok {
				return 0
			}
			cell := (ti-start)*stride + qi
			if visited[cell] != 0 {
				return visited[cell] - 1
			}

			rem := q[qi:]
			var best uint8
			for _, syl := range p.tokens[ti] {
				// 1. Single initial letter match (e.g. "w" for "wang", or ASCII char match)
				if syl[0] == rem[0] {
					if r := dfs(ti+1, qi+1); r > best {
						best = r
						if best == 2 {
							break
						}
					}
				}
				// 2. Full syllable match (e.g. "wang" for "wang")
				if len(syl) > 1 && strings.HasPrefix(rem, syl) {
					if r := dfs(ti+1, qi+len(syl)); r > best {
						best = r
						if best == 2 {
							break
						}
					}
				}
				// 3. Final token partial syllable prefix (e.g. "wangxig" -> "wang"+"xi"+"g" / "wangxi"+"gu")
				if len(rem) > 1 && len(rem) < len(syl) && strings.HasPrefix(syl, rem) {
					if best < 1 {
						best = 1
					}
				}
			}

			visited[cell] = best + 1
			return best
		}

		res := dfs(start, 0)
		if res == 0 {
			continue
		}
		if start == 0 {
			if res == 2 {
				return pinyinExact
			}
			return pinyinPrefix
		}
		return pinyinSubstring
	}

	return pinyinNoMatch
}

func tokenStartsWith(syls []string, b byte) bool {
	for _, s := range syls {
		if len(s) > 0 && s[0] == b {
			return true
		}
	}
	return false
}
