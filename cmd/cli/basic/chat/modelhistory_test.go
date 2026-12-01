package chat

import (
	"testing"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
	"github.com/jpnorenam/rag-snap/internal/chatstore"
)

// A follow-up turn must not show the model the previous answer's markers:
// they are numbered per answer, so the old [1] names a different document than
// the new context's [1], and reusing it would credit the wrong document.
func TestTurnRequestSendsHistoryWithoutCitationMarkers(t *testing.T) {
	docA := CitedSource{Marker: 1, Citation: knowledge.Citation{Key: "a.pdf", Label: "A", Base: "docs"}}
	docC := CitedSource{Marker: 2, Citation: knowledge.Citation{Key: "c.pdf", Label: "C", Base: "docs"}}
	conv := &conversation{model: "m"}

	// Turn 1 cites A then C; plain chat in turn 2 cites nothing.
	first, cited, _ := citeAnswer("FIPS is covered [2]. Livepatch too [1].", []CitedSource{
		{Marker: 1, Citation: docC.Citation}, {Marker: 2, Citation: docA.Citation},
	})
	if first != "FIPS is covered [1]. Livepatch too [2]." {
		t.Fatalf("first answer = %q", first)
	}
	conv.record("q1", first)
	conv.record("hi", "Use x = [1, 2] here.")
	answerSources := [][]CitedSource{cited, nil}

	req := conv.turnRequest("q3", answerSources)
	if len(req.Messages) != 5 {
		t.Fatalf("messages = %d, want 5", len(req.Messages))
	}
	if got := req.Messages[1].Content; got != "FIPS is covered. Livepatch too." {
		t.Errorf("first answer sent to the model = %q, want markers removed", got)
	}
	if got := req.Messages[3].Content; got != "Use x = [1, 2] here." {
		t.Errorf("uncited answer sent to the model = %q, want unchanged", got)
	}
	if got := req.Messages[4]; got.Role != RoleUser || got.Content != "q3" {
		t.Errorf("last message = %+v, want the new prompt", got)
	}
	// The stored history keeps the markers for saving and display.
	if got := conv.history[1].Content; got != first {
		t.Errorf("stored answer = %q, want %q", got, first)
	}
	if got := historyToTurns(conv.history, answerSources)[1].Content; got != first {
		t.Errorf("saved answer = %q, want %q", got, first)
	}
}

// A resumed chat reaches the model the same way: the saved answer keeps its
// markers, the model's copy does not.
func TestResumedHistoryReachesModelWithoutMarkers(t *testing.T) {
	src := CitedSource{Marker: 1, Citation: knowledge.Citation{Key: "a.pdf", Label: "A", Base: "docs"}}
	turns := []chatstore.Turn{
		{Role: "user", Content: "q1"},
		{Role: "assistant", Content: "Answer [1]", Sources: []CitedSource{src}},
	}
	session := &Session{}
	restoreCitations(session, turns)
	conv := &conversation{model: "m", history: turnsToHistory(turns)}

	req := conv.turnRequest("q2", session.AnswerSources)
	if got := req.Messages[1].Content; got != "Answer" {
		t.Errorf("resumed answer sent to the model = %q, want %q", got, "Answer")
	}
	if got := conv.history[1].Content; got != "Answer [1]" {
		t.Errorf("resumed stored answer = %q, want markers kept", got)
	}
}

// Missing or short answerSources (an assistant message without recorded
// sources) leave the message as written rather than panicking.
func TestModelHistoryToleratesMissingSources(t *testing.T) {
	conv := &conversation{history: []Message{
		{Role: RoleUser, Content: "q"},
		{Role: RoleAssistant, Content: "a [1]"},
	}}
	if got := conv.modelHistory(nil)[1].Content; got != "a [1]" {
		t.Errorf("content = %q, want unchanged", got)
	}
}
