package crypto

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

// SQLiteHeader is the 16-byte magic header of a plaintext SQLite 3 database.
var SQLiteHeader = []byte("SQLite format 3\x00")

var validPageSizes = map[int]bool{
	512: true, 1024: true, 2048: true, 4096: true, 8192: true, 16384: true, 32768: true, 65536: true,
}

const (
	walMagicLE uint32 = 0x377f0682
	walMagicBE uint32 = 0x377f0683
)

// DBKey holds a verified decryption algorithm ("local" SM4 or "saas" AES) and 16-byte key.
type DBKey struct {
	Alg string // "local" or "saas"
	Key []byte // 16 bytes
}

// String redacts raw key bytes so keys are never accidentally logged.
func (k DBKey) String() string {
	return fmt.Sprintf("DBKey{Alg:%s, Key:<redacted>}", k.Alg)
}

// GoString redacts raw key bytes when formatted with %#v.
func (k DBKey) GoString() string {
	return k.String()
}

// PageCipher performs concurrent-safe page-level encryption/decryption for a single DBKey.
// For "local" (SM4) keys, the SM4 key schedule is pre-expanded once and shared across workers.
type PageCipher struct {
	key      DBKey
	sm4Block cipher.Block
}

// NewPageCipher validates key and initializes a reusable concurrent-safe PageCipher.
func NewPageCipher(key DBKey) (*PageCipher, error) {
	if key.Alg != "local" && key.Alg != "saas" {
		return nil, fmt.Errorf("unsupported cipher algorithm: %q", key.Alg)
	}
	if len(key.Key) != 16 {
		return nil, errors.New("invalid key length (must be 16 bytes)")
	}
	keyCopy := make([]byte, 16)
	copy(keyCopy, key.Key)
	pc := &PageCipher{
		key: DBKey{Alg: key.Alg, Key: keyCopy},
	}
	if key.Alg == "local" {
		blk, err := NewSM4Cipher(keyCopy)
		if err != nil {
			return nil, err
		}
		pc.sm4Block = blk
	}
	return pc, nil
}

// Key returns a defensive copy of the underlying DBKey.
func (pc *PageCipher) Key() DBKey {
	k := make([]byte, len(pc.key.Key))
	copy(k, pc.key.Key)
	return DBKey{Alg: pc.key.Alg, Key: k}
}

func (pc *PageCipher) pageBlockAndIV(pageNo int) (cipher.Block, []byte, error) {
	if pc.key.Alg == "local" {
		return pc.sm4Block, pc.key.Key, nil
	}
	var keyMaterial [24]byte
	copy(keyMaterial[:16], pc.key.Key)
	binary.LittleEndian.PutUint32(keyMaterial[16:20], uint32(pageNo))
	copy(keyMaterial[20:24], "sAlT")
	sum := md5.Sum(keyMaterial[:])
	blk, err := aes.NewCipher(sum[:])
	if err != nil {
		return nil, nil, err
	}
	return blk, SaaSIV(pageNo), nil
}

// DecryptPage decrypts a single 1-indexed SQLite page and returns a newly allocated slice.
func (pc *PageCipher) DecryptPage(pageNo int, raw []byte) ([]byte, error) {
	out := make([]byte, len(raw))
	var scratch []byte
	if pageNo == 1 && len(raw) >= 24 {
		scratch = make([]byte, len(raw)-16)
	}
	if err := pc.DecryptPageInto(out, scratch, pageNo, raw); err != nil {
		return nil, err
	}
	return out, nil
}

// DecryptPageInto decrypts raw (1-indexed pageNo) into dst (must have len(dst) == len(raw)).
// For pageNo == 1, scratch must have len >= len(raw)-16 (or nil to allocate).
func (pc *PageCipher) DecryptPageInto(dst, scratch []byte, pageNo int, raw []byte) error {
	if len(dst) < len(raw) {
		return errors.New("destination buffer too small")
	}
	if pageNo == 1 {
		if len(raw) < 24 {
			return errors.New("page 1 too short")
		}
		ctLen := len(raw) - 16
		if ctLen%16 != 0 {
			return fmt.Errorf("page 1 ciphertext length %d not multiple of 16", ctLen)
		}
		payload := scratch
		if len(payload) < ctLen {
			payload = make([]byte, ctLen)
		} else {
			payload = payload[:ctLen]
		}
		copy(payload[:8], raw[8:16])
		copy(payload[8:], raw[24:])

		block, iv, err := pc.pageBlockAndIV(1)
		if err != nil {
			return err
		}
		copy(dst[:16], SQLiteHeader)
		cipher.NewCBCDecrypter(block, iv).CryptBlocks(dst[16:len(raw)], payload)
		return nil
	}

	if len(raw)%16 != 0 {
		return fmt.Errorf("page %d ciphertext length %d not multiple of 16", pageNo, len(raw))
	}
	block, iv, err := pc.pageBlockAndIV(pageNo)
	if err != nil {
		return err
	}
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(dst[:len(raw)], raw)
	return nil
}

// EncryptPage encrypts a plaintext SQLite page (1-indexed), primarily for synthetic tests.
func (pc *PageCipher) EncryptPage(pageNo int, plain []byte) ([]byte, error) {
	block, iv, err := pc.pageBlockAndIV(pageNo)
	if err != nil {
		return nil, err
	}
	if pageNo == 1 {
		if len(plain) < 24 || (len(plain)-16)%16 != 0 {
			return nil, errors.New("invalid page 1 length")
		}
		x := plain[16:]
		c := make([]byte, len(x))
		cipher.NewCBCEncrypter(block, iv).CryptBlocks(c, x)
		out := make([]byte, len(plain))
		// bytes 0..8 = zeros/salt, 8..16 = c[:8], 16..24 = x[:8] (plaintext header), 24.. = c[8:]
		copy(out[8:16], c[:8])
		copy(out[16:24], x[:8])
		copy(out[24:], c[8:])
		return out, nil
	}
	if len(plain)%16 != 0 {
		return nil, fmt.Errorf("page %d plaintext length %d not multiple of 16", pageNo, len(plain))
	}
	out := make([]byte, len(plain))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(out, plain)
	return out, nil
}

// Fits cryptographically verifies that pc decrypts page 1 of headerBytes (at least 128 bytes).
func (pc *PageCipher) Fits(headerBytes []byte) bool {
	if pc == nil || len(headerBytes) < 128 {
		return false
	}
	var out [128]byte
	var scratch [112]byte
	if err := pc.DecryptPageInto(out[:], scratch[:], 1, headerBytes[:128]); err != nil {
		return false
	}
	if !bytes.Equal(out[16:24], headerBytes[16:24]) {
		return false
	}
	for i := 72; i < 92; i++ {
		if out[i] != 0 {
			return false
		}
	}
	return out[100] == 5 || out[100] == 13
}

// ReadFirst reads up to n leading bytes of path strictly O_RDONLY.
func ReadFirst(path string, n int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, n)
	readN, err := io.ReadFull(f, buf)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return buf[:readN], nil
}

func decodeSQLitePageSize(head []byte) int {
	if len(head) < 18 {
		return 0
	}
	raw := int(binary.BigEndian.Uint16(head[16:18]))
	if raw == 1 {
		return 65536
	}
	return raw
}

// IsPlaintextSQLite reports whether path begins with the standard SQLite 3 header.
func IsPlaintextSQLite(path string) bool {
	head, err := ReadFirst(path, 16)
	return err == nil && len(head) == 16 && bytes.Equal(head, SQLiteHeader)
}

// CheckDBHeaderFormat classifies a database file header without decrypting messages.
func CheckDBHeaderFormat(path string) (status string, pageSize int) {
	head, err := ReadFirst(path, 32)
	if err != nil || len(head) < 24 {
		return "unknown", 0
	}
	pg := decodeSQLitePageSize(head)
	if bytes.Equal(head[:16], SQLiteHeader) {
		if validPageSizes[pg] {
			return "plaintext", pg
		}
		return "plaintext", 0
	}
	if validPageSizes[pg] && bytes.Equal(head[21:24], []byte{0x40, 0x20, 0x20}) {
		return "compatible_encrypted", pg
	}
	return "unknown", 0
}

// SaaSIV derives the 16-byte CBC IV for SaaS-mode AES page decryption.
func SaaSIV(pageNo int) []byte {
	z := int64(pageNo + 1)
	var buf [16]byte
	for i := 0; i < 4; i++ {
		q := z / 52774
		r := z % 52774
		z = (40692*r - 3791*q) % 2147483399
		if z < 0 {
			z += 2147483399
		}
		binary.LittleEndian.PutUint32(buf[i*4:(i+1)*4], uint32(z))
	}
	sum := md5.Sum(buf[:])
	return sum[:]
}

// DecryptPage decrypts a single Xingyun SQLite database page (1-indexed).
func DecryptPage(key *DBKey, pageNo int, raw []byte) ([]byte, error) {
	if key == nil {
		out := make([]byte, len(raw))
		copy(out, raw)
		return out, nil
	}
	pc, err := NewPageCipher(*key)
	if err != nil {
		return nil, err
	}
	return pc.DecryptPage(pageNo, raw)
}

// EncryptPage encrypts a plaintext SQLite page (1-indexed).
func EncryptPage(key DBKey, pageNo int, plain []byte) ([]byte, error) {
	pc, err := NewPageCipher(key)
	if err != nil {
		return nil, err
	}
	return pc.EncryptPage(pageNo, plain)
}

// WALHeader holds parsed fields from a 32-byte SQLite WAL header.
type WALHeader struct {
	Magic         uint32
	FormatVersion uint32
	PageSize      int
	CheckpointSeq uint32
	Salt1         uint32
	Salt2         uint32
	Checksum1     uint32
	Checksum2     uint32
	LittleEndian  bool
	Empty         bool
}

func updateWALChecksum(s1, s2 uint32, data []byte, littleEndian bool) (uint32, uint32) {
	for i := 0; i+8 <= len(data); i += 8 {
		var x, y uint32
		if littleEndian {
			x = binary.LittleEndian.Uint32(data[i : i+4])
			y = binary.LittleEndian.Uint32(data[i+4 : i+8])
		} else {
			x = binary.BigEndian.Uint32(data[i : i+4])
			y = binary.BigEndian.Uint32(data[i+4 : i+8])
		}
		s1 += x + s2
		s2 += y + s1
	}
	return s1, s2
}

func parseWALHeaderBytes(raw []byte) (WALHeader, error) {
	if len(raw) < 32 {
		return WALHeader{}, errors.New("WAL 文件头不完整")
	}
	allZero := true
	for _, b := range raw[:32] {
		if b != 0 {
			allZero = false
			break
		}
	}
	if allZero {
		return WALHeader{Empty: true}, nil
	}

	magic := binary.BigEndian.Uint32(raw[0:4])
	if magic != walMagicLE && magic != walMagicBE {
		return WALHeader{}, fmt.Errorf("无效的 WAL 魔数: 0x%08x", magic)
	}
	littleEndian := magic == walMagicLE
	s1, s2 := updateWALChecksum(0, 0, raw[:24], littleEndian)
	want1 := binary.BigEndian.Uint32(raw[24:28])
	want2 := binary.BigEndian.Uint32(raw[28:32])
	if s1 != want1 || s2 != want2 {
		return WALHeader{}, errors.New("WAL 文件头校验未通过")
	}

	return WALHeader{
		Magic:         magic,
		FormatVersion: binary.BigEndian.Uint32(raw[4:8]),
		PageSize:      int(binary.BigEndian.Uint32(raw[8:12])),
		CheckpointSeq: binary.BigEndian.Uint32(raw[12:16]),
		Salt1:         binary.BigEndian.Uint32(raw[16:20]),
		Salt2:         binary.BigEndian.Uint32(raw[20:24]),
		Checksum1:     want1,
		Checksum2:     want2,
		LittleEndian:  littleEndian,
	}, nil
}

// ReadWALHeader reads and verifies the 32-byte WAL header strictly O_RDONLY.
func ReadWALHeader(walPath string) (WALHeader, error) {
	st, err := os.Stat(walPath)
	if err != nil {
		if os.IsNotExist(err) {
			return WALHeader{Empty: true}, nil
		}
		return WALHeader{}, err
	}
	if st.Size() == 0 {
		return WALHeader{Empty: true}, nil
	}
	head, err := ReadFirst(walPath, 32)
	if err != nil {
		return WALHeader{}, err
	}
	return parseWALHeaderBytes(head)
}

// WALParseResult holds parsed committed frames and metadata for a WAL file.
type WALParseResult struct {
	Pages              map[int][]byte
	CommittedDBPages   int
	Header             WALHeader
	HasWAL             bool
	WALSize            int64
	WALModTime         time.Time
	CommittedEndOffset int64
}

// ParseWALFramesFull parses and verifies all committed transactions from walPath strictly O_RDONLY.
func ParseWALFramesFull(walPath string, pageSize int) (*WALParseResult, error) {
	st, err := os.Stat(walPath)
	if err != nil {
		if os.IsNotExist(err) {
			return &WALParseResult{Pages: map[int][]byte{}}, nil
		}
		return nil, err
	}
	if st.Size() == 0 {
		return &WALParseResult{
			Pages:      map[int][]byte{},
			WALSize:    0,
			WALModTime: st.ModTime(),
		}, nil
	}
	raw, err := os.ReadFile(walPath)
	if err != nil {
		return nil, err
	}
	if len(raw) < 32 {
		return &WALParseResult{
			Pages:      map[int][]byte{},
			WALSize:    int64(len(raw)),
			WALModTime: st.ModTime(),
		}, nil
	}

	hdr, err := parseWALHeaderBytes(raw[:32])
	if err != nil {
		return nil, err
	}
	if hdr.Empty {
		return &WALParseResult{
			Pages:      map[int][]byte{},
			Header:     hdr,
			WALSize:    int64(len(raw)),
			WALModTime: st.ModTime(),
		}, nil
	}
	if hdr.PageSize != pageSize {
		return nil, errors.New("日志页大小不匹配")
	}

	s1, s2 := hdr.Checksum1, hdr.Checksum2
	salt := raw[16:24]
	committed := make(map[int][]byte)
	pending := make(map[int][]byte)
	committedSize := 0
	committedEnd := int64(32)
	stride := pageSize + 24

	for off := 32; off+stride <= len(raw); off += stride {
		fh := raw[off : off+24]
		payload := raw[off+24 : off+stride]
		if !bytes.Equal(salt, fh[8:16]) {
			break
		}
		ns1, ns2 := updateWALChecksum(s1, s2, fh[:8], hdr.LittleEndian)
		ns1, ns2 = updateWALChecksum(ns1, ns2, payload, hdr.LittleEndian)
		if ns1 != binary.BigEndian.Uint32(fh[16:20]) || ns2 != binary.BigEndian.Uint32(fh[20:24]) {
			break
		}
		s1, s2 = ns1, ns2

		pageNo := int(binary.BigEndian.Uint32(fh[0:4]))
		if pageNo <= 0 {
			break
		}
		commitCount := int(binary.BigEndian.Uint32(fh[4:8]))
		pageCopy := make([]byte, pageSize)
		copy(pageCopy, payload)
		pending[pageNo] = pageCopy
		if commitCount > 0 {
			committedSize = commitCount
			committedEnd = int64(off + stride)
			for k, v := range pending {
				committed[k] = v
			}
			clear(pending)
		}
	}

	return &WALParseResult{
		Pages:              committed,
		CommittedDBPages:   committedSize,
		Header:             hdr,
		HasWAL:             true,
		WALSize:            int64(len(raw)),
		WALModTime:         st.ModTime(),
		CommittedEndOffset: committedEnd,
	}, nil
}

// ParseWALFrames parses and verifies the SQLite WAL file adjacent to dbPath.
func ParseWALFrames(dbPath string, pageSize int) (map[int][]byte, int, error) {
	res, err := ParseWALFramesFull(dbPath+"-wal", pageSize)
	if err != nil {
		return nil, 0, err
	}
	return res.Pages, res.CommittedDBPages, nil
}

// MirrorBuildInfo describes the exact source and WAL snapshot used to produce a mirror file.
type MirrorBuildInfo struct {
	PageSize           int
	TotalPages         int
	Plaintext          bool
	BaseSize           int64
	BaseModTime        time.Time
	HasWAL             bool
	WALSize            int64
	WALModTime         time.Time
	WALSalt1           uint32
	WALSalt2           uint32
	WALCommittedOffset int64
}

// DecryptToFileParallel reads srcPath (+ adjacent -wal) strictly O_RDONLY, decrypts all
// pages in parallel across CPU cores (or copies plaintext SQLite + WAL cleanly), clears
// WAL journal flags in page 1, writes dstPath+".tmp" with mode 0600, and atomically
// renames it to dstPath.
func DecryptToFileParallel(srcPath, dstPath string, key *DBKey) error {
	_, err := DecryptToFileParallelWithInfo(srcPath, dstPath, key)
	return err
}

// testHookBeforePostStat is an optional test-only hook invoked right before the
// post-write os.Stat consistency check in decryptToFileParallelOnce.
var testHookBeforePostStat func(srcPath string)

// DecryptToFileParallelWithInfo performs parallel decryption/copy and returns the exact
// source + WAL snapshot metadata for incremental WAL patching.
func DecryptToFileParallelWithInfo(srcPath, dstPath string, key *DBKey) (MirrorBuildInfo, error) {
	const maxAttempts = 2
	for attempt := 0; attempt < maxAttempts; attempt++ {
		info, changedDuringRead, err := decryptToFileParallelOnce(srcPath, dstPath, key, false)
		if err == nil && !changedDuringRead {
			return info, nil
		}
		if err != nil && !changedDuringRead {
			return MirrorBuildInfo{}, err
		}
	}
	// One final attempt accepting current snapshot even if srcPath's stat changes mid-read.
	info, _, err := decryptToFileParallelOnce(srcPath, dstPath, key, true)
	return info, err
}

func decryptToFileParallelOnce(srcPath, dstPath string, key *DBKey, acceptOnChange bool) (MirrorBuildInfo, bool, error) {
	baseStBefore, err := os.Stat(srcPath)
	if err != nil {
		return MirrorBuildInfo{}, false, err
	}
	if baseStBefore.Size() == 0 {
		return MirrorBuildInfo{}, false, errors.New("数据库文件为空")
	}

	head, err := ReadFirst(srcPath, 144)
	if err != nil {
		return MirrorBuildInfo{}, false, err
	}
	if len(head) < 100 {
		return MirrorBuildInfo{}, false, errors.New("数据库过小")
	}

	isPlain := bytes.Equal(head[:16], SQLiteHeader)
	var pc *PageCipher
	if !isPlain {
		if key == nil {
			return MirrorBuildInfo{}, false, errors.New("缺少加密数据库解密密钥")
		}
		if len(head) < 128 {
			return MirrorBuildInfo{}, false, errors.New("数据库文件头不完整")
		}
		pc, err = NewPageCipher(*key)
		if err != nil {
			return MirrorBuildInfo{}, false, err
		}
		if !pc.Fits(head) {
			return MirrorBuildInfo{}, false, errors.New("密钥校验未通过")
		}
	}

	pageSize := decodeSQLitePageSize(head)
	if !validPageSizes[pageSize] {
		return MirrorBuildInfo{}, false, fmt.Errorf("无法识别数据库页大小: %d", pageSize)
	}

	walRes, err := ParseWALFramesFull(srcPath+"-wal", pageSize)
	if err != nil {
		// If base DB was checkpointed right as WAL was read, signal retry.
		if baseStNow, statErr := os.Stat(srcPath); statErr == nil &&
			(baseStNow.Size() != baseStBefore.Size() || !baseStNow.ModTime().Equal(baseStBefore.ModTime())) {
			return MirrorBuildInfo{}, true, err
		}
		return MirrorBuildInfo{}, false, err
	}

	filePages := int(baseStBefore.Size()) / pageSize
	totalPages := walRes.CommittedDBPages
	if totalPages == 0 {
		totalPages = filePages
	}
	if totalPages <= 0 {
		return MirrorBuildInfo{}, false, errors.New("数据库页数无效")
	}

	// Verify every page in 1..totalPages is available either in base DB or WAL.
	for p := filePages + 1; p <= totalPages; p++ {
		if _, ok := walRes.Pages[p]; !ok {
			if baseStNow, statErr := os.Stat(srcPath); statErr == nil &&
				(baseStNow.Size() != baseStBefore.Size() || !baseStNow.ModTime().Equal(baseStBefore.ModTime())) {
				return MirrorBuildInfo{}, true, errors.New("数据库页面在检查点期间变更")
			}
			return MirrorBuildInfo{}, false, errors.New("数据库页面不连续")
		}
	}

	if err := os.MkdirAll(filepath.Dir(dstPath), 0o700); err != nil {
		return MirrorBuildInfo{}, false, err
	}

	inFile, err := os.Open(srcPath)
	if err != nil {
		return MirrorBuildInfo{}, false, err
	}
	defer inFile.Close()

	tmpPath := dstPath + ".tmp"
	outFile, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		return MirrorBuildInfo{}, false, err
	}
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = outFile.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	totalBytes := int64(totalPages) * int64(pageSize)
	if err := outFile.Truncate(totalBytes); err != nil {
		return MirrorBuildInfo{}, false, err
	}

	numWorkers := runtime.NumCPU()
	if numWorkers < 1 {
		numWorkers = 1
	}
	if numWorkers > totalPages {
		numWorkers = totalPages
	}
	// Plaintext copies are I/O-bound; cap workers to avoid excess memory.
	if isPlain && numWorkers > 4 {
		numWorkers = 4
	}

	pagesPerWorker := (totalPages + numWorkers - 1) / numWorkers
	var wg sync.WaitGroup
	errCh := make(chan error, numWorkers)

	const batchPages = 64

	for w := 0; w < numWorkers; w++ {
		startPage := w*pagesPerWorker + 1
		if startPage > totalPages {
			break
		}
		endPage := startPage + pagesPerWorker - 1
		if endPage > totalPages {
			endPage = totalPages
		}

		wg.Add(1)
		go func(start, end int) {
			defer wg.Done()
			rawBatch := make([]byte, batchPages*pageSize)
			outBatch := make([]byte, batchPages*pageSize)
			var page1Scratch []byte
			if !isPlain && start == 1 {
				page1Scratch = make([]byte, pageSize-16)
			}

			for p := start; p <= end; p += batchPages {
				cnt := batchPages
				if p+cnt-1 > end {
					cnt = end - p + 1
				}
				batchBytes := cnt * pageSize
				rawSlice := rawBatch[:batchBytes]
				outSlice := outBatch[:batchBytes]

				// Determine how many contiguous pages in this batch exist in the base file.
				baseCnt := cnt
				if p > filePages {
					baseCnt = 0
				} else if p+baseCnt-1 > filePages {
					baseCnt = filePages - p + 1
				}
				if baseCnt > 0 {
					off := int64(p-1) * int64(pageSize)
					if _, rerr := inFile.ReadAt(rawSlice[:baseCnt*pageSize], off); rerr != nil {
						errCh <- fmt.Errorf("读取数据库页 %d 失败: %w", p, rerr)
						return
					}
				}

				for i := 0; i < cnt; i++ {
					pageNo := p + i
					pgOff := i * pageSize
					srcPage := rawSlice[pgOff : pgOff+pageSize]
					if walRaw, ok := walRes.Pages[pageNo]; ok {
						srcPage = walRaw
					}
					dstPage := outSlice[pgOff : pgOff+pageSize]
					if isPlain {
						copy(dstPage, srcPage)
					} else {
						var scratch []byte
						if pageNo == 1 {
							scratch = page1Scratch
						}
						if derr := pc.DecryptPageInto(dstPage, scratch, pageNo, srcPage); derr != nil {
							errCh <- derr
							return
						}
					}
					if pageNo == 1 {
						// Clear WAL journal flags so standalone mirror opens cleanly read-only.
						dstPage[18] = 0x01
						dstPage[19] = 0x01
					}
				}

				writeOff := int64(p-1) * int64(pageSize)
				if _, werr := outFile.WriteAt(outSlice, writeOff); werr != nil {
					errCh <- werr
					return
				}
			}
		}(startPage, endPage)
	}

	wg.Wait()
	close(errCh)
	for workerErr := range errCh {
		if workerErr != nil {
			return MirrorBuildInfo{}, false, workerErr
		}
	}

	if err := outFile.Close(); err != nil {
		return MirrorBuildInfo{}, false, err
	}
	_ = os.Chmod(tmpPath, 0o600)

	if testHookBeforePostStat != nil {
		testHookBeforePostStat(srcPath)
	}

	// Re-stat base DB to detect if WeCom checkpointed mid-read.
	if !acceptOnChange {
		if baseStAfter, statErr := os.Stat(srcPath); statErr == nil {
			if baseStAfter.Size() != baseStBefore.Size() || !baseStAfter.ModTime().Equal(baseStBefore.ModTime()) {
				return MirrorBuildInfo{}, true, nil
			}
		}
	}

	if err := os.Rename(tmpPath, dstPath); err != nil {
		return MirrorBuildInfo{}, false, err
	}
	cleanupTmp = false

	return MirrorBuildInfo{
		PageSize:           pageSize,
		TotalPages:         totalPages,
		Plaintext:          isPlain,
		BaseSize:           baseStBefore.Size(),
		BaseModTime:        baseStBefore.ModTime(),
		HasWAL:             walRes.HasWAL,
		WALSize:            walRes.WALSize,
		WALModTime:         walRes.WALModTime,
		WALSalt1:           walRes.Header.Salt1,
		WALSalt2:           walRes.Header.Salt2,
		WALCommittedOffset: walRes.CommittedEndOffset,
	}, false, nil
}

// PatchMirrorFromWAL incrementally parses newly committed WAL frames from srcWALPath
// starting at fromOffset (strictly O_RDONLY on srcWALPath), decrypts only the dirty pages
// in committed transactions, and patches them into mirrorPath.
// If srcWALPath shrank, was reset/checkpointed, or its WAL salt changed, it returns
// needFullRebuild = true so the caller can fall back cleanly to DecryptToFileParallel.
func PatchMirrorFromWAL(srcWALPath, mirrorPath string, key *DBKey, pageSize int, fromOffset int64) (newOffset int64, patchedPages int, needFullRebuild bool, err error) {
	return PatchMirrorFromWALWithSalt(srcWALPath, mirrorPath, key, pageSize, fromOffset, 0, 0, false)
}

// PatchMirrorFromWALWithSalt behaves identically to PatchMirrorFromWAL and additionally
// validates the WAL header's salt1/salt2 against a previously recorded snapshot when
// hasExpectedSalt is true.
func PatchMirrorFromWALWithSalt(
	srcWALPath, mirrorPath string,
	key *DBKey,
	pageSize int,
	fromOffset int64,
	expectedSalt1, expectedSalt2 uint32,
	hasExpectedSalt bool,
) (newOffset int64, patchedPages int, needFullRebuild bool, err error) {
	walSt, statErr := os.Stat(srcWALPath)
	if statErr != nil {
		if os.IsNotExist(statErr) {
			if fromOffset > 0 {
				return 0, 0, true, nil
			}
			return 0, 0, false, nil
		}
		return 0, 0, false, statErr
	}

	walSize := walSt.Size()
	if walSize == 0 {
		if fromOffset > 0 {
			return 0, 0, true, nil
		}
		return 0, 0, false, nil
	}
	if walSize < 32 || (fromOffset > 0 && walSize < fromOffset) {
		return 0, 0, true, nil
	}

	walFile, err := os.Open(srcWALPath)
	if err != nil {
		return 0, 0, false, err
	}
	defer walFile.Close()

	var hdrBuf [32]byte
	if _, err := walFile.ReadAt(hdrBuf[:], 0); err != nil {
		return 0, 0, true, nil
	}
	hdr, err := parseWALHeaderBytes(hdrBuf[:])
	if err != nil {
		return 0, 0, true, nil
	}
	if hdr.Empty {
		if fromOffset > 0 {
			return 0, 0, true, nil
		}
		return 0, 0, false, nil
	}

	if pageSize <= 0 {
		if mh, rerr := ReadFirst(mirrorPath, 32); rerr == nil {
			pageSize = decodeSQLitePageSize(mh)
		}
		if pageSize <= 0 {
			pageSize = hdr.PageSize
		}
	}
	if !validPageSizes[pageSize] || hdr.PageSize != pageSize {
		return 0, 0, true, nil
	}
	if hasExpectedSalt && (hdr.Salt1 != expectedSalt1 || hdr.Salt2 != expectedSalt2) {
		return 0, 0, true, nil
	}

	stride := int64(24 + pageSize)
	scanOff := fromOffset
	if scanOff < 32 {
		scanOff = 32
	}
	if (scanOff-32)%stride != 0 {
		return 0, 0, true, nil
	}

	var s1, s2 uint32
	if scanOff == 32 {
		s1, s2 = hdr.Checksum1, hdr.Checksum2
	} else {
		var prevHdr [24]byte
		if _, err := walFile.ReadAt(prevHdr[:], scanOff-stride); err != nil {
			return 0, 0, true, nil
		}
		if !bytes.Equal(prevHdr[8:16], hdrBuf[16:24]) {
			// Previous frame belongs to a different WAL generation -> checkpoint reset!
			return 0, 0, true, nil
		}
		s1 = binary.BigEndian.Uint32(prevHdr[16:20])
		s2 = binary.BigEndian.Uint32(prevHdr[20:24])
	}

	if scanOff+stride > walSize {
		return scanOff, 0, false, nil
	}

	tailLen := walSize - scanOff
	tail := make([]byte, tailLen)
	nRead, rerr := walFile.ReadAt(tail, scanOff)
	if rerr != nil && !errors.Is(rerr, io.EOF) {
		return 0, 0, false, rerr
	}
	tail = tail[:nRead]

	salt := hdrBuf[16:24]
	committed := make(map[int][]byte)
	pending := make(map[int][]byte)
	committedDBPages := 0
	lastCommitEnd := scanOff

	for rel := int64(0); rel+stride <= int64(len(tail)); rel += stride {
		fh := tail[rel : rel+24]
		payload := tail[rel+24 : rel+stride]
		if !bytes.Equal(salt, fh[8:16]) {
			break
		}
		ns1, ns2 := updateWALChecksum(s1, s2, fh[:8], hdr.LittleEndian)
		ns1, ns2 = updateWALChecksum(ns1, ns2, payload, hdr.LittleEndian)
		if ns1 != binary.BigEndian.Uint32(fh[16:20]) || ns2 != binary.BigEndian.Uint32(fh[20:24]) {
			break
		}
		s1, s2 = ns1, ns2

		pageNo := int(binary.BigEndian.Uint32(fh[0:4]))
		if pageNo <= 0 {
			break
		}
		commitCount := int(binary.BigEndian.Uint32(fh[4:8]))
		pending[pageNo] = payload
		if commitCount > 0 {
			committedDBPages = commitCount
			lastCommitEnd = scanOff + rel + stride
			for k, v := range pending {
				committed[k] = v
			}
			clear(pending)
		}
	}

	if len(committed) == 0 {
		return scanOff, 0, false, nil
	}

	var pc *PageCipher
	if key != nil {
		pc, err = NewPageCipher(*key)
		if err != nil {
			return 0, 0, false, err
		}
	}

	mirrorSt, err := os.Stat(mirrorPath)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, 0, true, nil
		}
		return 0, 0, false, err
	}

	mirrorFile, err := os.OpenFile(mirrorPath, os.O_RDWR, 0o600)
	if err != nil {
		return 0, 0, false, err
	}
	defer mirrorFile.Close()

	plainBuf := make([]byte, pageSize)
	scratch := make([]byte, pageSize-16)
	patched := 0

	for pageNo, rawPayload := range committed {
		if committedDBPages > 0 && pageNo > committedDBPages {
			continue
		}
		var outPage []byte
		if pc == nil {
			copy(plainBuf, rawPayload)
			outPage = plainBuf
		} else {
			if err := pc.DecryptPageInto(plainBuf, scratch, pageNo, rawPayload); err != nil {
				return 0, 0, false, err
			}
			outPage = plainBuf
		}
		if pageNo == 1 {
			outPage[18] = 0x01
			outPage[19] = 0x01
		}
		off := int64(pageNo-1) * int64(pageSize)
		if _, err := mirrorFile.WriteAt(outPage, off); err != nil {
			return 0, 0, false, err
		}
		patched++
	}

	if committedDBPages > 0 {
		wantSize := int64(committedDBPages) * int64(pageSize)
		if mirrorSt.Size() != wantSize {
			if err := mirrorFile.Truncate(wantSize); err != nil {
				return 0, 0, false, err
			}
		}
	}

	if err := mirrorFile.Close(); err != nil {
		return 0, 0, false, err
	}

	return lastCommitEnd, patched, false, nil
}
