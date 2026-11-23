"use client";

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import Spinner from "@/components/common/Spinner";
import ConfirmModal from "@/components/common/ConfirmModal";
import { errorMessage } from "@/lib/api/envelope";
import { useOperations } from "@/lib/useOperations";
import { isTerminal, statusOf, type OperationView } from "@/lib/api/operations";
import {
  buildFromDocument,
  buildExtract,
  needsColumn,
  parseInspectMetadata,
  BuildMetadataError,
  runBatch,
  analyzeDocuments,
  generateManifest,
  parseAnalyzeMetadata,
  parseGenerateMetadata,
  parseShortfall,
  acceptanceHeaderLine,
  joinPrompt,
  instructionsHeaderLines,
  sheetScopeHeaderLines,
  listSheets,
  ANALYSIS_INSTRUCTIONS_MAX,
  ANALYSIS_EXTENSION,
  type AnswerLengthMode,
  type BatchManifest,
  type BuildQuestion,
  type BuildTable,
  type CheckResult,
  type OpenStackFlavour,
  type Shortfall,
  type ShortfallAcceptance,
  type SheetInfo,
  type SheetScopeValue,
  type Triage,
} from "@/lib/api/answer";
import SheetScope, { scopeNeedsAnswer, scopeRequest, type SheetScopeState } from "@/components/answer/SheetScope";
import { getServerInfo } from "@/lib/api/server";
import {
  TriageStep,
  InterviewStep,
  GeneratedReviewStep,
  ShortfallStep,
} from "@/components/answer/AnalysisSteps";
import { serializeManifest } from "@/lib/manifest";
import { listKnowledge, type KnowledgeBase } from "@/lib/api/knowledge";
import SubscriptionBanner from "@/components/common/SubscriptionBanner";
import { SubscriptionChipSuffix } from "@/components/common/SubscriptionState";
import { baseWarnings, warnState, withRunningSyncs } from "@/lib/subscriptionState";
import { useSubscriptionChanges } from "@/lib/useSubscriptionChanges";

interface Props {
  onRun: (op: OperationView, manifest: BatchManifest, name?: string) => void;
  onCancel: () => void;
  onError: (message: string) => void;
}

// Wizard steps. Free-text (PDF/DOCX): upload → inspecting → review → configure.
// Tabular (XLSX/CSV): upload → inspecting → columns → extracting → review →
// configure. "inspecting" is pass 1 (document read); "extracting" is pass 2
// (chosen-column extraction).
type WizardStep =
  | "upload"
  | "inspecting"
  | "columns"
  | "extracting"
  | "review"
  | "configure"
  // Analysis path: triage is reviewed, then the interview, then the generated
  // manifest. These replace the extraction steps rather than layering on them, so a
  // column-selection step and an interview are never both presented.
  | "triage"
  | "interview"
  | "generating"
  // A question-count shortfall from a clean extraction: a decision, not an error.
  | "shortfall"
  | "generated";

// BuildMode is how an uploaded document becomes a manifest. Extraction is the
// default, so an unchanged interaction produces the wizard's established behaviour.
type BuildMode = "extract" | "analyze";

// ANALYSIS_DEFAULT_WORDS mirrors the daemon's analysis.answer.words default. The
// interview is prefilled with it; the daemon remains the authority.
const ANALYSIS_DEFAULT_WORDS = 100;
const ANALYSIS_DEFAULT_LIMIT: AnswerLengthMode = "soft";

// DEFAULT_MIN_LENGTH matches the daemon's default minimum cell length.
const DEFAULT_MIN_LENGTH = 20;

// EditableQuestion is a candidate question in the review step: its text plus
// whether it is selected for the manifest.
interface EditableQuestion {
  id: string;
  question: string;
  source?: string;
  selected: boolean;
}

const DEFAULT_TEMPERATURE = 0.1;
const ACCEPT = ".pdf,.docx,.xlsx,.csv,application/pdf,text/csv";

// BuildWizard is Flow 2: upload a document, extract candidate questions server-
// side (POST /1.0/answer/build, tracked operation), review/edit them, then
// download or run the resulting manifest. Wizard state is in-memory; an unsaved
// built manifest warns on navigation away.
export default function BuildWizard({ onRun, onCancel, onError }: Props) {
  const ops = useOperations();
  const [step, setStep] = useState<WizardStep>("upload");
  const [refine, setRefine] = useState(true);
  const [fileName, setFileName] = useState("");
  const [buildOpId, setBuildOpId] = useState<string | null>(null);
  const [questions, setQuestions] = useState<EditableQuestion[]>([]);
  // Column-selection state (tabular formats only): the parsed tables, the staged
  // build token, and the current table/column/min-length choice.
  const [buildToken, setBuildToken] = useState("");
  const [tables, setTables] = useState<BuildTable[]>([]);
  const [selectedTable, setSelectedTable] = useState(0);
  const [selectedColumn, setSelectedColumn] = useState(0);
  const [minLength, setMinLength] = useState(DEFAULT_MIN_LENGTH);

  // Configure step state.
  const [bases, setBases] = useState<KnowledgeBase[]>([]);
  const [activeBases, setActiveBases] = useState<string[]>([]);
  const [temperature, setTemperature] = useState(DEFAULT_TEMPERATURE);
  // Defaults to the uploaded document's name (extension stripped) once a file is
  // chosen; the user can overwrite it in the configure step. Empty until upload.
  const [manifestName, setManifestName] = useState("");
  const [saved, setSaved] = useState(false);
  const [running, setRunning] = useState(false);
  // Cancel-run confirmation for the extraction step.
  const [confirmCancel, setConfirmCancel] = useState(false);
  const [cancelBusy, setCancelBusy] = useState(false);

  // The chosen primary document, held until the user submits.
  //
  // Selecting a file used to start the build immediately. That was tolerable when the
  // only options sat above the picker, but it makes the analysis path impossible to
  // use: there is no moment in which to add context documents, and a mis-click spends
  // a Tika or model call with no chance to reconsider. Selection and submission are
  // now separate for both paths.
  const [primaryFile, setPrimaryFile] = useState<File | null>(null);

  // Analysis path state.
  const [mode, setMode] = useState<BuildMode>("extract");
  const [contextFiles, setContextFiles] = useState<File[]>([]);
  // The operator's instructions as typed, and as the session echoed them back.
  const [instructions, setInstructions] = useState("");
  const [sessionInstructions, setSessionInstructions] = useState("");
  // The RFP's tabs and the operator's setting per tab position, and the scope the
  // session echoed back. Only a workbook has tabs; anything else stays "none".
  const [sheetState, setSheetState] = useState<SheetScopeState>({ status: "none" });
  const [sheetScope, setSheetScope] = useState<Record<number, SheetScopeValue>>({});
  const [sessionSheets, setSessionSheets] = useState<SheetInfo[]>([]);
  // Guards against a slow inventory for a previously chosen file landing last.
  const sheetRequest = useRef(0);
  const [analysisReason, setAnalysisReason] = useState<string | null>(null);
  const [analysisToken, setAnalysisToken] = useState("");
  const [expiresAt, setExpiresAt] = useState("");
  const [triage, setTriage] = useState<Triage | null>(null);
  const [generated, setGenerated] = useState<BatchManifest | null>(null);
  const [check, setCheck] = useState<CheckResult | null>(null);
  const [generatedModel, setGeneratedModel] = useState("");
  // The last interview answers, re-sent with the operator's decision after a shortfall.
  const [lastAnswers, setLastAnswers] = useState<{
    words: number;
    limit: AnswerLengthMode;
    flavour?: OpenStackFlavour;
  } | null>(null);
  const [shortfall, setShortfall] = useState<Shortfall | null>(null);
  const [shortfallAccepted, setShortfallAccepted] = useState<ShortfallAcceptance | null>(null);
  // The generated prompt's two halves, and the editable half as currently edited. Null
  // parts mean the daemon did not send them, and the prompt is shown read-only.
  const [promptParts, setPromptParts] = useState<{ generated: string; appended: string } | null>(null);
  const [promptValue, setPromptValue] = useState("");
  const instructionsTooLong = [...instructions.trim()].length > ANALYSIS_INSTRUCTIONS_MAX;
  const scopeBlocked = sheetState.status === "loaded" && scopeNeedsAnswer(sheetState.sheets, sheetScope);

  // A workbook chosen on the analysis path has its tabs listed so they can be scoped.
  // The listing makes no model call, so it is safe to run on selection.
  useEffect(() => {
    const id = ++sheetRequest.current;
    setSheetScope({});
    if (mode !== "analyze" || !primaryFile || !/\.xlsx$/i.test(primaryFile.name)) {
      setSheetState({ status: "none" });
      return;
    }
    setSheetState({ status: "loading" });
    listSheets(primaryFile)
      .then((inv) => {
        if (id !== sheetRequest.current) return;
        setSheetState(inv.sheets.length > 0 ? { status: "loaded", sheets: inv.sheets } : { status: "none" });
      })
      .catch((e) => {
        if (id !== sheetRequest.current) return;
        setSheetState({ status: "error", message: errorMessage(e) });
      });
  }, [mode, primaryFile]);

  const buildOp = useMemo<OperationView | null>(
    () => (buildOpId ? ops.operations.find((o) => o.id === buildOpId) ?? null : null),
    [ops.operations, buildOpId]
  );

  // Track whether there is unsaved wizard progress worth warning about.
  const dirtyRef = useRef(false);
  dirtyRef.current = (questions.length > 0 || generated !== null) && !saved && step !== "upload";

  // Warn before unloading the page with an unsaved built manifest.
  useEffect(() => {
    const handler = (e: BeforeUnloadEvent) => {
      if (dirtyRef.current) {
        e.preventDefault();
        e.returnValue = "";
      }
    };
    window.addEventListener("beforeunload", handler);
    return () => window.removeEventListener("beforeunload", handler);
  }, []);

  // Load KBs for the configure step's selector, and reload them when a
  // subscribed base starts or finishes syncing so its chip and the banner
  // show its state.
  const loadBases = useCallback(() => {
    listKnowledge()
      .then(setBases)
      .catch(() => setBases([]));
  }, []);
  useEffect(() => {
    loadBases();
  }, [loadBases]);
  const syncingNow = useSubscriptionChanges(loadBases);
  const shownBases = withRunningSyncs(bases, syncingNow);

  // Ask the daemon whether analysis can actually run. It advertises the capability
  // only when analysis is enabled with a Gemini model and an API key, so this is
  // what lets the choice be shown as unavailable rather than offered and then failing
  // at submit time.
  //
  // GET /1.0, not GET /. The two both carry api_extensions, but on the loopback
  // listener the browser talks to, "/" is a redirect into this SPA — so fetching it
  // returns HTML and fails to parse as an envelope. Only /1.0 is registered as an API
  // route on both listeners.
  useEffect(() => {
    getServerInfo()
      .then((info) => {
        if (!info.api_extensions?.includes(ANALYSIS_EXTENSION)) {
          setAnalysisReason(
            "This daemon does not offer analysis. It needs analysis enabled, a Gemini model id and an API key — check analysis.enabled, analysis.model and GEMINI_API_KEY on the daemon."
          );
        }
      })
      .catch((e) =>
        // Say what went wrong rather than only that something did: an unreachable
        // daemon and a rejected request need different fixes.
        setAnalysisReason(`Could not confirm whether this daemon offers analysis: ${errorMessage(e)}`)
      );
  }, []);

  // Build-operation completion. Both passes are one-shot operations whose result
  // the wizard consumes, so each is dismissed from the indicator on completion —
  // neither is a resumable batch run (the wizard's step state is local).
  //   inspecting → columns (tabular) or review (free-text, questions inline)
  //   extracting → review (chosen-column questions)
  useEffect(() => {
    if (!buildOp || !isTerminal(buildOp)) return;
    if (
      step !== "inspecting" &&
      step !== "extracting" &&
      step !== "generating"
    ) {
      return;
    }
    const status = statusOf(buildOp);
    const id = buildOp.id;
    const finish = (next: WizardStep) => {
      ops.dismiss(id);
      setBuildOpId(null);
      setStep(next);
    };

    // A shortfall from a clean extraction is the operator's decision, presented as its
    // own step. Anything else — a truncation, an expired session — stays an error.
    if (status !== "succeeded" && step === "generating") {
      const sf = parseShortfall(buildOp.metadata);
      if (sf) {
        setShortfall(sf);
        finish("shortfall");
        return;
      }
    }

    if (status !== "succeeded") {
      const what =
        step === "inspecting" ? "document read" : step === "generating" ? "generation" : "extraction";
      onError(buildOp.err || `${what} ${status}`);
      // An expired session is recoverable, and the only recovery is a fresh upload —
      // so it returns to upload rather than to an interview whose token is dead.
      finish(step === "generating" && !/expired/i.test(buildOp.err ?? "") ? "interview" : "upload");
      return;
    }

    if (step === "generating") {
      let meta;
      try {
        meta = parseGenerateMetadata(buildOp.metadata);
      } catch (e) {
        onError(e instanceof BuildMetadataError ? e.message : "could not read the generated manifest");
        finish("interview");
        return;
      }
      setGenerated(meta.manifest);
      setCheck(meta.check);
      setGeneratedModel(meta.model);
      setShortfallAccepted(meta.shortfallAccepted);
      setShortfall(null);
      if (meta.promptGenerated !== null && meta.promptAppended !== null) {
        setPromptParts({ generated: meta.promptGenerated, appended: meta.promptAppended });
        setPromptValue(meta.promptGenerated);
      } else {
        setPromptParts(null);
        setPromptValue("");
      }
      // The generated questions become the editable list, so an edit before running is
      // the same interaction as it is for extracted candidates.
      setQuestions(
        meta.manifest.questions.map((q, i) => ({
          id: q.id || String(i + 1),
          question: q.question,
          source: q.source,
          selected: true,
        }))
      );
      if (meta.manifest.knowledge_bases?.length) setActiveBases(meta.manifest.knowledge_bases);
      finish("generated");
      return;
    }

    if (step === "inspecting" && mode === "analyze") {
      let meta;
      try {
        meta = parseAnalyzeMetadata(buildOp.metadata);
      } catch (e) {
        onError(e instanceof BuildMetadataError ? e.message : "could not read the analysis result");
        finish("upload");
        return;
      }
      setAnalysisToken(meta.analysisToken);
      setExpiresAt(meta.expiresAt);
      setSessionInstructions(meta.instructions);
      setSessionSheets(meta.sheets);
      setTriage(meta.triage);
      finish("triage");
      return;
    }

    if (step === "inspecting" && needsColumn(buildOp.metadata)) {
      // Tabular: validate + normalize the parsed tables (samples/headers may be
      // null in a real response) before entering the column step. A malformed
      // shape becomes a handled error, never a render crash.
      let meta;
      try {
        meta = parseInspectMetadata(buildOp.metadata);
      } catch (e) {
        onError(e instanceof BuildMetadataError ? e.message : "could not read the parsed document");
        finish("upload");
        return;
      }
      setBuildToken(meta.build_token);
      setTables(meta.tables);
      setSelectedTable(meta.suggested.table_index);
      setSelectedColumn(meta.suggested.column_index);
      setMinLength(DEFAULT_MIN_LENGTH);
      finish("columns");
      return;
    }

    // Free-text inspect, or a completed column extraction: questions are inline.
    const extracted = readQuestions(buildOp.metadata);
    if (extracted.length === 0) {
      onError("No questions could be extracted from the document.");
      finish(step === "extracting" ? "columns" : "upload");
      return;
    }
    setQuestions(
      extracted.map((q) => ({ id: q.id, question: q.question, source: q.source, selected: true }))
    );
    finish("review");
  }, [step, mode, buildOp, ops, onError]);

  // extractColumn runs pass 2 for the chosen table/column/min-length.
  const extractColumn = useCallback(async () => {
    setStep("extracting");
    try {
      const { view } = await buildExtract({
        buildToken,
        tableIndex: selectedTable,
        columnIndex: selectedColumn,
        minLength,
        refine,
      });
      ops.track(view, "/answer/");
      setBuildOpId(view.id);
    } catch (e) {
      onError(errorMessage(e));
      setStep("columns");
    }
  }, [buildToken, selectedTable, selectedColumn, minLength, refine, ops, onError]);

  // cancelBuild cancels the in-flight build operation (inspect or extract) and
  // returns to the appropriate prior step. Copy is phase-appropriate — nothing
  // meaningful is lost, so it does not use the batch-run "progress lost" warning.
  const cancelBuild = useCallback(async () => {
    const returnStep: WizardStep =
      step === "extracting" ? "columns" : step === "generating" ? "interview" : "upload";
    setCancelBusy(true);
    try {
      if (buildOpId) {
        await ops.cancel(buildOpId);
        ops.dismiss(buildOpId);
      }
    } catch {
      // Daemon may refuse if it already finished; drop the local view regardless.
    } finally {
      setCancelBusy(false);
      setConfirmCancel(false);
      setBuildOpId(null);
      setStep(returnStep);
    }
  }, [ops, buildOpId, step]);

  // onFile records the chosen document without starting anything.
  const onFile = useCallback((file: File | undefined) => {
    if (!file) return;
    setPrimaryFile(file);
    setFileName(file.name);
    // Default the manifest name to the document's name with the extension
    // stripped (e.g. "vendor-rfp.pdf" → "vendor-rfp"); the user can still edit
    // it in the configure step.
    setManifestName(file.name.replace(/\.[^.]+$/, ""));
  }, []);

  // start submits the chosen document down the chosen path.
  const start = useCallback(async () => {
    if (!primaryFile) return;
    setStep("inspecting");
    try {
      const { view } =
        mode === "analyze"
          ? await analyzeDocuments(
              primaryFile,
              contextFiles,
              instructions,
              sheetState.status === "loaded" ? scopeRequest(sheetState.sheets, sheetScope) : undefined
            )
          : await buildFromDocument(primaryFile, { refine });
      // Record the originating route so the indicator can link back to the
      // Answer tab while the build runs.
      ops.track(view, "/answer/");
      setBuildOpId(view.id);
    } catch (e) {
      onError(errorMessage(e));
      setStep("upload");
    }
  }, [primaryFile, refine, mode, contextFiles, instructions, sheetState, sheetScope, ops, onError]);

  // submitInterview runs the second analysis pass against the staged documents. After a
  // shortfall it re-sends the same answers with the operator's decision: continue with the
  // produced questions, or re-run only the extraction at higher reasoning effort.
  const submitInterview = useCallback(
    async (
      words: number,
      limit: AnswerLengthMode,
      flavour?: OpenStackFlavour,
      decision?: "accept" | "retry"
    ) => {
      setLastAnswers({ words, limit, flavour });
      const returnStep: WizardStep = decision ? "shortfall" : "interview";
      setStep("generating");
      try {
        const { view } = await generateManifest({
          analysisToken,
          answerWords: words,
          answerLimit: limit,
          openstack: flavour,
          acceptShortfall: decision === "accept",
          retryQuestions: decision === "retry",
        });
        ops.track(view, "/answer/");
        setBuildOpId(view.id);
      } catch (e) {
        onError(errorMessage(e));
        setStep(returnStep);
      }
    },
    [analysisToken, ops, onError]
  );

  const decideShortfall = useCallback(
    (decision: "accept" | "retry") => {
      if (!lastAnswers) return;
      void submitInterview(lastAnswers.words, lastAnswers.limit, lastAnswers.flavour, decision);
    },
    [lastAnswers, submitInterview]
  );

  const selectedCount = questions.filter((q) => q.selected).length;

  const buildManifest = useCallback((): BatchManifest => {
    const chosen = questions.filter((q) => q.selected && q.question.trim());
    return {
      // version is the manifest schema version, not the display name — the name
      // travels separately (Download filename / onRun name), so keep this "1.0".
      version: "1.0",
      knowledge_bases: activeBases.length > 0 ? activeBases : undefined,
      temperature,
      questions: chosen.map((q, i) => ({
        id: q.id || String(i + 1),
        question: q.question.trim(),
        // The sheet/section name the extraction recorded is the fallback domain
        // match key for a question whose id is a bare sequence number, so it has
        // to reach the run and the downloaded manifest rather than stop here.
        source: q.source?.trim() || undefined,
      })),
    };
  }, [questions, activeBases, temperature]);

  const downloadManifest = useCallback(() => {
    // domainsStub: a manifest built from a document gets the same commented-out
    // `domains:` block `answer batch --build` writes, so the operator can add
    // routing by uncommenting it. It is comments only — the manifest still runs
    // with no routing until they fill it in.
    const yaml = serializeManifest(buildManifest(), { domainsStub: true });
    const blob = new Blob([yaml], { type: "application/x-yaml" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = `${manifestName.trim() || "manifest"}.yaml`;
    a.click();
    URL.revokeObjectURL(url);
    setSaved(true);
  }, [buildManifest, manifestName]);

  // generatedWithEdits merges the generated manifest with the edited question list, so
  // what is downloaded or run is what the review step actually showed.
  const generatedWithEdits = useCallback((): BatchManifest | null => {
    if (!generated) return null;
    // The edited model-written part, re-joined with the unchanged rules rag-cli appends.
    const prompt = promptParts ? joinPrompt(promptValue, promptParts.appended) : generated.prompt;
    return { ...generated, prompt, questions: buildManifest().questions, temperature };
  }, [generated, buildManifest, temperature, promptParts, promptValue]);

  // downloadGenerated saves the generated manifest as YAML. No domains stub: the
  // domains block here is real, and a commented-out stub beneath it would be confusing.
  // Available even when the check found defects, so the operator can fix it by hand.
  const downloadGenerated = useCallback(() => {
    const manifest = generatedWithEdits();
    if (!manifest) return;
    // Provenance, as the CLI writes it: where the manifest came from and, when the
    // operator accepted a shortfall, that decision with both counts.
    const headerComments = ["Generated by rag-cli analysis in the web UI"];
    if (generatedModel) headerComments.push(`Analysis model: ${generatedModel}`);
    headerComments.push(...instructionsHeaderLines(sessionInstructions));
    headerComments.push(...sheetScopeHeaderLines(triage?.report ?? []));
    if (shortfallAccepted) headerComments.push(acceptanceHeaderLine(shortfallAccepted));
    const yaml = serializeManifest(manifest, { domainsStub: false, headerComments });
    const blob = new Blob([yaml], { type: "application/x-yaml" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = `${manifestName.trim() || "manifest"}.yaml`;
    a.click();
    URL.revokeObjectURL(url);
    setSaved(true);
  }, [generatedWithEdits, manifestName, generatedModel, shortfallAccepted, sessionInstructions, triage]);

  const runGenerated = useCallback(async () => {
    const manifest = generatedWithEdits();
    if (!manifest) return;
    setRunning(true);
    try {
      const { view } = await runBatch(manifest);
      setSaved(true);
      onRun(view, manifest, manifestName.trim() || undefined);
    } catch (e) {
      onError(errorMessage(e));
      setRunning(false);
    }
  }, [generatedWithEdits, manifestName, onRun, onError]);

  const doRun = useCallback(async () => {
    setRunning(true);
    try {
      const manifest = buildManifest();
      const { view } = await runBatch(manifest);
      setSaved(true);
      // Name the run by the manifest name the user entered in this step.
      onRun(view, manifest, manifestName.trim() || undefined);
    } catch (e) {
      onError(errorMessage(e));
      setRunning(false);
    }
  }, [buildManifest, manifestName, onRun, onError]);

  return (
    <>
    <section className="answer-flow">
      <div className="answer-flow__head">
        <h2 className="p-heading--4 u-no-margin--bottom">
          {mode === "analyze" ? "Analyse a document" : "Build from a document"}
        </h2>
        {step === "inspecting" || step === "extracting" || step === "generating" ? (
          // While a build op runs, the in-place exit is Cancel (confirmed).
          // Navigating away leaves it in the indicator.
          <button
            type="button"
            className="p-button--base u-no-margin--bottom"
            onClick={() => setConfirmCancel(true)}
          >
            Cancel
          </button>
        ) : (
          <button type="button" className="p-button--base u-no-margin--bottom" onClick={onCancel}>
            Back
          </button>
        )}
      </div>

      <WizardSteps step={step} tabular={tables.length > 0} analysis={mode === "analyze"} />

      {step === "upload" && (
        <div className="answer-wizard__upload">
          <div className="p-form__group">
            <label className="p-form__label" htmlFor="build-file">
              RFP document (PDF, DOCX, XLSX, CSV)
            </label>
            <input
              id="build-file"
              type="file"
              accept={ACCEPT}
              onChange={(e) => onFile(e.target.files?.[0])}
            />
            {primaryFile && (
              <p className="p-form-help-text">
                Selected: <strong>{primaryFile.name}</strong>
              </p>
            )}
          </div>
          <fieldset className="answer-path">
            <legend className="p-form__label">How should the manifest be built?</legend>

            <label className="p-radio">
              <input
                type="radio"
                className="p-radio__input"
                name="build-mode"
                checked={mode === "extract"}
                onChange={() => setMode("extract")}
              />
              <span className="p-radio__label">
                Extract questions
                <span className="u-text--muted p-text--small">
                  {" "}
                  — reads the document locally and finds candidate questions. You supply the prompt
                  and domains.
                </span>
              </span>
            </label>

            <label className={["p-radio", analysisReason ? "is-disabled" : ""].join(" ")}>
              <input
                type="radio"
                className="p-radio__input"
                name="build-mode"
                checked={mode === "analyze"}
                disabled={analysisReason !== null}
                onChange={() => setMode("analyze")}
              />
              <span className="p-radio__label">
                Analyse with a model
                <span className="u-text--muted p-text--small">
                  {" "}
                  — generates a complete manifest: questions, knowledge bases, an RFP prompt and
                  domain routing.
                </span>
              </span>
            </label>

            {/* Shown as unavailable with the reason, rather than hidden or offered and
                then failing on submit. */}
            {analysisReason && (
              <p className="p-notification--information u-no-margin--bottom">
                <span className="p-notification__content">
                  <span className="p-notification__message">{analysisReason}</span>
                </span>
              </p>
            )}
            {mode === "analyze" && !analysisReason && (
              <p className="u-text--muted p-text--small">
                Analysis sends the document content to the configured analysis provider.
              </p>
            )}
          </fieldset>

          {mode === "extract" && (
            <>
              <label className="p-checkbox">
                <input
                  type="checkbox"
                  className="p-checkbox__input"
                  checked={refine}
                  onChange={(e) => setRefine(e.target.checked)}
                />
                <span className="p-checkbox__label">Refine questions with the model</span>
              </label>
              <p className="u-text--muted p-text--small">
                Uses the chat model to clean up extracted questions.
              </p>
            </>
          )}

          {mode === "analyze" && (
            <div className="p-form__group">
              <label className="p-form__label" htmlFor="analysis-context">
                Supporting context documents (optional)
              </label>
              <input
                id="analysis-context"
                type="file"
                accept={ACCEPT}
                multiple
                onChange={(e) =>
                  setContextFiles((prev) => [...prev, ...Array.from(e.target.files ?? [])])
                }
              />
              <p className="p-form-help-text">
                Background material that helps the model write the prompt. The RFP itself goes in the
                field above.
              </p>
              {contextFiles.length > 0 && (
                <ul className="answer-context-list">
                  {contextFiles.map((f, i) => (
                    <li key={`${f.name}-${i}`}>
                      <span>{f.name}</span>
                      <button
                        type="button"
                        className="p-button--base u-no-margin--bottom"
                        aria-label={`Remove ${f.name}`}
                        onClick={() => setContextFiles((prev) => prev.filter((_, j) => j !== i))}
                      >
                        Remove
                      </button>
                    </li>
                  ))}
                </ul>
              )}
            </div>
          )}

          {mode === "analyze" && primaryFile && (
            <SheetScope
              filename={primaryFile.name}
              state={sheetState}
              scope={sheetScope}
              onChange={(position, value) => setSheetScope((prev) => ({ ...prev, [position]: value }))}
            />
          )}

          {/* Instructions steer the model calls, so the extraction path, which makes
              none, has no use for them and does not show the field. */}
          {mode === "analyze" && (
            <div className={`p-form__group${instructionsTooLong ? " p-form-validation is-error" : ""}`}>
              <label className="p-form__label" htmlFor="analysis-instructions">
                Instructions for the analysis (optional)
              </label>
              <textarea
                id="analysis-instructions"
                className={instructionsTooLong ? "p-form-validation__input" : undefined}
                rows={3}
                value={instructions}
                onChange={(e) => setInstructions(e.target.value)}
                aria-describedby="analysis-instructions-help"
                placeholder="Split every matrix row into one question per requirement. Only the Annexure A compliance matrix."
              />
              <p className="p-form-help-text" id="analysis-instructions-help">
                Steer how the manifest is generated: how finely to split questions, which part of the
                document to use, which questions to include. Applied to every analysis call and recorded
                in the manifest. They cannot remove the rules rag-cli appends to the prompt.{" "}
                {[...instructions.trim()].length} / {ANALYSIS_INSTRUCTIONS_MAX} characters.
              </p>
              {instructionsTooLong && (
                <p className="p-form-validation__message" role="alert">
                  Instructions are limited to {ANALYSIS_INSTRUCTIONS_MAX} characters.
                </p>
              )}
            </div>
          )}

          {/* Nothing is sent until this is pressed, so the document, the path and any
              context documents can all be changed first. */}
          <div className="answer-upload__actions">
            <button
              type="button"
              className="p-button--positive u-no-margin--bottom"
              disabled={!primaryFile || (mode === "analyze" && (instructionsTooLong || scopeBlocked))}
              onClick={() => void start()}
            >
              {mode === "analyze" ? "Analyse document" : "Extract questions"}
            </button>
            {!primaryFile && (
              <span className="u-text--muted p-text--small">Choose an RFP document to continue.</span>
            )}
          </div>
        </div>
      )}

      {step === "triage" && triage && (
        <TriageStep
          triage={triage}
          expiresAt={expiresAt}
          instructions={sessionInstructions}
          sheets={sessionSheets}
          onBack={() => {
            setTriage(null);
            setAnalysisToken("");
            setStep("upload");
          }}
          onContinue={() => setStep("interview")}
        />
      )}

      {step === "interview" && triage && (
        <InterviewStep
          triage={triage}
          defaultWords={ANALYSIS_DEFAULT_WORDS}
          defaultLimit={ANALYSIS_DEFAULT_LIMIT}
          busy={false}
          onBack={() => setStep("triage")}
          onSubmit={(words, limit, flavour) => void submitInterview(words, limit, flavour)}
        />
      )}

      {step === "generating" && (
        <div className="answer-running" aria-live="polite">
          <Spinner label="Generating the manifest…" />
          <p className="u-text--muted p-text--small">
            Two model calls: one to extract every question, one to design the prompt and domain
            routing. Track or cancel from the operations indicator.
          </p>
        </div>
      )}

      {step === "shortfall" && shortfall && (
        <ShortfallStep
          shortfall={shortfall}
          busy={false}
          onContinue={() => decideShortfall("accept")}
          onRerun={() => decideShortfall("retry")}
          onStartAgain={() => {
            setShortfall(null);
            setTriage(null);
            setAnalysisToken("");
            setStep("upload");
          }}
        />
      )}

      {step === "generated" && generated && check && (
        <GeneratedReviewStep
          manifest={{ ...generated, questions: buildManifest().questions }}
          check={check}
          model={generatedModel}
          estimated={triage?.estimated_questions ?? 0}
          shortfallAccepted={shortfallAccepted}
          promptGenerated={promptParts?.generated ?? null}
          promptAppended={promptParts?.appended ?? null}
          promptValue={promptValue}
          onPromptChange={(next) => {
            // An edit after a download is unsaved again, so the leave guard re-arms.
            setPromptValue(next);
            setSaved(false);
          }}
          onPromptRestore={() => setPromptValue(promptParts?.generated ?? "")}
          running={running}
          onBack={() => setStep("interview")}
          onDownload={() => downloadGenerated()}
          onRun={() => void runGenerated()}
        />
      )}

      {step === "inspecting" && (
        <div className="answer-running" aria-live="polite">
          <Spinner label={`Reading ${fileName}…`} />
          <p className="u-text--muted p-text--small">
            This runs as a background operation — you can track or cancel it from the operations
            indicator in the top bar.
          </p>
        </div>
      )}

      {step === "columns" && tables.length > 0 && (
        <ColumnStep
          tables={tables}
          selectedTable={selectedTable}
          setSelectedTable={setSelectedTable}
          selectedColumn={selectedColumn}
          setSelectedColumn={setSelectedColumn}
          minLength={minLength}
          setMinLength={setMinLength}
          onBack={onCancel}
          onContinue={() => void extractColumn()}
        />
      )}

      {step === "extracting" && (
        <div className="answer-running" aria-live="polite">
          <Spinner label="Extracting questions from the chosen column…" />
          <p className="u-text--muted p-text--small">
            This runs as a background operation — you can track or cancel it from the operations
            indicator in the top bar.
          </p>
        </div>
      )}

      {step === "review" && (
        <ReviewStep
          questions={questions}
          setQuestions={setQuestions}
          selectedCount={selectedCount}
          onBack={() => setStep(tables.length > 0 ? "columns" : "upload")}
          onContinue={() => setStep("configure")}
        />
      )}

      {step === "configure" && (
        <div className="answer-wizard__configure">
          {bases.length > 0 && (
            <div className="kb-selector">
              <span className="kb-selector__label">Knowledge bases:</span>
              {shownBases.map((b) => (
                <button
                  key={b.name}
                  type="button"
                  className={`p-chip u-no-margin--bottom ${
                    activeBases.includes(b.name) ? "p-chip--positive" : ""
                  }`}
                  onClick={() =>
                    setActiveBases((prev) =>
                      prev.includes(b.name) ? prev.filter((x) => x !== b.name) : [...prev, b.name]
                    )
                  }
                >
                  <span className="p-chip__value">{b.name}</span>
                  {warnState(b.subscription) && <SubscriptionChipSuffix state={warnState(b.subscription)!} />}
                </button>
              ))}
            </div>
          )}
          <SubscriptionBanner warnings={baseWarnings(activeBases, shownBases)} output="answers" />

          <div className="p-form__group answer-flow__temp">
            <label htmlFor="build-temp">Temperature</label>
            <input
              id="build-temp"
              type="number"
              min={0}
              max={2}
              step={0.1}
              value={temperature}
              onChange={(e) => setTemperature(Number(e.target.value))}
            />
          </div>

          <div className="p-form__group">
            <label htmlFor="manifest-name">Manifest name</label>
            <input
              id="manifest-name"
              type="text"
              value={manifestName}
              onChange={(e) => setManifestName(e.target.value)}
            />
          </div>

          <div className="answer-wizard__actions">
            <button type="button" className="p-button--base u-no-margin--bottom" onClick={() => setStep("review")}>
              Back
            </button>
            <button type="button" className="p-button u-no-margin--bottom" onClick={downloadManifest}>
              Download manifest
            </button>
            <button
              type="button"
              className="p-button--positive u-no-margin--bottom"
              onClick={() => void doRun()}
              disabled={running || selectedCount === 0}
            >
              {running ? (
                <>
                  <i className="p-icon--spinner u-animation--spin" aria-hidden="true" /> Running…
                </>
              ) : (
                "Run batch"
              )}
            </button>
          </div>
        </div>
      )}
    </section>

    {confirmCancel && (
      <ConfirmModal
        title={step === "extracting" ? "Cancel extraction" : "Cancel"}
        confirmLabel={step === "extracting" ? "Cancel extraction" : "Cancel reading"}
        busy={cancelBusy}
        onConfirm={() => void cancelBuild()}
        onClose={() => setConfirmCancel(false)}
      >
        {/* Phase-appropriate copy: no batch has run, so nothing meaningful is
            lost — do not use the batch-run "progress will be lost" warning. */}
        {step === "extracting" ? (
          <p>Stop extracting questions from this column? You can pick a column again.</p>
        ) : (
          <p>Stop reading this document? You can upload it again.</p>
        )}
      </ConfirmModal>
    )}
    </>
  );
}

// WizardSteps is the slim step indicator. The current step is bold via text
// emphasis only — no brand-orange accent in content (foundation §1).
function WizardSteps({
  step,
  tabular,
  analysis,
}: {
  step: WizardStep;
  tabular: boolean;
  analysis: boolean;
}) {
  // The analysis path replaces the extraction steps rather than layering on them, so a
  // column-selection step and an interview are never both shown.
  const items: { key: WizardStep; label: string }[] = analysis
    ? [
        { key: "upload", label: "1. Upload" },
        { key: "triage", label: "2. Review document" },
        { key: "interview", label: "3. Answer style" },
        { key: "generated", label: "4. Review & run" },
      ]
    : // Free-text: Upload → Review → Configure. Tabular inserts "Choose column".
    tabular
    ? [
        { key: "upload", label: "1. Upload" },
        { key: "columns", label: "2. Choose column" },
        { key: "review", label: "3. Review questions" },
        { key: "configure", label: "4. Configure & run" },
      ]
    : [
        { key: "upload", label: "1. Upload" },
        { key: "review", label: "2. Review questions" },
        { key: "configure", label: "3. Configure & run" },
      ];
  // Map in-flight phases onto the nearest visible step.
  const currentKey: WizardStep =
    step === "inspecting"
      ? "upload"
      : step === "extracting"
        ? "columns"
        : step === "generating"
          ? "interview"
          : step;
  return (
    <ol className="answer-steps" aria-label="Build steps">
      {items.map((it) => (
        <li
          key={it.key}
          className={`answer-steps__item ${it.key === currentKey ? "is-current" : ""}`}
          aria-current={it.key === currentKey ? "step" : undefined}
        >
          {it.label}
        </li>
      ))}
    </ol>
  );
}

// ReviewStep renders the editable candidate-question list with a sticky footer
// showing the selection count.
function ReviewStep({
  questions,
  setQuestions,
  selectedCount,
  onBack,
  onContinue,
}: {
  questions: EditableQuestion[];
  setQuestions: React.Dispatch<React.SetStateAction<EditableQuestion[]>>;
  selectedCount: number;
  onBack: () => void;
  onContinue: () => void;
}) {
  const toggle = (idx: number) =>
    setQuestions((prev) => prev.map((q, i) => (i === idx ? { ...q, selected: !q.selected } : q)));
  const edit = (idx: number, text: string) =>
    setQuestions((prev) => prev.map((q, i) => (i === idx ? { ...q, question: text } : q)));
  const add = () =>
    setQuestions((prev) => [
      ...prev,
      { id: String(prev.length + 1), question: "", selected: true },
    ]);

  return (
    <div className="answer-wizard__review">
      <ul className="answer-questions">
        {questions.map((q, i) => (
          <li key={i} className="answer-questions__row">
            <label className="p-checkbox answer-questions__check">
              <input
                type="checkbox"
                className="p-checkbox__input"
                checked={q.selected}
                onChange={() => toggle(i)}
                aria-label={`Include question ${i + 1}`}
              />
              <span className="p-checkbox__label" />
            </label>
            <textarea
              className="answer-questions__text"
              value={q.question}
              rows={Math.max(1, Math.ceil((q.question.length || 1) / 80))}
              onChange={(e) => edit(i, e.target.value)}
              aria-label={`Question ${i + 1}`}
            />
          </li>
        ))}
      </ul>

      <button type="button" className="p-button u-no-margin--bottom" onClick={add}>
        Add a question
      </button>

      <div className="answer-questions__footer">
        <span className="u-text--muted p-text--small">
          {selectedCount} of {questions.length} question{questions.length === 1 ? "" : "s"} selected
        </span>
        <div className="answer-wizard__actions">
          <button type="button" className="p-button--base u-no-margin--bottom" onClick={onBack}>
            Back
          </button>
          <button
            type="button"
            className="p-button--positive u-no-margin--bottom"
            onClick={onContinue}
            disabled={selectedCount === 0}
          >
            Continue
          </button>
        </div>
      </div>
    </div>
  );
}

// ColumnStep lets the user choose which column holds the questions (with the
// heuristic's suggestion preselected), the table when there is more than one,
// and a minimum cell length. It runs pass 2 on continue.
function ColumnStep({
  tables,
  selectedTable,
  setSelectedTable,
  selectedColumn,
  setSelectedColumn,
  minLength,
  setMinLength,
  onBack,
  onContinue,
}: {
  tables: BuildTable[];
  selectedTable: number;
  setSelectedTable: (i: number) => void;
  selectedColumn: number;
  setSelectedColumn: (i: number) => void;
  minLength: number;
  setMinLength: (n: number) => void;
  onBack: () => void;
  onContinue: () => void;
}) {
  const table = tables[selectedTable] ?? tables[0];

  return (
    <div className="answer-wizard__columns">
      {tables.length > 1 && (
        <div className="p-form__group">
          <label htmlFor="build-table">Sheet / table</label>
          <select
            id="build-table"
            value={selectedTable}
            onChange={(e) => {
              const t = Number(e.target.value);
              setSelectedTable(t);
              // Reset the column to the new table's suggested column.
              const sug = tables[t]?.columns.find((c) => c.suggested);
              setSelectedColumn(sug ? sug.index : 0);
            }}
          >
            {tables.map((t, i) => (
              <option key={i} value={i}>
                {t.name} ({t.row_count} row{t.row_count === 1 ? "" : "s"})
              </option>
            ))}
          </select>
        </div>
      )}

      <fieldset className="answer-columns">
        <legend className="p-form__label">Which column holds the questions?</legend>
        <p className="u-text--muted p-text--small">
          The first row is treated as a header. Pick the column with the question text.
        </p>
        {table.columns.map((c) => {
          const header = table.header[c.index] || `Column ${c.index + 1}`;
          return (
            <label key={c.index} className="answer-columns__option">
              <input
                type="radio"
                name="question-column"
                className="p-radio__input"
                checked={selectedColumn === c.index}
                onChange={() => setSelectedColumn(c.index)}
              />
              <span className="answer-columns__body">
                <span className="answer-columns__header">
                  {header}
                  {c.suggested && <span className="answer-columns__suggested"> · suggested</span>}
                </span>
                <span className="answer-columns__samples u-text--muted p-text--small">
                  {c.sample && c.sample.length > 0
                    ? c.sample.join(" · ")
                    : "(no sample values)"}
                </span>
              </span>
            </label>
          );
        })}
      </fieldset>

      <div className="p-form__group answer-flow__temp">
        <label htmlFor="min-length">Minimum characters</label>
        <input
          id="min-length"
          type="number"
          min={0}
          step={1}
          value={minLength}
          onChange={(e) => setMinLength(Number(e.target.value))}
        />
      </div>
      <p className="u-text--muted p-text--small">
        Skip cells shorter than this — lower it if short questions are missed.
      </p>

      <div className="answer-wizard__actions">
        <button type="button" className="p-button--base u-no-margin--bottom" onClick={onBack}>
          Back
        </button>
        <button
          type="button"
          className="p-button--positive u-no-margin--bottom"
          onClick={onContinue}
        >
          Continue
        </button>
      </div>
    </div>
  );
}

// readQuestions pulls the extracted candidate questions from the build
// operation's metadata.questions (buildQuestionJSON shape).
function readQuestions(metadata: Record<string, unknown>): BuildQuestion[] {
  const raw = metadata?.questions;
  if (!Array.isArray(raw)) return [];
  return raw
    .filter((q): q is BuildQuestion => typeof q === "object" && q !== null && "question" in q)
    .map((q) => ({
      id: typeof q.id === "string" ? q.id : "",
      question: String(q.question ?? ""),
      source: typeof q.source === "string" ? q.source : undefined,
    }));
}
