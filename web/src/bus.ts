import { createBus } from "@cplieger/reactive/signal";

import type { Route } from "./route-path.js";

/** A request to show a route; `replace` rewrites the current history entry instead of pushing one. */
export interface NavCommand {
  route: Route;
  replace?: boolean;
}

interface Commands {
  "nav:route": NavCommand;
}

/** Navigation commands only; `router.ts` is their one listener. */
export const bus = createBus<Commands>();
