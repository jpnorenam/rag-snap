package api

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/chat"
	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
	"github.com/jpnorenam/rag-snap/cmd/cli/common"
	"github.com/jpnorenam/rag-snap/cmd/cli/config"
	"github.com/jpnorenam/rag-snap/internal/authz"
	"github.com/jpnorenam/rag-snap/pkg/paths"
)

// Config keys the daemon reads from the snapctl-backed store. These mirror the
// keys the CLI uses (so a single config seeds both), plus the api.socket.* keys
// introduced for the daemon.
const (
	confOpenAiHTTPHost = "chat.http.host"
	confOpenAiHTTPPort = "chat.http.port"
	confOpenAiHTTPPath = "chat.http.path"
	confOpenAiHTTPTLS  = "chat.http.tls"

	confOpenSearchHTTPHost = "knowledge.http.host"
	confOpenSearchHTTPPort = "knowledge.http.port"
	confOpenSearchHTTPTLS  = "knowledge.http.tls"

	confTikaHTTPHost = "tika.http.host"
	confTikaHTTPPort = "tika.http.port"
	confTikaHTTPPath = "tika.http.path"
	confTikaHTTPTLS  = "tika.http.tls"

	confAPISocketGroup = "api.socket.group"
	confAPISocketMode  = "api.socket.mode"

	confAPILoopbackEnabled = "api.loopback.enabled"
	confAPILoopbackAddress = "api.loopback.address"
)

// Backend names used as keys in the BackendURLs map and readiness tracker.
const (
	backendOpenAI     = "openai"
	backendOpenSearch = "opensearch"
	backendTika       = "tika"
)

// Defaults applied when a key is unset.
const (
	defaultSocketGroup = "rag"
	// defaultSocketMode is 0666 (world-connectable) because the socket cannot be
	// chowned to api.socket.group under strict confinement; the SO_PEERCRED check
	// is the access gate, not the file mode. See socket.go / design Decision 1.
	defaultSocketMode = 0o666

	// defaultLoopbackAddress binds an OS-assigned port on the loopback interface.
	// The resolved port is discovered at runtime and reported in GET /1.0.
	defaultLoopbackAddress = "127.0.0.1:0"
)

// LoopbackConfig describes the opt-in loopback TCP listener. It is disabled by
// default; when enabled the daemon serves the same /1.0 API it serves over the
// unix socket, authenticated by the localhost bearer token instead of peercred.
type LoopbackConfig struct {
	// Enabled controls whether the daemon opens the loopback listener at all
	// (api.loopback.enabled, default false — opt-in like the daemon itself).
	Enabled bool
	// Address is the loopback bind address (api.loopback.address, default
	// 127.0.0.1:0). A non-loopback value is refused by listenLoopback.
	Address string
}

// ResolveLoopbackConfig reads the api.loopback.* keys, applying defaults when
// unset. Like ResolveSocketConfig it never returns an error for a missing key:
// the listener is opt-in and simply stays off when the key is absent.
func ResolveLoopbackConfig(ctx *common.Context) LoopbackConfig {
	address, _ := config.GetString(ctx.Config, confAPILoopbackAddress)
	if address == "" {
		address = defaultLoopbackAddress
	}
	return LoopbackConfig{
		Enabled: getBool(ctx, confAPILoopbackEnabled, false),
		Address: address,
	}
}

// ResolveBackendURLs builds the service URL map from config. It is the daemon's
// equivalent of the CLI's serverApiUrls and reads the same keys. Missing keys
// yield an error so the daemon fails loudly on a half-configured install.
func ResolveBackendURLs(ctx *common.Context) (map[string]string, error) {
	// An invalid chat.api fails startup like a missing chat.http.host would,
	// rather than surfacing later as an opaque error on the first chat turn.
	chatAPI, _ := config.GetString(ctx.Config, chat.ConfAPI)
	if _, err := chat.ResolveAPI(chatAPI); err != nil {
		return nil, err
	}

	openAiHost, err := requireString(ctx, confOpenAiHTTPHost)
	if err != nil {
		return nil, err
	}
	openAiPort, err := requireString(ctx, confOpenAiHTTPPort)
	if err != nil {
		return nil, err
	}
	openAiPath, _ := config.GetString(ctx.Config, confOpenAiHTTPPath)

	osHost, err := requireString(ctx, confOpenSearchHTTPHost)
	if err != nil {
		return nil, err
	}
	osPort, err := requireString(ctx, confOpenSearchHTTPPort)
	if err != nil {
		return nil, err
	}

	tikaHost, err := requireString(ctx, confTikaHTTPHost)
	if err != nil {
		return nil, err
	}
	tikaPort, err := requireString(ctx, confTikaHTTPPort)
	if err != nil {
		return nil, err
	}
	tikaPath, _ := config.GetString(ctx.Config, confTikaHTTPPath)

	return map[string]string{
		backendOpenAI:     buildURL(openAiHost, openAiPort, openAiPath, getBool(ctx, confOpenAiHTTPTLS, false)),
		backendOpenSearch: buildURL(osHost, osPort, "", getBool(ctx, confOpenSearchHTTPTLS, true)),
		backendTika:       buildURL(tikaHost, tikaPort, tikaPath, getBool(ctx, confTikaHTTPTLS, false)),
	}, nil
}

// ResolveKapaClient builds the daemon's kapa.ai client from kapa.enabled and
// kapa.project.id config plus the KAPA_API_KEY/KAPA_PROJECT_ID environment, using
// the same rule as the CLI (knowledge.ResolveKapaClient). It is resolved once at
// server construction like the other backends, so a config or systemd drop-in
// change needs a ragd restart. Returns nil when kapa.ai is disabled or not
// configured.
func ResolveKapaClient(ctx *common.Context) *knowledge.KapaClient {
	// The daemon reads the API key from its environment only (a systemd drop-in).
	return knowledge.ResolveKapaClient(knowledge.KapaSettings(ctx.Config, os.Getenv))
}

// ResolveSocketConfig builds the socket config from the state dir (paths.StateDir)
// and the api.socket.* keys, applying defaults when unset.
func ResolveSocketConfig(ctx *common.Context) SocketConfig {
	base := paths.StateDir()

	group, _ := config.GetString(ctx.Config, confAPISocketGroup)
	if group == "" {
		group = defaultSocketGroup
	}

	mode := os.FileMode(defaultSocketMode)
	if raw, _ := config.GetString(ctx.Config, confAPISocketMode); raw != "" {
		if parsed, err := strconv.ParseUint(raw, 8, 32); err == nil {
			mode = os.FileMode(parsed)
		}
	}

	return SocketConfig{
		Path:  filepath.Join(base, "ragd", "unix.socket"),
		Group: group,
		Mode:  mode,
	}
}

func requireString(ctx *common.Context, key string) (string, error) {
	val, err := config.GetString(ctx.Config, key)
	if err != nil {
		return "", err
	}
	if val == "" {
		return "", fmt.Errorf("config key %q is not set", key)
	}
	return val, nil
}

func getBool(ctx *common.Context, key string, fallback bool) bool {
	val, err := config.GetString(ctx.Config, key)
	if err != nil || val == "" {
		return fallback
	}
	return val == "true" || val == "1"
}

func buildURL(host, port, path string, secure bool) string {
	u := url.URL{Host: fmt.Sprintf("%s:%s", host, port), Path: path}
	if secure {
		u.Scheme = "https"
	} else {
		u.Scheme = "http"
	}
	return u.String()
}

// Remote listener and OIDC keys. They are package-scoped and deliberately NOT
// registered by the snap's apps/package-config.sh, so a snap user cannot set
// them (user `set` rejects unknown keys). The charmed rock renders them into
// RAG_CONFIG_FILE from `juju config` and the oauth relation.
const (
	confAPIRemoteEnabled     = "api.remote.enabled"
	confAPIRemoteAddress     = "api.remote.address"
	confAPIRemoteURL         = "api.remote.url"
	confAPIRemoteEgressAllow = "api.remote.egress.allow"

	confOIDCIssuer       = "auth.oidc.issuer"
	confOIDCClientID     = "auth.oidc.client.id"
	confOIDCAudience     = "auth.oidc.audience"
	confOIDCScopes       = "auth.oidc.scopes"
	confOIDCGroupsClaim  = "auth.oidc.groups.claim"
	confOIDCGroupsFilter = "auth.oidc.groups.filter"
	confAuthAdminGroups  = "auth.admin.groups"
)

// Environment variables carrying the remote listener's secrets. Secrets never
// live in config.
const (
	envOIDCClientSecret = "OIDC_CLIENT_SECRET"
	envSessionKey       = "RAG_SESSION_KEY"
)

const (
	defaultRemoteAddress = ":8080"
	defaultOIDCScopes    = "openid email profile offline_access"
	defaultGroupsClaim   = "groups"
)

// RemoteConfig describes the opt-in remote listener and its OIDC settings. It is
// disabled by default and, when enabled, must pass Validate before it is bound.
type RemoteConfig struct {
	Enabled bool
	// Address is the bind address (api.remote.address, default :8080). The
	// listener serves plain HTTP: TLS is terminated by the ingress.
	Address string
	// URL is the external https:// URL (api.remote.url), the only source for
	// redirect URIs, the expected Origin and the cookie scope.
	URL string
	// EgressAllow lists CIDRs and hostnames remote principals may fetch from even
	// though they are private (api.remote.egress.allow).
	EgressAllow []string

	Issuer   string
	ClientID string
	// Audience is the expected access-token audience (auth.oidc.audience),
	// defaulting to ClientID.
	Audience string
	Scopes   []string
	// GroupsClaim names the claim holding the groups (default "groups").
	GroupsClaim string
	// GroupsFilter, when set, keeps only groups starting with this prefix.
	GroupsFilter string
	// AdminGroups lists the groups whose members are administrators.
	AdminGroups []string

	// ClientSecret is OIDC_CLIENT_SECRET, read from the environment.
	ClientSecret string

	// Authz is the optional OpenFGA backend (auth.openfga.*). When it is
	// enabled every authenticated principal is admitted and authorized per
	// route; when it is not, only administrators are admitted.
	Authz authz.Config
}

// ResolveRemoteConfig reads the api.remote.* and auth.* keys plus the client
// secret from the environment, applying code defaults. Like the loopback config
// it never fails on a missing key; Validate reports what is missing.
func ResolveRemoteConfig(ctx *common.Context) RemoteConfig {
	get := func(key string) string {
		v, _ := config.GetString(ctx.Config, key)
		return strings.TrimSpace(v)
	}
	cfg := RemoteConfig{
		Enabled:      getBool(ctx, confAPIRemoteEnabled, false),
		Address:      get(confAPIRemoteAddress),
		URL:          strings.TrimRight(get(confAPIRemoteURL), "/"),
		EgressAllow:  splitList(get(confAPIRemoteEgressAllow)),
		Issuer:       get(confOIDCIssuer),
		ClientID:     get(confOIDCClientID),
		Audience:     get(confOIDCAudience),
		Scopes:       splitList(get(confOIDCScopes)),
		GroupsClaim:  get(confOIDCGroupsClaim),
		GroupsFilter: get(confOIDCGroupsFilter),
		AdminGroups:  splitList(get(confAuthAdminGroups)),
		ClientSecret: os.Getenv(envOIDCClientSecret),
		Authz: authz.Config{
			APIURL:  strings.TrimRight(get(authz.ConfAPIURL), "/"),
			StoreID: get(authz.ConfStoreID),
			Token:   os.Getenv(authz.EnvAPIToken),
		},
	}
	if cfg.Address == "" {
		cfg.Address = defaultRemoteAddress
	}
	if cfg.Audience == "" {
		cfg.Audience = cfg.ClientID
	}
	if len(cfg.Scopes) == 0 {
		cfg.Scopes = splitList(defaultOIDCScopes)
	}
	if cfg.GroupsClaim == "" {
		cfg.GroupsClaim = defaultGroupsClaim
	}
	return cfg
}

// Validate checks that an enabled remote listener is fully configured, so it
// fails closed: it returns every problem found, naming the offending key.
func (c RemoteConfig) Validate() error {
	var problems []string
	if u, err := url.Parse(c.URL); c.URL == "" {
		problems = append(problems, confAPIRemoteURL+" is not set")
	} else if err != nil || u.Scheme != "https" || u.Host == "" {
		problems = append(problems, confAPIRemoteURL+" must be an absolute https:// URL")
	}
	if c.Issuer == "" {
		problems = append(problems, confOIDCIssuer+" is not set")
	}
	if c.ClientID == "" {
		problems = append(problems, confOIDCClientID+" is not set")
	}
	if c.ClientSecret == "" {
		problems = append(problems, envOIDCClientSecret+" is not set in the environment")
	}
	if len(c.AdminGroups) == 0 {
		problems = append(problems, confAuthAdminGroups+" must list at least one group")
	}
	if err := c.Authz.Validate(); err != nil {
		problems = append(problems, err.Error())
	}
	if len(problems) > 0 {
		return fmt.Errorf("remote listener not started: %s", strings.Join(problems, "; "))
	}
	return nil
}

// origin returns the scheme://host of the external URL, the only Origin a
// cookie-authenticated request may carry.
func (c RemoteConfig) origin() string {
	u, err := url.Parse(c.URL)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// splitList splits a comma- or whitespace-separated config value into its
// non-empty entries.
func splitList(raw string) []string {
	return strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n'
	})
}
