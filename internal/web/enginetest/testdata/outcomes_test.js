// One test that passes, one that fails and one that never ends.
import {equal} from "../harness/assert.js";

export const timeout = 200;

export const tests = {
  passes: () => equal(1 + 1, 2),
  fails: () => equal({sum: 3}, {sum: 4}),
  hangs: () => Promise.withResolvers().promise,
};
