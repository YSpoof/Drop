// The folder of received files where the browser has no private storage. It has
// the methods of a directory handle that storeFiles.js uses, up to a limit.

/** A file of MemoryFolder, which is also its own access handle. */
class MemoryFile {
  parts = [];
  held = 0;
  size = 0;

  constructor(folder, name) {
    this.folder = folder;
    this.isData = name.endsWith(".data");
  }

  async createSyncAccessHandle() {
    return this;
  }

  async getFile() {
    const file = new File(this.parts, "");
    // The browser has the bytes now, so they need not stay here too.
    if (this.isData) this.parts = [file];
    return file;
  }

  getSize() {
    return this.size;
  }

  read(buffer) {
    let at = 0;
    for (const part of this.parts) {
      buffer.set(part, at);
      at += part.length;
    }
    return at;
  }

  write(bytes, {at}) {
    this.#cut(at);
    this.parts.push(bytes);
    this.held += bytes.length;
    this.size = Math.max(this.size, this.held);
    return bytes.length;
  }

  truncate(size) {
    if (this.isData) this.folder.reserve(size - this.size);
    this.#cut(size);
    this.size = size;
  }

  flush() {}

  close() {}

  #cut(size) {
    if (size >= this.held) return;
    this.parts = size > 0 ? [new Blob(this.parts).slice(0, size)] : [];
    this.held = size;
  }
}

/** Stands in for the directory handle. `limit` is the most bytes of all data. */
export class MemoryFolder {
  #files = new Map();

  constructor(limit) {
    this.free = limit;
  }

  async getFileHandle(name, {create = false} = {}) {
    if (!this.#files.has(name)) {
      if (!create) throw new DOMException(name, "NotFoundError");
      this.#files.set(name, new MemoryFile(this, name));
    }
    return this.#files.get(name);
  }

  async removeEntry(name) {
    this.#files.delete(name);
  }

  reserve(bytes) {
    if (bytes > this.free) throw new DOMException("memory limit", "QuotaExceededError");
    this.free -= bytes;
  }
}
