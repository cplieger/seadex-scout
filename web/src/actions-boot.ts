import {
  apiAction,
  configure,
  configureApi,
  type Action,
  type ApiActionDefinition,
} from "@cplieger/reactive/actions";
import { toast } from "@cplieger/ui/toast";

import { failureLabel, MAY_HAVE_RUN } from "./labels.js";

/** An action with the wire types of its request and answer, which the sensitive-actions test reads. */
export interface Declared {
  readonly name: string;
  readonly wire: readonly string[];
  readonly sensitive: boolean;
  readonly error: ApiActionDefinition<never, unknown>["error"];
  readonly action: Action<never, unknown>;
}

/** Declares `def` as an action whose request and answer are the OpenAPI schemas named in `wire`. */
export function declareAction<TArgs, TResult>(
  def: ApiActionDefinition<TArgs, TResult>,
  wire: readonly string[],
): Declared {
  return {
    name: def.name,
    wire,
    sensitive: def.sensitive === true,
    error: def.error,
    action: apiAction(def),
  };
}

/** Every action the client dispatches, each declared after the route it calls. */
export const ACTIONS: readonly Declared[] = [];

/** Routes every action's notices to toasts; called once at boot. */
export function startActions(): void {
  configureApi({ credentials: "same-origin" });
  configure({
    success(message) {
      toast({ kind: "success", title: message });
    },
    error({ error, words, retry }) {
      // error.message is the server's or reactive's own text, shown only for a code with no row.
      const title = words ?? failureLabel(error.code) ?? error.message;
      toast({
        kind: "danger",
        title,
        ...(error.mayHaveRun === true ? { body: MAY_HAVE_RUN } : {}),
        ...(retry === undefined ? {} : { actions: [{ label: "Retry", run: retry.onClick }] }),
      });
    },
  });
}
