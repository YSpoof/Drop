// What a test can measure of the shown screen. The value of this script is a
// function that returns one line for each problem.
(() => {
  const least = 44;
  const canvas = document.createElement("canvas");
  canvas.width = canvas.height = 1;
  const pen = canvas.getContext("2d", {willReadFrequently: true});

  // Any colour of CSS, as four numbers from 0 to 1.
  function channels(colour) {
    pen.clearRect(0, 0, 1, 1);
    pen.fillStyle = colour;
    pen.fillRect(0, 0, 1, 1);
    return Array.from(pen.getImageData(0, 0, 1, 1).data, (value) => value / 255);
  }

  const over = ([r, g, b, a], back) => [r, g, b].map((value, i) => value * a + back[i] * (1 - a));

  // The colour behind the content of an element.
  function ground(element) {
    const layers = [];
    for (let each = element; each; each = each.parentElement) {
      const layer = channels(getComputedStyle(each).backgroundColor);
      layers.push(layer);
      if (layer[3] === 1) break;
    }
    return layers.reduceRight((back, layer) => over(layer, back), [1, 1, 1]);
  }

  function luminance(colour) {
    const [r, g, b] = colour.map((c) => (c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4));
    return 0.2126 * r + 0.7152 * g + 0.0722 * b;
  }

  function contrast(front, back) {
    const [low, high] = [luminance(over(channels(front), back)), luminance(back)].toSorted((a, b) => a - b);
    return (high + 0.05) / (low + 0.05);
  }

  const isShown = (element) => element.checkVisibility({visibilityProperty: true}) &&
    !element.closest(".sr-only, [inert]") && !isForReaders(element);
  // Such as with a class for narrow windows only.
  const isForReaders = (element) => {
    for (let each = element; each; each = each.parentElement) {
      const {position, width, height} = getComputedStyle(each);
      if (position === "absolute" && width === "1px" && height === "1px") return true;
    }
    return false;
  };
  const isSeeThrough = (element) => !element.checkVisibility({opacityProperty: true});
  const name = (element) => element.outerHTML.replace(/\s+/g, " ").slice(0, 170);
  const root = () => document.querySelector("dialog:modal") ?? document.querySelector("[popover]:popover-open") ?? document.body;
  const all = (selector) => Array.from(root().querySelectorAll(selector)).filter(isShown);

  // The element whose area activates a control.
  function areaOf(control) {
    if (["checkbox", "radio"].includes(control.type)) return control.closest("label");
    return control.dataset.action === "open" ? control.closest("li") : control;
  }

  // What lies on an element wherever it is scrolled to: on its middle, or on both
  // halves of one that has room for two fingers.
  function coverOf(area) {
    let cover;
    for (const block of ["nearest", "center", "start", "end"]) {
      area.scrollIntoView({block});
      const {x, y, width, height} = area.getClientRects()[0]; // the first line of an address
      for (const part of height >= 2 * least ? [1 / 2, 1 / 4, 3 / 4] : [1 / 2]) {
        const hit = document.elementFromPoint(x + width / 2, y + height * part);
        if (hit && area.contains(hit)) return undefined;
        cover = hit ? name(hit).slice(0, 90) : "the edge";
      }
    }
    return cover;
  }

  // Every screen has at least a way out.
  function lookAtControls(say) {
    const controls = all("button, a[href], input, textarea");
    if (controls.length === 0) say("no controls", root());
    for (const control of controls) {
      const area = areaOf(control);
      const {width, height} = area.getBoundingClientRect();
      // An address in a text is as high as its line.
      const isExempt = control.matches("[data-part=text] a");
      if (!isExempt && (width < least - 0.1 || height < least - 0.1)) say(`touch area ${width.toFixed(1)} by ${height.toFixed(1)}`, control);
      const cover = control.disabled ? undefined : coverOf(area);
      if (cover) say(`covered by ${cover}`, control);
    }
  }

  const endsWithDots = (element) => getComputedStyle(element).textOverflow === "ellipsis";

  // Text that an element cuts off, but for names that end with an ellipsis and
  // tell the rest as their title, and texts that can be opened.
  function isCut(text, element) {
    const range = document.createRange();
    range.selectNodeContents(text);
    const {left, right, top, bottom, width} = range.getBoundingClientRect();
    if (width === 0) return false;
    if (left < -0.5 || right > innerWidth + 0.5) return !endsWithDots(element);
    let scrolls = false;
    for (let each = element; each && each !== document.body; each = each.parentElement) {
      const {overflowX, overflowY, webkitLineClamp} = getComputedStyle(each);
      if (endsWithDots(each)) return each.scrollWidth > each.clientWidth && !each.title;
      if (webkitLineClamp !== "none") return false;
      const isButton = each.matches("button, a.btn");
      const box = each.getBoundingClientRect();
      if ((isButton || overflowX === "hidden") && (left < box.left - 1 || right > box.right + 1)) return true;
      scrolls ||= ["auto", "scroll"].includes(overflowY);
      if (!scrolls && (isButton || overflowY === "hidden") && (top < box.top - 1 || bottom > box.bottom + 1)) return true;
    }
    return false;
  }

  function lookAtTexts(say, colours) {
    for (const element of all("*")) {
      const texts = Array.from(element.childNodes).filter((node) => node.nodeType === Node.TEXT_NODE && node.data.trim());
      if (texts.length === 0 || isSeeThrough(element)) continue;
      const {fontSize, color} = getComputedStyle(element);
      if (texts.some((text) => isCut(text, element))) say("cut", element);
      if (parseFloat(fontSize) < 14) say(`text of ${fontSize}`, element);
      if (!colours || element.closest(":disabled")) continue;
      const ratio = contrast(color, ground(element));
      if (ratio < 4.5) say(`contrast ${ratio.toFixed(2)}`, element);
    }
  }

  function lookAtShapes(say) {
    for (const element of all("svg")) {
      if (element.closest(":disabled") || isSeeThrough(element)) continue;
      const ratio = contrast(getComputedStyle(element).color, ground(element));
      if (ratio < 3) say(`contrast of an icon ${ratio.toFixed(2)}`, element);
    }
    for (const element of all("input:not(#code, :disabled), textarea, #code:enabled ~ span")) {
      const ratio = contrast(getComputedStyle(element).borderTopColor, ground(element.parentElement));
      if (ratio < 3) say(`contrast of a border ${ratio.toFixed(2)}`, element);
    }
    for (const element of all("progress")) {
      const ratio = contrast(getComputedStyle(element).color, ground(element.parentElement));
      if (ratio < 3) say(`contrast of a progress bar ${ratio.toFixed(2)}`, element);
    }
  }

  function lookAtWidth(say) {
    for (const element of [document.documentElement, ...all("*")]) {
      const {overflowX} = getComputedStyle(element);
      const scrolls = element === document.documentElement || ["auto", "scroll"].includes(overflowX);
      if (scrolls && element.scrollWidth > element.clientWidth) say(`scrolls sideways, ${element.scrollWidth} in ${element.clientWidth}`, element);
    }
  }

  // What moves, but for a message that only appears.
  function lookAtMotion(say) {
    for (const element of root().querySelectorAll("*")) {
      if (!isShown(element)) continue;
      for (const part of ["", "::before", "::after"]) {
        const {transitionDuration, transitionProperty, animationName, animationDuration} = getComputedStyle(element, part);
        const lasts = (times) => times.split(", ").some((time) => parseFloat(time) > 0.001);
        if (transitionProperty !== "none" && lasts(transitionDuration)) say(`transition ${transitionProperty} ${part}`, element);
        if (animationName !== "none" && lasts(animationDuration)) say(`animation ${animationName} ${part}`, element);
      }
    }
  }

  return async ({colours = false, motion = false} = {}) => {
    // A colour that is still changing to that of the other scheme is none of the page.
    await Promise.all(document.getAnimations().filter((each) => each instanceof CSSTransition).map(({finished}) => finished));
    const found = new Set();
    const say = (what, element) => found.add(`${what}: ${name(element)}`);
    if (motion) {
      lookAtMotion(say);
      return Array.from(found);
    }
    lookAtTexts(say, colours);
    if (colours) lookAtShapes(say);
    lookAtWidth(say);
    lookAtControls(say);
    return Array.from(found);
  };
})()
