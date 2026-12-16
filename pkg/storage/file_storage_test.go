package storage

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeConfigFile writes a config document with the given layers, shaped the way a
// charm renders it, and returns its path.
func writeConfigFile(t *testing.T, pkg, user map[string]any) string {
	t.Helper()
	layers := map[string]any{}
	if pkg != nil {
		layers[string(PackageConfig)] = pkg
	}
	if user != nil {
		layers[string(UserConfig)] = user
	}
	raw, err := json.Marshal(map[string]any{configKeyPrefix: layers})
	if err != nil {
		t.Fatal(err)
	}
	return writeRawConfigFile(t, string(raw))
}

func writeRawConfigFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(content), 0o640); err != nil {
		t.Fatal(err)
	}
	return path
}

func newFileTestConfig(path string) *config {
	return &config{storage: NewFileStorage(path)}
}

var (
	testPackageLayer = map[string]any{
		"chat":      map[string]any{"http": map[string]any{"host": "127.0.0.1", "port": "8324"}},
		"knowledge": map[string]any{"http": map[string]any{"tls": true}},
	}
	testUserLayer = map[string]any{
		"chat": map[string]any{"http": map[string]any{"port": "9000"}},
	}
)

// The file store must read exactly like snapctl through the layered config: the
// same precedence, flattening, value types and per-layer provenance.
func TestFileStoragePrecedenceAndLayers(t *testing.T) {
	c := newFileTestConfig(writeConfigFile(t, testPackageLayer, testUserLayer))

	all, err := c.GetAll()
	if err != nil {
		t.Fatal(err)
	}
	if all["chat.http.port"] != "9000" || all["chat.http.host"] != "127.0.0.1" {
		t.Fatalf("unexpected merged config: %v", all)
	}
	if all["knowledge.http.tls"] != true {
		t.Fatalf("JSON booleans must come through as booleans, as with snapctl: %v", all["knowledge.http.tls"])
	}

	pkg, err := c.GetAllFromLayer(PackageConfig)
	if err != nil {
		t.Fatal(err)
	}
	if pkg["chat.http.port"] != "8324" {
		t.Fatalf("unexpected package layer: %v", pkg)
	}
	user, err := c.GetAllFromLayer(UserConfig)
	if err != nil {
		t.Fatal(err)
	}
	if len(user) != 1 || user["chat.http.port"] != "9000" {
		t.Fatalf("user layer should hold only the override, got: %v", user)
	}

	got, err := c.Get("chat.http")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["chat.http.port"] != "9000" {
		t.Fatalf("unexpected subtree: %v", got)
	}
}

func TestFileStorageEmptyLayer(t *testing.T) {
	c := newFileTestConfig(writeConfigFile(t, testPackageLayer, nil))

	user, err := c.GetAllFromLayer(UserConfig)
	if err != nil {
		t.Fatal(err)
	}
	if len(user) != 0 {
		t.Fatalf("an absent layer should be empty, got: %v", user)
	}
}

func TestFileStorageGetShapes(t *testing.T) {
	s := NewFileStorage(writeConfigFile(t, testPackageLayer, nil))

	prim, err := s.Get("config.package.chat.http.host")
	if err != nil {
		t.Fatal(err)
	}
	if len(prim) != 1 || prim["config.package.chat.http.host"] != "127.0.0.1" {
		t.Fatalf("a primitive must come back as {key: value}, got: %v", prim)
	}

	obj, err := s.Get("config.package.chat")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := obj["http"].(map[string]any); !ok {
		t.Fatalf("an object must come back as its map, got: %v", obj)
	}

	for _, key := range []string{"config.package.nope", "config.package.chat.http.host.deeper", "other"} {
		if _, err := s.Get(key); !errors.Is(err, ErrorNotFound) {
			t.Errorf("Get(%q) error = %v, want ErrorNotFound", key, err)
		}
	}
}

// A missing or broken file is a deployment bug: it must fail loudly and name the
// file, never read as an empty config.
func TestFileStorageInvalidFiles(t *testing.T) {
	tests := map[string]string{
		"missing":          filepath.Join(t.TempDir(), "absent.json"),
		"invalid json":     writeRawConfigFile(t, "{not json"),
		"top-level array":  writeRawConfigFile(t, `["a"]`),
		"null document":    writeRawConfigFile(t, `null`),
		"config not map":   writeRawConfigFile(t, `{"config": "x"}`),
		"layer not object": writeRawConfigFile(t, `{"config": {"package": "x"}}`),
	}
	for name, path := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := newFileTestConfig(path).GetAll()
			if err == nil {
				t.Fatal("expected an error")
			}
			if !strings.Contains(err.Error(), path) {
				t.Errorf("error %q does not name the file %s", err, path)
			}
		})
	}
}

// Every write path refuses, says why, and leaves the file byte-identical.
func TestFileStorageIsReadOnly(t *testing.T) {
	path := writeConfigFile(t, testPackageLayer, testUserLayer)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	c := newFileTestConfig(path)

	if c.Writable() || IsWritable(c) {
		t.Fatal("the file store must report itself as not writable")
	}

	writes := map[string]func() error{
		"set user":        func() error { return c.Set("chat.http.port", "1", UserConfig) },
		"set unknown key": func() error { return c.Set("not.a.key", "1", UserConfig) },
		"set package":     func() error { return c.Set("chat.http.port", "1", PackageConfig) },
		"set document":    func() error { return c.SetDocument("chat", map[string]any{"a": "b"}, PackageConfig) },
		"unset":           func() error { return c.Unset("chat.http.port", UserConfig) },
	}
	for name, write := range writes {
		t.Run(name, func(t *testing.T) {
			err := write()
			if !errors.Is(err, ErrReadOnly) {
				t.Fatalf("error = %v, want ErrReadOnly", err)
			}
			if !strings.Contains(err.Error(), EnvConfigFile) {
				t.Errorf("error %q should say the config is managed through %s", err, EnvConfigFile)
			}
		})
	}

	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("the config file changed")
	}
}

// A re-rendered file is visible on the next read, which is what makes a ragd
// reload pick up new values.
func TestFileStorageRereadsFile(t *testing.T) {
	path := writeConfigFile(t, testPackageLayer, nil)
	c := newFileTestConfig(path)

	raw, _ := json.Marshal(map[string]any{configKeyPrefix: map[string]any{
		string(PackageConfig): map[string]any{"chat": map[string]any{"http": map[string]any{"host": "inference"}}},
	}})
	if err := os.WriteFile(path, raw, 0o640); err != nil {
		t.Fatal(err)
	}

	all, err := c.GetAll()
	if err != nil {
		t.Fatal(err)
	}
	if all["chat.http.host"] != "inference" {
		t.Fatalf("expected the re-rendered value, got: %v", all)
	}
}

func TestNewConfigSelectsBackend(t *testing.T) {
	path := writeConfigFile(t, testPackageLayer, nil)

	t.Setenv(EnvConfigFile, path)
	if _, ok := NewConfig().(*config).storage.(*FileStorage); !ok {
		t.Fatalf("with %s set, NewConfig must use the file store", EnvConfigFile)
	}

	t.Setenv(EnvConfigFile, "")
	cfg := NewConfig()
	if _, ok := cfg.(*config).storage.(*SnapctlStorage); !ok {
		t.Fatalf("without %s, NewConfig must use snapctl", EnvConfigFile)
	}
	if !IsWritable(cfg) {
		t.Fatal("the snapctl store must be writable")
	}
}

func TestIsWritableDefaults(t *testing.T) {
	if !IsWritable(newTestConfig(nil, nil)) {
		t.Fatal("a store without a Writable method must count as writable")
	}
	if IsWritable(&fileConfig{}) {
		t.Fatal("the debug file config is read-only")
	}
}
