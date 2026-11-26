import { spawn } from "node:child_process";
import { readFile } from "node:fs/promises";
import { once } from "node:events";
import { setTimeout as sleep } from "node:timers/promises";

const [web, work] = process.argv.slice(2);
const profile = `${work}/chrome`;
const chrome = spawn(
  process.env.CHROME_BIN ||
    "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
  [
    "--headless",
    "--disable-background-networking",
    "--no-first-run",
    `--user-data-dir=${profile}`,
    "--remote-debugging-port=0",
    "about:blank",
  ],
  { stdio: "ignore" },
);
let socket;
try {
  let port;
  for (let i = 0; i < 60 && !port; i++) {
    port = await readFile(`${profile}/DevToolsActivePort`, "utf8").then(
      (text) => text.split("\n")[0],
      () => null,
    );
    if (!port) await sleep(100);
  }
  if (!port) throw new Error("Chrome debugging port did not start");
  const [page] = await fetch(`http://127.0.0.1:${port}/json/list`).then((r) =>
    r.json(),
  );
  socket = new WebSocket(page.webSocketDebuggerUrl);
  await once(socket, "open");
  const pending = new Map();
  let seq = 0;
  const send = (method, params = {}) =>
    new Promise((resolve, reject) => {
      const id = ++seq;
      pending.set(id, { resolve, reject });
      socket.send(JSON.stringify({ id, method, params }));
    });
  socket.addEventListener("message", ({ data }) => {
    const { id, method, params, result, error } = JSON.parse(data);
    if (pending.has(id)) {
      const { resolve, reject } = pending.get(id);
      pending.delete(id);
      if (error) reject(new Error(error.message));
      else resolve(result);
    } else if (method === "Fetch.requestPaused") {
      void send("Fetch.continueRequest", { requestId: params.requestId });
    } else if (method === "Fetch.authRequired") {
      void send("Fetch.continueWithAuth", {
        requestId: params.requestId,
        authChallengeResponse: {
          response: "ProvideCredentials",
          username: "ios-test",
          password: process.env.RECORDER_TOKEN,
        },
      });
    }
  });
  await send("Fetch.enable", {
    handleAuthRequests: true,
    patterns: [{ urlPattern: `${web}/api/*` }],
  });
  await send("Page.navigate", { url: web });
  for (let i = 0; i < 60; i++) {
    const { result } = await send("Runtime.evaluate", {
      expression:
        'document.body?.innerHTML.includes("ios-http") && !!document.querySelector(".leaflet-marker-icon")',
    });
    if (result.value) break;
    if (i === 59)
      throw new Error("No iOS device and rendered map marker in the web UI");
    await sleep(250);
  }
} finally {
  socket?.close();
  if (chrome.exitCode === null) {
    chrome.kill();
    await once(chrome, "exit");
  }
}
