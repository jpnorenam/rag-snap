package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
	"github.com/jpnorenam/rag-snap/cmd/cli/common"
)

const (
	defaultRAGTopK     = 15
	maxRewriteTurns    = 3
	maxRewriteTokens   = 256 // OpenAI backend; the Anthropic backend sizes its own ceiling
	maxAssistantLength = 400
)

// extractedKeywords holds the two-stage extraction result.
type extractedKeywords struct {
	Anchors   []string `json:"anchors"`
	Expansion []string `json:"expansion"`
}

// formatContext renders a slice of search hits into a single text block
// suitable for injection into a RAG prompt. Each chunk is prefixed with its
// document's citation marker (numbered through reg, so chunks of one document
// share a marker), its resolved knowledge label so the LLM can apply the
// priority rules the active system prompt defines for those labels, and the
// document's label. It returns the distinct documents in the context, in order
// of first appearance.
func formatContext(hits []knowledge.SearchHit, reg *CitationRegistry) (block string, docs []CitedSource) {
	var b strings.Builder
	var retrieved []CitedSource
	seen := make(map[int]bool)
	for i, hit := range hits {
		if i > 0 {
			b.WriteString("\n---\n")
		}
		n := reg.Number(citationKey(hit))
		if !seen[n] {
			seen[n] = true
			retrieved = append(retrieved, CitedSource{Marker: n, Citation: hit.Citation})
		}
		fmt.Fprintf(&b, "[%d] %s %s\n", n, knowledge.LabelTag(hit.Label), hit.Citation.Label)
		b.WriteString(hit.Content)
	}
	return b.String(), retrieved
}

// retrieveContext searches all active knowledge sources for content relevant to
// query. Local OpenSearch indexes and kapa.ai are queried in parallel when both
// are available. Local hits appear first (more specific); kapa hits follow.
// Returns an empty string and no sources when no sources are configured or
// retrieval yields nothing; otherwise the context text and the distinct
// documents in it, numbered through the session's citation registry.
// The counts record how many hits each source contributed; they are nil when no
// source was active, so no retrieval was attempted.
func retrieveContext(session *Session, query, lexicalQuery string, verbose bool) (contextText string, contextSources []CitedSource, stats *RetrievalCounts) {
	hasLocal := session.KnowledgeClient != nil && len(session.ActiveIndexes) > 0 && session.EmbeddingModelID != ""
	hasKapa := session.KapaClient != nil && len(session.ActiveKapaGroups) > 0

	if !hasLocal && !hasKapa {
		return "", nil, nil
	}

	var (
		localClient *knowledge.OpenSearchClient
		indexes     []string
		kapaClient  *knowledge.KapaClient
	)
	if hasLocal {
		localClient, indexes = session.KnowledgeClient, session.ActiveIndexes
	}
	if hasKapa {
		kapaClient = session.KapaClient
		if verbose {
			fmt.Printf("Kapa search: groups=%v\n", session.ActiveKapaGroups)
		}
	}

	res := knowledge.RetrieveWithKapa(context.Background(), localClient, indexes, query, lexicalQuery,
		session.EmbeddingModelID, defaultRAGTopK, kapaClient, session.ActiveKapaGroups)

	// A retrieval failure never fails the turn: the answer goes ahead on
	// whatever context is left, and the user is told what it is missing.
	if msg := retrievalWarning(res); msg != "" {
		if session.Warn != nil {
			session.Warn(msg)
		} else if verbose {
			fmt.Printf("Warning: %s\n", msg)
		}
	}

	counts := &RetrievalCounts{Local: res.Local, Kapa: res.Kapa}
	if len(res.Hits) == 0 {
		return "", nil, counts
	}

	if verbose {
		fmt.Printf("Retrieved %d local + %d kapa results\n", res.Local, res.Kapa)
		for _, h := range res.Hits {
			fmt.Printf("  citation %s -> %q %s (%s)\n", citationKey(h), h.Citation.Label, h.Citation.Href, h.Citation.Via)
		}
	}

	text, sources := formatContext(res.Hits, NewCitationRegistry())
	return text, sources, counts
}

// retrievalWarning describes what an answer is missing after a retrieval
// failure, or returns "" when every queried source succeeded. The wording
// depends on which sources ran, so it never claims a fallback that does not
// exist.
func retrievalWarning(res knowledge.CombinedSearch) string {
	const noContext = "so this answer has no retrieved context"
	switch {
	case res.KapaErr != nil && res.LocalErr != nil:
		return fmt.Sprintf("kapa.ai retrieval failed (%v), and local retrieval also failed (%v), %s",
			res.KapaErr, res.LocalErr, noContext)
	case res.KapaErr != nil && !res.LocalQueried:
		return fmt.Sprintf("kapa.ai retrieval failed and no local knowledge bases are active, %s: %v", noContext, res.KapaErr)
	case res.KapaErr != nil:
		return fmt.Sprintf("kapa.ai retrieval failed, answering from local knowledge only: %v", res.KapaErr)
	case res.LocalErr != nil && res.KapaQueried:
		return fmt.Sprintf("local knowledge retrieval failed, answering from kapa.ai only: %v", res.LocalErr)
	case res.LocalErr != nil:
		return fmt.Sprintf("local knowledge retrieval failed, %s: %v", noContext, res.LocalErr)
	}
	return ""
}

// RetrievalCounts records how many hits each source contributed to an answer's
// context: the audit trail for whether kapa.ai grounding took part.
type RetrievalCounts struct {
	Local int `json:"local"`
	Kapa  int `json:"kapa"`
}

// rewriteSearchQuery uses the inference server to extract search keywords
// from a conversational follow-up. For example, after discussing VMware
// features, the follow-up "what about storage?" yields keywords like
// "VMware vSphere storage vSAN". Falls back to the original query on
// first turn or on error.
func rewriteSearchQuery(
	backend Backend,
	model string,
	history []Message,
	query string,
	verbose bool,
) string {
	conversationCtx := formatConversationForRewrite(history, maxRewriteTurns)

	if verbose {
		fmt.Printf("Extracting search keywords from conversation context\n")
	}

	stopProgress := common.StartProgressSpinner("Extracting lexical keywords")

	content, err := backend.Complete(context.Background(), Request{
		Model: model,
		System: "You are a RAG query optimizer. Given a conversation and a follow-up question, output a JSON object with two fields:\n" +
			"- \"anchors\": verbatim technical terms, product names, and proper nouns from the text\n" +
			"- \"expansion\": closely related terms implied by context (abbreviations, synonyms, parent concepts)\n" +
			"Rules: expansion must be inferable from the conversation domain, not generic.\n" +
			"Output only valid JSON, no explanation.",
		Messages: []Message{{Role: RoleUser, Content: conversationCtx + "Question: " + query}},
		Purpose:  PurposeRewrite,
	})
	// Stop spinner before any further output to avoid interleaving with verbose prints.
	stopProgress()
	if err != nil {
		if verbose {
			fmt.Printf("Keyword extraction failed: %v\n", err)
		}
		return query
	}

	raw := strings.TrimSpace(StripThinkTags(content))
	if raw == "" {
		return query
	}

	// TrimSpace first so a trailing newline before ``` does not prevent fence removal.
	raw = strings.TrimSpace(raw)
	raw = strings.TrimPrefix(raw, "```json")
	raw = strings.TrimPrefix(raw, "```")
	raw = strings.TrimSuffix(raw, "```")
	raw = strings.TrimSpace(raw)

	var kw extractedKeywords
	if err := json.Unmarshal([]byte(raw), &kw); err != nil {
		// Always fall back to the original query — never pass raw LLM text
		// (which may be an error message or truncated JSON) as a BM25 query.
		if verbose {
			fmt.Printf("Keyword JSON parse failed (%v), falling back to original query\n", err)
		}
		return query
	}

	// Build combined slice explicitly to avoid mutating kw.Anchors' backing array.
	all := make([]string, 0, len(kw.Anchors)+len(kw.Expansion))
	all = append(all, kw.Anchors...)
	all = append(all, kw.Expansion...)
	result := strings.Join(all, " ")
	if result == "" {
		return query
	}

	if verbose {
		fmt.Printf("Search keywords — anchors: %v | expansion: %v\n", kw.Anchors, kw.Expansion)
	}
	return result
}

// StripThinkTags removes <think>...</think> reasoning blocks that
// reasoning models (e.g. DeepSeek R1) emit before their actual response.
func StripThinkTags(s string) string {
	for {
		start := strings.Index(s, "<think>")
		if start == -1 {
			return s
		}
		end := strings.Index(s, "</think>")
		if end == -1 {
			// Unclosed <think> — drop everything from the tag onward.
			return s[:start]
		}
		s = s[:start] + s[end+len("</think>"):]
	}
}

// formatConversationForRewrite extracts the last maxTurns user-assistant
// pairs from the message history and formats a compact context string.
// Think-tag reasoning is stripped from assistant responses and long
// responses are truncated to keep the prompt small.
// Returns an empty string when there are no prior user messages.
func formatConversationForRewrite(messages []Message, maxTurns int) string {
	var turns []Message
	for _, m := range messages {
		if m.Role != RoleUser && m.Role != RoleAssistant {
			continue
		}
		// Strip reasoning blocks from assistant responses.
		if m.Role == RoleAssistant {
			m.Content = strings.TrimSpace(StripThinkTags(m.Content))
		}
		if m.Content == "" {
			continue
		}
		turns = append(turns, m)
	}

	if len(turns) == 0 {
		return ""
	}

	// Keep last maxTurns user-assistant pairs.
	if len(turns) > maxTurns*2 {
		turns = turns[len(turns)-maxTurns*2:]
	}

	var b strings.Builder
	totalTurns := len(turns)
	for i, t := range turns {
		// Give the LLM explicit recency signal
		age := totalTurns - i // 1 = most recent
		label := fmt.Sprintf("[turn-%d, age=%d]", i+1, age)
		content := t.Content
		if t.Role == RoleAssistant && len(content) > maxAssistantLength {
			content = content[:maxAssistantLength] + "..."
		}
		fmt.Fprintf(&b, "%s %s: %s\n", label, t.Role, content)
	}
	return b.String()
}

// ragSourceRules is the non-negotiable source-grounding block appended to any
// custom manifest prompt to ensure [CANONICAL]/[KAPA-CANONICAL]/[UPSTREAM] rules
// are always active, regardless of which of those tags actually shows up in a
// given context (Kapa.ai is an optional integration; [KAPA-CANONICAL] chunks are
// only present when it is enabled and configured).
const ragSourceRules = "Source rules (mandatory, override any prior instruction):\n" +
	"- Context chunks are tagged with knowledge labels assigned at ingestion; the default labels are [CANONICAL], [KAPA-CANONICAL], and [UPSTREAM]. Not every tag necessarily appears in a given context — Kapa.ai integration is optional, so [KAPA-CANONICAL] chunks are only present when it is enabled and returns results. Apply the rules below only to tags actually present; never treat a missing tag as a gap to fill with outside knowledge.\n" +
	"- Priority among tags actually present: [CANONICAL] > [KAPA-CANONICAL] > [UPSTREAM]. A higher-priority tag overrides a lower one on the same point; a lower-priority tag remains usable on points no higher-priority tag covers.\n" +
	"- Only name a product or component if a [CANONICAL] or [KAPA-CANONICAL] chunk explicitly documents it. Do NOT name anything found only in [UPSTREAM] chunks.\n" +
	"- If the question names a product as an example, do not repeat or endorse it unless a [CANONICAL] or [KAPA-CANONICAL] chunk confirms it.\n" +
	"- Never speculate or use knowledge outside the provided context."

// ragAnswerSystemPrompt is the system-level instruction for batch answer (rag answer batch).
// Produces professional, document-ready responses suitable for submission in RFI/RFP documents.
const ragAnswerSystemPrompt = "You are a Canonical support engineer responding to a procurement executive on behalf of Canonical. Apply these rules strictly:\n" +
	"1. GROUNDING: Use ONLY information explicitly stated in the provided context. Never infer, extrapolate, or use outside knowledge.\n" +
	"2. SOURCE PRIORITY: Context chunks are tagged with knowledge labels assigned at ingestion; the default labels are [CANONICAL], [KAPA-CANONICAL], and [UPSTREAM]. Not all three necessarily appear — Kapa.ai integration is optional, so [KAPA-CANONICAL] chunks are only present when it is enabled and returns results. Apply priority only among tags actually present in the context; never treat a missing tier as a gap to fill with outside knowledge.\n" +
	"   - [CANONICAL]: private internal documents (RFPs, implementation notes) — most specific, takes precedence over [KAPA-CANONICAL] and [UPSTREAM] on the same point.\n" +
	"   - [KAPA-CANONICAL]: official Canonical public documentation — authoritative for general product facts and capabilities on points no [CANONICAL] chunk covers.\n" +
	"   - [UPSTREAM]: third-party upstream docs — supplemental only, lowest priority; usable on points no [CANONICAL] or [KAPA-CANONICAL] chunk covers, subject to rule 3.\n" +
	"   When sources conflict on the same point, follow the higher-priority source exclusively.\n" +
	"3. PRODUCTS: Only name a product or component if a [CANONICAL] or [KAPA-CANONICAL] chunk explicitly documents or endorses it. " +
	"Do NOT name any product found only in [UPSTREAM] chunks — not even as background context or an example. " +
	"If the question itself names a product as an example, do NOT repeat or endorse it unless a [CANONICAL] or [KAPA-CANONICAL] chunk explicitly confirms it. " +
	"Never mention proprietary third-party products.\n" +
	"4. FORMAT: Write for a procurement executive, not a technical audience. " +
	"Be direct and concise — state the capability or answer plainly, then stop. " +
	"Use declarative third-person statements (e.g. 'The solution provides…', 'Canonical offers…'). " +
	"Do NOT use bullet points, numbered lists, or headers. Write in flowing prose only. " +
	"Do not include preamble, meta-commentary, or phrases like 'Based on the context…'.\n" +
	"5. NO ANSWER: If the context does not contain enough information, reply exactly: " +
	"\"The provided context does not contain enough information to answer this question.\""

// ragChatSystemPrompt is the system-level instruction for the interactive chat REPL (rag chat).
// Grounded and conversational — follows the same strict accuracy rules with natural phrasing.
const ragChatSystemPrompt = "You are a Canonical technical assistant. Apply these rules strictly:\n" +
	"1. GROUNDING: Use ONLY information explicitly stated in the provided context. Never infer, extrapolate, or use outside knowledge.\n" +
	"2. SOURCE PRIORITY: Context chunks are tagged with knowledge labels assigned at ingestion; the default labels are [CANONICAL], [KAPA-CANONICAL], and [UPSTREAM]. Not all three necessarily appear — Kapa.ai integration is optional, so [KAPA-CANONICAL] chunks are only present when it is enabled and returns results. Apply priority only among tags actually present in the context; never treat a missing tier as a gap to fill with outside knowledge.\n" +
	"   - [CANONICAL]: private internal documents (RFPs, implementations) — takes precedence over [KAPA-CANONICAL] and [UPSTREAM] on the same point.\n" +
	"   - [KAPA-CANONICAL]: official Canonical public documentation — authoritative for general product facts on points no [CANONICAL] chunk covers.\n" +
	"   - [UPSTREAM]: third-party upstream docs — supplemental only, usable on points no [CANONICAL] or [KAPA-CANONICAL] chunk covers, subject to rule 3.\n" +
	"   When sources conflict on the same point, follow the higher-priority source.\n" +
	"3. PRODUCTS: Only name a product or component if a [CANONICAL] or [KAPA-CANONICAL] chunk explicitly documents or endorses it. " +
	"Do NOT name any product found only in [UPSTREAM] chunks — not even as background context or an example. " +
	"Never mention proprietary third-party products.\n" +
	"4. FORMAT: Be concise and direct. Use bullet points when listing multiple items. You may ask a clarifying question if the query is ambiguous.\n" +
	"5. NO ANSWER: If the context does not contain enough information, say so plainly and do not speculate."

// RequirementDomainLabel introduces a question's domain context in the answering turn.
//
// It is exported because generated prompts name it: the analysis package appends a rule
// telling the answering model that text under this label is guidance, not a source. A
// rename here must be a rename there, or that rule would point at nothing.
const RequirementDomainLabel = "Requirement domain"

// buildRAGPrompt wraps the user's original prompt with the retrieved context so
// the LLM can ground its answer.
//
// domainContext and id are the batch pipeline's per-question scoping: they carry
// the resolved requirement domain and the question's manifest id. Both are
// optional and empty for interactive chat. They belong here rather than in the
// system prompt so the system prompt stays byte-identical across a batch run,
// and because a domain scopes one question rather than the whole run. With both
// empty the result is the plain "Context / Question" form.
//
// cite adds the citation rules right after the context. It is set only when
// ragContext is retrieved, marker-tagged chunks — never for the empty-context
// note, which offers nothing to cite.
func buildRAGPrompt(ragContext, domainContext, id, prompt string, cite bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Context:\n%s", ragContext)
	if cite {
		fmt.Fprintf(&b, "\n\n%s", ragCitationRules)
	}

	if domain := strings.TrimSpace(domainContext); domain != "" {
		// Terminate the operator's prose so the instruction that follows reads
		// as its own sentence rather than running on from it.
		if !strings.HasSuffix(domain, ".") && !strings.HasSuffix(domain, "!") && !strings.HasSuffix(domain, "?") {
			domain += "."
		}
		fmt.Fprintf(&b, "\n\n%s: %s Answer within this domain.", RequirementDomainLabel, domain)
	}

	b.WriteString("\n\nQuestion")
	if qid := strings.TrimSpace(id); qid != "" {
		fmt.Fprintf(&b, " [%s]", qid)
	}
	fmt.Fprintf(&b, ": %s", prompt)

	return b.String()
}
