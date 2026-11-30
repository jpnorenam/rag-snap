# Spec Delta

## ADDED Requirements

### Requirement: Base health on the Custom sources tab

Each base on the Custom sources tab SHALL show its health summary: its worst state named in
words with an icon whose shape differs per state, and the share of its sources with a state that
are fresh, rounded down ("85% fresh"). Hovering the summary SHALL show the count per state, which
SHALL also be available to screen readers. A base with no sources that have a state SHALL show no
summary.

#### Scenario: Base with a stale source

- **WHEN** a base has 12 fresh, 1 aging and 1 stale source
- **THEN** its row shows "Stale" with the stale icon and "85% fresh"
- **AND** hovering it shows "12 fresh, 1 aging, 1 stale"

#### Scenario: Healthy base

- **WHEN** all of a base's sources are fresh
- **THEN** its row shows "Fresh" with the fresh icon and "100% fresh"

### Requirement: Source health in the base detail

The base detail sources table SHALL show a Health column with each source's state in words and
icon, its age, and its due date in the cell's title. Above the table, a strip of chips SHALL
filter the sources by state, each chip naming the state and its count; an empty filter result
SHALL say so in muted text.

#### Scenario: Health column

- **WHEN** the user opens a base with a source 25 days old and a 30-day interval
- **THEN** that source's Health cell shows "Aging" and "25 days", with its due date as the title

#### Scenario: Filtering to stale sources

- **WHEN** the user hides every state but Stale
- **THEN** only stale sources are listed, and the other chips show as hidden

### Requirement: "Looks good" in the base detail

Every completed source in a writable custom base SHALL have a "Looks good" action that verifies
it. While the request runs the button SHALL be disabled with a spinner; on success the row's
state updates without reloading the page; on failure a negative notification SHALL say what
happened and the row SHALL keep its state.

#### Scenario: Verifying from the table

- **WHEN** the user clicks "Looks good" on a stale source
- **THEN** the source shows "Fresh" and its age restarts at 0 days

#### Scenario: Read-only base

- **WHEN** the user opens a subscribed base's detail
- **THEN** no "Looks good" action is shown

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
