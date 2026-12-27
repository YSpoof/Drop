import {createRowTexts} from "../ui/rowTexts.js";
import {equal} from "../harness/assert.js";
import {browserInfo, offer, progress, range, received, reset, resetEnd, session, start, withdrawn} from "./trayFeed.js";

const texts = await (await fetch("/texts.json")).json();
const rowTexts = createRowTexts(texts);
const still = {speed: 0};

const interruptedNote = "O download foi interrompido. Se um arquivo ficou na pasta de downloads, ele está incompleto, " +
  "mesmo que o navegador mostre que terminou.";
const refusedNote = "O navegador não começou o download. Permita vários downloads neste site.";
const againNote = "O novo download não terminou. Se ele deixou um arquivo na pasta de downloads, " +
  "esse arquivo está incompleto. O do download anterior está completo.";

const startBrowser = (...first) => start(reset, browserInfo, resetEnd, session, ...first);

// What a received row says.
function says(test, key = "r1") {
  const {detail, word, note, progress: bar} = rowTexts.row(test.model.row("received", key), still, false);
  return [detail + word, note, bar];
}

export const tests = {
  cutFileThatTheBrowserShowsAsFinished() {
    const test = startBrowser(offer("r1", "a"), received("r1", "receiving"), progress("r1", 100),
      received("r1", "available", {reason: "interrupted"}));
    equal(says(test), ["100 B · disponível", interruptedNote, undefined]);
    test.apply(received("r1", "available", {reason: "refused"}));
    equal(says(test), ["100 B · disponível", refusedNote, undefined]);
    test.apply(received("r1", "available"));
    equal(says(test), ["100 B · disponível", "", undefined]);
  },
  secondDownloadCancelled() {
    const test = startBrowser(offer("r1", "f/a"), received("r1", "done", {again: true, reason: "interrupted"}));
    equal(says(test), ["100 B · concluído", againNote, undefined]);
    equal(says(test, "f/"), ["1 arquivo, 100 B · concluído", againNote, undefined]);
    test.apply(received("r1", "done", {reason: "refused"}));
    equal(says(test), ["100 B · concluído", refusedNote, undefined]);
  },
  folderInterrupted() {
    const test = startBrowser(...range(240).flatMap((index) => [offer(`r${index}`, `f/${index}`, 1),
      received(`r${index}`, "available", {reason: "interrupted"})]));
    equal(says(test, "f/"), ["240 arquivos, 240 B · disponível", interruptedNote, undefined]);
  },
  withdrawnAfterAnInterruption() {
    const test = startBrowser(offer("r1", "a"), received("r1", "available", {reason: "interrupted"}), withdrawn("r1"));
    equal(says(test), ["100 B · falhou: o outro dispositivo não oferece mais o arquivo", interruptedNote, undefined]);
  },
  halfOfAFolder() {
    const test = startBrowser(...range(240).flatMap((index) => [offer(`r${index}`, `f/${index}`, 1), received(`r${index}`, "pulled")]),
      ...range(98).flatMap((index) => [received(`r${index}`, "receiving"), progress(`r${index}`, 1, 1)]));
    equal(says(test, "f/"), ["98 de 240 · baixando", "", 98 / 240]);
    equal(rowTexts.tray(test.model.row("received", "").totals, still, false).short, "0 de 240 prontos");
  },
  textHasNoNote() {
    const test = start({type: "offerReceived", id: "t", kind: "text", text: "olá"}, received("t", "done"));
    equal(says(test, "t"), ["", "", undefined]);
  },
};
