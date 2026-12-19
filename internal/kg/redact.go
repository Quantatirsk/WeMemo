package kg

import "wememo/internal/redact"

// redactSnippet scrubs pasted API keys, Bearer tokens, and raw HTML tags before surfacing
// chat snippets in analytics cards or MCP tool responses.
func redactSnippet(s string) string {
	return redact.Snippet(s)
}
