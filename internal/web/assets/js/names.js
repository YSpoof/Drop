// The names of received files, as CleanName and FreeName of the Go package
// transfer handle them.

const maxNameBytes = 1024;
const driveSegment = /^[A-Za-z]:$/;
// The part of a name before its first dot when Windows takes it for a device.
// Windows ignores spaces at its end.
const deviceStem = /^(con|prn|aux|nul|conin\$|conout\$|(com|lpt)[0-9¹²³]) *$/i;
// Control characters and the bidirectional embeddings, overrides and isolates.
const removed = /[\p{Cc}\u202a-\u202e\u2066-\u2069]/gu;
const windowsCharacter = /[<>:"\\|?*]/g;

// The order of the rules matters: each sees what the earlier ones left.
function cleanSegment(segment, index) {
  let clean = segment.replace(removed, "").replace(windowsCharacter, "_").replace(/[. ]+$/, "");
  if (index === 0) clean = clean.replace(/^\./, "_");
  if (clean === "") clean = "_";
  return deviceStem.test(clean.split(".", 1)[0]) ? `_${clean}` : clean;
}

/**
 * Checks a name received from a peer, a relative path with "/" separators, and
 * returns the only form of it that may be shown or stored, or null when the
 * name must be rejected. The result can be longer than the longest accepted
 * name, because cleaning may add a "_" to a segment.
 *
 * @param {string} name
 * @returns {string | null}
 */
export function cleanName(name) {
  // A lone surrogate is what is no valid UTF-8 in Go.
  if (!name.isWellFormed() || new TextEncoder().encode(name).length > maxNameBytes) return null;
  const segments = name.split("/");
  if (driveSegment.test(segments[0]) || segments.some((segment) => ["", ".", ".."].includes(segment))) return null;
  return segments.map(cleanSegment).join("/");
}

/**
 * Returns name, a cleaned name, when exists reports that it is free, and
 * otherwise the first free name of the form "name (n).ext" in the same
 * directory, with n from 1. The extension begins at the last dot of the last
 * segment, unless that dot is its first character. An error of exists ends the
 * search.
 *
 * @param {string} name
 * @param {(candidate: string) => boolean | Promise<boolean>} exists
 * @returns {Promise<string>}
 */
export async function freeName(name, exists) {
  let dot = name.lastIndexOf(".");
  // No dot in the last segment, or only one at its start.
  if (dot <= name.lastIndexOf("/") + 1) dot = name.length;
  let candidate = name;
  for (let n = 1; await exists(candidate); n++) {
    candidate = `${name.slice(0, dot)} (${n})${name.slice(dot)}`;
  }
  return candidate;
}
