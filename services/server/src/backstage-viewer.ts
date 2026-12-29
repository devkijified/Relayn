// =========================================================================
// RELAYN BACKSTAGE — browser Viewer (desktop and phone)
// -------------------------------------------------------------------------
// Self-contained page. Touch maps to mouse. Frames arrive over
// WebRTC data channels when ICE succeeds, and over the HTTPS
// mailbox when it does not (phone hotspot / symmetric NAT).
// Input always travels through the signed cloud command path:
// the Viewer never holds the machine secret.
// =========================================================================

export const BACKSTAGE_VIEWER_HTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1, maximum-scale=1, user-scalable=no">
<title>Relayn Backstage BETA</title>
<style>
  :root { color-scheme: dark; }
  * { box-sizing: border-box; }
  html, body { margin: 0; height: 100%; background: #14110e; color: #f2ebe3;
    font: 15px/1.4 system-ui, sans-serif; }
  body { display: flex; flex-direction: column; min-height: 100dvh; }
  header { padding: 10px 12px; background: #1a1511; border-bottom: 1px solid #2a221c; flex: none; }
  h1 { font-size: 16px; margin: 0 0 4px; }
  .meta { color: #a89a8c; font-size: 12px; margin: 0; }
  #status { margin: 6px 0 0; font-size: 13px; white-space: pre-wrap; }
  #status.err { color: #f0a8a0; }
  #stage { position: relative; width: 100%; flex: 1 1 auto; min-height: 180px; background: #0c0a08;
    touch-action: none; overflow: hidden; }
  #frame { width: 100%; height: 100%; object-fit: contain; display: block; background: #0c0a08; }
  .bar { display: flex; flex-wrap: wrap; gap: 8px; padding: 8px 12px; background: #1a1511;
    border-top: 1px solid #2a221c; flex: none; }
  input[type=text] { flex: 1 1 8rem; min-width: 7rem; font: inherit; padding: 8px;
    border: 1px solid #3a3028; border-radius: 8px; background: #241e18; color: #f2ebe3; }
  button { font: inherit; padding: 8px 12px; border-radius: 8px; border: 1px solid #3a3028;
    background: #2a221c; color: #f2ebe3; }
  button.primary { background: #3d5a40; border-color: #3d5a40; }
  .hint { padding: 0 12px 10px; flex: none; }
  .beta { display: inline-block; margin-left: 8px; padding: 1px 7px; border-radius: 999px;
    background: #6a4b16; color: #ffe7b0; font-size: 11px; letter-spacing: 0.04em; }
</style>
</head>
<body>
<header>
  <h1>Backstage session <span class="beta">BETA</span></h1>
  <p class="meta">This Viewer talks only to the server that served this page. It does not replace live Relayn.</p>
  <p class="meta" id="who"></p>
  <p id="status">Opening the private session.</p>
</header>
<div id="stage"><img id="frame" alt="Private backstage desktop" draggable="false"></div>
<div class="bar">
  <input type="text" id="prog" placeholder="Program, for example notepad" autocomplete="off">
  <button type="button" id="launch">Launch</button>
  <input type="text" id="typebox" placeholder="Type here to send keys" autocomplete="off">
  <button type="button" id="cad">Admin task</button>
  <button type="button" class="primary" id="end">End session</button>
</div>
<p class="meta hint">This is the private desktop. The person at the laptop does not see it.
Touch moves, taps click, drag holds the button, and the Type box sends keys.
A UAC prompt raised by the local user still appears on the real screen.</p>
<script>
(function () {
  var qs = new URLSearchParams(location.search);
  var key = qs.get("key") || "";
  var accountId = qs.get("accountId") || "";
  var machineId = decodeURIComponent(location.pathname.split("/").pop() || "");
  var statusEl = document.getElementById("status");
  var img = document.getElementById("frame");
  var stage = document.getElementById("stage");
  var session = null, frameW = 1280, frameH = 800, gen = 0, timer = null;
  var pc = null, framesCh = null, inputCh = null, rtcLive = false;
  var pointerDown = false, lastTouch = 0;

  document.getElementById("who").textContent =
    "Machine " + machineId + " · account " + accountId;

  function say(msg, err) {
    statusEl.textContent = msg || "";
    statusEl.classList.toggle("err", !!err);
  }
  function headers() {
    return { "Content-Type": "application/json", "X-Console-Key": key };
  }
  async function api(path, body) {
    var res = await fetch(path, {
      method: body === undefined ? "GET" : "POST",
      headers: headers(),
      body: body === undefined ? undefined : JSON.stringify(body || {})
    });
    var data = await res.json().catch(function () { return {}; });
    if (!res.ok) throw new Error(data.message || data.error || ("HTTP " + res.status));
    return data;
  }
  function machinePath(tail) {
    return "/mover/console/api/machines/" + encodeURIComponent(machineId) +
      "/backstage/" + tail + (tail.indexOf("?") >= 0 ? "&" : "?") +
      "accountId=" + encodeURIComponent(accountId);
  }
  async function queue(action, body) {
    body = body || {};
    body.accountId = accountId;
    var data = await api("/mover/console/api/machines/" +
      encodeURIComponent(machineId) + "/backstage/" + action, body);
    return data.commandId;
  }
  async function waitResult(commandId) {
    for (var i = 0; i < 80; i++) {
      var res = await fetch("/mover/console/api/machines/" +
        encodeURIComponent(machineId) + "/backstage/result/" +
        encodeURIComponent(commandId) + "?accountId=" +
        encodeURIComponent(accountId), { headers: { "X-Console-Key": key } });
      if (res.ok) {
        var data = await res.json();
        if (data.status === "done") return data.result;
      }
      await new Promise(function (r) { setTimeout(r, 250); });
    }
    throw new Error("Timed out waiting for the Host helper.");
  }
  function showFrame(data, w, h, seq) {
    if (!data) return;
    img.src = data.indexOf("data:") === 0 ? data : ("data:image/jpeg;base64," + data);
    if (w) frameW = w;
    if (h) frameH = h;
    say("Private session live · frame " + (seq || 0) +
      (rtcLive ? " · WebRTC" : " · cloud relay"));
  }
  function coordsFromClient(clientX, clientY) {
    var r = img.getBoundingClientRect();
    var w = frameW || r.width, h = frameH || r.height;
    var x = (clientX - r.left) * w / Math.max(1, r.width);
    var y = (clientY - r.top) * h / Math.max(1, r.height);
    return {
      x: Math.max(0, Math.min(w - 1, Math.round(x))),
      y: Math.max(0, Math.min(h - 1, Math.round(y)))
    };
  }
  async function sendInput(events) {
    if (!session) return;
    if (rtcLive && inputCh && inputCh.readyState === "open") {
      try { inputCh.send(JSON.stringify({ kind: "input-request", events: events })); }
      catch (e) { /* cloud path below still runs */ }
    }
    try {
      var id = await queue("input", { events: events });
      await waitResult(id);
    } catch (e) { /* next frame shows the truth */ }
  }
  function bindPointer() {
    function down(x, y, button) {
      pointerDown = true;
      var c = coordsFromClient(x, y);
      sendInput([
        { kind: "move", x: c.x, y: c.y },
        { kind: "down", x: c.x, y: c.y, button: button || "left" }
      ]);
    }
    function move(x, y) {
      if (!pointerDown) {
        var c = coordsFromClient(x, y);
        sendInput([{ kind: "move", x: c.x, y: c.y }]);
        return;
      }
      var d = coordsFromClient(x, y);
      sendInput([{ kind: "move", x: d.x, y: d.y }]);
    }
    function up(x, y, button) {
      var c = coordsFromClient(x, y);
      pointerDown = false;
      sendInput([{ kind: "up", x: c.x, y: c.y, button: button || "left" }]);
    }
    stage.addEventListener("mousedown", function (e) {
      e.preventDefault();
      down(e.clientX, e.clientY, e.button === 2 ? "right" : "left");
    });
    window.addEventListener("mousemove", function (e) {
      if (!session) return;
      if (!pointerDown && e.target !== img && e.target !== stage) return;
      move(e.clientX, e.clientY);
    });
    window.addEventListener("mouseup", function (e) {
      if (!pointerDown) return;
      up(e.clientX, e.clientY, e.button === 2 ? "right" : "left");
    });
    stage.addEventListener("contextmenu", function (e) { e.preventDefault(); });
    stage.addEventListener("wheel", function (e) {
      e.preventDefault();
      var c = coordsFromClient(e.clientX, e.clientY);
      sendInput([{ kind: "wheel", x: c.x, y: c.y, delta: e.deltaY > 0 ? -120 : 120 }]);
    }, { passive: false });
    stage.addEventListener("touchstart", function (e) {
      e.preventDefault();
      var t = e.changedTouches[0];
      lastTouch = Date.now();
      down(t.clientX, t.clientY, "left");
    }, { passive: false });
    stage.addEventListener("touchmove", function (e) {
      e.preventDefault();
      var t = e.changedTouches[0];
      move(t.clientX, t.clientY);
    }, { passive: false });
    stage.addEventListener("touchend", function (e) {
      e.preventDefault();
      var t = e.changedTouches[0];
      up(t.clientX, t.clientY, "left");
    }, { passive: false });
  }
  var named = { Enter: "Enter", Escape: "Escape", Backspace: "Backspace", Tab: "Tab",
    Delete: "Delete", Home: "Home", End: "End", PageUp: "PageUp", PageDown: "PageDown",
    ArrowLeft: "Left", ArrowUp: "Up", ArrowRight: "Right", ArrowDown: "Down",
    Shift: "Shift", Control: "Control", Alt: "Alt", " ": "Space" };
  window.addEventListener("keydown", function (e) {
    if (!session) return;
    if (e.target && (e.target.id === "prog" || e.target.id === "typebox")) return;
    if (named[e.key] || (e.key && e.key.length > 1)) {
      e.preventDefault();
      var k = named[e.key] || e.key;
      sendInput([{ kind: "keydown", key: k }, { kind: "keyup", key: k }]);
    } else if (e.key && e.key.length === 1 && !e.ctrlKey && !e.metaKey) {
      e.preventDefault();
      sendInput([{ kind: "text", text: e.key }]);
    }
  });
  async function pumpFrames(g) {
    if (g !== gen || !session) return;
    if (!rtcLive) {
      try {
        var latest = await api(machinePath("frame"));
        if (g !== gen || !session) return;
        if (latest && latest.data) showFrame(latest.data, latest.width, latest.height, latest.seq);
      } catch (e) {
        if (g === gen) say("Frame failed: " + e.message, true);
      }
    }
    if (g === gen && session) timer = setTimeout(function () { pumpFrames(g); }, rtcLive ? 1000 : 200);
  }
  async function pumpSignals(g) {
    if (g !== gen || !session || !pc) return;
    try {
      var data = await api(machinePath("signal"));
      var list = (data && data.signals) || [];
      for (var i = 0; i < list.length; i++) {
        var s = list[i];
        if (s.kind === "offer" && s.payload) {
          await pc.setRemoteDescription(s.payload);
          var answer = await pc.createAnswer();
          await pc.setLocalDescription(answer);
          await api("/mover/console/api/machines/" + encodeURIComponent(machineId) +
            "/backstage/signal", { accountId: accountId, kind: "answer", payload: pc.localDescription });
        } else if (s.kind === "ice" && s.payload) {
          try { await pc.addIceCandidate(s.payload); } catch (e) {}
        }
      }
    } catch (e) {}
    if (g === gen && session) setTimeout(function () { pumpSignals(g); }, 400);
  }
  async function startRtc() {
    if (!window.RTCPeerConnection) return;
    pc = new RTCPeerConnection({ iceServers: [{ urls: "stun:stun.l.google.com:19302" }] });
    pc.ondatachannel = function (ev) {
      var ch = ev.channel;
      if (ch.label === "frames") {
        framesCh = ch;
        ch.onmessage = function (msg) {
          try {
            var body = typeof msg.data === "string" ? JSON.parse(msg.data) : null;
            if (body && body.data) {
              rtcLive = true;
              showFrame(body.data, body.width, body.height, body.seq);
            }
          } catch (e) {}
        };
      }
      if (ch.label === "input") inputCh = ch;
    };
    pc.onicecandidate = function (ev) {
      if (!ev.candidate) return;
      api("/mover/console/api/machines/" + encodeURIComponent(machineId) +
        "/backstage/signal", { accountId: accountId, kind: "ice", payload: ev.candidate.toJSON() })
        .catch(function () {});
    };
    pumpSignals(gen);
  }
  async function start() {
    try {
      var id = await queue("open", { width: 1280, height: 800, launch: ["explorer.exe"] });
      var res = await waitResult(id);
      if (res && res.error) throw new Error(res.error);
      session = res;
      frameW = res.width || 1280;
      frameH = res.height || 800;
      say("Private session live. Waiting for the first frame.");
      bindPointer();
      startRtc();
      pumpFrames(++gen);
    } catch (e) {
      say("Could not open backstage: " + (e.message || String(e)), true);
    }
  }
  document.getElementById("launch").addEventListener("click", async function () {
    var prog = document.getElementById("prog").value.trim();
    if (!prog || !session) return;
    try {
      var id = await queue("launch", { program: prog, args: [], elevated: false });
      var res = await waitResult(id);
      if (res && res.error) say("Launch failed: " + res.error, true);
    } catch (e) { say("Launch failed: " + e.message, true); }
  });
  document.getElementById("typebox").addEventListener("keydown", function (e) {
    if (!session) return;
    if (named[e.key] || (e.key && e.key.length > 1)) {
      e.preventDefault();
      var k = named[e.key] || e.key;
      sendInput([{ kind: "keydown", key: k }, { kind: "keyup", key: k }]);
    }
  });
  document.getElementById("typebox").addEventListener("input", function (e) {
    if (!session) return;
    var box = e.target;
    if (box.value) {
      sendInput([{ kind: "text", text: box.value }]);
      box.value = "";
    }
  });
  document.getElementById("cad").addEventListener("click", async function () {
    if (!session) return;
    try {
      var id = await queue("launch", { program: "cmd.exe", args: ["/c", "whoami"], elevated: true });
      var res = await waitResult(id);
      if (res && res.error) say("Admin task failed: " + res.error, true);
      else say("Admin task launched in the private session.");
    } catch (e) { say("Admin task failed: " + e.message, true); }
  });
  document.getElementById("end").addEventListener("click", async function () {
    gen++;
    if (timer) { clearTimeout(timer); timer = null; }
    session = null;
    rtcLive = false;
    if (pc) { try { pc.close(); } catch (e) {} pc = null; }
    try {
      var id = await queue("end", {});
      var res = await waitResult(id);
      if (res && res.error) say("End failed: " + res.error, true);
      else say("Session ended. The private desktop is closed.");
    } catch (e) { say("End failed: " + e.message, true); }
  });
  start();
})();
</script>
</body>
</html>
`;
