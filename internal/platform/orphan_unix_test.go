//go:build !windows

package platform

import (
	"reflect"
	"testing"
)

func TestParseOrphanedWeMemoPIDs(t *testing.T) {
	const (
		kgRoot  = "/Users/quant/Library/Application Support/企微拾光/kg"
		aiRoot  = "/Users/quant/Library/Application Support/企微拾光/local-ai"
		dbPathA = "/Users/quant/Library/Application Support/企微拾光/kg/live/ABC"
		dbPathB = "/Users/quant/Library/Application Support/企微拾光/kg/live/ABCDEF"
	)

	// Columns: pid ppid pgid command
	psOut := `
  54245     1 54245 /app/企微拾光 Dev.app/Contents/Resources/relate serve --database /Users/quant/Library/Application Support/企微拾光/kg/live/ABC --preview hybrid-search --http 0
  54246     1 54246 /app/企微拾光 Dev.app/Contents/Resources/relate serve --database /Users/quant/Library/Application Support/企微拾光/kg/live/ABC --read-only=live --mcp 0
  54247     1 54247 /app/企微拾光 Dev.app/Contents/Resources/relate serve --database /Users/quant/Library/Application Support/企微拾光/kg/live/ABCDEF --http 0
  54249     1 54249 /app/企微拾光 Dev.app/Contents/Resources/relate serve --database /Users/quant/Library/Application Support/企微拾光/kg/live/ABC 2 --http 0
  54248 69766 54248 /app/企微拾光 Dev.app/Contents/Resources/relate serve --database /Users/quant/Library/Application Support/企微拾光/kg/live/ABC --http 0
  57333     1 57333 /Users/quant/Library/Application Support/企微拾光/local-ai/runtime/b13494/llama-server --model /tmp/Nanbeige.gguf --port 64986
  57334 69766 57334 /Users/quant/Library/Application Support/企微拾光/local-ai/runtime/b13494/llama-server --model /tmp/Nanbeige.gguf --port 64987
  57335     1 57335 /opt/homebrew/bin/llama-server --model /tmp/user-other.gguf --port 8080
  54760     1 54760 /app/企微拾光 Dev.app/Contents/Resources/wememo-agent
  54762     1 54762 /opt/homebrew/bin/bun run /Users/quant/Documents/wememo/tools/wememo-agent/src/server.ts
  54761 69766 54761 /app/企微拾光 Dev.app/Contents/Resources/wememo-agent
  88001     1 88001 /usr/local/bin/node /Applications/Cursor.app/tsserver.js /Users/quant/Documents/wememo/tools/wememo-agent/src/server.ts
  88002     1 88002 /usr/bin/tail -f /Users/quant/Library/Application Support/企微拾光/local-ai/runtime/b13494/llama-server.log
  88003     1 88003 /opt/homebrew/bin/rg wememo-agent /Users/quant/Documents/wememo
  99001     1 99001 /usr/local/bin/unrelated-daemon --database /tmp/other
`

	// 1. Exact DB path match must match ONLY PPID==1 relate processes for dbPathA,
	// ignoring live child (54248), prefix-similar dbPathB (54247), and space-extended path "ABC 2" (54249).
	gotDB := parseOrphanedWeMemoPIDs(psOut, 70000, "", "", dbPathA)
	wantDB := []int{54245, 54246}
	if !reflect.DeepEqual(gotDB, wantDB) {
		t.Fatalf("onlyRelateDBPath: got %v, want %v", gotDB, wantDB)
	}

	// 2. Startup sweep must match ONLY PPID==1 WeMemo children (relate inside kgRoot,
	// llama-server inside aiRoot/runtime, bundled/dev wememo-agent), NEVER live PPID>1 children,
	// NEVER user's own homebrew llama-server (57335), and NEVER unrelated IDE/tail/rg processes (88001-88003).
	gotAll := parseOrphanedWeMemoPIDs(psOut, 70000, kgRoot, aiRoot, "")
	wantAll := []int{54245, 54246, 54247, 54249, 57333, 54760, 54762}
	if !reflect.DeepEqual(gotAll, wantAll) {
		t.Fatalf("startup sweep: got %v, want %v", gotAll, wantAll)
	}

	// 3. Self PID must never be selected.
	gotSelfExcluded := parseOrphanedWeMemoPIDs(psOut, 54245, "", "", dbPathA)
	if !reflect.DeepEqual(gotSelfExcluded, []int{54246}) {
		t.Fatalf("self PID exclusion: got %v, want [54246]", gotSelfExcluded)
	}
}
