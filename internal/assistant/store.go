package assistant

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

var validThreadIDRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{4,64}$`)

type cachedThreadSummary struct {
	modUnix int64
	size    int64
	summary ThreadSummary
}

type threadStore struct {
	mu           sync.Mutex
	baseDir      string
	profileHash  string
	summaryCache map[string]cachedThreadSummary
}

func newThreadStore(baseDir string) *threadStore {
	return &threadStore{
		baseDir:      baseDir,
		profileHash:  "default",
		summaryCache: make(map[string]cachedThreadSummary),
	}
}

func (s *threadStore) SetProfile(profileHash string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := strings.TrimSpace(profileHash)
	if !validThreadIDRe.MatchString(p) {
		p = "default"
	}
	if s.profileHash != p {
		s.profileHash = p
		clear(s.summaryCache)
	}
}

func (s *threadStore) threadsDirLocked() string {
	return filepath.Join(s.baseDir, s.profileHash, "threads")
}

func (s *threadStore) threadPathLocked(id string) (string, error) {
	if !validThreadIDRe.MatchString(id) {
		return "", errors.New("无效的会话 ID")
	}
	return filepath.Join(s.threadsDirLocked(), id+".json"), nil
}

func newID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return prefix + "_" + hex.EncodeToString(b[:])
}

func (s *threadStore) List() []ThreadSummary {
	s.mu.Lock()
	defer s.mu.Unlock()
	dir := s.threadsDirLocked()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []ThreadSummary{}
	}
	out := make([]ThreadSummary, 0, len(entries))
	present := make(map[string]struct{}, len(entries))
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".json") {
			continue
		}
		name := ent.Name()
		present[name] = struct{}{}
		if info, ierr := ent.Info(); ierr == nil {
			if cached, ok := s.summaryCache[name]; ok && cached.modUnix == info.ModTime().UnixNano() && cached.size == info.Size() {
				out = append(out, cached.summary)
				continue
			}
		}
		fullPath := filepath.Join(dir, name)
		raw, err := os.ReadFile(fullPath)
		if err != nil {
			continue
		}
		var th Thread
		if json.Unmarshal(raw, &th) != nil || th.ID == "" {
			continue
		}
		preview := ""
		for i := len(th.Messages) - 1; i >= 0; i-- {
			txt := strings.TrimSpace(th.Messages[i].Content)
			if txt != "" {
				preview = truncateRunes(strings.ReplaceAll(txt, "\n", " "), 64)
				break
			}
		}
		summary := ThreadSummary{
			ID:           th.ID,
			Title:        th.Title,
			Bindings:     th.Bindings,
			MessageCount: len(th.Messages),
			Preview:      preview,
			CreatedAt:    th.CreatedAt,
			UpdatedAt:    th.UpdatedAt,
		}
		if st, serr := os.Stat(fullPath); serr == nil {
			s.summaryCache[name] = cachedThreadSummary{
				modUnix: st.ModTime().UnixNano(),
				size:    st.Size(),
				summary: summary,
			}
		}
		out = append(out, summary)
	}
	for k := range s.summaryCache {
		if _, ok := present[k]; !ok {
			delete(s.summaryCache, k)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].UpdatedAt != out[j].UpdatedAt {
			return out[i].UpdatedAt > out[j].UpdatedAt
		}
		return out[i].CreatedAt > out[j].CreatedAt
	})
	return out
}

func (s *threadStore) Get(id string) (Thread, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.threadPathLocked(id)
	if err != nil {
		return Thread{}, err
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return Thread{}, err
	}
	var th Thread
	if err := json.Unmarshal(raw, &th); err != nil {
		return Thread{}, err
	}
	if th.Messages == nil {
		th.Messages = []Message{}
	}
	return th, nil
}

func (s *threadStore) saveLocked(th Thread) error {
	p, err := s.threadPathLocked(th.ID)
	if err != nil {
		return err
	}
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if th.Messages == nil {
		th.Messages = []Message{}
	}
	data, err := json.MarshalIndent(th, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".thread-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, p); err != nil {
		return err
	}
	delete(s.summaryCache, filepath.Base(p))
	ok = true
	return nil
}

func (s *threadStore) Create(title string, bindings []ContextBinding) (Thread, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UnixMilli()
	t := strings.TrimSpace(title)
	if t == "" {
		t = "新对话"
	}
	th := Thread{
		ID:        newID("th"),
		Title:     t,
		Bindings:  append([]ContextBinding(nil), bindings...),
		Messages:  []Message{},
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := s.saveLocked(th); err != nil {
		return Thread{}, err
	}
	return th, nil
}

func (s *threadStore) Update(id string, fn func(*Thread)) (Thread, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.threadPathLocked(id)
	if err != nil {
		return Thread{}, err
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return Thread{}, err
	}
	var th Thread
	if err := json.Unmarshal(raw, &th); err != nil {
		return Thread{}, err
	}
	fn(&th)
	th.UpdatedAt = time.Now().UnixMilli()
	if err := s.saveLocked(th); err != nil {
		return Thread{}, err
	}
	return th, nil
}

func (s *threadStore) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.threadPathLocked(id)
	if err != nil {
		return err
	}
	err = os.Remove(p)
	delete(s.summaryCache, filepath.Base(p))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func truncateRunes(s string, maxRunes int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxRunes {
		return string(r)
	}
	if maxRunes <= 1 {
		return string(r[:maxRunes])
	}
	return string(r[:maxRunes-1]) + "…"
}
