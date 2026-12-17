package protobuf

import (
	"encoding/binary"
	"errors"
	"math"
	"strings"
	"time"
	"unicode/utf8"
)

// Protobuf wire types.
const (
	WireVarint  = 0
	WireFixed64 = 1
	WireBytes   = 2
	WireFixed32 = 5
)

// BeijingTZ is UTC+8 used for rendering WeCom timestamps.
var BeijingTZ = time.FixedZone("CST", 8*3600)

// Valid Unix timestamp bounds (1998-07 .. 2039-09).
const (
	MinValidTimestamp = int64(900_000_000)
	MaxValidTimestamp = int64(2_200_000_000)
)

// Field represents one decoded protobuf wire field.
type Field struct {
	Num      int
	WireType int
	Uint     uint64
	Bytes    []byte
}

// DecodeVarint decodes a base-128 protobuf varint starting at off.
func DecodeVarint(buf []byte, off int) (uint64, int, error) {
	var val uint64
	for shift := uint(0); shift < 64; shift += 7 {
		if off >= len(buf) {
			return 0, off, errors.New("truncated varint")
		}
		b := buf[off]
		off++
		if shift == 63 && b > 1 {
			return 0, 0, errors.New("varint overflow")
		}
		val |= uint64(b&0x7f) << shift
		if b < 0x80 {
			return val, off, nil
		}
	}
	return 0, 0, errors.New("varint overflow")
}

// ReadFields parses raw protobuf wire bytes into ordered fields.
func ReadFields(buf []byte) ([]Field, error) {
	off := 0
	var out []Field
	for off < len(buf) {
		tag, nextOff, err := DecodeVarint(buf, off)
		if err != nil {
			return nil, err
		}
		off = nextOff
		num := int(tag >> 3)
		wt := int(tag & 7)
		if num <= 0 || num > 536_870_911 {
			return nil, errors.New("invalid field number")
		}
		switch wt {
		case WireVarint:
			v, no, err := DecodeVarint(buf, off)
			if err != nil {
				return nil, err
			}
			off = no
			out = append(out, Field{Num: num, WireType: wt, Uint: v})
		case WireFixed64:
			if off+8 > len(buf) {
				return nil, errors.New("truncated fixed64")
			}
			v := binary.LittleEndian.Uint64(buf[off : off+8])
			off += 8
			out = append(out, Field{Num: num, WireType: wt, Uint: v})
		case WireFixed32:
			if off+4 > len(buf) {
				return nil, errors.New("truncated fixed32")
			}
			v := uint64(binary.LittleEndian.Uint32(buf[off : off+4]))
			off += 4
			out = append(out, Field{Num: num, WireType: wt, Uint: v})
		case WireBytes:
			size, no, err := DecodeVarint(buf, off)
			if err != nil {
				return nil, err
			}
			off = no
			if size > uint64(len(buf)-off) {
				return nil, errors.New("truncated length-delimited field")
			}
			end := off + int(size)
			out = append(out, Field{Num: num, WireType: wt, Bytes: buf[off:end]})
			off = end
		default:
			return nil, errors.New("unsupported wire type")
		}
	}
	return out, nil
}

// SafeFields parses protobuf wire bytes, returning nil on error or empty input.
func SafeFields(buf []byte) []Field {
	if len(buf) == 0 {
		return nil
	}
	fields, err := ReadFields(buf)
	if err != nil {
		return nil
	}
	return fields
}

// FieldMap parses raw protobuf wire bytes and groups all fields by field number,
// preserving wire order for repeated fields. Returns an empty map on error.
func FieldMap(buf []byte) map[int][]Field {
	fields := SafeFields(buf)
	if len(fields) == 0 {
		return nil
	}
	m := make(map[int][]Field, len(fields))
	for _, f := range fields {
		m[f.Num] = append(m[f.Num], f)
	}
	return m
}

// FirstBytes returns the bytes of the first length-delimited occurrence of field num.
func FirstBytes(m map[int][]Field, num int) []byte {
	for _, f := range m[num] {
		if f.WireType == WireBytes {
			return f.Bytes
		}
	}
	return nil
}

// FirstString decodes the first length-delimited occurrence of field num as clean UTF-8.
func FirstString(m map[int][]Field, num int) string {
	return DecodeUTF8(FirstBytes(m, num))
}

// FirstVarint returns the first varint value of field num.
func FirstVarint(m map[int][]Field, num int) (uint64, bool) {
	for _, f := range m[num] {
		if f.WireType == WireVarint {
			return f.Uint, true
		}
	}
	return 0, false
}

// FirstFixed64 returns the first fixed64 value of field num.
func FirstFixed64(m map[int][]Field, num int) (uint64, bool) {
	for _, f := range m[num] {
		if f.WireType == WireFixed64 {
			return f.Uint, true
		}
	}
	return 0, false
}

// FirstFloat64 decodes the first fixed64 occurrence of field num as an IEEE-754 float64.
func FirstFloat64(m map[int][]Field, num int) (float64, bool) {
	bits, ok := FirstFixed64(m, num)
	if !ok {
		return 0, false
	}
	return math.Float64frombits(bits), true
}

// AllBytes returns all length-delimited values for field num in wire order.
func AllBytes(m map[int][]Field, num int) [][]byte {
	list := m[num]
	if len(list) == 0 {
		return nil
	}
	out := make([][]byte, 0, len(list))
	for _, f := range list {
		if f.WireType == WireBytes {
			out = append(out, f.Bytes)
		}
	}
	return out
}

// AllVarints returns all varint values for field num in wire order.
func AllVarints(m map[int][]Field, num int) []uint64 {
	list := m[num]
	if len(list) == 0 {
		return nil
	}
	out := make([]uint64, 0, len(list))
	for _, f := range list {
		if f.WireType == WireVarint {
			out = append(out, f.Uint)
		}
	}
	return out
}

// DecodeUTF8 decodes valid UTF-8 text free of disallowed ASCII control bytes.
// Allows tab (0x09), newline (0x0a), and carriage return (0x0d).
func DecodeUTF8(raw []byte) string {
	if len(raw) == 0 || !utf8.Valid(raw) {
		return ""
	}
	for _, b := range raw {
		if b < 0x20 && b != '\t' && b != '\n' && b != '\r' {
			return ""
		}
	}
	return string(raw)
}

// StripInvisibles removes zero-width spaces and BOM characters and trims whitespace.
func StripInvisibles(s string) string {
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\u200b", "")
	s = strings.ReplaceAll(s, "\ufeff", "")
	return strings.TrimSpace(s)
}

// JoinUnique joins non-empty cleaned items preserving first-seen order.
func JoinUnique(items []string, sep string) string {
	seen := make(map[string]struct{}, len(items))
	kept := make([]string, 0, len(items))
	for _, item := range items {
		c := StripInvisibles(item)
		if c == "" {
			continue
		}
		if _, dup := seen[c]; dup {
			continue
		}
		seen[c] = struct{}{}
		kept = append(kept, c)
	}
	return strings.Join(kept, sep)
}

// FormatTimestamp renders a valid Unix second timestamp in Beijing time (YYYY-MM-DD HH:MM:SS).
func FormatTimestamp(ts int64) string {
	if ts <= MinValidTimestamp || ts >= MaxValidTimestamp {
		return ""
	}
	return time.Unix(ts, 0).In(BeijingTZ).Format("2006-01-02 15:04:05")
}

// SanitizeFilename converts an arbitrary title into a safe cross-platform filename stem.
func SanitizeFilename(name string) string {
	var b strings.Builder
	b.Grow(len(name))
	for _, r := range name {
		switch {
		case r < 0x20:
			b.WriteByte('_')
		case r == '<' || r == '>' || r == ':' || r == '"' || r == '/' || r == '\\' || r == '|' || r == '?' || r == '*':
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}
	clean := strings.Trim(b.String(), ". ")
	runes := []rune(clean)
	if len(runes) > 54 {
		runes = runes[:54]
	}
	clean = strings.Trim(string(runes), ". ")
	if clean == "" {
		return "会话"
	}
	return clean
}
