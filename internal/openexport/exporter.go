package openexport

import (
	"bufio"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	_ "modernc.org/sqlite"

	"wememo/internal/platform"
	"wememo/internal/protobuf"
	"wememo/internal/storage"
)

const (
	sqliteBatchSize    = 2000
	maxSafeFilenameLen = 72
)

// DefaultExportRoot returns the default parent directory for HTML & open data exports.
func DefaultExportRoot() string {
	return platform.DefaultExportRootDir()
}

// Export streams decoded messages from src into a self-contained open export directory:
//   - messages.jsonl (always)
//   - users.json, conversations.json, manifest.json (always)
//   - messages.csv (optional UTF-8 BOM flat table)
//   - archive.sqlite (optional flat indexed SQLite)
//   - media/ (optional SHA-256 deduplicated attachments)
//   - viewer.html (optional zero-dependency single-file offline chat viewer)
func Export(ctx context.Context, src Source, req OpenExportRequest, onProgress func(OpenExportProgress)) (*OpenExportManifest, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if src == nil {
		return nil, "", errors.New("导出数据源未就绪")
	}
	start := time.Now()
	req = NormalizeRequest(req)

	filter, err := parseFilter(req)
	if err != nil {
		return nil, "", err
	}

	outDir := req.TargetDir
	if outDir == "" {
		stamp := time.Now().In(protobuf.BeijingTZ).Format("20060102_150405")
		outDir = filepath.Join(DefaultExportRoot(), "WeMemo_Export_"+stamp)
	}
	if abs, aerr := filepath.Abs(outDir); aerr == nil {
		outDir = filepath.Clean(abs)
	}

	// Never write inside any WeCom source container.
	for _, root := range src.ProtectedRoots() {
		if root != "" && storage.IsWithinDir(root, outDir) {
			return nil, "", errors.New("导出目录不能位于企微原始数据目录内部")
		}
	}

	emit := func(p OpenExportProgress) {
		if onProgress == nil {
			return
		}
		p.OutputDir = outDir
		p.ElapsedMs = time.Since(start).Milliseconds()
		onProgress(p)
	}

	emit(OpenExportProgress{
		Running:    true,
		Stage:      "prepare",
		StageLabel: "准备导出目录",
		Percent:    2,
		Detail:     "正在创建开放导出目录与输出流…",
	})

	if err := os.MkdirAll(outDir, 0o700); err != nil {
		return nil, outDir, fmt.Errorf("创建导出目录失败: %w", err)
	}

	// Remove any stale manifest.json before writing so an interrupted re-export can never look complete.
	manifestPath := filepath.Join(outDir, "manifest.json")
	_ = os.Remove(manifestPath)

	jsonlPath := filepath.Join(outDir, "messages.jsonl")
	csvPath := filepath.Join(outDir, "messages.csv")
	sqlitePath := filepath.Join(outDir, "archive.sqlite")
	usersPath := filepath.Join(outDir, "users.json")
	convsPath := filepath.Join(outDir, "conversations.json")
	viewerPath := filepath.Join(outDir, "viewer.html")

	// Register cleanup BEFORE opening output handles so LIFO defers close all files first
	// (required on Windows) and remove partial artifacts if the export cancels or fails.
	committed := false
	defer func() {
		if committed {
			return
		}
		for _, p := range []string{
			manifestPath,
			jsonlPath,
			csvPath,
			sqlitePath,
			sqlitePath + "-wal",
			sqlitePath + "-shm",
			sqlitePath + "-journal",
			usersPath,
			convsPath,
			viewerPath,
		} {
			_ = os.Remove(p)
		}
	}()

	// 1. Open messages.jsonl writer
	jsonlFile, err := os.OpenFile(jsonlPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, outDir, fmt.Errorf("创建 messages.jsonl 失败: %w", err)
	}
	defer jsonlFile.Close()
	jsonlBuf := bufio.NewWriterSize(jsonlFile, 256<<10)

	// 2. Optional CSV writer (UTF-8 BOM so Excel opens Chinese seamlessly)
	var (
		csvFile   *os.File
		csvBuf    *bufio.Writer
		csvWriter *csv.Writer
	)
	if req.IncludeCSV {
		csvFile, err = os.OpenFile(csvPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return nil, outDir, fmt.Errorf("创建 messages.csv 失败: %w", err)
		}
		defer csvFile.Close()
		csvBuf = bufio.NewWriterSize(csvFile, 256<<10)
		_, _ = csvBuf.Write([]byte{0xEF, 0xBB, 0xBF})
		csvWriter = csv.NewWriter(csvBuf)
		if err := csvWriter.Write([]string{
			"id", "conv_id", "conv_title", "conv_type", "ts", "time",
			"sender_id", "sender_name", "sender_dept", "is_self", "type", "text",
			"mentions", "quote_sender", "quote_text", "attachment_names", "attachment_paths",
		}); err != nil {
			return nil, outDir, err
		}
	}

	// 3. Optional flat archive.sqlite writer
	var sqlSink *sqliteSink
	if req.IncludeSQLite {
		sqlSink, err = openSQLiteSink(sqlitePath)
		if err != nil {
			return nil, outDir, fmt.Errorf("创建 archive.sqlite 失败: %w", err)
		}
		defer sqlSink.Close()
	}

	// 4. Optional single-file viewer.html message temp buffer (streamed to disk to keep RAM bounded)
	var (
		htmlMsgTmp   *os.File
		htmlMsgBuf   *bufio.Writer
		htmlMsgCount int
		activeSender = make(map[string][2]string, 256)
	)
	if req.IncludeHTML {
		htmlMsgTmp, err = os.CreateTemp(outDir, ".viewer-msgs-*.tmp")
		if err != nil {
			return nil, outDir, fmt.Errorf("创建 HTML 缓存失败: %w", err)
		}
		tmpName := htmlMsgTmp.Name()
		defer func() {
			_ = htmlMsgTmp.Close()
			_ = os.Remove(tmpName)
		}()
		htmlMsgBuf = bufio.NewWriterSize(htmlMsgTmp, 256<<10)
	}

	// Media deduplicator (by sourcePath and SHA-256 content hash)
	mediaBySrc := make(map[string]string, 256)
	mediaByHash := make(map[string]string, 256)
	var (
		mediaCount int
		mediaBytes int64
	)

	archiveMedia := func(att *Attachment) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if req.MediaMode == MediaModeNone || att.SourcePath == "" {
			return nil
		}
		if req.MediaMode == MediaModeLight && att.Kind == "video" {
			return nil
		}
		if rel, ok := mediaBySrc[att.SourcePath]; ok {
			att.Path = rel
			return nil
		}
		// Never follow symlinks outside WeCom container; skip missing/non-regular source files.
		lst, lerr := os.Lstat(att.SourcePath)
		if lerr != nil || lst.Mode()&os.ModeSymlink != 0 || !lst.Mode().IsRegular() || lst.Size() <= 0 {
			return nil
		}
		hashHex, size, herr := hashFileSHA256(ctx, att.SourcePath)
		if herr != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return nil
		}
		if rel, ok := mediaByHash[hashHex]; ok {
			mediaBySrc[att.SourcePath] = rel
			att.Path = rel
			return nil
		}
		safeName := sanitizeExportFilename(att.Name, att.SourcePath)
		sub := hashHex[:2]
		relPath := filepath.ToSlash(filepath.Join("media", sub, hashHex[:12]+"_"+safeName))
		dstAbs := filepath.Join(outDir, filepath.FromSlash(relPath))
		if err := os.MkdirAll(filepath.Dir(dstAbs), 0o700); err != nil {
			return fmt.Errorf("创建导出媒体目录失败: %w", err)
		}
		if err := storage.CloneOrCopyAtomic(ctx, att.SourcePath, dstAbs, 0o600); err != nil {
			return fmt.Errorf("复制导出媒体失败 (%s): %w", safeName, err)
		}
		mediaByHash[hashHex] = relPath
		mediaBySrc[att.SourcePath] = relPath
		att.Path = relPath
		if att.Size <= 0 {
			att.Size = size
		}
		mediaCount++
		mediaBytes += size
		return nil
	}

	var (
		allUsers      = make([]User, 0)
		convByID      = make(map[string]*Conversation)
		convOrder     []string
		totalEstimate int
		msgCount      int
		lastEmit      = time.Now()
	)

	err = src.StreamOpenExport(ctx, filter,
		func(users []User, convs []Conversation, est int) {
			if users != nil {
				allUsers = users
			} else {
				allUsers = make([]User, 0)
			}
			totalEstimate = est
			for i := range convs {
				c := convs[i]
				c.MessageCount = 0
				c.FirstTS = 0
				c.LastTS = 0
				c.FirstTime = ""
				c.LastTime = ""
				convByID[c.ConvID] = &c
				convOrder = append(convOrder, c.ConvID)
			}
			emit(OpenExportProgress{
				Running:    true,
				Stage:      "stream",
				StageLabel: "解码并导出聊天记录",
				Percent:    6,
				Total:      est,
				Detail:     fmt.Sprintf("已加载 %d 个会话、%d 位联系人，开始流式导出…", len(convs), len(users)),
			})
		},
		func(m Message) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			for i := range m.Attachments {
				if merr := archiveMedia(&m.Attachments[i]); merr != nil {
					return merr
				}
			}

			// Track active conversation stats
			c, ok := convByID[m.ConvID]
			if !ok {
				c = &Conversation{
					ConvID: m.ConvID,
					Title:  m.ConvTitle,
					Type:   m.ConvType,
				}
				convByID[m.ConvID] = c
				convOrder = append(convOrder, m.ConvID)
			}
			c.MessageCount++
			if c.FirstTS == 0 || (m.TS > 0 && m.TS < c.FirstTS) {
				c.FirstTS = m.TS
				c.FirstTime = m.Time
			}
			if m.TS > c.LastTS {
				c.LastTS = m.TS
				c.LastTime = m.Time
			}

			// 1. JSONL line
			lineBytes, jerr := json.Marshal(m)
			if jerr != nil {
				return jerr
			}
			if _, werr := jsonlBuf.Write(lineBytes); werr != nil {
				return werr
			}
			if werr := jsonlBuf.WriteByte('\n'); werr != nil {
				return werr
			}

			// 2. CSV row
			if csvWriter != nil {
				if cerr := csvWriter.Write(messageToCSVRow(m)); cerr != nil {
					return cerr
				}
			}

			// 3. SQLite row
			if sqlSink != nil {
				if serr := sqlSink.AddMessage(m); serr != nil {
					return serr
				}
			}

			// 4. HTML compact embedded JSON array element (all messages included without truncation,
			//    deduplicating repeated conv/sender metadata and escaping `<`/`>`/`&` safely).
			if htmlMsgBuf != nil {
				if m.SenderID != "" {
					if prev, ok := activeSender[m.SenderID]; !ok || (prev[0] == "" && m.SenderName != "") {
						activeSender[m.SenderID] = [2]string{m.SenderName, m.SenderDept}
					}
				}
				compactBytes, cerr := json.Marshal(toViewerMessage(m))
				if cerr != nil {
					return cerr
				}
				if htmlMsgCount > 0 {
					_ = htmlMsgBuf.WriteByte(',')
				}
				if _, werr := htmlMsgBuf.Write(escapeHTMLScriptJSON(compactBytes)); werr != nil {
					return werr
				}
				htmlMsgCount++
			}

			msgCount++
			if msgCount%200 == 0 && time.Since(lastEmit) >= 180*time.Millisecond {
				lastEmit = time.Now()
				pct := 10
				if totalEstimate > 0 {
					pct = 8 + min(78, msgCount*78/totalEstimate)
				} else {
					pct = min(84, 10+msgCount/500)
				}
				emit(OpenExportProgress{
					Running:      true,
					Stage:        "stream",
					StageLabel:   "解码并导出聊天记录",
					Percent:      pct,
					Done:         msgCount,
					Total:        totalEstimate,
					MessageCount: msgCount,
					MediaCount:   mediaCount,
					MediaBytes:   mediaBytes,
					Detail:       fmt.Sprintf("已导出 %d 条消息 · %d 个媒体附件", msgCount, mediaCount),
				})
			}
			return nil
		},
	)
	if err != nil {
		return nil, outDir, err
	}

	emit(OpenExportProgress{
		Running:      true,
		Stage:        "finalize",
		StageLabel:   "写入索引与离线查看器",
		Percent:      88,
		Done:         msgCount,
		Total:        max(msgCount, totalEstimate),
		MessageCount: msgCount,
		MediaCount:   mediaCount,
		MediaBytes:   mediaBytes,
		Detail:       "正在刷新输出文件并生成元信息与查看器…",
	})

	// Flush JSONL and CSV
	if err := jsonlBuf.Flush(); err != nil {
		return nil, outDir, err
	}
	if csvWriter != nil {
		csvWriter.Flush()
		if err := csvWriter.Error(); err != nil {
			return nil, outDir, err
		}
		if err := csvBuf.Flush(); err != nil {
			return nil, outDir, err
		}
	}

	// Keep only conversations that actually have exported messages (sorted by LastTS DESC).
	exportedConvs := make([]Conversation, 0, len(convOrder))
	for _, cid := range convOrder {
		if c := convByID[cid]; c != nil && c.MessageCount > 0 {
			exportedConvs = append(exportedConvs, *c)
		}
	}
	sort.Slice(exportedConvs, func(i, j int) bool {
		if exportedConvs[i].LastTS != exportedConvs[j].LastTS {
			return exportedConvs[i].LastTS > exportedConvs[j].LastTS
		}
		return exportedConvs[i].ConvID < exportedConvs[j].ConvID
	})

	// Finalize SQLite with users, conversations, and indexes
	if sqlSink != nil {
		if err := sqlSink.Finalize(allUsers, exportedConvs); err != nil {
			return nil, outDir, fmt.Errorf("写入 archive.sqlite 失败: %w", err)
		}
	}

	// Write users.json and conversations.json
	if err := writePrettyJSONAtomic(usersPath, allUsers); err != nil {
		return nil, outDir, err
	}
	if err := writePrettyJSONAtomic(convsPath, exportedConvs); err != nil {
		return nil, outDir, err
	}

	exportedFiles := []string{"manifest.json", "users.json", "conversations.json", "messages.jsonl"}
	if req.IncludeCSV {
		exportedFiles = append(exportedFiles, "messages.csv")
	}
	if req.IncludeSQLite {
		exportedFiles = append(exportedFiles, "archive.sqlite")
	}
	if req.IncludeHTML {
		exportedFiles = append(exportedFiles, "viewer.html")
	}
	if mediaCount > 0 {
		exportedFiles = append(exportedFiles, "media/")
	}

	now := time.Now()
	manifest := OpenExportManifest{
		FormatVersion: FormatVersion,
		Schema:        "wememo.open_export.v1",
		AppVersion:    platform.AppVersion,
		ExportedAt:    now.Unix(),
		ExportedAtTxt: now.In(protobuf.BeijingTZ).Format("2006-01-02 15:04:05"),
		MediaMode:     req.MediaMode,
		StartDate:     req.StartDate,
		EndDate:       req.EndDate,
		ConvCount:     len(exportedConvs),
		UserCount:     len(allUsers),
		MessageCount:  msgCount,
		MediaCount:    mediaCount,
		MediaBytes:    mediaBytes,
		Files:         exportedFiles,
	}

	// Build standalone single-file viewer.html
	if req.IncludeHTML && htmlMsgBuf != nil {
		if err := htmlMsgBuf.Flush(); err != nil {
			return nil, outDir, err
		}
		if _, err := htmlMsgTmp.Seek(0, io.SeekStart); err != nil {
			return nil, outDir, err
		}
		if err := writeStandaloneViewerHTML(
			viewerPath,
			manifest,
			activeSender,
			exportedConvs,
			htmlMsgTmp,
		); err != nil {
			return nil, outDir, fmt.Errorf("生成 viewer.html 失败: %w", err)
		}
	}

	// Atomically write manifest.json last as commit marker
	if err := writePrettyJSONAtomic(manifestPath, manifest); err != nil {
		return nil, outDir, err
	}
	committed = true

	detailText := fmt.Sprintf("已导出 %d 个会话 · %d 条消息 · %d 个媒体文件", len(exportedConvs), msgCount, mediaCount)

	emit(OpenExportProgress{
		Running:      false,
		Stage:        "done",
		StageLabel:   "开放数据导出完成",
		Percent:      100,
		Done:         msgCount,
		Total:        msgCount,
		OutputDir:    outDir,
		Files:        exportedFiles,
		MessageCount: msgCount,
		ConvCount:    len(exportedConvs),
		MediaCount:   mediaCount,
		MediaBytes:   mediaBytes,
		Detail:       detailText,
	})

	return &manifest, outDir, nil
}

func parseFilter(req OpenExportRequest) (Filter, error) {
	var f Filter
	for _, raw := range req.ConvLIDs {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			return Filter{}, fmt.Errorf("无效的会话 ID: %s", raw)
		}
		f.ConvLIDs = append(f.ConvLIDs, id)
	}
	if req.StartDate != "" {
		t, err := time.ParseInLocation("2006-01-02", req.StartDate, protobuf.BeijingTZ)
		if err != nil {
			return Filter{}, fmt.Errorf("开始日期格式无效（应为 YYYY-MM-DD）: %s", req.StartDate)
		}
		f.StartUnix = t.Unix()
	}
	if req.EndDate != "" {
		t, err := time.ParseInLocation("2006-01-02", req.EndDate, protobuf.BeijingTZ)
		if err != nil {
			return Filter{}, fmt.Errorf("结束日期格式无效（应为 YYYY-MM-DD）: %s", req.EndDate)
		}
		f.EndUnix = t.Add(24*time.Hour - time.Second).Unix()
	}
	if f.StartUnix > 0 && f.EndUnix > 0 && f.StartUnix > f.EndUnix {
		return Filter{}, errors.New("开始日期不能晚于结束日期")
	}
	return f, nil
}

// neutralizeCSVCell prevents Excel/LibreOffice formula injection for untrusted chat strings.
func neutralizeCSVCell(s string) string {
	if s == "" {
		return s
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	default:
		return s
	}
}

func messageToCSVRow(m Message) []string {
	var mentionNames []string
	for _, mt := range m.Mentions {
		if mt.Name != "" {
			mentionNames = append(mentionNames, mt.Name)
		} else if mt.UID != "" {
			mentionNames = append(mentionNames, mt.UID)
		}
	}
	var attNames, attPaths []string
	for _, a := range m.Attachments {
		if a.Name != "" {
			attNames = append(attNames, a.Name)
		}
		if a.Path != "" {
			attPaths = append(attPaths, a.Path)
		}
	}
	qSender, qText := "", ""
	if m.Quote != nil {
		qSender = m.Quote.SenderName
		qText = m.Quote.Text
	}
	isSelf := "false"
	if m.IsSelf {
		isSelf = "true"
	}
	return []string{
		neutralizeCSVCell(m.ID),
		neutralizeCSVCell(m.ConvID),
		neutralizeCSVCell(m.ConvTitle),
		neutralizeCSVCell(m.ConvType),
		strconv.FormatInt(m.TS, 10),
		neutralizeCSVCell(m.Time),
		neutralizeCSVCell(m.SenderID),
		neutralizeCSVCell(m.SenderName),
		neutralizeCSVCell(m.SenderDept),
		isSelf,
		neutralizeCSVCell(m.Type),
		neutralizeCSVCell(m.Text),
		neutralizeCSVCell(strings.Join(mentionNames, "; ")),
		neutralizeCSVCell(qSender),
		neutralizeCSVCell(qText),
		neutralizeCSVCell(strings.Join(attNames, "; ")),
		neutralizeCSVCell(strings.Join(attPaths, "; ")),
	}
}

func hashFileSHA256(ctx context.Context, path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, 128<<10)
	var total int64
	for {
		if ctx.Err() != nil {
			return "", 0, ctx.Err()
		}
		n, rerr := f.Read(buf)
		if n > 0 {
			_, _ = h.Write(buf[:n])
			total += int64(n)
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", 0, rerr
		}
	}
	return hex.EncodeToString(h.Sum(nil)), total, nil
}

func sanitizeExportFilename(name, srcPath string) string {
	base := strings.TrimSpace(name)
	if base == "" {
		base = filepath.Base(srcPath)
	}
	base = filepath.Base(strings.ReplaceAll(base, "\\", "/"))
	rawExt := filepath.Ext(base)
	ext := sanitizeExportExt(rawExt)
	if ext == "" {
		ext = sanitizeExportExt(filepath.Ext(srcPath))
	}
	stem := strings.TrimSuffix(base, rawExt)
	var sb strings.Builder
	for _, r := range stem {
		switch {
		case r < 0x20 || r == 0x7f:
			continue
		case strings.ContainsRune(`<>:"/\|?*#%`, r):
			sb.WriteByte('_')
		default:
			sb.WriteRune(r)
		}
	}
	cleanStem := strings.Trim(strings.TrimSpace(sb.String()), ". ")
	if cleanStem == "" {
		cleanStem = "file"
	}
	if utf8.RuneCountInString(cleanStem) > maxSafeFilenameLen {
		cleanStem = string([]rune(cleanStem)[:maxSafeFilenameLen])
	}
	return cleanStem + ext
}

func sanitizeExportExt(rawExt string) string {
	rawExt = strings.ToLower(strings.TrimSpace(rawExt))
	if !strings.HasPrefix(rawExt, ".") {
		return ""
	}
	var sb strings.Builder
	sb.WriteByte('.')
	for _, r := range rawExt[1:] {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			sb.WriteRune(r)
			if sb.Len() >= 16 {
				break
			}
		} else {
			// Stop at query/fragment/illegal delimiters such as `?w=800`, `:1`, `#v2`
			break
		}
	}
	if sb.Len() <= 1 {
		return ""
	}
	return sb.String()
}

func writePrettyJSONAtomic(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return storage.WriteFileAtomic(path, raw, 0o600)
}

// sqliteSink writes flat, indexed analytics tables (users, conversations, messages, attachments) into archive.sqlite.
type sqliteSink struct {
	db      *sql.DB
	tx      *sql.Tx
	msgStmt *sql.Stmt
	attStmt *sql.Stmt
	pending int
}

func sqliteFileURI(dbPath string) (string, error) {
	absPath, err := filepath.Abs(dbPath)
	if err != nil {
		return "", err
	}
	slashPath := filepath.ToSlash(absPath)
	if runtime.GOOS == "windows" && !strings.HasPrefix(slashPath, "/") {
		slashPath = "/" + slashPath
	}
	u := &url.URL{
		Scheme: "file",
		Path:   slashPath,
	}
	return u.String(), nil
}

func openSQLiteSink(dbPath string) (*sqliteSink, error) {
	_ = os.Remove(dbPath)
	uri, err := sqliteFileURI(dbPath)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		return nil, err
	}
	for _, pragma := range []string{
		"PRAGMA journal_mode = OFF",
		"PRAGMA synchronous = OFF",
		"PRAGMA temp_store = MEMORY",
	} {
		if _, err := db.Exec(pragma); err != nil {
			_ = db.Close()
			return nil, err
		}
	}
	schema := `
		CREATE TABLE users (
			uid TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			dept TEXT NOT NULL DEFAULT ''
		);
		CREATE TABLE conversations (
			conv_id TEXT PRIMARY KEY,
			title TEXT NOT NULL,
			type TEXT NOT NULL,
			member_count INTEGER NOT NULL DEFAULT 0,
			members_json TEXT NOT NULL DEFAULT '[]',
			message_count INTEGER NOT NULL DEFAULT 0,
			first_ts INTEGER NOT NULL DEFAULT 0,
			last_ts INTEGER NOT NULL DEFAULT 0,
			first_time TEXT NOT NULL DEFAULT '',
			last_time TEXT NOT NULL DEFAULT ''
		);
		CREATE TABLE messages (
			id TEXT PRIMARY KEY,
			conv_id TEXT NOT NULL,
			conv_title TEXT NOT NULL,
			conv_type TEXT NOT NULL,
			ts INTEGER NOT NULL,
			time TEXT NOT NULL,
			sender_id TEXT NOT NULL,
			sender_name TEXT NOT NULL,
			sender_dept TEXT NOT NULL DEFAULT '',
			is_self INTEGER NOT NULL DEFAULT 0,
			type TEXT NOT NULL,
			text TEXT NOT NULL DEFAULT '',
			mentions_json TEXT NOT NULL DEFAULT '[]',
			quote_sender TEXT NOT NULL DEFAULT '',
			quote_text TEXT NOT NULL DEFAULT '',
			link_url TEXT NOT NULL DEFAULT '',
			forward_json TEXT NOT NULL DEFAULT '[]'
		);
		CREATE TABLE attachments (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			msg_id TEXT NOT NULL,
			conv_id TEXT NOT NULL,
			ts INTEGER NOT NULL,
			kind TEXT NOT NULL,
			name TEXT NOT NULL DEFAULT '',
			size INTEGER NOT NULL DEFAULT 0,
			md5 TEXT NOT NULL DEFAULT '',
			mime TEXT NOT NULL DEFAULT '',
			path TEXT NOT NULL DEFAULT ''
		);
	`
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, err
	}

	s := &sqliteSink{db: db}
	if err := s.beginBatch(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *sqliteSink) beginBatch() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	msgStmt, err := tx.Prepare(`
		INSERT OR REPLACE INTO messages
		(id, conv_id, conv_title, conv_type, ts, time, sender_id, sender_name, sender_dept, is_self, type, text, mentions_json, quote_sender, quote_text, link_url, forward_json)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	attStmt, err := tx.Prepare(`
		INSERT INTO attachments (msg_id, conv_id, ts, kind, name, size, md5, mime, path)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`)
	if err != nil {
		_ = msgStmt.Close()
		_ = tx.Rollback()
		return err
	}
	s.tx = tx
	s.msgStmt = msgStmt
	s.attStmt = attStmt
	s.pending = 0
	return nil
}

func (s *sqliteSink) flushBatch() error {
	if s.msgStmt != nil {
		_ = s.msgStmt.Close()
		s.msgStmt = nil
	}
	if s.attStmt != nil {
		_ = s.attStmt.Close()
		s.attStmt = nil
	}
	if s.tx != nil {
		err := s.tx.Commit()
		s.tx = nil
		return err
	}
	return nil
}

func (s *sqliteSink) AddMessage(m Message) error {
	mentionsJSON := "[]"
	if len(m.Mentions) > 0 {
		if b, err := json.Marshal(m.Mentions); err == nil {
			mentionsJSON = string(b)
		}
	}
	forwardJSON := "[]"
	if len(m.ForwardItems) > 0 {
		if b, err := json.Marshal(m.ForwardItems); err == nil {
			forwardJSON = string(b)
		}
	}
	qSender, qText := "", ""
	if m.Quote != nil {
		qSender = m.Quote.SenderName
		qText = m.Quote.Text
	}
	linkURL := ""
	if m.Link != nil {
		linkURL = m.Link.URL
	}
	isSelf := 0
	if m.IsSelf {
		isSelf = 1
	}
	if _, err := s.msgStmt.Exec(
		m.ID, m.ConvID, m.ConvTitle, m.ConvType, m.TS, m.Time,
		m.SenderID, m.SenderName, m.SenderDept, isSelf, m.Type, m.Text,
		mentionsJSON, qSender, qText, linkURL, forwardJSON,
	); err != nil {
		return err
	}
	for _, a := range m.Attachments {
		if _, err := s.attStmt.Exec(m.ID, m.ConvID, m.TS, a.Kind, a.Name, a.Size, a.MD5, a.Mime, a.Path); err != nil {
			return err
		}
	}
	s.pending++
	if s.pending >= sqliteBatchSize {
		if err := s.flushBatch(); err != nil {
			return err
		}
		return s.beginBatch()
	}
	return nil
}

func (s *sqliteSink) Finalize(users []User, convs []Conversation) error {
	if err := s.flushBatch(); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	uStmt, err := tx.Prepare(`INSERT OR REPLACE INTO users (uid, name, dept) VALUES (?, ?, ?)`)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	for _, u := range users {
		if _, err := uStmt.Exec(u.UID, u.Name, u.Dept); err != nil {
			_ = uStmt.Close()
			_ = tx.Rollback()
			return err
		}
	}
	_ = uStmt.Close()

	cStmt, err := tx.Prepare(`
		INSERT OR REPLACE INTO conversations
		(conv_id, title, type, member_count, members_json, message_count, first_ts, last_ts, first_time, last_time)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	for _, c := range convs {
		mj := "[]"
		if len(c.Members) > 0 {
			if b, jerr := json.Marshal(c.Members); jerr == nil {
				mj = string(b)
			}
		}
		if _, err := cStmt.Exec(c.ConvID, c.Title, c.Type, c.MemberCount, mj, c.MessageCount, c.FirstTS, c.LastTS, c.FirstTime, c.LastTime); err != nil {
			_ = cStmt.Close()
			_ = tx.Rollback()
			return err
		}
	}
	_ = cStmt.Close()
	if err := tx.Commit(); err != nil {
		return err
	}

	for _, idxSQL := range []string{
		`CREATE INDEX idx_messages_conv_ts ON messages(conv_id, ts)`,
		`CREATE INDEX idx_messages_sender_ts ON messages(sender_id, ts)`,
		`CREATE INDEX idx_messages_type ON messages(type)`,
		`CREATE INDEX idx_attachments_msg ON attachments(msg_id)`,
		`CREATE INDEX idx_attachments_kind ON attachments(kind)`,
	} {
		if _, err := s.db.Exec(idxSQL); err != nil {
			return err
		}
	}
	return nil
}

func (s *sqliteSink) Close() {
	if s == nil {
		return
	}
	if s.msgStmt != nil {
		_ = s.msgStmt.Close()
		s.msgStmt = nil
	}
	if s.attStmt != nil {
		_ = s.attStmt.Close()
		s.attStmt = nil
	}
	if s.tx != nil {
		_ = s.tx.Rollback()
		s.tx = nil
	}
	if s.db != nil {
		_ = s.db.Close()
		s.db = nil
	}
}
