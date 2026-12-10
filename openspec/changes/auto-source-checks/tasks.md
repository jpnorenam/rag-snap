# Tasks

## 1. Config and due-ness

- [x] 1.1 Register `knowledge.check.hours` (default 24) in `apps/package-config.sh`; add `ConfCheckHours`, `ParseCheckHours` and `CheckHours(cfg)` (warn once per bad value) beside `ReviewDays`, with unit tests
- [x] 1.2 Add a query for a base's oldest origin read (web pages, repository files and ingests: `check_at`, else `last_checked_at`) and a `CheckDue` helper, with unit tests for the rule

## 2. Scheduler in ragd

- [x] 2.1 Start an automatic-check loop from `Server.Serve`: first pass after 2 minutes, then every 10 minutes (variables for tests); each pass reads the interval and stops at 0
- [x] 2.2 Per pass: list writable custom bases with refreshable sources, check each due one in turn as a tracked operation described "(automatic)", waiting for it to finish; skip locked bases
- [x] 2.3 Per pass: check due Drive subscriptions when Drive is connected; skip quietly otherwise
- [x] 2.4 Tests: a due base gets an automatic check operation, a recently checked one does not, interval 0 starts nothing, a locked base is skipped (integration, against OpenSearch)

## 3. API and UI

- [x] 3.1 Add `auto_check_hours` to `source_health` in the list and detail views; regenerate `rest-api.yaml`
- [x] 3.2 UI: show the automatic interval beside the review interval on a base's page and in the list tooltip; verify the `ui-conventions` skill (both themes, keyboard, 620px)

## 4. Docs and verification

- [x] 4.1 Update `docs/usage.md` (configuration key), `docs/local-ui.md` and `docs/rest-api.md`
- [x] 4.2 `make all`, the integration suites and UI tests
- [ ] 4.3 On the installed snap: confirm `knowledge.check.hours` is registered, an automatic check appears in the operations list after a pass, and `0` stops them
