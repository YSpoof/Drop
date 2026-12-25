import {rowWindow} from "../ui/rowWindow.js";
import {equal} from "../harness/assert.js";

const equalRows = (count, list) => rowWindow({count, heightOf: () => 50, top: 0, height: 500, ...list});

// Checks what must hold for every window.
function check(list) {
  const {count, heightOf, top, height, focus} = list;
  const result = rowWindow(list);
  const {first, end, before, after} = result;
  const sum = (from, to) => {
    let total = 0;
    for (let index = from; index < to; index++) total += heightOf(index);
    return total;
  };
  const total = sum(0, count);
  const focusHeight = result.focus === undefined ? 0 : heightOf(result.focus);
  const fail = (what) => {
    throw new Error(`${what}: ${JSON.stringify({count, top, height, focus, result})}`);
  };
  if (first < 0 || end > count || first > end || end - first > 100) fail("range");
  if (before < 0 || after < 0) fail("spacer");
  if (Math.abs(before + sum(first, end) + focusHeight + after - total) > 0.001) fail("height of the list");
  const from = Math.max(0, Math.min(top, total - height));
  if (sum(0, first) > from) fail("gap above");
  if (end - first < 100 && end < count && sum(0, end) < from + height) fail("gap below");
  const inside = focus >= first && focus < end;
  const wanted = focus >= 0 && focus < count && !inside ? focus : undefined;
  if (result.focus !== wanted) fail("focus");
  return result;
}

export const tests = {
  noRow: () => equal(equalRows(0), {first: 0, end: 0, before: 0, after: 0}),
  oneRow: () => equal(equalRows(1), {first: 0, end: 1, before: 0, after: 0}),
  start: () => equal(equalRows(5000), {first: 0, end: 20, before: 0, after: 4980 * 50}),
  middle: () => equal(equalRows(5000, {top: 50_000}), {first: 990, end: 1020, before: 49_500, after: 3980 * 50}),
  end: () => equal(equalRows(5000, {top: 249_500}), {first: 4980, end: 5000, before: 249_000, after: 0}),
  behindTheEnd: () => equal(equalRows(5000, {top: 900_000}), equalRows(5000, {top: 249_500})),
  aboveTheStart: () => equal(equalRows(5000, {top: -80}), equalRows(5000)),
  shorterThanTheView: () => equal(equalRows(4, {top: 30}), {first: 0, end: 4, before: 0, after: 0}),

  highView() {
    equal(equalRows(5000, {top: 50_000, height: 4500}), {first: 995, end: 1095, before: 49_750, after: 3905 * 50});
    equal(equalRows(5000, {top: 50_000, height: 20_000}), {first: 1000, end: 1100, before: 50_000, after: 3900 * 50});
  },

  focus() {
    equal(equalRows(5000, {top: 50_000, focus: 1000}), equalRows(5000, {top: 50_000}));
    equal(equalRows(5000, {top: 50_000, focus: 3}), {first: 990, end: 1020, focus: 3, before: 49_450, after: 3980 * 50});
    equal(equalRows(5000, {top: 50_000, focus: 4000}), {first: 990, end: 1020, focus: 4000, before: 49_500, after: 3979 * 50});
    equal(equalRows(5000, {focus: 5000}), equalRows(5000));
    equal(equalRows(5000, {focus: -1}), equalRows(5000));
  },

  mixedHeights() {
    const heightOf = (index) => (index % 7 === 0 ? 300 : 50 + (index % 3) * 10.5);
    for (const count of [0, 1, 2, 99, 100, 101, 5000]) {
      for (let top = -100; top < count * 100 + 200; top += Math.max(77, count * 2)) {
        for (const focus of [undefined, 0, count - 1, count]) check({count, heightOf, top, height: 700, focus});
      }
    }
  },

  // A text above the view was measured: the rows in view stay in the document.
  changedHeight() {
    const heights = Array.from({length: 500}, () => 50);
    const list = {count: 500, heightOf: (index) => heights[index], top: 10_000, height: 500};
    const before = check(list);
    heights[195] = 400;
    const after = check({...list, top: 10_350});
    equal([after.first, after.end], [before.first, before.end]);
    equal(check({...list, top: 10_350}), after);
  },
};
