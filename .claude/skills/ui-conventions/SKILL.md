---
name: ui-conventions
description: Canonical web theme and code conventions for this repo's browser UI. Use when creating or modifying anything under ui/ — React components, Next.js pages/routes, globals.scss, Vanilla Framework markup, dark mode, or the ui/lib/api client — or when reviewing UI changes.
---

# UI conventions (Canonical Vanilla theme)

The UI in `ui/` is a Next.js App Router SPA, statically exported and embedded into the `ragd` daemon (`go:embed` via `internal/webui/`), served same-origin with the REST API under `/ui/`. It uses **Vanilla Framework 4** as plain CSS classes — there is **no component library** (no `@canonical/react-components`); Vanilla markup is hand-written in JSX. Do not add UI dependencies.

## Sources of truth, in precedence order

1. **Existing `ui/` code** — imitate what ships (`ui/app/globals.scss`, `ui/components/*.tsx`, `ui/lib/api/*`).
2. **Installed Vanilla Framework** — before using any `p-*`/`u-*` class not already present in `ui/`, verify it exists: `grep -r "<class-name>" ui/node_modules/vanilla-framework/scss/`.
3. **`../web-code-standards`** (sibling repo) — Canonical code standards. **Caveat:** it governs the design-system component library (`.ds` CSS namespace, token architecture); it is *not* a Vanilla usage guide and never mentions `p-*` classes. Apply only its portable rules: React component structure/props and className construction (`docs/react.md`), semantic-not-presentational class names and attribute-based states (`docs/css.md`), TypeScript rules (`docs/code.md`), ARIA/keyboard/focus (`docs/webcomponents.md`). Never apply its `.ds` namespace rules here.

## Theme & color

- Dark mode = Vanilla's `is-dark` class on `<html>`, toggled by `ui/lib/useDarkMode.ts` (persisted in `localStorage["darkMode"]`). Every screen must be verified in **both** themes.
- Any color that responds to theme comes from a Vanilla custom property (`--vf-*`): surfaces `--vf-color-background-alt`, borders `--vf-color-border-{default,positive,negative,caution}`, text `--vf-color-text-muted`, info/caution backgrounds `--vf-color-background-{information,caution}-default`. **Never hardcode hex** in component styles.
- Sole exceptions, already defined as SCSS vars in `globals.scss`: the dark sidebar rail's `$sidebar-bg: #262626` and `$sidebar-accent: #e95420` (Ubuntu orange). The orange is brand accent for the rail/logo/active-nav only — content-area semantics use positive/negative/caution tokens.
- Spacing/typography: `rem`, lean on Vanilla defaults. Uppercase micro-labels: `0.75–0.875rem`, `text-transform: uppercase; letter-spacing: 0.05em`, muted.

## Layout shell

Flex row `.app-shell` = dark `<Sidebar>` rail (15rem, sticky) + `.app-content` column = `<Header>` (`.app-topbar`, section title + status slot) + `<main className="app-main">`. Content capped at `64rem`, centered. At `max-width: 620px` the rail collapses to a 3.5rem icon rail. New screens plug into this shell — no alternative shells, full-bleed layouts, or second sidebars. Wide tables scroll inside their own `overflow-x: auto` wrapper; the page never scrolls horizontally.

## CSS conventions

- Custom classes: feature-prefixed BEM — `.kb-list`, `.kb-list__row`, `.kb-list__row--selected`; app-level pieces `.app-*`. States use Vanilla's `is-*` (`.is-active`, `.is-error`) and native attributes where they exist (`[disabled]`, `[aria-current="page"]`).
- Names are semantic, not presentational (`.source-row--failed`, never `--red`).
- All custom styles go in `ui/app/globals.scss`, grouped per feature under a `// --- feature ---` comment. No CSS modules, no styled-components, no inline styles except truly dynamic values (e.g. progress width).

## React conventions

- Components: `ui/components/` (shared primitives in `ui/components/common/`), `"use client"`, PascalCase default export, typed `Props` interface, `@/` import alias.
- Reuse before creating: check `ui/components/common/` for existing primitives (empty state, confirm modal, spinner, operations tracking) before writing new ones.
- className with variants: build from an array ordered base → modifiers → consumer `className`, then `.filter(Boolean).join(" ")` — no template-literal soup.
- State: local `useState`/`useRef`/`useCallback`; `useRef` for values read inside async callbacks (see `connRef`/`awaitingDone` in `ChatScreen.tsx`). No Redux/Zustand; React Context only for genuinely app-global concerns.
- Static-export constraints (`next.config.js`: `output: 'export'`, `basePath: '/ui'`, `trailingSlash: true`): pages are `ui/app/<route>/page.tsx`, links are `/route/` via `next/link`; no server components, server actions, route handlers, `next/image` loader, or dynamic path segments (use query params + `useSearchParams()` for detail views).
- Icons: inline line-SVG via the `NavIcon` pattern in `Sidebar.tsx` (`stroke="currentColor"`, 20×20, `viewBox 0 0 24 24`, `aria-hidden`). Extend the `IconName` union; never add an icon library.

## API client conventions (`ui/lib/api/`)

- All requests go through `envelope.ts` (`getSync`/`postSync`/`postAsync`, LXD-style sync/async/error envelope); add sibling verbs following the same `request()` pattern when needed. Never `fetch` directly from a component.
- Paths are runtime-relative via `apiUrl()`; never bake a host/port. Auth is the loopback cookie + `authHeaders()` fallback — call `captureTokenFromUrl()` once on mount before any API call.
- `ApiError.code === 0` = daemon unreachable → show the standard connection message ("Cannot reach the RAG daemon. Check that the service is running (`snap services rag-cli`)."), not the raw error.
- One feature module per resource exporting typed interfaces mirroring daemon views + thin verb functions; normalize `null` arrays to `[]`.
- Long-running work is a daemon **operation**: `postAsync`, then track it through the shared operations mechanism if one exists in `ui/components/common/` — don't hand-roll polling loops inside screens.

## Sanctioned component vocabulary

| Job | Pattern |
|---|---|
| Primary action | `p-button--positive` (max one per view) |
| Secondary / quiet | `p-button` / `p-button--base` |
| Destructive | `p-button--negative`, only inside a confirm flow |
| Toggle chips | `p-chip` / `p-chip--positive` + `p-chip__value` (see KB selector in `ChatScreen.tsx`) |
| Banners | `p-notification--negative` (+`role="alert"`) / `--positive` / `--information` / `--caution`, structure as in `ChatScreen.tsx` |
| Banner carrying a decision | `p-notification--caution` with `role="status"`, a `p-notification__title`, and its actions in `p-notification__meta` › `p-notification__actions` (primary action `p-button--positive`, others `p-button`). For an outcome that is a choice rather than a failure — never `--negative`, and never with an action preselected. See `ShortfallStep` in `AnalysisSteps.tsx` |
| Editable text with a locked suffix | The editable part in a labelled `<textarea>` inside `p-form__group`, an "Edited" `p-chip` and a bordered `p-button` restore action once it differs (not `p-button--base`: a borderless button reads as a link beside a form field); the locked part below in a read-only `analysis-prompt` region under its own heading saying it cannot be edited. The two are joined only by a shared helper pinned to its server-side twin — never by splitting combined text. See `PromptEditor` in `AnalysisSteps.tsx` |
| Data lists | semantic `<table>` with `aria-label` or off-screen caption; numeric cols `u-align--right` |
| Forms | `p-form p-form--stacked`, `p-form__group` + `<label>`; errors via `p-form-validation is-error` + `__message` |
| Modals | `p-modal` + `p-modal__dialog`, `role="dialog" aria-modal="true" aria-labelledby`; Escape + overlay close; focus trapped, restored on close |
| Code / IDs | `p-code-snippet` + `p-code-snippet__block` |
| Spinner | `<i className="p-icon--spinner u-animation--spin" aria-hidden="true" />` + visible text |
| Muted text | `u-text--muted`, `p-text--small` |
| Mutually exclusive path chooser | `<fieldset className="answer-path">` + `<legend>` + `p-radio` per option; an unavailable option stays rendered `disabled` with a `p-notification--information` giving the reason, never hidden (see `BuildWizard.tsx`) |
| Severity findings list | `.check-findings__group--{defect,warning}` with a left border from `--vf-color-border-{negative,caution}`, an inline line-SVG icon whose **shape** differs per severity, and the severity named in words; `role="alert"` on the defect group only (see `CheckFindings.tsx`) |
| Long generated text for review | `.analysis-prompt` — bordered `--vf-color-background-alt` region, `max-height` + `overflow:auto`, `white-space:pre-wrap`, `tabIndex={0}` with `role="region"` and an `aria-label` so it is keyboard-scrollable |
| Fact list (key/value pairs) | `<dl className="analysis-triage">` — two-column grid collapsing to one at 620px |
| Per-item review verdict | `.qa-verdict--{ready,review,fix,unjudged}` above the item's content: a left rule from `--vf-color-border-{positive,caution,negative}`, an inline line-SVG whose **shape** differs per kind (tick circle, warning triangle, cross octagon, dash circle), the rating named in words, and the comment always visible — never collapsed. A row that could not be assessed is `unjudged` with its reason and no score (see `Verdict` in `QACard.tsx`) |
| One setting per row of a list | a semantic `<table>` (inside `analysis-step__scroll`) whose last column holds, per row, a `role="radiogroup"` `aria-label`led with the row's name, with one native `p-radio--inline` per option and its label in words; the default option checked, an option that drops the row muting that row (`--vf-color-text-muted`) on top of its word, and a "nothing left" state as `p-form-validation is-error` with a `role="alert"` message. A read-only echo of the same choices replaces the radios with the option's word. See `SheetScope.tsx` and the tab table in `TriageStep` |
| Filter by category with counts | a `role="group"` strip of `<button aria-pressed>` `p-chip`s, `p-chip__lead` naming the category and `p-chip__value` its count; chips stay neutral (Vanilla styles `aria-pressed="true"`) and a hidden category is muted and struck through — never `p-chip--positive`, whose green would contradict a category such as "Red"; filtering keeps each item's original number, and an empty result says so in muted text (see `JudgeStrip` in `ResultsReview.tsx`) |
| Choose categories to show, with counts | the same chip strip, inclusive: nothing pressed shows everything, pressing a chip shows only the pressed categories and each further chip adds its items; a chip with a zero count is `disabled`, a muted "Showing N of M" line says what is shown (`aria-live="polite"`), and a **Show all** `p-button--base` clears the choice. Use it where the list is long and users go looking for one kind (see the health filter in `KbDetail.tsx`) |
| List of items whose names are long, some grouped | a `<ul className="source-list">` of two-line items (`.source-item`: a grid of the main column, a fixed state column and right-aligned actions): the name on the first line with room to wrap, the smaller facts on a muted second line separated by trailing middots; a group is an item whose name is a `<button aria-expanded aria-controls>` with a rotating chevron, its members in a nested, indented `source-list--nested` under it, and a message about the whole group on a full-width line under its item. Items stack to one column at 620px. Prefer it to a table when the columns would squeeze the names (see `SourceList.tsx`) |
| Button with an icon | a line-SVG `ActionIcon` (`components/common/ActionIcon.tsx`, 16×16, `aria-hidden`) before the label inside `.action-button`; the label is always kept, the icon only helps tell look-alike buttons apart. Header actions of a screen are split into `.kb__action-group`s by purpose |
| Tabs within a screen | Vanilla `p-tabs` › `p-tabs__list` (`role="tablist"`, `aria-label`) › `p-tabs__item` › `<button className="p-tabs__link" role="tab">` with `aria-selected`, `aria-controls`, and `tabIndex` 0 only on the selected tab; Left/Right wrap and Home/End go to the ends, moving focus and selection together; one `role="tabpanel"` (`tabIndex={0}`, `aria-labelledby`) renders the selected tab only. The tab lives in the URL (`?tab=`, the default tab has none) through a pure helper, so it can be linked to and survives a reload; a detail view (`?kb=`) stays outside the tabs. See `KnowledgeTabs` in `KnowledgeScreen.tsx` and `lib/knowledgeTabs.ts` |
| A selected item's transient state on its chip | after the `p-chip__value`, a `.base-chip-suffix` with an inline line-SVG whose **shape** differs per state and the state in words ("syncing", "sync failed"), separated by a rule from `--vf-color-border-{information,negative}`; the chip keeps its selection styling. Pair it with one banner per screen (below). See `SubscriptionChipSuffix` in `common/SubscriptionState.tsx` |
| A selected item's problems on its chip, with a count | the same `.base-chip-suffix`, naming only the **worst** problem state with its icon (the one its table label uses) and a count in words ("3 stale", "1 update available", "1 error"); the rule takes the state's border token (`--vf-color-border-{negative,caution}`). One suffix per chip, never a list of states: the counts per state go in the banner. See `HealthChipSuffix` in `common/SourceHealthLabel.tsx` and `worstWarned` in `lib/baseWarnings.ts` |
| A modal action that needs an outside consent first | while the consent is missing, the modal explains what the permission covers in one or two sentences (with the CLI equivalent) and its primary action is "Connect …" (`p-button--positive`), which opens the provider's consent in a new tab (`window.open`, never navigating the SPA) and shows an `aria-live` waiting line with a spinner until the daemon reports the outcome; once connected the same slot becomes the real action, and the connected account is named under the field. The provider not being configured at all is a `p-notification--information` with the config command, not an error. See `PublishModal` and `useGdriveConnection(kind)` |
| One banner for several selected items' state | a single `p-notification--caution` with `role="status"` (the items still work: never `--negative` or `role="alert"`), a title naming the one item or saying "some", a list with one sentence per item stating what the output still comes from, and a link to where the problem is fixed. Shown only for selected items; derive its contents with a pure, tested helper. Items of different kinds share the one banner, each kind's lines grouped (sync before health). See `KnowledgeWarningBanner` and `lib/baseWarnings.ts` |
| Picking sources of several kinds | `SourcePicker`: a bar (a `p-button--base` toggle with `aria-expanded`/`aria-controls` and a chevron, the store status as a status dot **and** a word, a one-line `aria-live` summary of the selection by kind, and any extra control such as Results) above a bordered region of rows, one per kind, each a grid of an uppercase micro-label column and a `role="group"` of `aria-pressed` `p-chip`s; the rows stack at 620px. Whether it is collapsed is a per-browser convenience in `localStorage` (try/catch, expanded by default); a warning banner about the selection stays outside it. Use it, don't hand-roll chip rows |
| Grouped table rows | one `<tbody>` per group, starting with a full-width header row (`<th colSpan scope="rowgroup">`) on `--vf-color-background-alt` naming the group with a line-SVG, its count in muted text, and a link for the group pushed to the right; the group's link replaces per-row links to the same place. Groups and rows sort by a pure, tested helper. See the folder groups in `DriveTab.tsx` |
| State of an object that limits what it allows | a `.kb-state--<state>` badge after the object's name: a bordered tag with an inline line-SVG whose **shape** differs per state and the state named in words (e.g. archive box + "Legacy (v0)", padlock + "Read-only"); the border uses `--vf-color-border-{caution,information}` only to reinforce. Never Vanilla's deprecated `p-status-label` (hard-coded colours) or a `p-chip` (chips are knowledge labels). Actions the state refuses are **not rendered** rather than disabled, and the view says why in a `p-notification` (`--caution` when the user must act, `--information` otherwise). See `BaseStateBadge.tsx` and `KbDetail.tsx` |
| An item's health or freshness state | `SourceHealthLabel`: a `.source-health--{fresh,aging,stale,update-available,error}` bordered tag (border from `--vf-color-border-{positive,caution,negative}`) holding an inline line-SVG whose **shape** differs per state (tick circle, clock, warning triangle, arrow into a tray, cross octagon) and the state in words. In a table cell it stands alone or with a muted `p-text--small` summary beside it ("85% fresh"); detail behind it (a per-state breakdown, the date it refers to) goes in a `title` on the cell or wrapper, repeated as `u-off-screen` text when a screen reader would otherwise miss it. Same shape as `.sub-state`, which shows a subscription's sync state |
| Share across states (e.g. source health) | `HealthBar` in `ui/components/common/`: one segment per state with items, grown by count from a 3px minimum, coloured from `--vf-color-border-{positive,caution,information,negative}` (aging muted); `role="img"` with the per-state counts as its `aria-label`, focusable, and the same counts in a tooltip. Always beside the worst state named in words with its icon — the bar never stands alone |
| Explaining a button | Vanilla `p-tooltip--btm-{center,right}` on the button itself, with the `p-tooltip__message` span as its **first** span child (Vanilla shows only that one), `role="tooltip"`, an id from `useId` in the button's `aria-describedby`; add `app-tooltip` for wrapped prose (18rem). Shown on hover and focus — never the only place a required fact lives |
| State tag (e.g. source health) | `.source-health--{state}`: icon and word in a fully rounded pill (`border-radius: 1rem`) at 0.75rem, tinted from the state's `--vf-color-background-*` with its `--vf-color-border-*`. Rounded and small so it never reads as a button (buttons are square-cornered at body size); it is never clickable — the action it implies is a real button beside it |
| Find, then apply | At every level a check that changes nothing beside an update that checks and applies, each with a tooltip: `Check for updates` / `Update all` top right of a base's title row; `Check` / `Update` at the right end of the health filter bar (for the sources listed under it) and on every item, always both shown (tooltips "Check for updates" / "Check and apply updates") so rows keep the same shape. When a check found something, a `p-notification--information` line under the header says what. A list of many bases offers only the check (`Check for updates`, one operation per base, one summary notification) |
| Item list with aligned columns | `.source-list` sets the columns (`2.25rem minmax(0,1fr) auto auto`) and each item, group and nested list takes them with `grid-template-columns: subgrid`, so health and actions line up whatever buttons a row has. No horizontal padding, margin or border on a subgrid (they widen its edge columns); draw rules with a background |
| Setting in effect on a row action | `.kb-action--set` (information border and tint) on the action that changes the setting, with the current value in its tooltip (e.g. Token: "Token: canonical (GitHub default)") |
| Icon-only row action | `.kb-action--icon` at the start of the item (`.source-item__lead`), `aria-label` naming the action and its object, and a Vanilla `p-tooltip` naming the action |

**Severity must never be carried by colour alone.** Where a UI distinguishes "this will
fail" from "this may be deliberate", encode it in at least two of: icon shape, a word,
and position. A viewer who cannot separate the hues, and anyone pasting the text into a
ticket, both need the distinction to survive.

New visual patterns require updating this skill in the same PR.

## View states & destructive actions

Every data screen implements four states: **loading** (spinner + text, no layout shift), **empty** (icon + one-line headline + guidance including the CLI-equivalent command + primary action — empty ≠ error), **loaded**, **error** (negative notification + Retry where sensible). Mutations: trigger button disabled with spinner + label change in flight; failure never loses user input.

Destructive actions never use `window.confirm`. Deleting a knowledge base = type-to-confirm modal (state consequences, require typing the exact name, `p-button--negative` disabled until match). Lesser deletions = plain confirm modal naming the object.

## Accessibility

- Interactive elements are native `<button>`/`<a>`/`<input>` — never clickable `<div>`s. Icon-only controls get `aria-label`.
- Keyboard per WAI-ARIA: Enter/Space activate, Escape dismisses, arrows within composite widgets. No click-only handlers.
- Route changes update the `<Header>` title and `document.title`. Active nav = `aria-current="page"`; non-navigable placeholders are `<span>`s, never links/buttons.
- Streaming/progress regions `aria-live="polite"`; errors `role="alert"`; decorative SVGs `aria-hidden`.

## Microcopy

Sentence case everywhere. Buttons are verb-first and specific ("Add source", not "OK"). Errors: what happened + what to do next, one or two sentences, with the CLI fallback command when one exists. Timestamps relative in lists, absolute in `title`.

## Done means

Both themes verified · usable at 620px with no horizontal page scroll · keyboard-only walkthrough passes · all colors via `--vf-*` tokens · only sanctioned patterns (or this skill updated) · all four view states present.
