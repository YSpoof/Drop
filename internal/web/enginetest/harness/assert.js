// Assertions of the test modules.

/**
 * Fails unless actual and expected are deeply equal. Primitives, plain objects,
 * arrays, typed arrays, ArrayBuffer, Map and Set are compared by content, all
 * other objects by identity.
 *
 * @param {unknown} actual
 * @param {unknown} expected
 */
export function equal(actual, expected) {
  if (!same(actual, expected)) {
    throw new Error(`got ${format(actual)}, want ${format(expected)}`);
  }
}

/**
 * Fails unless test throws or rejects, with an error that matches pattern when
 * one is given.
 *
 * @param {() => unknown} test
 * @param {RegExp} [pattern]
 * @returns {Promise<unknown>} the error
 */
export async function throws(test, pattern) {
  try {
    await test();
  } catch (error) {
    if (pattern && !pattern.test(String(error))) {
      throw new Error(`threw ${error}, want ${pattern}`);
    }
    return error;
  }
  throw new Error("did not throw");
}

function same(a, b) {
  if (Object.is(a, b)) return true;
  if (Object(a) !== a || Object(b) !== b) return false;
  if (Object.getPrototypeOf(a) !== Object.getPrototypeOf(b)) return false;
  const left = entries(a);
  if (!left) return false;
  const right = entries(b);
  return left.size === right.size &&
    [...left].every(([key, value]) => right.has(key) && same(value, right.get(key)));
}

// The content of an object, or null when only its identity counts.
function entries(value) {
  if (value instanceof Map) return value;
  if (value instanceof Set) return new Map([...value].map((item) => [item, true]));
  if (value instanceof ArrayBuffer) return entries(new Uint8Array(value));
  const prototype = Object.getPrototypeOf(value);
  const plain = prototype === Object.prototype || prototype === null;
  const indexed = Array.isArray(value) || (ArrayBuffer.isView(value) && !(value instanceof DataView));
  return plain || indexed ? new Map(Object.entries(value)) : null;
}

function format(value) {
  const text = JSON.stringify(value, (key, item) => {
    if (typeof item === "bigint") return `${item}n`;
    if (typeof item === "number" && !Number.isFinite(item)) return String(item);
    if (item instanceof Map || item instanceof Set) return [...item];
    if (item instanceof ArrayBuffer) return [...new Uint8Array(item)];
    return ArrayBuffer.isView(item) && !(item instanceof DataView) ? [...item] : item;
  });
  return text ?? String(value);
}
