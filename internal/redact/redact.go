package redact

import (
	"regexp"
	"strings"
)

var (
	reOpenAIKey   = regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{16,}\b`)
	reBearerToken = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._-]{20,}`)
	reLongHexKey  = regexp.MustCompile(`(?i)\b(api[_-]?key|token|secret|password|passwd|pwd)\s*[:=]\s*["']?[A-Za-z0-9._/+=-]{12,}["']?`)
	reHTMLTag     = regexp.MustCompile(`<[^>]{1,120}>`)
)

// Snippet scrubs pasted API keys, Bearer tokens, credential assignments, and
// raw HTML tags before surfacing or persisting chat snippets.
func Snippet(s string) string {
	if s == "" {
		return ""
	}
	out := reOpenAIKey.ReplaceAllString(s, "sk-***")
	out = reBearerToken.ReplaceAllString(out, "Bearer ***")
	out = reLongHexKey.ReplaceAllString(out, "$1=***")
	if strings.Contains(out, "<") && strings.Contains(out, ">") {
		out = reHTMLTag.ReplaceAllString(out, " ")
		out = strings.Join(strings.Fields(out), " ")
	}
	return strings.TrimSpace(out)
}
