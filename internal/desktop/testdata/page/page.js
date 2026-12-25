// Stands in for the interface: it shows the events of the app, sends the command
// that is typed in, and keeps dropped objects for the app to read. It connects as
// internal/web/assets/ui/desktopFeed.js does.

const attemptMillis = 1000;
const retryMillis = 1000;
const batchSize = 500;

const batches = globalThis.dropBatches = new Map();
let lastBatch = Date.now();
let socket;
let isOver = false;

function show(line) {
  document.querySelector("pre").append(line, "\n");
}

function send(command) {
  socket.send(JSON.stringify(command));
}

function connect() {
  const own = new WebSocket(`ws://${location.host}/feed`);
  socket = own;
  const limit = setTimeout(() => own.close(), attemptMillis);
  own.onmessage = ({data}) => {
    clearTimeout(limit);
    show(data);
    const event = JSON.parse(data);
    if (event.type === "dropResult") batches.delete(event.batch);
    if (event.type === "detached" || event.type === "quitting") isOver = true;
  };
  own.onclose = () => {
    clearTimeout(limit);
    if (!isOver) setTimeout(connect, retryMillis);
  };
}

document.querySelector("form").onsubmit = (event) => {
  event.preventDefault();
  send(JSON.parse(event.target.command.value));
};

for (const type of ["dragenter", "dragover"]) {
  addEventListener(type, (event) => event.preventDefault());
}
addEventListener("drop", (event) => {
  event.preventDefault();
  const objects = Array.from(event.dataTransfer.files);
  for (let start = 0; start < objects.length; start += batchSize) {
    const some = objects.slice(start, start + batchSize);
    batches.set(++lastBatch, some);
    send({type: "dropped", batch: lastBatch, count: some.length});
  }
});

connect();
