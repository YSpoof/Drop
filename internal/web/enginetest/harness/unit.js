// The harness of the unit page: runs the test modules that the address names
// with ?module=, shows the results and keeps them for Go in unitDone.
//
// A test module exports `tests`, an object of functions that throw or reject
// when they fail. It may export `timeout`, the limit of each of them in ms.

/** @typedef {{name: string, passed: boolean, error: string}} Result */

const defaultTimeout = 10_000;
const summary = document.getElementById("summary");
const list = document.getElementById("results");

// Only Chrome puts the message into the stack.
function describe(error) {
  const message = String(error);
  const stack = String(error?.stack ?? "");
  return stack.includes(message) ? stack : `${message}\n${stack}`;
}

/** @returns {Promise<Result>} */
async function run(name, test, timeout) {
  const late = Promise.withResolvers();
  const timer = setTimeout(() => late.reject(new Error(`timed out after ${timeout} ms`)), timeout);
  try {
    await Promise.race([test(), late.promise]);
    return {name, passed: true, error: ""};
  } catch (error) {
    return {name, passed: false, error: describe(error)};
  } finally {
    clearTimeout(timer);
  }
}

async function* runModule(module) {
  try {
    const {tests, timeout = defaultTimeout} = await import(`../test/${module}`);
    for (const [name, test] of Object.entries(tests)) {
      yield await run(`${module}/${name}`, test, timeout);
    }
  } catch (error) {
    yield {name: module, passed: false, error: describe(error)};
  }
}

/** @param {Result} result */
function show({name, passed, error}) {
  const item = document.createElement("li");
  item.className = passed ? "passed" : "failed";
  item.textContent = passed ? `✓ ${name}` : `✗ ${name}\n${error}`;
  list.append(item);
}

async function runAll() {
  /** @type {Result[]} */
  const results = [];
  let failed = 0;
  for (const module of new URLSearchParams(location.search).getAll("module")) {
    for await (const result of runModule(module)) {
      results.push(result);
      failed += result.passed ? 0 : 1;
      show(result);
      summary.textContent = `Running… ${results.length} done, ${failed} failed`;
    }
  }
  summary.textContent = `${results.length - failed} passed, ${failed} failed`;
  return results;
}

globalThis.unitDone = runAll();
