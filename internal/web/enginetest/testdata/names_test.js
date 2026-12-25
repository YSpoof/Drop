import {equal, throws} from "../harness/assert.js";
import {cleanName, freeName} from "../js/names.js";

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

  async freeNames() {
    const cases = [
      ["photo.jpg", [], "photo.jpg"],
      ["photo.jpg", ["photo.jpg"], "photo (1).jpg"],
      ["photo.jpg", ["photo.jpg", "photo (1).jpg"], "photo (2).jpg"],
      ["a.txt", ["a.txt", "a (2).txt"], "a (1).txt"],
      ["a.txt", ["a.txt", ...Array.from({length: 9}, (_, i) => `a (${i + 1}).txt`)], "a (10).txt"],
      ["a (1).txt", ["a (1).txt"], "a (1) (1).txt"],
      ["README", ["README"], "README (1)"],
      ["backup.tar.gz", ["backup.tar.gz"], "backup.tar (1).gz"],
      ["photos/2026/a.jpg", ["photos/2026/a.jpg"], "photos/2026/a (1).jpg"],
      ["v1.2/notes", ["v1.2/notes"], "v1.2/notes (1)"],
      ["project/.gitignore", ["project/.gitignore"], "project/.gitignore (1)"],
      ["p/.env.local", ["p/.env.local"], "p/.env (1).local"],
      [".env", [".env"], ".env (1)"],
    ];
    for (const [name, taken, free] of cases) {
      equal([name, await freeName(name, (candidate) => taken.includes(candidate))], [name, free]);
      equal([name, await freeName(name, async (candidate) => taken.includes(candidate))], [name, free]);
    }
  },

  async freeNameError() {
    let asked = 0;
    await throws(() => freeName("a.txt", async () => {
      asked++;
      throw new Error("stat failed");
    }), /stat failed/);
    equal(asked, 1);
  },
};
