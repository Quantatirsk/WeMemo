package engine

import (
	"archive/zip"
	"context"
	"crypto/md5"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"wememo/internal/analytics"
	"wememo/internal/crypto"
	"wememo/internal/media"
	"wememo/internal/mirror"
	"wememo/internal/platform"
	"wememo/internal/protobuf"
)

// --- Synthetic protobuf encoding helpers ---

func appendVarint(dst []byte, v uint64) []byte {
	for v >= 0x80 {
		dst = append(dst, byte(v)|0x80)
		v >>= 7
	}
	return append(dst, byte(v))
}

func pbVarint(num int, v uint64) []byte {
	var b []byte
	b = appendVarint(b, uint64(num<<3|protobuf.WireVarint))
	return appendVarint(b, v)
}

func pbFixed64(num int, v uint64) []byte {
	var b []byte
	b = appendVarint(b, uint64(num<<3|protobuf.WireFixed64))
	var raw [8]byte
	binary.LittleEndian.PutUint64(raw[:], v)
	return append(b, raw[:]...)
}

func pbFloat64(num int, f float64) []byte {
	return pbFixed64(num, math.Float64bits(f))
}

func pbBytes(num int, data []byte) []byte {
	var b []byte
	b = appendVarint(b, uint64(num<<3|protobuf.WireBytes))
	b = appendVarint(b, uint64(len(data)))
	return append(b, data...)
}

func pbString(num int, s string) []byte {
	return pbBytes(num, []byte(s))
}

func joinPB(chunks ...[]byte) []byte {
	var out []byte
	for _, c := range chunks {
		out = append(out, c...)
	}
	return out
}

func makeRichText(segments ...[]byte) []byte {
	var out []byte
	for _, s := range segments {
		out = append(out, pbBytes(1, s)...)
	}
	return out
}

func segText(s string) []byte {
	return joinPB(pbVarint(1, 0), pbBytes(2, pbString(1, s)))
}

func segMention(uid int64, name string) []byte {
	return joinPB(pbVarint(1, 5), pbBytes(2, joinPB(pbVarint(1, uint64(uid)), pbString(2, name))))
}

type synthMember struct {
	uid, joinTime, inviterUID int64
	nick                      string
}

func makeMemberBin(members ...synthMember) []byte {
	var out []byte
	for _, m := range members {
		var pb []byte
		pb = append(pb, pbVarint(1, uint64(m.uid))...)
		if m.joinTime > 0 {
			pb = append(pb, pbVarint(2, uint64(m.joinTime))...)
		}
		if m.inviterUID > 0 {
			pb = append(pb, pbVarint(3, uint64(m.inviterUID))...)
		}
		if m.nick != "" {
			pb = append(pb, pbBytes(4, pbString(1, m.nick))...)
		}
		out = append(out, 0x02)
		out = appendVarint(out, uint64(len(pb)))
		out = append(out, pb...)
	}
	return out
}

func bjtTS(year int, month time.Month, day, hour, min, sec int) int64 {
	return time.Date(year, month, day, hour, min, sec, 0, protobuf.BeijingTZ).Unix()
}

func mustExecSQLite(t *testing.T, dbPath string, setup func(*sql.DB)) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dbPath, err)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath))
	if err != nil {
		t.Fatalf("open %s: %v", dbPath, err)
	}
	defer db.Close()
	if _, err := db.Exec(`PRAGMA page_size = 4096;`); err != nil {
		t.Fatalf("pragma %s: %v", dbPath, err)
	}
	setup(db)
}

func writeTestFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func writeTestZip(t *testing.T, path string, files map[string]string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir zip: %v", err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create zip: %v", err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip entry %s: %v", name, err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
}

type synthFixture struct {
	containerRoot string
	wecomRoot     string
	profileDir    string
	cacheDir      string
	tempDir       string
	zipPath       string
	pdfPath       string
	mgr           *mirror.Manager
	eng           *Engine
}

func buildFullSyntheticFixture(t *testing.T) *synthFixture {
	t.Helper()
	root := t.TempDir()
	containerRoot := filepath.Join(root, "Container", "Data")
	wecomRoot := filepath.Join(containerRoot, "Library", "Application Support", "com.tencent.wecom")
	profDir := filepath.Join(wecomRoot, "Profiles", "TESTPROF01")
	cacheDir := filepath.Join(profDir, "Cache")
	tempDir := filepath.Join(cacheDir, "temp")

	const (
		selfUID = int64(10001)
		linUID  = int64(20001)
		zhouUID = int64(20002)
		chenUID = int64(20003)
	)

	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 13, 'I', 'H', 'D', 'R', 0, 0, 0, 1, 0, 0, 0, 1}
	wavBytes := []byte("RIFF\x24\x00\x00\x00WAVEfmt \x10\x00\x00\x00")
	silkBytes := []byte{0x02, '#', '!', 'S', 'I', 'L', 'K', '_', 'V', '3', 0, 0}
	pdfBytes := []byte("%PDF-1.7 synthetic document")

	// Prepare local cached media files inside container
	imgPath := filepath.Join(cacheDir, "chat", "image", "202603", "arch_diagram.png")
	writeTestFile(t, imgPath, pngBytes)

	pdfRel := "Profiles/TESTPROF01/Cache/chat/file/202603/方案说明书.pdf"
	pdfAbs := filepath.Join(wecomRoot, filepath.FromSlash(pdfRel))
	writeTestFile(t, pdfAbs, pdfBytes)
	pdfMD5Sum := md5.Sum(pdfBytes)
	pdfMD5 := hex.EncodeToString(pdfMD5Sum[:])

	zipAbs := filepath.Join(cacheDir, "chat", "file", "202603", "材料归档.zip")
	writeTestZip(t, zipAbs, map[string]string{
		"说明文档.txt": "hello archive",
		"子目录/数据.csv": "a,b\n1,2\n",
	})

	silkPath := filepath.Join(cacheDir, "chat", "voice", "202603", "voice_105.silk")
	writeTestFile(t, silkPath, silkBytes)
	writeTestFile(t, silkPath+".wav", wavBytes)

	// Prepare group collage avatar PNG in Cache/temp/ matching WeCom MD5 formula!
	linAvatar := "http://wwlocal.qq.com/avatar/lin/0"
	zhouAvatar := "https://qywxdfs.ctg.com.cn:50443/avatar/zhou/0"
	chenAvatar := "http://wwlocal.qq.com/avatar/chen/0"
	grpAvatarHash := media.GroupAvatarMD5([]string{linAvatar, zhouAvatar, chenAvatar})
	writeTestFile(t, filepath.Join(tempDir, grpAvatarHash+"_80"), pngBytes)
	// Also place a 1-member padded _80 file for 林知夏 to prove DMs NEVER match it!
	linSingleHash := media.GroupAvatarMD5([]string{linAvatar})
	writeTestFile(t, filepath.Join(tempDir, linSingleHash+"_80"), pngBytes)

	// Prepare static CorpApp icon in Cache/temp/
	appIconURL := "https://cdn.example.test/icons/oa_approval.png"
	appIconSum := md5.Sum([]byte(appIconURL))
	writeTestFile(t, filepath.Join(tempDir, hex.EncodeToString(appIconSum[:])), pngBytes)

	// 1. Session.db
	sessPath := filepath.Join(profDir, "Messages1", "Session.db")
	mustExecSQLite(t, sessPath, func(db *sql.DB) {
		_, err := db.Exec(`
			CREATE TABLE USER (
				RID INTEGER PRIMARY KEY, name TEXT, gender INTEGER, email TEXT, mobile TEXT, phone TEXT,
				job TEXT, alias TEXT, acctid TEXT, avatarurl TEXT, disp_order INTEGER,
				full TEXT, head TEXT, eng TEXT, extras BLOB
			);
			CREATE TABLE DEPARTMENT (
				RID INTEGER PRIMARY KEY, name TEXT, parent_RID INTEGER, haschild INTEGER,
				disporder INTEGER, usercount INTEGER, to_be_del INTEGER DEFAULT 0
			);
			CREATE TABLE MYHEAD (
				id INTEGER PRIMARY KEY AUTOINCREMENT, UID INTEGER, departmentid INTEGER,
				job TEXT, disp_order INTEGER DEFAULT 0, to_be_del INTEGER DEFAULT 0
			);
			CREATE TABLE SaaSUserData (rid INTEGER, saas_vid INTEGER, attr INTEGER);
		`)
		if err != nil {
			t.Fatalf("create Session tables: %v", err)
		}

		// User extras for 林知夏: work status, remark, custom field
		linExtras := joinPB(
			pbBytes(7, pbBytes(1, joinPB(pbString(1, "办公地点"), pbString(2, "武汉总部 A 座"), pbString(3, "loc"), pbVarint(4, 1)))),
			pbBytes(21, joinPB(pbVarint(1, 5), pbString(2, "专注写代码"), pbVarint(4, uint64(bjtTS(2026, 3, 2, 9, 0, 0))))),
			pbString(35, "架构负责人"),
		)

		_, err = db.Exec(`INSERT INTO USER (RID, name, gender, email, mobile, phone, job, alias, acctid, avatarurl, disp_order, full, head, eng, extras) VALUES
			(?, '本人测试', 1, 'self@example.test', '13800000000', '010-1000', '系统工程师', 'self', 'u_self', '', 1, 'benrenceshi', 'brcs', 'self', NULL),
			(?, '林知夏', 2, 'lin@example.test', '13800000001', '010-1001', '高级架构师', 'linzx', 'u_linzx', ?, 2, 'linzhixia', 'lzx', 'linzx', ?),
			(?, '周明远', 1, 'zhou@example.test', '13800000002', '010-1002', '数据专家', 'zhoumy', 'u_zhoumy', ?, 3, 'zhoumingyuan', 'zmy', 'zhoumy', NULL),
			(?, '陈思齐', 1, 'chen@example.test', '13800000003', '010-1003', '产品经理', 'chensq', 'u_chensq', ?, 4, 'chensiqi', 'csq', 'chensq', NULL)
		`, selfUID, linUID, linAvatar, linExtras, zhouUID, zhouAvatar, chenUID, chenAvatar)
		if err != nil {
			t.Fatalf("seed USER: %v", err)
		}

		_, err = db.Exec(`INSERT INTO DEPARTMENT (RID, name, parent_RID, haschild, disporder, usercount, to_be_del) VALUES
			(1, '星河能源集团', 0, 1, 1, 500, 0),
			(10, '数智研究院', 1, 1, 1, 120, 0),
			(100, '基础架构中心', 10, 0, 1, 35, 0),
			(101, '已删除测试部', 10, 0, 2, 0, 1)
		`)
		if err != nil {
			t.Fatalf("seed DEPARTMENT: %v", err)
		}

		_, err = db.Exec(`INSERT INTO MYHEAD (UID, departmentid, job, disp_order, to_be_del) VALUES
			(?, 100, '系统工程师', 1, 0),
			(?, 100, '首席架构师', 2, 0),
			(?, 10, '数据专家', 1, 0),
			(?, 100, '产品经理', 3, 0)
		`, selfUID, linUID, zhouUID, chenUID)
		if err != nil {
			t.Fatalf("seed MYHEAD: %v", err)
		}
	})

	// 2. SessionFTS.db
	ftsPath := filepath.Join(profDir, "Messages1", "SessionFTS.db")
	mustExecSQLite(t, ftsPath, func(db *sql.DB) {
		_, err := db.Exec(`
			CREATE TABLE FTS5_HOT_USER2_content (id INTEGER PRIMARY KEY, c0 TEXT);
			INSERT INTO FTS5_HOT_USER2_content (id, c0) VALUES (?, '林知夏'), (?, '周明远');
		`, linUID, zhouUID)
		if err != nil {
			t.Fatalf("seed SessionFTS: %v", err)
		}
	})

	// 3. Info.db
	infoPath := filepath.Join(profDir, "Messages1", "Info.db")
	mustExecSQLite(t, infoPath, func(db *sql.DB) {
		_, err := db.Exec(`
			CREATE TABLE CONVERSATION (
				LID INTEGER PRIMARY KEY, RID INTEGER, name TEXT, creater_id INTEGER,
				modify_time INTEGER, is_sticky INTEGER, last_message_content BLOB,
				conversationtype INTEGER, exited INTEGER, hidden INTEGER,
				extras BLOB, sort_time INTEGER, member_bin BLOB
			);
			CREATE TABLE MESSAGE (
				LID INTEGER PRIMARY KEY, RID INTEGER, message_type INTEGER, conv_id INTEGER,
				seq INTEGER, sender_id INTEGER, content_type INTEGER, send_time INTEGER,
				content BLOB, flag INTEGER, extras BLOB, extracontent BLOB
			);
			CREATE TABLE MSG_APPINFO (
				lid INTEGER UNIQUE, send_time INTEGER, sender INTEGER, appinfo BLOB, revoke_appinfo BLOB
			);
			CREATE TABLE VMCONTENT_content (docid INTEGER PRIMARY KEY, c0content TEXT);
			CREATE INDEX MESSAGE_INDEX ON MESSAGE (conv_id, message_type, send_time, content_type, RID);
		`)
		if err != nil {
			t.Fatalf("create Info tables: %v", err)
		}

		const (
			dmConvLID      = int64(101)
			grpConvLID     = int64(201)
			unnamedGrpLID  = int64(202)
			appConvLID     = int64(301)
			weDocConvLID   = int64(401)
			archivedGrpLID = int64(501)
		)

		// Group extras: muted=false, draft="待发送草稿", unread @me appinfo, admin=linUID, announcement, pinned message appinfo
		annPB := pbBytes(2, joinPB(
			pbBytes(1, pbBytes(2, []byte("周五下午三点召开架构评审会"))),
			pbVarint(3, uint64(bjtTS(2026, 3, 2, 10, 0, 0))),
			pbVarint(4, uint64(linUID)),
		))
		grpExtras := joinPB(
			pbVarint(2, 0),
			pbBytes(101, joinPB(
				pbBytes(1, pbString(1, "待发送草稿")),
				pbString(22, "appinfo-msg-102"),
			)),
			pbBytes(102, joinPB(
				pbBytes(7, pbVarint(1, uint64(linUID))),
				pbBytes(23, annPB),
				pbBytes(35, joinPB(pbVarint(1, uint64(linUID)), pbVarint(2, uint64(bjtTS(2026, 3, 2, 10, 5, 0))), pbString(3, "appinfo-msg-101"))),
			)),
		)
		grpMembers := makeMemberBin(
			synthMember{uid: linUID, joinTime: 1700000100, inviterUID: selfUID},
			synthMember{uid: zhouUID, joinTime: 1700000200, inviterUID: linUID},
			synthMember{uid: chenUID, joinTime: 1700000300, inviterUID: linUID},
			synthMember{uid: selfUID, joinTime: 1700000050},
		)

		// Last message snapshot for DM
		dmLastSnap := joinPB(
			pbVarint(1, 106),
			pbVarint(6, uint64(linUID)),
			pbVarint(7, 2),
			pbVarint(8, uint64(bjtTS(2026, 3, 3, 18, 30, 0))),
			pbBytes(10, makeRichText(segText("明早同步方案终稿"))),
		)
		appExtras := pbBytes(102, pbString(1, appIconURL))
		weDocExtras := joinPB(
			pbVarint(2, 1), // muted!
			pbBytes(102, pbBytes(25, joinPB(
				pbString(1, "thr_1"),
				pbVarint(2, 1),
				pbString(3, "doc_99"),
				pbString(4, "https://doc.example.test/d/doc_99"),
				pbString(5, "年度规划协同文档"),
				pbVarint(6, uint64(linUID)),
			))),
		)

		_, err = db.Exec(`INSERT INTO CONVERSATION
			(LID, RID, name, creater_id, modify_time, is_sticky, last_message_content, conversationtype, exited, hidden, extras, sort_time, member_bin) VALUES
			(?, ?, '', 0, ?, 1, ?, 0, 0, 0, NULL, ?, NULL),
			(?, 90001, '数智架构协同群', ?, ?, 0, NULL, 1, 0, 0, ?, ?, ?),
			(?, 90002, '', ?, ?, 0, NULL, 1, 0, 0, NULL, ?, ?),
			(?, 50001, 'OA 审批助手', 0, ?, 0, NULL, 6, 0, 0, ?, ?, NULL),
			(?, 60001, '', 0, ?, 0, NULL, 103, 0, 0, ?, ?, NULL),
			(?, 90099, '已归档项目群', ?, ?, 0, NULL, 1, 1, 0, NULL, ?, ?)
		`,
			dmConvLID, linUID, bjtTS(2026, 3, 3, 18, 30, 0), dmLastSnap, bjtTS(2026, 3, 3, 18, 30, 0),
			grpConvLID, selfUID, bjtTS(2026, 3, 3, 15, 0, 0), grpExtras, bjtTS(2026, 3, 3, 15, 0, 0), grpMembers,
			unnamedGrpLID, selfUID, bjtTS(2026, 3, 1, 12, 0, 0), bjtTS(2026, 3, 1, 12, 0, 0), makeMemberBin(synthMember{uid: selfUID, joinTime: 1}, synthMember{uid: zhouUID, joinTime: 2}, synthMember{uid: chenUID, joinTime: 3}),
			appConvLID, bjtTS(2026, 3, 2, 16, 0, 0), appExtras, bjtTS(2026, 3, 2, 16, 0, 0),
			weDocConvLID, bjtTS(2026, 3, 2, 11, 0, 0), weDocExtras, bjtTS(2026, 3, 2, 11, 0, 0),
			archivedGrpLID, linUID, bjtTS(2025, 12, 1, 9, 0, 0), bjtTS(2025, 12, 1, 9, 0, 0), makeMemberBin(synthMember{uid: linUID, joinTime: 1}),
		)
		if err != nil {
			t.Fatalf("seed CONVERSATION: %v", err)
		}

		// Messages in Group 90001 (convLID=201):
		// 101: Original text by selfUID with read/unread receipts
		msg101Extras := joinPB(
			pbVarint(2, uint64(linUID)),
			pbVarint(2, uint64(zhouUID)),
			pbVarint(5, uint64(chenUID)),
		)
		// 102: Reply from linUID quoting 101 + @selfUID + AI markdown + WeDoc preview
		msg102Quote := pbBytes(1002, joinPB(
			pbBytes(1, joinPB(
				pbVarint(1, uint64(selfUID)),
				pbVarint(2, uint64(bjtTS(2026, 3, 2, 9, 0, 0))),
				pbVarint(5, 2),
				pbVarint(9, 1),
				pbVarint(10, 90001),
				pbString(11, "本人测试"),
				pbBytes(101, makeRichText(segText("请各位确认数据库直读引擎接口方案"))),
			)),
			pbString(2, "appinfo-msg-101"),
		))
		msg102ExtraContent := joinPB(
			msg102Quote,
			pbBytes(1034, joinPB(pbString(1, "https://doc.example.test/d/design"), pbBytes(2, joinPB(pbString(4, "design"), pbString(6, "引擎设计稿"))))),
			pbBytes(10018, pbString(2, "## 结论\n- 方案通过")),
		)
		// 103: Image resolved via file_mapping.db (businessid=103)
		msg103Content := joinPB(pbString(1, "fid-img-103"), pbString(2, "arch_diagram.png"), pbVarint(4, uint64(len(pngBytes))), pbVarint(5, 800), pbVarint(6, 600))
		// 104: File resolved via local_storage_index.db MD5 (pdfMD5)
		msg104Content := joinPB(pbString(1, "fid-pdf-104"), pbString(2, "方案说明书.pdf"), pbVarint(4, uint64(len(pdfBytes))), pbString(10, pdfMD5))
		// 105: Voice with .silk.wav companion + transcript in extras.#20.#7
		msg105Content := joinPB(pbString(1, "fid-voice-105"), pbString(2, "voice_105.silk"), pbVarint(4, uint64(len(silkBytes))), pbVarint(7, 12))
		msg105Extras := pbBytes(20, pbString(7, "语音转文字：下午两点准时评审"))
		// 106: Merged forward (ct=4: #2=title, repeated #1=items{#1:uid,#2:sendTime,#5:ct,#11:senderName,#101/#104:sub})
		fwdItem1 := joinPB(
			pbVarint(1, uint64(linUID)),
			pbVarint(2, uint64(bjtTS(2026, 3, 2, 13, 0, 0))),
			pbVarint(5, 2),
			pbString(11, "林知夏"),
			pbBytes(101, makeRichText(segText("第一条转发文本"))),
		)
		fwdItem2 := joinPB(
			pbVarint(1, uint64(zhouUID)),
			pbVarint(2, uint64(bjtTS(2026, 3, 2, 13, 5, 0))),
			pbVarint(5, 15),
			pbString(11, "周明远"),
			pbBytes(104, joinPB(pbString(2, "方案说明书.pdf"), pbVarint(4, uint64(len(pdfBytes))), pbString(10, pdfMD5))),
		)
		msg106Content := joinPB(pbString(2, "架构评审讨论记录"), pbBytes(1, fwdItem1), pbBytes(1, fwdItem2))
		// 107: Graphic-mixed ct=123 with text + image
		msg107Content := joinPB(
			pbBytes(1, joinPB(pbVarint(5, 2), pbBytes(101, makeRichText(segText("图文混排说明"))))),
			pbBytes(1, joinPB(pbVarint(5, 48), pbBytes(102, joinPB(pbString(2, "arch_diagram.png"), pbString(202, imgPath))))),
		)
		// 108: Link card ct=13
		msg108Content := joinPB(pbString(1, "https://example.test/spec"), pbString(3, "直读架构白皮书"), pbString(4, "详细介绍零拷贝设计"))
		// 109: System member joined ct=1002 (ASCII UID list; actor is MESSAGE.sender_id = linUID)
		msg109Content := []byte("20003")

		// DM messages with 林知夏 (convLID=101, conv_id=linUID, message_type=0)
		// 201: Self sent
		// 202: Received from 林知夏 (2025 year for multi-year FilterMeta!)
		// 203: App notification in OA 审批助手 (convLID=301, conv_id=50001, message_type=6)
		appMsgContent := joinPB(pbString(1, "差旅报销单待审批"), pbString(2, "请及时处理"), pbString(3, "https://oa.example.test/1"))

		insMsg := `INSERT INTO MESSAGE (LID, RID, message_type, conv_id, seq, sender_id, content_type, send_time, content, flag, extras, extracontent) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
		msgRows := [][]any{
			{101, 1001, 1, 90001, 1, selfUID, 2, bjtTS(2026, 3, 2, 9, 0, 0), makeRichText(segText("请各位确认数据库直读引擎接口方案")), int64(0x02), msg101Extras, nil},
			{102, 1002, 1, 90001, 2, linUID, 2, bjtTS(2026, 3, 2, 9, 15, 0), makeRichText(segMention(selfUID, "本人测试"), segText(" 收到，接口方案已确认")), int64(0x10 | 0x08 | 0x200), nil, msg102ExtraContent},
			{103, 1003, 1, 90001, 3, zhouUID, 48, bjtTS(2026, 3, 2, 10, 0, 0), msg103Content, int64(0x10), nil, nil},
			{104, 1004, 1, 90001, 4, linUID, 15, bjtTS(2026, 3, 2, 10, 30, 0), msg104Content, int64(0x10), nil, nil},
			{105, 1005, 1, 90001, 5, chenUID, 16, bjtTS(2026, 3, 2, 11, 0, 0), msg105Content, int64(0x10), msg105Extras, nil},
			{106, 1006, 1, 90001, 6, linUID, 4, bjtTS(2026, 3, 2, 14, 0, 0), msg106Content, int64(0x10), nil, nil},
			{107, 1007, 1, 90001, 7, selfUID, 123, bjtTS(2026, 3, 2, 15, 0, 0), msg107Content, int64(0x02), nil, nil},
			{108, 1008, 1, 90001, 8, zhouUID, 13, bjtTS(2026, 3, 2, 15, 30, 0), msg108Content, int64(0x10), nil, nil},
			{109, 1009, 1, 90001, 9, linUID, 1002, bjtTS(2026, 3, 2, 15, 45, 0), msg109Content, int64(0x10), nil, nil},
			{201, 2001, 0, linUID, 1, selfUID, 2, bjtTS(2026, 3, 3, 18, 0, 0), makeRichText(segText("明早十点过一下方案")), int64(0x02), nil, nil},
			{202, 2002, 0, linUID, 2, linUID, 2, bjtTS(2025, 11, 15, 10, 0, 0), makeRichText(segText("去年底的归档材料已整理")), int64(0x10), nil, nil},
			{301, 3001, 6, 50001, 1, 50001, 38, bjtTS(2026, 3, 2, 16, 0, 0), appMsgContent, int64(0x10), nil, nil},
		}
		for _, r := range msgRows {
			if _, err := db.Exec(insMsg, r...); err != nil {
				t.Fatalf("insert msg %v: %v", r[0], err)
			}
		}

		_, err = db.Exec(`INSERT INTO MSG_APPINFO (lid, send_time, sender, appinfo) VALUES
			(101, ?, ?, CAST('appinfo-msg-101' AS BLOB)),
			(102, ?, ?, CAST('appinfo-msg-102' AS BLOB)),
			(104, ?, ?, CAST('appinfo-msg-104' AS BLOB))
		`, bjtTS(2026, 3, 2, 9, 0, 0), selfUID, bjtTS(2026, 3, 2, 9, 15, 0), linUID, bjtTS(2026, 3, 2, 10, 30, 0), linUID)
		if err != nil {
			t.Fatalf("seed MSG_APPINFO: %v", err)
		}

		_, err = db.Exec(`INSERT INTO VMCONTENT_content (docid, c0content) VALUES
			(101, '请各位确认数据库直读引擎接口方案'),
			(102, '@本人测试 收到，接口方案已确认'),
			(201, '明早十点过一下方案'),
			(202, '去年底的归档材料已整理')
		`)
		if err != nil {
			t.Fatalf("seed VMCONTENT_content: %v", err)
		}
	})

	// 4. file_mapping.db & local_storage_index.db
	mustExecSQLite(t, filepath.Join(profDir, "FileMapping", "file_mapping.db"), func(db *sql.DB) {
		_, err := db.Exec(`
			CREATE TABLE file_mapping (mappingid TEXT, filepath TEXT, businesstype INTEGER, businessid INTEGER);
			INSERT INTO file_mapping VALUES ('m103', ?, 1, 103);
		`, imgPath)
		if err != nil {
			t.Fatalf("seed file_mapping: %v", err)
		}
	})
	mustExecSQLite(t, filepath.Join(wecomRoot, "local_storage_index.db"), func(db *sql.DB) {
		_, err := db.Exec(`
			CREATE TABLE MD5Record (md5 TEXT PRIMARY KEY, rel_path TEXT, size INTEGER);
			INSERT INTO MD5Record VALUES (?, ?, ?);
		`, pdfMD5, pdfRel, len(pdfBytes))
		if err != nil {
			t.Fatalf("seed local_storage_index: %v", err)
		}
	})

	// 5. Collection.db
	mustExecSQLite(t, filepath.Join(profDir, "collection", "Collection.db"), func(db *sql.DB) {
		_, err := db.Exec(`
			CREATE TABLE tb_favorite (
				local_id INTEGER PRIMARY KEY AUTOINCREMENT, conv_id INTEGER, appinfo TEXT,
				fav_time INTEGER, filter_type INTEGER, size INTEGER, data BLOB
			);
		`)
		if err != nil {
			t.Fatalf("create Collection: %v", err)
		}
		favMsgSnap := joinPB(
			pbVarint(6, uint64(linUID)),
			pbVarint(7, 15),
			pbVarint(8, uint64(bjtTS(2026, 3, 2, 10, 30, 0))),
			pbBytes(10, joinPB(pbString(1, "fid-pdf-104"), pbString(2, "方案说明书.pdf"), pbVarint(4, uint64(len(pdfBytes))), pbString(10, pdfMD5))),
			pbString(13, "appinfo-msg-104"),
		)
		favData1 := joinPB(
			pbVarint(1, uint64(linUID)),
			pbVarint(2, 90001),
			pbVarint(3, uint64(bjtTS(2026, 3, 3, 9, 0, 0))),
			pbBytes(6, pbBytes(1, favMsgSnap)),
			pbBytes(9, joinPB(
				pbBytes(1, joinPB(pbVarint(1, uint64(linUID)), pbString(2, "林知夏"))),
				pbBytes(2, joinPB(pbVarint(1, 90001), pbString(2, "数智架构协同群"))),
				pbString(3, "方案说明书.pdf"),
			)),
		)
		favData2 := joinPB(
			pbVarint(1, uint64(selfUID)),
			pbVarint(3, uint64(bjtTS(2026, 3, 1, 8, 0, 0))),
			pbBytes(9, pbString(3, "重要备忘：每周五复盘")),
		)
		_, err = db.Exec(`INSERT INTO tb_favorite (conv_id, appinfo, fav_time, filter_type, size, data) VALUES
			(90001, 'appinfo-msg-104', ?, 4, ?, ?),
			(0, '', ?, 1, 0, ?)
		`, bjtTS(2026, 3, 3, 9, 0, 0), len(pdfBytes), favData1, bjtTS(2026, 3, 1, 8, 0, 0), favData2)
		if err != nil {
			t.Fatalf("seed tb_favorite: %v", err)
		}
	})

	layout, err := platform.DiscoverWeComLayout(containerRoot)
	if err != nil {
		t.Fatalf("DiscoverWeComLayout: %v", err)
	}
	mgr := mirror.NewManager(mirror.Options{
		Layout:   layout,
		CacheDir: filepath.Join(root, "mirror_cache"),
		KeyStore: crypto.NewKeyStoreWithPaths(filepath.Join(root, "keys.json")),
	})
	eng := New(Options{
		Manager:           mgr,
		InsightsCachePath: filepath.Join(root, "insights.json"),
		AvatarCacheDir:    filepath.Join(root, "avatar_cache"),
	})
	if err := eng.Open(context.Background()); err != nil {
		t.Fatalf("eng.Open: %v", err)
	}
	t.Cleanup(func() {
		_ = eng.Close()
		_ = mgr.Close()
	})

	return &synthFixture{
		containerRoot: containerRoot,
		wecomRoot:     wecomRoot,
		profileDir:    profDir,
		cacheDir:      cacheDir,
		tempDir:       tempDir,
		zipPath:       zipAbs,
		pdfPath:       pdfAbs,
		mgr:           mgr,
		eng:           eng,
	}
}

func TestEngineEndToEndAllModules(t *testing.T) {
	fx := buildFullSyntheticFixture(t)
	eng := fx.eng

	// 1. Counts & selfUID
	counts := eng.Counts()
	if counts.Conversations != 6 || counts.Messages != 12 || counts.Users != 4 || counts.Departments != 3 || counts.Favorites != 2 {
		t.Fatalf("unexpected EngineCounts: %+v", counts)
	}
	if eng.SelfUID() != 10001 {
		t.Fatalf("SelfUID = %d, want 10001", eng.SelfUID())
	}

	// 2. Conversations: tabs, sticky sorting, synthesized unnamed group title, avatars, draft, mentionCount
	allPage := eng.ListConversations(ConvFilter{Tab: "all", Limit: 50})
	if allPage.Total != 5 || allPage.Counts.Archived != 1 || allPage.Counts.Pinned != 1 || allPage.Counts.Muted != 1 {
		t.Fatalf("unexpected ListConversations all: total=%d counts=%+v", allPage.Total, allPage.Counts)
	}
	if allPage.Items[0].LID != "101" || !allPage.Items[0].IsSticky || allPage.Items[0].Title != "林知夏" || allPage.Items[0].PeerRemark != "架构负责人" {
		t.Fatalf("expected pinned DM 林知夏 first, got %+v", allPage.Items[0])
	}
	if allPage.Items[0].PeerMobile != "13800000001" || allPage.Items[0].PeerPhone != "010-1001" {
		t.Fatalf("expected DM 林知夏 peer contact mobile/phone, got mobile=%q phone=%q", allPage.Items[0].PeerMobile, allPage.Items[0].PeerPhone)
	}
	if phoneSearch := eng.ListConversations(ConvFilter{Tab: "all", Query: "13800000001", Limit: 10}); phoneSearch.Total != 1 || phoneSearch.Items[0].LID != "101" {
		t.Fatalf("expected phone query to match DM 林知夏, got %+v", phoneSearch.Items)
	}
	if pyInitial := eng.ListConversations(ConvFilter{Tab: "all", Query: "lzx", Limit: 10}); pyInitial.Total == 0 || pyInitial.Items[0].LID != "101" {
		t.Fatalf("expected pinyin initial 'lzx' to rank DM 林知夏 first, got %+v", pyInitial.Items)
	}
	if pyFull := eng.ListConversations(ConvFilter{Tab: "all", Query: "linzhixia", Limit: 10}); pyFull.Total == 0 || pyFull.Items[0].LID != "101" {
		t.Fatalf("expected full pinyin 'linzhixia' to rank DM 林知夏 first, got %+v", pyFull.Items)
	}
	if pyRemark := eng.ListConversations(ConvFilter{Tab: "all", Query: "jgfzr", Limit: 10}); pyRemark.Total == 0 || pyRemark.Items[0].LID != "101" {
		t.Fatalf("expected remark pinyin 'jgfzr' (架构负责人) to match DM 林知夏, got %+v", pyRemark.Items)
	}
	if pyGroup := eng.ListConversations(ConvFilter{Tab: "all", Query: "zmy", Limit: 10}); pyGroup.Total == 0 || pyGroup.Items[0].LID != "202" {
		t.Fatalf("expected pinyin initial 'zmy' to rank group 周明远、陈思齐 first, got %+v", pyGroup.Items)
	}
	if pyContact := eng.SearchContacts("lzx", 10); len(pyContact.Users) == 0 || pyContact.Users[0].UID != "20001" {
		t.Fatalf("expected SearchContacts('lzx') to find 林知夏, got %+v", pyContact.Users)
	}
	if !strings.HasSuffix(allPage.Items[0].AvatarURL, "/remote-avatar?k=u_20001") {
		t.Fatalf("expected DM 林知夏 AvatarURL to use /remote-avatar?k=u_20001 (never local _80 collage), got %q", allPage.Items[0].AvatarURL)
	}

	grpPage := eng.ListConversations(ConvFilter{Tab: "group", Limit: 50})
	if grpPage.Total != 2 {
		t.Fatalf("group total = %d, want 2", grpPage.Total)
	}
	var namedGrp, unnamedGrp ConvSummary
	for _, g := range grpPage.Items {
		if g.LID == "201" {
			namedGrp = g
		}
		if g.LID == "202" {
			unnamedGrp = g
		}
	}
	if namedGrp.Draft != "待发送草稿" || namedGrp.MentionCount != 1 || !namedGrp.HasAnnouncement || namedGrp.PinnedCount != 1 {
		t.Fatalf("unexpected named group metadata: %+v", namedGrp)
	}
	if namedGrp.AvatarURL == "" {
		t.Fatalf("expected group collage AvatarURL for group 201")
	}
	if len(namedGrp.MemberAvatarURLs) != 3 || !strings.HasSuffix(namedGrp.MemberAvatarURLs[0], "/remote-avatar?k=u_20001") {
		t.Fatalf("expected group 201 MemberAvatarURLs (3 members), got %+v", namedGrp.MemberAvatarURLs)
	}
	// Verify loopback AvatarURL actually serves PNG over HTTP!
	resp, err := http.Get(namedGrp.AvatarURL)
	if err != nil {
		t.Fatalf("GET group avatar: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/png" || len(body) == 0 {
		t.Fatalf("avatar HTTP check failed: status=%d ct=%q len=%d", resp.StatusCode, resp.Header.Get("Content-Type"), len(body))
	}

	if unnamedGrp.Title != "周明远、陈思齐" {
		t.Fatalf("unnamed group title = %q, want 周明远、陈思齐", unnamedGrp.Title)
	}
	if unnamedGrp.AvatarURL != "" || len(unnamedGrp.MemberAvatarURLs) != 2 || !strings.HasSuffix(unnamedGrp.MemberAvatarURLs[0], "/remote-avatar?k=u_20002") || len(unnamedGrp.MemberNames) < 2 {
		t.Fatalf("expected unnamed group 202 to populate MemberAvatarURLs/MemberNames for grid collage, got %+v", unnamedGrp)
	}

	// CorpApp icon resolved locally
	appPage := eng.ListConversations(ConvFilter{Tab: "app", Limit: 50})
	if appPage.Total != 1 || appPage.Items[0].AvatarURL == "" {
		t.Fatalf("expected app conv with local static icon, got %+v", appPage.Items)
	}

	// Conversation search by member name & draft
	qPage := eng.ListConversations(ConvFilter{Tab: "all", Query: "待发送草稿"})
	if qPage.Total != 1 || qPage.Items[0].LID != "201" {
		t.Fatalf("expected draft query to match group 201, got %+v", qPage.Items)
	}

	// 3. GetMessageWindow: full hydration (media, wav, quote jump target, receipts, mixed, AI markdown, WeDocPreview, system)
	win := eng.GetMessageWindow(MessageWindowReq{ConvLID: "201", Offset: 0, Limit: 50})
	if win.Total != 9 || len(win.Items) != 9 {
		t.Fatalf("group 201 window = total:%d len:%d", win.Total, len(win.Items))
	}
	byLID := map[string]MessageItem{}
	for _, m := range win.Items {
		byLID[m.LID] = m
	}
	if byLID["101"].ReadCount != 2 || byLID["101"].UnreadCount != 1 || !byLID["101"].IsSelf {
		t.Fatalf("msg 101 receipts/self mismatch: %+v", byLID["101"])
	}
	m102 := byLID["102"]
	if !m102.HasMentionMe || m102.Quote == nil || m102.Quote.TargetLID != "101" || m102.Quote.TargetConvLID != "201" {
		t.Fatalf("msg 102 quote/mention mismatch: %+v", m102)
	}
	if !strings.HasSuffix(m102.SenderAvatarURL, "/remote-avatar?k=u_20001") {
		t.Fatalf("expected msg 102 SenderAvatarURL to use /remote-avatar?k=u_20001, got %q", m102.SenderAvatarURL)
	}
	if m102.AIMarkdown == "" || m102.WeDocPreview == nil || m102.WeDocPreview.Title != "引擎设计稿" {
		t.Fatalf("msg 102 extraContent mismatch: %+v", m102)
	}
	if byLID["103"].Media == nil || !byLID["103"].Media.MediaExists || byLID["103"].Media.MediaURL == "" {
		t.Fatalf("msg 103 image media resolution failed: %+v", byLID["103"].Media)
	}
	if byLID["104"].Media == nil || !byLID["104"].Media.MediaExists || byLID["104"].Media.MediaMime != "application/pdf" {
		t.Fatalf("msg 104 PDF media resolution failed: %+v", byLID["104"].Media)
	}
	if byLID["105"].Media == nil || byLID["105"].Media.AudioWavURL == "" || !strings.Contains(byLID["105"].VoiceTranscript, "两点准时评审") {
		t.Fatalf("msg 105 voice wav/transcript mismatch: media=%+v transcript=%q", byLID["105"].Media, byLID["105"].VoiceTranscript)
	}
	// Verify AudioWavURL serves WAV cleanly!
	wavResp, err := http.Get(byLID["105"].Media.AudioWavURL)
	if err != nil || wavResp.StatusCode != 200 || wavResp.Header.Get("Content-Type") != "audio/wav" {
		t.Fatalf("GET AudioWavURL failed: err=%v resp=%v", err, wavResp)
	}
	wavResp.Body.Close()

	if len(byLID["107"].MixedItems) != 2 || byLID["107"].MixedItems[1].Media == nil || !byLID["107"].MixedItems[1].Media.MediaExists {
		t.Fatalf("msg 107 mixed media failed: %+v", byLID["107"].MixedItems)
	}
	if !strings.Contains(byLID["109"].SystemText, "林知夏") || !strings.Contains(byLID["109"].SystemText, "陈思齐") {
		t.Fatalf("msg 109 system event render failed: %q", byLID["109"].SystemText)
	}

	// AnchorLID centering & filters (Kind, Query, Sender, Year/Month/Day)
	anchorWin := eng.GetMessageWindow(MessageWindowReq{ConvLID: "201", AnchorLID: "105", Limit: 4})
	if anchorWin.AnchorIndex < 0 || anchorWin.Items[anchorWin.AnchorIndex].LID != "105" {
		t.Fatalf("AnchorLID 105 centering failed: idx=%d items=%+v", anchorWin.AnchorIndex, anchorWin.Items)
	}
	mentionWin := eng.GetMessageWindow(MessageWindowReq{ConvLID: "201", Kind: "@我", Limit: 20})
	if mentionWin.Total != 1 || mentionWin.Items[0].LID != "102" {
		t.Fatalf("@我 filter mismatch: %+v", mentionWin)
	}
	queryWin := eng.GetMessageWindow(MessageWindowReq{ConvLID: "201", Query: "方案说明书", Limit: 20})
	if queryWin.Total != 2 || queryWin.Items[0].LID != "104" || queryWin.Items[1].LID != "106" {
		t.Fatalf("query filter mismatch (expected file 104 + forward 106): %+v", queryWin)
	}
	fileQueryWin := eng.GetMessageWindow(MessageWindowReq{ConvLID: "201", Kind: "文件", Query: "方案说明书", Limit: 20})
	if fileQueryWin.Total != 1 || fileQueryWin.Items[0].LID != "104" {
		t.Fatalf("file+query filter mismatch: %+v", fileQueryWin)
	}

	// 4. Read Receipts
	rc := eng.GetReadReceipts("101")
	if rc.MsgLID != "101" || rc.ReadCount != 2 || rc.UnreadCount != 1 || rc.UnreadUsers[0].Name != "陈思齐" || !strings.HasSuffix(rc.UnreadUsers[0].AvatarURL, "/remote-avatar?k=u_20003") {
		t.Fatalf("GetReadReceipts(101) mismatch: %+v", rc)
	}

	// 5. FilterMeta & Global Search
	dmMeta := eng.GetConvFilterMeta("101")
	if len(dmMeta.Years) != 2 || dmMeta.Years[0] != 2026 || dmMeta.Years[1] != 2025 {
		t.Fatalf("GetConvFilterMeta(101) years = %v", dmMeta.Years)
	}
	globMeta := eng.GetGlobalFilterMeta()
	if len(globMeta.Years) != 2 || len(globMeta.Senders) == 0 {
		t.Fatalf("GetGlobalFilterMeta mismatch: %+v", globMeta)
	}
	hits := eng.SearchMessages(GlobalSearchReq{Query: "直读引擎", Year: 2026, Limit: 20})
	if len(hits) != 1 || hits[0].MsgLID != "101" || hits[0].ConvLID != "201" {
		t.Fatalf("SearchMessages mismatch: %+v", hits)
	}

	// 6. Forward Detail (ct=4)
	fwd, err := eng.GetForwardDetail("106")
	if err != nil || fwd.Title != "架构评审讨论记录" || fwd.TotalCount != 2 || len(fwd.Groups) != 1 {
		t.Fatalf("GetForwardDetail(106) mismatch: err=%v fwd=%+v", err, fwd)
	}
	if !strings.HasSuffix(fwd.Groups[0].Items[0].SenderAvatarURL, "/remote-avatar?k=u_20001") {
		t.Fatalf("expected forward item SenderAvatarURL for 林知夏, got %+v", fwd.Groups[0].Items[0])
	}
	if fwd.Groups[0].Items[1].Media == nil || !fwd.Groups[0].Items[1].Media.MediaExists {
		t.Fatalf("expected embedded PDF resolved inside forward detail: %+v", fwd.Groups[0].Items[1])
	}

	// 7. Conversation Inspector (Group + DM)
	grpInsp, err := eng.GetConversationInspector("201")
	if err != nil {
		t.Fatalf("GetConversationInspector(201): %v", err)
	}
	if grpInsp.Announcement == nil || !strings.Contains(grpInsp.Announcement.Text, "架构评审会") {
		t.Fatalf("inspector announcement mismatch: %+v", grpInsp.Announcement)
	}
	if len(grpInsp.PinnedMessages) != 1 || grpInsp.PinnedMessages[0].TargetLID != "101" {
		t.Fatalf("inspector pinned messages mismatch: %+v", grpInsp.PinnedMessages)
	}
	if len(grpInsp.Members) != 4 || !grpInsp.Members[0].IsCreator || !grpInsp.Members[1].IsAdmin || !strings.HasSuffix(grpInsp.Members[1].AvatarURL, "/remote-avatar?k=u_20001") {
		t.Fatalf("inspector members sorting/roles/avatar mismatch: %+v", grpInsp.Members)
	}
	if len(grpInsp.SharedFiles) != 1 || len(grpInsp.SharedImages) != 1 || len(grpInsp.SharedLinks) != 1 {
		t.Fatalf("inspector shared media counts: files=%d imgs=%d links=%d", len(grpInsp.SharedFiles), len(grpInsp.SharedImages), len(grpInsp.SharedLinks))
	}

	dmInsp, err := eng.GetConversationInspector("101")
	if err != nil || dmInsp.PeerProfile == nil || dmInsp.PeerProfile.Name != "林知夏" || len(dmInsp.SharedGroups) != 1 {
		t.Fatalf("DM inspector mismatch: err=%v insp=%+v", err, dmInsp)
	}

	// 8. Contacts: Hot Contacts, Org Tree, Contact Search, User Profile
	hot := eng.GetHotContacts(10)
	if len(hot) != 2 || hot[0].Name != "林知夏" || hot[0].DMConvLID != "101" || !strings.HasSuffix(hot[0].AvatarURL, "/remote-avatar?k=u_20001") {
		t.Fatalf("GetHotContacts mismatch: %+v", hot)
	}
	rootOrg := eng.GetOrgChildren("")
	if len(rootOrg.Departments) != 1 || rootOrg.Departments[0].Name != "星河能源集团" {
		t.Fatalf("GetOrgChildren(\"\") mismatch: %+v", rootOrg)
	}
	dept100 := eng.GetOrgChildren("100")
	if len(dept100.Breadcrumbs) != 3 || len(dept100.Members) != 3 || dept100.ParentDept.FullPath != "星河能源集团 / 数智研究院 / 基础架构中心" || !strings.HasSuffix(dept100.Members[1].AvatarURL, "/remote-avatar?k=u_20001") {
		t.Fatalf("GetOrgChildren(100) mismatch: %+v", dept100)
	}
	cSearch := eng.SearchContacts("架构", 20)
	if len(cSearch.Users) == 0 || len(cSearch.Departments) != 1 || !strings.HasSuffix(cSearch.Users[0].AvatarURL, "/remote-avatar?k=u_20001") {
		t.Fatalf("SearchContacts mismatch: %+v", cSearch)
	}
	prof, err := eng.GetUserProfile("20001")
	if err != nil || prof.WorkStatus == nil || prof.WorkStatus.Text != "专注写代码" || len(prof.CustomFields) != 1 || len(prof.DeptPaths) != 1 || prof.MessageStats.Total != 2 || !strings.HasSuffix(prof.AvatarURL, "/remote-avatar?k=u_20001") {
		t.Fatalf("GetUserProfile(20001) mismatch: err=%v prof=%+v", err, prof)
	}

	// 9. Favorites
	favs := eng.ListFavorites("", "")
	if len(favs) != 2 {
		t.Fatalf("ListFavorites len=%d, want 2", len(favs))
	}
	if favs[0].TargetMsgLID != "104" || favs[0].TargetConvLID != "201" || favs[0].Media == nil || !favs[0].Media.MediaExists {
		t.Fatalf("favs[0] jump/media mismatch: %+v", favs[0])
	}

	// 10. Glimmer Stats
	yb, err := eng.GetGlimmerStats()
	if err != nil || yb == nil || yb.Total == 0 {
		t.Fatalf("GetGlimmerStats failed: err=%v yb=%+v", err, yb)
	}

	// 11. Concurrency smoke test: parallel reads alongside Reload
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			if id == 0 {
				_ = eng.Reload(context.Background())
			}
			_ = eng.ListConversations(ConvFilter{Tab: "all", Limit: 20})
			_ = eng.GetMessageWindow(MessageWindowReq{ConvLID: "201", Offset: 0, Limit: 10})
			_ = eng.ListFavorites("", "")
		}(i)
	}
	wg.Wait()
}

func TestFormatAndParseID(t *testing.T) {
	if got := FormatID(0); got != "" {
		t.Fatalf("FormatID(0) = %q, want empty", got)
	}
	if got := FormatID(7553852506404138667); got != "7553852506404138667" {
		t.Fatalf("FormatID(63-bit) = %q", got)
	}
	for _, zeroIn := range []string{"", "   ", "0", "-1", "abc", "7553852506404138667.5"} {
		if got := ParseID(zeroIn); got != 0 {
			t.Fatalf("ParseID(%q) = %d, want 0", zeroIn, got)
		}
	}
	if got := ParseID(" 7553852506404138667 "); got != 7553852506404138667 {
		t.Fatalf("ParseID(trimmed 63-bit) = %d", got)
	}
	if got := ParseID("33776997282278720"); got != 33776997282278720 {
		t.Fatalf("ParseID(55-bit bot UID) = %d", got)
	}
}

func TestSnowflake63BitIDLosslessJSONRoundTrip(t *testing.T) {
	// Exact colliding 63-bit CONVERSATION.LIDs from real WeCom DBs:
	// all 3 round to the EXACT SAME IEEE-754 float64 value 7553852506404139008!
	const (
		convLID1 = int64(7553852506404138667)
		convLID2 = int64(7553852506404138592)
		convLID3 = int64(7553852506404138540)

		convRID1 = int64(7553852506404190001)
		convRID2 = int64(7553852506404190002)

		msgLID1    = int64(7553852506404139991)
		msgLID2    = int64(7553852506404139992)
		msgLIDFwd  = int64(7553852506404139993)
		msgLIDGrp2 = int64(7553852506404139994)
		msgLIDBot  = int64(7553852506404139995)

		selfUID  = int64(1688851234567890)
		aiBotUID = int64(33776997282278720) // 55-bit > Number.MAX_SAFE_INTEGER (9007199254740991)
		deptRID  = int64(7553852506404180001)
		favLocal = int64(7553852506404170001)
	)

	// Sanity check: prove these 3 LIDs genuinely collide under IEEE-754 float64!
	if float64(convLID1) != float64(convLID2) || float64(convLID2) != float64(convLID3) {
		t.Fatalf("expected all 3 Snowflake convLIDs to collide in float64")
	}
	if aiBotUID <= 9007199254740991 {
		t.Fatalf("expected aiBotUID > Number.MAX_SAFE_INTEGER")
	}

	root := t.TempDir()
	containerRoot := filepath.Join(root, "Container", "Data")
	wecomRoot := filepath.Join(containerRoot, "Library", "Application Support", "com.tencent.wecom")
	profDir := filepath.Join(wecomRoot, "Profiles", "SNOWFLAKE01")

	// Session.db with 55-bit AI bot UID and 63-bit department RID
	mustExecSQLite(t, filepath.Join(profDir, "Messages1", "Session.db"), func(db *sql.DB) {
		_, err := db.Exec(`
			CREATE TABLE USER (RID INTEGER PRIMARY KEY, name TEXT, job TEXT, alias TEXT, acctid TEXT, avatarurl TEXT, extras BLOB);
			CREATE TABLE DEPARTMENT (RID INTEGER PRIMARY KEY, name TEXT, parent_RID INTEGER, haschild INTEGER, disporder INTEGER, usercount INTEGER, to_be_del INTEGER DEFAULT 0);
			CREATE TABLE MYHEAD (id INTEGER PRIMARY KEY AUTOINCREMENT, UID INTEGER, departmentid INTEGER, job TEXT, disp_order INTEGER DEFAULT 0, to_be_del INTEGER DEFAULT 0);
		`)
		if err != nil {
			t.Fatalf("create Session.db: %v", err)
		}
		if _, err := db.Exec(`INSERT INTO USER (RID, name, job, alias, acctid) VALUES (?, '架构测试本人', '系统工程师', 'self', 'u_self'), (?, '智能研发助手', 'AI 助手', 'aibot', 'u_aibot')`, selfUID, aiBotUID); err != nil {
			t.Fatalf("seed Session USER: %v", err)
		}
		if _, err := db.Exec(`INSERT INTO DEPARTMENT VALUES (?, '智能平台部', 0, 0, 1, 2, 0)`, deptRID); err != nil {
			t.Fatalf("seed Session DEPARTMENT: %v", err)
		}
		if _, err := db.Exec(`INSERT INTO MYHEAD (UID, departmentid, job) VALUES (?, ?, '系统工程师'), (?, ?, 'AI 助手')`, selfUID, deptRID, aiBotUID, deptRID); err != nil {
			t.Fatalf("seed Session MYHEAD: %v", err)
		}
	})

	// Info.db with the 3 colliding 63-bit conversations & 63-bit messages
	mustExecSQLite(t, filepath.Join(profDir, "Messages1", "Info.db"), func(db *sql.DB) {
		_, err := db.Exec(`
			CREATE TABLE CONVERSATION (
				LID INTEGER PRIMARY KEY, RID INTEGER, name TEXT, creater_id INTEGER,
				modify_time INTEGER, is_sticky INTEGER, last_message_content BLOB,
				conversationtype INTEGER, exited INTEGER, hidden INTEGER,
				extras BLOB, sort_time INTEGER, member_bin BLOB
			);
			CREATE TABLE MESSAGE (
				LID INTEGER PRIMARY KEY, RID INTEGER, message_type INTEGER, conv_id INTEGER,
				seq INTEGER, sender_id INTEGER, content_type INTEGER, send_time INTEGER,
				content BLOB, flag INTEGER, extras BLOB, extracontent BLOB
			);
			CREATE TABLE MSG_APPINFO (lid INTEGER UNIQUE, send_time INTEGER, sender INTEGER, appinfo BLOB, revoke_appinfo BLOB);
			CREATE TABLE VMCONTENT_content (docid INTEGER PRIMARY KEY, c0content TEXT);
		`)
		if err != nil {
			t.Fatalf("create Info.db: %v", err)
		}

		annPB := pbBytes(2, joinPB(
			pbBytes(1, pbBytes(2, []byte("63位雪花ID零丢精验证公告"))),
			pbVarint(3, uint64(bjtTS(2026, 3, 2, 10, 0, 0))),
			pbVarint(4, uint64(aiBotUID)),
		))
		grp1Extras := pbBytes(102, joinPB(
			pbBytes(23, annPB),
			pbBytes(35, joinPB(pbVarint(1, uint64(aiBotUID)), pbVarint(2, uint64(bjtTS(2026, 3, 2, 10, 5, 0))), pbString(3, "sf-appinfo-1"))),
		))
		grp1Members := makeMemberBin(
			synthMember{uid: selfUID, joinTime: 1700000100},
			synthMember{uid: aiBotUID, joinTime: 1700000200, inviterUID: selfUID},
		)

		_, err = db.Exec(`INSERT INTO CONVERSATION
			(LID, RID, name, creater_id, modify_time, is_sticky, last_message_content, conversationtype, exited, hidden, extras, sort_time, member_bin) VALUES
			(?, ?, '碰撞测试群一', ?, ?, 0, NULL, 1, 0, 0, ?, ?, ?),
			(?, ?, '碰撞测试群二', ?, ?, 0, NULL, 1, 0, 0, NULL, ?, ?),
			(?, ?, '', 0, ?, 0, NULL, 0, 0, 0, NULL, ?, NULL)
		`,
			convLID1, convRID1, selfUID, bjtTS(2026, 3, 2, 15, 0, 0), grp1Extras, bjtTS(2026, 3, 2, 15, 0, 0), grp1Members,
			convLID2, convRID2, selfUID, bjtTS(2026, 3, 2, 14, 0, 0), bjtTS(2026, 3, 2, 14, 0, 0), grp1Members,
			convLID3, aiBotUID, bjtTS(2026, 3, 2, 16, 0, 0), bjtTS(2026, 3, 2, 16, 0, 0),
		)
		if err != nil {
			t.Fatalf("insert conversations: %v", err)
		}

		msg1Extras := pbVarint(2, uint64(aiBotUID)) // read by aiBotUID
		msg2ExtraContent := joinPB(
			pbBytes(1002, joinPB(
				pbBytes(1, joinPB(
					pbVarint(1, uint64(selfUID)),
					pbVarint(2, uint64(bjtTS(2026, 3, 2, 10, 0, 0))),
					pbVarint(5, 2),
					pbVarint(9, 1),
					pbVarint(10, uint64(convRID1)),
					pbBytes(101, makeRichText(segText("雪花ID消息一号"))),
				)),
				pbString(2, "sf-appinfo-1"),
			)),
			pbBytes(1034, joinPB(
				pbString(1, "https://doc.example.test/d/sf"),
				pbBytes(2, joinPB(pbVarint(1, uint64(aiBotUID)), pbVarint(2, uint64(deptRID)), pbString(4, "sfdoc"), pbString(6, "雪花文档"))),
			)),
		)
		fwdItem := joinPB(
			pbVarint(1, uint64(aiBotUID)),
			pbVarint(2, uint64(bjtTS(2026, 3, 2, 11, 0, 0))),
			pbVarint(5, 41), // contact card inside merged forward
			pbBytes(105, joinPB(pbVarint(1, uint64(aiBotUID)), pbString(2, "智能研发助手"), pbVarint(6, uint64(deptRID)))),
		)
		fwdContent := joinPB(pbString(2, "雪花转发记录"), pbBytes(1, fwdItem))

		insMsg := `INSERT INTO MESSAGE (LID, RID, message_type, conv_id, seq, sender_id, content_type, send_time, content, flag, extras, extracontent) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
		rows := [][]any{
			{msgLID1, msgLID1 + 100, 1, convRID1, 1, selfUID, 2, bjtTS(2026, 3, 2, 10, 0, 0), makeRichText(segText("雪花ID消息一号")), int64(0x02), msg1Extras, nil},
			{msgLID2, msgLID2 + 100, 1, convRID1, 2, aiBotUID, 2, bjtTS(2026, 3, 2, 10, 10, 0), makeRichText(segMention(aiBotUID, "智能研发助手"), segText(" 雪花ID回复二号")), int64(0x10 | 0x200), nil, msg2ExtraContent},
			{msgLIDFwd, msgLIDFwd + 100, 1, convRID1, 3, selfUID, 4, bjtTS(2026, 3, 2, 12, 0, 0), fwdContent, int64(0x02), nil, nil},
			{msgLIDGrp2, msgLIDGrp2 + 100, 1, convRID2, 1, selfUID, 2, bjtTS(2026, 3, 2, 14, 0, 0), makeRichText(segText("碰撞群二的独立消息")), int64(0x02), nil, nil},
			{msgLIDBot, msgLIDBot + 100, 0, aiBotUID, 1, selfUID, 2, bjtTS(2026, 3, 2, 16, 0, 0), makeRichText(segText("你好AI助手哈哈")), int64(0x02), nil, nil},
			{msgLIDBot + 1, msgLIDBot + 101, 0, aiBotUID, 2, aiBotUID, 2, bjtTS(2026, 3, 2, 16, 5, 0), makeRichText(segText("哈哈收到！")), int64(0x10), nil, nil},
		}
		for _, r := range rows {
			if _, err := db.Exec(insMsg, r...); err != nil {
				t.Fatalf("insert snowflake msg %v: %v", r[0], err)
			}
		}

		_, err = db.Exec(`INSERT INTO MSG_APPINFO (lid, send_time, sender, appinfo) VALUES (?, ?, ?, CAST('sf-appinfo-1' AS BLOB))`,
			msgLID1, bjtTS(2026, 3, 2, 10, 0, 0), selfUID)
		if err != nil {
			t.Fatalf("insert MSG_APPINFO: %v", err)
		}
		_, err = db.Exec(`INSERT INTO VMCONTENT_content (docid, c0content) VALUES (?, '雪花ID消息一号')`, msgLID1)
		if err != nil {
			t.Fatalf("insert VMCONTENT: %v", err)
		}
	})

	// Collection.db with 63-bit local_id and jump target
	mustExecSQLite(t, filepath.Join(profDir, "collection", "Collection.db"), func(db *sql.DB) {
		_, err := db.Exec(`CREATE TABLE tb_favorite (local_id INTEGER PRIMARY KEY, conv_id INTEGER, appinfo TEXT, fav_time INTEGER, filter_type INTEGER, size INTEGER, data BLOB)`)
		if err != nil {
			t.Fatal(err)
		}
		favData := joinPB(
			pbVarint(1, uint64(aiBotUID)),
			pbVarint(2, uint64(convRID1)),
			pbVarint(3, uint64(bjtTS(2026, 3, 2, 13, 0, 0))),
			pbBytes(9, pbString(3, "雪花收藏条目")),
		)
		_, err = db.Exec(`INSERT INTO tb_favorite VALUES (?, ?, 'sf-appinfo-1', ?, 1, 0, ?)`,
			favLocal, convRID1, bjtTS(2026, 3, 2, 13, 0, 0), favData)
		if err != nil {
			t.Fatal(err)
		}
	})

	layout, err := platform.DiscoverWeComLayout(containerRoot)
	if err != nil {
		t.Fatalf("DiscoverWeComLayout: %v", err)
	}
	mgr := mirror.NewManager(mirror.Options{
		Layout:   layout,
		CacheDir: filepath.Join(root, "mirror_cache"),
		KeyStore: crypto.NewKeyStoreWithPaths(filepath.Join(root, "keys.json")),
	})
	eng := New(Options{
		Manager:           mgr,
		InsightsCachePath: filepath.Join(root, "insights.json"),
		AvatarCacheDir:    filepath.Join(root, "avatar_cache"),
	})
	if err := eng.Open(context.Background()); err != nil {
		t.Fatalf("eng.Open: %v", err)
	}
	t.Cleanup(func() {
		_ = eng.Close()
		_ = mgr.Close()
	})

	jsonRoundTrip := func(src any, dst any) string {
		t.Helper()
		raw, err := json.Marshal(src)
		if err != nil {
			t.Fatalf("json.Marshal(%T): %v", src, err)
		}
		if err := json.Unmarshal(raw, dst); err != nil {
			t.Fatalf("json.Unmarshal(%T): %v", dst, err)
		}
		return string(raw)
	}

	// 1. ConvPage JSON round-trip: all 3 colliding 63-bit LIDs must survive as distinct quoted strings!
	var convPageRT ConvPage
	convRaw := jsonRoundTrip(eng.ListConversations(ConvFilter{Tab: "all", Limit: 50}), &convPageRT)
	for _, wantLID := range []string{"7553852506404138667", "7553852506404138592", "7553852506404138540"} {
		if !strings.Contains(convRaw, `"lid":"`+wantLID+`"`) {
			t.Fatalf("ConvPage JSON missing quoted string lid %s: %s", wantLID, convRaw)
		}
	}
	convByLID := map[string]ConvSummary{}
	for _, c := range convPageRT.Items {
		convByLID[c.LID] = c
	}
	if len(convByLID) != 3 {
		t.Fatalf("expected 3 distinct convs after JSON round-trip, got %d: %+v", len(convByLID), convPageRT.Items)
	}
	if convByLID["7553852506404138540"].PeerUID != "33776997282278720" {
		t.Fatalf("AI bot PeerUID lost precision: %+v", convByLID["7553852506404138540"])
	}

	// 2. Pass the exact JSON string LIDs back into GetMessageWindow for EVERY colliding conversation!
	var win1RT MessageWindowResp
	jsonRoundTrip(eng.GetMessageWindow(MessageWindowReq{
		ConvLID:   convByLID["7553852506404138667"].LID,
		AnchorLID: "7553852506404139991",
		Limit:     50,
	}), &win1RT)
	if win1RT.Total != 3 || len(win1RT.Items) != 3 || win1RT.AnchorIndex != 0 {
		t.Fatalf("conv1 MessageWindow mismatch: total=%d len=%d anchor=%d", win1RT.Total, len(win1RT.Items), win1RT.AnchorIndex)
	}
	m1 := win1RT.Items[0]
	m2 := win1RT.Items[1]
	m3 := win1RT.Items[2]
	if m1.LID != "7553852506404139991" || m1.ConvLID != "7553852506404138667" || m1.SenderUID != "1688851234567890" {
		t.Fatalf("msg1 63-bit IDs corrupted: %+v", m1)
	}
	if m2.LID != "7553852506404139992" || m2.SenderUID != "33776997282278720" {
		t.Fatalf("msg2 63-bit/55-bit IDs corrupted: %+v", m2)
	}
	if len(m2.Mentions) != 1 || m2.Mentions[0].UID != "33776997282278720" {
		t.Fatalf("msg2 mention UID corrupted: %+v", m2.Mentions)
	}
	if m2.Quote == nil || m2.Quote.TargetLID != "7553852506404139991" || m2.Quote.TargetConvLID != "7553852506404138667" || m2.Quote.SenderUID != "1688851234567890" {
		t.Fatalf("msg2 quote IDs corrupted: %+v", m2.Quote)
	}
	if m2.WeDocPreview == nil || m2.WeDocPreview.CreatorUID != "33776997282278720" || m2.WeDocPreview.CorpID != "7553852506404180001" {
		t.Fatalf("msg2 WeDocPreview IDs corrupted: %+v", m2.WeDocPreview)
	}

	var win2RT MessageWindowResp
	jsonRoundTrip(eng.GetMessageWindow(MessageWindowReq{ConvLID: convByLID["7553852506404138592"].LID, Limit: 50}), &win2RT)
	if win2RT.Total != 1 || win2RT.Items[0].LID != "7553852506404139994" || win2RT.Items[0].Text != "碰撞群二的独立消息" {
		t.Fatalf("conv2 MessageWindow mismatch: %+v", win2RT)
	}

	var win3RT MessageWindowResp
	jsonRoundTrip(eng.GetMessageWindow(MessageWindowReq{ConvLID: convByLID["7553852506404138540"].LID, Limit: 50}), &win3RT)
	if win3RT.Total != 2 || win3RT.Items[0].LID != "7553852506404139995" {
		t.Fatalf("conv3 MessageWindow mismatch: %+v", win3RT)
	}

	// 3. SearchHit JSON round-trip
	var hitsRT []SearchHit
	jsonRoundTrip(eng.SearchMessages(GlobalSearchReq{Query: "雪花ID消息一号", Limit: 10}), &hitsRT)
	if len(hitsRT) != 1 || hitsRT[0].ConvLID != "7553852506404138667" || hitsRT[0].MsgLID != "7553852506404139991" || hitsRT[0].SenderUID != "1688851234567890" {
		t.Fatalf("SearchHit 63-bit IDs corrupted: %+v", hitsRT)
	}

	// 4. GetConversationInspector JSON round-trip using exact JSON string LID
	insp, err := eng.GetConversationInspector(convByLID["7553852506404138667"].LID)
	if err != nil {
		t.Fatalf("GetConversationInspector(63-bit): %v", err)
	}
	var inspRT ConvInspector
	jsonRoundTrip(insp, &inspRT)
	if inspRT.Conv.LID != "7553852506404138667" ||
		inspRT.Announcement == nil || inspRT.Announcement.PublisherUID != "33776997282278720" ||
		len(inspRT.PinnedMessages) != 1 || inspRT.PinnedMessages[0].TargetLID != "7553852506404139991" ||
		inspRT.PinnedMessages[0].TargetConvLID != "7553852506404138667" {
		t.Fatalf("ConvInspector 63-bit IDs corrupted: %+v", inspRT)
	}

	// 5. GetReadReceipts JSON round-trip using exact JSON string msgLID
	var rcRT ReadReceiptDetail
	jsonRoundTrip(eng.GetReadReceipts(m1.LID), &rcRT)
	if rcRT.MsgLID != "7553852506404139991" || len(rcRT.ReadUsers) != 1 || rcRT.ReadUsers[0].UID != "33776997282278720" {
		t.Fatalf("ReadReceiptDetail 63-bit IDs corrupted: %+v", rcRT)
	}

	// 6. GetForwardDetail JSON round-trip using exact JSON string msgLID
	fwd, err := eng.GetForwardDetail(m3.LID)
	if err != nil {
		t.Fatalf("GetForwardDetail(63-bit): %v", err)
	}
	var fwdRT ForwardDetail
	jsonRoundTrip(fwd, &fwdRT)
	if fwdRT.MsgLID != "7553852506404139993" || fwdRT.ConvLID != "7553852506404138667" ||
		len(fwdRT.Groups) != 1 || fwdRT.Groups[0].Items[0].SenderUID != "33776997282278720" ||
		fwdRT.Groups[0].Items[0].ContactCard == nil ||
		fwdRT.Groups[0].Items[0].ContactCard.UID != "33776997282278720" ||
		fwdRT.Groups[0].Items[0].ContactCard.CorpID != "7553852506404180001" {
		t.Fatalf("ForwardDetail 63-bit IDs corrupted: %+v", fwdRT)
	}

	// 7. GetUserProfile JSON round-trip using exact JSON string 55-bit AI bot UID
	prof, err := eng.GetUserProfile(convByLID["7553852506404138540"].PeerUID)
	if err != nil {
		t.Fatalf("GetUserProfile(55-bit bot UID): %v", err)
	}
	var profRT UserProfile
	jsonRoundTrip(prof, &profRT)
	if profRT.UID != "33776997282278720" || profRT.Name != "智能研发助手" || profRT.Job != "AI 助手" ||
		profRT.DMConvLID != "7553852506404138540" || len(profRT.DeptPaths) != 1 || len(profRT.SharedGroups) != 2 {
		t.Fatalf("UserProfile 63-bit/55-bit IDs corrupted: %+v", profRT)
	}

	// 8. FavoriteItem JSON round-trip
	var favsRT []FavoriteItem
	jsonRoundTrip(eng.ListFavorites("", ""), &favsRT)
	if len(favsRT) != 1 || favsRT[0].LocalID != "7553852506404170001" ||
		favsRT[0].SenderUID != "33776997282278720" || favsRT[0].TargetMsgLID != "7553852506404139991" ||
		favsRT[0].TargetConvLID != "7553852506404138667" {
		t.Fatalf("FavoriteItem 63-bit IDs corrupted: %+v", favsRT)
	}

	// 9. GetOrgChildren with 63-bit deptRID
	org := eng.GetOrgChildren("7553852506404180001")
	if org.ParentDept == nil || org.ParentDept.RID != "7553852506404180001" || len(org.Members) != 2 {
		t.Fatalf("GetOrgChildren(63-bit deptRID) mismatch: %+v", org)
	}

	// 10. analytics.Stats JSON round-trip preserves exact 63-bit string chatIDs in dmRank/friends/rooms/heat
	stats, err := eng.GetGlimmerStats()
	if err != nil {
		t.Fatalf("GetGlimmerStats: %v", err)
	}
	var statsRT analytics.Stats
	jsonRoundTrip(stats, &statsRT)
	if statsRT.Version != analytics.CurrentStatsVersion {
		t.Fatalf("analytics Version = %d, want %d", statsRT.Version, analytics.CurrentStatsVersion)
	}
	y2026 := statsRT.Years["2026"]
	dmRank := y2026.DMRank
	if len(dmRank) != 1 || dmRank[0].ChatID != "7553852506404138540" {
		t.Fatalf("analytics dmRank lost 63-bit string chatID: %+v", dmRank)
	}
	heat := y2026.Heat
	if len(heat) != 1 || heat[0].ChatID != "7553852506404138540" {
		t.Fatalf("analytics heat lost 63-bit string chatID: %+v", heat)
	}
	rooms := y2026.Rooms
	roomIDs := map[string]bool{}
	for _, r := range rooms {
		roomIDs[r.ChatID] = true
	}
	if !roomIDs["7553852506404138667"] || !roomIDs["7553852506404138592"] {
		t.Fatalf("analytics rooms lost colliding 63-bit string chatIDs: %+v", rooms)
	}
}

func TestFavoriteForwardDetail(t *testing.T) {
	fx := buildFullSyntheticFixture(t)
	defer fx.eng.Close()

	// Insert a standalone merged-forward favorite into Collection.db with no matching Info.db message.
	colPath := filepath.Join(fx.profileDir, "collection", "Collection.db")
	item1 := joinPB(
		pbVarint(1, 20001),
		pbVarint(2, uint64(bjtTS(2024, 5, 17, 11, 20, 0))),
		pbVarint(4, 2),
		pbString(11, "林知夏"),
		pbBytes(101, makeRichText(segText("第一条收藏转发消息"))),
	)
	item2 := joinPB(
		pbVarint(1, 20002),
		pbVarint(2, uint64(bjtTS(2024, 5, 17, 11, 25, 0))),
		pbVarint(4, 2),
		pbString(11, "周明远"),
		pbBytes(101, makeRichText(segText("第二条收藏转发消息"))),
	)
	fwdPayload := joinPB(
		pbBytes(1, item1),
		pbBytes(1, item2),
		pbString(2, "林知夏和周明远"),
	)
	snapBlob := joinPB(
		pbVarint(4, 20001),
		pbVarint(6, 20001),
		pbVarint(7, 4), // ct=4 merged forward
		pbVarint(8, uint64(bjtTS(2024, 5, 17, 11, 28, 0))),
		pbBytes(10, fwdPayload),
	)
	favBlob := joinPB(
		pbVarint(1, 20001),
		pbVarint(2, 20001),
		pbVarint(3, uint64(bjtTS(2024, 5, 17, 11, 28, 43))),
		pbBytes(6, pbBytes(1, snapBlob)),
		pbBytes(9, joinPB(
			pbBytes(1, joinPB(pbVarint(1, 20001), pbString(2, "林知夏"))),
			pbBytes(2, joinPB(pbVarint(1, 20001), pbString(2, "林知夏"))),
			pbString(3, "林知夏和周明远"),
		)),
	)

	mustExecSQLite(t, colPath, func(db *sql.DB) {
		_, err := db.Exec(
			`INSERT INTO tb_favorite (local_id, conv_id, appinfo, fav_time, filter_type, size, data) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			99, 20001, "10002_unlinked_fwd", bjtTS(2024, 5, 17, 11, 28, 43), 32, 2048, favBlob,
		)
		if err != nil {
			t.Fatalf("insert standalone forward favorite: %v", err)
		}
	})

	if _, err := fx.mgr.Refresh(context.Background()); err != nil {
		t.Fatalf("refresh mirror: %v", err)
	}
	if err := fx.eng.Reload(context.Background()); err != nil {
		t.Fatalf("reload engine: %v", err)
	}

	favs := fx.eng.ListFavorites("forward", "")
	var found *FavoriteItem
	for i := range favs {
		if favs[i].LocalID == "99" {
			found = &favs[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("expected forward favorite local_id=99 in ListFavorites, got %+v", favs)
	}
	if found.Category != "forward" || found.Title != "林知夏和周明远" || found.ForwardCount != 2 {
		t.Fatalf("unexpected forward favorite summary: %+v", *found)
	}
	if found.TargetMsgLID != "" {
		t.Fatalf("expected unlinked favorite to have empty TargetMsgLID, got %q", found.TargetMsgLID)
	}

	detail, err := fx.eng.GetFavoriteForwardDetail("99")
	if err != nil {
		t.Fatalf("GetFavoriteForwardDetail(99): %v", err)
	}
	if detail.Title != "林知夏和周明远" || detail.TotalCount != 2 || len(detail.Groups) != 1 || len(detail.Groups[0].Items) != 2 {
		t.Fatalf("unexpected GetFavoriteForwardDetail result: %+v", detail)
	}
	if detail.Groups[0].Items[0].Text != "第一条收藏转发消息" || detail.Groups[0].Items[1].Text != "第二条收藏转发消息" {
		t.Fatalf("unexpected forward items: %+v", detail.Groups[0].Items)
	}
}

func TestRevokedMessageAttribution(t *testing.T) {
	fx := buildFullSyntheticFixture(t)
	defer fx.eng.Close()

	infoPath := filepath.Join(fx.profileDir, "Messages1", "Info.db")

	// Build a revoked snapshot for group 201's last_message_content (sender=20001 林知夏, ct=1011, flag=0x20022).
	revokedLastSnap := joinPB(
		pbVarint(1, 9001),
		pbVarint(2, 9001),
		pbVarint(3, 1),
		pbVarint(4, 90001),
		pbVarint(6, 20001),
		pbVarint(7, 1011),
		pbVarint(8, uint64(bjtTS(2026, 3, 2, 17, 20, 0))),
		pbBytes(10, []byte("该消息已被撤回")),
		pbVarint(12, 0x20022),
	)
	pinnedRevokedExtras := pbBytes(102, pbBytes(35, joinPB(
		pbVarint(1, 20001),
		pbVarint(2, uint64(bjtTS(2026, 3, 2, 17, 20, 0))),
		pbString(3, "APPINFO_REVOKED_9001"),
	)))

	mustExecSQLite(t, infoPath, func(db *sql.DB) {
		// 1. ct=1011, content="该消息已被撤回", empty extras.#4, sender_id=20001 (林知夏)
		if _, err := db.Exec(`INSERT INTO MESSAGE (LID, RID, message_type, conv_id, seq, sender_id, content_type, send_time, content, flag, extras, extracontent) VALUES
			(9001, 9001, 1, 90001, 9001, 20001, 1011, ?, ?, ?, ?, NULL),
			(9002, 9002, 1, 90001, 9002, 20002, 1011, ?, ?, ?, ?, NULL),
			(9003, 9003, 1, 90001, 9003, 99999, 0,    ?, ?, ?, ?, NULL),
			(9004, 9004, 1, 90001, 9004, 10001, 2,    ?, ?, ?, ?, NULL),
			(9005, 9005, 1, 90001, 9005, 20003, 1011, ?, ?, ?, ?, NULL)
		`,
			bjtTS(2026, 3, 2, 17, 2, 0), []byte("该消息已被撤回"), 0x20022, pbString(4, ""),
			bjtTS(2026, 3, 2, 17, 3, 0), []byte{}, 0x20032, pbString(4, ""),
			bjtTS(2026, 3, 2, 17, 4, 0), []byte("该消息已被撤回"), 0x20022, pbString(4, "退场同事"),
			bjtTS(2026, 3, 2, 17, 5, 0), makeRichText(segText("手滑发错的内容")), 0x20022, pbString(4, "本人测试"),
			bjtTS(2026, 3, 2, 17, 6, 0), []byte("该消息已被撤回"), 0x30020, pbString(4, ""),
		); err != nil {
			t.Fatalf("insert revoked messages: %v", err)
		}
		if _, err := db.Exec(`INSERT INTO MSG_APPINFO (lid, send_time, sender, appinfo, revoke_appinfo) VALUES (9001, ?, 20001, 'APPINFO_REVOKED_9001', 'APPINFO_REVOKED_9001')`,
			bjtTS(2026, 3, 2, 17, 2, 0),
		); err != nil {
			t.Fatalf("insert revoked appinfo: %v", err)
		}
		if _, err := db.Exec(`UPDATE CONVERSATION SET last_message_content = ?, extras = ? WHERE LID = 201`,
			revokedLastSnap, pinnedRevokedExtras,
		); err != nil {
			t.Fatalf("update group 201 last_message_content/extras: %v", err)
		}
	})

	if _, err := fx.mgr.Refresh(context.Background()); err != nil {
		t.Fatalf("refresh mirror: %v", err)
	}
	if err := fx.eng.Reload(context.Background()); err != nil {
		t.Fatalf("reload engine: %v", err)
	}

	// Verify message stream attribution across all 5 revocation shapes.
	win := fx.eng.GetMessageWindow(MessageWindowReq{ConvLID: "201", Offset: 0, Limit: 50})
	byLID := map[string]MessageItem{}
	for _, m := range win.Items {
		byLID[m.LID] = m
	}

	cases := []struct {
		lid            string
		wantNotice     string
		wantSenderName string
		wantIsSelf     bool
	}{
		{"9001", "林知夏撤回了一条消息", "林知夏", false},
		{"9002", "周明远撤回了一条消息", "周明远", false},
		{"9003", "退场同事撤回了一条消息", "退场同事", false},
		{"9004", "你撤回了一条消息", "本人测试", true},
		{"9005", "陈思齐撤回了一条消息", "陈思齐", false},
	}
	for _, tc := range cases {
		m, ok := byLID[tc.lid]
		if !ok {
			t.Fatalf("missing revoked message LID=%s", tc.lid)
		}
		if !m.IsRevoked || m.Kind != "已撤回" || m.IsAnnouncement {
			t.Fatalf("LID=%s revoked flags/kind mismatch: isRevoked=%v kind=%q isAnn=%v", tc.lid, m.IsRevoked, m.Kind, m.IsAnnouncement)
		}
		if m.SystemText != tc.wantNotice || m.Text != tc.wantNotice {
			t.Fatalf("LID=%s notice mismatch: systemText=%q text=%q want=%q", tc.lid, m.SystemText, m.Text, tc.wantNotice)
		}
		if m.SenderName != tc.wantSenderName || m.IsSelf != tc.wantIsSelf {
			t.Fatalf("LID=%s sender mismatch: name=%q isSelf=%v want=(%q,%v)", tc.lid, m.SenderName, m.IsSelf, tc.wantSenderName, tc.wantIsSelf)
		}
	}

	// Verify conversation list preview uses "林知夏撤回了一条消息" without duplicating LastSenderName.
	grpPage := fx.eng.ListConversations(ConvFilter{Tab: "group", Limit: 50})
	var grp201 *ConvSummary
	for i := range grpPage.Items {
		if grpPage.Items[i].LID == "201" {
			grp201 = &grpPage.Items[i]
			break
		}
	}
	if grp201 == nil || grp201.LastPreview != "林知夏撤回了一条消息" || grp201.LastSenderName != "" {
		t.Fatalf("group 201 revoked sidebar preview mismatch: %+v", grp201)
	}

	// Verify pinned revoked message preview in inspector.
	insp, err := fx.eng.GetConversationInspector("201")
	if err != nil {
		t.Fatalf("GetConversationInspector(201): %v", err)
	}
	if len(insp.PinnedMessages) != 1 || insp.PinnedMessages[0].Kind != "已撤回" || insp.PinnedMessages[0].Preview != "林知夏撤回了一条消息" {
		t.Fatalf("pinned revoked message mismatch: %+v", insp.PinnedMessages)
	}

	// Verify in-conversation search finds attributed revoked notice.
	qWin := fx.eng.GetMessageWindow(MessageWindowReq{ConvLID: "201", Query: "林知夏撤回", Limit: 20})
	if qWin.Total != 1 || qWin.Items[0].LID != "9001" {
		t.Fatalf("in-conv search for revoked notice failed: %+v", qWin)
	}
}

func TestSearchMessagesExcludesRevokedAndPreservesPlainTextRevoke(t *testing.T) {
	fx := buildFullSyntheticFixture(t)
	infoPath := filepath.Join(fx.profileDir, "Messages1", "Info.db")

	mustExecSQLite(t, infoPath, func(db *sql.DB) {
		// 1. Revoked ct=2 message with FlagRevoked whose secret body is still indexed in VMCONTENT_content.
		// 2. Normal plain-text ct=0 & ct=2 messages mentioning "撤回" (without FlagRevoked).
		if _, err := db.Exec(`INSERT INTO MESSAGE (LID, RID, message_type, conv_id, seq, sender_id, content_type, send_time, content, flag, extras, extracontent) VALUES
			(9101, 9101, 1, 90001, 9101, 10001, 2, ?, ?, ?, NULL, NULL),
			(9102, 9102, 1, 90001, 9102, 20001, 0, ?, ?, ?, NULL, NULL),
			(9103, 9103, 1, 90001, 9103, 20002, 2, ?, ?, ?, NULL, NULL)
		`,
			bjtTS(2026, 3, 2, 18, 0, 0), makeRichText(segText("绝密撤回口令XYZ999")), int64(0x02|protobuf.FlagRevoked),
			bjtTS(2026, 3, 2, 18, 1, 0), []byte("请问为什么要撤回刚才的文档"), int64(0x12),
			bjtTS(2026, 3, 2, 18, 2, 0), []byte("我也好奇撤回原因"), int64(0x12),
		); err != nil {
			t.Fatalf("insert test messages: %v", err)
		}
		if _, err := db.Exec(`INSERT INTO VMCONTENT_content (docid, c0content) VALUES
			(9101, '绝密撤回口令XYZ999'),
			(9102, '请问为什么要撤回刚才的文档'),
			(9103, '我也好奇撤回原因')
		`); err != nil {
			t.Fatalf("insert VMCONTENT: %v", err)
		}
	})

	if _, err := fx.mgr.Refresh(context.Background()); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if err := fx.eng.Reload(context.Background()); err != nil {
		t.Fatalf("reload: %v", err)
	}

	// Revoked secret text MUST NOT appear in SearchMessages (neither VMCONTENT nor fallback).
	if hits := fx.eng.SearchMessages(GlobalSearchReq{Query: "绝密撤回口令XYZ999", Limit: 20}); len(hits) != 0 {
		t.Fatalf("revoked message leaked into SearchMessages: %+v", hits)
	}

	// Plain-text messages mentioning "撤回" MUST stay regular text (not revoked) and be searchable!
	win := fx.eng.GetMessageWindow(MessageWindowReq{ConvLID: "201", Offset: 0, Limit: 50})
	byLID := map[string]MessageItem{}
	for _, m := range win.Items {
		byLID[m.LID] = m
	}
	for _, lid := range []string{"9102", "9103"} {
		m, ok := byLID[lid]
		if !ok {
			t.Fatalf("missing plain text message %s", lid)
		}
		if m.Kind != "文本" || m.IsRevoked {
			t.Fatalf("plain text message %s mentioning 撤回 misclassified: kind=%q isRevoked=%v", lid, m.Kind, m.IsRevoked)
		}
	}
	hits := fx.eng.SearchMessages(GlobalSearchReq{Query: "撤回刚才的文档", Limit: 20})
	if len(hits) != 1 || hits[0].MsgLID != "9102" || hits[0].Kind != "文本" {
		t.Fatalf("expected plain text message 9102 in search hits, got %+v", hits)
	}
}

func TestLikeWildcardEscaping(t *testing.T) {
	fx := buildFullSyntheticFixture(t)
	infoPath := filepath.Join(fx.profileDir, "Messages1", "Info.db")
	sessPath := filepath.Join(fx.profileDir, "Messages1", "Session.db")

	mustExecSQLite(t, infoPath, func(db *sql.DB) {
		if _, err := db.Exec(`INSERT INTO MESSAGE (LID, RID, message_type, conv_id, seq, sender_id, content_type, send_time, content, flag) VALUES
			(9201, 9201, 1, 90001, 9201, 10001, 2, ?, ?, 2),
			(9202, 9202, 1, 90001, 9202, 10001, 2, ?, ?, 2),
			(9203, 9203, 1, 90001, 9203, 10001, 2, ?, ?, 2),
			(9204, 9204, 1, 90001, 9204, 10001, 2, ?, ?, 2)
		`,
			bjtTS(2026, 3, 2, 19, 0, 0), makeRichText(segText("进度达到100%完成")),
			bjtTS(2026, 3, 2, 19, 1, 0), makeRichText(segText("预算1000万元")),
			bjtTS(2026, 3, 2, 19, 2, 0), makeRichText(segText("变量名 foo_bar 已更新")),
			bjtTS(2026, 3, 2, 19, 3, 0), makeRichText(segText("变量名 fooXbar 已更新")),
		); err != nil {
			t.Fatalf("insert wildcard test msgs: %v", err)
		}
		if _, err := db.Exec(`INSERT INTO VMCONTENT_content (docid, c0content) VALUES
			(9201, '进度达到100%完成'),
			(9202, '预算1000万元'),
			(9203, '变量名 foo_bar 已更新'),
			(9204, '变量名 fooXbar 已更新')
		`); err != nil {
			t.Fatalf("insert wildcard VMCONTENT: %v", err)
		}
	})
	mustExecSQLite(t, sessPath, func(db *sql.DB) {
		if _, err := db.Exec(`INSERT INTO USER (RID, name, job, alias, acctid) VALUES
			(30101, '测试100%用户', '工程师', 'u100pct', 'foo_bar'),
			(30102, '测试1000用户', '工程师', 'u1000', 'fooXbar')
		`); err != nil {
			t.Fatalf("insert wildcard users: %v", err)
		}
	})

	if _, err := fx.mgr.Refresh(context.Background()); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if err := fx.eng.Reload(context.Background()); err != nil {
		t.Fatalf("reload: %v", err)
	}

	pctHits := fx.eng.SearchMessages(GlobalSearchReq{Query: "100%", Limit: 20})
	if len(pctHits) != 1 || pctHits[0].MsgLID != "9201" {
		t.Fatalf("SearchMessages('100%%') matched unexpected hits: %+v", pctHits)
	}
	underHits := fx.eng.SearchMessages(GlobalSearchReq{Query: "foo_bar", Limit: 20})
	if len(underHits) != 1 || underHits[0].MsgLID != "9203" {
		t.Fatalf("SearchMessages('foo_bar') matched unexpected hits: %+v", underHits)
	}

	cPct := fx.eng.SearchContacts("100%", 20)
	if len(cPct.Users) != 1 || cPct.Users[0].UID != "30101" {
		t.Fatalf("SearchContacts('100%%') matched unexpected users: %+v", cPct.Users)
	}
	cUnder := fx.eng.SearchContacts("foo_bar", 20)
	if len(cUnder.Users) != 1 || cUnder.Users[0].UID != "30101" {
		t.Fatalf("SearchContacts('foo_bar') matched unexpected users: %+v", cUnder.Users)
	}
}

func TestBeijingDateRangeRejectsInvalidDates(t *testing.T) {
	if _, _, ok := beijingDateRange(2026, 2, 31); ok {
		t.Fatalf("expected 2026-02-31 to be rejected")
	}
	if _, _, ok := beijingDateRange(2026, 2, 29); ok {
		t.Fatalf("expected non-leap 2026-02-29 to be rejected")
	}
	if _, _, ok := beijingDateRange(2024, 2, 29); !ok {
		t.Fatalf("expected leap 2024-02-29 to be accepted")
	}
	if _, _, ok := beijingDateRange(2026, 4, 31); ok {
		t.Fatalf("expected 2026-04-31 to be rejected")
	}
	if _, _, ok := beijingDateRange(2026, 13, 1); ok {
		t.Fatalf("expected invalid month 13 to be rejected")
	}

	fx := buildFullSyntheticFixture(t)
	// Fixture has messages on 2026-03-02/03; invalid 2026-02-31 must NOT roll into March!
	win := fx.eng.GetMessageWindow(MessageWindowReq{ConvLID: "201", Year: 2026, Month: 2, Day: 31, Limit: 20})
	if win.Total != 0 || len(win.Items) != 0 {
		t.Fatalf("GetMessageWindow(2026-02-31) rolled into March: %+v", win)
	}
	hits := fx.eng.SearchMessages(GlobalSearchReq{Year: 2026, Month: 2, Day: 31, Limit: 20})
	if len(hits) != 0 {
		t.Fatalf("SearchMessages(2026-02-31) rolled into March: %+v", hits)
	}
}

func TestConvByKeyPrefersActiveOverExitedDuplicate(t *testing.T) {
	fx := buildFullSyntheticFixture(t)
	infoPath := filepath.Join(fx.profileDir, "Messages1", "Info.db")

	mustExecSQLite(t, infoPath, func(db *sql.DB) {
		// Duplicate (RID=90001, conversationtype=1): older exited row LID=999 must NOT overwrite active LID=201!
		// Also duplicate (RID=90055, conversationtype=1): sticky exited row LID=997 vs active non-sticky LID=998.
		if _, err := db.Exec(`INSERT INTO CONVERSATION
			(LID, RID, name, creater_id, modify_time, is_sticky, last_message_content, conversationtype, exited, hidden, extras, sort_time, member_bin) VALUES
			(999, 90001, '旧退出群副本', 10001, ?, 0, NULL, 1, 1, 0, NULL, ?, NULL),
			(997, 90055, '置顶已退出群', 10001, ?, 1, NULL, 1, 1, 0, NULL, ?, NULL),
			(998, 90055, '当前活跃群',   10001, ?, 0, NULL, 1, 0, 0, NULL, ?, NULL)
		`,
			bjtTS(2025, 1, 1, 0, 0, 0), bjtTS(2025, 1, 1, 0, 0, 0),
			bjtTS(2026, 3, 5, 0, 0, 0), bjtTS(2026, 3, 5, 0, 0, 0),
			bjtTS(2026, 3, 1, 0, 0, 0), bjtTS(2026, 3, 1, 0, 0, 0),
		); err != nil {
			t.Fatalf("insert duplicate conversations: %v", err)
		}
	})

	if _, err := fx.mgr.Refresh(context.Background()); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if err := fx.eng.Reload(context.Background()); err != nil {
		t.Fatalf("reload: %v", err)
	}

	st := fx.eng.snapshot()
	if ci := st.convByKey[convKey{rid: 90001, convType: 1}]; ci == nil || ci.lid != 201 {
		t.Fatalf("convByKey[{90001,1}] = %+v, want active LID=201", ci)
	}
	if ci := st.convByKey[convKey{rid: 90055, convType: 1}]; ci == nil || ci.lid != 998 {
		t.Fatalf("convByKey[{90055,1}] = %+v, want active LID=998 over exited LID=997", ci)
	}
}

func TestCancelledReloadPreservesExistingState(t *testing.T) {
	fx := buildFullSyntheticFixture(t)
	beforeCounts := fx.eng.Counts()
	beforeSelf := fx.eng.SelfUID()
	beforeConvs := fx.eng.ListConversations(ConvFilter{Tab: "all", Limit: 50})
	if beforeCounts.Conversations == 0 || beforeSelf == 0 {
		t.Fatalf("expected non-empty initial state: counts=%+v self=%d", beforeCounts, beforeSelf)
	}

	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := fx.eng.Reload(cancelCtx); err == nil {
		t.Fatalf("expected cancelled Reload to return error")
	}

	afterCounts := fx.eng.Counts()
	afterSelf := fx.eng.SelfUID()
	afterConvs := fx.eng.ListConversations(ConvFilter{Tab: "all", Limit: 50})
	if afterCounts != beforeCounts || afterSelf != beforeSelf || afterConvs.Total != beforeConvs.Total {
		t.Fatalf("cancelled Reload clobbered state: before=(%+v,%d,%d) after=(%+v,%d,%d)",
			beforeCounts, beforeSelf, beforeConvs.Total, afterCounts, afterSelf, afterConvs.Total)
	}
}

func TestEngineOpenRecoversFromStateError(t *testing.T) {
	root := t.TempDir()
	containerRoot := filepath.Join(root, "Container", "Data")
	if err := os.MkdirAll(containerRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	mgr := mirror.NewManager(mirror.Options{
		CustomRoot: containerRoot,
		CacheDir:   filepath.Join(root, "mirror_cache"),
		KeyStore:   crypto.NewKeyStoreWithPaths(filepath.Join(root, "keys.json")),
	})
	eng := New(Options{
		Manager:           mgr,
		InsightsCachePath: filepath.Join(root, "insights.json"),
		AvatarCacheDir:    filepath.Join(root, "avatar_cache"),
	})
	t.Cleanup(func() {
		_ = eng.Close()
		_ = mgr.Close()
	})

	// 1. Initial Open fails because no WeCom layout exists yet -> Manager enters StateError.
	if err := eng.Open(context.Background()); err == nil {
		t.Fatalf("expected initial Open on empty containerRoot to fail")
	}
	if st := mgr.Status().State; st != mirror.StateError {
		t.Fatalf("expected mirror state StateError, got %v", st)
	}

	// 2. Now populate a valid WeCom profile with Info.db and Session.db.
	profDir := filepath.Join(containerRoot, "Library", "Application Support", "com.tencent.wecom", "Profiles", "RECOVER01")
	mustExecSQLite(t, filepath.Join(profDir, "Messages1", "Session.db"), func(db *sql.DB) {
		_, err := db.Exec(`CREATE TABLE USER (RID INTEGER PRIMARY KEY, name TEXT); INSERT INTO USER VALUES (10001, '测试用户A'), (20001, '测试用户B');`)
		if err != nil {
			t.Fatal(err)
		}
	})
	mustExecSQLite(t, filepath.Join(profDir, "Messages1", "Info.db"), func(db *sql.DB) {
		_, err := db.Exec(`
			CREATE TABLE CONVERSATION (LID INTEGER PRIMARY KEY, RID INTEGER, name TEXT, conversationtype INTEGER, sort_time INTEGER);
			CREATE TABLE MESSAGE (LID INTEGER PRIMARY KEY, RID INTEGER, message_type INTEGER, conv_id INTEGER, seq INTEGER, sender_id INTEGER, content_type INTEGER, send_time INTEGER, content BLOB, flag INTEGER, extras BLOB, extracontent BLOB);
			INSERT INTO CONVERSATION VALUES (1, 20001, '测试用户B', 0, 1772500000);
			INSERT INTO MESSAGE VALUES (10, 10, 0, 20001, 1, 10001, 2, 1772500000, ?, 2, NULL, NULL);
		`, makeRichText(segText("恢复成功")))
		if err != nil {
			t.Fatal(err)
		}
	})

	// 3. Second Open MUST recover from StateError and load the newly available DBs!
	if err := eng.Open(context.Background()); err != nil {
		t.Fatalf("expected Engine.Open to recover from StateError, got err=%v", err)
	}
	if counts := eng.Counts(); counts.Conversations != 1 || counts.Messages != 1 {
		t.Fatalf("unexpected counts after recovery: %+v", counts)
	}
}

func TestGetMessageWindowAnchorBottomNullTimeAndScopedSender(t *testing.T) {
	fx := buildFullSyntheticFixture(t)
	infoPath := filepath.Join(fx.profileDir, "Messages1", "Info.db")
	sessPath := filepath.Join(fx.profileDir, "Messages1", "Session.db")

	// Add a NULL send_time message in group 201 and a binary appinfo favorite, plus >210 global users with surname "甲".
	binAppInfo := []byte{0x08, 0x01, 0xff, 0xfe, 0x00, 0x77}
	mustExecSQLite(t, infoPath, func(db *sql.DB) {
		if _, err := db.Exec(`INSERT INTO MESSAGE (LID, RID, message_type, conv_id, seq, sender_id, content_type, send_time, content, flag) VALUES
			(9300, 9300, 1, 90001, 0, 20001, 2, NULL, ?, 18)
		`, makeRichText(segText("空时间戳锚点消息"))); err != nil {
			t.Fatalf("insert null send_time msg: %v", err)
		}
		if _, err := db.Exec(`INSERT INTO MSG_APPINFO (lid, send_time, sender, appinfo) VALUES (103, ?, 20002, ?)`,
			bjtTS(2026, 3, 2, 10, 0, 0), binAppInfo,
		); err != nil {
			t.Fatalf("insert binary appinfo: %v", err)
		}
	})
	colPath := filepath.Join(fx.profileDir, "collection", "Collection.db")
	mustExecSQLite(t, colPath, func(db *sql.DB) {
		favData := joinPB(pbVarint(1, 10001), pbVarint(2, 90001), pbBytes(9, pbString(3, "二进制收藏")))
		if _, err := db.Exec(`INSERT INTO tb_favorite (local_id, conv_id, appinfo, fav_time, filter_type, size, data) VALUES (888, 90001, ?, ?, 1, 0, ?)`,
			binAppInfo, bjtTS(2026, 3, 4, 10, 0, 0), favData,
		); err != nil {
			t.Fatalf("insert binary appinfo favorite: %v", err)
		}
	})
	mustExecSQLite(t, sessPath, func(db *sql.DB) {
		tx, _ := db.Begin()
		st, _ := tx.Prepare(`INSERT INTO USER (RID, name) VALUES (?, ?)`)
		for i := 0; i < 250; i++ {
			_, _ = st.Exec(int64(40000+i), "林测试"+strconv.Itoa(i))
		}
		st.Close()
		_ = tx.Commit()
	})

	if _, err := fx.mgr.Refresh(context.Background()); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if err := fx.eng.Reload(context.Background()); err != nil {
		t.Fatalf("reload: %v", err)
	}

	// 1. Anchor near bottom (LID=109 is the last of 10 messages) with Limit=4 -> MUST return full 4-item window!
	botWin := fx.eng.GetMessageWindow(MessageWindowReq{ConvLID: "201", AnchorLID: "109", Limit: 4})
	if len(botWin.Items) != 4 || botWin.AnchorIndex != 3 || botWin.Items[botWin.AnchorIndex].LID != "109" {
		t.Fatalf("bottom anchor window should be full (len=4, anchor=3), got len=%d anchor=%d items=%+v",
			len(botWin.Items), botWin.AnchorIndex, botWin.Items)
	}

	// 2. Anchor on NULL send_time message LID=9300 -> must NOT error and must locate LID=9300!
	nullWin := fx.eng.GetMessageWindow(MessageWindowReq{ConvLID: "201", AnchorLID: "9300", Limit: 4})
	if nullWin.AnchorIndex < 0 || nullWin.Items[nullWin.AnchorIndex].LID != "9300" {
		t.Fatalf("NULL send_time anchor failed: anchor=%d items=%+v", nullWin.AnchorIndex, nullWin.Items)
	}

	// 3. Sender filter "林" inside group 201 must still find member 20001 even with 250 other global "林*" users!
	senderWin := fx.eng.GetMessageWindow(MessageWindowReq{ConvLID: "201", Sender: "林", Limit: 20})
	if senderWin.Total == 0 {
		t.Fatalf("group-scoped sender filter failed to find group member 20001 amid 250 global users")
	}

	// 4. Self profile (no DM with selfUID) counts messages as Sent, not Received!
	selfProf, err := fx.eng.GetUserProfile("10001")
	if err != nil {
		t.Fatalf("GetUserProfile(self): %v", err)
	}
	if selfProf.MessageStats.Total == 0 || selfProf.MessageStats.Sent != selfProf.MessageStats.Total || selfProf.MessageStats.Received != 0 {
		t.Fatalf("self profile stats mismatch: %+v", selfProf.MessageStats)
	}

	// 5. Binary appinfo favorite resolves TargetMsgLID=103 & TargetConvLID=201!
	favs := fx.eng.ListFavorites("", "")
	var binFav *FavoriteItem
	for i := range favs {
		if favs[i].LocalID == "888" {
			binFav = &favs[i]
			break
		}
	}
	if binFav == nil || binFav.TargetMsgLID != "103" || binFav.TargetConvLID != "201" {
		t.Fatalf("binary appinfo favorite lost jump target: %+v", binFav)
	}
}
