"use strict";

const $ = id => document.getElementById(id);
const root = "/v1/processing-batches";
const draftKey = "cloudforge.studio.pending.v1";
const uuid = /^[a-f0-9]{8}-(?:[a-f0-9]{4}-){3}[a-f0-9]{12}$/;
const names = {
  "image.thumbnail": "Thumbnails", "image.resize": "Resize to fit", "image.convert": "Format conversion"
};
const statuses = {
  missing: "Awaiting upload", rejected: "Upload rejected", queued: "Queued", running: "Processing",
  retry_wait: "Waiting to retry", succeeded: "Ready", failed: "Failed"
};
let batchID = new URL(location.href).searchParams.get("batch");
let chosen = [];
let busy = false;
let paused = false;
let timer;
let revision = 0;
let pending = null;
try { pending = JSON.parse(localStorage.getItem(draftKey)); } catch { /* Storage can be disabled. */ }
if (!pending || !uuid.test(pending.key) || !Array.isArray(pending.manifest?.items)) pending = null;

function element(tag, text) {
  const node = document.createElement(tag);
  if (text !== undefined) node.textContent = text;
  return node;
}
function remember(value) {
  pending = value;
  try {
    if (value) localStorage.setItem(draftKey, JSON.stringify(value));
    else localStorage.removeItem(draftKey);
  } catch { /* The in-memory draft still allows a retry on this tab. */ }
  $("draft").hidden = !pending;
  $("submit").disabled = busy || !!pending;
}
async function request(path, options = {}) {
  const response = await fetch(path, { ...options, cache: "no-store", signal: AbortSignal.timeout(30000) });
  const result = await response.json();
  if (!response.ok) throw new Error(result.error?.message || "Request failed (" + response.status + ").");
  return result;
}
function message(error) {
  if (error.name === "TimeoutError" || error instanceof TypeError) return "The server did not confirm the request. Refresh the batch before retrying.";
  return error.message;
}
function showOptions() {
  const operation = $("operation").value;
  const resize = operation === "image.resize";
  const convert = operation === "image.convert";
  const jpeg = (resize || convert) && $("format").value === "jpeg";
  $("resize-options").hidden = !resize;
  $("width").disabled = $("height").disabled = !resize;
  $("format-options").hidden = !resize && !convert;
  $("jpeg-options").hidden = !jpeg;
  $("quality").disabled = !jpeg;
  $("limit").textContent = convert
    ? "Conversion keeps image dimensions (up to 2 megapixels, 2048 px per side). For larger images, use resize."
    : resize ? "Resize preserves aspect ratio (up to 1024 px on each output side)."
      : "Thumbnails fit within 320 × 320 px without upscaling.";
}
function optionsFor(operation) {
  if (operation === "image.thumbnail") return {};
  const options = { output_format: $("format").value };
  if (operation === "image.resize") Object.assign(options, {
    width: $("width").valueAsNumber, height: $("height").valueAsNumber, allow_upscale: $("upscale").checked
  });
  if (options.output_format === "jpeg") Object.assign(options, {
    quality: $("quality").valueAsNumber, background: $("background").value
  });
  return options;
}
function selectFiles(files) {
  chosen = [...files];
  $("selection").textContent = chosen.length ? chosen.length + " selected · " + chosen.slice(0, 3).map(f => f.name).join(", ") + (chosen.length > 3 ? ", …" : "") : "";
}
function validFile(file) {
  return file && file.size > 0 && file.size <= 5 * 1024 * 1024 && /\.(png|jpe?g)$/i.test(file.name);
}
function setBatch(id) {
  if (!uuid.test(id)) throw new Error("The server returned an invalid batch ID.");
  batchID = id;
  const url = new URL("/studio", location.origin);
  url.searchParams.set("batch", id);
  history.replaceState(null, "", url);
  $("permalink").href = url;
}
async function createPending() {
  const draft = pending;
  const batch = await request(root, {
    method: "POST", headers: { "Content-Type": "application/json", "Idempotency-Key": draft.key },
    body: JSON.stringify(draft.manifest)
  });
  setBatch(batch.id);
  remember(null);
  return batch;
}
async function upload(id, itemID, file) {
  return request(root + "/" + id + "/items/" + itemID + "/content", {
    method: "PUT", body: file, headers: { "Content-Type": "application/octet-stream" }
  });
}
async function seal(id) { return request(root + "/" + id + "/seal", { method: "POST" }); }

async function action(callback) {
  if (busy) return;
  clearTimeout(timer);
  busy = true;
  revision++;
  $("submit").disabled = true;
  $("refresh").disabled = true;
  try { await callback(); }
  catch (error) { $("form-message").textContent = message(error); }
  finally {
    busy = false;
    $("submit").disabled = !!pending;
    $("refresh").disabled = false;
    await refresh();
  }
}
function itemRow(item, batch) {
  const row = element("li");
  const state = item.job_status || item.state;
  row.dataset.state = state;
  row.append(element("strong", item.name), element("span", statuses[state] || state));
  const info = item.output || item;
  const detail = [item.rejection_code || item.error_code, item.attempt_count ? "Attempt " + item.attempt_count : null,
    info.width && info.height ? info.width + " × " + info.height : null, info.format?.toUpperCase(),
    info.bytes ? Math.ceil(info.bytes / 1024) + " KiB" : null].filter(Boolean);
  if (detail.length) row.append(element("small", detail.join(" · ")));
  const path = item.output_url;
  if (state === "succeeded" && /^\/v1\/jobs\/[a-f0-9-]+\/(output|thumbnail)$/.test(path || "")) {
    const link = element("a", "Download");
    link.href = path;
    link.setAttribute("download", "");
    link.setAttribute("aria-label", "Download " + item.name);
    row.append(link);
  } else if (batch.submission_state === "open" && item.state !== "accepted") {
    const label = element("label", item.state === "rejected" ? "Choose a replacement file" : "Reselect this image to resume");
    const picker = element("input");
    picker.type = "file";
    picker.accept = "image/jpeg,image/png,.jpg,.jpeg,.png";
    picker.addEventListener("change", () => {
      const file = picker.files[0];
      if (!validFile(file)) { $("batch-message").textContent = "Choose a nonempty JPEG or PNG up to 5 MiB."; return; }
      void action(async () => {
        const accepted = await upload(batch.id, item.id, file);
        $("form-message").textContent = accepted.name + " accepted.";
      });
    });
    label.append(picker);
    row.append(label);
  }
  return row;
}
function render(batch, items) {
  $("board").hidden = false;
  $("operation-label").textContent = names[batch.operation] || batch.operation;
  const finished = batch.succeeded + batch.failed;
  $("progress").max = batch.expected_items;
  $("progress").value = finished;
  $("progress-text").textContent = finished + " / " + batch.expected_items + " jobs finished";
  $("counts").textContent = [
    batch.accepted_items + " uploaded", batch.queued + " queued", batch.running + " running",
    batch.retry_wait + " retrying", batch.succeeded + " ready", batch.failed + " failed"
  ].join(" · ");
  const list = $("items");
  const rows = items.map(item => itemRow(item, batch));
  if (batch.submission_state === "open" && batch.remaining_items === 0) {
    const button = element("button", "Seal batch");
    button.type = "button";
    button.addEventListener("click", () => void action(() => seal(batch.id)));
    const row = element("li");
    row.append(button);
    rows.push(row);
  }
  list.replaceChildren(...rows);
  const status = batch.submission_state === "open"
    ? batch.remaining_items ? batch.remaining_items + " upload(s) still needed. Save the batch link to resume." : "All images uploaded. Seal the batch to finalize submission."
    : batch.complete ? batch.failed ? "Finished with failures. Successful outputs are still available." : "Batch complete. Outputs are ready to download." : "Submission sealed. Workers are processing this batch.";
  if ($("batch-message").textContent !== status) $("batch-message").textContent = status;
}
async function refresh() {
  clearTimeout(timer);
  if (busy || !batchID || !uuid.test(batchID)) return;
  const id = batchID;
  const current = ++revision;
  try {
    const path = root + "/" + id;
    const [batch, page] = await Promise.all([request(path), request(path + "/items?limit=25")]);
    if (busy || batchID !== id || revision !== current) return;
    render(batch, page.items);
    if (batch.submission_state === "sealed" && !batch.complete) timer = setTimeout(refresh, 1800);
  } catch (error) {
    if (batchID !== id || revision !== current) return;
    $("batch-message").textContent = message(error);
    $("refresh").disabled = false;
    if ($("board").hidden) $("board").hidden = false;
  }
}
$("operation").addEventListener("change", showOptions);
$("format").addEventListener("change", showOptions);
$("files").addEventListener("change", e => selectFiles(e.target.files));
for (const event of ["dragover", "dragleave", "drop"]) $("drop").addEventListener(event, e => {
  e.preventDefault();
  $("drop").classList.toggle("active", event === "dragover");
  if (event === "drop") { $("files").value = ""; selectFiles(e.dataTransfer.files); }
});
$("refresh").addEventListener("click", () => void refresh());
$("forget").addEventListener("click", () => {
  if (!busy && window.confirm("Forget the local pending request? This does not delete anything on the server.")) remember(null);
});
$("recover").addEventListener("click", () => {
  if (pending) void action(async () => {
    await createPending();
    $("form-message").textContent = "Batch recovered. Reselect any missing files in Batch activity.";
  });
});
$("create").addEventListener("submit", event => {
  event.preventDefault();
  if (busy || pending) return;
  const files = [...chosen];
  if (files.length < 1 || files.length > 25 || files.some(file => !validFile(file))) {
    $("form-message").textContent = "Choose 1–25 nonempty JPEG or PNG files, no larger than 5 MiB each.";
    return;
  }
  const operation = $("operation").value;
  const manifest = { operation, options: optionsFor(operation), items: files.map(file => ({
    id: crypto.randomUUID(), name: [...file.name].slice(0, 200).join("")
  })) };
  paused = false;
  remember({ key: crypto.randomUUID(), manifest });
  void action(async () => {
    const batch = await createPending();
    selectFiles([]);
    $("files").value = "";
    const pause = element("button", "Pause after current upload");
    pause.type = "button";
    pause.className = "secondary";
    pause.addEventListener("click", () => { paused = true; pause.disabled = true; });
    $("form-message").after(pause);
    let sent = 0;
    try {
      for (const [i, file] of files.entries()) {
        if (paused) break;
        $("form-message").textContent = "Uploading image " + (i + 1) + " of " + files.length + "…";
        await upload(batch.id, manifest.items[i].id, file);
        sent++;
      }
      if (sent === files.length) {
        await seal(batch.id);
        $("form-message").textContent = sent + " images accepted. Batch sealed.";
      } else {
        $("form-message").textContent = "Uploads paused. Resume missing images from Batch activity.";
      }
    } finally { pause.remove(); }
  });
});
showOptions();
remember(pending);
if (batchID) {
  if (uuid.test(batchID)) { setBatch(batchID); void refresh(); }
  else $("batch-message").textContent = "This batch link is invalid.";
}