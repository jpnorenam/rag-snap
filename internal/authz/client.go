package authz

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"reflect"
	"strconv"
	"time"

	fga "github.com/openfga/go-sdk"
	fgaclient "github.com/openfga/go-sdk/client"
	"github.com/openfga/go-sdk/credentials"
)

// modelJSON is model.fga compiled by the fga CLI (see the authz-model make
// target); CI checks the two stay in sync.
//
//go:embed model.json
var modelJSON []byte

// callTimeout bounds every OpenFGA call, so an outage turns into a prompt 503
// rather than a hung request.
const callTimeout = 5 * time.Second

// writeBatch is the most tuples sent in one write: OpenFGA's default limit is
// 100 per request.
const writeBatch = 100

// Client is an OpenFGA client pinned to the authorization model ragd owns.
type Client struct {
	fga     *fgaclient.OpenFgaClient
	storeID string
	modelID string
}

// New builds a client for cfg and syncs the embedded model into the store
// (see SyncModel). Any failure means authorization is unavailable: the caller
// keeps the remote listener down.
func New(ctx context.Context, cfg Config, httpClient *http.Client) (*Client, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	conf := &fgaclient.ClientConfiguration{
		ApiUrl:  cfg.APIURL,
		StoreId: cfg.StoreID,
		Credentials: &credentials.Credentials{
			Method: credentials.CredentialsMethodApiToken,
			Config: &credentials.Config{ApiToken: cfg.Token},
		},
		// One retry keeps an outage's 503 prompt.
		RetryParams: &fga.RetryParams{MaxRetry: 1, MinWaitInMs: 100},
		HTTPClient:  httpClient,
	}
	c, err := fgaclient.NewSdkClient(conf)
	if err != nil {
		return nil, fmt.Errorf("configuring OpenFGA client: %w", err)
	}
	cl := &Client{fga: c, storeID: cfg.StoreID}
	if err := cl.SyncModel(ctx); err != nil {
		return nil, err
	}
	return cl, nil
}

// ModelID is the pinned authorization model ID.
func (c *Client) ModelID() string { return c.modelID }

// SyncModel makes the store hold the embedded model and pins it: if one of the
// store's most recent models equals it semantically, that model is reused
// (so a restart, or a rollback to a version whose model is still recent,
// writes nothing); otherwise the embedded model is written.
func (c *Client) SyncModel(ctx context.Context) error {
	var want fgaclient.ClientWriteAuthorizationModelRequest
	if err := json.Unmarshal(modelJSON, &want); err != nil {
		return fmt.Errorf("parsing embedded authorization model: %w", err)
	}
	wantNorm, err := normalizeModel(want.SchemaVersion, want.TypeDefinitions, want.GetConditions())
	if err != nil {
		return err
	}

	cctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	pageSize := int32(20)
	models, err := c.fga.ReadAuthorizationModels(cctx).
		Options(fgaclient.ClientReadAuthorizationModelsOptions{PageSize: &pageSize}).Execute()
	if err != nil {
		return unavailable("reading authorization models", err)
	}
	for _, m := range models.AuthorizationModels {
		got, err := normalizeModel(m.SchemaVersion, m.TypeDefinitions, m.GetConditions())
		if err != nil {
			continue
		}
		if reflect.DeepEqual(got, wantNorm) {
			c.modelID = m.Id
			return nil
		}
	}

	wctx, wcancel := context.WithTimeout(ctx, callTimeout)
	defer wcancel()
	resp, err := c.fga.WriteAuthorizationModel(wctx).Body(want).Execute()
	if err != nil {
		return unavailable("writing the authorization model", err)
	}
	c.modelID = resp.AuthorizationModelId
	log.Printf("authz: wrote authorization model %s to store %s", c.modelID, c.storeID)
	return nil
}

// normalizeModel renders a model as generic JSON with empty values dropped, so
// a model read back from the store (which fills in empty metadata) compares
// equal to the embedded one.
func normalizeModel(schema string, types []fga.TypeDefinition, conds map[string]fga.Condition) (any, error) {
	raw, err := json.Marshal(map[string]any{"schema_version": schema, "type_definitions": types, "conditions": conds})
	if err != nil {
		return nil, err
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	return prune(v), nil
}

// prune drops nulls, empty strings, empty maps and empty slices recursively.
func prune(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, e := range t {
			if p := prune(e); !isEmpty(p) {
				out[k] = p
			}
		}
		return out
	case []any:
		out := make([]any, 0, len(t))
		for _, e := range t {
			out = append(out, prune(e))
		}
		return out
	}
	return v
}

func isEmpty(v any) bool {
	switch t := v.(type) {
	case nil:
		return true
	case string:
		return t == ""
	case map[string]any:
		return len(t) == 0
	case []any:
		return len(t) == 0
	}
	return false
}

// contextual returns the membership tuples for p's groups, capped at
// MaxContextualGroups with a warning.
func contextual(p Principal) []fgaclient.ClientContextualTupleKey {
	groups := p.Groups
	if len(groups) > MaxContextualGroups {
		log.Printf("authz: principal %q has %d groups; only the first %d are used. Narrow them with auth.oidc.groups.filter",
			p.Subject, len(groups), MaxContextualGroups)
		groups = groups[:MaxContextualGroups]
	}
	out := make([]fgaclient.ClientContextualTupleKey, 0, len(groups))
	user := User(p.Subject)
	for _, g := range groups {
		out = append(out, fgaclient.ClientContextualTupleKey{User: user, Relation: RelMember, Object: Object(TypeGroup, g)})
	}
	return out
}

// Check reports whether p has relation on object.
func (c *Client) Check(ctx context.Context, p Principal, relation, object string) (bool, error) {
	cctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	resp, err := c.fga.Check(cctx).
		Body(fgaclient.ClientCheckRequest{
			User: User(p.Subject), Relation: relation, Object: object,
			ContextualTuples: contextual(p),
		}).
		Options(fgaclient.ClientCheckOptions{AuthorizationModelId: &c.modelID}).
		Execute()
	if err != nil {
		return false, unavailable("check", err)
	}
	return resp.GetAllowed(), nil
}

// BatchCheck runs checks for p in one request and returns the results in the
// same order. Any per-item error fails the whole batch (fail closed).
func (c *Client) BatchCheck(ctx context.Context, p Principal, checks []Check) ([]bool, error) {
	if len(checks) == 0 {
		return nil, nil
	}
	user, ctxTuples := User(p.Subject), contextual(p)
	items := make([]fgaclient.ClientBatchCheckItem, len(checks))
	for i, ch := range checks {
		items[i] = fgaclient.ClientBatchCheckItem{
			User: user, Relation: ch.Relation, Object: ch.Object,
			CorrelationId:    strconv.Itoa(i),
			ContextualTuples: ctxTuples,
		}
	}
	cctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	resp, err := c.fga.BatchCheck(cctx).
		Body(fgaclient.ClientBatchCheckRequest{Checks: items}).
		Options(fgaclient.BatchCheckOptions{AuthorizationModelId: &c.modelID}).
		Execute()
	if err != nil {
		return nil, unavailable("batch check", err)
	}
	out := make([]bool, len(checks))
	results := resp.GetResult()
	for i := range checks {
		r, ok := results[strconv.Itoa(i)]
		if !ok {
			return nil, unavailable("batch check", fmt.Errorf("no result for item %d", i))
		}
		if r.Error != nil {
			return nil, unavailable("batch check", fmt.Errorf("item %d: %s", i, r.Error.GetMessage()))
		}
		out[i] = r.GetAllowed()
	}
	return out, nil
}

// ListObjects returns the unescaped IDs of the objects of typ on which p has
// relation.
func (c *Client) ListObjects(ctx context.Context, p Principal, relation, typ string) ([]string, error) {
	cctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	resp, err := c.fga.ListObjects(cctx).
		Body(fgaclient.ClientListObjectsRequest{
			User: User(p.Subject), Relation: relation, Type: typ,
			ContextualTuples: contextual(p),
		}).
		Options(fgaclient.ClientListObjectsOptions{AuthorizationModelId: &c.modelID}).
		Execute()
	if err != nil {
		return nil, unavailable("list objects", err)
	}
	ids := make([]string, 0, len(resp.Objects))
	for _, o := range resp.Objects {
		_, id, _ := SplitObject(o)
		ids = append(ids, id)
	}
	return ids, nil
}

// Read returns every tuple matching the filter, following pagination. Empty
// fields match anything, with OpenFGA's rule that a type-only object
// ("knowledge_base:") needs a user.
func (c *Client) Read(ctx context.Context, filter Tuple) ([]Tuple, error) {
	req := fgaclient.ClientReadRequest{}
	if filter.User != "" {
		req.User = &filter.User
	}
	if filter.Relation != "" {
		req.Relation = &filter.Relation
	}
	if filter.Object != "" {
		req.Object = &filter.Object
	}
	var (
		out   []Tuple
		token string
		size  = int32(100)
	)
	for {
		opts := fgaclient.ClientReadOptions{PageSize: &size}
		if token != "" {
			opts.ContinuationToken = &token
		}
		cctx, cancel := context.WithTimeout(ctx, callTimeout)
		resp, err := c.fga.Read(cctx).Body(req).Options(opts).Execute()
		cancel()
		if err != nil {
			return nil, unavailable("read", err)
		}
		for _, t := range resp.Tuples {
			out = append(out, Tuple{User: t.Key.User, Relation: t.Key.Relation, Object: t.Key.Object})
		}
		if resp.ContinuationToken == "" {
			return out, nil
		}
		token = resp.ContinuationToken
	}
}

// Exists reports whether exactly this tuple is stored.
func (c *Client) Exists(ctx context.Context, t Tuple) (bool, error) {
	got, err := c.Read(ctx, t)
	if err != nil {
		return false, err
	}
	for _, g := range got {
		if g == t {
			return true, nil
		}
	}
	return false, nil
}

// Write writes and deletes tuples in one transaction (both at most writeBatch
// combined). Callers make grants idempotent by checking Exists first.
func (c *Client) Write(ctx context.Context, writes, deletes []Tuple) error {
	if len(writes) == 0 && len(deletes) == 0 {
		return nil
	}
	if len(writes)+len(deletes) > writeBatch {
		return fmt.Errorf("authz: %d tuple changes exceed one transaction (%d)", len(writes)+len(deletes), writeBatch)
	}
	req := fgaclient.ClientWriteRequest{}
	for _, t := range writes {
		req.Writes = append(req.Writes, fgaclient.ClientTupleKey{User: t.User, Relation: t.Relation, Object: t.Object})
	}
	for _, t := range deletes {
		req.Deletes = append(req.Deletes, fgaclient.ClientTupleKeyWithoutCondition{User: t.User, Relation: t.Relation, Object: t.Object})
	}
	cctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	if _, err := c.fga.Write(cctx).Body(req).
		Options(fgaclient.ClientWriteOptions{AuthorizationModelId: &c.modelID}).Execute(); err != nil {
		return unavailable("write", err)
	}
	return nil
}

// DeleteAll deletes tuples in transactions of at most writeBatch.
func (c *Client) DeleteAll(ctx context.Context, tuples []Tuple) error {
	for start := 0; start < len(tuples); start += writeBatch {
		end := min(start+writeBatch, len(tuples))
		if err := c.Write(ctx, nil, tuples[start:end]); err != nil {
			return err
		}
	}
	return nil
}
