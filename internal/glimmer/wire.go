package glimmer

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

// messageSignals holds lightweight fields extracted in a single pass per MESSAGE row.
type messageSignals struct {
	kind        string
	text        string
	mentionUIDs []int64
	fileName    string
	fileMD5     string
}

func extractMessageSignals(contentType int, payload []byte, vmFallback string, users map[int64]string) messageSignals {
	if contentType >= protobuf.MsgSystemMin || contentType == protobuf.MsgSecurityNotice {
		return messageSignals{kind: "系统消息"}
	}
	switch contentType {
	case protobuf.MsgTextLegacy, protobuf.MsgText:
		var sig messageSignals
		sig.kind = "文本"
		if len(payload) > 0 {
			dec := protobuf.DecodeMessage(contentType, payload, users)
			if dec.Text != "" {
				sig.text = dec.Text
			}
			for _, m := range dec.Mentions {
				if m.UID > 0 {
					sig.mentionUIDs = append(sig.mentionUIDs, m.UID)
				}
			}
		}
		if sig.text == "" {
			if fb := protobuf.StripInvisibles(vmFallback); fb != "" {
				sig.text = fb
			} else {
				sig.kind = "空白或未识别消息"
			}
		}
		return sig

	case protobuf.MsgGraphicMixed:
		sig := messageSignals{kind: "文本"}
		if len(payload) > 0 {
			dec := protobuf.DecodeMessage(contentType, payload, users)
			var parts []string
			for _, seg := range dec.MixedItems {
				if seg.Type == "text" && seg.Text != "" {
					parts = append(parts, seg.Text)
				}
			}
			sig.text = strings.Join(parts, "\n")
			for _, m := range dec.Mentions {
				if m.UID > 0 {
					sig.mentionUIDs = append(sig.mentionUIDs, m.UID)
				}
			}
		}
		if sig.text == "" {
			sig.text = protobuf.StripInvisibles(vmFallback)
		}
		return sig

	case protobuf.MsgAnnouncement:
		sig := messageSignals{kind: "文本"}
		if len(payload) > 0 {
			dec := protobuf.DecodeMessage(contentType, payload, users)
			sig.text = dec.Text
			if sig.text == "" {
				sig.text = protobuf.StripInvisibles(protobuf.DecodeUTF8(payload))
			}
		}
		if sig.text == "" {
			sig.text = protobuf.StripInvisibles(vmFallback)
		}
		return sig

	case protobuf.MsgImage, protobuf.MsgImageLegacy, protobuf.MsgLocalImage, protobuf.MsgExternalImage:
		return messageSignals{kind: "图片"}

	case protobuf.MsgFile, protobuf.MsgCloudFile, protobuf.MsgLocalFile, protobuf.MsgExternalFile:
		sig := messageSignals{kind: "文件"}
		if len(payload) > 0 {
			dec := protobuf.DecodeMessage(contentType, payload, nil)
			if dec.Media != nil {
				sig.fileName = strings.TrimSpace(dec.Media.FileName)
				sig.fileMD5 = strings.ToLower(strings.TrimSpace(dec.Media.MD5))
			}
			if sig.fileName == "" && dec.Text != "" {
				sig.fileName = strings.TrimSpace(dec.Text)
			}
		}
		return sig

	case protobuf.MsgSticker:
		return messageSignals{kind: "表情"}

	case protobuf.MsgVoice:
		return messageSignals{kind: "语音"}

	case protobuf.MsgVideo:
		return messageSignals{kind: "视频"}

	case protobuf.MsgLink, protobuf.MsgCardList, protobuf.MsgCardRich,
		protobuf.MsgWeDriveCardLegacy, protobuf.MsgWeDriveCard, protobuf.MsgMiniProgram:
		return messageSignals{kind: "链接"}

	case protobuf.MsgMergedForward:
		return messageSignals{kind: "合并转发"}

	case protobuf.MsgServiceCall:
		return messageSignals{kind: "服务消息"}

	default:
		return messageSignals{kind: "其他"}
	}
}

// classifyAndExtractMessage maps a WeCom MESSAGE.content_type to its canonical analytics bucket
// and extracts readable text (for text types only) by delegating wire decoding to internal/protobuf,
// with optional VMCONTENT fallback.
func classifyAndExtractMessage(contentType int, payload []byte, vmFallback string, users map[int64]string) (kind string, text string) {
	sig := extractMessageSignals(contentType, payload, vmFallback, users)
	return sig.kind, sig.text
}
