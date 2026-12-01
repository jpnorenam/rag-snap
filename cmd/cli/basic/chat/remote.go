package chat

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"strings"

	"github.com/charmbracelet/huh"
	"github.com/chzyer/readline"
	"github.com/fatih/color"
	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
	"github.com/jpnorenam/rag-snap/cmd/cli/common"
	"github.com/jpnorenam/rag-snap/internal/apiclient"
)

// RemoteClient runs the interactive chat REPL against a ragd daemon over its
// unix socket, instead of talking to the inference/knowledge backends directly.
// The daemon owns the session state (history, active bases, resolved model); the
// REPL only sends prompts and renders streamed token/think frames. /use-knowledge
// becomes a set-active-kbs control message; other slash commands behave as in the
// direct REPL where they make sense.
func RemoteClient(dc *apiclient.Client, llmModelName string, bases []string, temperature float64, promptVariant string) error {
	ctx := context.Background()

	stop := common.StartProgressSpinner("Connecting to ragd")
	session, err := dc.StartChat(ctx, llmModelName, bases, temperature, promptVariant)
	stop()
	if err != nil {
		return fmt.Errorf("starting chat session: %w", err)
	}
	// A closure (not defer session.Close()) so a session swapped in by /history is
	// the one closed at exit, and the original was already closed at the swap.
	defer func() { session.Close() }()

	if session.Model != "" {
		fmt.Printf("Using model %v (via ragd)\n", session.Model)
	}
	fmt.Println("Type your prompt, then ENTER to submit. CTRL-C to quit.")

	// Track the active bases locally so the /use-knowledge menu can pre-select
	// the current set; kept in sync with the daemon's acknowledged set.
	activeBases := append([]string{}, bases...)
	remoteWarn(ctx, os.Stderr, dc, activeBases)
	// activeKapaGroups mirrors the daemon session's kapa.ai selection; a session
	// starts with none selected.
	var activeKapaGroups []string

	// Build autocomplete for slash commands, matching the direct REPL.
	var completions []readline.PrefixCompleterInterface
	for _, cmd := range slashCommands {
		completions = append(completions, readline.PcItem(cmd.name))
	}

	rlConfig := &readline.Config{
		Prompt:                 color.RedString("» "),
		AutoComplete:           readline.NewPrefixCompleter(completions...),
		Listener:               slashHinter(),
		Painter:                syntaxPainter{},
		DisableAutoSaveHistory: true,
		InterruptPrompt:        "^C",
		HistorySearchFold:      true,
		FuncFilterInputRune:    filterInput,
	}
	rl, err := readline.NewEx(rlConfig)
	if err != nil {
		return fmt.Errorf("error initializing readline: %w", err)
	}
	defer func() { rl.Close() }()
	log.SetOutput(rl.Stderr())

	for {
		prompt, err := rl.Readline()
		clearSlashHints()
		if errors.Is(err, readline.ErrInterrupt) {
			if prompt == "" {
				break
			}
			continue
		} else if err == io.EOF {
			break
		}
		if prompt == "exit" {
			break
		}

		// /use-knowledge maps to a set-active-kbs control frame; the daemon
		// holds the active set for the session. With no inline args it opens
		// the same interactive multi-select menu as the direct REPL. Readline
		// is torn down and recreated around the menu because huh and readline
		// both drive the terminal and conflict if left active together.
		if verb, _, _ := strings.Cut(strings.TrimSpace(prompt), " "); verb == cmdUseKnowledge {
			rl.Close()
			acked, uerr := remoteSetActiveBases(ctx, dc, session, prompt, activeBases)
			if uerr != nil {
				fmt.Printf("Error: %v\n", uerr)
			} else {
				activeBases = acked
				remoteWarn(ctx, os.Stderr, dc, activeBases)
			}
			rl, err = readline.NewEx(rlConfig)
			if err != nil {
				return fmt.Errorf("error reinitializing readline: %w", err)
			}
			log.SetOutput(rl.Stderr())
			continue
		}
		// /use-kapa maps to a set-active-kapa-groups control frame, with the same
		// picker as the direct REPL; readline is torn down around it likewise.
		if verb, _, _ := strings.Cut(strings.TrimSpace(prompt), " "); verb == cmdUseKapa {
			rl.Close()
			if acked, ok, uerr := remoteSetKapaGroups(ctx, dc, session, activeKapaGroups); uerr != nil {
				fmt.Printf("Error: %v\n", uerr)
			} else if ok {
				activeKapaGroups = acked
			}
			rl, err = readline.NewEx(rlConfig)
			if err != nil {
				return fmt.Errorf("error reinitializing readline: %w", err)
			}
			log.SetOutput(rl.Stderr())
			continue
		}
		// /search runs retrieval-only over the daemon: the daemon owns the
		// embedding model and OpenSearch client, so the REPL just forwards the
		// query plus the locally-tracked active bases and renders the hits.
		if verb, args, _ := strings.Cut(strings.TrimSpace(prompt), " "); verb == cmdSearch {
			remoteSearch(ctx, dc, args, activeBases, activeKapaGroups)
			continue
		}
		// /save persists the daemon-owned session to the shared chat store.
		if verb, args, _ := strings.Cut(strings.TrimSpace(prompt), " "); verb == cmdSave {
			remoteSave(ctx, session, args)
			continue
		}
		// /history lists the shared store and, on selection, closes this session
		// and starts a fresh one resumed from the chosen chat. Readline is torn
		// down around the huh picker, as for /use-knowledge.
		if verb, _, _ := strings.Cut(strings.TrimSpace(prompt), " "); verb == cmdHistory {
			rl.Close()
			newSession, newBases, ok := remoteHistory(ctx, dc)
			if ok {
				session.Close()
				session = newSession
				activeBases = newBases
				remoteWarn(ctx, os.Stderr, dc, activeBases)
				// The resumed chat's kapa.ai selection comes back with it.
				activeKapaGroups = nil
				if newSession.Restored != nil {
					activeKapaGroups = newSession.Restored.KapaGroups
				}
			}
			rl, err = readline.NewEx(rlConfig)
			if err != nil {
				return fmt.Errorf("error reinitializing readline: %w", err)
			}
			log.SetOutput(rl.Stderr())
			continue
		}
		if strings.HasPrefix(prompt, "/") {
			fmt.Printf("Command %q is not available over the daemon; use it in direct mode.\n", prompt)
			continue
		}

		if prompt == "" {
			continue
		}
		_ = rl.SaveHistory(prompt) // best effort: readline history is a convenience
		if err := remotePromptTurn(ctx, session, prompt); err != nil {
			return err
		}
	}
	fmt.Println("Closing chat")
	return nil
}

// remoteSetActiveBases resolves the desired active knowledge bases and sends
// them to the daemon as a set-active-kbs frame, returning the acknowledged set.
// "/use-knowledge base1 base2 ..." uses the inline names; bare "/use-knowledge"
// opens the same interactive multi-select menu as the direct REPL, fetching the
// available bases from the daemon over the socket. The daemon expects base names
// (not full index names) and applies the index prefix itself.
func remoteSetActiveBases(ctx context.Context, dc *apiclient.Client, session *apiclient.ChatSession, input string, current []string) ([]string, error) {
	_, args, _ := strings.Cut(strings.TrimSpace(input), " ")

	var bases []string
	if strings.TrimSpace(args) != "" {
		bases = strings.Fields(args)
	} else {
		selected, ok, err := remoteSelectBasesMenu(ctx, dc, current)
		if err != nil {
			return current, err
		}
		if !ok {
			// User cancelled the menu — leave the active set unchanged.
			return current, nil
		}
		bases = selected
	}

	if err := session.SetActiveBases(ctx, bases); err != nil {
		return current, err
	}
	msg, err := session.Read(ctx)
	if err != nil {
		return current, err
	}
	if msg.Type == "error" {
		return current, fmt.Errorf("%s", msg.Error)
	}
	if len(msg.Bases) == 0 {
		fmt.Println("Active knowledge bases: (none)")
	} else {
		fmt.Printf("Active knowledge bases: %s\n", strings.Join(msg.Bases, ", "))
	}
	return msg.Bases, nil
}

// remoteSetKapaGroups lists the daemon's kapa.ai source groups, presents the
// same multi-select as the direct REPL's /use-kapa (pre-selecting current), and
// sends the choice as a set-active-kapa-groups frame. It returns the effective
// selection the daemon acknowledged; ok is false when nothing changed (kapa.ai
// not configured, no groups, or the menu was cancelled).
func remoteSetKapaGroups(ctx context.Context, dc *apiclient.Client, session *apiclient.ChatSession, current []string) (groups []string, ok bool, err error) {
	stop := common.StartProgressSpinner("Fetching Kapa source groups")
	listing, err := dc.ListKapaSourceGroups(ctx)
	stop()
	if err != nil {
		return nil, false, fmt.Errorf("listing Kapa source groups: %w", err)
	}
	if !listing.Configured {
		fmt.Println("Kapa is not configured on the daemon. Set kapa.project.id and KAPA_API_KEY, then restart ragd.")
		return nil, false, nil
	}
	if len(listing.Groups) == 0 {
		fmt.Println("No Kapa source groups found.")
		return nil, false, nil
	}

	options := make([]huh.Option[string], len(listing.Groups))
	for i, g := range listing.Groups {
		options[i] = huh.NewOption(g.Name, g.ID)
	}
	selected := append([]string{}, current...)
	form := huh.NewForm(
		huh.NewGroup(
			huh.NewMultiSelect[string]().
				Title("Select active Kapa source groups").
				Options(options...).
				Value(&selected),
		),
	)
	if err := form.Run(); err != nil {
		if errors.Is(err, huh.ErrUserAborted) {
			// User cancelled (Ctrl+C / Esc) — keep the existing selection.
			return nil, false, nil
		}
		return nil, false, err
	}

	if err := session.SetActiveKapaGroups(ctx, selected); err != nil {
		return nil, false, err
	}
	msg, err := session.Read(ctx)
	if err != nil {
		return nil, false, err
	}
	if msg.Error != "" {
		return nil, false, fmt.Errorf("%s", msg.Error)
	}
	if len(msg.KapaGroups) == 0 {
		fmt.Println("Kapa knowledge disabled.")
	} else {
		fmt.Printf("Kapa knowledge active — %d source group(s) selected.\n", len(msg.KapaGroups))
	}
	return msg.KapaGroups, true, nil
}

// remoteSelectBasesMenu lists knowledge bases from the daemon and presents the
// interactive multi-select menu, pre-selecting the currently active set. The
// boolean is false when the user cancelled (Ctrl+C / Esc).
func remoteSelectBasesMenu(ctx context.Context, dc *apiclient.Client, current []string) (chosen []string, ok bool, err error) {
	stop := common.StartProgressSpinner("Fetching knowledge bases")
	bases, err := dc.ListKnowledge(ctx)
	stop()
	if err != nil {
		return nil, false, fmt.Errorf("listing knowledge bases: %w", err)
	}
	if len(bases) == 0 {
		fmt.Println("No knowledge bases found. Create one with 'knowledge create <name>'.")
		return nil, false, nil
	}

	options := make([]huh.Option[string], len(bases))
	for i, kb := range bases {
		label := fmt.Sprintf("%s (%s docs, %s)", kb.Name, kb.DocsCount, kb.StoreSize)
		options[i] = huh.NewOption(label, kb.Name)
	}

	selected := append([]string{}, current...)

	form := huh.NewForm(
		huh.NewGroup(
			huh.NewMultiSelect[string]().
				Title("Select active knowledge bases").
				Options(options...).
				Value(&selected),
		),
	)
	if form.Run() != nil {
		// User cancelled (Ctrl+C / Esc) — keep existing context.
		return nil, false, nil //nolint:nilerr // a form error means the user cancelled, not a failure
	}
	return selected, true, nil
}

// remoteSave sends a save control frame and prints the daemon's acknowledgement.
// The daemon owns the transcript, so the REPL only forwards the optional title.
func remoteSave(ctx context.Context, session *apiclient.ChatSession, args string) {
	if err := session.Save(ctx, strings.TrimSpace(args)); err != nil {
		fmt.Printf("Could not save chat: %v\n", err)
		return
	}
	msg, err := session.Read(ctx)
	if err != nil {
		fmt.Printf("Could not save chat: %v\n", err)
		return
	}
	switch msg.Type {
	case "saved":
		fmt.Printf("Saved chat as %q.\n", msg.Title)
	case "error":
		fmt.Println(msg.Error)
	default:
		fmt.Printf("Unexpected response while saving: %s\n", msg.Type)
	}
}

// remoteHistory lists the shared chat store, lets the user pick a chat, and
// resumes it as a new session. It returns the new session and its restored active
// bases; ok is false when the user cancelled or nothing could be resumed. On
// success the caller closes the previous session.
func remoteHistory(ctx context.Context, dc *apiclient.Client) (*apiclient.ChatSession, []string, bool) {
	stop := common.StartProgressSpinner("Fetching saved chats")
	summaries, err := dc.ListChats(ctx, "")
	stop()
	if err != nil {
		fmt.Printf("Saved chats are not available over this ragd (it may be an older version): %v\n", err)
		return nil, nil, false
	}

	picked, ok := pickSavedChat(summaries)
	if !ok {
		return nil, nil, false
	}

	stop = common.StartProgressSpinner("Resuming chat")
	session, err := dc.ResumeChat(ctx, picked.ID)
	stop()
	if err != nil {
		fmt.Printf("Could not resume chat: %v\n", err)
		return nil, nil, false
	}

	var bases []string
	if session.Restored != nil {
		renderTranscript(session.Restored.Turns)
		bases = session.Restored.Bases
		if len(session.Restored.DroppedBases) > 0 {
			fmt.Printf("Note: skipping knowledge base(s) that no longer exist: %s\n", strings.Join(session.Restored.DroppedBases, ", "))
		}
		if session.Restored.KapaUnavailable {
			fmt.Println("Note: this chat used kapa.ai source groups, but kapa.ai is not configured on the daemon; answering from local knowledge only.")
		} else if n := len(session.Restored.KapaGroups); n > 0 {
			fmt.Printf("Kapa knowledge active — %d source group(s) restored.\n", n)
		}
		fmt.Printf("Resumed %q. Continue the conversation below.\n", session.Restored.Title)
	}
	return session, bases, true
}

// remoteSearch implements /search over the daemon: it parses the optional
// "-k N" and --show-similar flags and query terms with the same parser as the direct REPL, then
// POSTs to /1.0/search with the currently active bases and kapa.ai groups. The daemon holds the
// embedding model and runs the hybrid pipeline server-side; the REPL only
// renders the returned hits.
func remoteSearch(ctx context.Context, dc *apiclient.Client, args string, activeBases, activeKapaGroups []string) {
	parsed, ok := parseSearchArgs(args)
	if !ok {
		fmt.Println(searchUsage)
		return
	}
	if len(activeBases) == 0 && len(activeKapaGroups) == 0 {
		fmt.Printf("No active knowledge sources. Select some with %s or %s first.\n", cmdUseKnowledge, cmdUseKapa)
		return
	}

	stop := common.StartProgressSpinner("Searching")
	hits, warnings, err := dc.Search(ctx, parsed.terms, activeBases, parsed.k, activeKapaGroups)
	stop()
	if err != nil {
		fmt.Printf("Search failed: %v\n", err)
		return
	}
	for _, w := range warnings {
		fmt.Printf("Warning: %s\n", w)
	}
	remoteWarn(ctx, os.Stderr, dc, activeBases)
	fmt.Print(formatSearchOutput(parsed.terms, remoteSearchHits(hits), parsed.showSimilar))
}

// remoteSearchHits converts daemon hits, which carry the base name resolved
// server-side and the daemon's match flag (missing on an older daemon, counted
// as matching).
func remoteSearchHits(hits []apiclient.SearchHit) []searchHit {
	out := make([]searchHit, len(hits))
	for i, h := range hits {
		out[i] = searchHit{Score: h.Score, Base: h.Base, Label: h.Label, SourceID: h.SourceID,
			CreatedAt: h.CreatedAt, Content: h.Content, Matched: h.IsMatched()}
	}
	return out
}

// remotePromptTurn sends one prompt and renders streamed frames until the
// terminal "done" frame, coloring <think> content like the direct REPL. A
// spinner covers the server-side retrieval phase (query rewrite + search) that
// precedes the first token, so the wait shows activity like direct mode does;
// it is stopped as soon as the first frame arrives.
func remotePromptTurn(ctx context.Context, session *apiclient.ChatSession, prompt string) error {
	if err := session.Prompt(ctx, prompt); err != nil {
		return err
	}

	stop := common.StartProgressSpinner("Thinking")
	stopped := false
	haltSpinner := func() {
		if !stopped {
			stop()
			stopped = true
		}
	}
	defer haltSpinner()

	for {
		msg, err := session.Read(ctx)
		if err != nil {
			return fmt.Errorf("reading response: %w", err)
		}
		switch msg.Type {
		case string(TokenAnswer):
			haltSpinner()
			fmt.Print(msg.Content)
		case string(TokenThink):
			haltSpinner()
			fmt.Print(color.BlueString(msg.Content))
		case string(TokenWarning):
			// Non-fatal (for example kapa.ai failed): report it, keep the turn going.
			haltSpinner()
			fmt.Fprintf(os.Stderr, "Warning: %s\n", msg.Content)
		case "done":
			haltSpinner()
			fmt.Println()
			return nil
		case "error":
			haltSpinner()
			fmt.Println()
			return fmt.Errorf("%s", msg.Error)
		}
	}
}

// remoteWarn prints a warning line per active base whose sources need
// attention or whose Drive sync is running or failed, from the daemon's
// knowledge listing. It never blocks: an unreadable listing prints nothing.
func remoteWarn(ctx context.Context, w io.Writer, dc *apiclient.Client, bases []string) {
	knowledge.WarnAboutBases(ctx, w, knowledge.DaemonStatuses(dc), bases, false)
}
