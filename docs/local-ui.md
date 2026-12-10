# Local web UI

`ragd` can serve a local **browser UI** for chatting with your knowledge bases. The UI is a
static single-page application embedded into the `ragd` binary and served from a
**loopback-only** HTTP listener, same-origin with the REST API. A browser cannot connect to
the daemon's unix socket, so this opt-in TCP listener is what bridges the browser to the API.

Remote/HTTPS exposure is intentionally **not** part of this surface: the listener binds
`127.0.0.1` only and refuses any non-loopback address.

- [Quick start: from install to a first answer](#quick-start-from-install-to-a-first-answer)
- [Navigating the UI](#navigating-the-ui)
- [Enabling the listener](#enabling-the-listener)
- [Configuring the chat backend and API key](#configuring-the-chat-backend-and-api-key)
- [Launching with `rag ui`](#launching-with-rag-ui)
- [Trust model](#trust-model)
- [Troubleshooting](#troubleshooting)

---

## Quick start: from install to a first answer

For the full path from a fresh install to a working UI — installing the snap, configuring
backends, secrets, and enabling the loopback listener — see
**[INSTALL.md](../INSTALL.md#enable-the-browser-ui)**.

Once configured, opening the UI is just:

```bash
rag-cli.rag ui
```

In the browser, type a question and press **Enter**. The UI opens a websocket to the daemon,
which streams the model's answer back token by token. If you keep knowledge bases, select them
from the chips at the top of the page to ground answers in your documents.

> For obtaining a Bedrock API key step by step, see the [Bedrock guide](bedrock_guide.md).

---

## Navigating the UI

The UI is a multi-page application with a persistent dark navigation rail on the left. The
rail lists the app's sections — **Chat**, **Knowledge bases**, **Search**, **Answer RFPs**,
**Prompts**, and **Status** — all shipped, plus a **Documentation** link at the bottom that opens
the docs in a new tab. The active section is marked with an orange left-border indicator, and the
browser tab title tracks the section you are on. On narrow windows the rail collapses to an
icon-only strip; hover an icon for its label.

The very bottom of the rail shows the running build: the snap version and the commit it was built
from, e.g. `v0.0.9 · cd3ac8925556`. A `-dirty` suffix means the snap was built from a tree with
uncommitted changes (or new, uncommitted source files), and `dev` means ragd isn't running from
the snap. Include it when reporting a problem. It's hidden when the rail collapses; the **ragd** card
on the Status page shows the same information. For the CLI, `rag-cli.rag --version` prints the same
for its own build.

### Background operations

Long-running work the daemon performs on your behalf — ingesting documents, running an answer
batch, exporting a knowledge base — runs as an **operation**. An **operations indicator** in
the top bar (right-hand side, next to the chat connection status) makes these visible from any
page:

- The indicator appears once the session has seen at least one operation and shows a **count of
  running operations**, with a spinner while anything is in flight.
- Clicking it opens a panel listing the session's operations, newest first. Each row shows a
  status dot (running, succeeded, failed, or cancelled), the operation's description, and a
  relative timestamp (hover for the exact time). Operations that report progress render a thin
  progress bar; failed operations show their error message inline.
- While an operation is running and cancellable, the row offers a **Cancel** action. Cancelling
  asks for confirmation, then requests cooperative cancellation from the daemon
  (`DELETE /1.0/operations/{id}`); the row moves to the cancelled state once the daemon reports
  it. A cancelled operation is shown distinctly from a failed one.
- Terminal rows can be dismissed with the × to de-clutter the list. Dismissal is local — if the
  daemon still lists the operation, it reappears after a reload.

The panel is seeded from `GET /1.0/operations` on load, so **reloading the page does not lose a
running operation**. Live updates arrive over the `GET /1.0/events` websocket; if that socket is
unavailable the indicator silently falls back to polling, so it keeps working with no error
banner as long as the REST API is reachable. This mirrors the CLI, where the same operations are
driven from commands like `rag-cli.rag k ingest …`.

### Knowledge bases: ingesting sources

The **Knowledge bases** section has two tabs: **Custom sources**, the bases you build and change
here, and **Google Drive**, the bases kept in step with archives in a shared Google Drive folder
(see [Drive subscriptions](#knowledge-bases-drive-subscriptions)). Custom sources is the default; the selected tab
is in the address (`?tab=drive`), so it can be linked to and survives a reload. The arrow keys move
between the tabs. On Custom sources, **Create** makes an empty base to ingest into and
**Import** restores one from an archive exported here or with `rag-cli.rag k export` (hover or
focus either button for what it does); bases kept in Google Drive are followed from the Google
Drive tab instead. Each base's name opens it, and its row offers **Export** and **Delete**.
Opening a base shows its sources, one item each: the name on the first line,
and its type, label, when it was ingested and its ID on the second. Each repository the base was
ingested from is one item, listed first, that opens to show its files by their path in the
repository (see [checking and refreshing](#knowledge-bases-checking-and-refreshing-sources)); web
pages follow, then uploaded files at the bottom. Within each kind, sources are in name order
(a repository's files by path), whatever order they were ingested in. **Add source** ingests a
single source, with four modes:

- **Upload file** / **From URL** — a document upload or a static page crawl, with a source
  identifier (prefilled from the filename) and an optional knowledge label.
- **GitHub repo** / **Gitea repo** — browser parity with the repository job types of
  `rag-cli.rag k ingest --batch`. Give the repository (`owner/repo` for GitHub, the full URL for
  Gitea), an optional branch (defaults to the repository's default branch), an optional path
  prefix (e.g. `docs/`), and the file extensions to include — at least one is required, since a
  repository ingest only fetches matching files. **Preview files** lists what currently matches
  (count plus a sample of paths) before you commit to the ingestion; the preview is advisory and
  re-resolved at ingest time. Each matched file becomes its own source, named by its path within
  the repository.

**Token** chooses how the repository is read: **Default GitHub token** (or Gitea; the starting
choice, naming the default if one is set), **No token** (all a public repository needs), or one of
the labeled tokens stored in the daemon for that forge, shown with the host and owner it is limited
to. The default is only sent to repositories its host and owner binding allows; others are read
without a token. The UI never asks for, shows
or stores a token: add tokens from the CLI with `rag-cli.rag k token add <label> --github` (see
[usage](usage.md#knowledge-token)). A token outside its binding, or a private repository read
without a usable token, fails the preview and the ingest with a message saying which token or
setting applies. A batch manifest job's `token:` is used the same way, and the batch builder has
the same **Token** choice per repository job.

**Batch ingest** covers many sources at once, in two modes:

- **Upload manifest** — upload the same YAML manifest `rag-cli.rag k ingest --batch` accepts.
  Entries are previewed with their type before anything starts; local `file` entries are shown
  but excluded, since the daemon cannot read paths on your machine — upload those directly
  instead. **Edit in builder** loads the parsed jobs into the builder.
- **Build manifest** — compose the manifest visually: add jobs (`url`, `github-repo`,
  `gitea-repo`), fill their fields with inline validation, and preview each repository job's
  match count. **Download YAML** saves the manifest in the exact schema the CLI accepts, so a
  batch built in the browser can be re-run later with `rag-cli.rag k ingest <kb> --batch`;
  **Start batch** runs the jobs now as a single tracked operation.

Re-running a batch is safe by default: sources already ingested are skipped unless **Force
re-ingest** is set, which replaces them (the same semantics as the CLI).

**Source metadata.** The **ⓘ** button at the start of a source (its tooltip says **Metadata**) opens its stored record in three parts, followed
by the raw JSON (the same record `rag-cli.rag k metadata <kb> <id>` prints):

- **Source** — what extraction found: source ID, title, file name, content type, language,
  label, status, chunk count and content length.
- **Origin** — where the content came from. An uploaded file shows its file name; a web page shows
  its URL as a link; a repository file shows the repository, the path in it, its blob hash at
  ingest time, and the repository ingest (branch, path filter and extensions) it belongs to.
- **Freshness and review** — **First ingested**, **Last checked** (the last ingest) and **Last
  changed** (the last ingest that changed the content), each as a date with how long ago it was;
  **Last verified** (**Never** until someone verifies it) and **Review interval** (**Default**
  until set); and the description, when there is one. Re-ingesting a source keeps its first
  ingest time and its review fields.

### Knowledge bases: source health

Every source in a custom base has a **health** state, shown as a small rounded tag (not a button:
it does nothing when clicked) whose icon and word both carry it (colour is only a third cue):

| State | Icon | When |
|---|---|---|
| **Fresh** | tick circle | Up to 75% of the base's review interval old |
| **Aging** | clock | In the last quarter of the interval: review it soon |
| **Stale** | warning triangle | Older than the interval |
| **Update available** | arrow into a tray | Its last check found the page or repository file changed, or the file gone upstream ([check and refresh](#knowledge-bases-checking-and-refreshing-sources)) |
| **Error** | cross octagon | Its last ingest failed |

A source's age runs from the later of when its content last changed and when it was last marked
as still right. With the default 30 days, a source is fresh up to 22 days old, aging from 23 to
30 and stale from 31. A source still being ingested has no state.

- **On the Custom sources tab**, the **Health** column shows each base's worst state and a bar
  split by how many of its sources are in each state: green fresh, grey aging, yellow stale, blue
  update available and red error. Hover or focus the bar for the count and share of each state
  ("Fresh: 12 (85%)"). A base's page shows the same bar, larger, beside its source count.
- **On a base's page**, each source shows its state and age; hover them for when the source is
  (or was) due for review. A repository shows the most urgent state among its files and how many
  are in it ("Error, 5 of 5 files"). The **Show only** chips above the list filter the sources by
  state, each with its count. With none chosen every source is shown and repositories are closed;
  choosing a state shows only its sources, opening the repositories that have some and leaving
  out the others, and choosing more adds theirs (**Fresh** then **Aging** shows both). **Show
  all** clears the choice, and a state with no sources cannot be chosen.
- **Confirm current** (clock icon) beside an uploaded file records that you checked it and it is still accurate.
  Its clock restarts and it shows **Fresh**; only the time is recorded, not who checked
  (`rag-cli.rag k verify <kb> <id>`). If the content is out of date, re-ingest it instead: changed
  content also restarts the clock. A failed source has no **Confirm current**; re-ingest it.
- **Check**, in place of **Confirm current** for a web page or repository file, compares that source
  with its origin (see [checking and refreshing](#knowledge-bases-checking-and-refreshing-sources)).
  If it is unchanged its clock restarts; these sources cannot be marked as checked by hand.
- **Review every N days**, under the default label, is the base's interval: **(default)** is the
  `knowledge.review.days` setting (30 days, changed on the [Status](#status) page or with
  `sudo rag-cli.rag set knowledge.review.days=<days>`), and **(this base)** is the base's own.
  **Edit** sets a number of days (1 to 3650) for this base, or returns it to the default
  (`rag-cli.rag k review-interval <kb> [<days>|--clear]`).

Bases on the [Google Drive](#knowledge-bases-drive-subscriptions) tab have no source health: the
team that publishes them keeps them fresh, and their sync state is shown instead. Read-only bases
offer no **Confirm current** or **Edit**.

**Where bases are used.** Chat, Search and Answer RFPs warn about a selected base with sources
that are stale, have an update available or failed to ingest; aging and fresh sources never warn.
The base's chip names its worst such state with that state's icon and a count (**3 stale**,
**1 update available**, **1 error**), and the screen's caution banner gives a line per base
("“docs”: 2 of 14 sources stale, 1 with an update available") with a **Review** link to the base's
page, where you fix them. The warning never blocks a question or a search. The screens update
when an ingest, check, refresh or import finishes, in this browser, another one, or through the
CLI; **Confirm current** shows on the next visit. The CLI prints the same warnings
(see [usage](usage.md#warnings-where-bases-are-used)).

### Knowledge bases: checking and refreshing sources

Sources ingested from a web page or a repository can be compared with their origin and updated
from it. Uploaded files cannot: they have no origin to read again.

Keeping them up to date is two steps: a check finds what changed, and you then choose to apply
it. Every button below explains what it does in a tooltip (hover or focus it).

- **Check for updates**, at the top right of a base's page, compares every web page and
  repository ingest of the base with its origin. Nothing is re-ingested: a changed source shows
  **Update available**, a file deleted upstream says so when you hover its state, and an
  unchanged source restarts its review clock. CLI: `rag-cli.rag k check <kb>`.
- **Update all**, beside it, checks the whole base and applies what changed in one step: it
  re-ingests the changed pages and files, adds the new files and removes the ones gone upstream.
  Unchanged sources are not re-embedded, and uploaded files are left as they are. CLI:
  `rag-cli.rag k refresh <kb>`. When the last checks found something, a line under the base's
  header says what ("3 sources changed upstream and 2 new files are waiting"). A source that cannot be fetched
  keeps its content, but is counted as **Error** until a check or update reads it again; it says
  **Last check failed** (hover it for the error) and offers **Check** to try again.
- The **Show only** bar above the sources has its own **Check** and **Update** for the sources
  listed under it: the whole base when no state is chosen, or just the web pages and repository
  files shown when one is (say, only **Stale**). Uploaded files among them are skipped.
- Each web page and repository file offers **Check** (tooltip: "Check for updates") and **Update**
  ("Check and apply updates") for that source alone.
- **Check for updates** on the **Custom sources** list checks every base at once (one check per
  base) and then says which bases have updates waiting; nothing is re-ingested there. Open a
  base to update it.
- `ragd` also checks on its own, every 24 hours by default (`knowledge.check.hours`; `0` turns it
  off): a base's page says **Checked automatically every 24 hours** (or **Automatic checks are
  off**) under its review interval. An automatic check shows as a running check of the base and
  disables its buttons until it ends; it never updates anything, so changed sources wait for
  **Update all** or **Update**.
- **A repository** item shows its branch, path and extensions, how many files it holds and its
  last check, including how many new files are waiting upstream; click its name to show or hide
  its files. **Check** and **Update** do the same for that repository alone (`rag-cli.rag k
  refresh <kb> --group <id>`; the ID is on its second line). **Forget** removes the repository
  and every file ingested from it, after a confirmation, so checks and updates no longer read it
  (`rag-cli.rag k forget <kb> --group <id>`); forgetting one of its files would only bring it
  back at the next update. A failed check shows **Error** on the item and its full message under it: for a private
  repository, choose a token with **Token**, then **Check** again.
- **Token** is highlighted in blue when a token is sent for the repository, and its tooltip names it
  ("Token: canonical (GitHub default)") or says why none is sent. It opens a dialog that changes
  the repository's choice (the forge's default, a label or no token) without re-ingesting it
  (`rag-cli.rag k token assign <kb> <id> <label>`), and can make the chosen token the default
  for its forge (`rag-cli.rag k token default <label>`).

Checks and refreshes run as background operations, one at a time per base; the buttons are
disabled while one runs. When it ends, a notification says what happened ("Refreshed docs: 2
updated, 1 added, 5 unchanged"), and lists each source that failed with its error. Read-only
(Google Drive) bases and bases holding only uploaded files offer neither action.

### Knowledge bases: legacy and read-only bases

Two kinds of base are marked with a badge next to their name in the list and on their page. The
badge carries the state in words and by its icon, not by colour alone:

- **Legacy (v0)** (archive-box icon) — the base was created before v1 knowledge storage. It can no
  longer be searched, changed or exported, so its only action is **Delete**: its name is not a
  link, and the list shows a banner counting the legacy bases with the CLI equivalent,
  `rag-cli.rag k delete <name>`. Delete asks you to type the name, then removes the base and its
  old source records. Re-create the base and ingest its sources again, or import a current archive
  of it (see the upgrade steps in [INSTALL.md](../INSTALL.md#upgrading-to-v1-knowledge-storage)).
  Chat and Answer RFPs do not offer legacy bases.
- **Read-only** (padlock icon) — the base is maintained elsewhere and replaced as a whole. It can be
  opened, searched, used in chat and exported, and its sources' metadata can be viewed, but
  **Delete**, **Add source**, **Batch ingest**, **Forget** and editing its label are not
  offered. Its page says why.

### Knowledge bases: Drive subscriptions

The **Google Drive** tab lists subscriptions: knowledge bases kept in step with an archive that a
maintainer publishes in a shared Google Drive folder, the browser side of
`rag-cli.rag k subscription`. A subscription follows an archive *name* in a folder; when a newer
archive with that name is uploaded, syncing replaces the base with it. The latest upload wins.

- **Connecting.** The tab uses the daemon's Google Drive connection, the same one as `rag-cli.rag k import --url`.
  If it is not connected, the tab offers **Connect Google Drive** first; if `gdrive.client.id` and
  `gdrive.client.secret` are not set, it says so.
- **Subscribing.** **Subscribe to archives** asks for a Drive folder URL, lists its archives (each
  name once, its newest upload) and lets you pick one or more. Each picked archive gets a base name,
  prefilled from the archive name without `-export.tar.gz`; an archive you already follow says
  under which name. Each subscription's first sync runs as a background operation. If a name is
  already used by a base or another subscription, that archive stays in the dialog with the error
  and an editable name, while the others go ahead.
- **The table** groups subscriptions by Drive folder: each group starts with a row naming the
  folder, how many bases come from it, and **Open in Google Drive**. Each base's row shows its
  archive, its state as a tag (**Synced**, **Syncing**, **Sync failed** with the error), the
  **Version in use** (when the archive the base holds was published to Drive, and when it was
  synced here), and the last check. The
  folder's name is recorded when you subscribe and refreshed by each check; until then (for
  example, for a subscription made before this was recorded) the group shows the start of the
  folder's ID.
- **Checking.** The tab checks every subscription for a newer archive when it opens, and again on
  **Check for updates**; nothing is downloaded and nothing runs on a timer. A subscription that
  could not be checked shows why.
- **Syncing.** **Sync** appears when an update is available or the last sync failed. It runs as a
  background operation; until it finishes, the base keeps serving its previous content, and it
  keeps it if the sync fails.
- **Unsubscribing.** **Unsubscribe** asks you to type the base's name, then removes the
  subscription and deletes the base. It is not offered while the base syncs.

Subscribed bases are listed on the Google Drive tab only, not on Custom sources. A subscribed base's page shows it
as read-only, with its last sync and a link to the Google Drive tab, and offers search, chat and export
but no changes.

**Publishing.** A custom base with sources offers **Publish to Drive** beside **Export**. The
dialog asks for the Drive folder link (checked before anything starts, and remembered for that
base in this browser) and uploads the base there as `<base>-export.tar.gz`, the name
subscriptions follow. Publishing needs its own Google permission, separate from the read-only
connection above: until it is given, the dialog offers **Connect for publishing**, which opens
Google's consent in a new tab and updates once you approve. A base with stale, update-available or
failed sources shows a caution first; you can still publish. While it runs the button shows the
export, then the upload's progress; at the end a notification names the file, with a link to it in
Drive, and how many of your older uploads went to the Drive trash (your previous upload is kept as
a fallback). The CLI equivalent is `rag-cli.rag k publish <base> --folder <url>`.

**While a base syncs, or after a sync failed.** Chat, Search and Answer RFPs mark a subscribed
base's chip **syncing** or **sync failed**, in words and with an icon. When such a base is
selected, a caution banner names it and says which version answers or results still come from,
the one synced on its last sync date; for a failed sync it links to the Google Drive tab. The
same banner also lists custom bases whose sources need attention
(see [source health](#knowledge-bases-source-health)), after the syncing ones. The screens
update when a sync starts or ends, whether it was started in this browser, another one, or with
the CLI.

**Choosing sources.** Chat and Search pick their sources in labelled rows: **Custom sources** (the
bases built here), **Google Drive** (subscribed bases, shown when there are any) and **kapa.ai**.
The **Sources** button above them collapses the rows once you have chosen; a one-line summary
beside it counts what is selected in each pool, and the bar says in words whether the knowledge store is
connected and whether kapa.ai is **active** or **not queried**. In Search the sources sit above
the search box, as in Chat. The
browser remembers whether the rows are collapsed. Answer RFPs' build wizard uses the same rows.

### Search

**Search** runs the same retrieval as `rag-cli.rag k search`: hybrid semantic + lexical search
with reranking, over the knowledge bases you toggle on, with no LLM involved. **Results** sets
the maximum number of results in total across the selected bases. The query, bases, and count
are kept in the URL, so a search can be shared or reloaded.

Only results that **match** the query are listed. A result matches when its relevance score
is above 0, meaning the reranker judges it relevant. Search always returns the chunks nearest
to the query, even for a term your bases don't contain, so the others are kept apart as
**similar results**: a line under the matches says how many there are, and **Show similar
results** reveals them, marked "Not matching". They're hidden again on every new search. When
nothing matches, the page says so instead of listing unrelated chunks. The split is the same
one the CLI makes for the same query.

### Prompts

The **Prompts** page is the browser equivalent of `rag-cli.rag prompt init`. It shows the three
templates that drive generation — the **chat system prompt**, the **answer system prompt** (batch
answering), and the **source rules** (the grounding block appended to a batch manifest's custom
prompt) — each as a card marked **Default** or **Customized**.

- **Edit** expands a card into a monospace editor pre-filled with the prompt in effect. While
  editing, *View default prompt* shows the built-in default read-only, so you can compare against
  it (or copy from it) without leaving the editor. **Save** stays disabled until you actually
  change something.
- **Reset to default** appears only on a customized prompt and asks for confirmation before
  replacing your text with the built-in default.
- Only one card is open at a time, and unsaved edits are protected: switching cards, navigating
  away, or reloading the page asks before discarding them. A failed save keeps your text.

The chat and answer prompts support **named variants** with version history — keep one prompt per
task (answering RFPs, a presales-call assistant) and mark one active per slot. Each card offers a
radio list to pick the active variant, a per-variant editor and history (with restore), and a
**New variant** action; see the `prompt` CLI commands for the equivalent.

When the chat prompt has variants, the **Chat** page shows a **System prompt** dropdown above the
composer: pick the built-in default or any variant for the session before you send the first
message. The choice is fixed once the session starts (the daemon snapshots the prompt at start),
so the dropdown locks while connected and applies to the next fresh chat; leaving it on the active
variant matches what the daemon would use anyway.

Prompts are held by the **daemon**, so what you save here is exactly what `rag-cli.rag chat`,
`answer batch`, and the REST API use. The daemon resolves prompts when a chat session or batch run
*starts*, which is why the confirmation reads "New chats and batch runs will use it" — work
already in flight keeps the prompts it began with.

### Status

The **Status** page (pinned to the bottom of the rail) is the browser equivalent of
`rag-cli.rag status` and `rag-cli.rag get`/`set`. It has three zones.

**Services** shows one card per service — OpenSearch, the inference server, Tika, and the ragd
daemon — each with its state (**Running**, **Unreachable**, or **Not configured** — the word is
always shown, never colour alone), its endpoint, and its own details:

- **OpenSearch** lists the configured embedding and rerank **model IDs** (copyable, as `knowledge
  init` prints them) *and* the models OpenSearch actually has **deployed**. If a configured model
  is not deployed, the card says so — that combination breaks retrieval, and without this you would
  not find out until a search failed. Fix it with `rag-cli.rag knowledge init`.
- **Inference** shows the LLM it serves, **Tika** its version, and **ragd** its snap version, the
  commit it was built from, its API version, and its listeners.

The daemon probes the services when you ask, not on a timer: the page checks on load and on
**Refresh**, and shows when it last checked. An unreachable service degrades on its own card,
with the CLI command to try next — it never takes the page down.

**Knowledge health** counts the custom bases by their worst [source health](#knowledge-bases-source-health)
state, their sources in each state, and the Google Drive subscriptions by sync state. Each count
links to the Knowledge tab where it can be dealt with. It is read with the services, on load and
on **Refresh**.

**Configuration** lists the effective configuration. Each key shows its value and a **layer** chip:
`package` (shipped with the snap) or `user` (your override). Filter the keys with the search box,
edit a value in place with the pencil, and **Revert** a `user` value back to the packaged one
(the confirmation shows both values). Saving writes the **user** layer, exactly as
`sudo rag-cli.rag set <key>=<value>` does, and the same rules apply: you can override existing
keys but not invent new ones. Changing a key that feeds a service connection prompts you to
re-check Status above.

Secret values are never shown. The service credentials are environment variables, not
configuration, and the one config key that *is* a secret (`gdrive.client.secret`) is redacted by
the daemon — it renders as `••••` and can be written but never read back.

### kapa.ai sources

When kapa.ai is configured on the daemon (`kapa.project.id` plus `KAPA_API_KEY`, see
[below](#configuring-the-chat-backend-and-api-key)), the **Chat** screen, the **Search** page and
**Run a manifest** each show a **kapa.ai** row of chips under the knowledge-base rows.

- **Chat:** chips can be toggled mid-conversation and apply from the next question, like
  `/use-kapa`. A new chat starts with none selected. Saved chats remember the selection, and resuming
  restores it.
- **Search:** selected groups are searched as well. kapa.ai results follow the local ones with a
  `kapa.ai` chip, and the selection is kept in the page URL (`g=`) so a shared link reproduces the
  search.
- **Run a manifest:** the manifest's `kapa_source_groups` are preselected and can be changed before
  the run.

Without kapa.ai configured, the row explains what to set instead. If kapa.ai is selected but cannot
be used, or a request fails, a caution notice says so and the answer or results use local knowledge
only.

### Answer RFPs

The **Answer RFPs** section is browser parity with the CLI's `answer batch` (and `answer batch
--build`). Its landing page offers three flows:

- **Run a manifest** — upload a YAML batch manifest (the same format `rag-cli.rag answer batch
  <manifest.yaml>` accepts). The manifest is parsed and previewed in the browser (name, target
  knowledge bases, and the numbered question list) before anything runs; an invalid manifest
  shows a validation error and is never sent to the daemon. When the manifest carries a `domains:`
  block (see [Domain routing](usage.md#domain-routing)), the preview adds a **Domain routing**
  summary: each entry's pattern, its context, and how many questions it would apply to — including
  entries that reach nothing, shown with a count of zero, since a pattern that matches no question
  is usually the mistake worth catching before a run. Each question in the list is annotated with
  the pattern it resolves to, or *no domain* where the table reaches it for nothing. The summary is
  advisory: it is computed in the browser to let you check the table before spending a run, while
  the domain recorded on each answer is what actually applied. Set a temperature (default `0.1`) and
  **Run batch**: the run is a tracked operation, so its progress (answered *N* of *M*) shows in
  the section and in the top-bar operations indicator, and it can be cancelled there. When it
  finishes, the results open in the review surface. A run survives navigation — leave the page and
  come back and the running view is restored.
- **Build from a document** — a wizard: **(1)** upload an RFP/RFI document (PDF, DOCX, XLSX, or
  CSV), optionally letting the model refine the extracted questions; the daemon reads it
  (`POST /1.0/answer/build`) as a tracked operation. **(1a — spreadsheets/CSV only)** because the
  question column can't be reliably guessed, a **column-selection step** appears: pick the sheet
  (when there's more than one) and the column holding the questions — each shown with sample cell
  values and the best guess preselected — plus a minimum cell length (default 20; lower it if
  short questions are missed). Continuing extracts that column
  (`POST /1.0/answer/build/extract`); a wrong choice is recoverable by going back and picking
  again, with no batch run wasted. PDF/DOCX skip this step. **(2)** review the extracted questions
  — deselect, edit inline, or add your own, with a running selected-of-total count. **(3)** choose
  knowledge bases, a temperature, and a manifest name, then either **Download manifest** (writes
  YAML the CLI accepts, without running) or **Run batch** (runs it and opens the review surface).
  A downloaded manifest carries the same commented-out `domains:` block `answer batch --build`
  writes, so routing can be added by uncommenting and filling it in; until then the manifest runs
  with no routing.
  The wizard warns you before you navigate away with an unsaved manifest; cancelling while the
  document is being read or a column extracted just returns you to the previous step.

  On the **analysis** path (see [Analysis](usage.md#instructions)), choosing a workbook (`.xlsx`) as
  the RFP lists its tabs, with each tab's position and row count, under **Tabs to analyse**. Set each
  tab to **Answer** (questions are taken from it, the default), **Context only** (sent as background,
  such as a read-me or a sizing appendix, with no questions taken from it) or **Exclude** (not sent).
  Listing the tabs makes no model call. Analysis cannot start with no tab set to Answer. The triage
  step shows the tab scope beside your instructions, and a downloaded manifest records it in its
  header, as `--sheets`/`--context-sheets` do on the CLI. If the tabs cannot be listed, for example
  because Tika is down, the reason is shown and analysis still runs over every tab.
- **Review results** — open a previously exported results JSON to review the answers without
  re-running anything.

The review surface renders each question with its answer; failed or empty answers are flagged
rather than shown blank, and **Export JSON** downloads the results in the same format the CLI
writes. A question that was routed through a `domains` entry shows **Domain** with that entry's
pattern above its answer — this is the authoritative record of what applied, taken from the run
itself rather than recomputed. Nothing is shown for a question that matched no entry, or for a
results file written before domain routing existed. (Per-question source provenance is not shown
yet — the batch API does not return it.)

When the run was [judged](usage.md#judging-the-answers), each card shows the verdict between the
question and the answer: a badge naming the rating in words and by icon shape (**Green · paste as
is**, **Yellow · check or edit**, **Red · fix or answer**, or **Not judged** with the reason), the
confidence score, the spreadsheet row (the first answer is row 2), and the judge's comment saying
what to check or correct. Above the cards, a summary strip counts each rating; each count is a toggle
that shows or hides that rating's cards, so you can work through red and yellow only. Cards keep their
numbers and rows while filtered. While a judged run is finishing, the running view shows **Judging
answers** with its own progress, and says up front when the daemon cannot judge and why. A results
file with no verdicts renders as before, and **Export JSON** keeps the verdicts and the summary.

Below the strip, **Consistency across answers** lists each cross-answer finding once: the rows it
names, each a link to that card (clearing a rating filter that would hide it), and what conflicts.
A finding too wide to be a contradiction is marked **Not applied to rows** and changes no card.
A card whose score the check lowered shows it, for example *Confidence 3/5 (lowered from 5 by the
consistency check)*.

---

## Enabling the listener

The loopback listener is opt-in and **off by default** (the unix socket remains the only
default surface). Enable it and restart the daemon:

```bash
# Turn on the loopback listener (serves the API and the UI on 127.0.0.1)
sudo rag-cli.rag set api.loopback.enabled=true

# Restart ragd so it opens the listener
sudo snap restart rag-cli.ragd
```

Two config keys control the listener:

| Key                    | Default        | Meaning                                                                 |
| ---------------------- | -------------- | ----------------------------------------------------------------------- |
| `api.loopback.enabled` | `false`        | Whether `ragd` opens the loopback listener and serves the UI.           |
| `api.loopback.address` | `127.0.0.1:0`  | Loopback bind address. `:0` picks an OS-assigned port. **Must be loopback** — a non-loopback address is refused at startup. |

The resolved URL (with the OS-assigned port) is written to the daemon log and reported by
`GET /1.0` under `config.loopback`:

```bash
sudo snap logs rag-cli.ragd | grep 'serving loopback API'
# serving loopback API on 127.0.0.1:43210
```

The UI is then reachable at `http://127.0.0.1:43210/ui/` on that resolved port. Prefer
`rag-cli.rag ui`, which discovers the port and token for you.

---

## Configuring the chat backend and API key

The UI talks to the daemon, and the **daemon** — not your shell — makes the call to the
inference backend. Backend secrets are passed to `ragd` through environment variables
(`OPENSEARCH_USERNAME`, `OPENSEARCH_PASSWORD`, `CHAT_API_KEY`, and `KAPA_API_KEY` if you use
kapa.ai), never through config.

This matters for the chat API key. When you run `rag-cli.rag chat` interactively, the CLI
inherits `CHAT_API_KEY` from your shell, so a plain `export CHAT_API_KEY=…` is enough. But
the UI is served by the **`ragd` systemd service**, which has its own environment and does
**not** see your shell exports. Without the key, the daemon calls the backend with no
`Authorization` header and the backend replies `401 Unauthorized` (e.g. Bedrock:
`"Authorization header is missing"`).

Give the daemon its secrets — the chat key, and your real OpenSearch credentials if your
cluster doesn't use the `admin`/`admin` default — with a **root-only systemd drop-in** (the
snap's auto-generated unit is regenerated on every restart and must not be edited directly).
The same recipe is in [the REST API guide](rest-api.md):

```bash
sudo mkdir -p /etc/systemd/system/snap.rag-cli.ragd.service.d
printf '[Service]\nEnvironment=CHAT_API_KEY=%s\nEnvironment=OPENSEARCH_USERNAME=%s\nEnvironment=OPENSEARCH_PASSWORD=%s\nEnvironment=KAPA_API_KEY=%s\n' \
  "$YOUR_CHAT_KEY" "$YOUR_OPENSEARCH_USER" "$YOUR_OPENSEARCH_PASSWORD" "$YOUR_KAPA_KEY" | \
  sudo tee /etc/systemd/system/snap.rag-cli.ragd.service.d/10-secrets.conf >/dev/null
sudo chmod 600 /etc/systemd/system/snap.rag-cli.ragd.service.d/10-secrets.conf
sudo systemctl daemon-reload
sudo snap restart rag-cli.ragd
```

The drop-in is `root:root 0600`, so the secrets are never world-readable and never pass
through the `snapctl` config store or the `GET /1.0` config summary.

Confirm the running daemon actually has them (checks the live process, not just the unit):

```bash
sudo tr '\0' '\n' < /proc/$(pgrep -x ragd)/environ | grep -E 'CHAT_API_KEY|OPENSEARCH_USERNAME|OPENSEARCH_PASSWORD|KAPA_API_KEY'
```

`ragd` reads these once at startup, so restart it (`sudo snap restart rag-cli.ragd`) after changing
the drop-in or a config key such as `kapa.project.id`. With kapa.ai configured, the *Run a
manifest* screen lists your kapa.ai source groups by name; without it, the screen shows what to set.
The kapa.ai API key is no longer a config key: `kapa.api.key` is ignored and removed on refresh.

The drop-in directory survives `snap restart` and `snap install --dangerous` of the same
build. A full `snap remove` clears it, so re-apply the drop-in after a clean reinstall.

> **Note:** the snap deliberately declares no `environment:` values for `CHAT_API_KEY`,
> `OPENSEARCH_USERNAME`, or `OPENSEARCH_PASSWORD` in its own metadata. Hardcoding any of them
> (even as an empty string) would make snapd apply that value over whatever the systemd unit
> provides, so the drop-in could never take effect — this is what lets a non-default OpenSearch
> username/password work the same way as the chat key.

---

## Launching with `rag ui`

The simplest way in is the `rag ui` command. It contacts the daemon over the trusted unix
socket, discovers the loopback URL and token, and opens your browser with the token applied:

```bash
rag-cli.rag ui

# Print the URL instead of opening a browser (e.g. on a headless host)
rag-cli.rag ui --no-browser
```

When the listener is disabled, `rag ui` explains how to enable it (via
`api.loopback.enabled`) rather than failing silently. You must be a member of the API access
group (default `rag`) to reach the daemon over the unix socket and launch the UI.

---

## Trust model

The unix socket authenticates peers by their kernel credentials (`SO_PEERCRED`). Those
credentials do not exist for TCP connections, so the loopback listener authenticates with a
**localhost bearer token** instead:

- On first enable, the daemon generates a high-entropy token and stores it **owner-only
  (`0600`)** under `$SNAP_COMMON` (`ragd/ui.token`). Under strict confinement the daemon
  cannot chown the file to the API access group, so it does **not** try to; clients obtain the
  token value over the **peercred-gated `GET /1.0`** instead of reading the file. Any user who
  can reach the unix socket (root or a member of the API access group, default `rag`) can
  therefore retrieve it — the same trust boundary as the socket. The token is reused across
  restarts.
- Requests to `/1.0/...` over the loopback listener must present the token (as a
  `Bearer` header or the `rag_ui_token` cookie). Requests without a valid token are rejected.
- **Static UI assets under `/ui/` load without the token** so the page shell can render;
  only the `/1.0/...` API is gated.
- `rag ui` performs the handoff by opening `/ui/login?token=…`, which sets an `HttpOnly`
  cookie scoped to the loopback origin and redirects into the app. The token therefore never
  enters the page's JavaScript or the address-bar history, and same-origin API calls and the
  chat websocket carry it automatically.
- The token is **per-installation** and is **never** baked into the embedded UI assets.

> **⚠️ A loopback port is reachable by any local user.** As with the unix socket, treat
> membership in the API access group — and possession of the token — as equivalent to full
> access over the RAG stack. The token is the local trust boundary, and the seam where TLS
> client certs / OIDC attach if the surface is ever exposed remotely (a separate, deferred
> decision).

---

## Troubleshooting

**`unknown command "ui"` from `rag-cli.rag ui`.** The installed snap predates the UI command.
Confirm the version with `snap list rag-cli` and reinstall the latest build, naming the file
explicitly (e.g. `sudo snap install --dangerous ./rag-cli_<version>_amd64.snap`, using the exact
filename from `ls rag-cli_*.snap`) — a `rag-cli_*.snap` glob can match an older snap left in the
directory.

**The old UI URL no longer loads after a restart.** Expected. With the default
`api.loopback.address=127.0.0.1:0` the OS assigns a fresh port on every start, so a bookmarked
link goes stale. Always reopen with `rag-cli.rag ui` rather than reusing a previous URL.

**`401 Unauthorized` / `"Authorization header is missing"` when sending a message.** The
daemon has no chat API key. See
[Configuring the chat backend and API key](#configuring-the-chat-backend-and-api-key) — set it
via the systemd drop-in, not a shell `export`.

**`chat operation did not return a websocket URL/secret`.** The UI bundle is older than the
daemon. Rebuild the snap so the embedded UI matches (`make ui` then `snapcraft`), reinstall,
restart the daemon, and hard-reload the browser (Ctrl+Shift+R) to bypass the cached bundle.

**A knowledge base fails to load, or search/ingest errors with `opensearch not available`, even
though the CLI works fine against the same cluster.** The daemon doesn't have your OpenSearch
credentials. Give it `OPENSEARCH_USERNAME`/`OPENSEARCH_PASSWORD` the same way as `CHAT_API_KEY` —
see [Configuring the chat backend and API key](#configuring-the-chat-backend-and-api-key).