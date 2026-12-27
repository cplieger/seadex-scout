// Strict fast-check defaults for every property test, loaded through vitest's `setupFiles`.
// A property's budget is its run count, never a wall-clock interrupt: on a loaded host a
// time limit fails a correct property with no counterexample.

import fc from "fast-check";

fc.configureGlobal({ numRuns: 1000, endOnFailure: false });
