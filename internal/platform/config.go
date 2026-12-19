package platform

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// ConfigStore atomically persists schema-agnostic JSON sections inside a single
// application config file (0700 parent dir, 0600 file, sudo-user ownership preserved).
// Domain modules own their own Go structs, defaults, and normalization rules.
type ConfigStore struct {
	mu   sync.Mutex
	path string
}

// NewConfigStore returns a sectioned JSON ConfigStore targeting path
// (defaulting to AppConfigPath() when path is blank).
func NewConfigStore(path string) *ConfigStore {
	p := strings.TrimSpace(path)
	if p == "" {
		p = AppConfigPath()
	}
	return &ConfigStore{path: p}
}

// Path returns the resolved file path managed by this ConfigStore.
func (s *ConfigStore) Path() string {
	if s == nil {
		return ""
	}
	return s.path
}

// LoadSection decodes the named top-level JSON section into dst.
// Returns (false, nil) when the file or section is absent, unreadable, or corrupt.
func (s *ConfigStore) LoadSection(key string, dst any) (bool, error) {
	if s == nil || strings.TrimSpace(s.path) == "" || strings.TrimSpace(key) == "" {
		return false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	sections := s.readRawMapLocked()
	raw, ok := sections[key]
	if !ok || len(raw) == 0 || string(raw) == "null" {
		return false, nil
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return false, err
	}
	return true, nil
}

// SaveSection atomically updates a single top-level JSON section while preserving
// every sibling section in config.json. Passing nil removes the key.
func (s *ConfigStore) SaveSection(key string, val any) error {
	if s == nil || strings.TrimSpace(s.path) == "" {
		return errors.New("配置文件路径为空")
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return errors.New("配置节名称为空")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	sections := s.readRawMapLocked()
	if val == nil {
		delete(sections, key)
	} else {
		raw, err := json.Marshal(val)
		if err != nil {
			return err
		}
		sections[key] = raw
	}
	return s.writeRawMapLocked(sections)
}

// GetString reads a trimmed top-level string section (e.g., "lastExportDir").
func (s *ConfigStore) GetString(key string) string {
	var v string
	if ok, err := s.LoadSection(key, &v); err == nil && ok {
		return strings.TrimSpace(v)
	}
	return ""
}

// SetString atomically stores a trimmed top-level string section, omitting the key when empty.
func (s *ConfigStore) SetString(key, val string) error {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		return s.SaveSection(key, nil)
	}
	return s.SaveSection(key, trimmed)
}

func (s *ConfigStore) readRawMapLocked() map[string]json.RawMessage {
	raw, err := os.ReadFile(s.path)
	if err != nil || len(raw) == 0 {
		return make(map[string]json.RawMessage)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return make(map[string]json.RawMessage)
	}
	return m
}

func (s *ConfigStore) writeRawMapLocked(sections map[string]json.RawMessage) error {
	data, err := json.MarshalIndent(sections, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	_ = os.Chmod(dir, 0o700)
	ChownToSudoUser(dir)

	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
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
	if err := os.Rename(tmpPath, s.path); err != nil {
		return err
	}
	_ = os.Chmod(s.path, 0o600)
	ChownToSudoUser(s.path)
	ok = true
	return nil
}
