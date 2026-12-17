package protobuf

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"math"
	"strings"
	"testing"
)

// Test wire encoding helpers.
func appendVarint(dst []byte, v uint64) []byte {
	for v >= 0x80 {
		dst = append(dst, byte(v)|0x80)
		v >>= 7
	}
	return append(dst, byte(v))
}

func pbVarint(num int, v uint64) []byte {
	var b []byte
	b = appendVarint(b, uint64(num<<3|WireVarint))
	return appendVarint(b, v)
}

func pbFixed64(num int, v uint64) []byte {
	var b []byte
	b = appendVarint(b, uint64(num<<3|WireFixed64))
	var raw [8]byte
	binary.LittleEndian.PutUint64(raw[:], v)
	return append(b, raw[:]...)
}

func pbFloat64(num int, f float64) []byte {
	return pbFixed64(num, math.Float64bits(f))
}

func pbBytes(num int, data []byte) []byte {
	var b []byte
	b = appendVarint(b, uint64(num<<3|WireBytes))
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
	for _, seg := range segments {
		out = append(out, pbBytes(1, seg)...)
	}
	return out
}

func segText(s string) []byte {
	return joinPB(pbVarint(1, 0), pbBytes(2, pbString(1, s)))
}

func segEmoji(s string) []byte {
	return joinPB(pbVarint(1, 3), pbBytes(2, pbString(1, s)))
}

func segMention(uid uint64, name string) []byte {
	inner := pbVarint(1, uid)
	if name != "" {
		inner = append(inner, pbString(2, name)...)
	}
	return joinPB(pbVarint(1, 5), pbBytes(2, inner))
}

func TestWireDecoderAndUtils(t *testing.T) {
	blob := joinPB(
		pbVarint(1, 42),
		pbVarint(1, 99),
		pbString(2, "hello"),
		pbString(2, "world"),
		pbFloat64(3, 121.4737),
	)
	fields, err := ReadFields(blob)
	if err != nil {
		t.Fatalf("ReadFields failed: %v", err)
	}
	if len(fields) != 5 {
		t.Fatalf("expected 5 fields, got %d", len(fields))
	}

	m := FieldMap(blob)
	if v, ok := FirstVarint(m, 1); !ok || v != 42 {
		t.Fatalf("FirstVarint(1) = %d, %v", v, ok)
	}
	allV := AllVarints(m, 1)
	if len(allV) != 2 || allV[0] != 42 || allV[1] != 99 {
		t.Fatalf("AllVarints(1) = %v", allV)
	}
	if s := FirstString(m, 2); s != "hello" {
		t.Fatalf("FirstString(2) = %q", s)
	}
	allB := AllBytes(m, 2)
	if len(allB) != 2 || string(allB[1]) != "world" {
		t.Fatalf("AllBytes(2) mismatch")
	}
	if f64, ok := FirstFloat64(m, 3); !ok || math.Abs(f64-121.4737) > 1e-6 {
		t.Fatalf("FirstFloat64(3) = %f, %v", f64, ok)
	}
	if _, ok := FirstFixed64(m, 3); !ok {
		t.Fatalf("FirstFixed64(3) expected true")
	}

	// Malformed wire bytes should fail cleanly without panicking.
	if _, err := ReadFields([]byte{0xff, 0xff, 0xff}); err == nil {
		t.Fatalf("expected error on truncated varint")
	}
	if mBad := FieldMap([]byte{0x0a, 0x50, 0x01}); mBad != nil {
		t.Fatalf("expected nil FieldMap on truncated length-delimited payload")
	}

	// FormatTimestamp in BeijingTZ
	ts := int64(1700000000) // 2023-11-15 06:13:20 CST
	if got := FormatTimestamp(ts); got != "2023-11-15 06:13:20" {
		t.Fatalf("FormatTimestamp = %q", got)
	}
	if got := FormatTimestamp(100); got != "" {
		t.Fatalf("FormatTimestamp(100) should be empty, got %q", got)
	}

	// SanitizeFilename
	if got := SanitizeFilename(`  报表:2025/Q1*?<.xlsx. `); got != "报表_2025_Q1___.xlsx" {
		t.Fatalf("SanitizeFilename = %q", got)
	}
	if got := SanitizeFilename("..."); got != "会话" {
		t.Fatalf("SanitizeFilename fallback = %q", got)
	}
}

func TestDecodeRichTextAndMentions(t *testing.T) {
	users := map[int64]string{
		10001: "张三",
		10002: "李四",
	}
	payload := makeRichText(
		segMention(10001, ""),
		segText(" 你好 "),
		segEmoji("[呲牙]"),
		segText(" 请通知 "),
		segMention(0, ""),
		segText(" 和 "),
		segMention(10002, "李四"),
	)
	dec := DecodeMessage(MsgText, payload, users)
	if dec.Kind != "文本" {
		t.Fatalf("expected 文本, got %q", dec.Kind)
	}
	wantText := "@张三 你好 [呲牙] 请通知 @所有人 和 @李四"
	if dec.Text != wantText {
		t.Fatalf("text = %q, want %q", dec.Text, wantText)
	}
	if len(dec.Mentions) != 3 {
		t.Fatalf("expected 3 mentions, got %+v", dec.Mentions)
	}
	if dec.Mentions[0].UID != 10001 || dec.Mentions[0].Name != "张三" || dec.Mentions[0].IsAll {
		t.Fatalf("mention[0] = %+v", dec.Mentions[0])
	}
	if dec.Mentions[1].UID != 0 || !dec.Mentions[1].IsAll || dec.Mentions[1].Name != "所有人" {
		t.Fatalf("mention[1] = %+v", dec.Mentions[1])
	}

	// Plain-text ct=0 / ct=2 messages mentioning "撤回" MUST stay regular text (never misclassified as revoked).
	for _, ct := range []int{MsgTextLegacy, MsgText} {
		plain := DecodeMessage(ct, []byte("请问刚才那条消息为什么撤回了"), users)
		if plain.Kind != "文本" || plain.SystemEvent != nil || plain.Text != "请问刚才那条消息为什么撤回了" {
			t.Fatalf("ct=%d plain text mentioning 撤回 misclassified = %+v", ct, plain)
		}
	}
}

func TestDecodeMediaTypes(t *testing.T) {
	// ct=48 modern image
	aesKey := []byte("0123456789abcdef")
	imgPB := joinPB(
		pbString(1, "WN_ORIG_1"),
		pbString(2, "screenshot.png"),
		pbString(3, "/Users/test/Desktop/screenshot.png"),
		pbVarint(4, 245760),
		pbVarint(5, 1920),
		pbVarint(6, 1080),
		pbBytes(8, aesKey),
		pbString(10, "AABBCCDDEEFF00112233445566778899"),
		pbString(21, "WN_THUMB_1"),
		pbString(202, "/container/Cache/temp/uuid-full"),
		pbString(203, "/container/Cache/temp/uuid-thumb"),
	)
	img := DecodeMessage(MsgImage, imgPB, nil)
	if img.Kind != "图片" || img.Media == nil {
		t.Fatalf("ct=48 decode failed: %+v", img)
	}
	if img.Media.Width != 1920 || img.Media.Height != 1080 || img.Media.Size != 245760 {
		t.Fatalf("ct=48 dims/size = %+v", img.Media)
	}
	if img.Media.MD5 != "aabbccddeeff00112233445566778899" {
		t.Fatalf("ct=48 md5 = %q", img.Media.MD5)
	}
	if len(img.Media.LocalPaths) != 3 || img.Media.LocalPaths[0] != "/container/Cache/temp/uuid-full" {
		t.Fatalf("ct=48 localPaths = %v", img.Media.LocalPaths)
	}
	// Ensure AESKey is NEVER serialized to JSON
	rawJSON, _ := json.Marshal(img)
	if strings.Contains(string(rawJSON), "0123456789abcdef") || strings.Contains(string(rawJSON), "aesKey") {
		t.Fatalf("AESKey leaked into JSON: %s", rawJSON)
	}

	// ct=15 file
	filePB := joinPB(
		pbString(1, "WN_FILE_1"),
		pbString(2, "年度总结.docx"),
		pbVarint(4, 98304),
		pbString(10, "11223344556677889900aabbccddeeff"),
	)
	fileMsg := DecodeMessage(MsgFile, filePB, nil)
	if fileMsg.Kind != "文件" || fileMsg.Text != "年度总结.docx" || fileMsg.Media.Size != 98304 {
		t.Fatalf("ct=15 = %+v", fileMsg)
	}

	// ct=16 voice
	voicePB := joinPB(
		pbString(1, "WN_VOICE_1"),
		pbString(2, "2026_01_01_10_00_00_000.silk"),
		pbVarint(4, 12345),
		pbVarint(7, 14),
		pbString(10, "abcdef0123456789abcdef0123456789"),
	)
	voiceMsg := DecodeMessage(MsgVoice, voicePB, nil)
	if voiceMsg.Kind != "语音" || voiceMsg.Media.Duration != 14 || voiceMsg.Text != "14 秒" {
		t.Fatalf("ct=16 = %+v", voiceMsg)
	}

	// ct=17 video
	videoPB := joinPB(
		pbString(1, "/sender/path/demo.mp4"),
		pbString(2, "WN_VID_1"),
		pbVarint(3, 5242880),
		pbVarint(4, 65),
		pbVarint(5, 1280),
		pbVarint(6, 720),
		pbString(7, "WN_VID_THUMB"),
		pbString(9, "11111111111111111111111111111111"),
		pbString(18, "22222222222222222222222222222222"),
		pbString(20, "clip.mp4"),
		pbString(202, "/container/Cache/chat/video/202601/clip.mp4"),
	)
	videoMsg := DecodeMessage(MsgVideo, videoPB, nil)
	if videoMsg.Kind != "视频" || videoMsg.Media.Duration != 65 || videoMsg.Media.MD5 != "11111111111111111111111111111111" || videoMsg.Media.ThumbMD5 != "22222222222222222222222222222222" {
		t.Fatalf("ct=17 = %+v", videoMsg)
	}
	if videoMsg.Media.FileName != "clip.mp4" || videoMsg.Media.LocalPaths[0] != "/container/Cache/chat/video/202601/clip.mp4" {
		t.Fatalf("ct=17 paths/name = %+v", videoMsg.Media)
	}

	// ct=29 sticker
	stickerPB := joinPB(
		pbString(1, "WN_STK_1"),
		pbVarint(4, 42000),
		pbString(6, "33333333333333333333333333333333"),
		pbVarint(7, 240),
		pbVarint(8, 240),
		pbString(9, "自定义表情"),
		pbString(10, "preset_100"),
	)
	stk := DecodeMessage(MsgSticker, stickerPB, nil)
	if stk.Kind != "表情" || stk.Media.MD5 != "33333333333333333333333333333333" || stk.Media.PresetGroup != "preset_100" {
		t.Fatalf("ct=29 = %+v", stk)
	}

	// ct=221 WeDrive cloud file
	cloudPB := joinPB(
		pbString(1, "WP_CLOUD_1"),
		pbString(2, "项目方案.pdf"),
		pbVarint(4, 1048576),
		pbString(10, "44444444444444444444444444444444"),
		pbString(13, "space123_file456"),
	)
	cloud := DecodeMessage(MsgCloudFile, cloudPB, nil)
	if cloud.Kind != "文件" || cloud.Media.WeDriveKey != "space123_file456" || cloud.Media.FileName != "项目方案.pdf" {
		t.Fatalf("ct=221 = %+v", cloud)
	}
}

func TestDecodeRichCardsLocationsContactsAndComposites(t *testing.T) {
	users := map[int64]string{101: "张三", 102: "李四"}

	// ct=6 Location (IEEE-754 float64 fixed64)
	locPB := joinPB(
		pbFloat64(1, 116.397128),
		pbFloat64(2, 39.916527),
		pbString(3, "北京市东城区测试路1号"),
		pbString(4, "测试大楼"),
		pbFloat64(5, 16.0),
	)
	loc := DecodeMessage(MsgLocation, locPB, nil)
	if loc.Kind != "位置" || loc.Location == nil {
		t.Fatalf("ct=6 = %+v", loc)
	}
	if math.Abs(loc.Location.Longitude-116.397128) > 1e-6 || math.Abs(loc.Location.Latitude-39.916527) > 1e-6 || loc.Location.Zoom != 16.0 {
		t.Fatalf("ct=6 coords = %+v", loc.Location)
	}

	// ct=13 Link + WeDoc metadata (#137)
	weDocSub := joinPB(
		pbString(1, "scode_abc"),
		pbVarint(2, 101),
		pbString(4, "w3_DOCID_999"),
		pbString(6, "季度排期表"),
		pbString(17, "https://example.test/doc.png"),
	)
	linkPB := joinPB(
		pbString(1, "https://doc.example.test/sheet/123"),
		pbString(3, "季度排期表"),
		pbString(4, "表格"),
		pbBytes(137, weDocSub),
	)
	link := DecodeMessage(MsgLink, linkPB, nil)
	if link.Kind != "链接" || link.Card == nil || link.Card.CardKind != "wedoc" || link.Card.WeDocID != "w3_DOCID_999" {
		t.Fatalf("ct=13 = %+v", link)
	}

	// ct=35 Multi-article card
	art1 := joinPB(pbString(1, "头条新闻"), pbString(2, "摘要1"), pbString(3, "https://example.test/1"), pbString(4, "https://example.test/c1.jpg"))
	art2 := joinPB(pbString(1, "次条新闻"), pbString(2, "摘要2"), pbString(3, "https://example.test/2"), pbString(4, "https://example.test/c2.jpg"))
	artMsg := DecodeMessage(MsgCardList, joinPB(pbBytes(1, art1), pbBytes(1, art2)), nil)
	if artMsg.Card == nil || artMsg.Card.CardKind != "article" || len(artMsg.Card.Articles) != 2 || artMsg.Card.Articles[1].Title != "次条新闻" {
		t.Fatalf("ct=35 = %+v", artMsg)
	}

	// ct=38 OA card
	oaPB := joinPB(pbString(1, "审批通知"), pbString(2, "请尽快审核"), pbString(3, "https://oa.example.test/1"), pbString(4, "立即办理"))
	oa := DecodeMessage(MsgCardRich, oaPB, nil)
	if oa.Kind != "应用卡片" || oa.Card.CardKind != "oa" || oa.Card.ActionText != "立即办理" {
		t.Fatalf("ct=38 = %+v", oa)
	}

	// ct=40 Call
	callPB := joinPB(pbVarint(1, 2), pbVarint(2, 3), pbString(3, "已取消"), pbVarint(4, 0), pbString(5, "room_key_1"), pbVarint(21, 101), pbVarint(21, 102))
	call := DecodeMessage(MsgCall, callPB, nil)
	if call.Kind != "通话记录" || call.Card.CardKind != "call" || len(call.Card.CallParticipants) != 2 {
		t.Fatalf("ct=40 = %+v", call)
	}

	// ct=41 Contact business card
	ccPB := joinPB(pbVarint(1, 20001), pbString(2, "https://example.test/avatar.jpg"), pbString(3, "王五"), pbString(4, "测试科技公司"), pbString(5, "高级工程师"), pbVarint(6, 999001))
	cc := DecodeMessage(MsgContactCard, ccPB, nil)
	if cc.Kind != "名片" || cc.ContactCard == nil || cc.ContactCard.Name != "王五" || cc.ContactCard.CorpID != 999001 || cc.ContactCard.Job != "高级工程师" {
		t.Fatalf("ct=41 = %+v", cc)
	}

	// ct=78 MiniProgram card
	mpSub := joinPB(
		pbString(1, "gh_123456@app"),
		pbString(2, "wxabcdef123456"),
		pbString(3, "pages/index/index"),
		pbString(7, "报销审批单"),
		pbString(10, "企业报销小程序"),
		pbString(12, "WN_MP_COVER"),
		pbString(14, "55555555555555555555555555555555"),
		pbVarint(21, 500),
		pbVarint(22, 400),
	)
	mpPB := joinPB(pbString(1, "https://mp.example.test"), pbString(2, "https://mp.example.test/cover.png"), pbBytes(107, mpSub))
	mp := DecodeMessage(MsgMiniProgram, mpPB, nil)
	if mp.Kind != "小程序" || mp.Card.CardKind != "miniprogram" || mp.Card.AppID != "wxabcdef123456" || mp.Media == nil || mp.Media.MD5 != "55555555555555555555555555555555" {
		t.Fatalf("ct=78 = %+v", mp)
	}

	// ct=520 & ct=565 WeDrive notifications
	wdPB := joinPB(pbVarint(1, 7), pbString(2, "space_01"), pbString(4, "上传了 2 个文件"), pbString(5, "数据报表.xlsx"), pbString(6, "张三"), pbString(7, "https://cdn.test/icon.png"), pbString(8, "file_09"), pbString(14, "wedrive://open?id=file_09"))
	wd := DecodeMessage(MsgWeDriveCard, wdPB, nil)
	if wd.Kind != "微盘通知" || wd.Card.CardKind != "wedrive" || wd.Card.WeDriveLink != "wedrive://open?id=file_09" {
		t.Fatalf("ct=565 = %+v", wd)
	}
	wdLegacy := DecodeMessage(MsgWeDriveCardLegacy, wdPB, nil)
	if wdLegacy.Kind != "微盘通知" || wdLegacy.Card.CardKind != "wedrive" {
		t.Fatalf("ct=520 = %+v", wdLegacy)
	}

	// ct=570 Group Announcement (JSON fallback & rich blocks)
	annJSON := joinPB(pbString(2, `{"text":"本周五下午三点召开项目评审会","attribs":""}`), pbVarint(3, 1700000100), pbVarint(4, 101))
	ann := DecodeMessage(MsgAnnouncement, annJSON, nil)
	if ann.Kind != "群公告" || ann.Text != "本周五下午三点召开项目评审会" || ann.Card.CardKind != "announcement" || ann.Card.CreatorUID != 101 {
		t.Fatalf("ct=570 = %+v", ann)
	}

	// ct=4 Merged Forward with nested text + image + file + link + voice + video
	fwdItem1 := joinPB(pbVarint(1, 101), pbVarint(2, 1700000000), pbVarint(5, MsgText), pbString(11, "张三"), pbBytes(101, makeRichText(segText("请查收附件"))))
	fwdItem2 := joinPB(pbVarint(1, 102), pbVarint(2, 1700000010), pbVarint(5, MsgImage), pbBytes(103, joinPB(pbString(2, "pic.jpg"), pbString(10, "66666666666666666666666666666666"))))
	fwdItem3 := joinPB(pbVarint(1, 102), pbVarint(2, 1700000020), pbVarint(5, MsgFile), pbBytes(102, joinPB(pbString(2, "合同.pdf"), pbVarint(4, 4096))))
	fwdItem4 := joinPB(pbVarint(1, 101), pbVarint(2, 1700000030), pbVarint(5, MsgLink), pbBytes(105, joinPB(pbString(1, "https://example.test"), pbString(3, "参考链接"))))
	fwdItem5 := joinPB(pbVarint(1, 101), pbVarint(2, 1700000040), pbVarint(5, MsgVoice), pbBytes(107, joinPB(pbVarint(7, 8))))
	fwdItem6 := joinPB(pbVarint(1, 102), pbVarint(2, 1700000050), pbVarint(5, MsgVideo), pbBytes(108, joinPB(pbVarint(4, 22), pbString(20, "v.mp4"))))
	fwdPB := joinPB(pbString(2, "张三和李四的聊天记录"), pbBytes(1, fwdItem1), pbBytes(1, fwdItem2), pbBytes(1, fwdItem3), pbBytes(1, fwdItem4), pbBytes(1, fwdItem5), pbBytes(1, fwdItem6))
	fwd := DecodeMessage(MsgMergedForward, fwdPB, users)
	if fwd.Kind != "合并转发" || fwd.Forward == nil || fwd.Forward.Title != "张三和李四的聊天记录" || len(fwd.Forward.Items) != 6 {
		t.Fatalf("ct=4 = %+v", fwd)
	}
	if fwd.Forward.Items[0].Message.Text != "请查收附件" || fwd.Forward.Items[1].SenderName != "李四" || fwd.Forward.Items[1].Message.Media.MD5 != "66666666666666666666666666666666" {
		t.Fatalf("ct=4 items[0..1] = %+v", fwd.Forward.Items[:2])
	}
	if fwd.Forward.Items[2].Message.Kind != "文件" || fwd.Forward.Items[3].Message.Kind != "链接" || fwd.Forward.Items[4].Message.Kind != "语音" || fwd.Forward.Items[5].Message.Kind != "视频" {
		t.Fatalf("ct=4 items[2..5] kinds mismatch")
	}

	// ct=123 Mixed Graphic + Text
	mix1 := joinPB(pbVarint(5, MsgText), pbBytes(101, makeRichText(segMention(101, ""), segText(" 看下图"))))
	mix2 := joinPB(pbVarint(5, MsgImage), pbBytes(103, joinPB(pbString(2, "chart.png"), pbVarint(5, 800), pbVarint(6, 600), pbString(10, "77777777777777777777777777777777"))))
	mix3 := joinPB(pbVarint(5, MsgText), pbBytes(101, makeRichText(segText("以上就是最新数据"))))
	mix := DecodeMessage(MsgGraphicMixed, joinPB(pbBytes(1, mix1), pbBytes(1, mix2), pbBytes(1, mix3)), users)
	if mix.Kind != "图文" || len(mix.MixedItems) != 3 {
		t.Fatalf("ct=123 = %+v", mix)
	}
	if mix.MixedItems[0].Type != "text" || mix.MixedItems[1].Type != "image" || mix.MixedItems[2].Type != "text" {
		t.Fatalf("ct=123 types = %+v", mix.MixedItems)
	}
	if len(mix.Mentions) != 1 || mix.Mentions[0].Name != "张三" || mix.MixedItems[1].Media.MD5 != "77777777777777777777777777777777" {
		t.Fatalf("ct=123 mentions/media = %+v", mix)
	}
}

func TestDecodeSystemEvents1001To1055(t *testing.T) {
	users := map[int64]string{
		10001: "张三",
		10002: "李四",
		10003: "王五",
		10004: "赵六",
	}

	// ct=1001 Group renamed
	ev1001 := DecodeMessage(MsgSystemGroupRenamed, []byte("研发核心群"), users)
	if ev1001.SystemEvent.EventType != "group_renamed" || RenderSystemEvent(ev1001.SystemEvent, 10001, users) != "张三修改群名为“研发核心群”" {
		t.Fatalf("ct=1001 = %+v", ev1001)
	}

	// ct=1002 Member joined -> rendered with inviter actor
	ev1002 := DecodeMessage(MsgSystemMemberJoined, []byte("10002;10003"), users)
	if ev1002.SystemEvent.EventType != "member_joined" || len(ev1002.SystemEvent.TargetUIDs) != 2 {
		t.Fatalf("ct=1002 = %+v", ev1002)
	}
	if rendered := RenderSystemEvent(ev1002.SystemEvent, 10001, users); rendered != "张三邀请了李四、王五加入群聊" {
		t.Fatalf("ct=1002 rendered = %q", rendered)
	}

	// ct=1005 Dismissed
	ev1005 := DecodeMessage(MsgSystemDismissed, nil, users)
	if ev1005.SystemEvent.EventType != "group_dismissed" || ev1005.Text != "群聊已解散" {
		t.Fatalf("ct=1005 = %+v", ev1005)
	}

	// ct=1011 Revoked
	ev1011 := DecodeMessage(MsgSystemNotice, []byte("该消息已被撤回"), users)
	if ev1011.Kind != "已撤回" || ev1011.SystemEvent.EventType != "revoked" {
		t.Fatalf("ct=1011 = %+v", ev1011)
	}
	if rendered := RenderSystemEvent(ev1011.SystemEvent, 10002, users); rendered != "李四撤回了一条消息" {
		t.Fatalf("ct=1011 rendered with actor = %q", rendered)
	}
	if rendered := RenderSystemEvent(ev1011.SystemEvent, 0, users); rendered != "该消息已被撤回" {
		t.Fatalf("ct=1011 rendered without actor = %q", rendered)
	}

	// ct=1018 Video call ended
	ev1018 := DecodeMessage(MsgSystemCallEnded, joinPB(pbVarint(1, 3), pbVarint(2, 5), pbString(3, "视频通话已退出，通话时长45:15"), pbString(5, "call-uuid-1")), users)
	if ev1018.Kind != "通话记录" || ev1018.Text != "视频通话已退出，通话时长45:15" {
		t.Fatalf("ct=1018 = %+v", ev1018)
	}

	// ct=1022 Role changed (single and multi-entry)
	ev1022 := DecodeMessage(MsgSystemRoleChanged, pbBytes(1, joinPB(pbVarint(1, 10002), pbString(2, "已经成为新的群主"))), users)
	if ev1022.SystemEvent.EventType != "role_changed" || ev1022.Text != "李四已经成为新的群主" {
		t.Fatalf("ct=1022 = %+v", ev1022)
	}
	if rendered := RenderSystemEvent(ev1022.SystemEvent, 0, users); rendered != "李四已经成为新的群主" {
		t.Fatalf("ct=1022 single rendered = %q", rendered)
	}
	multiRolePayload := joinPB(
		pbBytes(1, joinPB(pbVarint(1, 10001), pbString(2, "已经成为新的群主"))),
		pbBytes(1, joinPB(pbVarint(1, 10002), pbString(2, "已成为群管理员"))),
		pbBytes(1, joinPB(pbVarint(1, 10003), pbString(2, "已成为群管理员"))),
	)
	ev1022Multi := DecodeMessage(MsgSystemRoleChanged, multiRolePayload, users)
	wantMultiRole := "张三已经成为新的群主\n李四已成为群管理员\n王五已成为群管理员"
	if ev1022Multi.Text != wantMultiRole {
		t.Fatalf("ct=1022 multi decoded = %q, want %q", ev1022Multi.Text, wantMultiRole)
	}
	if rendered := RenderSystemEvent(ev1022Multi.SystemEvent, 0, users); rendered != wantMultiRole {
		t.Fatalf("ct=1022 multi rendered = %q, want %q", rendered, wantMultiRole)
	}

	// ct=1023 Member left
	ev1023 := DecodeMessage(MsgSystemMemberLeft, pbVarint(1, 10003), users)
	if ev1023.SystemEvent.EventType != "member_left" || ev1023.Text != "王五退出了群聊" {
		t.Fatalf("ct=1023 = %+v", ev1023)
	}

	// ct=1043 Invite confirm
	ev1043 := DecodeMessage(MsgSystemInviteAction, joinPB(pbVarint(1, 10001), pbVarint(2, 10002), pbVarint(2, 10003), pbVarint(3, 1)), users)
	if ev1043.SystemEvent.EventType != "invite_confirm" || ev1043.Text != "张三邀请了李四、王五加入群聊" {
		t.Fatalf("ct=1043 = %+v", ev1043)
	}

	// ct=1051 Batch member event
	ev1051 := DecodeMessage(MsgSystemBatchMember, joinPB(pbVarint(1, 28), pbVarint(2, 10001), pbVarint(3, 10004)), users)
	if ev1051.SystemEvent.EventType != "batch_member" || ev1051.SystemEvent.SubType != 28 || ev1051.SystemEvent.ActorUID != 10001 {
		t.Fatalf("ct=1051 = %+v", ev1051)
	}

	// ct=1052 Pinned message
	ev1052 := DecodeMessage(MsgSystemMsgPinned, []byte("置顶了一条消息"), users)
	if rendered := RenderSystemEvent(ev1052.SystemEvent, 10004, users); rendered != "赵六置顶了一条消息" {
		t.Fatalf("ct=1052 rendered = %q", rendered)
	}

	// ct=1054 Local error
	ev1054 := DecodeMessage(MsgSystemLocalError, pbString(2, "发送消息内容超长，请分条发送"), users)
	if ev1054.Text != "发送消息内容超长，请分条发送" {
		t.Fatalf("ct=1054 = %+v", ev1054)
	}

	// ct=1055 Unpinned message
	ev1055 := DecodeMessage(MsgSystemMsgUnpinned, []byte("取消了消息置顶"), users)
	if rendered := RenderSystemEvent(ev1055.SystemEvent, 10004, users); rendered != "赵六取消了消息置顶" {
		t.Fatalf("ct=1055 rendered = %q", rendered)
	}
}

func TestDecodeMemberBin(t *testing.T) {
	m1 := joinPB(pbVarint(1, 10001), pbVarint(2, 1700000100), pbVarint(3, 0), pbBytes(4, pbString(1, "群昵称A")))
	m2 := joinPB(pbVarint(1, 10002), pbVarint(2, 1700000200), pbVarint(3, 10001))

	var stream []byte
	for _, entry := range [][]byte{m1, m2} {
		stream = append(stream, 0x02)
		stream = appendVarint(stream, uint64(len(entry)))
		stream = append(stream, entry...)
	}

	members := DecodeMemberBin(stream)
	if len(members) != 2 {
		t.Fatalf("expected 2 members, got %d", len(members))
	}
	if members[0].UID != 10001 || members[0].JoinTime != 1700000100 || members[0].Nickname != "群昵称A" {
		t.Fatalf("member[0] = %+v", members[0])
	}
	if members[1].UID != 10002 || members[1].InviterUID != 10001 {
		t.Fatalf("member[1] = %+v", members[1])
	}

	// Truncated stream should decode valid prefix safely without panic
	truncated := append(stream, 0x02, 0x20, 0x01)
	if got := DecodeMemberBin(truncated); len(got) != 2 {
		t.Fatalf("truncated stream decoded %d members, want 2", len(got))
	}
}

func TestDecodeConvExtras(t *testing.T) {
	uiPB := joinPB(
		pbBytes(1, pbString(1, "待发送草稿内容")),
		pbString(22, "APPINFO_AT_ME_1"),
		pbString(22, "APPINFO_AT_ME_2"),
	)
	annRich := joinPB(
		pbBytes(1, pbString(2, "第一条群公告")),
		pbVarint(3, 1700001111),
		pbVarint(4, 10001),
	)
	weDoc := joinPB(
		pbString(1, "thread_42"),
		pbVarint(2, 50),
		pbString(3, "w3_TEST_DOC"),
		pbString(4, "https://doc.example.test/1"),
		pbString(5, "架构评审文档"),
		pbVarint(6, 10001),
		pbVarint(8, 1700002222),
	)
	pin1 := joinPB(pbVarint(1, 10002), pbVarint(2, 1700003333), pbString(3, "PIN_APPINFO_ABC"))
	ext102 := joinPB(
		pbString(1, "https://icon.example.test/app.png"),
		pbString(14, "https://home.example.test/app"),
		pbBytes(7, pbVarint(1, 10001)),
		pbBytes(7, pbVarint(1, 10002)),
		pbBytes(23, pbBytes(2, annRich)),
		pbBytes(25, weDoc),
		pbBytes(35, pin1),
	)
	convExtrasPB := joinPB(
		pbVarint(1, 1867004),
		pbVarint(2, 0x101),
		pbString(3, "m9HP_z2vQjSxdith"),
		pbVarint(4, 1700009999),
		pbBytes(101, uiPB),
		pbBytes(102, ext102),
	)

	ce := DecodeConvExtras(convExtrasPB)
	if ce.LastReadRID != 1867004 || !ce.IsMuted || ce.MuteMask != 0x101 || ce.RoomKey != "m9HP_z2vQjSxdith" {
		t.Fatalf("basic conv extras = %+v", ce)
	}
	if ce.Draft != "待发送草稿内容" || len(ce.MentionAppInfos) != 2 {
		t.Fatalf("draft/mentions = %+v", ce)
	}
	if ce.AppIconURL != "https://icon.example.test/app.png" || len(ce.AdminUIDs) != 2 {
		t.Fatalf("app/admins = %+v", ce)
	}
	if ce.Announcement == nil || ce.Announcement.Text != "第一条群公告" || ce.Announcement.PublisherUID != 10001 {
		t.Fatalf("announcement = %+v", ce.Announcement)
	}
	if ce.WeDocThread == nil || ce.WeDocThread.DocID != "w3_TEST_DOC" || ce.WeDocThread.Title != "架构评审文档" {
		t.Fatalf("wedoc thread = %+v", ce.WeDocThread)
	}
	if len(ce.PinnedMessages) != 1 || ce.PinnedMessages[0].AppInfo != "PIN_APPINFO_ABC" {
		t.Fatalf("pinned = %+v", ce.PinnedMessages)
	}
}

func TestDecodeMessageExtrasExtraContentAndFlags(t *testing.T) {
	// MessageExtras: read/unread UIDs + voice transcript
	extrasPB := joinPB(
		pbVarint(2, 10001),
		pbVarint(2, 10002),
		pbVarint(3, 10002),
		pbString(4, "张三"),
		pbVarint(5, 10003),
		pbBytes(20, joinPB(pbString(1, "WWIM_TASK_1"), pbVarint(2, 1700000500), pbString(7, "明天上午十点开会确认需求"))),
	)
	me := DecodeMessageExtras(extrasPB)
	if len(me.ReadUIDs) != 2 || len(me.UnreadUIDs) != 1 || me.UnreadUIDs[0] != 10003 || me.SenderName != "张三" {
		t.Fatalf("MessageExtras = %+v", me)
	}
	if me.VoiceTranscript != "明天上午十点开会确认需求" {
		t.Fatalf("VoiceTranscript = %q", me.VoiceTranscript)
	}

	// MessageExtraContent: quote (#1002), schedule (#1001), ms (#1012), wedoc (#1034), actor (#3017), AI markdown (#10018)
	origMsg := joinPB(
		pbVarint(1, 10001),
		pbVarint(2, 1700000000),
		pbVarint(5, MsgText),
		pbString(11, "张三"),
		pbBytes(101, makeRichText(segText("原始消息内容"))),
	)
	quotePB := joinPB(pbBytes(1, origMsg), pbString(2, "CAIQ_QUOTED_APPINFO=="))
	weDocPreview := joinPB(
		pbString(1, "https://doc.example.test/p/1"),
		pbBytes(2, joinPB(pbVarint(1, 10001), pbVarint(2, 888), pbString(4, "w3_PREVIEW_1"), pbString(6, "产品规划"), pbString(8, "https://doc.example.test/thumb.png"))),
	)
	actorJSON := `{"user":{"avatar":"https://example.test/a.png","name":"李四","vid":"10002","corp_name":"测试集团"},"type":8,"summary":"发表了评论"}`
	extraContentPB := joinPB(
		pbBytes(1001, pbVarint(1, 1700088888)),
		pbBytes(1002, quotePB),
		pbBytes(1012, pbVarint(23, 1700000000456)),
		pbBytes(1034, weDocPreview),
		pbString(3017, actorJSON),
		pbBytes(10018, pbString(2, "## AI 总结\n- 第一项")),
	)

	ec := DecodeMessageExtraContent(extraContentPB)
	if ec.Quote == nil || ec.Quote.SenderName != "张三" || ec.Quote.PreviewText != "原始消息内容" || ec.Quote.QuotedAppInfo != "CAIQ_QUOTED_APPINFO==" {
		t.Fatalf("Quote = %+v", ec.Quote)
	}
	if ec.ScheduleTime != 1700088888 || ec.SendTimeMs != 1700000000456 {
		t.Fatalf("Schedule/Ms = %d / %d", ec.ScheduleTime, ec.SendTimeMs)
	}
	if ec.WeDocPreview == nil || ec.WeDocPreview.DocID != "w3_PREVIEW_1" || ec.WeDocPreview.Title != "产品规划" {
		t.Fatalf("WeDocPreview = %+v", ec.WeDocPreview)
	}
	if ec.WeDocActor == nil || ec.WeDocActor.Name != "李四" || ec.WeDocActor.VID != "10002" || ec.WeDocActor.Summary != "发表了评论" {
		t.Fatalf("WeDocActor = %+v", ec.WeDocActor)
	}
	if ec.AIMarkdown != "## AI 总结\n- 第一项" {
		t.Fatalf("AIMarkdown = %q", ec.AIMarkdown)
	}

	// MessageFlag helpers
	flag := FlagMentionMe | FlagIncoming | FlagReply | FlagAnnouncement
	if !HasMentionMe(flag) || !IsIncoming(flag) || !IsReply(flag) || !IsAnnouncement(flag) || IsRevoked(flag) || IsScheduled(flag) {
		t.Fatalf("MessageFlag checks failed for %#x", flag)
	}
	if !IsRevoked(FlagRevoked) || !IsScheduled(FlagScheduled) {
		t.Fatalf("IsRevoked/IsScheduled failed")
	}
}

func TestDecodeUserExtrasAndFeatureDBs(t *testing.T) {
	// USER.extras
	cf1 := joinPB(pbString(1, "办公地点"), pbString(2, "A座12层"), pbString(3, "ext_1"), pbVarint(4, 1))
	ws := joinPB(pbVarint(1, 1000), pbString(2, "专注编码中"), pbVarint(4, 1700004444), pbString(5, "ws_1"))
	d1 := joinPB(pbVarint(1, 10), pbVarint(2, 0), pbString(3, "测试集团"))
	d2 := joinPB(pbVarint(1, 20), pbVarint(2, 10), pbString(3, "研发部"))
	userExtrasPB := joinPB(
		pbBytes(7, pbBytes(1, cf1)),
		pbBytes(21, ws),
		pbString(35, "核心后端同学"),
		pbVarint(1002, 999888777),
		pbBytes(1003, pbBytes(2, joinPB(pbBytes(1, d1), pbBytes(1, d2)))),
	)
	ue := DecodeUserExtras(userExtrasPB)
	if len(ue.CustomFields) != 1 || ue.CustomFields[0].Label != "办公地点" || ue.CustomFields[0].Value != "A座12层" {
		t.Fatalf("CustomFields = %+v", ue.CustomFields)
	}
	if ue.WorkStatus == nil || ue.WorkStatus.Text != "专注编码中" || ue.WorkStatus.IconID != 1000 {
		t.Fatalf("WorkStatus = %+v", ue.WorkStatus)
	}
	if ue.Remark != "核心后端同学" || ue.SaasVID != 999888777 || len(ue.DeptChain) != 2 || ue.DeptChain[1].Name != "研发部" {
		t.Fatalf("UserExtras = %+v", ue)
	}

	// Collection.db tb_favorite.data
	embMsg := joinPB(
		pbVarint(1, 500),
		pbVarint(6, 10001),
		pbVarint(7, MsgText),
		pbVarint(8, 1700005000),
		pbBytes(10, makeRichText(segText("收藏的重要笔记"))),
		pbString(13, "FAV_APPINFO_999"),
	)
	summary := joinPB(
		pbBytes(1, joinPB(pbVarint(1, 10001), pbString(2, "张三"))),
		pbBytes(2, joinPB(pbVarint(1, 80001), pbString(2, "研发群"))),
		pbString(3, "收藏的重要笔记"),
	)
	favPB := joinPB(
		pbVarint(1, 10001),
		pbVarint(2, 80001),
		pbVarint(3, 1700006000),
		pbVarint(5, 1),
		pbBytes(6, pbBytes(1, embMsg)),
		pbVarint(7, 5001),
		pbVarint(8, 1),
		pbBytes(9, summary),
	)
	fav := DecodeFavoriteBlob(favPB)
	if fav.AppInfo != "FAV_APPINFO_999" || fav.SenderName != "张三" || fav.ConvName != "研发群" || fav.EmbeddedMsg == nil || fav.EmbeddedMsg.Text != "收藏的重要笔记" {
		t.Fatalf("DecodedFavorite = %+v", fav)
	}
}

func TestDecodeRemainingContentTypesAndEdgeCases(t *testing.T) {
	users := map[int64]string{10001: "张三", 10002: "李四"}

	// ct=7 local image & ct=8 local file/image
	m7 := DecodeMessage(MsgLocalImage, joinPB(pbString(2, "local.png"), pbString(3, "/container/local.png"), pbVarint(4, 1024), pbVarint(5, 100), pbVarint(6, 200)), nil)
	if m7.Kind != "图片" || m7.Media.Width != 100 || len(m7.Media.LocalPaths) != 1 {
		t.Fatalf("ct=7 = %+v", m7)
	}
	m8File := DecodeMessage(MsgLocalFile, joinPB(pbString(2, "doc.pdf"), pbString(3, "/container/doc.pdf"), pbVarint(4, 2048)), nil)
	if m8File.Kind != "文件" || m8File.Media.Size != 2048 {
		t.Fatalf("ct=8 file = %+v", m8File)
	}
	m8Img := DecodeMessage(MsgLocalFile, joinPB(pbString(2, "shot.jpg"), pbString(3, "/container/shot.jpg"), pbVarint(4, 512)), nil)
	if m8Img.Kind != "图片" {
		t.Fatalf("ct=8 img = %+v", m8Img)
	}

	// ct=14 legacy image
	m14 := DecodeMessage(MsgImageLegacy, joinPB(pbString(1, "OLD_IMG"), pbString(10, "ABCDEF0123456789ABCDEF0123456789"), pbString(202, "/container/old.png")), nil)
	if m14.Kind != "图片" || m14.Media.MD5 != "abcdef0123456789abcdef0123456789" {
		t.Fatalf("ct=14 = %+v", m14)
	}

	// ct=101 external image & ct=102 external file
	m101 := DecodeMessage(MsgExternalImage, joinPB(pbString(3, "https://imunion.example.test/full"), pbString(26, "https://imunion.example.test/thumb"), pbVarint(4, 9000), pbVarint(5, 640), pbVarint(6, 480)), nil)
	if m101.Kind != "图片" || m101.Media.ExternalURL == "" || m101.Media.ThumbURL == "" {
		t.Fatalf("ct=101 = %+v", m101)
	}
	m102 := DecodeMessage(MsgExternalFile, joinPB(pbString(2, "外部文件.zip"), pbString(3, "https://imunion.example.test/f.zip"), pbVarint(4, 4096), pbString(25, "v1_param")), nil)
	if m102.Kind != "文件" || m102.Media.FileID != "v1_param" {
		t.Fatalf("ct=102 = %+v", m102)
	}

	// ct=120 WeDoc @mention & ct=526 WeDoc permission change
	m120 := DecodeMessage(MsgWeDocMention, joinPB(pbVarint(1, 10001), pbString(2, "https://doc.example.test/d1"), pbString(3, "文档提及"), pbString(4, "在【周报】中@了你")), users)
	if m120.Kind != "文档通知" || m120.Card.CardKind != "wedoc" || m120.Card.CreatorUID != 10001 {
		t.Fatalf("ct=120 = %+v", m120)
	}
	m526 := DecodeMessage(MsgWeDocPermChange, joinPB(pbString(1, "将你的权限设置为 可编辑"), pbString(2, "周报"), pbString(3, "张三"), pbString(4, "https://doc.example.test/d2"), pbVarint(6, 10001)), nil)
	if m526.Kind != "文档通知" || m526.Card.CardKind != "wedoc" || m526.Card.Title != "周报" {
		t.Fatalf("ct=526 = %+v", m526)
	}

	// ct=502 security notice & ct=503 telephony service call & ct=573 dynamic template card
	m502 := DecodeMessage(MsgSecurityNotice, joinPB(pbVarint(1, 1011), pbString(2, "账号安全提醒"), pbString(3, "查看详情"), pbVarint(4, 10001)), nil)
	if m502.Kind != "系统消息" || m502.SystemEvent.EventType != "security_notice" {
		t.Fatalf("ct=502 = %+v", m502)
	}
	m503 := DecodeMessage(MsgServiceCall, joinPB(pbVarint(1, 4), pbBytes(2, joinPB(pbBytes(1, pbString(2, "sess_9")), pbVarint(2, 10002), pbVarint(3, 1), pbVarint(4, 10001))), pbVarint(3, 1700000900)), nil)
	if m503.Kind != "通话记录" || m503.Card.CardKind != "call" || len(m503.Card.CallParticipants) != 2 {
		t.Fatalf("ct=503 = %+v", m503)
	}
	m573 := DecodeMessage(MsgDynamicCard, joinPB(pbString(1, "续期提醒"), pbString(2, `{"desc":"证书将于7天后到期"}`), pbString(4, "https://cdn.example.test/tpl.bin8")), nil)
	if m573.Kind != "应用卡片" || m573.Card.CardKind != "dynamic" || m573.Card.Desc != "证书将于7天后到期" {
		t.Fatalf("ct=573 = %+v", m573)
	}

	// ct=1003, ct=1004, ct=1006, non-revoke ct=1011
	if m1003 := DecodeMessage(MsgSystemSingleMember, []byte("10001"), users); m1003.SystemEvent.EventType != "single_member" || m1003.Text != "张三" {
		t.Fatalf("ct=1003 = %+v", m1003)
	}
	if m1004 := DecodeMessage(MsgSystemMemberList, []byte("10001;10002"), users); m1004.SystemEvent.EventType != "member_list" || m1004.Text != "张三、李四" {
		t.Fatalf("ct=1004 = %+v", m1004)
	}
	if m1006 := DecodeMessage(MsgSystemGroupCreated, []byte("10001;10002"), users); m1006.SystemEvent.EventType != "group_created" || len(m1006.SystemEvent.TargetUIDs) != 2 {
		t.Fatalf("ct=1006 = %+v", m1006)
	}
	if m1011Tip := DecodeMessage(MsgSystemNotice, []byte("你已开启消息免打扰"), users); m1011Tip.Kind != "系统消息" || m1011Tip.SystemEvent.EventType != "notice" {
		t.Fatalf("ct=1011 tip = %+v", m1011Tip)
	}

	// Deep merged forward recursion depth guard
	nested := makeRichText(segText("leaf"))
	for i := 0; i < 8; i++ {
		ct := MsgMergedForward
		if i == 0 {
			ct = MsgText
		}
		nested = pbBytes(1, joinPB(pbVarint(5, uint64(ct)), pbBytes(101, nested)))
	}
	deep := DecodeMessage(MsgMergedForward, nested, nil)
	if deep.Kind != "合并转发" || deep.Forward == nil {
		t.Fatalf("deep forward failed")
	}

	// InviteChain (#1031) & legacy announcement (#102.#23.#1) & MessageSnapshot
	invEC := DecodeMessageExtraContent(pbBytes(1031, joinPB(pbBytes(1, joinPB(pbString(1, "rk_1"), pbVarint(2, 1700000100), pbVarint(3, 10001))), pbVarint(3, 10002))))
	if invEC.InviteChain == nil || invEC.InviteChain.ActorUID != 10001 || invEC.InviteChain.TargetUID != 10002 {
		t.Fatalf("InviteChain = %+v", invEC.InviteChain)
	}
	legAnn := DecodeConvExtras(pbBytes(102, pbBytes(23, pbBytes(1, joinPB(pbBytes(1, pbBytes(1, pbString(2, "旧版公告"))), pbVarint(2, 1700000200), pbVarint(3, 10001))))))
	if legAnn.Announcement == nil || legAnn.Announcement.Text != "旧版公告" {
		t.Fatalf("legacy announcement = %+v", legAnn.Announcement)
	}
	snap := DecodeMessageSnapshot(joinPB(pbVarint(1, 77), pbVarint(6, 10001), pbVarint(7, MsgText), pbBytes(10, makeRichText(segText("最后一条消息"))), pbString(13, "SNAP_APP")), users)
	if snap == nil || snap.LID != 77 || snap.Decoded == nil || snap.Decoded.Text != "最后一条消息" {
		t.Fatalf("MessageSnapshot = %+v", snap)
	}
}

func TestDecodeVarintTenthByteOverflow(t *testing.T) {
	// Valid MaxUint64: nine 0xff bytes + 0x01
	maxBuf := []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x01}
	v, next, err := DecodeVarint(maxBuf, 0)
	if err != nil || v != math.MaxUint64 || next != 10 {
		t.Fatalf("DecodeVarint(MaxUint64) = (%d, %d, %v), want (%d, 10, nil)", v, next, err, uint64(math.MaxUint64))
	}

	// Valid 10th byte = 0x00 (overlong but fits in 64 bits)
	zeroHigh := []byte{0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x00}
	v, next, err = DecodeVarint(zeroHigh, 0)
	if err != nil || v != 0 || next != 10 {
		t.Fatalf("DecodeVarint(zeroHigh) = (%d, %d, %v)", v, next, err)
	}

	// Overflow: 10th byte = 0x02 (> 1)
	over2 := []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x02}
	if _, nextOff, err := DecodeVarint(over2, 0); err == nil || nextOff != 0 {
		t.Fatalf("expected varint overflow error and off=0 for 10th byte 0x02, got next=%d err=%v", nextOff, err)
	}

	// Overflow: 10th byte = 0x80 (continuation bit set on 10th byte)
	overCont := []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x80, 0x01}
	if _, nextOff, err := DecodeVarint(overCont, 0); err == nil || nextOff != 0 {
		t.Fatalf("expected varint overflow error and off=0 for 10th byte 0x80, got next=%d err=%v", nextOff, err)
	}
}

func TestBinaryAppInfoFallbackInSnapshotAndForward(t *testing.T) {
	binAppInfo := []byte{0x08, 0x01, 0xff, 0xfe, 0x00, 0x42}
	wantB64 := base64.StdEncoding.EncodeToString(binAppInfo)

	// DecodeMessageSnapshot with binary non-UTF8 appinfo in field #13
	snap := DecodeMessageSnapshot(joinPB(
		pbVarint(1, 88),
		pbVarint(6, 10001),
		pbVarint(7, MsgText),
		pbBytes(10, makeRichText(segText("含二进制 appinfo"))),
		pbBytes(13, binAppInfo),
	), nil)
	if snap == nil || snap.AppInfo != wantB64 {
		t.Fatalf("snapshot binary AppInfo = %q, want %q", snap.AppInfo, wantB64)
	}

	// Merged forward item with binary non-UTF8 appinfo in field #16
	fwdItem := joinPB(
		pbVarint(1, 10001),
		pbVarint(2, 1700000000),
		pbVarint(5, MsgText),
		pbBytes(16, binAppInfo),
		pbBytes(101, makeRichText(segText("转发项"))),
	)
	fwd := DecodeMessage(MsgMergedForward, joinPB(pbString(2, "二进制转发"), pbBytes(1, fwdItem)), nil)
	if fwd.Forward == nil || len(fwd.Forward.Items) != 1 || fwd.Forward.Items[0].AppInfo != wantB64 {
		t.Fatalf("forward binary AppInfo = %+v, want %q", fwd.Forward, wantB64)
	}
}
