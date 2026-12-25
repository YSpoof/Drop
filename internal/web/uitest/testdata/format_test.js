import * as format from "../ui/format.js";
import {equal} from "../harness/assert.js";

const load = async (path) => (await fetch(path)).json();

const formats = (texts) => ({
  size: format.size,
  // As a row puts it together.
  sizeProgress: (done, total) => format.fill(texts.sizeProgress, {done: format.size(done), total: format.size(total)}),
  speed: format.speed,
  remaining: format.remaining,
  files: (n) => format.plural(n, texts.files),
  items: (n) => format.plural(n, texts.items),
});

export const tests = {
  // The same file as TestSharedFormats of the text catalog.
  async sharedValues() {
    const cases = await load("/format.json");
    const functions = formats(await load("/texts.json"));
    equal(Object.keys(cases).sort(), Object.keys(functions).sort());
    for (const [name, list] of Object.entries(cases)) {
      const got = list.map(({args}) => ({args, text: functions[name](...args)}));
      equal({name, got}, {name, got: list});
    }
  },

  fill() {
    equal(format.fill("{done} de {total}", {done: "{total}", total: 2}), "{total} de 2");
    equal(format.fill("Falta {path}: {toString}", {path: "$& $1"}), "Falta $& $1: {toString}");
  },

  async wordsFor() {
    const texts = await load("/texts.json");
    equal(format.wordsFor(texts.fail, "space"), "não há espaço suficiente no disco");
    for (const code of ["diskOnFire", "constructor", "__proto__"]) {
      equal(format.wordsFor(texts.fail, code), texts.fail.unknown);
    }
    equal(format.fill(texts.failed, {reason: texts.fail.unknown}), "falhou: erro desconhecido");
  },

  otherSchemes() {
    for (const plain of [
      "javascript:alert(1)", "JavaScript:alert(1)", "data:text/html,<b>x</b>", "file:///etc/passwd",
      "ftp://fotos.example", "fotos.example/viagem", "www.fotos.example", "ana@fotos.example",
      "mailto:ana@fotos.example", "http:fotos.example", "https://", "https://.", "http://)",
      "xhttps://fotos.example", "//fotos.example",
      // Letters that only look like those of the scheme, or that fold to them.
      "http\u017F://x.example", "HTTP\u017F://x.example", "\u210Ettps://x.example", "htt\u03C1://x.example",
    ]) {
      equal(format.splitLinks(plain), [{kind: "text", text: plain}]);
    }
    equal(format.splitLinks(""), []);
  },

  addresses() {
    const link = (text) => ({kind: "link", text});
    const plain = (text) => ({kind: "text", text});
    const address = "https://fotos.example/viagem";
    equal(format.splitLinks(address), [link(address)]);
    equal(format.splitLinks(`Veja ${address}.`), [plain("Veja "), link(address), plain(".")]);
    equal(format.splitLinks(`Viu ${address}?!`), [plain("Viu "), link(address), plain("?!")]);
    equal(format.splitLinks(`(${address})`), [plain("("), link(address), plain(")")]);
    equal(format.splitLinks(`[veja ${address}].`), [plain("[veja "), link(address), plain("].")]);
    equal(format.splitLinks(`<${address}>`), [plain("<"), link(address), plain(">")]);
    equal(format.splitLinks(`'${address}',`), [plain("'"), link(address), plain("',")]);
    equal(format.splitLinks(`“${address}”`), [plain("“"), link(address), plain("”")]);
    equal(format.splitLinks("a\nHTTP://A.example/x\r\nb"),
      [plain("a\n"), link("HTTP://A.example/x"), plain("\r\nb")]);
    equal(format.splitLinks("http://a.example, http://b.example"),
      [link("http://a.example"), plain(", "), link("http://b.example")]);
  },

  keptInAnAddress() {
    for (const address of [
      "https://pt.wikipedia.org/wiki/Drop_(desambiguação)", "http://[::1]:4321/a?b=1&c=[2]#d",
      "http://localhost:4321/", "https://fotos.example/a,b;c.d!e", "https://ação.example/é",
    ]) {
      equal(format.splitLinks(`(${address})`)[1], {kind: "link", text: address});
    }
  },

  schemeInAnyCase() {
    for (const address of ["HTTPS://a.example", "hTTp://a.example", "Https://a.example", "httpS://a.example"]) {
      equal(format.splitLinks(address), [{kind: "link", text: address}]);
    }
  },

  // A direction control could make another address appear than the one the link
  // opens. These are all of them.
  directionControls() {
    const plain = (text) => ({kind: "text", text});
    const link = (text) => ({kind: "link", text});
    for (const code of [0x061C, 0x200E, 0x200F, 0x202A, 0x202B, 0x202C, 0x202D, 0x202E, 0x2066, 0x2067, 0x2068,
      0x2069]) {
      const control = String.fromCharCode(code);
      equal(format.splitLinks(`${control}https://a.example`), [plain(control), link("https://a.example")]);
      equal(format.splitLinks(`https://a.exa${control}mple`), [link("https://a.exa"), plain(`${control}mple`)]);
      equal(format.splitLinks(`https://a.example/${control}gpj.exe`),
        [link("https://a.example/"), plain(`${control}gpj.exe`)]);
      for (const broken of [`ht${control}tps://a.example`, `https:${control}//a.example`, `https://${control}a.example`]) {
        equal(format.splitLinks(broken), [plain(broken)]);
      }
    }
  },

  inOtherText() {
    equal(format.splitLinks("javascript:open('http://a.example')"), [
      {kind: "text", text: "javascript:open('"},
      {kind: "link", text: "http://a.example"},
      {kind: "text", text: "')"},
    ]);
  },

  // The longest text is 16 KiB. These are the worst ones for the search and for
  // the ends of an address.
  longTexts() {
    const length = 16_384;
    const repeat = (piece) => piece.repeat(Math.ceil(length / piece.length)).slice(0, length);
    const texts = [
      repeat("http://"), repeat("https://a "), repeat("h"), repeat("http:/"),
      `https://a${repeat(")")}`, `https://a${repeat(".")}a`, `https://a${repeat(").")}`,
      `https://${repeat("(")}`, repeat("https://... "),
    ];
    for (const [index, text] of texts.entries()) {
      const start = performance.now();
      for (let run = 0; run < 10; run++) format.splitLinks(text);
      const milliseconds = (performance.now() - start) / 10;
      if (milliseconds > 50) throw new Error(`text ${index} took ${milliseconds} ms`);
      equal(format.splitLinks(text).map((part) => part.text).join(""), text);
    }
  },
};
