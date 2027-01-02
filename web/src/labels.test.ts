import { date } from "@cplieger/ui/format";
import { describe, expect, it } from "vitest";

import {
  activityKindLabel,
  ACTIONS,
  arrFailureText,
  arrLabel,
  ARRS,
  failureLabel,
  MAY_HAVE_RUN,
  componentLabel,
  errorCodeLabel,
  errorLabel,
  type ErrorAnswer,
  type ErrorCode,
  feedWithheldLabel,
  grabSourceLabel,
  grabStateLabel,
  harvestLatchLabel,
  healthStateLabel,
  logFormatLabel,
  logLevelLabel,
  matchedByLabel,
  numberingLabel,
  openCheckLabel,
  passKindLabel,
  passPhaseLabel,
  placeCauseLabel,
  prowlarrClassLabel,
  runOutcomeLabel,
  secretStateLabel,
  tagStateLabel,
  VERDICTS,
} from "./labels.js";
import openapi from "../../internal/wirespec/openapi.gen.json";
import type { ArrFailure } from "./api/types.gen.js";
import { ERROR_CODES } from "./api/client.gen.js";
import {
  ACTION_LABELS,
  HIDDEN_REASON_LABELS,
  LAST_CHANGE_LABELS,
  RELEASE_NOTE_LABELS,
  SCOPE_LABELS,
  VERDICT_LABELS,
} from "./labels.gen.js";
import { AUTH_REASONS } from "./reasons.gen.js";

interface Schema {
  enum?: string[];
}
const schemas = (openapi as { components: { schemas: Record<string, Schema> } }).components.schemas;
const enums = new Map(
  Object.entries(schemas).flatMap(([name, s]) =>
    s.enum === undefined ? [] : [[name, s.enum] as const],
  ),
);

// Each StringEnum the client shows has one label function. The rest name where their words come from.
const LABELLED: Record<string, (v: never) => string> = {
  Action: (v) => ACTION_LABELS[v],
  ActivityKind: activityKindLabel,
  Arr: arrLabel,
  ComponentKind: (v) => componentLabel(v, "sonarr"),
  FeedWithheld: feedWithheldLabel,
  GrabSource: grabSourceLabel,
  GrabState: grabStateLabel,
  HarvestLatch: harvestLatchLabel,
  HealthState: healthStateLabel,
  HiddenReason: (v) => HIDDEN_REASON_LABELS[v],
  LastChange: (v) => LAST_CHANGE_LABELS[v],
  LogFormat: logFormatLabel,
  LogLevel: logLevelLabel,
  MatchedBy: matchedByLabel,
  Numbering: numberingLabel,
  OpenCheck: openCheckLabel,
  PassKind: passKindLabel,
  PassPhase: passPhaseLabel,
  PlaceCause: placeCauseLabel,
  ProwlarrClass: prowlarrClassLabel,
  ReleaseNote: (v) => RELEASE_NOTE_LABELS[v],
  RunOutcome: runOutcomeLabel,
  Scope: (v) => SCOPE_LABELS[v],
  SecretState: secretStateLabel,
  TagState: tagStateLabel,
  Verdict: (v) => VERDICT_LABELS[v],
};
const UNLABELLED = new Map([
  ["ArrFailureCode", "worded by arrFailureText"],
  ["UnreachableCause", "the server's sentence beside it says it"],
  ["CallCause", "the server's sentence beside it says it"],
  ["ArrFailureReason", "worded by arrFailureText"],
  ["GateHealth", "its words need the upstream's name and the gate's end: the status blocks"],
  [
    "GateDisable",
    "its words need the key's name and the answer that turned it off: the status blocks",
  ],
  ["Level", "how bad a condition of the ways in is; the status page words the condition itself"],
  ["GateCode", "its words need the upstream's name and the gate's end: the status blocks"],
  ["KeyVerdict", "its words need the key's name and its wait's end: the Credentials block"],
  ["CancelState", "the cancel answer's bookkeeping; the pass's run row words its outcome"],
  ["Effect", "what the app leaves alone until a setting is confirmed; no page shows it"],
  ["BackupCondition", "a code of the store's conditions; no page shows the backups yet"],
  ["BackupOutcome", "how a restore went; no page shows the backups yet"],
  ["Refused", "why a backup does not fit; no page shows the backups yet"],
  ["Replacer", "what replaced an earlier state; no page shows the backups yet"],
  ["Trouble", "why a backup was not made; no page shows the backups yet"],
  ["Why", "what a backup was made for; no page shows the backups yet"],
  ["StartKind", "a request body's kind, sent and never shown"],
  ["LibraryFilter", "a list query's value, sent as the address holds it"],
  ["ReleaseStatus", "a list query's value, sent as the address holds it"],
  ["SeaDexFilter", "a list query's value, sent as the address holds it"],
  ["TrackerFilter", "a list query's value, sent as the address holds it"],
  ["SinceMark", "a list query's value, sent as the address holds it"],
  ["ActivityFilter", "a list query's value, sent as the address holds it"],
  ["NeedFilter", "a list query's value, sent as the address holds it"],
  ["SeenFilter", "a list query's value, sent as the address holds it"],
  ["Flag", "a list query's value, sent as the address holds it"],
  ["Only", "a list query's value, sent as the address holds it"],
  ["LibrarySort", "a list query's value, sent as the address holds it"],
  ["LogOrder", "a list query's value, sent as the address holds it"],
  ["ExportFormat", "an export link's query value, sent as the link holds it"],
  ["FactKind", "how a fact of a condition is written; no page shows it"],
  ["RangeUnit", "a field error's range unit, read with its bounds and never shown alone"],
  ["CopyShape", "the copy row's union tag, never shown"],
  ["Column", "a choice of the display settings, worded by their page"],
  ["Surface", "a choice of the filters, worded by their page"],
  ["GrabState", "its words need the record's times and counts: the grab screens' table"],
  ["NoticeKind", "its words need the notice's date and keys: the status menu's Notices"],
  ["DismissalOutcome", "a bulk write's per-item result, counted by the screen that sent it"],
  ["ConnectionOutcome", "the connection test's union tag; its words are the test's status line"],
  [
    "ConnectionReason",
    "its words need the arr's name and its failure: the connection test's status line",
  ],
  [
    "ArrAPI",
    "shown as the arr answered it, beside the version, in the connection test's status line",
  ],
]);

describe("labels", () => {
  it("cover every StringEnum of the wire", () => {
    expect(new Set([...Object.keys(LABELLED), ...UNLABELLED.keys()])).toEqual(
      new Set(enums.keys()),
    );
  });

  for (const [name, label] of Object.entries(LABELLED)) {
    it(`give every ${name} value its own non-empty label`, () => {
      const values = enums.get(name) ?? [];
      const words = values.map((v) => label(v as never));
      expect(words.every((w) => w.trim() !== "")).toBe(true);
      expect(new Set(words).size).toBe(values.length);
    });
  }

  it("give every code a row answers its own non-empty label", () => {
    const codes = Object.keys(ERROR_CODES) as ErrorCode[];
    const words = codes.map((c) => errorCodeLabel(c));
    expect(words.every((w) => typeof w === "string" && w.trim() !== "")).toBe(true);
    expect(new Set(words).size).toBe(codes.length);
  });

  it("give every code a failure carries, a row's or reactive's own, its own non-empty label", () => {
    const reactiveCodes = [
      "network",
      "timeout",
      "redirect",
      "unexpected",
      "decode",
      "invalid",
      "replay_window_ended",
    ];
    const codes = [...Object.keys(ERROR_CODES), ...reactiveCodes];
    expect(new Set(codes).size).toBe(codes.length);
    const words = codes.map((c) => failureLabel(c));
    expect(words.every((w) => typeof w === "string" && w.trim() !== "")).toBe(true);
    expect(new Set(words).size).toBe(codes.length);
    expect(words).not.toContain(MAY_HAVE_RUN);
  });

  it("word an unknown store commit as a save that may have happened before a restart", () => {
    expect(errorCodeLabel("outcome_unknown")).toBe(
      "It may have been saved. seadex-scout is restarting: check the result once it is back before you send it again.",
    );
    expect(failureLabel("outcome_unknown")).toBe(errorCodeLabel("outcome_unknown"));
  });

  it("have no failure label for a code outside both tables", () => {
    expect(failureLabel("zz_unlisted")).toBeUndefined();
    expect(failureLabel("constructor")).toBeUndefined();
    expect(failureLabel(undefined)).toBeUndefined();
  });

  it("list the verdicts, actions and arrs in the wire's order", () => {
    expect(VERDICTS).toEqual(enums.get("Verdict"));
    expect(ACTIONS).toEqual(enums.get("Action"));
    expect(ARRS).toEqual(enums.get("Arr"));
  });

  it("use the verdict and action words", () => {
    expect(VERDICT_LABELS.have_best).toBe("On the SeaDex best");
    expect(VERDICT_LABELS.have_unlisted).toBe("Not a SeaDex release");
    expect(VERDICT_LABELS.no_file).toBe("Not downloaded");
    expect(ACTION_LABELS.mixed_group_manual).toBe("Check by hand: several groups");
    expect(ACTION_LABELS.none_at_best).toBe("Nothing to do: on the best");
    expect(ACTION_LABELS.none_unobtainable).toBe(
      "Nothing to do: the better release is on a tracker the app cannot announce",
    );
  });
});

describe("arrFailureText", () => {
  const sonarr = (f: ArrFailure): string => arrFailureText("sonarr", f);

  it("says a 401 and a 403 in the server's sentence, with the arr's text of a 403", () => {
    expect(
      sonarr({
        code: "arr_unauthorized",
        status: 401,
        sentence: "The server does not accept the key or the sign-in.",
      }),
    ).toBe("Sonarr answered 401. The server does not accept the key or the sign-in.");
    expect(
      arrFailureText("radarr", {
        code: "arr_unauthorized",
        status: 403,
        sentence: "The server does not allow this.",
        detail: "blocked by proxy rule",
      }),
    ).toBe("Radarr answered 403. The server does not allow this: blocked by proxy rule");
  });

  it("words each unsupported reason as a clause of its own, naming no library", () => {
    const cases: [ArrFailure, string][] = [
      [
        { code: "arr_unsupported", reason: "v5_unreachable", current: "v5" },
        "Sonarr cannot be read: it announces API v5 but /api/v5 answers 404: let /api/v5 through the reverse proxy",
      ],
      [
        { code: "arr_unsupported", reason: "v5_unreachable", version: "5.0.1" },
        "Sonarr cannot be read: version 5.0.1 answers only over /api/v3, and seadex-scout reads Sonarr 5 and later over /api/v5: let /api/v5 through the reverse proxy",
      ],
      [
        { code: "arr_unsupported", reason: "unsupported_version", version: "3.0.10" },
        "Sonarr cannot be read: version 3.0.10 is not supported: seadex-scout reads Sonarr 4 and later",
      ],
      [
        { code: "arr_unsupported", reason: "unknown_generation", current: "v6" },
        "Sonarr cannot be read: it announces API v6, which seadex-scout cannot read",
      ],
      [
        { code: "arr_unsupported", reason: "wrong_app", app: "Radarr" },
        "Sonarr cannot be read: the URL answers as Radarr, not Sonarr",
      ],
      [
        { code: "arr_unsupported", reason: "not_api" },
        "Sonarr cannot be read: the URL answers with a web page, not the Sonarr API: check its base path",
      ],
      [
        { code: "arr_unsupported", reason: "no_version_header" },
        "Sonarr cannot be read: its answers carry no X-Application-Version header: let the header through the reverse proxy",
      ],
      [
        { code: "arr_unsupported", reason: "unknown" },
        "Sonarr cannot be read: its API answered in a way seadex-scout does not recognise",
      ],
    ];
    for (const [failure, words] of cases) {
      expect(sonarr(failure)).toBe(words);
      expect(sonarr(failure)).not.toContain("arrapi");
    }
    expect(new Set(cases.map(([f]) => (f.code === "arr_unsupported" ? f.reason : null))).size).toBe(
      7,
    );
  });

  it("says a call that failed in the server's sentence", () => {
    expect(
      sonarr({
        code: "arr_unreachable",
        cause: "refused",
        sentence: "Nothing answers at the server's address and port.",
      }),
    ).toBe("The call to Sonarr failed. Nothing answers at the server's address and port.");
    expect(
      sonarr({
        code: "arr_unreachable",
        cause: "redirect",
        sentence: "The server points to another address, and this app follows none.",
        detail: "https://auth.example",
      }),
    ).toBe(
      "The call to Sonarr failed. The server points to another address, and this app follows none: https://auth.example",
    );
  });

  it("names the caller's deadline when it passed", () => {
    const sentence = "No answer came in time.";
    expect(sonarr({ code: "arr_timeout", sentence, deadline_ms: 10_000 })).toBe(
      "The call to Sonarr failed. No answer came in time: the limit was 10 s",
    );
    expect(sonarr({ code: "arr_timeout", sentence })).toBe(
      "The call to Sonarr failed. No answer came in time.",
    );
  });

  it("gives the arr's text of a status that is not temporary", () => {
    const sentence = "The server is not available at the moment.";
    expect(
      sonarr({ code: "arr_status", status: 503, transient: true, sentence, detail: "x" }),
    ).toBe("Sonarr answered 503. The server is not available at the moment.");
    expect(sonarr({ code: "arr_status", status: 400, transient: false, detail: "bad id" })).toBe(
      "Sonarr answered 400: bad id",
    );
  });

  it("words the version change and an unreadable answer", () => {
    expect(sonarr({ code: "arr_changed" })).toBe(
      "Sonarr changed version during the read; the next read detects it again",
    );
    expect(sonarr({ code: "arr_bad_answer" })).toBe("Sonarr's answer could not be read");
    expect(sonarr({ code: "arr_bad_answer", sentence: "The answer is larger than allowed." })).toBe(
      "Sonarr's answer could not be read. The answer is larger than allowed.",
    );
  });

  it("words a walk's episode budget with its own counts", () => {
    expect(sonarr({ code: "arr_episodes_failed", failed: 5, kept: 40 })).toBe(
      "Sonarr's episode reads failed for 5 of 40 series, so this read was not used",
    );
    expect(sonarr({ code: "arr_episodes_failed", failed: 3, kept: 3 })).toBe(
      "Sonarr's episode reads failed for 3 of 3 series, so this read was not used",
    );
    expect(sonarr({ code: "arr_episodes_failed" })).toBe(
      "Sonarr's episode reads failed, so this read was not used",
    );
  });

  it("words each refusal by the arr's gate, saying nothing was sent", () => {
    expect(sonarr({ code: "arr_not_sent", reason: "upstream_held" })).toBe(
      "Sonarr asked for a pause, so nothing was sent to it; it is asked again later",
    );
    expect(sonarr({ code: "arr_not_sent", reason: "upstream_cooling" })).toBe(
      "Sonarr failed several times in a row, so the scout's own reads of it pause until later",
    );
    expect(sonarr({ code: "arr_not_sent", reason: "upstream_credential_wait" })).toBe(
      "Sonarr's API key was refused (401), so the scout waits until later before sending it again",
    );
    expect(sonarr({ code: "arr_not_sent", reason: "upstream_credential_disabled" })).toBe(
      "Sonarr's API key was refused, so the scout stopped sending it: run Test connection or save a new key in Settings",
    );
    expect(sonarr({ code: "arr_not_sent", reason: "key_missing" })).toBe(
      "seadex-scout has no API key it can use for Sonarr, so nothing was sent to it: save the key in Settings",
    );
    expect(sonarr({ code: "arr_not_sent", reason: "destination_refused" })).toBe(
      "the request would have gone outside the Sonarr URL saved in Settings, so it was not sent",
    );
    expect(sonarr({ code: "arr_not_sent", reason: "unknown" })).toBe(
      "seadex-scout did not send this request to Sonarr",
    );
    expect(arrFailureText("radarr", { code: "arr_not_sent", reason: "upstream_held" })).toBe(
      "Radarr asked for a pause, so nothing was sent to it; it is asked again later",
    );
  });

  it("words a refusal's end as the time it ends", () => {
    const until = "2026-12-14T14:05:00Z";
    const at = date(new Date(until), "near");
    expect(sonarr({ code: "arr_not_sent", reason: "upstream_held", until })).toBe(
      `Sonarr asked for a pause, so nothing was sent to it; it is asked again after ${at}`,
    );
    expect(sonarr({ code: "arr_not_sent", reason: "upstream_cooling", until })).toBe(
      `Sonarr failed several times in a row, so the scout's own reads of it pause until ${at}`,
    );
    expect(sonarr({ code: "arr_not_sent", reason: "upstream_credential_wait", until })).toBe(
      `Sonarr's API key was refused (401), so the scout waits until ${at} before sending it again`,
    );
  });

  it("words a reason that belongs to another class as an unknown one", () => {
    expect(sonarr({ code: "arr_not_sent", reason: "wrong_app" })).toBe(
      "seadex-scout did not send this request to Sonarr",
    );
    expect(sonarr({ code: "arr_unsupported", reason: "upstream_held" })).toBe(
      sonarr({ code: "arr_unsupported", reason: "unknown" }),
    );
  });
});

describe("errorLabel", () => {
  const env = (over: Partial<ErrorAnswer>): ErrorAnswer => ({
    code: "bad_body",
    message: "server text the client never shows",
    remediation: "server advice the client never shows",
    request_id: "req-1",
    ...over,
  });

  it("falls back to the code's label for a reason in no list", () => {
    expect(errorLabel(env({ reason: "provider_error:invalid_scope" }))).toBe(
      errorCodeLabel("bad_body"),
    );
    expect(errorLabel(env({ reason: "zz_unlisted" }))).toBe(errorCodeLabel("bad_body"));
  });

  it("prefers an exact reason's message, then a tail's, over the code's", () => {
    expect(errorLabel(env({ reason: "session_gone" }))).not.toBe(errorCodeLabel("bad_body"));
    const tooLong = errorLabel(env({ reason: "label_too_long" }));
    expect(tooLong).not.toBe(errorCodeLabel("bad_body"));
    expect(errorLabel(env({ reason: "display_name_too_long" }))).toBe(tooLong);
    expect(errorLabel(env({ reason: "label_disallowed_character" }))).not.toBe(
      errorCodeLabel("bad_body"),
    );
  });

  it("never shows the server's error text", () => {
    expect(errorLabel(env({}))).not.toContain("server text");
  });
});

describe("errorLabel over access's fixed reasons", () => {
  const env = (reason: string): ErrorAnswer => ({
    code: "auth_required",
    message: "server text",
    remediation: "server advice",
    request_id: "req-1",
    reason,
  });
  const codeWords = errorCodeLabel("auth_required");
  const ownWords = [
    "session_gone",
    "enable_without_second_factor",
    "owner_needs_break_glass",
    "full_sign_in",
  ];
  const tails = ["_too_long", "_disallowed_character"];

  it("gives words of their own only to reasons access sends", () => {
    for (const r of ownWords) {
      expect(AUTH_REASONS, r).toContain(r);
      expect(errorLabel(env(r)), r).not.toBe(codeWords);
    }
    for (const tail of tails) {
      expect(
        AUTH_REASONS.some((r) => r.endsWith(tail)),
        tail,
      ).toBe(true);
    }
  });

  it("resolves every other fixed reason to its code's label", () => {
    const plain = AUTH_REASONS.filter(
      (r) => !ownWords.includes(r) && !tails.some((tail) => r.endsWith(tail)),
    );
    expect(plain.length).toBeGreaterThan(0);
    for (const r of plain) {
      expect(errorLabel(env(r)), r).toBe(codeWords);
    }
  });
});

describe("access's codes and reasons at the pinned tag", () => {
  it("name a cookie-only route's refusal person_required", () => {
    const codes = Object.keys(ERROR_CODES);
    expect(codes).toContain("person_required");
    expect(codes).not.toContain("auth_session_required");
    expect(codes).not.toContain("break_glass_missing");
  });

  it("hold no re-enable reason", () => {
    expect(AUTH_REASONS).not.toContain("reenable_needs_other_method");
  });
});
