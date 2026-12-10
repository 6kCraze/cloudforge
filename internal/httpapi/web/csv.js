"use strict";

const $ = id => document.getElementById(id);
const uuid = /^[a-f0-9]{8}-(?:[a-f0-9]{4}-){3}[a-f0-9]{12}$/;
const draftKey = "cloudforge.csv.pending.v1";
let jobID = new URL(location.href).searchParams.get("job");
let timer;
let pending;
try { pending = JSON.parse(sessionStorage.getItem(draftKey)); } catch { pending = null; }

async function read(path, options = {}) {
  const response = await fetch(path, { cache: "no-store", signal: AbortSignal.timeout(30000), ...options });
  const body = await response.json();
  if (!response.ok) throw new Error(body.error?.message || `Request failed (${response.status}).`);
  return body;
}
async function fileSHA256(file) {
  const hash = await crypto.subtle.digest("SHA-256", await file.arrayBuffer());
  return [...new Uint8Array(hash)].map(byte => byte.toString(16).padStart(2, "0")).join("");
}
function setJob(id) {
  if (!uuid.test(id)) throw new Error("The server returned an invalid job ID.");
  jobID = id;
  const url = new URL("/csv", location.origin);
  url.searchParams.set("job", id);
  history.replaceState(null, "", url);
  $("permalink").href = url;
  $("result").hidden = false;
}
function addAttempt(attempt) {
  const li = document.createElement("li");
  const strong = document.createElement("strong");
  strong.textContent = `Attempt ${attempt.attempt_number}: ${attempt.outcome}`;
  const small = document.createElement("small");
  const started = new Date(attempt.started_at).toLocaleString();
  small.textContent = [attempt.worker_id, started, attempt.retry_decision, attempt.error_code].filter(Boolean).join(" · ");
  li.append(strong, small);
  $("attempts").append(li);
}
async function refresh() {
  clearTimeout(timer);
  if (!uuid.test(jobID || "")) return;
  try {
    const [job, history] = await Promise.all([read(`/v1/jobs/${jobID}`), read(`/v1/jobs/${jobID}/attempts`)]);
    if (job.type !== "csv.validate") throw new Error("This link is not a CSV validation job.");
    $("status").textContent = `Job ${job.id}`;
    $("state").textContent = job.status.replaceAll("_", " ");
    $("count").textContent = String(job.attempt_count);
    $("error").textContent = [job.error_code, job.error_message].filter(Boolean).join(": ") || "None";
    $("rows").textContent = job.result ? `${job.result.rows_valid} valid / ${job.result.rows_invalid} invalid / ${job.result.rows_total} total` : "Pending";
    $("attempts").replaceChildren();
    history.attempts.forEach(addAttempt);
    $("downloads").hidden = job.status !== "succeeded";
    if (job.status === "succeeded") {
      $("normalized").href = `/v1/jobs/${job.id}/csv/normalized`;
      $("errors").href = `/v1/jobs/${job.id}/csv/errors`;
    }
    if (["queued", "running", "retry_wait"].includes(job.status)) timer = setTimeout(refresh, 2000);
  } catch (error) { $("status").textContent = error.message; }
}
$("create").addEventListener("submit", async event => {
  event.preventDefault();
  const file = $("file").files[0];
  if (!file || file.size < 1 || file.size > 1048576) { $("message").textContent = "Choose a nonempty CSV file no larger than 1 MiB."; return; }
  const required = $("required").value.trim();
  $("submit").disabled = true;
  $("message").textContent = "Checking and submitting CSV…";
  try {
    const sha256 = await fileSHA256(file);
    const sameDraft = pending && pending.sha256 === sha256 && pending.required === required;
    if (!sameDraft) pending = { key: crypto.randomUUID(), sha256, required };
    try { sessionStorage.setItem(draftKey, JSON.stringify(pending)); } catch { /* In-memory replay still works in this tab. */ }
    const result = await read("/v1/csv-jobs", { method: "POST", headers: { "Content-Type": "text/csv", "Idempotency-Key": pending.key, "X-Required-Columns": required }, body: file });
    try { sessionStorage.removeItem(draftKey); } catch { /* No persisted draft was available. */ }
    pending = null;
    setJob(result.id);
    $("message").textContent = "Job accepted. Follow its status on the right.";
    await refresh();
  } catch (error) { $("message").textContent = error.message + " Retry with the same file if the request may have reached the server."; }
  finally { $("submit").disabled = false; }
});
$("refresh").addEventListener("click", refresh);
if (jobID) { if (uuid.test(jobID)) { setJob(jobID); void refresh(); } else $("status").textContent = "Invalid job link."; }
