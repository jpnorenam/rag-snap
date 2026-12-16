package authz

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	fgaclient "github.com/openfga/go-sdk/client"
	"github.com/openfga/go-sdk/credentials"
)

func TestEscapeRoundTrip(t *testing.T) {
	for _, id := range []string{"plain", "a:b", "a#b", "a/b", "100%", "with space", "*", "a*b", "tab\there"} {
		esc := escapeID(id)
		if strings.ContainsAny(esc, ":#/ \t") {
			t.Fatalf("escapeID(%q) = %q still contains a reserved character", id, esc)
		}
		if got := unescapeID(esc); got != id {
			t.Errorf("round trip %q -> %q -> %q", id, esc, got)
		}
	}
	if User("*") == Everyone {
		t.Fatal("a subject named * must not become the public wildcard")
	}
}

func TestSplitObject(t *testing.T) {
	typ, id, rel := SplitObject(TeamMembers("a:b"))
	if typ != TypeTeam || id != "a:b" || rel != RelMember {
		t.Fatalf("SplitObject = %q %q %q", typ, id, rel)
	}
	if typ, id, _ := SplitObject(Everyone); typ != TypeUser || id != "*" {
		t.Fatalf("wildcard split = %q %q", typ, id)
	}
}

func TestConfigValidate(t *testing.T) {
	if err := (Config{}).Validate(); err != nil {
		t.Fatalf("disabled config must validate: %v", err)
	}
	err := Config{APIURL: "http://fga:8080"}.Validate()
	if err == nil {
		t.Fatal("incomplete config must fail")
	}
	for _, want := range []string{ConfStoreID, EnvAPIToken} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %s", err, want)
		}
	}
}

func TestPruneDropsEmptyMetadata(t *testing.T) {
	a := prune(map[string]any{"type": "user", "relations": map[string]any{}, "metadata": nil})
	b := prune(map[string]any{"type": "user"})
	if len(a.(map[string]any)) != len(b.(map[string]any)) {
		t.Fatalf("prune mismatch: %v vs %v", a, b)
	}
}

// testServer returns a Config for a fresh store on the OpenFGA server at
// OPENFGA_TEST_URL (with preshared key OPENFGA_TEST_TOKEN, default "testkey"),
// or skips. CI and local runs start one with:
//
//	docker run -d -p 8080:8080 openfga/openfga:v1.23.0 run \
//	  --authn-method=preshared --authn-preshared-keys=testkey
func testServer(t *testing.T) Config {
	t.Helper()
	url := os.Getenv("OPENFGA_TEST_URL")
	if url == "" {
		t.Skip("OPENFGA_TEST_URL not set; skipping tests against a real OpenFGA server")
	}
	token := os.Getenv("OPENFGA_TEST_TOKEN")
	if token == "" {
		token = "testkey"
	}
	cfg := Config{APIURL: url, Token: token}
	c, err := fgaclient.NewSdkClient(&fgaclient.ClientConfiguration{ApiUrl: url, Credentials: &credentials.Credentials{
		Method: credentials.CredentialsMethodApiToken, Config: &credentials.Config{ApiToken: token},
	}})
	if err != nil {
		t.Fatal(err)
	}
	store, err := c.CreateStore(context.Background()).Body(fgaclient.ClientCreateStoreRequest{Name: t.Name()}).Execute()
	if err != nil {
		t.Fatalf("creating store: %v", err)
	}
	cfg.StoreID = store.Id
	return cfg
}

func TestSyncModelWritesOnceAndReuses(t *testing.T) {
	cfg := testServer(t)
	ctx := context.Background()
	first, err := New(ctx, cfg, nil)
	if err != nil {
		t.Fatalf("first start: %v", err)
	}
	if first.ModelID() == "" {
		t.Fatal("no model pinned")
	}
	second, err := New(ctx, cfg, nil)
	if err != nil {
		t.Fatalf("restart: %v", err)
	}
	if second.ModelID() != first.ModelID() {
		t.Fatalf("restart wrote a new model: %s != %s", second.ModelID(), first.ModelID())
	}
}

func TestSyncModelRollbackReusesItsOwnModel(t *testing.T) {
	cfg := testServer(t)
	ctx := context.Background()
	ours, err := New(ctx, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	// A "newer" daemon writes a different model on top.
	other := `{"schema_version":"1.1","type_definitions":[{"type":"user"},{"type":"doc","relations":{"viewer":{"this":{}}},"metadata":{"relations":{"viewer":{"directly_related_user_types":[{"type":"user"}]}}}}]}`
	var req fgaclient.ClientWriteAuthorizationModelRequest
	if err := json.Unmarshal([]byte(other), &req); err != nil {
		t.Fatal(err)
	}
	if _, err := ours.fga.WriteAuthorizationModel(ctx).Body(req).Execute(); err != nil {
		t.Fatal(err)
	}
	again, err := New(ctx, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if again.ModelID() != ours.ModelID() {
		t.Fatalf("rollback did not reuse its model: %s != %s", again.ModelID(), ours.ModelID())
	}
}

func TestChecksWithContextualGroups(t *testing.T) {
	cfg := testServer(t)
	ctx := context.Background()
	c, err := New(ctx, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(c.Write(ctx, []Tuple{
		{User: Instance, Relation: RelInstance, Object: Team("docs")},
		{User: GroupMembers("rag-docs"), Relation: RelCurator, Object: Team("docs")},
		{User: Team("docs"), Relation: RelTeam, Object: KnowledgeBase("ubuntu-docs")},
		{User: Everyone, Relation: RelViewer, Object: KnowledgeBase("public-faq")},
	}, nil))

	curator := Principal{Subject: "dan", Groups: []string{"rag-docs"}}
	nobody := Principal{Subject: "ed"}

	ok, err := c.Check(ctx, curator, RelEditor, KnowledgeBase("ubuntu-docs"))
	must(err)
	if !ok {
		t.Fatal("group curator should edit the team's base")
	}
	ok, err = c.Check(ctx, nobody, RelViewer, KnowledgeBase("ubuntu-docs"))
	must(err)
	if ok {
		t.Fatal("a user outside the group must not view the base")
	}

	res, err := c.BatchCheck(ctx, curator, []Check{
		{RelViewer, KnowledgeBase("ubuntu-docs")},
		{RelManager, KnowledgeBase("ubuntu-docs")},
		{RelViewer, KnowledgeBase("public-faq")},
	})
	must(err)
	if !slices.Equal(res, []bool{true, false, true}) {
		t.Fatalf("batch = %v", res)
	}

	ids, err := c.ListObjects(ctx, nobody, RelViewer, TypeKnowledgeBase)
	must(err)
	if !slices.Equal(ids, []string{"public-faq"}) {
		t.Fatalf("list = %v", ids)
	}
}

func TestReadPaginatesAndDeleteAll(t *testing.T) {
	cfg := testServer(t)
	ctx := context.Background()
	c, err := New(ctx, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	kb := KnowledgeBase("big")
	tuples := make([]Tuple, 0, 150)
	for i := range 150 {
		tuples = append(tuples, Tuple{User: User("u" + strconv.Itoa(i)), Relation: RelViewer, Object: kb})
	}
	if err := c.Write(ctx, tuples[:100], nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Write(ctx, tuples[100:], nil); err != nil {
		t.Fatal(err)
	}
	got, err := c.Read(ctx, Tuple{Object: kb})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 150 {
		t.Fatalf("read %d tuples, want 150", len(got))
	}
	if err := c.DeleteAll(ctx, got); err != nil {
		t.Fatal(err)
	}
	if left, _ := c.Read(ctx, Tuple{Object: kb}); len(left) != 0 {
		t.Fatalf("%d tuples left", len(left))
	}
}

func TestUnreachableFailsClosed(t *testing.T) {
	_, err := New(context.Background(), Config{APIURL: "http://127.0.0.1:1", StoreID: "01H0000000000000000000000", Token: "x"}, nil)
	if err == nil {
		t.Fatal("an unreachable server must fail")
	}
}
