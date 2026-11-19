package api

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
)

// defaultSearchK is the default result count when the request omits one,
// matching the chat REPL's retrieval top-K.
const defaultSearchK = 15

// searchRequest is the body of POST /1.0/search.
type searchRequest struct {
	Query string   `json:"query"`
	Bases []string `json:"bases"`
	Count int      `json:"count"`
	// KapaGroups also searches kapa.ai, scoped to these source-group ids. Absent
	// or empty means kapa.ai is not queried.
	KapaGroups []string `json:"kapa_groups,omitempty"`
}

// kapaBaseLabel is the base reported for kapa.ai hits, which have no local
// knowledge base.
const kapaBaseLabel = "kapa.ai"

// searchResult is the API view of a single hit. Label is the hit's resolved
// knowledge label (stored chunk label, with index-name fallback for chunks
// ingested before labels existed), already resolved by the knowledge package.
// Matched is true when the relevance score clears knowledge.MatchScoreThreshold;
// clients show matched hits and hide the rest as similar results, so the
// threshold lives only on the server.
type searchResult struct {
	Score     float64 `json:"score"`
	Base      string  `json:"base"`
	SourceID  string  `json:"source_id"`
	CreatedAt string  `json:"created_at"`
	Label     string  `json:"label"`
	Content   string  `json:"content"`
	Matched   bool    `json:"matched"`
}

// swagger:route POST /1.0/search search search
//
// Hybrid search over knowledge bases.
//
// Runs hybrid (neural + lexical) retrieval over the named bases. Requires a
// configured embedding model when bases are given. The count caps the total
// number of local hits across all bases.
//
// Each local hit's score is the cross-encoder reranker's relevance score: a
// logit, positive when the reranker judges the chunk relevant to the query and
// negative when it does not. Each hit carries "matched": true when its score
// is greater than 0 (the match threshold, exclusive). Search always returns the
// nearest chunks, even for a query that nothing matches, so clients should use
// "matched" rather than comparing scores: the threshold is owned by the server
// and may change with the reranker. A hit without "matched" comes from an
// older daemon and counts as matching.
//
// "kapa_groups" (source-group ids) additionally searches kapa.ai, concurrently,
// for up to "count" more hits. Local hits are listed first, ordered by score,
// followed by kapa.ai hits in kapa.ai's order (their scores are rank-derived and
// not comparable); a kapa.ai hit has base "kapa.ai", label "kapa-canonical" and
// is always "matched". Absent or empty "kapa_groups" means kapa.ai is not
// queried. When kapa.ai is not configured or its request fails, the local hits
// are still returned and the response's top-level "warnings" says kapa.ai could
// not be applied. Likewise, when the local search fails but kapa.ai succeeds,
// the kapa.ai hits are returned with a warning; the request fails only when no
// queried source succeeded.
//
// A legacy (pre-v1) base among "bases" fails the request with 409 before
// anything is searched: legacy bases must be deleted and re-created.
//
//	Responses:
//	  200: syncResponse
//	  400: errorResponse
//	  403: errorResponse
//	  409: errorResponse
//	  500: errorResponse
func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	var req searchRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	req.Query = strings.TrimSpace(req.Query)
	if req.Query == "" {
		respondError(w, http.StatusBadRequest, "query is required")
		return
	}
	if len(req.Bases) == 0 && len(req.KapaGroups) == 0 {
		respondError(w, http.StatusBadRequest, "at least one knowledge base or kapa.ai source group is required")
		return
	}
	k := req.Count
	if k <= 0 {
		k = defaultSearchK
	}

	// Local search needs the embedding model and OpenSearch; resolve both before
	// starting so a misconfiguration fails the request as it always has.
	var (
		client           *knowledge.OpenSearchClient
		embeddingModelID string
	)
	if len(req.Bases) > 0 {
		var err error
		if embeddingModelID, err = s.clients.embeddingModelID(); err != nil {
			respondError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if client, err = s.clients.openSearchClient(); err != nil {
			respondError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}

	var warnings []string
	if len(req.KapaGroups) > 0 && s.kapa == nil {
		warnings = append(warnings, "kapa.ai was requested but is not configured on the daemon "+
			"(set kapa.project.id and KAPA_API_KEY, then restart ragd); showing local results only")
	}
	var indexes []string
	for _, b := range req.Bases {
		indexes = append(indexes, knowledge.FullIndexName(b))
	}
	if client != nil {
		if err := client.RefuseLegacy(r.Context(), indexes...); err != nil {
			respondError(w, sourceErrorStatus(err), err.Error())
			return
		}
	}

	// The CLI /search uses the verbatim query for both the neural and lexical
	// arms; do the same here (no LLM query rewrite for raw search).
	res := knowledge.SearchWithKapa(r.Context(), client, indexes, req.Query, req.Query, embeddingModelID,
		k, s.kapa, req.KapaGroups)
	if err := res.Err(); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if res.LocalErr != nil {
		warnings = append(warnings, "local knowledge search failed, showing kapa.ai results only: "+res.LocalErr.Error())
	}
	if res.KapaErr != nil {
		warnings = append(warnings, "kapa.ai search failed, showing local results only: "+res.KapaErr.Error())
	}

	results := make([]searchResult, 0, len(res.Hits))
	for _, h := range res.Hits {
		base := kapaBaseLabel
		if h.Index != knowledge.KapaIndexName {
			base, _ = knowledge.KnowledgeBaseNameFromIndex(h.Index)
		}
		results = append(results, searchResult{
			Score:     h.Score,
			Base:      base,
			SourceID:  h.SourceID,
			CreatedAt: h.CreatedAt,
			Label:     h.Label,
			Content:   h.Content,
			Matched:   h.Matched,
		})
	}
	respondSyncWarnings(w, results, warnings)
}
