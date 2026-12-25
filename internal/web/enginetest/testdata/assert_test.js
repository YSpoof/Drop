import {equal, throws} from "../harness/assert.js";

export const tests = {
  equalContent() {
    equal({a: [1, NaN], b: null}, {b: null, a: [1, NaN]});
    equal(new Map([["k", new Set([1])]]), new Map([["k", new Set([1])]]));
    equal(Uint8Array.of(1, 2).buffer, Uint8Array.of(1, 2).buffer);
    equal(Uint8Array.of(1, 2), Uint8Array.of(1, 2));
  },
  async unequalContent() {
    const pairs = [
      [1, "1"],
      [{}, []],
      [{a: 1}, {a: 1, b: undefined}],
      [{a: undefined}, {b: undefined}],
      [[1], [2]],
      [Uint8Array.of(1), [1]],
      [new Set([1]), new Set([2])],
      [new Date(0), new Date(1)],
      [new Blob(["a"]), new Blob(["b"])],
    ];
    for (const [actual, expected] of pairs) {
      await throws(() => equal(actual, expected), /want/);
    }
    await throws(() => equal(Infinity, null), /got "Infinity", want null/);
  },
  async throwsAndRejections() {
    const thrown = await throws(() => {
      throw new TypeError("sync");
    }, /sync/);
    equal(thrown.message, "sync");
    await throws(async () => {
      throw new Error("async");
    }, /async/);
    await throws(() => throws(() => {}), /did not throw/);
    await throws(() => throws(() => Promise.reject(new Error("other")), /wanted/), /want/);
  },
};
