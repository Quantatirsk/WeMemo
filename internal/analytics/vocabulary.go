package analytics

import (
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	cleanURLRe  = regexp.MustCompile(`(?i)https?://\S+`)
	cleanFaceRe = regexp.MustCompile(`\[[^\[\]\s]{1,8}\]`)
	cleanAtRe   = regexp.MustCompile(`@[^\s@]{1,20}`)

	// Pure structural particles, pronouns & demonstratives that cannot start or end a meaningful Chinese word.
	cjkEdgeStopRunes = func() map[rune]bool {
		m := make(map[rune]bool)
		for _, r := range "的了着过吗呢吧啊呀哦哈嗯啦嘛么是在有不和与或也都就还把被给向从到为以对让跟比很太更最再又才只但而这那哪谁个些每各某我你他她它咱您们之于得地将并且若因由按据挺蛮咧咯哇噢诶哎呀呀" {
			m[r] = true
		}
		return m
	}()

	// High-frequency Chinese stop-phrases & grammatical glue excluded from top vocabulary cards.
	cjkStopWords = map[string]bool{
		"一下": true, "一个": true, "一些": true, "一样": true, "一起": true, "一直": true, "一般": true, "一点": true, "有点": true,
		"可以": true, "没有": true, "已经": true, "应该": true, "需要": true, "可能": true, "觉得": true, "知道": true, "现在": true,
		"然后": true, "因为": true, "所以": true, "但是": true, "如果": true, "还是": true, "或者": true, "什么": true, "怎么": true,
		"这样": true, "那样": true, "自己": true, "时候": true, "地方": true, "东西": true, "其实": true, "确实": true, "非常": true,
		"特别": true, "大概": true, "左右": true, "出来": true, "进去": true, "起来": true, "回来": true, "过去": true, "过来": true,
		"上面": true, "下面": true, "里面": true, "外面": true, "前面": true, "后面": true, "之前": true, "之后": true, "以后": true,
		"以前": true, "目前": true, "基本": true, "主要": true, "直接": true, "开始": true, "进行": true, "使用": true, "通过": true,
		"相关": true, "其他": true, "其它": true, "其中": true, "关于": true, "以及": true, "此外": true, "另外": true, "同时": true,
		"这里": true, "那里": true, "哪里": true, "大家": true, "各位": true, "老师": true, "一下吧": true, "没啥": true, "看看": true,
		"好的": true, "好吧": true, "好呀": true, "好啊": true, "好哒": true, "好滴": true, "好嘞": true, "是的": true, "对的": true,
		"不是": true, "不会": true, "不能": true, "不要": true, "不用": true, "不了": true, "不行": true, "不错": true, "没事": true,
		"哈哈": true, "哈哈哈": true, "嗯嗯": true, "哦哦": true, "呵呵": true, "嘿嘿": true,
		"今天": true, "明天": true, "昨天": true, "上午": true, "下午": true, "晚上": true, "中午": true, "早上": true,
		"今年": true, "明年": true, "去年": true, "本周": true, "下周": true, "上周": true,
		"发送": true, "查看": true, "点击": true, "收到": true, "谢谢": true, "感谢": true, "麻烦": true, "辛苦": true,
		"稍等": true, "马上": true, "你好": true, "您好": true, "拜拜": true, "再见": true, "晚安": true,
		"请问": true, "意思": true, "情况": true, "方面": true, "内容": true, "方式": true, "部分": true, "这个": true, "那个": true,
	}

	asciiStopWords = map[string]bool{
		"ok": true, "okok": true, "hi": true, "hey": true, "hello": true, "ha": true, "haha": true, "hahaha": true,
		"http": true, "https": true, "www": true, "com": true, "cn": true, "net": true, "org": true, "gov": true,
		"html": true, "htm": true, "php": true, "jsp": true, "asp": true, "png": true, "jpg": true, "jpeg": true,
		"gif": true, "webp": true, "mp4": true, "mov": true, "mp3": true, "wav": true, "silk": true, "zip": true,
		"the": true, "and": true, "for": true, "with": true, "from": true, "this": true, "that": true, "have": true,
		"are": true, "was": true, "not": true, "you": true, "your": true, "can": true, "will": true, "all": true,
		"true": true, "false": true, "null": true, "none": true, "undefined": true, "auto": true, "utf": true,
		"font": true, "size": true, "style": true, "span": true, "div": true, "text": true, "type": true, "name": true,
		"color": true, "width": true, "height": true, "left": true, "right": true, "bold": true, "px": true, "pt": true,
		"id": true, "no": true, "yes": true, "to": true, "of": true, "in": true, "on": true, "at": true, "by": true,
		"is": true, "it": true, "as": true, "be": true, "or": true, "an": true, "if": true, "do": true, "so": true,
	}

	// Curated substantive workplace/domain terms allowed even in small corpora without needing high branching diversity.
	curatedBoostWords = map[string]bool{
		"审计": true, "报告": true, "方案": true, "合同": true, "项目": true, "数据": true, "系统": true, "模型": true,
		"会议": true, "材料": true, "附件": true, "表格": true, "文档": true, "流程": true, "审批": true, "招标": true,
		"招投标": true, "取证单": true, "风险": true, "平台": true, "问题": true, "整改": true, "汇报": true, "评审": true,
		"智能体": true, "大模型": true, "数智化": true, "工作流": true, "架构": true, "演示": true, "需求": true, "开发": true,
		"测试": true, "上线": true, "部署": true, "代码": true, "接口": true, "权限": true, "财务": true, "预算": true,
		"采购": true, "凭证": true, "合规": true, "制度": true, "培训": true, "出差": true, "报销": true, "日程": true,
		"确认": true, "推进": true, "安排": true, "复盘": true, "对齐": true, "总结": true, "计划": true, "进度": true,
		"交付": true, "清单": true, "指标": true, "分析": true, "研究": true, "试点": true, "创新": true, "协作": true,
	}
)

// smallRuneSet tracks up to 8 distinct neighbor runes inline with zero heap allocation.
type smallRuneSet struct {
	buf [8]rune
	n   uint8
}

func (s *smallRuneSet) add(r rune) {
	for i := uint8(0); i < s.n; i++ {
		if s.buf[i] == r {
			return
		}
	}
	if s.n < 8 {
		s.buf[s.n] = r
		s.n++
	}
}

func isASCIILetter(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

func isASCIIWordCont(b byte) bool {
	return isASCIILetter(b) || (b >= '0' && b <= '9') || b == '_' || b == '+' || b == '-'
}

// WordFrequencies extracts meaningful multi-character Chinese phrases (2-4 chars) and ASCII words (>=2 chars)
// using Accessor Variety (left/right neighbor diversity) and substring absorption, strictly excluding
// single-character tokens and grammatical stop-words.
func WordFrequencies(messages []string) []WordCount {
	if len(messages) == 0 {
		return make([]WordCount, 0)
	}

	type gramStat struct {
		msgCount   int
		leftRunes  smallRuneSet
		rightRunes smallRuneSet
		isASCII    bool
		caseCounts map[string]int
	}

	stats := make(map[string]*gramStat, 4096)
	getStat := func(key string, ascii bool) *gramStat {
		st, ok := stats[key]
		if !ok {
			st = &gramStat{isASCII: ascii}
			if ascii {
				st.caseCounts = make(map[string]int, 2)
			}
			stats[key] = st
		}
		return st
	}

	seenInMsg := make(map[string]struct{}, 32)
	var hanBuf [80]rune
	var hanBytePos [81]int

	processHanRun := func(src string, count int) {
		if count < 2 {
			return
		}
		for n := 2; n <= 4; n++ {
			if count < n {
				break
			}
			for i := 0; i+n <= count; i++ {
				firstR := hanBuf[i]
				lastR := hanBuf[i+n-1]
				if cjkEdgeStopRunes[firstR] || cjkEdgeStopRunes[lastR] {
					continue
				}
				if allSameRune(hanBuf[i : i+n]) {
					continue
				}
				gram := src[hanBytePos[i]:hanBytePos[i+n]]
				if cjkStopWords[gram] {
					continue
				}
				st := getStat(gram, false)
				leftR := rune('^')
				if i > 0 {
					leftR = hanBuf[i-1]
				}
				rightR := rune('$')
				if i+n < count {
					rightR = hanBuf[i+n]
				}
				st.leftRunes.add(leftR)
				st.rightRunes.add(rightR)
				if _, dup := seenInMsg[gram]; !dup {
					seenInMsg[gram] = struct{}{}
					st.msgCount++
				}
			}
		}
	}

	processASCIITok := func(tok string) {
		if len(tok) < 2 || len(tok) > 20 || isAllDigits(tok) {
			return
		}
		low := strings.ToLower(tok)
		if asciiStopWords[low] || isAllDigits(low) {
			return
		}
		if len(low) >= 8 && isAllHex(low) {
			return
		}
		st := getStat(low, true)
		st.caseCounts[tok]++
		if _, dup := seenInMsg[low]; !dup {
			seenInMsg[low] = struct{}{}
			st.msgCount++
		}
	}

	for _, rawMsg := range messages {
		if rawMsg == "" {
			continue
		}
		cleaned := rawMsg
		if strings.Contains(strings.ToLower(cleaned), "http") {
			cleaned = cleanURLRe.ReplaceAllString(cleaned, " ")
		}
		if strings.IndexByte(cleaned, '[') >= 0 {
			cleaned = cleanFaceRe.ReplaceAllString(cleaned, " ")
		}
		if strings.IndexByte(cleaned, '@') >= 0 {
			cleaned = cleanAtRe.ReplaceAllString(cleaned, " ")
		}

		clear(seenInMsg)

		// Single-pass UTF-8 tokenizer matching Han runs (>=2 runes) and ASCII words ([A-Za-z][A-Za-z0-9_+-]{1,23})
		i := 0
		n := len(cleaned)
		for i < n {
			b := cleaned[i]
			if b < 0x80 {
				if isASCIILetter(b) {
					start := i
					i++
					for i < n && cleaned[i] < 0x80 && isASCIIWordCont(cleaned[i]) {
						i++
					}
					tok := cleaned[start:i]
					if len(tok) >= 2 && len(tok) <= 20 {
						processASCIITok(tok)
					}
					continue
				}
				i++
				continue
			}

			r, size := utf8.DecodeRuneInString(cleaned[i:])
			if unicode.Is(unicode.Han, r) {
				cnt := 0
				hanBuf[0] = r
				hanBytePos[0] = i
				cnt = 1
				i += size
				hanBytePos[1] = i
				for i < n && cleaned[i] >= 0x80 {
					r2, sz2 := utf8.DecodeRuneInString(cleaned[i:])
					if !unicode.Is(unicode.Han, r2) {
						break
					}
					if cnt < 80 {
						hanBuf[cnt] = r2
						hanBytePos[cnt] = i
						cnt++
						hanBytePos[cnt] = i + sz2
					}
					i += sz2
				}
				if cnt >= 2 {
					processHanRun(cleaned, cnt)
				}
				continue
			}
			i += size
		}
	}

	minFreq := 2
	if len(messages) < 12 {
		minFreq = 1
	}

	type cand struct {
		key     string
		word    string
		runeLen int
		count   int
		isASCII bool
		boosted bool
	}

	survivors := make(map[string]cand, 512)
	for key, st := range stats {
		if st.msgCount < minFreq {
			continue
		}
		if st.isASCII {
			bestForm := key
			bestCnt := -1
			for form, cnt := range st.caseCounts {
				if cnt > bestCnt || (cnt == bestCnt && form < bestForm) {
					bestCnt = cnt
					bestForm = form
				}
			}
			survivors[key] = cand{
				key:     key,
				word:    bestForm,
				runeLen: len(bestForm),
				count:   st.msgCount,
				isASCII: true,
			}
			continue
		}

		rLen := utf8.RuneCountInString(key)
		if rLen < 2 {
			continue
		}
		boosted := curatedBoostWords[key]
		// Accessor Variety filter: independent Chinese words appear with >=2 distinct left AND >=2 distinct right contexts.
		if !boosted {
			leftDiv := int(st.leftRunes.n)
			rightDiv := int(st.rightRunes.n)
			if len(messages) >= 20 {
				if leftDiv < 2 || rightDiv < 2 {
					continue
				}
			} else if leftDiv < 2 && rightDiv < 2 {
				continue
			}
		}
		survivors[key] = cand{
			key:     key,
			word:    key,
			runeLen: rLen,
			count:   st.msgCount,
			boosted: boosted,
		}
	}

	// Substring absorption:
	// 1) Drop loose 4-char concatenations of two much more frequent 2-char words.
	// 2) Suppress shorter interior fragments explained mostly (>=55%) by a longer cohesive phrase.
	suppressed := make(map[string]bool)
	for _, c := range survivors {
		if c.isASCII || c.runeLen < 3 {
			continue
		}
		runes := []rune(c.word)
		if c.runeLen == 4 && !c.boosted {
			a, okA := survivors[string(runes[:2])]
			b, okB := survivors[string(runes[2:])]
			if okA && okB {
				minPart := a.count
				if b.count < minPart {
					minPart = b.count
				}
				if float64(c.count) < 0.35*float64(minPart) {
					suppressed[c.key] = true
					continue
				}
			}
		}
		for subLen := 2; subLen < c.runeLen; subLen++ {
			for i := 0; i+subLen <= c.runeLen; i++ {
				sub := string(runes[i : i+subLen])
				if s, ok := survivors[sub]; ok && !s.boosted {
					if float64(c.count) >= 0.55*float64(s.count) {
						suppressed[sub] = true
					}
				}
			}
		}
	}

	type pair struct {
		w string
		c int
	}
	pairs := make([]pair, 0, len(survivors))
	for key, c := range survivors {
		if suppressed[key] {
			continue
		}
		if utf8.RuneCountInString(c.word) < 2 {
			continue
		}
		pairs = append(pairs, pair{w: c.word, c: c.count})
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].c != pairs[j].c {
			return pairs[i].c > pairs[j].c
		}
		li, lj := utf8.RuneCountInString(pairs[i].w), utf8.RuneCountInString(pairs[j].w)
		if li != lj {
			return li > lj
		}
		return pairs[i].w < pairs[j].w
	})
	if len(pairs) > 200 {
		pairs = pairs[:200]
	}
	out := make([]WordCount, len(pairs))
	for i, p := range pairs {
		out[i] = WordCount{Word: p.w, Count: p.c}
	}
	return out
}

func allSameRune(runes []rune) bool {
	if len(runes) <= 1 {
		return true
	}
	first := runes[0]
	for _, r := range runes[1:] {
		if r != first {
			return false
		}
	}
	return true
}

func isAllHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
