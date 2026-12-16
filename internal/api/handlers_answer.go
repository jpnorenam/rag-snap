package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/chat"
)

// judgedResultsInterval is how often a judged run republishes its results while the
// verdicts arrive. Progress counters are published on every verdict.
const judgedResultsInterval = 2 * time.Second

// defaultBatchTemperature matches the CLI `answer batch` default: low sampling
// temperature for deterministic, grounded answers.
const defaultBatchTemperature = 0.1

// batchManifestRequest is the prepared batch manifest accepted by
// POST /1.0/answer/batch. It mirrors chat.BatchManifest but is JSON-tagged and
// decoupled from the YAML on-disk format. The run endpoint accepts only a
// prepared manifest; deriving a manifest from a document is a separate
// operation exposed by POST /1.0/answer/build (see handleAnswerBuild and the
// rest-api-answer spec).
type batchManifestRequest struct {
	Version        string   `json:"version,omitempty"`
	Model          string   `json:"model,omitempty"`
	KnowledgeBases []string `json:"knowledge_bases,omitempty"`
	// KapaSourceGroups selects the kapa.ai source groups to retrieve from, by id.
	// Absent or empty means no kapa.ai retrieval.
	KapaSourceGroups []string `json:"kapa_source_groups,omitempty"`
	Prompt           string   `json:"prompt,omitempty"`
	// PromptRef names a stored answer_system_prompt variant to run this batch on.
	// It is mutually exclusive with the inline Prompt.
	PromptRef string `json:"prompt_ref,omitempty"`
	// Domains routes questions to requirement domains by id, applied identically
	// to the CLI's direct path.
	Domains     []batchDomainRequest `json:"domains,omitempty"`
	Temperature *float64             `json:"temperature,omitempty"`
	// Judge set to false skips judging for this run. Absent or true judges the
	// answers whenever the daemon can (see answer-judge).
	Judge     *bool                  `json:"judge,omitempty"`
	Questions []batchQuestionRequest `json:"questions"`
}

// batchQuestionRequest is a single question in a posted manifest.
type batchQuestionRequest struct {
	ID       string `json:"id,omitempty"`
	Question string `json:"question"`
	// Source is where the question came from in the extracted document; it is the
	// fallback domain match key for questions whose id is a bare sequence number.
	Source   string   `json:"source,omitempty"`
	Keywords []string `json:"keywords,omitempty"`
}

// batchDomainRequest is a single domain-routing entry in a posted manifest.
type batchDomainRequest struct {
	Match    string   `json:"match"`
	Context  string   `json:"context,omitempty"`
	Keywords []string `json:"keywords,omitempty"`
}

// domains converts the request's routing entries to the chat package's type. It
// is shared by toManifest and the handler's pre-flight validation so both see
// exactly the same list.
func (req batchManifestRequest) domains() []chat.Domain {
	if len(req.Domains) == 0 {
		return nil
	}
	domains := make([]chat.Domain, len(req.Domains))
	for i, d := range req.Domains {
		domains[i] = chat.Domain{
			Match:    d.Match,
			Context:  d.Context,
			Keywords: chat.KeywordList(d.Keywords),
		}
	}
	return domains
}

// toManifest converts the API request to the chat package's manifest type.
func (req batchManifestRequest) toManifest() *chat.BatchManifest {
	questions := make([]chat.BatchQuestion, len(req.Questions))
	for i, q := range req.Questions {
		questions[i] = chat.BatchQuestion{
			ID:       q.ID,
			Question: q.Question,
			Source:   q.Source,
			Keywords: chat.KeywordList(q.Keywords),
		}
	}
	// PromptRef is deliberately not copied: the handler resolves it against the
	// prompt store before the run, and a run manifest carrying it is an error.
	return &chat.BatchManifest{
		Version:          req.Version,
		Model:            req.Model,
		KnowledgeBases:   req.KnowledgeBases,
		KapaSourceGroups: req.KapaSourceGroups,
		Prompt:           req.Prompt,
		Domains:          req.domains(),
		Questions:        questions,
	}
}

// swagger:route POST /1.0/answer/batch answer answerBatch
//
// Run a batch of questions.
//
// Runs a prepared batch manifest of questions through the RAG+LLM pipeline as
// an async operation. Progress is reported in the operation metadata across the
// questions, and the structured results are stored on the operation for
// retrieval on completion. Each result under the operation metadata's "results"
// key carries the question's "id", "question", "answer", and — when the
// manifest's "domains" block routed it — the "domain" pattern that matched, so
// the routing is auditable per answer, and "retrieved" ({"local": n, "kapa": m})
// when retrieval ran, recording how many local and kapa.ai hits grounded it.
// Problems that degrade the run without failing it are listed under the
// metadata's "warnings" key — for example a manifest selecting
// "kapa_source_groups" while kapa.ai is not configured, or a kapa.ai request
// failing for one question; the run continues on local knowledge in both cases.
//
// Unless the request sets "judge" to false, the answers are judged by Gemini as they
// are produced. A judged result carries a "judgment" (confidence, rating, issues,
// comment — or an error when that row could not be judged), the metadata carries
// "phase" ("answering" or "judging") with "judged_done" and "judged_total", and the
// completed metadata carries a "judge" summary, including each cross-answer
// "consistency_findings" entry once, with every row it names quoted, and the count
// "consistency_discarded" of findings whose quotes did not check out. A verdict the
// consistency check lowered carries "pre_consistency_confidence". When judging is wanted but the daemon
// cannot judge, "judge_unavailable" says why and the run proceeds unjudged. Judging
// never fails the operation. To derive a manifest from a document,
// use the separate POST /1.0/answer/build endpoint (Tika extraction + optional
// LLM refinement); this run endpoint accepts only a prepared manifest.
//
// A 400 is returned for a manifest with no questions, a question with an empty
// question field, both "prompt" and "prompt_ref" set, or an invalid "domains"
// entry (empty "match", an entry with neither "context" nor "keywords", a
// malformed glob pattern, or a duplicate "match").
//
//	Responses:
//	  202: asyncResponse
//	  400: errorResponse
//	  403: errorResponse
//	  500: errorResponse
func (s *Server) handleAnswerBatch(w http.ResponseWriter, r *http.Request) {
	var req batchManifestRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	if len(req.Questions) == 0 {
		respondError(w, http.StatusBadRequest, "manifest contains no questions")
		return
	}
	if req.Prompt != "" && req.PromptRef != "" {
		respondError(w, http.StatusBadRequest,
			"manifest may set either 'prompt' or 'prompt_ref', not both")
		return
	}
	for i, q := range req.Questions {
		if strings.TrimSpace(q.Question) == "" {
			respondError(w, http.StatusBadRequest, fmt.Sprintf("question %d has an empty question field", i+1))
			return
		}
	}
	// Validate the routing table here so a malformed block fails the request
	// before an operation exists, matching the prompt/prompt_ref conflict above.
	// RunBatch compiles it again; this is the fail-fast, not the enforcement.
	if _, err := chat.CompileDomains(req.domains()); err != nil {
		respondError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Authorized before any operation exists: the rfp_answerer role, and viewer
	// on every base the manifest retrieves from (domain routing selects
	// context, not bases, so knowledge_bases is the full set).
	if !s.authorizeAnswerer(w, r, req.KnowledgeBases) {
		return
	}

	baseURL := s.clients.openAIURL()
	if baseURL == "" {
		respondError(w, http.StatusInternalServerError, "inference backend URL is not configured")
		return
	}

	// RAG retrieval is enabled only when the knowledge backend and an embedding
	// model are both available; otherwise questions answer without retrieval
	// (and therefore yield the fixed no-context response). This mirrors the
	// search/chat guards.
	knowledgeClient, _ := s.clients.openSearchClient()
	embeddingModelID := ""
	if knowledgeClient != nil {
		if id, err := s.clients.embeddingModelID(); err == nil {
			embeddingModelID = id
		} else {
			knowledgeClient = nil
		}
	}

	manifest := req.toManifest()
	if manifest.Model == "" {
		manifest.Model = s.clients.chatModelID()
	}
	temperature := defaultBatchTemperature
	if req.Temperature != nil {
		temperature = *req.Temperature
	}
	// Resolved before the operation starts, so a customization saved while a
	// batch is running does not change the run in flight. An explicit prompt_ref
	// selects a named answer_system_prompt variant (replacing the slot value); an
	// unknown one fails the request. promptRef is the provenance recorded in the
	// results: the variant that drove the run, or empty for the built-in default
	// or an inline custom prompt.
	prompts := s.prompts.resolve()
	var promptRef string
	switch {
	case req.PromptRef != "":
		value, ref, err := s.prompts.resolveSlot(promptAnswerSystem, req.PromptRef)
		if err != nil {
			respondError(w, http.StatusNotFound, "unknown prompt variant: "+req.PromptRef)
			return
		}
		prompts.AnswerSystemPrompt = value
		promptRef = ref
	case manifest.Prompt == "":
		// No explicit selection and no inline prompt: record the active
		// answer_system_prompt provenance.
		_, promptRef, _ = s.prompts.resolveSlot(promptAnswerSystem, "")
	}

	resources := map[string][]string{}
	if len(manifest.KnowledgeBases) > 0 {
		bases := make([]string, len(manifest.KnowledgeBases))
		for i, b := range manifest.KnowledgeBases {
			bases[i] = "/1.0/knowledge/" + b
		}
		resources["knowledge"] = bases
	}

	// Judging is resolved before the operation starts, like the prompts.
	var judge *chat.BatchJudge
	var judgeUnavailable string
	if req.Judge == nil || *req.Judge {
		judge, judgeUnavailable = s.batchJudge()
	}

	total := len(manifest.Questions)
	op, err := s.ops.runTask(principalOf(r),
		fmt.Sprintf("Answering a batch of %d question(s)", total),
		resources, true,
		func(ctx context.Context, op *Operation) error {
			start := map[string]any{"questions_total": total, "questions_done": 0, "phase": "answering"}
			if judgeUnavailable != "" {
				start["judge_unavailable"] = judgeUnavailable
			}
			op.UpdateMetadata(start)
			// Publish each answer as it completes so a client can render the
			// Q&A pairs live, matching the direct-mode `answer batch` output.
			// Verdicts land on the published results as they arrive, from the
			// judge's goroutines, so the shared slice is guarded.
			var (
				mu          sync.Mutex
				done        []chat.BatchResult
				lastResults time.Time
				warnings    chat.BatchWarnings
			)
			publish := func(extra map[string]any) {
				extra["results"] = append([]chat.BatchResult(nil), done...)
				op.UpdateMetadata(extra)
			}
			hooks := chat.BatchHooks{
				OnResult: func(i, total int, r chat.BatchResult) {
					mu.Lock()
					defer mu.Unlock()
					done = append(done, r)
					publish(map[string]any{"questions_total": total, "questions_done": i + 1})
				},
				OnError: func(i, total int, _ chat.BatchQuestion, _ error) {
					op.UpdateMetadata(map[string]any{"questions_total": total, "questions_done": i + 1})
				},
				// Problems that degrade the run without failing it (kapa.ai
				// requested but unavailable, or a kapa.ai request failing) are
				// published so the client can show them, never swallowed. A
				// problem repeated across questions is one line naming them.
				OnWarning: func(question, msg string) {
					warnings.Add(question, msg)
					op.UpdateMetadata(map[string]any{"warnings": warnings.Lines()})
				},
				OnAnswered: func(*chat.BatchOutput) {
					op.UpdateMetadata(map[string]any{"phase": "judging", "questions_done": total})
				},
				OnJudged: func(idx int, j chat.Judgment, judged, judgeTotal int) {
					mu.Lock()
					defer mu.Unlock()
					if idx < len(done) {
						done[idx].Judgment = &j
					}
					progress := map[string]any{"judged_done": judged, "judged_total": judgeTotal}
					// Copying every result on every verdict would send the whole run once
					// per row, so the results are republished at most once per interval;
					// the final metadata always carries all of them.
					if time.Since(lastResults) < judgedResultsInterval {
						op.UpdateMetadata(progress)
						return
					}
					lastResults = time.Now()
					publish(progress)
				},
			}
			out, err := chat.RunBatch(ctx, s.clients.chatBackend(), knowledgeClient, s.kapa, embeddingModelID, manifest, prompts, temperature, judge, hooks, s.ctx.Verbose)
			if err != nil {
				return err
			}
			out.Prompt = promptRef
			// Publish the structured results on the operation so a client can
			// retrieve them once the operation completes.
			final := map[string]any{
				"generated_at": out.GeneratedAt,
				"model":        out.Model,
				"prompt":       out.Prompt,
				"results":      out.Results,
				"phase":        "done",
			}
			if out.Judge != nil {
				final["judge"] = out.Judge
			}
			op.UpdateMetadata(final)
			return nil
		},
	)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondAsync(w, op.url(), op.view())
}
