import { date } from "@cplieger/ui/format";

import type {
  Action,
  ActivityKind,
  Arr,
  ArrFailure,
  ComponentKind,
  Envelope,
  FeedWithheld,
  GrabSource,
  GrabState,
  HarvestLatch,
  HealthState,
  HiddenReason,
  LastChange,
  LogLevel,
  MatchedBy,
  Numbering,
  OfferVerdict,
  OpenCheck,
  PassKind,
  PassPhase,
  PlaceCause,
  ProwlarrClass,
  RunOutcome,
  Scope,
  SearchNote,
  SecretState,
  TagState,
  UnreachableCause,
  Verdict,
} from "./api/types.gen.js";
import type { ERROR_CODES } from "./api/client.gen.js";
import {
  ACTION_LABELS,
  ARR_LABELS,
  HIDDEN_REASON_LABELS,
  LAST_CHANGE_LABELS,
  VERDICT_LABELS,
} from "./labels.gen.js";

// Each table is a mapped type over its union, so a code added to the wire fails tsc here first.
type Labels<T extends string> = Readonly<Record<T, string>>;

// The generated tables keep the wire's enum order, which VERDICTS, ACTIONS and ARRS read.
export const VERDICTS = Object.keys(VERDICT_LABELS) as readonly Verdict[];
export const ACTIONS = Object.keys(ACTION_LABELS) as readonly Action[];
export const ARRS = Object.keys(ARR_LABELS) as readonly Arr[];

export const verdictLabel = (v: Verdict): string => VERDICT_LABELS[v];
export const actionLabel = (v: Action): string => ACTION_LABELS[v];
export const arrLabel = (v: Arr): string => ARR_LABELS[v];

const ACTIVITY_KIND: Labels<ActivityKind> = {
  pass: "Check",
  grab: "Grab",
};
export const activityKindLabel = (v: ActivityKind): string => ACTIVITY_KIND[v];

const COMPONENT: Labels<Exclude<ComponentKind, "arr" | "arr_watch">> = {
  scout: "Scout",
  seadex: "SeaDex",
  anilist: "AniList",
  mapping: "animap mapping",
  indexer: "Indexer",
  prowlarr: "Prowlarr indexers",
  store: "Store",
  credentials: "Credentials",
  access: "Access",
};
/** `arr` names the arr for the two per-arr kinds and is ignored for the rest. */
export function componentLabel(kind: ComponentKind, arr: Arr): string {
  if (kind === "arr") {
    return arrLabel(arr);
  }
  if (kind === "arr_watch") {
    return `${arrLabel(arr)} status reads`;
  }
  return COMPONENT[kind];
}

/** Every code a row of the API answers. */
export type ErrorCode = keyof typeof ERROR_CODES;

const ERROR_CODE: Labels<ErrorCode> = {
  outcome_unknown:
    "It may have been saved. seadex-scout is restarting: check the result once it is back before you send it again.",
  store_unavailable: "seadex-scout is restarting. Try again once it is back.",
  store_damaged: "seadex-scout's store is damaged",
  store_full: "The disk is full, so nothing was saved. Free some space, then try again.",
  stale_version: "This changed since you loaded it. Reload to see the current version.",
  if_match_required: "This save did not say which version it changes. Reload and save again.",
  if_match_invalid: "This save named a version seadex-scout cannot read. Reload and save again.",
  wire_mismatch: "This page is out of date. Reload to update it.",
  account_mismatch: "The signed-in account changed since this page loaded, so nothing was saved",
  bad_body: "The request was not valid",
  invalid_body: "Some values are not valid",
  unsupported_media_type: "The request was not in a form seadex-scout accepts",
  bad_query: "The address holds a value seadex-scout does not accept",
  invalid_path: "The address names something seadex-scout does not know",
  cursor_invalid: "The list moved on. Reload it.",
  sealing_key_unavailable: "seadex-scout cannot page this list right now. Try again shortly.",
  body_too_large: "The request was too large",
  upload_over_cap: "The file is too large",
  idempotency_key_unsupported: "The request carried a header seadex-scout does not take here",
  http11_required: "This needs a connection seadex-scout can stream over. Check the reverse proxy.",
  rate_limited: "Too many requests at once. Wait a moment and try again.",
  held_limit: "Too many live connections are open. Close a tab, or wait.",
  not_found: "Not found",
  method_not_allowed: "seadex-scout does not accept this request here",
  internal_error: "Something went wrong in seadex-scout",
  internal_not_run: "Something went wrong in seadex-scout before it ran this, so nothing changed",
  host_not_allowed: "seadex-scout does not answer on this address",
  loopback_only: "This works only on the server itself",
  non_canonical_path: "The address is not written the way seadex-scout takes it",
  forwarded_proto_required:
    "The reverse proxy does not say that it was asked over HTTPS. Set it to send X-Forwarded-Proto.",
  cross_origin_refused: "This request came from another site and was refused",
  auth_required: "Sign in to continue",
  auth_session_expired: "Your session ended. Sign in again.",
  auth_invalid_credentials: "Those sign-in details were not accepted",
  auth_mixed_credentials: "This request was signed in two ways at once. Use one.",
  auth_key_invalid: "This API key is unknown, revoked or expired",
  auth_right_required: "This needs a right that your account or this API key does not have",
  auth_forbidden: "This is not allowed",
  accounts_unavailable: "Nobody can sign in right now. The log says why.",
  person_required: "This needs a signed-in browser session",
  auth_recent_auth_required: "Sign in again to make this change",
  auth_https_required: "This works only at the HTTPS address",
  queue_full: "Too many checks are waiting. Try again when one finishes.",
  cooldown_active: "This ran moments ago. Wait a few seconds and try again.",
  job_running: "That check is already running or waiting.",
  pass_not_found: "That check has already finished",
  pass_publishing: "That check is saving its results and cannot be cancelled",
  duplicate_item: "The same copy is listed twice",
  bad_release_key: "This copy's release key is not valid. Reload the entry.",
  feed_key_invalid: "That feed key is not valid",
  feed_key_name_taken: "Another feed key already has this name",
  overrides_invalid: "That overrides file is not valid",
  overrides_too_large: "That overrides file is too large",
  override_not_found: "This entry has no correction any more",
  nothing_to_dismiss: "This copy has nothing to dismiss",
  finding_changed: "SeaDex's proposal for this copy changed since you loaded it",
  address_malformed: "Write the address in full, such as https://nas.example:8989/sonarr",
  address_scheme: "The address has to begin with https:// or http://",
  address_user_info:
    "Take the user name and password out of the address, and write any other @ as %40",
  address_host: "The address needs the name or the IP address of a server",
  address_port: "The port has to be a number from 1 to 65535",
  address_query: "The address must not hold a ? or a #",
  address_path: "The address must not hold a part that is . or .., a backslash or %2F",
  address_torznab_query: "Behind the ? there must be no key, no passkey, no space and no #",
  keep_days_needs_person:
    "Only a person can keep finished checks for a shorter time, since that deletes the older ones.",
  secret_in_the_open: "This would keep a secret as plain text",
  settings_file_foreign: "This file is not from this version of seadex-scout",
  right_missing: "These settings hold something you have no right to",
};
export const errorCodeLabel = (v: ErrorCode): string => ERROR_CODE[v];

// reactive's codes for a transport or replay failure, which no row of the API answers;
// its programming-error codes keep their message.
const CLIENT_CODE = {
  network: "seadex-scout could not be reached. Check the connection.",
  timeout: "seadex-scout did not answer in time",
  redirect: "The request was redirected, so it was not sent on. Check the reverse proxy.",
  unexpected: "The answer did not come from seadex-scout. Check the reverse proxy.",
  decode: "seadex-scout's answer could not be read. Reload to update this page.",
  invalid: "This page could not send the request. Reload to update it.",
  replay_window_ended:
    "Too much time has passed to resend this safely. Reload to see whether it ran.",
} as const;

/** The doubt line of a failure whose write may have run. */
export const MAY_HAVE_RUN = "It may have run: check before you send it again.";

/** The words for a failure's code, a row's or reactive's own; undefined for any other code. */
export function failureLabel(code: string | undefined): string | undefined {
  if (code === undefined) {
    return undefined;
  }
  if (Object.hasOwn(ERROR_CODE, code)) {
    return ERROR_CODE[code as ErrorCode];
  }
  if (Object.hasOwn(CLIENT_CODE, code)) {
    return CLIENT_CODE[code as keyof typeof CLIENT_CODE];
  }
  return undefined;
}

const FEED_WITHHELD: Labels<FeedWithheld> = {
  no_stated_run: "The mapping states no episode run",
  series_not_in_sonarr: "The series is not in Sonarr",
  no_mapping: "animap has no episode facts for it",
  filtered: "Hidden by your filter",
  unobtainable: "No tracker link the feed can serve",
};
export const feedWithheldLabel = (v: FeedWithheld): string => FEED_WITHHELD[v];

const GRAB_SOURCE: Labels<GrabSource> = {
  ui: "Web UI",
  feed: "RSS feed",
  arr: "The arr's own search",
};
export const grabSourceLabel = (v: GrabSource): string => GRAB_SOURCE[v];

const GRAB_STATE: Labels<GrabState> = {
  sending: "Sending",
  unconfirmed: "Not confirmed",
  refused: "Refused",
  not_seen: "Not grabbed",
  grabbed: "Grabbed",
  downloading: "Downloading",
  downloaded: "Downloaded, importing",
  import_blocked: "Import blocked",
  download_failed: "Download failed",
  not_in_queue: "Not in the queue",
  imported: "Imported",
  failed: "Failed",
  ignored: "Ignored",
};
export const grabStateLabel = (v: GrabState): string => GRAB_STATE[v];

const HEALTH_STATE: Labels<HealthState> = {
  ok: "OK",
  degraded: "Degraded",
  failing: "Failing",
  unknown: "Unknown",
  not_configured: "Not configured",
};
export const healthStateLabel = (v: HealthState): string => HEALTH_STATE[v];

export const hiddenReasonLabel = (v: HiddenReason): string => HIDDEN_REASON_LABELS[v];
export const lastChangeLabel = (v: LastChange): string => LAST_CHANGE_LABELS[v];

const MATCHED_BY: Labels<MatchedBy> = { mapping: "By mapping", title: "By title" };
export const matchedByLabel = (v: MatchedBy): string => MATCHED_BY[v];

const NUMBERING: Labels<Numbering> = { same: "Same numbering", differs: "Different numbering" };
export const numberingLabel = (v: Numbering): string => NUMBERING[v];

const OFFER_VERDICT: Labels<OfferVerdict> = {
  approved: "Approved",
  rejected: "Rejected",
  temporarily_rejected: "Temporarily rejected",
};
export const offerVerdictLabel = (v: OfferVerdict): string => OFFER_VERDICT[v];

const OPEN_CHECK: Labels<OpenCheck> = {
  same: "Checked: unchanged",
  updated: "Checked: updated",
  gone: "No longer in the arr",
  error: "Check failed",
};
export const openCheckLabel = (v: OpenCheck): string => OPEN_CHECK[v];

const PASS_KIND: Labels<PassKind> = {
  reconcile: "Full check",
  tick: "Quick check",
  reevaluate: "Re-evaluate",
  entry: "Entry re-check",
};
export const passKindLabel = (v: PassKind): string => PASS_KIND[v];

// Lower case: the status panel shows the phase after the pass's kind ("walking Radarr").
const PASS_PHASE: Labels<PassPhase> = {
  queued: "queued",
  started: "starting",
  probing: "checking SeaDex for changes",
  walking_sonarr: "walking Sonarr",
  walking_radarr: "walking Radarr",
  checking_mapping: "checking the animap mapping",
  fetching_catalogue: "fetching the SeaDex catalogue",
  fetching_window: "fetching SeaDex's recent changes",
  fetching_entries: "fetching SeaDex entries",
  reading_items: "reading the arrs' items",
  building_feed: "building the feed",
  advancing_feed: "advancing the feed",
  matching: "matching releases",
  publishing: "saving the results",
};
export const passPhaseLabel = (v: PassPhase): string => PASS_PHASE[v];

const PLACE_CAUSE: Labels<PlaceCause> = {
  not_placed: "not placed",
  order_no_mapping_id: "animap gives no TVDB episode id for some of these episodes",
  order_no_sonarr_id: "Sonarr's episode list for this series is out of date",
  order_not_in_order: "The episode order does not contain these episodes",
};
export const placeCauseLabel = (v: PlaceCause): string => PLACE_CAUSE[v];

const RUN_OUTCOME: Labels<RunOutcome> = {
  ok: "Completed",
  degraded: "Completed with problems",
  failed: "Failed",
  cancelled: "Cancelled",
  skipped: "Skipped",
  interrupted: "Interrupted",
};
export const runOutcomeLabel = (v: RunOutcome): string => RUN_OUTCOME[v];

const SCOPE: Labels<Scope> = { season: "Season", episodes: "Episodes" };
export const scopeLabel = (v: Scope): string => SCOPE[v];

const SEARCH_NOTE: Labels<SearchNote> = {
  anime_season_query: "Sonarr searches an Anime series by season",
  single_episode_season: "The season lists one episode",
  absolute_special: "The special has an absolute number",
};
export const searchNoteLabel = (v: SearchNote): string => SEARCH_NOTE[v];

const SECRET_STATE: Labels<SecretState> = {
  not_set: "not set",
  usable: "set",
  again: "has to be typed again",
};
export const secretStateLabel = (v: SecretState): string => SECRET_STATE[v];

const PROWLARR_CLASS: Labels<ProwlarrClass> = {
  credentials: "Prowlarr refused the key",
  rate_limited: "Prowlarr is limiting requests",
  malformed: "Prowlarr's answer could not be read",
  rejected: "Prowlarr rejected the request",
  unavailable: "Prowlarr could not be reached",
};
export const prowlarrClassLabel = (v: ProwlarrClass): string => PROWLARR_CLASS[v];

const HARVEST_LATCH: Labels<HarvestLatch> = {
  malformed: "A title search's answer could not be read",
  rejected: "Prowlarr rejected a title search",
  no_progress: "Title searches stopped finding new releases",
};
export const harvestLatchLabel = (v: HarvestLatch): string => HARVEST_LATCH[v];

const LOG_LEVEL: Labels<LogLevel> = {
  debug: "Debug",
  info: "Info",
  warn: "Warning",
  error: "Error",
};
export const logLevelLabel = (v: LogLevel): string => LOG_LEVEL[v];

const TAG_STATE: Labels<TagState> = {
  in_use: "in use",
  not_in_seadex: "not used in SeaDex now",
};
export const tagStateLabel = (v: TagState): string => TAG_STATE[v];

const UNREACHABLE_CAUSE: Labels<UnreachableCause> = {
  dns: "host name not found",
  refused: "connection refused",
  reset: "connection reset",
  tls: "TLS handshake failed",
  redirect: "its address leads to another one, which is not followed",
  unknown: "network error",
};
export const unreachableCauseWords = (v: UnreachableCause): string => UNREACHABLE_CAUSE[v];

type Unsupported = Extract<ArrFailure, { code: "arr_unsupported" }>;
type NotSent = Extract<ArrFailure, { code: "arr_not_sent" }>;

// Failure class: one clause per reason, each naming its fix.
function unsupportedClause(arr: Arr, f: Unsupported): string {
  const name = arrLabel(arr);
  switch (f.reason ?? "unknown") {
    case "v5_unreachable":
      return f.current === undefined
        ? `${f.version === undefined ? "it" : `version ${f.version}`} answers only over /api/v3, and seadex-scout reads ${name} 5 and later over /api/v5: let /api/v5 through the reverse proxy`
        : `it announces API ${f.current} but /api/v5 answers 404: let /api/v5 through the reverse proxy`;
    case "unsupported_version": {
      const which = f.version === undefined ? "this version" : `version ${f.version}`;
      // arrapi's floor is Sonarr's alone (a Sonarr below 4); it states none for Radarr.
      return arr === "sonarr"
        ? `${which} is not supported: seadex-scout reads Sonarr 4 and later`
        : `${which} is not supported`;
    }
    case "unknown_generation":
      return f.current === undefined
        ? "it announces an API version seadex-scout cannot read"
        : `it announces API ${f.current}, which seadex-scout cannot read`;
    case "wrong_app":
      return `the URL answers as ${f.app ?? "another app"}, not ${name}`;
    case "not_api":
      return `the URL answers with a web page, not the ${name} API: check its base path`;
    case "no_version_header":
      return "its answers carry no X-Application-Version header: let the header through the reverse proxy";
    // The refusal reasons share the enum with arr_not_sent; no server writes one here.
    case "upstream_held":
    case "upstream_cooling":
    case "upstream_credential_wait":
    case "upstream_credential_disabled":
    case "destination_refused":
    case "key_missing":
    case "unknown":
      return "its API answered in a way seadex-scout does not recognise";
  }
}

function notSentText(arr: Arr, f: NotSent): string {
  const name = arrLabel(arr);
  const at = f.until === undefined ? undefined : date(new Date(f.until), "near");
  switch (f.reason) {
    case "upstream_held":
      return `${name} asked for a pause, so nothing was sent to it; it is asked again ${at === undefined ? "later" : `after ${at}`}`;
    case "upstream_cooling":
      return `${name} failed several times in a row, so the scout's own reads of it pause until ${at ?? "later"}`;
    case "upstream_credential_wait":
      return `${name}'s API key was refused (401), so the scout waits until ${at ?? "later"} before sending it again`;
    case "upstream_credential_disabled":
      return `${name}'s API key was refused, so the scout stopped sending it: run Test connection or save a new key in Settings`;
    case "key_missing":
      return `seadex-scout has no API key it can use for ${name}, so nothing was sent to it: save the key in Settings`;
    case "destination_refused":
      return `the request would have gone outside the ${name} URL saved in Settings, so it was not sent`;
    default:
      return `seadex-scout did not send this request to ${name}`;
  }
}

const withDetail = (head: string, detail: string | undefined): string =>
  detail === undefined || detail === "" ? head : `${head}: ${detail}`;

/** The one wording of an arr failure; the arr's own text appears only through `detail`. */
export function arrFailureText(arr: Arr, f: ArrFailure): string {
  const name = arrLabel(arr);
  switch (f.code) {
    case "arr_changed":
      return `${name} changed version during the read; the next read detects it again`;
    case "arr_unsupported":
      return `${name} cannot be read: ${unsupportedClause(arr, f)}`;
    case "arr_unauthorized":
      // A reverse proxy's access rule answers 403 too, so a 403 is never called a key rejection.
      return f.status === 403
        ? withDetail(`${name} refused access (403)`, f.detail)
        : `${name} rejected the API key (401)`;
    case "arr_status": {
      const head =
        f.status === undefined
          ? `${name} answered with an error`
          : `${name} answered ${String(f.status)}`;
      return f.transient === true ? `${head}, a temporary error` : withDetail(head, f.detail);
    }
    case "arr_bad_answer":
      return `${name}'s answer could not be read`;
    case "arr_timeout":
      return f.deadline_ms === undefined
        ? `${name} did not answer in time`
        : `${name} gave no answer within ${String(Math.round(f.deadline_ms / 1000))} s`;
    case "arr_unreachable":
      return withDetail(
        `${name} could not be reached: ${unreachableCauseWords(f.cause ?? "unknown")}`,
        f.detail,
      );
    case "arr_episodes_failed":
      return f.failed === undefined || f.kept === undefined
        ? `${name}'s episode reads failed, so this read was not used`
        : `${name}'s episode reads failed for ${String(f.failed)} of ${String(f.kept)} series, so this read was not used`;
    case "arr_not_sent":
      return notSentText(arr, f);
  }
}

// Reasons are an open string (dynamic tails from access), so these are Maps, never object lookups.
const REASON = new Map<string, string>([
  ["session_gone", "Your session ended. Sign in again."],
  [
    "owner_needs_break_glass",
    "Keep your password with an authenticator app or a recovery code: they sign you in when the proxy is down, and a passkey does not.",
  ],
  ["full_sign_in", "Sign in again (not a code alone) to make this change."],
  [
    "enable_without_second_factor",
    "Set up a passkey or an authenticator app in Settings → Account before requiring a second factor.",
  ],
]);
const REASON_TAIL = new Map<string, string>([
  ["_too_long", "That value is too long."],
  ["_disallowed_character", "That value holds a character that is not allowed."],
]);

/** An error envelope whose code a row of the API answers. */
export type ErrorAnswer = Envelope & { readonly code: ErrorCode };

/**
 * The words for an error answer: the exact reason's, then its tail's, then the code's. The
 * server's `message` is never shown.
 */
export function errorLabel(env: ErrorAnswer): string {
  const reason = env.reason;
  if (reason !== undefined) {
    const exact = REASON.get(reason);
    if (exact !== undefined) {
      return exact;
    }
    for (const [tail, words] of REASON_TAIL) {
      if (reason.endsWith(tail)) {
        return words;
      }
    }
  }
  return errorCodeLabel(env.code);
}
