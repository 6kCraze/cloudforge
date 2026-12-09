// Optional Chromium smoke test; run through TestProcessingStudioBrowserResume.
import {spawn} from "node:child_process";
import {writeFile} from "node:fs/promises";
const [binary, profile, base, batchID, input, capture] = process.argv.slice(2);
const chrome = spawn(binary, ["--headless=new", "--disable-gpu", "--no-first-run", "--no-default-browser-check",
  "--remote-debugging-port=0", "--user-data-dir=" + profile, "about:blank"], {windowsHide: true});
const delay = ms => new Promise(r => setTimeout(r, ms));
async function until(fn, what) {
  let last;
  for (let tries = 0; tries < 100; tries++) {
    try { if (last = await fn()) return last; } catch (e) { last = e; }
    await delay(150);
  }
  throw new Error("Timed out: " + what + (last ? ": " + last : ""));
}
let socket;
try {
  let log = "";
  chrome.stderr.on("data", b => { log += b.toString(); });
  const port = await until(() => /DevTools listening on ws:\/\/127\.0\.0\.1:(\d+)/.exec(log)?.[1], "Chromium debugger");
  const page = await until(async () => (await (await fetch("http://127.0.0.1:" + port + "/json/list")).json()).find(t => t.type === "page"), "page target");
  socket = new WebSocket(page.webSocketDebuggerUrl);
  await new Promise((resolve, reject) => { socket.addEventListener("open", resolve, {once:true}); socket.addEventListener("error", reject, {once:true}); });
  const callbacks = new Map();
  let seq = 0;
  socket.addEventListener("message", event => {
    const packet = JSON.parse(event.data);
    const cb = callbacks.get(packet.id);
    if (cb) { callbacks.delete(packet.id); packet.error ? cb.reject(new Error(packet.error.message)) : cb.resolve(packet.result); }
  });
  const send = (method, params = {}) => new Promise((resolve, reject) => {
    callbacks.set(++seq, {resolve,reject});
    socket.send(JSON.stringify({id:seq,method,params}));
  });
  const evaluate = async expression => {
    const r = await send("Runtime.evaluate", {expression, awaitPromise:true, returnByValue:true});
    if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description || r.exceptionDetails.text);
    return r.result.value;
  };
  const viewport = (width, height, mobile) => send("Emulation.setDeviceMetricsOverride", {width,height,deviceScaleFactor:1,mobile});
  await send("Page.enable");
  await viewport(1440, 1050, false);
  await send("Page.navigate", {url: base + "/studio?batch=" + batchID});
  await until(() => evaluate('document.querySelector("#counts")?.textContent.includes("1 uploaded")'), "saved batch shows the accepted item");
  const {root} = await send("DOM.getDocument");
  const {nodeId} = await send("DOM.querySelector", {nodeId:root.nodeId,selector:"#items input[type=file]"});
  if (!nodeId) throw new Error("Missing resume input");
  await send("DOM.setFileInputFiles", {nodeId,files:[input]});
  await until(() => evaluate('document.querySelector("#items button")?.textContent === "Seal batch"'), "seal action after resume");
  await evaluate('document.querySelector("#items button").click(); true');
  await until(() => evaluate('document.querySelectorAll("#items a[download]").length === 2'), "two completed worker outputs");
  if (!await evaluate('document.querySelector("#items small")?.textContent.includes("JPEG")')) throw new Error("Expected output metadata to show JPEG");
  const output = await evaluate('(async () => { const link = document.querySelector("#items a[download]"); const r = await fetch(link.href); return [r.ok, r.headers.get("content-type"), (await r.arrayBuffer()).byteLength]; })()');
  if (!output[0] || output[1] !== "image/jpeg" || output[2] < 16) throw new Error("Browser could not download the JPEG");
  if (capture) {
    const {data} = await send("Page.captureScreenshot", {format:"jpeg",quality:85});
    await writeFile(capture, Buffer.from(data, "base64"));
  }
  await viewport(390, 844, true);
  if (!await evaluate("document.documentElement.scrollWidth <= window.innerWidth")) throw new Error("Mobile layout has horizontal overflow");
  console.log("Chromium: accepted file survived reload; remaining file uploaded through Studio, batch sealed, two real jobs finished, JPEG fetched, mobile layout had no overflow.");
} finally {
  socket?.close();
  chrome.kill();
  if (chrome.exitCode === null && chrome.signalCode === null) await Promise.race([new Promise(r => chrome.once("exit", r)), delay(2500)]);
}
