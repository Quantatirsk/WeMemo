package engine

import "testing"

func TestPinyinIndexMatching(t *testing.T) {
	cases := []struct {
		text string
		q    string
		want pinyinMatchKind
	}{
		// Pure initials (exact full name)
		{"王喜贵", "wxg", pinyinExact},
		{"钟丽勤", "zlq", pinyinExact},
		{"刘月姣", "lyj", pinyinExact},
		{"丁勇", "dy", pinyinExact},
		{"程旭东", "cxd", pinyinExact},
		// Polyphone initials & full pinyin
		{"覃会知", "qhz", pinyinExact},
		{"覃会知", "thz", pinyinExact},
		{"覃会知", "qinhuizhi", pinyinExact},
		{"覃会知", "tanhuizhi", pinyinExact},
		// Full pinyin & mixed full+initials
		{"王喜贵", "wangxigui", pinyinExact},
		{"王喜贵", "wangxg", pinyinExact},
		{"王喜贵", "w x g", pinyinExact},
		{"王喜贵", "WXG", pinyinExact},
		{"王喜贵", "wx", pinyinPrefix},
		{"王喜贵", "wangxi", pinyinPrefix},
		{"王喜贵", "wangxig", pinyinExact},
		{"王喜贵", "wangxigu", pinyinPrefix},
		{"王喜贵", "xg", pinyinSubstring},
		// ü / v handling
		{"吕布", "lb", pinyinExact},
		{"吕布", "lvbu", pinyinExact},
		{"吕布", "lubu", pinyinExact},
		// Group titles & mixed ASCII + Chinese
		{"审计三处工作群", "sjsc", pinyinPrefix},
		{"审计三处工作群", "sjscgzq", pinyinExact},
		{"审计三处工作群", "gzq", pinyinSubstring},
		{"数智化审计平台项目开发组", "szhsj", pinyinPrefix},
		{"【第一批次】“AI 三峡 创新”", "aisx", pinyinSubstring},
		{"OA系统", "oaxt", pinyinExact},
		// Non-matches
		{"王喜贵", "zlq", pinyinNoMatch},
		{"王喜贵", "wxgx", pinyinNoMatch},
		{"钟丽勤", "wxg", pinyinNoMatch},
	}

	for _, tc := range cases {
		idx := buildPinyinIndex(tc.text)
		norm, ok := normalizePinyinQuery(tc.q)
		if !ok {
			t.Fatalf("normalizePinyinQuery(%q) returned false", tc.q)
		}
		got := idx.match(norm)
		if got != tc.want {
			t.Errorf("match(%q, %q) = %v, want %v (tokens=%v)", tc.text, tc.q, got, tc.want, idx.tokens)
		}
	}
}

func TestNormalizePinyinQuery(t *testing.T) {
	if q, ok := normalizePinyinQuery(" WXG "); !ok || q != "wxg" {
		t.Fatalf("got (%q, %v), want (wxg, true)", q, ok)
	}
	if _, ok := normalizePinyinQuery("13800000001"); ok {
		t.Fatalf("pure digits should not be treated as pinyin query")
	}
	if _, ok := normalizePinyinQuery("王喜贵"); ok {
		t.Fatalf("chinese characters should not be treated as pinyin query")
	}
}
