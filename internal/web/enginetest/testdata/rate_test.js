import {equal} from "../harness/assert.js";
import {createRate} from "../js/rate.js";

const nothing = {speed: undefined, remaining: undefined};

// Progress every 100 ms from one time to another, at so many bytes per second.
function run(rate, from, to, speed, bytes = 0, id) {
  for (let time = from + 100; time <= to; time += 100) {
    bytes += speed / 10;
    rate.add(time, bytes, id);
  }
  return bytes;
}

export const tests = {
  nothingBeforeOneSecond() {
    const rate = createRate();
    equal(rate.read(5000, 100), nothing);
    rate.add(5000, 0);
    rate.add(5500, 500);
    equal(rate.read(5999, 10_000), nothing);
    equal(rate.read(6000, 10_000), {speed: 500, remaining: 19});
  },

  steadySpeed() {
    const rate = createRate();
    rate.add(0, 0);
    let bytes = run(rate, 0, 2000, 1000);
    equal(rate.read(2000, 50_000), {speed: 1000, remaining: 48});
    bytes = run(rate, 2000, 20_000, 1000, bytes);
    equal(rate.read(20_000, 50_000), {speed: 1000, remaining: 30});
  },

  changeOfSpeed() {
    const rate = createRate();
    rate.add(0, 0);
    const bytes = run(rate, 0, 5000, 1000);
    const half = run(rate, 5000, 6500, 4000, bytes);
    equal(rate.read(6500, 0).speed, 2500);
    run(rate, 6500, 8000, 4000, half);
    equal(rate.read(8000, 20_000), {speed: 4000, remaining: 0.75});
  },

  pause() {
    const rate = createRate();
    rate.add(0, 0);
    const bytes = run(rate, 0, 4000, 1000);
    equal(rate.read(5500, 10_000).speed, 500);
    equal(rate.read(6999, 10_000).speed > 0, true);
    equal(rate.read(7000, 10_000), {speed: 0, remaining: undefined});
    equal(rate.read(60_000, 10_000), {speed: 0, remaining: undefined});
    // What arrives after the pause counts over the last 3 seconds only.
    rate.add(60_000, bytes + 300);
    equal(rate.read(60_000, 10_000).speed, 100);
  },

  // The same bytes reported again are no progress.
  unchangedBytes() {
    const rate = createRate();
    rate.add(0, 0);
    const bytes = run(rate, 0, 2000, 1000);
    run(rate, 2000, 6000, 0, bytes);
    equal(rate.read(6000, 10_000), {speed: 0, remaining: undefined});
  },

  resumedItem() {
    const rate = createRate();
    const offset = 300 * 2 ** 20;
    rate.add(0, offset);
    equal(rate.read(1000, offset + 5000), {speed: 0, remaining: undefined});
    run(rate, 0, 2000, 1000, offset);
    equal(rate.read(2000, offset + 5000), {speed: 1000, remaining: 3});
  },

  // A later attempt goes on from the bytes that were kept.
  fewerBytes() {
    const rate = createRate();
    rate.add(0, 0);
    run(rate, 0, 2000, 1000);
    rate.add(2000, 1500);
    run(rate, 2000, 5000, 1000, 1500);
    equal(rate.read(5000, 10_000), {speed: 1000, remaining: 5.5});
  },

  sumOfAFolder() {
    const rate = createRate();
    const size = 100_000;
    rate.add(0, 0, "a");
    run(rate, 0, 2000, 1000, 0, "a");
    rate.add(2000, 40_000, "b");
    equal(rate.read(2000, size), {speed: 1000, remaining: 58});
    run(rate, 2000, 3000, 2000, 40_000, "b");
    equal(rate.read(3000, size), {speed: (2000 + 2000) / 3, remaining: 56_000 / (4000 / 3)});
  },

  // Each file reports once, with all its bytes: the progress or the end.
  folderOfSmallFiles() {
    const rate = createRate();
    const names = Array.from({length: 100}, (_, i) => `f${i}`);
    names.forEach((name) => rate.add(0, 0, name));
    for (const [i, name] of names.entries()) {
      rate.add((i + 1) * 100, 1000, name);
      if (i === 49) equal(rate.read(5000, 100_000), {speed: 10_000, remaining: 5});
    }
    equal(rate.read(10_000, 100_000), {speed: 10_000, remaining: 0});
  },

  moreThanTheSize() {
    const rate = createRate();
    rate.add(0, 0);
    run(rate, 0, 2000, 1000);
    equal(rate.read(2000, 1500).remaining, 0);
  },
};
