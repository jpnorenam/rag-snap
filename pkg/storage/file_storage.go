package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
)

// EnvConfigFile names the environment variable that selects the file config store.
// When it is set, configuration is read from that JSON file instead of snapctl.
// The file is rendered by whatever manages the deployment (for the Kubernetes
// charm, `juju config`), so rag-cli treats it as read-only.
const EnvConfigFile = "RAG_CONFIG_FILE"

// ErrReadOnly is returned by every write to a read-only config store.
var ErrReadOnly = errors.New("configuration is read-only")

// FileStorage is a read-only storage backend over one JSON document shaped like the
// snapctl settings tree:
//
//	{"config": {"package": {"chat": {"http": {"host": "..."}}}, "user": {...}}}
//
// The file is re-read on every Get, so a re-rendered file takes effect on the next
// read (for ragd, on its next reload). A missing or invalid file is an error, never
// an empty config: an externally rendered file that is absent is a deployment bug.
type FileStorage struct {
	path string
}

// NewFileStorage returns a read-only storage backend over the JSON file at path.
func NewFileStorage(path string) *FileStorage {
	return &FileStorage{path: path}
}

// readOnlyError wraps ErrReadOnly with where the configuration is managed. Its
// presence is also what marks this storage read-only to config.Writable.
func (s *FileStorage) readOnlyError() error {
	return fmt.Errorf("%w: it is managed externally (%s=%s) and cannot be changed through rag-cli",
		ErrReadOnly, EnvConfigFile, s.path)
}

// Set always fails: the file store is read-only.
func (s *FileStorage) Set(_, _ string) error { return s.readOnlyError() }

// SetDocument always fails: the file store is read-only.
func (s *FileStorage) SetDocument(_ string, _ any) error { return s.readOnlyError() }

// Unset always fails: the file store is read-only.
func (s *FileStorage) Unset(_ string) error { return s.readOnlyError() }

// Get returns the value under the dot-separated key with the same shape snapctl
// returns: an object as its map, a primitive as {key: value}, and ErrorNotFound
// when the key is absent.
func (s *FileStorage) Get(key string) (map[string]any, error) {
	doc, err := s.load()
	if err != nil {
		return nil, err
	}

	var node any = doc
	for _, part := range strings.Split(key, ".") {
		m, ok := node.(map[string]any)
		if !ok {
			return nil, ErrorNotFound
		}
		if node, ok = m[part]; !ok {
			return nil, ErrorNotFound
		}
	}

	if m, ok := node.(map[string]any); ok {
		return m, nil
	}
	return map[string]any{key: node}, nil
}

// load reads and validates the whole document. The config layers must be objects:
// the layered config asserts that shape, so a malformed file is rejected here with
// a message naming the file rather than failing later.
func (s *FileStorage) load() (map[string]any, error) {
	raw, err := os.ReadFile(s.path)
	if err != nil {
		return nil, fmt.Errorf("reading config file %s: %w", s.path, err)
	}

	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("parsing config file %s: %w", s.path, err)
	}
	if doc == nil {
		return nil, fmt.Errorf("parsing config file %s: top level must be a JSON object", s.path)
	}

	if root, found := doc[configKeyPrefix]; found {
		layers, ok := root.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("parsing config file %s: %q must be an object", s.path, configKeyPrefix)
		}
		for name, layer := range layers {
			if _, ok := layer.(map[string]any); !ok {
				return nil, fmt.Errorf("parsing config file %s: %q must be an object", s.path, configKeyPrefix+"."+name)
			}
		}
	}

	return doc, nil
}
