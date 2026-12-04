# local-ui-app Specification

## Purpose

Define the browser UI that drives the local `ragd` REST API, replicating the framework
and visual style of the existing `rag-snap-ui` (Next.js + React + TypeScript + Canonical
Vanilla Framework) while being a real client of the local API rather than a Firebase-backed
JSON reviewer. The first delivered experience is interactive chat.

## Requirements

### Requirement: UI is a static single-page application

The UI SHALL be built as a client-rendered single-page application that exports to static
assets (HTML/JS/CSS) with no server-side runtime of its own, so it can be embedded into the
`ragd` binary and served as files. It SHALL use Next.js (App Router) with `output: 'export'`,
React, and TypeScript, matching the existing `rag-snap-ui` stack.

#### Scenario: Static export produces servable assets

- **WHEN** the UI is built for production
- **THEN** the build emits a directory of static files including an `index.html` entry point
- **AND** the assets require no Node.js runtime to be served

#### Scenario: Client-side routing within the SPA

- **WHEN** the user navigates between views in the UI
- **THEN** navigation is handled client-side without a full document reload

### Requirement: UI replicates the Vanilla Framework style

The UI SHALL use Canonical's Vanilla Framework (compiled via Sass) as its design system,
reproducing the look and feel of `rag-snap-ui`, including a dark-mode toggle persisted in
the browser. It SHALL NOT introduce a different component framework (e.g. Tailwind,
Material UI).

#### Scenario: Vanilla Framework styling applied

- **WHEN** the UI renders any screen
- **THEN** layout and components use Vanilla Framework classes and CSS custom properties

#### Scenario: Dark mode persists

- **WHEN** the user enables dark mode and reloads the UI
- **THEN** dark mode remains active

### Requirement: API client targets the same origin

The UI SHALL call the API using paths rooted at `${ROOT_PATH}/1.0/...`, where `ROOT_PATH`
defaults to empty so requests are relative to the origin that served the page. The client
SHALL be organized as a small set of resource-oriented modules (e.g. a server/info module,
a chat module, and a knowledge module) using the browser `fetch` API. The client SHALL
interpret the daemon's response envelope: reading `metadata` from `sync` responses, the
operation reference from `async` responses, and surfacing `error` responses as typed errors.

#### Scenario: Same-origin requests

- **WHEN** the UI issues an API request
- **THEN** the request URL is relative to the serving origin (no hardcoded host or port)

#### Scenario: Error envelope surfaced

- **WHEN** the API returns an `error` response
- **THEN** the client raises a typed error carrying the status code and message for display

### Requirement: API client attaches the localhost token at runtime

The API client SHALL include the localhost bearer token with each `/1.0/...` request over
the loopback listener (via an Authorization header or the loopback-scoped credential set by
the `/ui/login` handoff), because those calls require it. The token SHALL be sourced at
runtime and SHALL NOT be baked into the embedded/static assets at build time.

#### Scenario: Token accompanies API calls

- **WHEN** the UI issues a `/1.0/...` request over the loopback listener
- **THEN** the request carries the localhost token obtained at runtime

#### Scenario: Token is not embedded in build artifacts

- **WHEN** the UI is built
- **THEN** no localhost token value is present in the static assets

### Requirement: Interactive chat screen

The UI SHALL provide a chat screen that starts a chat session via `POST /1.0/chat`,
connects to the websocket referenced by the returned operation, and holds a multi-turn
conversation on that connection. It SHALL render streamed assistant tokens incrementally as
they arrive, visually distinguish `<think>` content from the answer, and let the user submit
new prompts without re-establishing the session.

#### Scenario: Start a chat session

- **WHEN** the user opens the chat screen and the session starts
- **THEN** the UI sends `POST /1.0/chat` and connects to the websocket from the operation metadata

#### Scenario: Streamed response rendering

- **WHEN** the daemon streams `token` and `think` frames over the chat websocket
- **THEN** the UI appends tokens to the current answer as they arrive
- **AND** renders `think` content distinctly from the final answer

#### Scenario: Multi-turn on one connection

- **WHEN** the user submits a second prompt in the same chat screen
- **THEN** the UI reuses the open websocket without starting a new session

### Requirement: Active knowledge bases can be selected in chat

The chat screen SHALL let the user choose which knowledge bases are active for the session.
It SHALL list available bases (via `GET /1.0/knowledge`) and apply changes mid-session by
sending the active-knowledge-base control message over the chat websocket, without restarting
the session.

#### Scenario: List available knowledge bases

- **WHEN** the chat screen loads
- **THEN** the UI fetches the list of knowledge bases from `GET /1.0/knowledge` for selection

#### Scenario: Switch active bases mid-session

- **WHEN** the user changes the active knowledge-base selection during a session
- **THEN** the UI sends the active-knowledge-base control message over the open websocket
- **AND** the session continues without reconnecting

### Requirement: Preserve the answer-review data contract

The UI codebase SHALL retain the `QAItem` and `ParsedQAFile` type contract from
`rag-snap-ui` (tolerating both `result` and `results` keys in batch output) so the later
migration of the `answer batch` review experience can reuse it. This contract SHALL NOT be
wired into a UI screen in this change.

#### Scenario: Type contract present and unused

- **WHEN** the UI is built in this change
- **THEN** the `QAItem`/`ParsedQAFile` types exist in the codebase
- **AND** no shipped screen depends on them yet

### Requirement: Multi-page navigation shell

The UI SHALL render a persistent application shell — sidebar navigation, top bar, and shared
application state — from the root layout so it survives client-side route changes. Each UI
section SHALL be a distinct route in the static export (`/`, `/knowledge/`, `/search/`,
`/answer/`, `/prompts/`, `/status/`). Sidebar entries for sections that have shipped SHALL be
links with an active state (`aria-current="page"`); entries for sections that have not shipped
SHALL be non-focusable placeholders (never links or buttons) marked as coming soon. The sidebar
SHALL include a Status entry pinned to the bottom of the rail above the dark-mode toggle. A route
change SHALL update both the top bar's section title and `document.title`.

#### Scenario: Navigating to a shipped section

- **WHEN** the user activates an enabled sidebar entry
- **THEN** the UI navigates client-side to that section's route without a full document reload
- **AND** the entry is marked active with `aria-current="page"`
- **AND** the top bar title and `document.title` reflect the section

#### Scenario: Unshipped sections are inert placeholders

- **WHEN** the sidebar renders an entry whose section has not shipped
- **THEN** the entry is a non-focusable placeholder labelled as coming soon
- **AND** it is not reachable by keyboard and triggers no navigation

#### Scenario: Shell state survives navigation

- **WHEN** the user navigates between sections
- **THEN** the sidebar, dark-mode state, and tracked operations are preserved without remounting

### Requirement: Global operations indicator

The UI SHALL show a global operations indicator in the top bar's status slot on every route,
coexisting with screen-specific status controls. The indicator SHALL be hidden until at least one
operation has been observed in the session, SHALL show the count of running operations with an
accessible label, and SHALL toggle an anchored operations panel listing the session's operations
newest first. Each panel row SHALL show a status dot distinguishing running, succeeded, failed,
and cancelled (derived from the operation's numeric `status_code`), the operation description, a
relative timestamp with the absolute time available, the operation's error message when it
failed, and a progress bar when the operation reports progress metadata. The panel SHALL be
keyboard-operable: the toggle exposes `aria-expanded`/`aria-controls`, the list announces updates
via `aria-live="polite"`, and the panel closes on Escape and on outside click.

#### Scenario: Indicator reflects running work

- **WHEN** a tracked operation is running
- **THEN** the indicator shows the count of running operations with an accessible label
- **AND** completion updates the indicator without a toast or dialog

#### Scenario: Panel lists session operations

- **WHEN** the user opens the operations panel
- **THEN** operations are listed newest first with status dot, description, and relative timestamp
- **AND** a failed operation's row shows its error message
- **AND** a cancelled operation renders distinctly from a failed one

#### Scenario: Panel dismissal

- **WHEN** the panel is open and the user presses Escape or clicks outside it
- **THEN** the panel closes and focus returns to the toggle when it was inside the panel

### Requirement: Operations state is live and reload-safe

The UI SHALL maintain operations state in a single shared provider available to every screen.
Screens SHALL register newly started operations with the provider after receiving an async
response. The provider SHALL seed its list from `GET /1.0/operations` on mount, SHALL subscribe
to the `GET /1.0/events` websocket filtered to operation events for live updates, SHALL
reconnect with backoff and re-fetch the operations list on every (re)connect, and SHALL fall back
to polling `GET /1.0/operations/{id}` for running operations while the websocket is unavailable.
Websocket unavailability SHALL degrade silently (no error surface) as long as the REST API is
reachable.

#### Scenario: Reload does not lose running operations

- **WHEN** the user reloads the UI while an operation is running
- **THEN** the operations panel lists that operation after the reload, seeded from `GET /1.0/operations`

#### Scenario: Live progress via events websocket

- **WHEN** the events websocket delivers an operation event for a tracked operation
- **THEN** the panel row and indicator update without any polling request

#### Scenario: Silent fallback to polling

- **WHEN** the events websocket is unavailable but the REST API is reachable
- **THEN** running operations continue to update via polling
- **AND** no error banner is shown for the websocket outage

### Requirement: Operations can be cancelled from the UI

The UI SHALL offer a Cancel action on a panel row only while the operation is running and its
`may_cancel` flag is true. Cancel SHALL require confirmation through the shared confirm modal
(never `window.confirm`) and then issue `DELETE /1.0/operations/{id}`. A failed cancellation
SHALL surface the API error message without removing the row.

#### Scenario: Cancelling a running operation

- **WHEN** the user activates Cancel on a running, cancellable operation and confirms
- **THEN** the UI issues `DELETE /1.0/operations/{id}`
- **AND** the row transitions to the cancelled state when the daemon reports it

#### Scenario: Non-cancellable operations offer no cancel

- **WHEN** a panel row shows an operation that is terminal or has `may_cancel` false
- **THEN** no Cancel action is rendered for that row

### Requirement: Shared UI primitives for subsequent changes

The UI SHALL provide shared primitives under `ui/components/common/` for later screens to import
rather than re-implement: an empty-state component (muted icon, one-line headline, guidance
including the CLI-equivalent command, optional primary action), a spinner component (spinner icon
plus visible text), a confirm modal component with plain and type-to-confirm variants, and a
generalized status-dot style. The confirm modal SHALL move focus into the dialog on open, trap
focus while open, restore focus on close, and close on Escape and overlay click; its
type-to-confirm variant SHALL keep the destructive button disabled until the typed text exactly
matches the required name.

#### Scenario: Type-to-confirm gates the destructive action

- **WHEN** the type-to-confirm modal is open and the input does not exactly match the required name
- **THEN** the destructive button is disabled
- **AND** it becomes enabled only when the input matches exactly

#### Scenario: Modal focus management

- **WHEN** a confirm modal opens
- **THEN** focus moves into the dialog and cannot Tab outside it
- **AND** closing the modal restores focus to the element that opened it

#### Scenario: Empty state includes the CLI equivalent

- **WHEN** a screen renders the shared empty-state component
- **THEN** the guidance text includes the equivalent CLI command

### Requirement: Prompts page shows the three prompt templates with their state

The UI SHALL provide a Prompts page at `/prompts/` (with the sidebar entry becoming a live
route) rendering the three prompt templates as three stacked cards in the fixed order
`chat_system_prompt`, `answer_system_prompt`, `source_rules`, sourced from `GET /1.0/prompts`.
Each card SHALL show a title, a state chip with a text label reading Default or Customized (not
conveyed by color alone), and a read-only preview of the first lines of the *effective* prompt.
Generation-slot cards SHALL additionally name the active variant when one is active. Cards SHALL
be `<section>` elements labelled by their headings. While the prompts are loading, the page
SHALL render three fixed-height skeleton cards without layout shift; when loading fails, the
page SHALL show the standard error state and block editing. There is no empty state — defaults
always exist.

#### Scenario: Cards render with state

- **WHEN** the Prompts page loads successfully
- **THEN** three cards render in the fixed order, each with its title, a Default or Customized
  chip, and a preview of the effective prompt text
- **AND** a generation-slot card with an active variant names that variant

#### Scenario: Load failure blocks editing

- **WHEN** the prompts cannot be fetched
- **THEN** the page shows the standard error notification with a retry action
- **AND** no card can enter edit mode

### Requirement: Prompt variants can be managed from the Prompts page

Each generation-slot card on the Prompts page SHALL offer variant management: a radio group
(fieldset with legend) listing the stored variants (with head-version tags) and the built-in
default, where selecting a radio activates that choice immediately; per-variant row actions to
open a version history, edit that variant (appending a version without changing the active
selection), and delete it; and a new-variant editor pre-filled with the current effective prompt
(fork semantics) whose name field is validated client-side against the API's naming rule.
Activation, save, create, and restore SHALL use the variants API and on success show a
notification, rendered inside the card acted on, stating that new chats and batch runs will use
the change (or, for a non-active variant edit, that the active prompt is unchanged). Deleting
the active variant SHALL be disabled with the reason exposed in the control's accessible name.
The version-history view SHALL show each version with a content preview, the full text on
demand, and a restore action. The `source_rules` card SHALL keep the single-override edit and
reset controls only — no variant selector, save-as, or version history (that slot exposes no
variants over the API). All controls SHALL be keyboard-reachable and labelled; state SHALL NOT
be conveyed by color alone.

#### Scenario: Activating a variant from the card

- **WHEN** the user selects a stored variant's radio on a generation-slot card
- **THEN** the variant is activated, the card's chip and preview follow it, and a notification
  inside that card states that new chats and batch runs will use it

#### Scenario: Editing a non-active variant

- **WHEN** the user chooses Edit on a variant row that is not active and saves a change
- **THEN** a new version is appended to that variant while the active selection is unchanged

#### Scenario: Creating a new variant forks the current prompt

- **WHEN** the user chooses New variant on a generation-slot card
- **THEN** the editor opens pre-filled with the current effective prompt and a name field
- **AND** on create with a valid name the variant appears in the card's radio group

#### Scenario: Restoring an old version

- **WHEN** the user opens a variant's history and restores an earlier version
- **THEN** the variant's effective content becomes that version's text via a newly appended head version

#### Scenario: Guardrail card has no variants

- **WHEN** the user views the `source_rules` card
- **THEN** it offers the single-override edit and reset controls only, with no variant selector,
  save-as, or version history

### Requirement: Prompts can be edited and saved from the UI

Activating Edit on a card SHALL expand it into edit mode: a monospace textarea (wired to a
label) pre-filled with the effective prompt, with the built-in default viewable and copyable in
a read-only disclosure under the textarea while editing. Only one card SHALL be in edit mode at
a time. Save SHALL be disabled until the content differs from the stored value, SHALL persist
via `PUT /1.0/prompts/{name}`, and on success SHALL show a positive notification stating that
new chats and batch runs will use the saved prompt. A failed save SHALL keep the textarea
content and show a negative notification with retry. Escape in edit mode SHALL act as Cancel.

#### Scenario: Editing with the default visible

- **WHEN** the user enters edit mode on a card
- **THEN** the textarea holds the effective prompt
- **AND** the built-in default is viewable and copyable without leaving edit mode

#### Scenario: Save persists and states when it applies

- **WHEN** the user saves a modified prompt successfully
- **THEN** the UI issues `PUT /1.0/prompts/{name}` and shows a positive notification saying new
  chats and batch runs will use it
- **AND** the card's chip reflects the customized state

#### Scenario: Failed save preserves input

- **WHEN** saving a prompt fails
- **THEN** the textarea keeps the user's content
- **AND** a negative notification with a retry action is shown

#### Scenario: Save disabled without changes

- **WHEN** the textarea content equals the stored value
- **THEN** the Save action is disabled

### Requirement: Prompts can be reset to their defaults from the UI

A card whose prompt is customized SHALL offer a reset-to-default action, available in edit mode,
routed through the shared confirm modal (never `window.confirm`) whose body states that the
customized prompt will be replaced with the built-in default. Confirming SHALL issue
`DELETE /1.0/prompts/{name}` and the card SHALL then show exactly the default text that was
displayed to the user. Non-customized prompts SHALL NOT offer reset.

#### Scenario: Reset flows through confirmation

- **WHEN** the user activates reset on a customized prompt and confirms
- **THEN** the UI issues `DELETE /1.0/prompts/{name}`
- **AND** the card shows the same default text the confirm flow displayed, with the chip back to
  Default

#### Scenario: No reset on default prompts

- **WHEN** a card's prompt is not customized
- **THEN** no reset action is rendered for that card

### Requirement: Unsaved prompt edits are guarded

The UI SHALL track dirty state per editing card. Entering edit mode on another card, navigating
away in-app, or closing/reloading the page with unsaved changes SHALL require confirmation
(in-app via the shared confirm modal; page unload via a `beforeunload` guard). Cancelling an
edit with unsaved changes SHALL also confirm before discarding.

#### Scenario: Switching cards with unsaved changes

- **WHEN** a card has unsaved edits and the user activates Edit on another card
- **THEN** a confirm dialog is shown before the unsaved edits are discarded

#### Scenario: Leaving the page with unsaved changes

- **WHEN** a card has unsaved edits and the user navigates away or unloads the page
- **THEN** the user is asked to confirm before the edits are lost

### Requirement: Knowledge bases list screen

The UI SHALL provide a `/knowledge/` screen that lists the user's knowledge bases in a semantic
table showing each base's name and source count, with per-row actions to export and delete the
base; the name is the way into a base, so there is no separate open action. Above the table, a
**Create** and an **Import** button SHALL each carry an icon and a tooltip, shown on hover and on
focus, that says what the button does. The screen SHALL implement all four standard view states (loading, empty, loaded, error)
per the UX foundation, and its empty state SHALL include the CLI-equivalent command. The base name
SHALL be a real link into the detail screen; the whole row SHALL NOT be a click target.

#### Scenario: Listing knowledge bases

- **WHEN** the user opens `/knowledge/` and bases exist
- **THEN** each base is listed with its name and source count and row actions
- **AND** no row offers an Open action

#### Scenario: Explaining Create and Import

- **WHEN** the user hovers or focuses Create or Import
- **THEN** a tooltip says what the button does

#### Scenario: No knowledge bases yet

- **WHEN** the user opens `/knowledge/` and no bases exist
- **THEN** an empty state is shown with a create action and the `rag-cli.rag k create <name>` hint

#### Scenario: Opening a base

- **WHEN** the user activates a base's name link
- **THEN** the detail screen for that base is shown

### Requirement: Knowledge engine initialization gate

When the knowledge engine is uninitialized, the `/knowledge/` screen SHALL surface a caution
notification with an action to initialize the engine, without blocking the rest of the page. The
initialization SHALL run as a tracked asynchronous operation; on success the UI SHALL show the
resulting embedding and rerank model identifiers in a copyable form.

#### Scenario: Engine uninitialized

- **WHEN** the engine is reported uninitialized on load
- **THEN** a caution notification with an "Initialize engine" action is shown
- **AND** the rest of the page remains usable

#### Scenario: Initializing the engine from the UI

- **WHEN** the user triggers "Initialize engine"
- **THEN** the work runs as a tracked operation
- **AND** on success the embedding and rerank model identifiers are shown in a copyable snippet

### Requirement: Create and delete a knowledge base from the UI

The UI SHALL let the user create a knowledge base via a modal with a validated name field, and
delete a base via a type-to-confirm modal whose body states the source count and that the action
cannot be undone. Deletion SHALL match CLI semantics (§8 of the UX foundation). Validation errors
on create SHALL keep the modal open with a field-level message and preserve the user's input.

#### Scenario: Creating a base

- **WHEN** the user submits a valid name in the create modal
- **THEN** the base is created, the list refreshes, and a success notification is shown

#### Scenario: Create validation error

- **WHEN** creation fails validation or conflicts with an existing name
- **THEN** the modal stays open with a field-level error and the entered name is preserved

#### Scenario: Deleting a base

- **WHEN** the user opens delete for a base
- **THEN** a type-to-confirm modal states the source count and requires typing the base name
- **AND** the destructive action stays disabled until the typed name matches exactly

### Requirement: Knowledge base detail with sources

The UI SHALL provide a `/knowledge/?kb=<name>` detail view (query-param routing, read via
`useSearchParams()`) rendered by the same page as the list, with a back link to the list. The
detail view SHALL list the base's ingested sources as items of two lines: the source's name
(title or filename, or its path for a repository file) on the first, and on the second its type,
label, ingested time (relative, with the absolute time as its title) and its ID when the name does
not show it; with an icon-only metadata action at the start of the item, before its name (named
by its accessible label and a tooltip), and an action to forget the source. Files from a
repository ingest SHALL be listed under their repository (see "Repository ingests in the base
detail"). The list SHALL keep one order whatever order sources were ingested in: repositories
first (by repository, their files by path), then web pages, then uploaded files, each kind in name
order. The action that ingests a single source SHALL be named "Add source", since it ingests
files, web pages and repositories. Forgetting SHALL use a plain confirm modal naming the source and base. The
metadata view SHALL render the stored metadata and expose the raw JSON in a copyable block.

#### Scenario: Viewing sources

- **WHEN** the user opens a base's detail view
- **THEN** its ingested sources are listed with id, title, type, and ingested time

#### Scenario: No sources ingested

- **WHEN** a base has no sources
- **THEN** an empty state is shown with an ingest action and the CLI ingest hint

#### Scenario: Inspecting source metadata

- **WHEN** the user opens a source's metadata
- **THEN** the stored metadata is shown with the raw JSON available in a copyable block

#### Scenario: Forgetting a source

- **WHEN** the user confirms forget for a source
- **THEN** the source's chunks and metadata are removed and the list refreshes

### Requirement: Ingest a document from the UI

The UI SHALL let the user ingest a single source into a base via a modal offering an upload-file
or from-URL choice, a source-identifier field prefilled from the filename, and a force-re-ingest
option. On submit the UI SHALL start a tracked operation and close the modal immediately, letting
the row appear when the operation reports success. A duplicate-identifier error without force SHALL
keep the modal open with a field-level message and preserve the user's input.

#### Scenario: Ingesting by upload

- **WHEN** the user chooses a file, sets or accepts a source id, and submits
- **THEN** a tracked ingest operation starts and the modal closes immediately

#### Scenario: Ingesting from a URL

- **WHEN** the user enters a valid URL and submits
- **THEN** a tracked ingest operation starts for that URL

#### Scenario: Duplicate source id without force

- **WHEN** ingestion is rejected because the source id already exists and force is off
- **THEN** the modal stays open with a message telling the user to enable force re-ingest, and input is preserved

#### Scenario: In-progress hint on the detail view

- **WHEN** an ingest operation for the open base is running
- **THEN** the sources table shows a live-updating in-progress hint above it

### Requirement: Batch ingest from the UI

The UI SHALL let the user batch-ingest by uploading the YAML manifest the CLI accepts, parse it
client-side, and preview the entries (with a type indicator per entry) before starting. Each entry
SHALL join a tracked operation. Entries requiring credentials the daemon lacks SHALL fail with the
exact env-var hint (`GITHUB_TOKEN` / `GITEA_TOKEN`).

#### Scenario: Previewing a manifest

- **WHEN** the user uploads a valid manifest
- **THEN** its entries are previewed with type indicators before the batch starts

#### Scenario: Running a batch

- **WHEN** the user starts the batch
- **THEN** the entries are ingested as tracked operations with progress

#### Scenario: Missing token for a repo entry

- **WHEN** a github or gitea entry lacks its token on the daemon
- **THEN** that entry fails with the exact env-var hint and the rest proceed

### Requirement: Export and import knowledge bases from the UI

The UI SHALL let the user export a base as a tracked operation and, on success, download the
resulting archive through the browser. The UI SHALL let the user import a base via a modal in
which the user uploads an archive with an optional target name and a force-overwrite option that
warns inline. Import SHALL run as a tracked operation and refresh the list on success. The import
modal SHALL offer no Google Drive source: bases kept in Drive are followed from the Google Drive
tab, and the modal SHALL point there.

#### Scenario: Exporting and downloading

- **WHEN** the user exports a base and the operation completes
- **THEN** the UI offers a browser download of the archive

#### Scenario: Importing an archive

- **WHEN** the user uploads an archive in the import modal and submits
- **THEN** a tracked import operation runs and the list refreshes on success

#### Scenario: Round-trip

- **WHEN** a base is exported and its downloaded archive is re-imported
- **THEN** the base is restored without re-embedding

#### Scenario: Import is from a file only

- **WHEN** the user opens the import modal
- **THEN** the modal asks for an archive file, offers no Google Drive source, and points to the Google Drive tab

### Requirement: Connect and disconnect Google Drive from the Google Drive tab

The UI SHALL let the user connect a Google account from the Google Drive tab. When
the daemon reports Drive is not configured, the UI SHALL render an information state naming the
`gdrive.client.id`/`gdrive.client.secret` package config keys and linking the Status page, instead of
a connect action. When configured but not connected, the UI SHALL offer a connect action that opens
the daemon-provided consent URL in a **new tab** (never navigating the app away) and shows a waiting
state with a focusable cancel while it polls for completion. On denial or timeout the UI SHALL show a
recoverable error with retry. Once connected, the UI SHALL show the connected account when available
and a disconnect action guarded by a confirm that deletes the stored token. The UI SHALL never render
the token or raw OAuth URLs containing secrets.

#### Scenario: Drive not configured

- **WHEN** the daemon reports Drive is not configured
- **THEN** the UI shows an information state pointing at the config keys and the Status page, with no connect button

#### Scenario: Connecting in a new tab

- **WHEN** the user starts the connect flow
- **THEN** the UI opens the consent URL in a new tab, keeps app state, and shows a waiting state with cancel

#### Scenario: Consent completes

- **WHEN** consent completes in the other tab
- **THEN** the tab shows the connected state automatically

#### Scenario: Consent denied or times out

- **WHEN** consent is denied or times out
- **THEN** the tab shows a recoverable error with retry, distinct from the timeout case

#### Scenario: Disconnecting

- **WHEN** the user disconnects behind the confirm
- **THEN** the stored token is deleted and the connect state returns

### Requirement: Status page shows per-service health cards

The UI SHALL provide a `/status/` page whose Status zone renders a list (semantic `<ul>`) of
one card per service in fixed order — OpenSearch (knowledge store), Inference server (chat
backend), Tika (text extraction), ragd (daemon) — sourced from `GET /1.0/status`. Each card
SHALL show a status dot plus the state word (**Running** / **Unreachable** / **Not
configured**) so color never carries meaning alone, and the resolved endpoint URL as copyable
muted small text. Per-card details: the OpenSearch card SHALL show the configured embedding and
rerank model IDs as copyable code snippets, the list of deployed OpenSearch ML models (name,
algorithm, version), and a caution note on any configured model ID that is not deployed; the
Inference card SHALL show the detected LLM model name; the Tika card SHALL show the reported
version; the ragd card SHALL show the API version and enabled listeners. An unreachable
service's card SHALL grow a one-line CLI diagnostic hint (e.g. `snap services rag-cli` or the
relevant config key). Cards SHALL degrade independently — one unreachable service MUST NOT
error the page. The sidebar's bottom-pinned Status entry SHALL become a live route to this
page.

#### Scenario: Healthy services render with details

- **WHEN** the status page loads and `GET /1.0/status` reports all services running
- **THEN** four cards render in the fixed order, each with a dot, the word "Running", and a copyable endpoint
- **AND** the OpenSearch card lists the configured model IDs as copyable snippets and the deployed models with name, algorithm, and version

#### Scenario: Configured model not deployed is flagged

- **WHEN** the status payload flags the configured embedding model ID as not deployed
- **THEN** the OpenSearch card shows a caution note on that model ID

#### Scenario: Unreachable service degrades alone

- **WHEN** the status payload reports Tika unreachable and the other services running
- **THEN** the Tika card shows "Unreachable" plus a CLI diagnostic hint
- **AND** the other cards render their normal details and the page shows no global error

#### Scenario: Status entry is a live route

- **WHEN** the user activates the sidebar's Status entry
- **THEN** the UI navigates to `/status/` and the entry is marked active with `aria-current="page"`

### Requirement: Status refreshes on demand, not by polling

The Status zone SHALL fetch on page mount and via an explicit Refresh button accompanied by a
relative last-checked timestamp. The page MUST NOT auto-poll. A completed refresh SHALL be
announced through a polite live region.

#### Scenario: Manual refresh

- **WHEN** the user activates Refresh
- **THEN** the UI re-requests `GET /1.0/status`, updates the cards and the last-checked timestamp
- **AND** a polite live region announces that the status was updated

### Requirement: Configuration table lists keys with layer provenance

The `/status/` page's Configuration zone SHALL render the entries from `GET /1.0/config` as a
semantic table — dot-namespaced Key in monospace, Value, and a Layer chip (`package` plain,
`user` positive) — with column header cells, filterable client-side through a search box.
Redacted values SHALL render as a mask and never as the secret. The zone's loading and error
states SHALL be independent of the Status zone, and the error state SHALL offer the CLI
fallback command.

#### Scenario: Filterable config table

- **WHEN** the user types `chat` into the configuration search box
- **THEN** only rows whose key matches remain visible

#### Scenario: Secrets render masked

- **WHEN** the config payload contains a redacted value
- **THEN** the row renders a mask (`••••`) and the secret value appears nowhere in the DOM

### Requirement: Config values are editable on the user layer only

Each config row SHALL offer inline editing via a pencil button (`aria-label="Edit <key>"`) that
swaps the value cell for an input with Save and Cancel, moving focus into the input and back to
the pencil on cancel or save. Saving SHALL issue `PUT /1.0/config/{key}` (a user-layer write);
daemon validation errors SHALL render as field-level messages on the row without losing the
input. The UI MUST NOT offer creation of new keys. A row whose layer is `user` SHALL offer
"Revert to package value" behind a confirm modal showing both values, issuing
`DELETE /1.0/config/{key}`. After a successful save of a key affecting a service connection,
the UI SHALL show a caution notification pointing at the Status zone. When `GET /1.0/config`
reports the caller may not write, the whole zone SHALL render read-only with an information
notification explaining the CLI alternative (`sudo rag-cli.rag set <key>=<value>`), with no
edit affordances.

#### Scenario: Inline edit writes the user layer

- **WHEN** the user edits `chat.http.port`, enters a new value, and saves
- **THEN** the UI issues `PUT /1.0/config/chat.http.port` and the row shows the new value with a `user` layer chip
- **AND** a caution notification advises checking the Status zone

#### Scenario: Validation error stays on the row

- **WHEN** the daemon rejects a save as a client error
- **THEN** the row shows a field-level validation message and the user's input is preserved

#### Scenario: Revert to package value

- **WHEN** the user chooses "Revert to package value" on a user-layer row and confirms in the modal showing both values
- **THEN** the UI issues `DELETE /1.0/config/{key}` and the row shows the package value with a `package` chip

#### Scenario: Read-only mode without write permission

- **WHEN** `GET /1.0/config` reports `writable` false
- **THEN** the Configuration zone renders without any edit or revert affordances
- **AND** an information notification explains how to edit via the CLI

### Requirement: Search page runs retrieval-only queries

The UI SHALL provide a `/search/` page that runs hybrid retrieval (via `POST /1.0/search`)
over selected knowledge bases and displays the matching chunks, without any LLM generation —
parity with `k search` and the in-chat `/search` slash command. The page SHALL be a single
column under the app shell: a Vanilla `p-search-box` query bar (input + submit,
`aria-label="Search knowledge bases"`, Enter submits), a scope row, and the results list.
The sidebar's Search entry SHALL become a live route to this page, marked active with
`aria-current="page"` when current.

#### Scenario: Submitting a query returns ranked chunks

- **WHEN** the user enters a query with at least one knowledge base selected and submits
- **THEN** the UI issues `POST /1.0/search` with the verbatim query, the selected bases, and the chosen top-k count
- **AND** the results render in ranked order without contacting the inference server

#### Scenario: Search entry is a live route

- **WHEN** the user activates the sidebar's Search entry
- **THEN** the UI navigates to `/search/` and the entry carries `aria-current="page"`

### Requirement: Search scope is selectable via KB chips and a top-k select

The scope row SHALL offer a knowledge-base multi-select rendered as toggle chips
(`p-chip`/`p-chip--positive`, the exact pattern from the chat screen) and a compact
`<select>` labeled "Results" with options 5 / 10 / 15 / 25, defaulting to **10** (parity
with `k search --top`). Default base selection: all bases selected when exactly one exists;
otherwise the base named `default` when it exists, else all bases. Submitting with no base
selected SHALL be prevented client-side rather than surfacing the daemon's 400 error. Chips
and the select SHALL sit in tab order between the query input and the results.

#### Scenario: Default scope with multiple bases

- **WHEN** the page loads and the knowledge bases include one named `default`
- **THEN** only the `default` base chip starts selected and the Results select shows 10

#### Scenario: Toggling scope chips

- **WHEN** the user toggles a base chip off so that no base remains selected
- **THEN** submission is prevented and the UI indicates at least one base is required

### Requirement: Search query and scope round-trip through the URL

The query, selected bases, and top-k SHALL persist in the URL (`/search/?q=…`) so a search
is shareable and reloadable. Loading a URL containing a query SHALL restore the scope and
re-run the search automatically.

#### Scenario: Reload reproduces the search

- **WHEN** the user reloads a URL of the form `/search/?q=<query>&…` produced by a previous search
- **THEN** the query bar, base chips, and Results select restore the encoded state
- **AND** the same search runs and renders results without further input

### Requirement: Search results render full chunks with score and provenance

Each matching hit SHALL render as one card in ranked order showing: a header with the rank number,
the source ID, the knowledge base name as a non-interactive chip, and the relevance score
right-aligned to 3 decimals; the chunk's full content preserving paragraph breaks and
without truncation; and a footer with provenance details in small text. The results region
SHALL be announced via `aria-live="polite"` as "N results", where N counts matching hits only, be preceded by an off-screen
"Results" heading, and focus SHALL remain in the query input after submit. The source ID
SHALL render as plain text until a knowledge-detail route exists to link to.

#### Scenario: Result card contents

- **WHEN** a search returns matching hits
- **THEN** each card shows rank, source ID, KB name chip, and the score to 3 decimals
- **AND** the complete chunk content renders untruncated with paragraph breaks preserved
- **AND** the output matches what `k search` prints for the same query (chunks, scores, provenance, and the matching/similar split)

#### Scenario: Results announced to assistive tech

- **WHEN** a search completes with N matching hits
- **THEN** a polite live region announces "N results" and focus is still in the query input

### Requirement: Search page distinguishes initial, loading, no-hits, no-KBs, and error states

The page SHALL implement distinct states: **initial** (no query yet) — an empty state
explaining hybrid semantic + lexical retrieval with reranking, no LLM, including the CLI
hint `rag-cli.rag k search "<query>"`; **loading** — a spinner replaces the results area and
the submit control is disabled to prevent double-submit; **no hits** — shown when no hit matches, a message naming the
searched bases, stating that no results match the query, and suggesting widening the base selection, followed by the similar-results toggle when similar results exist; **no knowledge
bases exist** — a caution notification linking to create/ingest a knowledge base first;
**error** — the standard error notification, with the standard daemon-unreachable message
for connection failures. No-hits, no-KBs, and error SHALL be visually and semantically
distinct states.

#### Scenario: Initial state

- **WHEN** the page loads without a query in the URL
- **THEN** an empty state explains retrieval-only search and shows the CLI equivalent command

#### Scenario: No hits vs error are distinct

- **WHEN** a search succeeds with zero matching hits
- **THEN** the UI shows the no-hits message naming the searched bases — not an error notification
- **AND** offers the similar-results toggle when the response contains similar results
- **AND** a failed request instead shows a negative notification with the daemon error message

#### Scenario: No knowledge bases exist

- **WHEN** the page loads and `GET /1.0/knowledge` returns no bases
- **THEN** a caution notification explains a knowledge base must be created and ingested first

### Requirement: Chat composer supports slash commands

The chat screen's composer SHALL recognize input starting with `/` as a slash command
instead of a prompt, supporting `/save [title]` and `/history` with the same semantics as
the REPL. While the input starts with `/`, the composer SHALL show a filtering hint list
of matching commands (mirroring the REPL's slash hints) that can be navigated and
accepted by keyboard. An unknown slash command SHALL show the list of available commands
inline without sending anything to the daemon. `/save` SHALL send the `save` control
message over the open chat websocket and surface the returned title in a positive
notification; saving with no completed turns SHALL surface the rejection message.

#### Scenario: Composer hints while typing a slash command

- **WHEN** the user types `/` in the chat composer
- **THEN** a hint list shows the available slash commands, narrowing as the user types
- **AND** the highlighted command can be accepted from the keyboard

#### Scenario: Saving from the composer

- **WHEN** the user submits `/save release notes` during an active session
- **THEN** the UI sends the `save` control message with that title over the websocket
- **AND** shows a positive notification naming the saved title

#### Scenario: Unknown command stays local

- **WHEN** the user submits `/frobnicate`
- **THEN** the UI lists the available slash commands and sends nothing over the websocket

### Requirement: Chat history panel lists, searches, and resumes saved chats

Submitting `/history` (or activating an equivalent History control on the chat screen) SHALL
open a history panel listing saved chats from `GET /1.0/chats` newest-first, each
row showing title, relative last-updated time, model, and turn count. A search box SHALL
filter the list via the endpoint's `search` parameter. Selecting a chat SHALL resume it:
the UI starts a new session via `POST /1.0/chat` with the saved-chat id, replaces the
transcript view with the restored conversation, and applies the restored knowledge-base
selection to the chips. The panel SHALL be keyboard-operable and close on Escape without
side effects. When no chats exist the panel SHALL show the shared empty-state component
including the `/save` guidance.

#### Scenario: Resuming from the panel

- **WHEN** the user opens the history panel and selects a saved chat
- **THEN** the UI issues `POST /1.0/chat` with that chat's id, renders the restored transcript, and updates the active-base chips to the saved set
- **AND** the next prompt continues that conversation

#### Scenario: Searching the panel

- **WHEN** the user types "bedrock" in the panel's search box
- **THEN** the list refreshes via `GET /1.0/chats?search=bedrock` and shows only matching chats

#### Scenario: Dismissing the panel

- **WHEN** the panel is open and the user presses Escape
- **THEN** the panel closes and the current conversation is unchanged

#### Scenario: Empty history state

- **WHEN** no chats have been saved and the panel opens
- **THEN** the shared empty-state component explains saving with `/save`

### Requirement: Saved chats can be deleted from the history panel

Each history panel row SHALL offer a delete action routed through the shared confirm
modal (never `window.confirm`), naming the chat title in the confirmation body.
Confirming SHALL issue `DELETE /1.0/chats/{id}` and remove the row; a failed deletion
SHALL surface the API error without removing the row. Deleting a chat SHALL NOT
interrupt the live session, including when the live session was resumed from that chat.

#### Scenario: Deleting a saved chat

- **WHEN** the user activates delete on a history row and confirms in the modal
- **THEN** the UI issues `DELETE /1.0/chats/{id}` and the row disappears from the panel

#### Scenario: Failed deletion keeps the row

- **WHEN** the delete request fails
- **THEN** the row remains and the API error message is shown

### Requirement: Batch manifests are read with a full YAML reader

The UI SHALL parse batch manifests with a reader that handles the same YAML the CLI accepts, rather
than a subset. It SHALL correctly read nested block sequences of mappings, block scalar values
(`|` and `>`), and both inline and block sequence forms — so a manifest authored for the CLI is read
by the UI with the same meaning.

In particular, a top-level `prompt` written as a block scalar SHALL be read with its full body. A
manifest SHALL NOT be accepted with a silently truncated or substituted value for any field the UI
recognises; a manifest the reader cannot interpret SHALL surface a field-level validation error and
SHALL NOT be sent to the API.

Unknown fields SHALL continue to be tolerated rather than rejected, matching the CLI's lenient
decoding, but a recognised field SHALL never be read into a wrong value.

#### Scenario: Block scalar prompt is read in full

- **WHEN** a user supplies a manifest whose `prompt` is written as a block scalar
- **THEN** the preview and the submitted run carry the prompt's full body

#### Scenario: Nested mappings are read

- **WHEN** a user supplies a manifest containing a nested block sequence of mappings
- **THEN** the reader interprets its entries rather than skipping them

#### Scenario: Unknown fields still tolerated

- **WHEN** a manifest carries a field the UI does not recognise
- **THEN** the manifest is still accepted and the unknown field does not cause a validation error

### Requirement: Domain routing is carried and previewed before a run

The UI SHALL read a manifest's `domains` list and `questions[].source` values, include them in the
manifest it posts to the batch API, and show the routing in the pre-run preview alongside the
knowledge bases and question list.

The preview SHALL show, per domain entry, its `match` pattern, its context, and how many of the
manifest's questions that entry would apply to — so an operator can see that routing covers the rows
they expect before spending a run. A question the routing would not reach SHALL be identifiable in the
preview.

The preview's resolution SHALL be advisory: the run's applied domain, as recorded in the results, is
authoritative. Where the UI's own validation of the `domains` list fails — an entry with neither
`context` nor `keywords`, or a duplicate `match` — it SHALL surface a field-level validation error and
SHALL NOT call the batch API.

#### Scenario: Routing appears in the preview

- **WHEN** a user supplies a manifest carrying a `domains` list
- **THEN** the preview shows each entry's pattern, its context, and the number of questions it would apply to

#### Scenario: Unrouted questions are visible

- **WHEN** a manifest's routing leaves some questions matching no entry
- **THEN** the preview identifies those questions

#### Scenario: Routing is posted with the run

- **WHEN** a user runs a previewed manifest carrying domain routing
- **THEN** the posted manifest includes the `domains` list and any `questions[].source` values

#### Scenario: Invalid routing is rejected client-side

- **WHEN** a manifest's `domains` list contains an entry with neither context nor keywords, or a duplicate pattern
- **THEN** the UI shows a validation error and does not call the batch API

### Requirement: Applied domain is shown in results review

The batch results review surface SHALL show the domain applied to each question when the results
record one, and SHALL render a question that resolved to no domain without a placeholder. The domain
SHALL be presented as part of the question's card, distinct from the answer text and from the
collapsible provenance section.

Results files that carry no domain values — those produced before domain routing existed — SHALL
render unchanged, so the surface stays backward compatible with previously exported files.

#### Scenario: Domain shown on a card

- **WHEN** a result set records an applied domain for a question
- **THEN** that question's card shows the domain

#### Scenario: Unrouted question card

- **WHEN** a result set records no domain for a question
- **THEN** that question's card shows no domain and no placeholder

#### Scenario: Older results file still renders

- **WHEN** a user opens a previously exported results file that carries no domain values
- **THEN** the review surface renders it without error

### Requirement: Manifests written by the UI carry routing and a stub

A manifest the UI serialises SHALL carry any `domains` list and `questions[].source` values it holds,
using YAML forms the CLI reads back with the same meaning — including a block scalar where a value
spans multiple lines.

A manifest the UI's document build flow writes SHALL carry the same commented `domains:` stub the CLI
emits, so a manifest built in the UI is as ready to route as one built on the command line.

#### Scenario: Serialised manifest round-trips routing

- **WHEN** the UI serialises a manifest carrying domain routing
- **THEN** re-reading the output yields the same routing

#### Scenario: Multi-line values survive serialisation

- **WHEN** the UI serialises a manifest whose prompt or domain context spans multiple lines
- **THEN** the output preserves the line structure and re-reads to the same value

#### Scenario: UI-built manifest carries the stub

- **WHEN** a user builds a manifest from a document in the UI
- **THEN** the written manifest carries the commented `domains:` stub

### Requirement: Build wizard offers an analysis path alongside extraction

The build wizard's upload step SHALL let the user choose how the uploaded document becomes a manifest:
the existing extraction path, or the analysis path that generates a complete manifest. Extraction SHALL
remain the default, so the wizard's established behaviour is what an unchanged interaction produces.

When the daemon does not advertise analysis as available, the analysis choice SHALL be shown as
unavailable with the reason, rather than being hidden or offered and then failing on submit.

The upload step SHALL accept, for the analysis path only, any number of additional context documents
alongside the primary RFP document, listed so the user can remove one before submitting. The primary
document SHALL remain distinguishable from the context documents.

Choosing analysis SHALL replace the wizard's remaining steps with the analysis steps rather than
layering on top of them, so the user is never presented with both a column-selection step and an
interview.

#### Scenario: Extraction remains the default

- **WHEN** a user uploads a document and submits without changing the path
- **THEN** the wizard runs the existing extraction flow unchanged

#### Scenario: Adding context documents

- **WHEN** a user selects the analysis path and adds two context documents
- **THEN** both are listed alongside the primary document, each can be removed before submitting, and the primary document remains identifiable

#### Scenario: Analysis unavailable on this daemon

- **WHEN** the daemon does not advertise analysis as available
- **THEN** the analysis choice is shown as unavailable with the reason, and the extraction path still works

### Requirement: Triage is reviewed before the interview

After the analysis upload completes, the wizard SHALL present the triage before asking the interview
questions: the RFP identity, the structure found, the estimated question count, whether OpenStack is in
scope, whether questions carry several answer fields, and the suggested knowledge bases.

The per-document conveyance report SHALL be shown, so a user can see which documents were read natively
and which were converted, and reconsider before spending a generation call.

The user SHALL be able to abandon the analysis at this point without generating a manifest.

The triage step SHALL render the initial, loading, empty and error states, and SHALL surface an expired
analysis session as a recoverable error that returns the user to the upload step rather than as a dead
end.

#### Scenario: Triage is shown before the interview

- **WHEN** the analysis upload operation completes
- **THEN** the wizard shows the triage and the per-document conveyance report, and has not yet asked the interview questions

#### Scenario: Abandoning after triage

- **WHEN** a user abandons at the triage step
- **THEN** no manifest is generated and no further model call is made

#### Scenario: Expired session at generation

- **WHEN** the analysis session has expired by the time the user submits the interview
- **THEN** the error is surfaced as recoverable and the user is returned to the upload step

### Requirement: Interview is a form conditioned on the triage

The wizard SHALL collect the interview as a form: the target answer length in words, prefilled with the
configured default; whether that length is a hard limit that must never be exceeded or a soft target
that may be slightly exceeded, presented as an explicit choice with neither option preselected by
absence; and the OpenStack flavour.

The OpenStack choice SHALL be presented only when the triage reported that the RFP requires OpenStack.
When the triage reported OpenStack is not in scope, the control SHALL NOT be rendered.

The form SHALL not permit submission with an answer length that is absent, zero, or not a number, and
SHALL say what is wrong at the field rather than only on submit.

Submitting SHALL run generation as a tracked asynchronous operation, showing a running state, in the
same manner as the wizard's existing extraction submit.

#### Scenario: Length prefilled with the configured default

- **WHEN** the interview form is shown
- **THEN** the answer length is prefilled with the configured default and the hard-or-soft choice is presented explicitly

#### Scenario: OpenStack choice conditioned on triage

- **WHEN** the triage reported that the RFP does not require OpenStack
- **THEN** the OpenStack flavour control is not rendered

#### Scenario: Invalid answer length

- **WHEN** a user clears the answer length and attempts to submit
- **THEN** the form reports the problem at the field and does not submit

#### Scenario: Generation runs as a tracked operation

- **WHEN** a user submits the interview
- **THEN** generation runs as a tracked asynchronous operation with a visible running state

### Requirement: Generated manifest is reviewed with its check findings before running

When generation completes, the wizard SHALL present the generated manifest for review together with its
check findings, before offering to run it.

The review SHALL show the question count, the knowledge bases and kapa source groups selected, the
domains with the number of questions each would route, and the generated prompt. The prompt SHALL be
readable in full rather than only as a truncated preview, since it is the artefact most likely to need
an edit.

Check findings SHALL be shown at their two severities, visually distinguished by more than colour
alone. A zero-match domain pattern SHALL read as a warning that may be intentional, not as a failure.

The review SHALL offer the same two actions the wizard's configure step offers — download the manifest
without running it, and run it — and downloading SHALL produce a YAML manifest that the CLI accepts
unchanged. A manifest carrying defects SHALL still be downloadable, so the user can fix it by hand.

Generated questions SHALL be editable before running, in the same manner as extracted candidate
questions, and the check findings shown SHALL correspond to what will actually run.

#### Scenario: Manifest and findings are shown together

- **WHEN** generation completes
- **THEN** the wizard shows the question count, selected knowledge bases and kapa source groups, the domains with per-domain match counts, the full generated prompt, and the check findings

#### Scenario: Warning reads as a warning

- **WHEN** the findings include a domain pattern matching no question
- **THEN** it is presented as a warning that may be intentional, distinguished from a defect by more than colour

#### Scenario: Downloading a generated manifest

- **WHEN** a user downloads the generated manifest
- **THEN** the saved YAML is accepted unchanged by the CLI's `answer batch`

#### Scenario: Editing before running

- **WHEN** a user edits the generated questions and then runs
- **THEN** the run uses the edited questions and the findings shown reflect what runs

#### Scenario: Defective manifest is still downloadable

- **WHEN** the check findings include a defect
- **THEN** the manifest can still be downloaded for hand-editing

### Requirement: A manifest can be checked from the UI without running it

The answer screen SHALL let a user check a manifest they supply — one loaded from a file as the run
flow already accepts — and see its findings, without starting a run.

The findings surface SHALL be the same one the generated-manifest review uses, so a hand-written and a
generated manifest are reported identically.

#### Scenario: Checking a supplied manifest

- **WHEN** a user supplies a manifest file and asks for it to be checked
- **THEN** the findings are shown and no run is started

#### Scenario: Same surface for both origins

- **WHEN** a hand-written manifest and a generated manifest carrying the same defects are checked
- **THEN** the findings are presented identically

### Requirement: A question-count shortfall is presented as a decision

When generation fails with a question-count shortfall, the build wizard SHALL present it as a decision
for the user rather than a dead end. It SHALL show both the estimated and the produced counts, and say
that the extraction finished normally, so the gap may be a disagreement about how finely to split rather
than missing questions. It SHALL show each section's produced count beside its estimate. It SHALL offer
an explicit action to continue with the produced questions, an action to re-run the extraction with
more reasoning, and an action to start again from upload.

Continuing SHALL run as a tracked asynchronous operation in the same manner as the original generation,
and SHALL NOT re-upload the documents. The notice SHALL be distinguished from an error by icon and
text, not by colour alone, and SHALL follow the wizard's existing notification and view-state
conventions.

A truncated or empty generation SHALL continue to be presented as an error with no continue action.

#### Scenario: Shortfall offers a continue action

- **WHEN** generation reports a shortfall of 111 questions against an estimate of 168
- **THEN** the wizard shows both counts and the per-section breakdown, states that extraction finished normally, and offers to continue with 111 questions, re-run with more reasoning, or start again

#### Scenario: Continuing after a shortfall

- **WHEN** the user chooses to continue with the produced questions
- **THEN** generation resumes as a tracked operation without re-uploading, and the resulting manifest is reviewed with its findings as usual

#### Scenario: Re-running with more reasoning

- **WHEN** the user chooses to re-run the extraction after a shortfall
- **THEN** a tracked operation repeats the extraction at higher reasoning effort without re-uploading, and its result is either reviewed as usual or presented as a shortfall again

#### Scenario: Truncation offers no continue action

- **WHEN** generation fails because a response was truncated
- **THEN** the wizard shows the error with no action to continue

### Requirement: The build wizard collects analysis instructions

When the analysis path is chosen, the build wizard's upload step SHALL offer an optional, labelled
multi-line field for instructions to the analysis, with an example of the kind of instruction that
helps (granularity, scope, which questions to include). The field SHALL state its length limit and
SHALL report an over-long value at the field rather than only on submit. Instructions SHALL be sent
with the documents, and the triage step SHALL show the instructions the session is working to.

The field SHALL NOT be shown on the extraction path, which makes no model call it could steer.

#### Scenario: Instructions sent with the documents

- **WHEN** a user enters instructions and starts analysis
- **THEN** the instructions are uploaded with the documents and shown on the triage step

#### Scenario: Extraction path shows no instructions field

- **WHEN** the extraction path is chosen
- **THEN** no instructions field is rendered

#### Scenario: Over-long instructions

- **WHEN** a user enters instructions over the limit
- **THEN** the field reports the problem and analysis cannot be started

### Requirement: The generated prompt is editable while the appended rules are not

The generated-manifest review step SHALL present the model-written part of the prompt in an editable,
labelled text area. It SHALL present the rules rag-cli appends below it, read-only and visibly
distinct, stating that they are added by rag-cli and cannot be edited here.

Downloading or running the generated manifest SHALL use the edited model-written part followed by the
unchanged appended rules. An edit SHALL NOT be able to remove, reorder or alter the appended rules.

The step SHALL indicate when the prompt has been edited and SHALL offer to restore the generated
text. Leaving the step with unsaved edits SHALL follow the wizard's existing unsaved-progress guard.

#### Scenario: Editing the generated prompt

- **WHEN** a user edits the model-written part of the prompt and downloads the manifest
- **THEN** the downloaded prompt is the edited part followed by the unchanged appended rules

#### Scenario: Rules cannot be edited

- **WHEN** the review step is shown
- **THEN** the appended rules are displayed read-only, outside the editable area

#### Scenario: Restoring the generated text

- **WHEN** a user who has edited the prompt chooses to restore it
- **THEN** the editable area returns to the generated text and the edited indicator clears

### Requirement: Search page hides similar results behind a toggle

The page SHALL show only hits the response marks as matching (hits without the flag count as matching). When other hits exist, the page SHALL show below the matching results a message giving their number and saying they do not match the query, with a toggle that shows or hides them. Similar results SHALL start hidden on every search, and shown ones SHALL render as cards marked as not matching.

#### Scenario: Similar results start hidden

- **WHEN** a search returns 2 matching hits and 8 hits with `matched: false`
- **THEN** the 2 matching cards render
- **AND** a message states that 8 similar results do not match the query, with a control to show them
- **AND** no similar-result card is visible

#### Scenario: Toggling similar results

- **WHEN** the user activates the show control
- **THEN** the 8 similar-result cards render below the message, each marked as not matching
- **AND** the control now hides them again, and its expanded state is exposed to assistive tech

#### Scenario: New search collapses similar results

- **WHEN** similar results are shown and the user submits another query
- **THEN** the new search's similar results start hidden

### Requirement: Judge verdicts are shown in results review

The batch results review surface SHALL show, on each question card whose result carries a verdict:
- a rating badge (green, yellow or red);
- the confidence score;
- the verdict comment.

The badge SHALL be distinct from the answer text. The comment SHALL appear in the card without being expanded. A not-judged result SHALL show a neutral "Not judged" badge and its reason.

When the result set carries a `judge` summary, the surface SHALL show a summary strip with the count per rating. The surface SHALL also offer a filter that limits the cards to chosen ratings. Every card SHALL keep its spreadsheet row number (first answer = row 2) when the cards are filtered.

A results file with no verdicts SHALL render exactly as before, with no badges, no summary strip and no filter.

While a batch operation is in its judging phase, the running view SHALL show judging progress.

#### Scenario: Verdict on a card

- **WHEN** a result carries a red verdict with a comment
- **THEN** its card shows a red badge, the score and the comment

#### Scenario: Filtering to the rows that need attention

- **WHEN** the reviewer filters to red and yellow
- **THEN** only red and yellow cards are shown
- **AND** each shows its original row number

#### Scenario: Unjudged file

- **WHEN** a user opens a results file with no verdicts
- **THEN** the review surface renders without badges, summary strip or filter

#### Scenario: Judging progress

- **WHEN** a tracked batch operation reports phase `judging`
- **THEN** the running view shows judging progress, not answering progress

### Requirement: The build wizard offers a sheet scope for spreadsheet RFPs

When the analysis path is chosen and the RFP document is a spreadsheet, the build wizard's upload step SHALL fetch the document's sheet inventory and list every sheet with its position, name and data-row
count. Each sheet SHALL have a scope control offering Answer, Context only and Exclude, defaulting to Answer.

The control SHALL state what each setting does. It SHALL prevent starting analysis when no sheet is set to
Answer, saying why at the control. The chosen scope SHALL be sent with the documents, and the triage
step SHALL show it beside the instructions the session works to.

For a PDF, DOCX or CSV RFP the sheet list SHALL NOT be shown. The instructions field SHALL remain the way
to scope those documents. Fetching the inventory SHALL render loading and error states. A failed fetch
SHALL leave analysis available without a scope, with the reason shown.

#### Scenario: Scoping a workbook

- **WHEN** a user picks an eight-tab workbook as the RFP on the analysis path
- **THEN** the upload step lists the eight tabs with row counts, each set to Answer
- **AND** after the user sets "Read Me" to Context only and "App B Sizing & BoQ" to Exclude and starts analysis, the triage step shows that scope

#### Scenario: Nothing left to answer

- **WHEN** a user sets every sheet to Context only or Exclude
- **THEN** the control reports that at least one sheet must be answered, and analysis cannot be started

#### Scenario: Non-spreadsheet RFP

- **WHEN** a user picks a PDF as the RFP on the analysis path
- **THEN** no sheet list is shown

#### Scenario: Inventory unavailable

- **WHEN** fetching the sheet inventory fails because the tika service is down
- **THEN** the upload step shows the reason, and analysis can still be started without a scope

### Requirement: Consistency findings are shown once in results review

When the result set's `judge` summary carries consistency findings, the results review surface SHALL list them once, in the summary area, and not repeat them on every card.

Each listed finding SHALL show its comment and its rows by spreadsheet row number (first answer = row 2). Each row number SHALL be a control that brings that row's card into view, clearing a rating filter that would hide it. A broad finding SHALL be marked as not applied to rows. When findings were discarded by verification, the surface SHALL say how many.

A card whose confidence the consistency pass lowered SHALL indicate that, showing the confidence from before the pass beside the current one.

A results file without these fields SHALL render as before.

#### Scenario: Findings listed once

- **WHEN** a user opens a results file with one applied finding over rows 47 and 263 and one broad finding
- **THEN** the summary area lists both findings once, the broad one marked as not applied to rows
- **AND** no card repeats the broad finding

#### Scenario: Jumping to a row

- **WHEN** the reviewer has filtered to red and activates row 263 in a finding, and row 263 is yellow
- **THEN** the filter is cleared and row 263's card is brought into view

#### Scenario: Lowered confidence

- **WHEN** a card's verdict records a confidence from before the pass of 5 and a current confidence of 3
- **THEN** the card shows that the consistency pass lowered it from 5

#### Scenario: Older results file

- **WHEN** a user opens a judged results file with no `consistency_findings`
- **THEN** the review surface renders as before

### Requirement: Base health on the Custom sources tab

Each base on the Custom sources tab SHALL show its health summary: its worst state named in
words with an icon whose shape differs per state, and a bar split into one segment per state with
sources, each as wide as its share and coloured by state (stale caution yellow, error negative red).
Hovering or focusing the bar SHALL show the count and share of each state, which SHALL also be the
bar's accessible name. A base's page SHALL show the same bar beside its source count. A base with
no sources that have a state SHALL show no summary.

#### Scenario: Base with a stale source

- **WHEN** a base has 12 fresh, 1 aging and 1 stale source
- **THEN** its row shows "Stale" with the stale icon and a bar of fresh, aging and stale segments
- **AND** hovering the bar shows "Fresh: 12 (85%)", "Aging: 1 (7%)" and "Stale: 1 (7%)"

#### Scenario: Healthy base

- **WHEN** all of a base's sources are fresh
- **THEN** its row shows "Fresh" with the fresh icon and a bar with one fresh segment

### Requirement: Source health in the base detail

Each source in the base detail SHALL show its state in words and icon, its age, and its due date
as the title. Above the list, a strip of chips SHALL choose the states to show, each chip naming
the state and its count: with none chosen every source is shown, choosing a state shows only its
sources, and each further state adds its sources. A "Show all" action SHALL clear the choice, a
state with no sources SHALL NOT be choosable, and the strip SHALL say how many sources are shown.
An empty result SHALL say so in muted text.

#### Scenario: Source health

- **WHEN** the user opens a base with a source 25 days old and a 30-day interval
- **THEN** that source shows "Aging" and "25 days old", with its due date as the title

#### Scenario: Filtering to stale sources

- **WHEN** the user chooses Stale
- **THEN** only stale sources are listed and the strip says how many of the base's sources are shown

#### Scenario: Adding a state to the filter

- **GIVEN** Stale is chosen
- **WHEN** the user also chooses Aging
- **THEN** stale and aging sources are both listed

### Requirement: "Confirm current" in the base detail

Every completed uploaded source in a writable custom base SHALL have a "Confirm current" action,
with a clock icon and a tooltip saying it restarts the review clock without changing the content,
that verifies it. A source from a web page or a repository SHALL NOT have "Confirm current": it SHALL have a
"Check" action instead, which checks that source against its origin as an operation (an unchanged
source restarts its clock). While the request runs the button SHALL be disabled with a spinner; on success the row's
state updates without reloading the page; on failure a negative notification SHALL say what
happened and the row SHALL keep its state.

#### Scenario: Verifying from the table

- **WHEN** the user clicks "Confirm current" on a stale source
- **THEN** the source shows "Fresh" and its age restarts at 0 days

#### Scenario: Read-only base

- **WHEN** the user opens a subscribed base's detail
- **THEN** no "Confirm current" action is shown

#### Scenario: Web page source

- **WHEN** the user opens a base with a stale source ingested from a URL
- **THEN** that source offers "Check", not "Confirm current"

### Requirement: Review interval setting in the base detail

The base detail of a writable custom base SHALL show its review interval and whether it is the
default or the base's own, with an action that opens a modal to set a number of days or return
to the default. Invalid values SHALL be shown as a form validation error and SHALL NOT be sent.

#### Scenario: Setting a base interval

- **WHEN** the user sets 14 days for `pricing` in the modal and saves
- **THEN** the detail shows "Review every 14 days (this base)" and the sources' states are
  recomputed

#### Scenario: Returning to the default

- **WHEN** the user chooses to use the default and saves
- **THEN** the detail shows "Review every 30 days (default)"

### Requirement: Knowledge health on the Status page

The Status page SHALL show a knowledge health card with the number of custom bases by worst
state, the number of sources in each state across all custom bases, and the number of
subscribed bases by sync state, each linking to the matching Knowledge tab. It SHALL refresh
with the rest of the Status page and SHALL show the standard connection message when the daemon
is unreachable.

#### Scenario: Card contents

- **WHEN** the user opens the Status page with 9 custom bases (one stale) and 2 subscribed bases
  (one with a failed sync)
- **THEN** the card shows 1 stale base, the source counts per state, and 1 failed subscription

### Requirement: Check and update a base from its page

The detail of a writable custom base with refreshable sources SHALL offer, at the right of the
base's title, "Check for updates", which runs a check of the base as a tracked operation and
changes no content, and "Update all", which runs a refresh of the base as a tracked operation.
When its sources include changed ones or its repository ingests have files waiting upstream, a
line under the header SHALL say how many. The "Show only" health filter bar SHALL offer "Check"
and "Update" for the sources listed under it: the whole base when no state is chosen, otherwise
the web pages and repository files shown (uploaded files skipped), and SHALL NOT offer them when
a filter shows none of those. Every one of these SHALL carry a tooltip, on hover and focus,
saying what it does, and SHALL be disabled while a check or refresh of the base runs. A base
with only uploaded files, and a read-only base, SHALL NOT offer them.

#### Scenario: Checking a base

- **WHEN** the user clicks "Check for updates" on a base with URL sources
- **THEN** a check runs as an operation and, when it ends, the sources' health is reloaded

#### Scenario: Changes found

- **WHEN** a check found 3 changed sources and 2 new files upstream
- **THEN** a line says "3 sources changed upstream and 2 new files are waiting"

#### Scenario: Updating the whole base

- **WHEN** the user clicks "Update all"
- **THEN** a refresh of the base runs as an operation and, when it ends, the sources are reloaded

#### Scenario: Updating the sources shown

- **WHEN** the filter shows only "Stale" sources and the user clicks the bar's "Update"
- **THEN** a refresh of just the stale web pages and repository files runs as one operation

#### Scenario: Uploads only

- **WHEN** the user opens a base whose sources are all uploaded files
- **THEN** neither "Check for updates" nor "Update all" is shown

### Requirement: Check every base from the list

The Custom sources list SHALL offer "Check for updates" when at least one base can be checked
(not legacy, not read-only, with sources). It SHALL start one check operation per such base,
SHALL be disabled while they run, and when the last ends SHALL show one notification naming the
bases with updates waiting (or saying everything is up to date) with any failures as details,
and reload the list. It SHALL NOT apply updates: the list offers no "Update all".

#### Scenario: Checking every base

- **WHEN** the user clicks "Check for updates" on the list and the checks find changes in `maas`
- **THEN** a notification says updates are waiting in `maas`, and the list's health shows them

### Requirement: Update available in the base detail

A source whose origin changed SHALL show "Update available" in its Health cell, with an icon
whose shape differs from the other states. Each web page and repository file SHALL offer "Check"
and "Update", with the tooltips "Check for updates" and "Check and apply updates". The
Health filter SHALL include "Update available". A source removed upstream SHALL say so in the
cell's title.

#### Scenario: Updating one source

- **WHEN** the user clicks "Update" on a source that is "Update available"
- **THEN** that source is refreshed as an operation and its row shows its new state when it ends

### Requirement: Repository ingests in the base detail

The base detail SHALL list the base's repository ingests (repository, branch, path filter,
extensions, file count, last check and files added upstream), each with "Check" and, for a
writable base, "Update" (tooltips "Check for updates" and "Check and apply updates") and "Forget",
which after a confirmation removes the repository ingest and every file ingested from it. Each
SHALL have a "Token" action, highlighted in the information colour when a token is sent for the
repository, whose tooltip names the token in use ("Token: canonical (GitHub default)") or says why
none is sent. The items of the list SHALL share one set of columns, so health and actions line up
from row to row.

#### Scenario: Forgetting a repository

- **WHEN** the user confirms Forget on a repository ingest with 19 files
- **THEN** its 19 files and the ingest are removed, and a later update does not bring them back

#### Scenario: New files upstream

- **WHEN** a check found 3 files added to a repository ingest's selection
- **THEN** its row says "3 new files upstream" and offers "Update"

#### Scenario: Token in use

- **WHEN** a repository ingest has no token chosen and the GitHub default `canonical` applies to it
- **THEN** its Token action is highlighted and its tooltip says "Token: canonical (GitHub default)"

### Requirement: Refresh summary

When a check or refresh ends, the page SHALL say what happened: the counts per outcome in a
positive notification, or a caution notification listing each failed source or ingest with its
error when any failed. A failure SHALL NOT hide the outcomes that succeeded.

#### Scenario: Partial failure

- **WHEN** a base refresh updates 2 sources and 1 source's page cannot be fetched
- **THEN** a caution notification says 2 were updated and names the failed source with its error

### Requirement: Source health warnings where bases are used

Chat, search and the answer runner SHALL warn about each selected custom base that warrants a
health warning (see `knowledge-health-warnings`):

- the base's chip SHALL show, after its name, its worst warned state (error, then update
  available, then stale) with that state's icon and the count of sources in it, in words
  ("3 stale", "1 update available", "1 error");
- the screen's one caution banner SHALL list, after any sync lines, a line per warned base
  giving its warned counts out of its sources and a link to the base on the Knowledge page,
  and SHALL be a status (`role="status"`), not an alert;
- nothing SHALL be shown for a base with only fresh and aging sources.

The warning SHALL use the base listing the screen already loads, and update when the screen
reloads it.

#### Scenario: Chat with a stale base

- **GIVEN** base `docs` has 14 sources, 2 stale and 1 update available
- **WHEN** the user selects `docs` in chat
- **THEN** its chip reads "docs" followed by "1 update available"
- **AND** the banner says "“docs”: 2 of 14 sources stale, 1 with an update available" with a link to `docs` on the Knowledge page

#### Scenario: Sync and health together

- **WHEN** a search selects subscribed `commercial`, which is syncing, and `docs`, which has a
  failed ingest
- **THEN** one banner lists `commercial`'s sync line, then `docs`'s health line

#### Scenario: Healthy selection

- **WHEN** every selected base has only fresh and aging sources
- **THEN** no chip suffix and no banner are shown
