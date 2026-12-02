package storage

import (
	"fmt"
	"maps"
	"os"
	"strings"
)

// Config is the layered configuration store: package defaults overridden by
// user values (see ConfigType).
type Config interface {
	Set(key, value string, confType ConfigType) error
	SetDocument(key string, value any, confType ConfigType) error
	Get(key string) (map[string]any, error)
	GetAll() (map[string]any, error)
	GetAllFromLayer(confType ConfigType) (map[string]any, error)
	Unset(key string, confType ConfigType) error
}

type config struct {
	storage storage
}

// NewConfig returns the configuration store. It is backed by snapctl, unless
// RAG_CONFIG_FILE names a JSON file, in which case it is backed by that file and is
// read-only (see FileStorage). The variable is the only selector: the snap never sets
// it, so a snap install always uses snapctl.
func NewConfig() Config {
	if path := os.Getenv(EnvConfigFile); path != "" {
		return &config{storage: NewFileStorage(path)}
	}
	return &config{storage: NewSnapctlStorage()}
}

// IsWritable reports whether cfg accepts writes. A store opts out by implementing
// Writable() bool; any other store, including test fakes, is writable. Callers use
// it to refuse a write up front, with the reason that actually applies, instead of
// failing on validation that would not matter.
func IsWritable(cfg Config) bool {
	if w, ok := cfg.(interface{ Writable() bool }); ok {
		return w.Writable()
	}
	return true
}

// Writable reports whether the backing storage accepts writes.
func (c *config) Writable() bool { return c.readOnly() == nil }

// readOnly returns the backing storage's read-only error, or nil when it accepts
// writes. A storage opts out of writes by implementing readOnlyError.
func (c *config) readOnly() error {
	if ro, ok := c.storage.(interface{ readOnlyError() error }); ok {
		return ro.readOnlyError()
	}
	return nil
}

const configKeyPrefix = "config"

// ConfigType names a configuration layer. It is exported because it appears in the
// Config interface's method signatures: an unexported layer type would make Config
// unimplementable outside this package.
type ConfigType string

// config precedence, from lowest to highest
var confPrecedence = []ConfigType{
	PackageConfig, // values set by the package
	UserConfig,    // values set by the user, overriding all others
}

// config types
const (
	PackageConfig ConfigType = "package"
	UserConfig    ConfigType = "user"
)

// Set sets a configuration value
func (c *config) Set(key, value string, confType ConfigType) error {
	if err := c.readOnly(); err != nil {
		return err
	}

	// User configs are overrides, reject unknown keys
	if confType == UserConfig {
		valMap, err := c.Get(key)
		if err != nil {
			return fmt.Errorf("error checking existing keys: %s", err)
		}
		if len(valMap) == 0 {
			return fmt.Errorf("unknown key")
		}
	}

	return c.storage.Set(c.nestKeys(confType, key), value)
}

// SetDocument sets a configuration value that is primitive or an object
func (c *config) SetDocument(key string, value any, confType ConfigType) error {
	if err := c.readOnly(); err != nil {
		return err
	}
	return c.storage.SetDocument(c.nestKeys(confType, key), value)
}

// Get returns one or more configuration fields in as a flat map, after applying precedence rules
// If the value is a single primitive value, the map will have one entry with the full key
func (c *config) Get(key string) (map[string]any, error) {
	configs, err := c.loadConfigs()
	if err != nil {
		return nil, err
	}

	// Filter to needed keys
	for k := range configs {
		// Only keep exact key matches for both primitives and objects
		// e.g. model and model.source
		if k != key && !strings.HasPrefix(k, key+".") {
			delete(configs, k)
		}
	}

	return configs, nil
}

// GetAll returns all configurations as a flattened map
func (c *config) GetAll() (map[string]any, error) {
	return c.loadConfigs()
}

// GetAllFromLayer returns the configurations of a single layer as a flattened map,
// without applying precedence. Callers use it to tell where an effective value comes
// from: a key present in the user layer is an override, everything else is a package
// value. A layer that has never been written is not an error, it is empty.
func (c *config) GetAllFromLayer(confType ConfigType) (map[string]any, error) {
	values, err := c.storage.Get(configKeyPrefix)
	if err != nil {
		return nil, err
	}

	layer, found := values[string(confType)]
	if !found {
		return map[string]any{}, nil
	}

	layerMap, ok := layer.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("unexpected type %T for config layer %q", layer, confType)
	}

	return c.flattenMap(layerMap), nil
}

func (c *config) Unset(key string, confType ConfigType) error {
	if err := c.readOnly(); err != nil {
		return err
	}
	return c.storage.Unset(c.nestKeys(confType, key))
}

// loadConfigs loads all configurations as a flattened map, after applying precedence rules
func (c *config) loadConfigs() (map[string]any, error) {
	values, err := c.storage.Get(configKeyPrefix)
	if err != nil {
		return nil, err
	}

	// Load configurations in the order of precedence
	var finalMap = make(map[string]any)
	for _, k := range confPrecedence {
		if v, found := values[string(k)]; found {
			maps.Copy(
				finalMap,
				c.flattenMap(v.(map[string]any)),
			)
		}
	}

	return finalMap, nil
}

// flattenMap creates a single-level map with dot-separated keys
func (c *config) flattenMap(input map[string]any) map[string]any {
	flatMap := make(map[string]any)

	var recurse func(map[string]any, string)
	recurse = func(m map[string]any, prefix string) {
		for k, v := range m {
			fullKey := k
			if prefix != "" {
				fullKey = prefix + "." + k
			}
			switch val := v.(type) {
			case map[string]any:
				recurse(val, fullKey)
			default:
				flatMap[fullKey] = val
			}
		}
	}
	recurse(input, "")

	return flatMap
}

// nestKeys creates a dot-separated key with the expected prefix
func (c *config) nestKeys(confType ConfigType, key string) string {
	if key == "." { // special case, referencing the parent
		return configKeyPrefix + "." + string(confType)
	}
	return strings.Join([]string{configKeyPrefix, string(confType), key}, ".")
}
