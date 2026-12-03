package api

import (
	"context"
	"os"
	"path/filepath"

	"github.com/canonical/go-snapctl/env"
	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
	"github.com/jpnorenam/rag-snap/internal/chatstore"
)

// chatsRelDir is the saved-chat store location under $SNAP_COMMON, alongside the
// prompt store. $SNAP_COMMON (not $SNAP_DATA) so saved chats survive a snap
// refresh and are not reverted with a revision rollback.
const chatsRelDir = "ragd/chats"

// newChatStore resolves the store directory under $SNAP_COMMON (temp-dir fallback
// off-snap, as for the prompt store and socket). The directory itself is created
// lazily on the first save.
func newChatStore() *chatstore.Store {
	base := env.SnapCommon()
	if base == "" {
		// Outside a snap (local dev / tests), fall back to a temp dir.
		base = os.TempDir()
	}
	return chatstore.New(filepath.Join(base, chatsRelDir))
}

// filterExistingBases splits want into the base names that still exist as
// knowledge indexes and those that have since been deleted. A nil knowledge
// client (retrieval unavailable) drops every base, since none can be resolved.
// Order within each group follows want.
func filterExistingBases(ctx context.Context, kc *knowledge.OpenSearchClient, want []string) (kept, dropped []string) {
	if len(want) == 0 {
		return nil, nil
	}

	existing := map[string]bool{}
	if kc != nil {
		if idxs, err := kc.ListIndexes(ctx); err == nil {
			// A legacy base is dropped like a deleted one: it cannot be searched.
			for _, idx := range knowledge.WithoutLegacy(idxs) {
				if name, err := knowledge.KnowledgeBaseNameFromIndex(idx.Name); err == nil {
					existing[name] = true
				}
			}
		}
	}

	for _, b := range want {
		if existing[b] {
			kept = append(kept, b)
		} else {
			dropped = append(dropped, b)
		}
	}
	return kept, dropped
}

// repoTokensRelPath is the daemon's repository token store under $SNAP_COMMON,
// root-owned with mode 600 (see knowledge.TokenStore).
const repoTokensRelPath = "ragd/" + knowledge.RepoTokenFile

// newRepoTokenStore opens the daemon's token store (temp-dir fallback
// off-snap, as for the chat store).
func newRepoTokenStore() *knowledge.TokenStore {
	base := env.SnapCommon()
	if base == "" {
		base = os.TempDir()
	}
	return knowledge.NewTokenStore(filepath.Join(base, repoTokensRelPath))
}

// repoAuth is how the daemon chooses repository tokens: its own store, and
// the repo.gitea.host setting read now so a change applies without a restart.
func (s *Server) repoAuth() knowledge.RepoAuth {
	auth := knowledge.RepoAuth{Store: s.repoTokens}
	if s.ctx != nil {
		auth.GiteaHost = knowledge.GiteaHostSetting(s.ctx.Config)
	}
	return auth
}
