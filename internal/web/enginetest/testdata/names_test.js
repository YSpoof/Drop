import {equal} from "../harness/assert.js";
import {cleanName} from "../js/names.js";

export const tests = {
  // The cases of names.json, which CleanName of Go passes too.
  async cleanNames() {
    const cases = await (await fetch("/vectors/names.json")).json();
    equal(cases.length > 0, true);
    for (const {name, clean, rejected, rule} of cases) {
      equal([rule, cleanName(name)], [rule, rejected ? null : clean]);
    }
  },

  // What is no valid UTF-8 cannot be in names.json.
  loneSurrogates() {
    for (const name of ["a\ud800.txt", "\udc00", "dir/\ude00\ud83d"]) equal(cleanName(name), null);
    equal(cleanName("a\ud83d\ude00"), "a😀");
  },
};
