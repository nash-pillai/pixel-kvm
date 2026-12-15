(() => {
  const state = {
    token: sessionStorage.getItem("pixel_kvm_token") || "",
    authRequired: true,
    ws: null,
    pc: null,
    statsTimer: null,
    pointerLocked: false,
    touchpadMode: false,
    controls: null,
    lastTouch: null,
  };

  const els = {
    authGate: document.getElementById("auth-gate"),
    authForm: document.getElementById("auth-form"),
    authInput: document.getElementById("auth-token-input"),
    authError: document.getElementById("auth-error"),
    appShell: document.getElementById("app-shell"),
    video: document.getElementById("kvm-video"),
    snapshotFallback: document.getElementById("kvm-snapshot-fallback"),
    hudHid: document.getElementById("hud-hid-state"),
    hudWebrtc: document.getElementById("hud-webrtc-state"),
    hudRes: document.getElementById("hud-resolution"),
    hudFps: document.getElementById("hud-fps"),
    hudDeg: document.getElementById("hud-degradation"),
    hudLatency: document.getElementById("hud-latency"),
    btnPointerLock: document.getElementById("btn-pointer-lock"),
    btnTouchpad: document.getElementById("btn-touchpad-mode"),
    btnTogglePanel: document.getElementById("btn-toggle-panel"),
    btnReleaseAll: document.getElementById("btn-release-all"),
    touchpadOverlay: document.getElementById("touchpad-overlay"),
    btnTouchLeft: document.getElementById("btn-touch-left"),
    btnTouchMiddle: document.getElementById("btn-touch-middle"),
    btnTouchRight: document.getElementById("btn-touch-right"),
    cameraPanel: document.getElementById("camera-panel"),
    passwordInput: document.getElementById("password-input"),
    typeDelaySlider: document.getElementById("type-delay-slider"),
    typeDelayValue: document.getElementById("type-delay-value"),
    btnTypePassword: document.getElementById("btn-type-password"),
    typeStatus: document.getElementById("type-status"),
    ctrlResolution: document.getElementById("ctrl-resolution"),
    ctrlFps: document.getElementById("ctrl-fps"),
    ctrlZoom: document.getElementById("ctrl-zoom"),
    ctrlZoomValue: document.getElementById("ctrl-zoom-value"),
    ctrlFocusLock: document.getElementById("ctrl-focus-lock"),
    ctrlExposureLock: document.getElementById("ctrl-exposure-lock"),
    cameraStatus: document.getElementById("camera-status"),
    powerStatus: document.getElementById("power-status"),
    btnScreenOff: document.getElementById("btn-screen-off"),
    btnReconnectVideo: document.getElementById("btn-reconnect-video"),
  };

  async function apiFetch(path, opts = {}) {
    const headers = Object.assign({}, opts.headers || {});
    if (state.token) {
      headers["Authorization"] = `Bearer ${state.token}`;
    }
    if (opts.body && !headers["Content-Type"]) {
      headers["Content-Type"] = "application/json";
    }
    const resp = await fetch(path, Object.assign({}, opts, { headers }));
    if (resp.status === 401) {
      throw new Error("unauthorized");
    }
    if (!resp.ok) {
      const txt = await resp.text();
      throw new Error(txt || `HTTP ${resp.status}`);
    }
    const ct = resp.headers.get("content-type") || "";
    if (ct.includes("application/json")) {
      return resp.json();
    }
    return resp;
  }

  function showAuthGate(message) {
    els.appShell.hidden = true;
    els.authGate.hidden = false;
    if (message) {
      els.authError.textContent = message;
      els.authError.hidden = false;
    } else {
      els.authError.hidden = true;
    }
  }

  async function enterConsole() {
    els.authGate.hidden = true;
    els.appShell.hidden = false;
    await loadCameraControls();
    await loadPowerStatus();
    connectHIDWebSocket();
    await connectWebRTC();
  }

  async function bootstrap() {
    try {
      const health = await fetch("/api/health").then((r) => r.json());
      state.authRequired = Boolean(health.authRequired);
    } catch (_) {
      state.authRequired = true;
    }

    if (!state.authRequired || state.token) {
      try {
        await apiFetch("/api/status");
        await enterConsole();
        return;
      } catch (_) {
        sessionStorage.removeItem("pixel_kvm_token");
        state.token = "";
      }
    }
    showAuthGate("");
  }

  els.authForm.addEventListener("submit", async (e) => {
    e.preventDefault();
    const candidate = els.authInput.value.trim();
    if (!candidate) {
      showAuthGate("Please enter a valid Bearer token.");
      return;
    }
    state.token = candidate;
    try {
      await apiFetch("/api/status");
      sessionStorage.setItem("pixel_kvm_token", candidate);
      els.authInput.value = "";
      await enterConsole();
    } catch (_) {
      state.token = "";
      showAuthGate("Invalid Bearer token. Please check PIXEL_KVM_TOKEN and try again.");
    }
  });

  // --- Camera Controls ---
  function applyControlsToUI(ctrl) {
    state.controls = ctrl;
    els.ctrlResolution.value = ctrl.resolution;
    els.ctrlFps.value = String(ctrl.fps);
    els.ctrlZoom.value = Number(ctrl.zoom).toFixed(1);
    els.ctrlZoomValue.textContent = `${Number(ctrl.zoom).toFixed(1)}x`;
    els.ctrlFocusLock.checked = Boolean(ctrl.focusLock);
    els.ctrlExposureLock.checked = Boolean(ctrl.exposureLock);

    els.hudRes.textContent = `${ctrl.resolution.toUpperCase()} (${ctrl.width}x${ctrl.height})`;
    els.hudFps.textContent = `${ctrl.fps} FPS`;
    els.hudDeg.textContent = ctrl.degradationPreference || "maintain-resolution";
  }

  async function loadCameraControls() {
    const data = await apiFetch("/api/camera/controls");
    applyControlsToUI(data.controls || data);
  }

  async function updateCameraControls(patch) {
    try {
      const updated = await apiFetch("/api/camera/controls", {
        method: "POST",
        body: JSON.stringify(patch),
      });
      applyControlsToUI(updated);
      els.cameraStatus.textContent = `Applied: ${updated.resolution.toUpperCase()} @ ${updated.fps} FPS, ${Number(updated.zoom).toFixed(1)}x`;
    } catch (err) {
      els.cameraStatus.textContent = `Error: ${err.message}`;
    }
  }

  els.ctrlResolution.addEventListener("change", () => {
    updateCameraControls({ resolution: els.ctrlResolution.value });
  });
  els.ctrlFps.addEventListener("change", () => {
    updateCameraControls({ fps: parseInt(els.ctrlFps.value, 10) });
  });
  els.ctrlZoom.addEventListener("input", () => {
    els.ctrlZoomValue.textContent = `${Number(els.ctrlZoom.value).toFixed(1)}x`;
  });
  els.ctrlZoom.addEventListener("change", () => {
    updateCameraControls({ zoom: parseFloat(els.ctrlZoom.value) });
  });
  els.ctrlFocusLock.addEventListener("change", () => {
    updateCameraControls({ focusLock: els.ctrlFocusLock.checked });
  });
  els.ctrlExposureLock.addEventListener("change", () => {
    updateCameraControls({ exposureLock: els.ctrlExposureLock.checked });
  });

  // --- Power & Screen-Off ---
  async function loadPowerStatus() {
    try {
      const p = await apiFetch("/api/power/status");
      els.powerStatus.textContent = `Status: ${p.status}\nBattery: ${p.capacity}\nTemp: ${p.temperature}\nScreen: ${p.screenState}`;
    } catch (err) {
      els.powerStatus.textContent = `Power status unavailable (${err.message})`;
    }
  }

  els.btnScreenOff.addEventListener("click", async () => {
    try {
      const res = await apiFetch("/api/power/screen-off", { method: "POST" });
      els.powerStatus.textContent = `Screen Off requested: ${res.message || "OK"}`;
    } catch (err) {
      els.powerStatus.textContent = `Screen Off failed: ${err.message}`;
    }
  });

  // --- WebRTC Video Pipeline (Resolution-First) ---
  async function connectWebRTC() {
    if (state.statsTimer) {
      clearInterval(state.statsTimer);
      state.statsTimer = null;
    }
    if (state.pc) {
      state.pc.close();
      state.pc = null;
    }

    els.hudWebrtc.textContent = "WebRTC: Connecting";
    els.hudWebrtc.classList.remove("ok", "err");

    const pc = new RTCPeerConnection({ iceServers: [] });
    state.pc = pc;

    const transceiver = pc.addTransceiver("video", { direction: "recvonly" });
    if (transceiver && transceiver.sender && typeof transceiver.sender.getParameters === "function") {
      try {
        const params = transceiver.sender.getParameters();
        params.degradationPreference = "maintain-resolution";
        await transceiver.sender.setParameters(params);
      } catch (_) {
        // Browsers may ignore degradationPreference on recvonly transceivers;
        // server-side encoder and AnswerResponse enforce maintain-resolution.
      }
    }

    pc.ontrack = (event) => {
      if (event.streams && event.streams[0]) {
        els.video.srcObject = event.streams[0];
      } else {
        const ms = new MediaStream([event.track]);
        els.video.srcObject = ms;
      }
      stopSnapshotFallback();
      els.video.hidden = false;
      els.snapshotFallback.hidden = true;
      els.video.play().catch(() => {});
    };

    pc.onconnectionstatechange = () => {
      const st = pc.connectionState;
      els.hudWebrtc.textContent = `WebRTC: ${st}`;
      els.hudWebrtc.classList.toggle("ok", st === "connected");
      els.hudWebrtc.classList.toggle("err", st === "failed" || st === "disconnected");
    };

    try {
      const offer = await pc.createOffer();
      await pc.setLocalDescription(offer);

      // Wait for non-trickle ICE candidate gathering to finish (max 2s)
      await new Promise((resolve) => {
        if (pc.iceGatheringState === "complete") {
          resolve();
          return;
        }
        const timer = setTimeout(resolve, 2000);
        pc.addEventListener("icegatheringstatechange", () => {
          if (pc.iceGatheringState === "complete") {
            clearTimeout(timer);
            resolve();
          }
        });
      });

      const localOffer = pc.localDescription || offer;
      const answer = await apiFetch("/api/webrtc/offer", {
        method: "POST",
        body: JSON.stringify({ sdp: localOffer.sdp, type: localOffer.type }),
      });

      if (answer.controls) {
        applyControlsToUI(answer.controls);
      }
      if (answer.degradationPreference) {
        els.hudDeg.textContent = answer.degradationPreference;
      }

      await pc.setRemoteDescription({ type: answer.type, sdp: answer.sdp });
      if (pc.connectionState !== "connected") {
        els.hudWebrtc.textContent = "WebRTC: Negotiated";
        els.hudWebrtc.classList.add("ok");
      }
      startStatsLoop(pc);
      scheduleSnapshotFallback(pc);
    } catch (err) {
      els.hudWebrtc.textContent = `WebRTC: Error`;
      els.hudWebrtc.classList.add("err");
      console.error("WebRTC negotiation failed:", err);
    }
  }


  let snapshotTimer = null;
  let lastSnapshotUrl = null;

  function stopSnapshotFallback() {
    if (snapshotTimer) {
      clearInterval(snapshotTimer);
      snapshotTimer = null;
    }
  }

  async function refreshSnapshotOnce() {
    try {
      const resp = await apiFetch("/api/camera/snapshot");
      const blob = await resp.blob();
      const url = URL.createObjectURL(blob);
      els.snapshotFallback.src = url;
      els.snapshotFallback.hidden = false;
      els.video.hidden = true;
      if (lastSnapshotUrl) {
        URL.revokeObjectURL(lastSnapshotUrl);
      }
      lastSnapshotUrl = url;
    } catch (_) {}
  }

  function scheduleSnapshotFallback(pc) {
    stopSnapshotFallback();
    setTimeout(() => {
      if (!pc || pc.connectionState === "connected" || pc.connectionState === "closed") {
        return;
      }
      refreshSnapshotOnce();
      snapshotTimer = setInterval(() => {
        if (!pc || pc.connectionState === "connected" || pc.connectionState === "closed") {
          stopSnapshotFallback();
          return;
        }
        refreshSnapshotOnce();
      }, 1000);
    }, 1200);
  }

  function startStatsLoop(pc) {
    state.statsTimer = setInterval(async () => {
      if (!pc || pc.connectionState === "closed") return;
      try {
        const stats = await pc.getStats();
        let rttMs = null;
        stats.forEach((report) => {
          if (report.type === "candidate-pair" && report.state === "succeeded" && typeof report.currentRoundTripTime === "number") {
            rttMs = Math.round(report.currentRoundTripTime * 1000);
          }
        });
        if (rttMs !== null) {
          els.hudLatency.textContent = `RTT: ${rttMs} ms`;
        }
      } catch (_) {}
    }, 1500);
  }

  els.btnReconnectVideo.addEventListener("click", () => {
    connectWebRTC();
  });

  // --- HID WebSocket ---
  function connectHIDWebSocket() {
    if (state.ws) {
      state.ws.close();
    }
    const proto = location.protocol === "https:" ? "wss:" : "ws:";
    const qs = state.token ? `?token=${encodeURIComponent(state.token)}` : "";
    const ws = new WebSocket(`${proto}//${location.host}/ws/hid${qs}`);
    state.ws = ws;

    ws.onopen = () => {
      els.hudHid.textContent = "HID: Connected";
      els.hudHid.classList.add("ok");
      els.hudHid.classList.remove("err");
    };
    ws.onclose = () => {
      els.hudHid.textContent = "HID: Disconnected";
      els.hudHid.classList.remove("ok");
      els.hudHid.classList.add("err");
    };
    ws.onerror = () => {
      els.hudHid.textContent = "HID: Error";
      els.hudHid.classList.add("err");
    };
    ws.onmessage = (evt) => {
      try {
        const msg = JSON.parse(evt.data);
        if (msg.type === "typed") {
          els.typeStatus.textContent = `Typed ${msg.chars} characters (${msg.delayMs}ms delay).`;
        } else if (msg.type === "error") {
          els.typeStatus.textContent = `HID Error: ${msg.error}`;
        }
      } catch (_) {}
    };
  }

  function sendHID(payload) {
    if (state.ws && state.ws.readyState === WebSocket.OPEN) {
      state.ws.send(JSON.stringify(payload));
      return true;
    }
    return false;
  }

  // --- BIOS Hotkeys & Release All ---
  document.querySelectorAll("[data-hotkey]").forEach((btn) => {
    btn.addEventListener("click", () => {
      const codes = btn.getAttribute("data-hotkey").split(",");
      sendHID({ type: "hotkey", codes });
    });
  });

  els.btnReleaseAll.addEventListener("click", () => {
    sendHID({ type: "release" });
  });

  // --- Masked Type Password (1Password-friendly) ---
  els.typeDelaySlider.addEventListener("input", () => {
    els.typeDelayValue.textContent = `${els.typeDelaySlider.value} ms`;
  });

  els.btnTypePassword.addEventListener("click", () => {
    const text = els.passwordInput.value;
    if (!text) {
      els.typeStatus.textContent = "Enter or paste a password first.";
      return;
    }
    const delayMs = parseInt(els.typeDelaySlider.value, 10) || 15;
    if (sendHID({ type: "type", text, delayMs })) {
      els.passwordInput.value = "";
      els.typeStatus.textContent = `Typing ${text.length} characters...`;
    } else {
      els.typeStatus.textContent = "HID WebSocket not connected.";
    }
  });

  // --- Desktop Pointer Lock & Keyboard Capture ---
  els.btnPointerLock.addEventListener("click", () => {
    if (document.pointerLockElement) {
      document.exitPointerLock();
    } else if (els.video.requestPointerLock) {
      els.video.requestPointerLock();
    }
  });

  document.addEventListener("pointerlockchange", () => {
    state.pointerLocked = document.pointerLockElement === els.video;
    els.btnPointerLock.classList.toggle("active", state.pointerLocked);
    if (!state.pointerLocked) {
      sendHID({ type: "release" });
    }
  });

  document.addEventListener("mousemove", (e) => {
    if (!state.pointerLocked) return;
    if (e.movementX !== 0 || e.movementY !== 0) {
      sendHID({ type: "mousemove", dx: e.movementX, dy: e.movementY });
    }
  });

  document.addEventListener("mousedown", (e) => {
    if (!state.pointerLocked) return;
    e.preventDefault();
    sendHID({ type: "mousedown", button: e.button });
  });

  document.addEventListener("mouseup", (e) => {
    if (!state.pointerLocked) return;
    e.preventDefault();
    sendHID({ type: "mouseup", button: e.button });
  });

  document.addEventListener("wheel", (e) => {
    if (!state.pointerLocked) return;
    e.preventDefault();
    const delta = e.deltaY > 0 ? -1 : 1;
    sendHID({ type: "wheel", delta });
  }, { passive: false });

  window.addEventListener("keydown", (e) => {
    if (!state.pointerLocked) return;
    if (e.code === "Escape" && e.shiftKey) {
      document.exitPointerLock();
      return;
    }
    e.preventDefault();
    sendHID({ type: "keydown", code: e.code });
  });

  window.addEventListener("keyup", (e) => {
    if (!state.pointerLocked) return;
    e.preventDefault();
    sendHID({ type: "keyup", code: e.code });
  });

  window.addEventListener("blur", () => {
    sendHID({ type: "release" });
  });

  // --- Mobile Touch-Trackpad Mode ---
  els.btnTouchpad.addEventListener("click", () => {
    state.touchpadMode = !state.touchpadMode;
    els.touchpadOverlay.hidden = !state.touchpadMode;
    els.btnTouchpad.classList.toggle("active", state.touchpadMode);
  });

  els.touchpadOverlay.addEventListener("touchstart", (e) => {
    if (e.target.closest("button")) return;
    e.preventDefault();
    const t = e.touches[0];
    state.lastTouch = { x: t.clientX, y: t.clientY, count: e.touches.length, moved: false };
  }, { passive: false });

  els.touchpadOverlay.addEventListener("touchmove", (e) => {
    if (!state.lastTouch || e.target.closest("button")) return;
    e.preventDefault();
    const t = e.touches[0];
    const dx = Math.round(t.clientX - state.lastTouch.x);
    const dy = Math.round(t.clientY - state.lastTouch.y);
    if (Math.abs(dx) > 0 || Math.abs(dy) > 0) {
      state.lastTouch.moved = true;
      if (e.touches.length >= 2) {
        sendHID({ type: "wheel", delta: dy > 0 ? -1 : 1 });
      } else {
        sendHID({ type: "mousemove", dx, dy });
      }
      state.lastTouch.x = t.clientX;
      state.lastTouch.y = t.clientY;
    }
  }, { passive: false });

  els.touchpadOverlay.addEventListener("touchend", (e) => {
    if (!state.lastTouch || e.target.closest("button")) return;
    if (!state.lastTouch.moved) {
      const btn = state.lastTouch.count >= 2 ? 2 : 0;
      sendHID({ type: "mousedown", button: btn });
      setTimeout(() => sendHID({ type: "mouseup", button: btn }), 35);
    }
    state.lastTouch = null;
  });

  function bindTouchClick(el, button) {
    el.addEventListener("click", () => {
      sendHID({ type: "mousedown", button });
      setTimeout(() => sendHID({ type: "mouseup", button }), 40);
    });
  }
  bindTouchClick(els.btnTouchLeft, 0);
  bindTouchClick(els.btnTouchMiddle, 1);
  bindTouchClick(els.btnTouchRight, 2);

  // --- Side Panel Toggle ---
  els.btnTogglePanel.addEventListener("click", () => {
    els.cameraPanel.hidden = !els.cameraPanel.hidden;
  });

  bootstrap();
})();
