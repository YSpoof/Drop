import {deviceKind, isHandheld} from "../ui/device.js";
import {equal} from "../harness/assert.js";

const webKit = "AppleWebKit/605.1.15 (KHTML, like Gecko)";
const chrome = "AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0";
const macSafari = `Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) ${webKit} Version/18.0 Safari/605.1.15`;

const agents = [
  ["Android phone", `Mozilla/5.0 (Linux; Android 10; K) ${chrome} Mobile Safari/537.36`, 5, "Celular Android"],
  ["Android phone, Firefox", "Mozilla/5.0 (Android 14; Mobile; rv:143.0) Gecko/143.0 Firefox/143.0", 5, "Celular Android"],
  ["Android tablet", `Mozilla/5.0 (Linux; Android 10; K) ${chrome} Safari/537.36`, 5, "Tablet Android"],
  ["iPhone", `Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) ${webKit} Version/18.0 Mobile/15E148 Safari/604.1`, 5, "iPhone"],
  ["iPad that says it is a Mac", macSafari, 5, "iPad"],
  ["Mac", macSafari, 0, "Computador Mac"],
  ["Windows", `Mozilla/5.0 (Windows NT 10.0; Win64; x64) ${chrome} Safari/537.36`, 10, "Computador Windows"],
  ["Linux", "Mozilla/5.0 (X11; Linux x86_64; rv:143.0) Gecko/20100101 Firefox/143.0", 0, "Computador Linux"],
  ["Chromebook", `Mozilla/5.0 (X11; CrOS x86_64 14541.0.0) ${chrome} Safari/537.36`, 0, "Chromebook"],
  ["unknown", "Something/1.0", 0, "Navegador"],
];

const {devices} = await fetch("/texts.json").then((answer) => answer.json());

export const tests = Object.fromEntries(agents.map(([name, userAgent, maxTouchPoints, want]) => [
  `Default name of the device: ${name}`,
  () => equal(devices[deviceKind({userAgent, maxTouchPoints})], want),
]));

tests["Phones and tablets are handheld"] = () => {
  const handheld = agents.filter(([, userAgent, maxTouchPoints]) => isHandheld(deviceKind({userAgent, maxTouchPoints})));
  equal(handheld.map(([name]) => name), agents.slice(0, 5).map(([name]) => name));
};
