// What the user chose or dropped, as files with their relative paths.

/**
 * One chosen file or folder, which the feed gives one addedId.
 *
 * @typedef {object} Picked
 * @property {{file: File, name: string}[]} files as `addFiles` of sender.js
 *   takes them: `name` is the path, with "/" separators and the name of the
 *   added folder first
 * @property {string[]} problems the paths of entries that could not be read
 */

// Entries with such a name are left out of a folder, with everything below
// them. The added file or folder itself is taken whatever its name is.
const isHidden = (name) => name.startsWith(".");

/**
 * The files of a file or folder input, or any list of files.
 *
 * @param {ArrayLike<File>} fileList
 * @returns {Picked[]} in the order of the files
 */
export function filesOf(fileList) {
  const picked = [];
  const folders = new Map(); // by name, the first segment of the paths
  for (const file of Array.from(fileList)) {
    const name = file.webkitRelativePath || file.name;
    const [first, ...below] = name.split("/");
    if (below.some(isHidden)) continue;
    let folder = folders.get(first);
    if (!folder || below.length === 0) {
      folder = {files: [], problems: []};
      picked.push(folder);
      if (below.length > 0) folders.set(first, folder);
    }
    folder.files.push({file, name});
  }
  return picked;
}

// The entries of a folder, as many as can be read. The browser hands them out in
// one piece or in many.
async function readAll(directory, path, problems) {
  const entries = [];
  try {
    const reader = directory.createReader();
    for (;;) {
      const {promise, resolve, reject} = Promise.withResolvers();
      reader.readEntries(resolve, reject);
      const some = await promise;
      if (some.length === 0) break;
      // A whole folder can be too many for the arguments of one push.
      for (const entry of some) entries.push(entry);
    }
  } catch {
    problems.push(path);
  }
  return entries;
}

// The files of an entry. What cannot be read goes into problems.
async function walk(entry, path, problems) {
  if (entry.isFile) {
    const {promise, resolve, reject} = Promise.withResolvers();
    entry.file(resolve, reject);
    try {
      return [{file: await promise, name: path}];
    } catch {
      problems.push(path);
      return [];
    }
  }
  const below = (await readAll(entry, path, problems)).filter(({name}) => !isHidden(name));
  const files = await Promise.all(below.map((child) => walk(child, `${path}/${child.name}`, problems)));
  return files.flat();
}

/**
 * The files of a drop or a paste. It takes everything from `dataTransfer`
 * before it returns, so it must be called within the event. A folder is read
 * once.
 *
 * @param {DataTransfer} dataTransfer
 * @returns {Promise<Picked[]>} in the order of the items, without empty folders
 */
export async function filesOfDrop(dataTransfer) {
  // The browser empties the items after the event, so nothing is awaited here.
  const roots = [];
  for (const item of Array.from(dataTransfer.items)) {
    if (item.kind !== "file") continue;
    const entry = item.webkitGetAsEntry();
    // A pasted file can come without an entry.
    const root = entry?.isDirectory ? entry : (item.getAsFile() ?? entry);
    if (root) roots.push(root);
  }
  const picked = await Promise.all(
    roots.map(async (root) => {
      if (root instanceof File) return {files: [{file: root, name: root.name}], problems: []};
      const problems = [];
      return {files: await walk(root, root.name, problems), problems};
    }),
  );
  return picked.filter(({files, problems}) => files.length > 0 || problems.length > 0);
}
