package analytics

import (
	"strings"

	"wememo/internal/protobuf"
)

// parseMemberBin extracts member UIDs from WeCom CONVERSATION.member_bin via internal/protobuf.
func parseMemberBin(raw []byte, maxUIDs int) []int64 {
	if len(raw) == 0 {
		return nil
	}
	if maxUIDs <= 0 {
		maxUIDs = 16
	}
	members := protobuf.DecodeMemberBin(raw)
	if len(members) == 0 {
		return nil
	}
	limit := len(members)
	if limit > maxUIDs {
		limit = maxUIDs
	}
	uids := make([]int64, 0, limit)
	for _, m := range members {
		if m.UID > 0 {
			uids = append(uids, m.UID)
			if len(uids) >= maxUIDs {
				break
			}
		}
	}
	return uids
}

// classifyAndExtractMessage maps a WeCom MESSAGE.content_type to its canonical analytics bucket
// and extracts readable text (for text types only) by delegating wire decoding to internal/protobuf,
// with optional VMCONTENT fallback.
func classifyAndExtractMessage(contentType int, payload []byte, vmFallback string, users map[int64]string) (kind string, text string) {
	if contentType >= protobuf.MsgSystemMin || contentType == protobuf.MsgSecurityNotice {
		return "系统消息", ""
	}
	switch contentType {
	case protobuf.MsgTextLegacy, protobuf.MsgText:
		if len(payload) > 0 {
			dec := protobuf.DecodeMessage(contentType, payload, users)
			if dec.Text != "" {
				return "文本", dec.Text
			}
		}
		if fb := protobuf.StripInvisibles(vmFallback); fb != "" {
			return "文本", fb
		}
		return "空白或未识别消息", ""

	case protobuf.MsgGraphicMixed:
		txt := ""
		if len(payload) > 0 {
			dec := protobuf.DecodeMessage(contentType, payload, users)
			var parts []string
			for _, seg := range dec.MixedItems {
				if seg.Type == "text" && seg.Text != "" {
					parts = append(parts, seg.Text)
				}
			}
			txt = strings.Join(parts, "\n")
		}
		if txt == "" {
			txt = protobuf.StripInvisibles(vmFallback)
		}
		return "文本", txt

	case protobuf.MsgAnnouncement:
		txt := ""
		if len(payload) > 0 {
			dec := protobuf.DecodeMessage(contentType, payload, users)
			txt = dec.Text
			if txt == "" {
				txt = protobuf.StripInvisibles(protobuf.DecodeUTF8(payload))
			}
		}
		if txt == "" {
			txt = protobuf.StripInvisibles(vmFallback)
		}
		return "文本", txt

	case protobuf.MsgImage, protobuf.MsgImageLegacy, protobuf.MsgLocalImage, protobuf.MsgExternalImage:
		return "图片", ""

	case protobuf.MsgFile, protobuf.MsgCloudFile, protobuf.MsgLocalFile, protobuf.MsgExternalFile:
		return "文件", ""

	case protobuf.MsgSticker:
		return "表情", ""

	case protobuf.MsgVoice:
		return "语音", ""

	case protobuf.MsgVideo:
		return "视频", ""

	case protobuf.MsgLink, protobuf.MsgCardList, protobuf.MsgCardRich,
		protobuf.MsgWeDriveCardLegacy, protobuf.MsgWeDriveCard, protobuf.MsgMiniProgram:
		return "链接", ""

	case protobuf.MsgMergedForward:
		return "合并转发", ""

	case protobuf.MsgServiceCall:
		return "服务消息", ""

	default:
		return "其他", ""
	}
}
