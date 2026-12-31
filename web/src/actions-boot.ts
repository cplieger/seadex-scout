import { configure, configureApi } from "@cplieger/reactive/actions";
import { toast } from "@cplieger/ui/toast";

import { failureLabel, MAY_HAVE_RUN } from "./labels.js";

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
