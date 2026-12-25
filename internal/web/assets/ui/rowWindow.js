// Which rows of a long list are in the document.

const maxRows = 100;
const maxMargin = 10;

/**
 * The rows `first` up to but not including `end` are in the document, between
 * one element of `before` and one of `after` pixels. A `focus` outside of them
 * is one row more: directly before `first` when it is smaller, otherwise
 * directly after the last row. The spacers leave out its height, so the height
 * of the whole list never depends on what is in view.
 *
 * @typedef {object} RowWindow
 * @property {number} first
 * @property {number} end
 * @property {number} before
 * @property {number} after
 * @property {number} [focus]
 */

/**
 * @param {object} list
 * @param {number} list.count the number of rows
 * @param {(index: number) => number} list.heightOf the measured or usual height of a row, in pixels
 * @param {number} list.top how far the list is scrolled, in pixels from its start
 * @param {number} list.height the height of the visible part
 * @param {number} [list.focus] the row that holds the focus
 * @returns {RowWindow}
 */
export function rowWindow({count, heightOf, top, height, focus}) {
  const starts = [0];
  for (let index = 0; index < count; index++) starts.push(starts[index] + heightOf(index));
  const total = starts[count];
  // A list that became shorter can leave the scroll position behind its end.
  const from = Math.max(0, Math.min(top, total - height));

  let first = 0;
  while (first < count - 1 && starts[first + 1] <= from) first++;
  let end = Math.min(count, first + 1);
  while (end < count && end - first < maxRows && starts[end] < from + height) end++;

  const margin = Math.min(maxMargin, Math.floor((maxRows - (end - first)) / 2));
  first = Math.max(0, first - margin);
  end = Math.min(count, end + margin);

  const rows = {first, end, before: starts[first], after: total - starts[end]};
  if (focus >= 0 && focus < first) return {...rows, focus, before: rows.before - heightOf(focus)};
  if (focus >= end && focus < count) return {...rows, focus, after: rows.after - heightOf(focus)};
  return rows;
}
