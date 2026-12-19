"use strict";

const $ = (id) => document.getElementById(id);
const video = $("video");
const stage = $("stage");
let ws = null;
let captured = false;
let rotation = Number(localStorage.rotation || 0);
let speed = Number(localStorage.mouseSpeed || 1);

// ---------- status ----------
function pill(el, ok, text) {
  el.textContent = text;
  el.className = "pill " + (ok === null ? "" : ok ? "ok" : "bad");
}

async function refreshStatus() {
  try {
    const s = await (await fetch("/api/status")).json();
    const usb = s.usbHost || "unknown";
    pill($("st-usb"), usb === "configured" || usb === "mock", "USB: " + usb);
    pill($("st-cam"), s.camera, s.camera ? "Camera: on" : "Camera: off");
    $("st-user").textContent = s.user ? `${s.user} @ ${s.hostname}` : "";
    showSystem(s.system || {});
    const dr = $("st-drive");
    dr.hidden = !s.drive?.inserted;
    if (s.drive?.inserted) pill(dr, true, `Drive: ${s.drive.inserted}`);
  } catch {
    pill($("st-usb"), false, "USB: ?");
  }
}
// Phone health. Pills turn red only when something needs attention.
const gb = (b) => (b / 1e9).toFixed(b < 10e9 ? 1 : 0);
function sysPill(id, ok, text, title) {
  const el = $(id);
  el.hidden = !text;
  if (!text) return;
  pill(el, ok ? null : false, text);
  el.title = title;
}
function showSystem({ battery: b, cpu: c, memory: m, storage: d }) {
  if (b) {
    const charging = b.currentMA > 0;
    const arrow = charging ? " ⚡" : b.currentMA < 0 ? " ↓" : "";
    sysPill("st-bat", !(b.percent <= 20 && !charging) && b.tempC < 45,
      `Battery ${b.percent}%${arrow} · ${b.tempC.toFixed(0)}°C`,
      `${b.status}, ${b.currentMA} mA` +
        (b.limit ? `\nCharge limit ${b.limit}%` : "") +
        (b.healthPct ? `\nBattery health ${b.healthPct}% of design capacity` : ""));
  } else sysPill("st-bat");
  if (c) {
    sysPill("st-cpu", !(c.tempC >= 80),
      `CPU ${c.usagePct.toFixed(0)}%` + (c.tempC ? ` · ${c.tempC.toFixed(0)}°C` : ""),
      `Load ${c.load1} on ${c.cores} cores` + (c.tempC ? `\nHottest CPU cluster ${c.tempC.toFixed(1)}°C` : ""));
  } else sysPill("st-cpu");
  if (m) {
    sysPill("st-mem", m.usedBytes / m.totalBytes < 0.9,
      `RAM ${gb(m.usedBytes)}/${gb(m.totalBytes)} GB`, "Memory in use (excluding reclaimable cache)");
  } else sysPill("st-mem");
  if (d) {
    sysPill("st-disk", d.usedBytes / d.totalBytes < 0.9,
      `Storage ${gb(d.usedBytes)}/${gb(d.totalBytes)} GB`, "Phone storage (/data) in use");
  } else sysPill("st-disk");
}

setInterval(refreshStatus, 5000);
refreshStatus();

// ---------- video ----------
// The phone's camera shuts off ~10s after the last viewer disconnects, so the
// page drops the stream when nobody is looking:
//  - tab in the background for 5 minutes: stops, and resumes on return;
//  - 20 minutes without keyboard/mouse/touch input (even in the foreground):
//    stops until "Start video" is clicked.
const BACKGROUND_STOP_MS = 5 * 60 * 1000;
const IDLE_STOP_MS = 20 * 60 * 1000;
let hiddenTimer = null;
let idlePaused = false;
let lastActivity = Date.now();

// Frames are fetched one at a time: the next request goes out only after the
// previous frame arrived. A slow link then gets fewer frames instead of a
// queue of stale ones, and the video doesn't crowd out keyboard input.
let videoAbort = null; // AbortController of the running frame loop
let frameURL = null;

function startVideo() {
  if (videoAbort) return;
  videoAbort = new AbortController();
  frameLoop(videoAbort.signal);
}
function stopVideo() {
  if (videoAbort) videoAbort.abort();
  videoAbort = null;
  $("st-video").hidden = true;
}
const videoOn = () => videoAbort !== null;

async function frameLoop(signal) {
  let seq = 0;
  const times = []; // arrival times, for the fps readout
  let rtt = 0;
  while (!signal.aborted) {
    const t0 = performance.now();
    try {
      const r = await fetch(`/frame.jpg?after=${seq}`, { cache: "no-store", signal });
      if (r.status === 204) continue; // no new frame yet (camera starting)
      if (!r.ok) throw new Error(`HTTP ${r.status}`);
      seq = Number(r.headers.get("X-Frame-Seq")) || 0;
      const url = URL.createObjectURL(await r.blob());
      video.src = url;
      await video.decode().catch(() => {});
      if (frameURL) URL.revokeObjectURL(frameURL);
      frameURL = url;
      const now = performance.now();
      rtt = rtt ? rtt * 0.8 + (now - t0) * 0.2 : now - t0;
      times.push(now);
      while (times.length && now - times[0] > 2000) times.shift();
      const fps = times.length > 1 ? ((times.length - 1) * 1000) / (now - times[0]) : 0;
      const p = $("st-video");
      p.hidden = false;
      pill(p, rtt < 400 ? null : false, `Video ${fps.toFixed(fps < 10 ? 1 : 0)} fps · ${Math.round(rtt)} ms`);
    } catch (e) {
      if (signal.aborted) break;
      await new Promise((res) => setTimeout(res, 2000)); // bridge restarting, network blip
    }
  }
}

document.addEventListener("visibilitychange", () => {
  if (document.hidden) {
    hiddenTimer = setTimeout(stopVideo, BACKGROUND_STOP_MS);
    return;
  }
  clearTimeout(hiddenTimer);
  if (!idlePaused && !videoOn()) startVideo();
});

for (const ev of ["keydown", "mousedown", "mousemove", "wheel", "touchstart"]) {
  document.addEventListener(ev, () => (lastActivity = Date.now()), { capture: true, passive: true });
}
setInterval(() => {
  if (!idlePaused && Date.now() - lastActivity > IDLE_STOP_MS) {
    idlePaused = true;
    stopVideo();
    if (captured) document.exitPointerLock();
    $("paused").hidden = false;
  }
}, 15000);
$("start-video").addEventListener("click", (e) => {
  e.stopPropagation(); // don't also capture input
  idlePaused = false;
  lastActivity = Date.now();
  $("paused").hidden = true;
  startVideo();
});

startVideo();

function applyRotation() {
  video.style.transform = `rotate(${rotation}deg)`;
  video.classList.toggle("sideways", rotation % 180 !== 0);
}
$("rotate").onclick = () => {
  rotation = (rotation + 90) % 360;
  localStorage.rotation = rotation;
  applyRotation();
};
applyRotation();
$("fullscreen").onclick = () => (document.fullscreenElement ? document.exitFullscreen() : stage.requestFullscreen());

// ---------- HID websocket ----------
function connect() {
  ws = new WebSocket((location.protocol === "https:" ? "wss://" : "ws://") + location.host + "/ws/hid");
  ws.onopen = () => pill($("st-ws"), true, "Input: ready");
  ws.onclose = () => {
    pill($("st-ws"), false, "Input: offline");
    setTimeout(connect, 1500);
  };
  ws.onmessage = (e) => {
    const m = JSON.parse(e.data);
    if (m.type === "error") flash(m.error);
  };
}
connect();
setInterval(() => send({ type: "ping" }), 15000);

function send(msg) {
  if (ws && ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify(msg));
}

let flashTimer;
function flash(text) {
  const h = $("hint");
  h.textContent = text;
  h.classList.add("show");
  clearTimeout(flashTimer);
  flashTimer = setTimeout(() => {
    h.classList.remove("show");
    h.textContent = captured ? "" : "Click the video to capture keyboard & mouse";
  }, 3000);
}

// ---------- input capture (pointer lock) ----------
function setCaptured(on) {
  captured = on;
  document.body.classList.toggle("captured", on);
  $("capture").textContent = on ? "Release (Esc)" : "Capture input";
  $("hint").textContent = on ? "" : "Click the video to capture keyboard & mouse";
  if (!on) send({ type: "release" });
}
$("capture").onclick = () => (captured ? document.exitPointerLock() : stage.requestPointerLock());
stage.addEventListener("click", () => {
  if (!captured && !idlePaused) stage.requestPointerLock();
});
document.addEventListener("pointerlockchange", () => setCaptured(document.pointerLockElement === stage));

// Batch mouse movement into one message per animation frame.
let accX = 0, accY = 0, scheduled = false;
document.addEventListener("mousemove", (e) => {
  if (!captured) return;
  accX += e.movementX * speed;
  accY += e.movementY * speed;
  if (!scheduled) {
    scheduled = true;
    requestAnimationFrame(() => {
      scheduled = false;
      const dx = Math.round(accX), dy = Math.round(accY);
      accX -= dx;
      accY -= dy;
      if (dx || dy) send({ type: "mousemove", dx, dy });
    });
  }
});
document.addEventListener("mousedown", (e) => captured && (e.preventDefault(), send({ type: "mousedown", button: e.button })));
document.addEventListener("mouseup", (e) => captured && (e.preventDefault(), send({ type: "mouseup", button: e.button })));
document.addEventListener("contextmenu", (e) => captured && e.preventDefault());
document.addEventListener(
  "wheel",
  (e) => {
    if (!captured) return;
    e.preventDefault();
    const d = Math.max(-5, Math.min(5, Math.round(-e.deltaY / 40))) || -Math.sign(e.deltaY);
    send({ type: "wheel", delta: d });
  },
  { passive: false },
);
document.addEventListener("keydown", (e) => {
  if (!captured) return;
  e.preventDefault();
  if (!e.repeat) send({ type: "keydown", code: e.code });
});
document.addEventListener("keyup", (e) => {
  if (!captured) return;
  e.preventDefault();
  send({ type: "keyup", code: e.code });
});
window.addEventListener("blur", () => send({ type: "release" }));

// ---------- touch: use the video as a trackpad ----------
let touch = null;
stage.addEventListener("touchstart", (e) => {
  const t = e.touches[0];
  touch = { x: t.clientX, y: t.clientY, moved: false, fingers: e.touches.length, t0: Date.now() };
}, { passive: true });
stage.addEventListener("touchmove", (e) => {
  if (!touch) return;
  e.preventDefault();
  const t = e.touches[0];
  const dx = Math.round((t.clientX - touch.x) * speed * 2), dy = Math.round((t.clientY - touch.y) * speed * 2);
  if (dx || dy) {
    touch.moved = true;
    touch.x = t.clientX;
    touch.y = t.clientY;
    send(touch.fingers > 1 ? { type: "wheel", delta: Math.sign(-dy) } : { type: "mousemove", dx, dy });
  }
}, { passive: false });
stage.addEventListener("touchend", () => {
  if (touch && !touch.moved && Date.now() - touch.t0 < 300) {
    const button = touch.fingers > 1 ? 2 : 0;
    send({ type: "mousedown", button });
    setTimeout(() => send({ type: "mouseup", button }), 40);
  }
  touch = null;
});

// ---------- toolbar ----------
for (let i = 1; i <= 12; i++) $("fkey").add(new Option("F" + i, "F" + i));
$("fkey").onchange = (e) => {
  if (e.target.value) send({ type: "hotkey", codes: [e.target.value] });
  e.target.value = "";
};
document.querySelectorAll("[data-hotkey]").forEach((b) => {
  b.onclick = () => send({ type: "hotkey", codes: b.dataset.hotkey.split(",") });
});
$("release").onclick = () => send({ type: "release" });

$("type-btn").onclick = () => {
  $("type-text").value = "";
  $("type-dlg").showModal();
};
$("type-go").onclick = () => {
  const text = $("type-text").value;
  const delayMs = Number($("type-delay").value) || 15;
  if (text) send({ type: "type", text, delayMs });
  if ($("type-enter").checked) send({ type: "hotkey", codes: ["Enter"] });
  $("type-text").value = "";
};

// ---------- camera settings ----------
$("settings-btn").onclick = () => {
  $("settings").hidden = !$("settings").hidden;
  if (!$("settings").hidden) loadCamera();
};

function showCamera(c) {
  const sizes = $("c-size");
  sizes.replaceChildren(...(c.sizes || []).map((s) => new Option(s, s)));
  sizes.value = `${c.width}x${c.height}`;
  $("c-fps").value = String(c.fps);
  $("c-quality").value = c.quality;
  $("c-quality-v").textContent = c.quality;
  const minZoom = c.minZoom || 1;
  $("c-zoom").min = minZoom;
  $("c-zoom").max = c.maxZoom || 8;
  $("c-lens").dataset.min = minZoom;
  $("c-lens").querySelector('[value="ultrawide"]').disabled = minZoom >= 1;
  $("c-lens").value = c.zoom < 1 ? "ultrawide" : "wide";
  $("c-zoom").value = c.zoom;
  $("c-zoom-v").textContent = Number(c.zoom).toFixed(1) + "×";
  $("c-focus").checked = c.focusLock;
  $("c-exposure").checked = c.exposureLock;
}

async function loadCamera() {
  try {
    showCamera(await (await fetch("/api/camera")).json());
  } catch (e) {
    flash("Camera settings unavailable");
  }
}

async function setCamera(params) {
  const r = await fetch("/api/camera?" + new URLSearchParams(params), { method: "POST" });
  if (r.ok) showCamera(await r.json());
  else flash(await r.text());
}

$("c-size").onchange = (e) => setCamera({ size: e.target.value });
$("c-fps").onchange = (e) => setCamera({ fps: e.target.value });
$("c-quality").oninput = (e) => ($("c-quality-v").textContent = e.target.value);
$("c-quality").onchange = (e) => setCamera({ quality: e.target.value });
$("c-zoom").oninput = (e) => ($("c-zoom-v").textContent = Number(e.target.value).toFixed(1) + "×");
$("c-zoom").onchange = (e) => setCamera({ zoom: e.target.value });
$("c-lens").onchange = (e) => setCamera({ zoom: e.target.value === "ultrawide" ? e.target.dataset.min : 1 });
$("c-focus").onchange = (e) => setCamera({ focusLock: e.target.checked ? 1 : 0 });
$("c-exposure").onchange = (e) => setCamera({ exposureLock: e.target.checked ? 1 : 0 });

$("m-speed").value = speed;
$("m-speed-v").textContent = speed.toFixed(1) + "×";
$("m-speed").oninput = (e) => {
  speed = Number(e.target.value);
  localStorage.mouseSpeed = speed;
  $("m-speed-v").textContent = speed.toFixed(1) + "×";
};

// ---------- virtual drive ----------
const mb = (b) => (b >= 1e9 ? (b / 1e9).toFixed(1) + " GB" : Math.max(1, Math.round(b / 1e6)) + " MB");
let drivePoll = null;

function el(tag, props = {}, ...children) {
  const e = Object.assign(document.createElement(tag), props);
  e.append(...children);
  return e;
}

$("drive-btn").onclick = () => {
  $("drive").hidden = !$("drive").hidden;
  clearInterval(drivePoll);
  if (!$("drive").hidden) {
    loadDrive();
    drivePoll = setInterval(loadDrive, 2000); // download progress
  }
};

async function loadDrive() {
  try {
    showDrive(await (await fetch("/api/drive")).json());
  } catch {
    flash("Virtual drive unavailable");
  }
}

async function driveAction(action, params = {}) {
  const r = await fetch(`/api/drive/${action}?` + new URLSearchParams(params), { method: "POST" });
  if (r.ok) showDrive(await r.json());
  else flash(await r.text());
}

function showDrive(d) {
  const modeName = { cdrom: "CD-ROM", disk: "USB disk" };
  $("d-inserted").textContent = d.inserted ? `${d.inserted} (${modeName[d.mode] || d.mode})` : "empty";
  $("d-eject").hidden = !d.inserted;
  $("d-free").textContent = `${mb(d.freeBytes)} free on the phone`;

  const rows = d.images.map((img) => {
    const inserted = img.name === d.inserted;
    const insert = (mode) =>
      el("button", { textContent: `Insert as ${modeName[mode]}`, onclick: () => driveAction("insert", { name: img.name, mode }) });
    return el("tr", { className: inserted ? "inserted" : "" },
      el("td", { textContent: img.name }),
      el("td", { className: "size", textContent: mb(img.size) }),
      el("td", {}, insert("cdrom"), " ", insert("disk"), " ",
        el("button", {
          textContent: "Delete",
          disabled: inserted,
          onclick: () => confirm(`Delete ${img.name} from the phone?`) && driveAction("delete", { name: img.name }),
        })));
  });
  if (!rows.length) rows.push(el("tr", {}, el("td", { className: "muted", textContent: "No images yet. Download or upload an ISO below." })));
  $("d-images").replaceChildren(...rows);

  $("d-progress").replaceChildren(...d.downloads.map((dl) => {
    const bar = el("progress", { max: dl.total > 0 ? dl.total : 1, value: dl.total > 0 ? dl.done : 0 });
    if (dl.total <= 0 && !dl.error) bar.removeAttribute("value"); // indeterminate
    const text = dl.error ? `failed: ${dl.error}` : dl.total > 0 ? `${mb(dl.done)} / ${mb(dl.total)}` : mb(dl.done);
    return el("div", { className: "progress" },
      el("span", { textContent: `Downloading ${dl.name}` }), bar, el("span", { className: "muted", textContent: text }),
      el("button", { textContent: dl.error ? "Dismiss" : "Cancel", onclick: () => driveAction("cancel", { name: dl.name }) }));
  }));
}

$("d-eject").onclick = () => driveAction("eject");
$("d-download").onclick = () => {
  const url = $("d-url").value.trim();
  if (!url) return flash("Paste an ISO URL first");
  driveAction("download", { url }).then(() => ($("d-url").value = ""));
};
$("d-url").onkeydown = (e) => e.key === "Enter" && $("d-download").click();

// Upload with XHR: fetch() can't report upload progress.
$("d-upload").onchange = (e) => {
  const file = e.target.files[0];
  e.target.value = "";
  if (!file) return;
  const bar = el("progress", { max: file.size, value: 0 });
  const label = el("span", { className: "muted" });
  const row = el("div", { className: "progress" }, el("span", { textContent: `Uploading ${file.name}` }), bar, label);
  const xhr = new XMLHttpRequest();
  row.append(el("button", { textContent: "Cancel", onclick: () => xhr.abort() }));
  $("d-progress").prepend(row);
  clearInterval(drivePoll); // polling would redraw the progress area
  const done = (msg) => {
    if (msg) flash(msg);
    row.remove();
    loadDrive();
    if (!$("drive").hidden) drivePoll = setInterval(loadDrive, 2000);
  };
  xhr.upload.onprogress = (ev) => {
    bar.value = ev.loaded;
    label.textContent = `${mb(ev.loaded)} / ${mb(file.size)}`;
  };
  xhr.onload = () => done(xhr.status === 200 ? `Uploaded ${file.name}` : xhr.responseText);
  xhr.onerror = () => done("Upload failed");
  xhr.onabort = () => done("Upload cancelled");
  xhr.open("POST", "/api/drive/upload?" + new URLSearchParams({ name: file.name }));
  xhr.send(file);
};
