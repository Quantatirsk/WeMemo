package textseg

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"fmt"
	"hash/fnv"
	"io"
	"math"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-ego/gse"
)

//go:embed dict/s_slim.txt.gz
var zhSlimDictGZ []byte

const idleReleaseTTL = 25 * time.Second

// DomainEntities carries dynamic enterprise terms from WeCom (colleague names, org departments,
// group titles, and recurring document stems) injected into the segmenter's trie so person names
// are excluded atomically (POS "nr") and internal proper nouns stay intact.
type DomainEntities struct {
	Persons     []string
	Depts       []string
	GroupTitles []string
	DocStems    []string
}

// WordFreq represents a word/phrase and its document/message frequency.
type WordFreq struct {
	Word  string
	Count int
}

var (
	reBracketTag    = regexp.MustCompile(`\[[^\[\]\n]{1,10}\]`)
	reAtMention     = regexp.MustCompile(`@[^\s@，。！？、；：,.:;!?]{1,20}`)
	reURLNoise      = regexp.MustCompile(`(?i)https?://\S+|www\.\S+|[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}`)
	reSpeakerPrefix = regexp.MustCompile(`(?m)(^| · )[^·:：\n]{1,12}[:：]\s*`)
	reHexUUIDNoise  = regexp.MustCompile(`\b[0-9a-fA-F]{8,}\b`)
	reHonorific     = regexp.MustCompile(`^[一-龥](处|总|主任|老师|哥|姐|工|经理|博)$`)
	reGroupSuffix   = regexp.MustCompile(`(沟通小群|沟通群|协调群|工作群|讨论群|交流群|推进群|联络群|通知群|微信群|微信小群|专项群|项目群|开发组|工作组|筹备组|领导小组|小群)$`)

	// High-value workplace/tech terms injected with accurate POS tags (also overrides occasional quirks
	// in generic dictionaries such as 接口/v or 盖章/nr).
	builtinDomainDict = []struct {
		word string
		freq int
		pos  string
	}{
		{"数智化", 45000, "nz"},
		{"智能体", 45000, "nz"},
		{"大模型", 45000, "nz"},
		{"非结构化", 45000, "nz"},
		{"穿透式", 45000, "nz"},
		{"知识图谱", 45000, "nz"},
		{"工作流", 45000, "nz"},
		{"取证单", 45000, "nz"},
		{"招投标", 45000, "nz"},
		{"经济责任", 40000, "nz"},
		{"境外资产", 40000, "nz"},
		{"三峡集团", 45000, "nt"},
		{"轻享", 35000, "nz"},
		{"行云", 35000, "nz"},
		{"天眼查", 40000, "nz"},
		{"接口", 40000, "n"},
		{"联调", 35000, "vn"},
		{"盖章", 30000, "vn"},
		{"底稿", 35000, "n"},
		{"台账", 35000, "n"},
		{"复盘", 35000, "vn"},
		{"评审", 35000, "vn"},
		{"整改", 35000, "vn"},
		{"报销", 35000, "vn"},
		{"上线", 35000, "vn"},
		{"部署", 35000, "vn"},
		{"迁移", 35000, "vn"},
		{"归档", 35000, "vn"},
		{"权限", 35000, "n"},
		{"凭证", 35000, "n"},
		{"合规", 35000, "vn"},
	}

	// Substantive workplace terms preserved in word clouds even on small corpora.
	curatedBoostWords = map[string]bool{
		"审计": true, "报告": true, "方案": true, "合同": true, "项目": true, "数据": true, "系统": true, "模型": true,
		"会议": true, "会议室": true, "材料": true, "附件": true, "表格": true, "文档": true, "流程": true, "审批": true,
		"招标": true, "招投标": true, "取证单": true, "风险": true, "平台": true, "整改": true, "汇报": true, "评审": true,
		"智能体": true, "大模型": true, "数智化": true, "工作流": true, "架构": true, "演示": true, "需求": true, "开发": true,
		"测试": true, "上线": true, "部署": true, "代码": true, "接口": true, "权限": true, "财务": true, "预算": true,
		"采购": true, "凭证": true, "合规": true, "制度": true, "培训": true, "出差": true, "报销": true, "日程": true,
		"复盘": true, "总结": true, "计划": true, "进度": true, "交付": true, "清单": true, "指标": true, "分析": true,
		"研究": true, "试点": true, "创新": true, "协作": true, "底稿": true, "台账": true, "知识图谱": true,
	}

	stopTerms = map[string]bool{
		// Conversational fillers, greetings & acknowledgements
		"好的": true, "收到": true, "谢谢": true, "多谢": true, "感谢": true, "麻烦": true, "辛苦": true, "辛苦了": true,
		"一下": true, "一个": true, "一些": true, "一样": true, "一起": true, "一直": true, "一般": true, "一点": true,
		"有点": true, "可以": true, "没有": true, "已经": true, "应该": true, "需要": true, "可能": true, "觉得": true,
		"知道": true, "知道了": true, "现在": true, "然后": true, "因为": true, "所以": true, "但是": true, "如果": true,
		"还是": true, "或者": true, "什么": true, "怎么": true, "这样": true, "那样": true, "自己": true, "其实": true,
		"确实": true, "非常": true, "特别": true, "大概": true, "左右": true, "出来": true, "进去": true, "起来": true,
		"回来": true, "过去": true, "过来": true, "上面": true, "下面": true, "里面": true, "外面": true, "前面": true,
		"后面": true, "之前": true, "之后": true, "以后": true, "以前": true, "目前": true, "基本": true, "主要": true,
		"直接": true, "开始": true, "进行": true, "使用": true, "通过": true, "相关": true, "其他": true, "其它": true,
		"其中": true, "关于": true, "以及": true, "此外": true, "另外": true, "同时": true, "这里": true, "那里": true,
		"哪里": true, "这边": true, "那边": true, "这个": true, "那个": true, "我们": true, "咱们": true, "大家": true,
		"各位": true, "老师": true, "同事": true, "领导": true, "主任": true, "处长": true, "同志": true, "您好": true,
		"你好": true, "客气": true, "是不是": true, "还没": true, "试试": true, "有空": true, "发给": true, "发一下": true,
		"发给我": true, "看看": true, "我看看": true, "请查收": true, "已发送": true, "有问题": true, "没问题": true,
		"可以的": true, "是的": true, "对的": true, "不是": true, "不会": true, "不能": true, "不要": true, "不用": true,
		"不了": true, "不行": true, "不错": true, "没事": true, "没啥": true, "无意见": true, "同意": true, "确认": true,
		"确认了": true, "明白": true, "明白了": true, "好的呢": true, "好吧": true, "好呀": true, "好啊": true, "好哒": true,
		"好滴": true, "好嘞": true, "好的好的": true, "收到谢谢": true, "谢谢您": true, "一下吧": true, "行吧": true,
		"看看吧": true, "明天见": true, "稍等": true, "马上": true, "一会儿": true, "一会": true, "刚才": true,
		"拜拜": true, "再见": true, "晚安": true, "请问": true, "哈哈": true, "哈哈哈": true, "嗯嗯": true, "哦哦": true,
		"呵呵": true, "嘿嘿": true,
		// Time & generic filler nouns
		"今天": true, "明天": true, "昨天": true, "上午": true, "下午": true, "晚上": true, "中午": true, "早上": true,
		"今年": true, "明年": true, "去年": true, "本周": true, "下周": true, "上周": true,
		"时间": true, "时候": true, "地方": true, "东西": true, "事情": true, "情况": true, "问题": true, "意思": true,
		"方面": true, "内容": true, "方式": true, "部分": true, "事项": true, "感觉": true, "存在": true, "工作": true,
		"通知": true, "联系": true, "登录": true, "发送": true, "查看": true, "点击": true,
		// Chat/WeCom UI & emoji artifacts
		"群聊": true, "消息": true, "图片": true, "文件": true, "语音": true, "视频": true, "媒体": true, "多模态": true,
		"聊天记录": true, "撤回消息": true, "首次登录": true, "验证码": true, "小鱼号": true,
		"沟通小群": true, "协调群": true, "工作群": true, "讨论群": true, "交流群": true, "推进群": true,
		"抱拳": true, "捂脸": true, "玫瑰": true, "偷笑": true, "呲牙": true, "微笑": true, "握手": true, "鼓掌": true,
		"点赞": true, "大哭": true, "流泪": true, "撇嘴": true, "加油": true, "合十": true, "破涕为笑": true,
	}

	asciiStopTerms = map[string]bool{
		"ok": true, "okok": true, "hi": true, "hey": true, "hello": true, "ha": true, "haha": true, "hahaha": true,
		"http": true, "https": true, "www": true, "com": true, "cn": true, "net": true, "org": true, "gov": true,
		"html": true, "htm": true, "php": true, "jsp": true, "asp": true, "xml": true, "css": true, "js": true,
		"png": true, "jpg": true, "jpeg": true, "gif": true, "bmp": true, "svg": true, "webp": true,
		"mp4": true, "mov": true, "mp3": true, "wav": true, "silk": true, "zip": true, "rar": true, "tar": true,
		"gz": true, "7z": true, "doc": true, "docx": true, "xls": true, "xlsx": true, "ppt": true, "pptx": true,
		"pdf": true, "csv": true, "txt": true, "md": true, "yml": true, "yaml": true, "json": true,
		"vodfiles": true, "clipbord": true, "clipboard": true,
		"the": true, "and": true, "for": true, "with": true, "from": true, "this": true, "that": true, "have": true,
		"are": true, "was": true, "not": true, "you": true, "your": true, "can": true, "will": true, "all": true,
		"true": true, "false": true, "null": true, "none": true, "undefined": true, "auto": true, "utf": true,
		"font": true, "size": true, "style": true, "span": true, "div": true, "text": true, "type": true, "name": true,
		"color": true, "width": true, "height": true, "left": true, "right": true, "bold": true, "px": true, "pt": true,
		"class": true, "id": true, "no": true, "yes": true, "to": true, "of": true, "in": true, "on": true, "at": true,
		"by": true, "is": true, "it": true, "as": true, "be": true, "or": true, "an": true, "if": true, "do": true, "so": true,
	}

	// Overly broad 2-char abstract nouns downweighted slightly when richer compound proper nouns exist in a topic cluster.
	broad2CharNouns = map[string]bool{
		"系统": true, "数据": true, "平台": true, "项目": true, "方案": true,
		"报告": true, "材料": true, "意见": true, "中心": true, "结果": true,
		"信息": true, "管理": true, "服务": true, "功能": true, "集团": true,
	}
)

// Analyzer wraps a concurrency-safe read-only gse.Segmenter enriched with enterprise WeCom entities.
type Analyzer struct {
	seg        gse.Segmenter
	knownNames map[string]struct{}
}

var (
	cacheMu        sync.Mutex
	cachedAnalyzer *Analyzer
	cachedSig      uint64
	cachedGen      uint64
	idleTimer      *time.Timer
)

// AcquireAnalyzer returns a shared concurrency-safe Analyzer enriched with the supplied WeCom entities.
// The underlying dictionary (~24 MiB) is loaded lazily on demand and automatically released after 25s
// of inactivity so idle desktop RAM stays at 0 MiB.
func AcquireAnalyzer(entities DomainEntities) *Analyzer {
	norm := normalizeEntities(entities)
	sig := entitySignature(norm)

	cacheMu.Lock()
	if cachedAnalyzer != nil && cachedSig == sig {
		if idleTimer != nil {
			idleTimer.Reset(idleReleaseTTL)
		}
		a := cachedAnalyzer
		cacheMu.Unlock()
		return a
	}
	cacheMu.Unlock()

	built := buildAnalyzer(norm)

	cacheMu.Lock()
	cachedAnalyzer = built
	cachedSig = sig
	cachedGen++
	gen := cachedGen
	if idleTimer != nil {
		idleTimer.Stop()
	}
	idleTimer = time.AfterFunc(idleReleaseTTL, func() {
		cacheMu.Lock()
		if cachedGen == gen {
			cachedAnalyzer = nil
			cachedSig = 0
		}
		cacheMu.Unlock()
	})
	cacheMu.Unlock()
	return built
}

// ReleaseIdle releases the cached dictionary immediately (used by tests or explicit memory reclamation).
func ReleaseIdle() {
	cacheMu.Lock()
	cachedAnalyzer = nil
	cachedSig = 0
	cachedGen++
	if idleTimer != nil {
		idleTimer.Stop()
		idleTimer = nil
	}
	cacheMu.Unlock()
}

func normalizeEntities(e DomainEntities) DomainEntities {
	cleanList := func(in []string, minR, maxR int, capN int) []string {
		if len(in) == 0 {
			return nil
		}
		seen := make(map[string]struct{}, len(in))
		out := make([]string, 0, len(in))
		for _, raw := range in {
			s := strings.TrimSpace(raw)
			if s == "" || strings.ContainsAny(s, " \t\r\n") {
				continue
			}
			rl := utf8.RuneCountInString(s)
			if rl < minR || rl > maxR {
				continue
			}
			if _, dup := seen[s]; dup {
				continue
			}
			seen[s] = struct{}{}
			out = append(out, s)
		}
		sort.Strings(out)
		if len(out) > capN {
			out = out[:capN]
		}
		return out
	}

	cleanedGroups := make([]string, 0, len(e.GroupTitles))
	for _, gt := range e.GroupTitles {
		if cl := CleanGroupTitle(gt); cl != "" {
			cleanedGroups = append(cleanedGroups, cl)
		}
	}

	return DomainEntities{
		Persons:     cleanList(e.Persons, 2, 4, 5000),
		Depts:       cleanList(e.Depts, 2, 10, 1000),
		GroupTitles: cleanList(cleanedGroups, 3, 8, 600),
		DocStems:    cleanList(e.DocStems, 3, 8, 600),
	}
}

func entitySignature(e DomainEntities) uint64 {
	h := fnv.New64a()
	writeGroup := func(tag string, list []string) {
		_, _ = h.Write([]byte(tag))
		for _, s := range list {
			_, _ = h.Write([]byte(s))
			_, _ = h.Write([]byte{0})
		}
	}
	writeGroup("P:", e.Persons)
	writeGroup("D:", e.Depts)
	writeGroup("G:", e.GroupTitles)
	writeGroup("S:", e.DocStems)
	return h.Sum64()
}

func buildAnalyzer(e DomainEntities) *Analyzer {
	knownNames := make(map[string]struct{}, len(e.Persons))
	for _, p := range e.Persons {
		knownNames[p] = struct{}{}
	}

	var dictBuf bytes.Buffer
	dictBuf.Grow(2_600_000)

	if gr, err := gzip.NewReader(bytes.NewReader(zhSlimDictGZ)); err == nil {
		_, _ = io.Copy(&dictBuf, gr)
		_ = gr.Close()
	}
	if dictBuf.Len() > 0 && dictBuf.Bytes()[dictBuf.Len()-1] != '\n' {
		dictBuf.WriteByte('\n')
	}

	// Append dynamic WeCom entities at the tail so they take precedence over base dictionary tags.
	for _, dt := range builtinDomainDict {
		fmt.Fprintf(&dictBuf, "%s %d %s\n", dt.word, dt.freq, dt.pos)
	}
	for _, p := range e.Persons {
		fmt.Fprintf(&dictBuf, "%s 50000 nr\n", p)
	}
	for _, d := range e.Depts {
		if _, isPerson := knownNames[d]; !isPerson {
			fmt.Fprintf(&dictBuf, "%s 30000 nt\n", d)
		}
	}
	for _, g := range e.GroupTitles {
		if _, isPerson := knownNames[g]; !isPerson && !stopTerms[g] {
			fmt.Fprintf(&dictBuf, "%s 18000 nz\n", g)
		}
	}
	for _, st := range e.DocStems {
		if _, isPerson := knownNames[st]; !isPerson && !stopTerms[st] {
			fmt.Fprintf(&dictBuf, "%s 15000 nz\n", st)
		}
	}

	var seg gse.Segmenter
	seg.SkipSubSeg = true
	seg.SkipLog = true
	seg.NotLoadHMM = true
	_ = seg.LoadDictStr(dictBuf.String())

	return &Analyzer{
		seg:        seg,
		knownNames: knownNames,
	}
}

// CleanGroupTitle strips trailing chat-group boilerplate suffixes ("工作组", "沟通小群", "通知群", etc.).
func CleanGroupTitle(title string) string {
	t := strings.TrimSpace(title)
	if t == "" {
		return ""
	}
	t = reGroupSuffix.ReplaceAllString(t, "")
	t = strings.Trim(t, "-_—–·()（）[]【】 ")
	return strings.TrimSpace(t)
}

// SanitizeText strips emoji tags, @mentions, URLs/emails, speaker prefixes, and hex/UUID tokens.
func SanitizeText(text string) string {
	clean := reBracketTag.ReplaceAllString(text, " ")
	clean = reAtMention.ReplaceAllString(clean, " ")
	clean = reURLNoise.ReplaceAllString(clean, " ")
	clean = reSpeakerPrefix.ReplaceAllString(clean, " ")
	return reHexUUIDNoise.ReplaceAllString(clean, " ")
}

func isNounLikePOS(pos string) bool {
	switch pos {
	case "n", "nz", "nt", "ns", "nw", "vn", "eng", "j":
		return true
	}
	return strings.HasPrefix(pos, "n") && pos != "nr" && pos != "nrfg" && pos != "nrt"
}

func isASCIIWord(s string) bool {
	if len(s) < 2 || len(s) > 18 {
		return false
	}
	letters := 0
	digits := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			letters++
		} else if c >= '0' && c <= '9' {
			digits++
		} else if c != '_' && c != '-' && c != '.' && c != '+' {
			return false
		}
	}
	if letters == 0 || digits*2 >= len(s) {
		return false
	}
	low := strings.ToLower(s)
	if asciiStopTerms[low] {
		return false
	}
	if len(low) >= 8 && isAllHex(low) {
		return false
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
	return len(s) > 0
}

func containsHan(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

func (a *Analyzer) isStopOrPerson(w string) bool {
	if stopTerms[w] || asciiStopTerms[strings.ToLower(w)] {
		return true
	}
	if a != nil {
		if _, isName := a.knownNames[w]; isName {
			return true
		}
	}
	return reHonorific.MatchString(w)
}

type cleanTok struct {
	text    string
	pos     string
	rlen    int
	isASCII bool
}

func (a *Analyzer) classifyChunkToken(sp gse.SegPos) (cleanTok, bool) {
	raw := strings.TrimSpace(sp.Text)
	if raw == "" {
		return cleanTok{}, false
	}
	if !containsHan(raw) {
		trimmed := strings.Trim(raw, "._-/")
		if !isASCIIWord(trimmed) {
			return cleanTok{}, false
		}
		norm := trimmed
		if len(norm) <= 4 {
			norm = strings.ToUpper(norm)
		}
		if a.isStopOrPerson(norm) {
			return cleanTok{}, false
		}
		return cleanTok{text: norm, pos: "eng", rlen: len(norm), isASCII: true}, true
	}

	if !isNounLikePOS(sp.Pos) {
		return cleanTok{}, false
	}
	if a.isStopOrPerson(raw) {
		return cleanTok{}, false
	}
	rl := utf8.RuneCountInString(raw)
	if rl < 2 {
		return cleanTok{}, false
	}
	return cleanTok{text: raw, pos: sp.Pos, rlen: rl, isASCII: false}, true
}

type tokenBoundaryStat struct {
	isASCII   bool
	freeLeft  int
	freeRight int
	leftTok   map[string]int
	rightTok  map[string]int
}

func (s *tokenBoundaryStat) sideValid(free int, mp map[string]int, clusterSize int) bool {
	tot := free
	maxC := 0
	for _, c := range mp {
		tot += c
		if c > maxC {
			maxC = c
		}
	}
	if tot <= 0 {
		return false
	}
	if float64(maxC) > 0.65*float64(tot) {
		return false
	}
	if free >= 1 {
		return true
	}
	if len(mp) >= 2 && float64(maxC) <= 0.55*float64(tot) {
		return true
	}
	return clusterSize < 6 && len(mp) >= 2
}

// PhraseSession accumulates token-aligned noun-phrase candidates and their left/right neighbor token
// distributions across a corpus of episodes so topic labels never suffer mid-word truncation.
type PhraseSession struct {
	analyzer *Analyzer
	stats    map[string]*tokenBoundaryStat
}

// NewPhraseSession creates a fresh per-corpus phrase accumulator backed by this Analyzer.
func (a *Analyzer) NewPhraseSession() *PhraseSession {
	return &PhraseSession{
		analyzer: a,
		stats:    make(map[string]*tokenBoundaryStat, 4096),
	}
}

func (s *PhraseSession) getStat(phrase string, isASCII bool) *tokenBoundaryStat {
	st, ok := s.stats[phrase]
	if !ok {
		st = &tokenBoundaryStat{
			isASCII:  isASCII,
			leftTok:  make(map[string]int, 4),
			rightTok: make(map[string]int, 4),
		}
		s.stats[phrase] = st
	}
	return st
}

// ExtractDocTerms tokenizes one episode/document into deduplicated, token-aligned noun phrases (2..14 runes)
// while recording exact left/right neighbor token context for boundary-completeness filtering.
func (s *PhraseSession) ExtractDocTerms(text string) []string {
	if s == nil || s.analyzer == nil || strings.TrimSpace(text) == "" {
		return nil
	}
	clean := SanitizeText(text)
	posTokens := s.analyzer.seg.Pos(clean, false)
	seen := make(map[string]struct{}, 24)
	var out []string

	var run []cleanTok
	flushRun := func() {
		m := len(run)
		if m == 0 {
			return
		}
		for a := 0; a < m; a++ {
			var sb strings.Builder
			rSum := 0
			allASCII := true
			for b := a; b < m && b-a < 5; b++ {
				if b > a && run[b-1].isASCII && run[b].isASCII {
					sb.WriteByte(' ')
					rSum++
				}
				if !run[b].isASCII {
					allASCII = false
				}
				sb.WriteString(run[b].text)
				rSum += run[b].rlen
				if rSum > 14 {
					break
				}
				if rSum < 2 {
					continue
				}
				phrase := sb.String()
				if s.analyzer.isStopOrPerson(phrase) {
					continue
				}
				st := s.getStat(phrase, allASCII)
				if a == 0 {
					st.freeLeft++
				} else {
					st.leftTok[run[a-1].text]++
				}
				if b == m-1 {
					st.freeRight++
				} else {
					st.rightTok[run[b+1].text]++
				}
				if _, dup := seen[phrase]; !dup {
					seen[phrase] = struct{}{}
					out = append(out, phrase)
				}
			}
		}
		run = run[:0]
	}

	for _, sp := range posTokens {
		if ct, ok := s.analyzer.classifyChunkToken(sp); ok {
			run = append(run, ct)
		} else {
			flushRun()
		}
	}
	flushRun()
	return out
}

// RankClusterKeywords selects top distinct topic keywords for a cluster using token-level boundary
// independence, maximal-phrase consolidation, and TF-IDF with complete-phrase length weighting.
func (s *PhraseSession) RankClusterKeywords(
	localTF, globalDF map[string]int,
	clusterSize int,
	totalN float64,
	limit int,
) []string {
	terms := make([]string, 0, len(localTF))
	for t, tf := range localTF {
		if tf < 2 && clusterSize > 2 && len(localTF) > 6 {
			continue
		}
		if s != nil {
			st := s.stats[t]
			if st == nil {
				continue
			}
			if !st.isASCII {
				if !st.sideValid(st.freeLeft, st.leftTok, clusterSize) || !st.sideValid(st.freeRight, st.rightTok, clusterSize) {
					continue
				}
			}
		}
		terms = append(terms, t)
	}
	if len(terms) == 0 {
		for t := range localTF {
			if s == nil {
				terms = append(terms, t)
				continue
			}
			if st := s.stats[t]; st != nil && (st.isASCII || (st.freeLeft >= 1 && st.freeRight >= 1)) {
				terms = append(terms, t)
			}
		}
	}

	// Maximal-phrase consolidation: suppress shorter substrings explained mostly (>=50%) by a longer complete phrase.
	suppressed := make(map[string]bool)
	sort.Slice(terms, func(i, j int) bool {
		ri, rj := utf8.RuneCountInString(terms[i]), utf8.RuneCountInString(terms[j])
		if ri != rj {
			return ri > rj
		}
		return localTF[terms[i]] > localTF[terms[j]]
	})
	for i, longer := range terms {
		if suppressed[longer] {
			continue
		}
		rl := utf8.RuneCountInString(longer)
		if rl < 3 {
			continue
		}
		tfLong := localTF[longer]
		for j := i + 1; j < len(terms); j++ {
			shorter := terms[j]
			if suppressed[shorter] || utf8.RuneCountInString(shorter) >= rl {
				continue
			}
			if strings.Contains(longer, shorter) && float64(tfLong) >= 0.50*float64(localTF[shorter]) {
				suppressed[shorter] = true
			}
		}
	}

	type scored struct {
		term  string
		score float64
	}
	list := make([]scored, 0, len(terms))
	for _, term := range terms {
		if suppressed[term] {
			continue
		}
		tf := localTF[term]
		df := globalDF[term]
		idf := math.Log(1.0 + totalN/float64(max(1, df)))
		rlen := utf8.RuneCountInString(term)
		lenBonus := 1.0
		if rlen >= 7 && rlen <= 14 {
			lenBonus = 1.45
		} else if rlen >= 4 && rlen <= 6 {
			lenBonus = 1.32
		} else if rlen == 3 {
			lenBonus = 1.15
		} else if rlen == 2 {
			if broad2CharNouns[term] {
				lenBonus = 0.72
			} else {
				lenBonus = 0.92
			}
		}
		list = append(list, scored{term: term, score: float64(tf) * (0.35 + idf) * lenBonus})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].score != list[j].score {
			return list[i].score > list[j].score
		}
		return list[i].term < list[j].term
	})

	out := make([]string, 0, limit)
	for _, item := range list {
		dup := false
		for _, prev := range out {
			if strings.Contains(prev, item.term) || strings.Contains(item.term, prev) || hasSharedCJKRun(prev, item.term, 3) {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		out = append(out, item.term)
		if len(out) >= limit {
			break
		}
	}
	return out
}

// ExtractStandaloneTerms extracts complete noun-phrase chunks from a single short text
// (e.g. a document title stem or conversation seed) without blind mid-word slicing.
func (a *Analyzer) ExtractStandaloneTerms(text string) []string {
	if a == nil || strings.TrimSpace(text) == "" {
		return nil
	}
	clean := SanitizeText(text)
	posTokens := a.seg.Pos(clean, false)
	seen := make(map[string]struct{}, 12)
	var out []string
	emit := func(w string) {
		if _, dup := seen[w]; !dup && !a.isStopOrPerson(w) {
			seen[w] = struct{}{}
			out = append(out, w)
		}
	}

	var run []cleanTok
	flushRun := func() {
		if len(run) == 0 {
			return
		}
		// Emit the full contiguous noun phrase (if <= 12 runes) plus its atomic noun tokens (>= 2 runes).
		var full strings.Builder
		rSum := 0
		for i, ct := range run {
			if i > 0 && run[i-1].isASCII && ct.isASCII {
				full.WriteByte(' ')
				rSum++
			}
			full.WriteString(ct.text)
			rSum += ct.rlen
		}
		if rSum >= 2 && rSum <= 12 {
			emit(full.String())
		}
		if len(run) > 1 {
			for _, ct := range run {
				if ct.rlen >= 2 {
					emit(ct.text)
				}
			}
		}
		run = run[:0]
	}

	for _, sp := range posTokens {
		if ct, ok := a.classifyChunkToken(sp); ok {
			run = append(run, ct)
		} else {
			flushRun()
		}
	}
	flushRun()
	return out
}

// WordFrequencies computes clean message-level noun & compound-phrase frequencies for word clouds,
// filtering out conversational fillers, time words, pure verbs, and colleague names via POS tags.
func (a *Analyzer) WordFrequencies(messages []string) []WordFreq {
	if a == nil || len(messages) == 0 {
		return make([]WordFreq, 0)
	}

	type wfStat struct {
		msgCount   int
		isASCII    bool
		freeLeft   int
		freeRight  int
		leftTok    map[string]int
		rightTok   map[string]int
		caseCounts map[string]int
	}
	stats := make(map[string]*wfStat, 2048)
	getStat := func(key string, isASCII bool) *wfStat {
		st, ok := stats[key]
		if !ok {
			st = &wfStat{
				isASCII:  isASCII,
				leftTok:  make(map[string]int, 3),
				rightTok: make(map[string]int, 3),
			}
			if isASCII {
				st.caseCounts = make(map[string]int, 2)
			}
			stats[key] = st
		}
		return st
	}

	seenInMsg := make(map[string]struct{}, 24)
	var run []cleanTok

	for _, rawMsg := range messages {
		if rawMsg == "" {
			continue
		}
		cleaned := rawMsg
		if strings.Contains(strings.ToLower(cleaned), "http") {
			cleaned = reURLNoise.ReplaceAllString(cleaned, " ")
		}
		if strings.IndexByte(cleaned, '[') >= 0 {
			cleaned = reBracketTag.ReplaceAllString(cleaned, " ")
		}
		if strings.IndexByte(cleaned, '@') >= 0 {
			cleaned = reAtMention.ReplaceAllString(cleaned, " ")
		}

		clear(seenInMsg)
		run = run[:0]

		flushRun := func() {
			m := len(run)
			if m == 0 {
				return
			}
			for i := 0; i < m; i++ {
				var sb strings.Builder
				rSum := 0
				allASCII := true
				for j := i; j < m && j-i < 3; j++ {
					if j > i && run[j-1].isASCII && run[j].isASCII {
						sb.WriteByte(' ')
						rSum++
					}
					if !run[j].isASCII {
						allASCII = false
					}
					sb.WriteString(run[j].text)
					rSum += run[j].rlen
					if rSum > 8 {
						break
					}
					if rSum < 2 {
						continue
					}
					phrase := sb.String()
					if a.isStopOrPerson(phrase) {
						continue
					}
					key := phrase
					if allASCII {
						key = strings.ToLower(phrase)
					}
					st := getStat(key, allASCII)
					if allASCII {
						st.caseCounts[phrase]++
					}
					if i == 0 {
						st.freeLeft++
					} else {
						st.leftTok[run[i-1].text]++
					}
					if j == m-1 {
						st.freeRight++
					} else {
						st.rightTok[run[j+1].text]++
					}
					if _, dup := seenInMsg[key]; !dup {
						seenInMsg[key] = struct{}{}
						st.msgCount++
					}
				}
			}
			run = run[:0]
		}

		for _, sp := range a.seg.Pos(cleaned, false) {
			if ct, ok := a.classifyChunkToken(sp); ok {
				run = append(run, ct)
			} else {
				flushRun()
			}
		}
		flushRun()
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
		rl := utf8.RuneCountInString(key)
		if rl < 2 {
			continue
		}
		boosted := curatedBoostWords[key]
		if !boosted && len(messages) >= 20 {
			bs := tokenBoundaryStat{
				freeLeft:  st.freeLeft,
				freeRight: st.freeRight,
				leftTok:   st.leftTok,
				rightTok:  st.rightTok,
			}
			if !bs.sideValid(bs.freeLeft, bs.leftTok, len(messages)) || !bs.sideValid(bs.freeRight, bs.rightTok, len(messages)) {
				continue
			}
		}
		survivors[key] = cand{
			key:     key,
			word:    key,
			runeLen: rl,
			count:   st.msgCount,
			boosted: boosted,
		}
	}

	// Substring absorption: collapse sub-words largely explained by a longer compound phrase.
	suppressed := make(map[string]bool)
	candList := make([]cand, 0, len(survivors))
	for _, c := range survivors {
		candList = append(candList, c)
	}
	sort.Slice(candList, func(i, j int) bool {
		if candList[i].runeLen != candList[j].runeLen {
			return candList[i].runeLen > candList[j].runeLen
		}
		return candList[i].count > candList[j].count
	})
	for i, longer := range candList {
		if suppressed[longer.key] || longer.isASCII || longer.runeLen < 3 {
			continue
		}
		for j := i + 1; j < len(candList); j++ {
			shorter := candList[j]
			if suppressed[shorter.key] || shorter.isASCII || shorter.runeLen >= longer.runeLen {
				continue
			}
			if !strings.Contains(longer.word, shorter.word) {
				continue
			}
			threshold := 0.55
			if shorter.boosted {
				threshold = 0.85
			}
			if float64(longer.count) >= threshold*float64(shorter.count) {
				suppressed[shorter.key] = true
			}
		}
	}

	out := make([]WordFreq, 0, len(candList))
	for _, c := range candList {
		if suppressed[c.key] {
			continue
		}
		out = append(out, WordFreq{Word: c.word, Count: c.count})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		li, lj := utf8.RuneCountInString(out[i].Word), utf8.RuneCountInString(out[j].Word)
		if li != lj {
			return li > lj
		}
		return out[i].Word < out[j].Word
	})
	return out
}

// BuildTopicLabel builds a concise, balanced display label from ranked keywords and optional fallback group title.
func BuildTopicLabel(keywords []string, topConv string, idx int) string {
	cleanConv := CleanGroupTitle(topConv)
	if len(keywords) >= 2 {
		l0 := utf8.RuneCountInString(keywords[0])
		if l0 >= 9 {
			for _, kw := range keywords[1:] {
				if l0+utf8.RuneCountInString(kw) <= 17 {
					return keywords[0] + " · " + kw
				}
			}
			return keywords[0]
		}
		return keywords[0] + " · " + keywords[1]
	}
	if len(keywords) == 1 {
		if cleanConv != "" && !strings.Contains(cleanConv, keywords[0]) && !strings.Contains(keywords[0], cleanConv) {
			if utf8.RuneCountInString(keywords[0]) >= 9 {
				return keywords[0]
			}
			return truncateRunes(cleanConv, 10) + " · " + keywords[0]
		}
		return keywords[0]
	}
	if cleanConv != "" {
		return truncateRunes(cleanConv, 14)
	}
	return fmt.Sprintf("语义议题 #%d", idx+1)
}

func hasSharedCJKRun(a, b string, minRun int) bool {
	ra, rb := []rune(a), []rune(b)
	if len(ra) < minRun || len(rb) < minRun {
		return false
	}
	for i := 0; i+minRun <= len(ra); i++ {
		if strings.Contains(b, string(ra[i:i+minRun])) {
			return true
		}
	}
	return false
}

func truncateRunes(s string, maxR int) string {
	r := []rune(s)
	if len(r) <= maxR {
		return s
	}
	return string(r[:maxR]) + "…"
}
