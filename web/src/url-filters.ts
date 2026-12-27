import { bus, type NavCommand } from "./bus.js";
import type { Route } from "./route-path.js";

export const FILTER_TYPING_DELAY_MS = 250;

interface FilterHistory {
  /** A discrete change (a select, checkbox or chip): pushes one entry at once. */
  change(route: Route): void;
  /** A keystroke in a text filter: replaces the entry once, 250 ms after the last one. */
  type(route: Route): void;
  dispose(): void;
}

/** The S4 history rule, so Back steps through filter choices and never through keystrokes. */
export function createFilterHistory(
  opts: { navigate?: (cmd: NavCommand) => void } = {},
): FilterHistory {
  const navigate =
    opts.navigate ??
    ((cmd: NavCommand) => {
      bus.emit("nav:route", cmd);
    });
  let timer: ReturnType<typeof setTimeout> | undefined;
  let disposed = false;
  const cancel = (): void => {
    clearTimeout(timer);
    timer = undefined;
  };

  return {
    change(route) {
      if (disposed) {
        return;
      }
      cancel();
      navigate({ route, replace: false });
    },
    type(route) {
      if (disposed) {
        return;
      }
      cancel();
      timer = setTimeout(() => {
        timer = undefined;
        navigate({ route, replace: true });
      }, FILTER_TYPING_DELAY_MS);
    },
    dispose() {
      disposed = true;
      cancel();
    },
  };
}
