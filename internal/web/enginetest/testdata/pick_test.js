// Tests of pick.js with stand-ins for what the browser hands over, and the page
// side of the tests that drop real files.
import {filesOf, filesOfDrop} from "../js/pick.js";
import {equal} from "../harness/assert.js";

const input = (name, webkitRelativePath = "") => ({name, webkitRelativePath});

const names = (picked) =>
  picked.map(({files, problems}) => ({files: files.map(({name}) => name), problems: [...problems].sort()}));

const fileEntry = (name, error) => ({
  name,
  isFile: true,
  isDirectory: false,
  file: (done, fail) => queueMicrotask(() => (error ? fail(error) : done(new File([name], name)))),
});

// A folder that hands out its entries in pieces, as Chrome does with 100. With
// an error it fails at the read of that number.
const folderEntry = (name, entries, error, failing = 1) => ({
  name,
  isFile: false,
  isDirectory: true,
  createReader() {
    let at = 0;
    let reads = 0;
    return {
      readEntries(done, fail) {
        queueMicrotask(() => {
          if (error && ++reads === failing) return fail(error);
          done(entries.slice(at, (at += 100)));
        });
      },
    };
  },
});

const entryItem = (entry) => ({
  kind: "file",
  webkitGetAsEntry: () => entry,
  getAsFile: () => (entry.isFile ? new File([entry.name], entry.name) : null),
});

const refused = new DOMException("no", "NotReadableError");

/** Takes the next drop, and keeps what was in it for Go in `dropped`. */
export function listen() {
  const dropped = Promise.withResolvers();
  addEventListener("dragover", (event) => event.preventDefault());
  addEventListener(
    "drop",
    (event) => {
      event.preventDefault();
      dropped.resolve(filesOfDrop(event.dataTransfer).then((picked) => Promise.all(picked.map(describe))));
    },
    {once: true},
  );
  globalThis.dropped = dropped.promise;
}

// The files with their content, null where the browser cannot read it.
async function describe({files, problems}) {
  const read = files.map(async ({file, name}) => ({name, text: await file.text().catch(() => null)}));
  return {files: await Promise.all(read), problems};
}

export const tests = {
  "each chosen file is one": () => {
    const files = [input("a.txt"), input(".env"), input("a.txt")];
    const picked = filesOf(files);
    equal(names(picked), [
      {files: ["a.txt"], problems: []},
      {files: [".env"], problems: []},
      {files: ["a.txt"], problems: []},
    ]);
    equal(picked[1].files[0].file === files[1], true);
  },

  "the files of a chosen folder are one": () => {
    const picked = filesOf([
      input("a.jpg", "photos/a.jpg"),
      input("b.jpg", "photos/trip/b.jpg"),
      input(".DS_Store", "photos/.DS_Store"),
      input("config", "photos/.git/config"),
      input("c.txt", ".hidden/c.txt"),
      input("loose.txt"),
    ]);
    equal(names(picked), [
      {files: ["photos/a.jpg", "photos/trip/b.jpg"], problems: []},
      {files: [".hidden/c.txt"], problems: []},
      {files: ["loose.txt"], problems: []},
    ]);
  },

  "a folder is read to its end, without dot entries": async () => {
    const many = Array.from({length: 250}, (_, i) => fileEntry(`${i}.txt`));
    const root = folderEntry(".config", [
      ...many,
      fileEntry(".hidden"),
      folderEntry(".git", [fileEntry("config")]),
      folderEntry("sub", [fileEntry("x")]),
      folderEntry("empty", []),
    ]);
    const [picked, ...more] = await filesOfDrop({items: [entryItem(root)]});
    equal(more.length, 0);
    equal(
      picked.files.map(({name}) => name),
      [...many.map(({name}) => `.config/${name}`), ".config/sub/x"],
    );
    equal(await picked.files[0].file.text(), "0.txt");
    equal(picked.problems, []);
  },

  "what cannot be read is a problem and the rest is taken": async () => {
    const picked = await filesOfDrop({
      items: [
        entryItem(
          folderEntry("f", [
            fileEntry("good"),
            fileEntry("bad", refused),
            folderEntry("locked", [], refused),
            folderEntry("open", [fileEntry("also"), fileEntry("broken", refused)]),
          ]),
        ),
        entryItem(folderEntry("gone", [], refused)),
      ],
    });
    equal(names(picked), [
      {files: ["f/good", "f/open/also"], problems: ["f/bad", "f/locked", "f/open/broken"]},
      {files: [], problems: ["gone"]},
    ]);
  },

  "a folder that fails half-way keeps what was read": async () => {
    const many = Array.from({length: 250}, (_, i) => fileEntry(`${i}`));
    const [picked] = await filesOfDrop({items: [entryItem(folderEntry("f", many, refused, 2))]});
    equal(picked.files.map(({name}) => name), many.slice(0, 100).map(({name}) => `f/${name}`));
    equal(picked.problems, ["f"]);
  },

  "a folder that comes in one piece can be large": async () => {
    // More than the arguments of one call can be.
    const many = Array.from({length: 200_000}, (_, i) => fileEntry(`.${i}`));
    const root = folderEntry("f", [fileEntry("seen")]);
    let done = false;
    root.createReader = () => ({
      readEntries(give) {
        const some = done ? [] : [...many, fileEntry("seen")];
        done = true;
        queueMicrotask(() => give(some));
      },
    });
    equal(names(await filesOfDrop({items: [entryItem(root)]})), [{files: ["f/seen"], problems: []}]);
  },

  "the items are taken before the event ends": async () => {
    const items = [
      {kind: "string"},
      {kind: "file", webkitGetAsEntry: () => null, getAsFile: () => new File(["p"], "image.png")},
      entryItem(fileEntry("one")),
      entryItem(folderEntry("empty", [])),
      entryItem(folderEntry("f", [fileEntry("two")])),
    ];
    const promise = filesOfDrop({items});
    // The browser empties the list after the event.
    items.length = 0;
    equal(names(await promise), [
      {files: ["image.png"], problems: []},
      {files: ["one"], problems: []},
      {files: ["f/two"], problems: []},
    ]);
  },
};
