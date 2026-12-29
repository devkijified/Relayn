// Backstage lane tests: signed private-session control, separate
// from the headless command queue, view-* watch-only rule intact.

import { spawn } from "node:child_process";
import { createHmac } from "node:crypto";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

const serverDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const tsxCli = path.join(serverDir, "node_modules", "tsx", "dist", "cli.mjs");
const CONSOLE_KEY = "test-console-key";
const ACC = "acctBackstage01";
const MID = "machine-backstage-1";

let passed = 0;
let failed = 0;
function check(name, cond, extra = "") {
  if (cond) {
    passed++;
    console.log(`  PASS ${name}`);
  } else {
    failed++;
    console.log(`  FAIL ${name} ${extra}`);
  }
}

function boot(port, extraEnv) {
  const child = spawn(process.execPath, [tsxCli, "src/index.ts"], {
    cwd: serverDir,
    env: {
      ...process.env,
      HOST: "127.0.0.1",
      PORT: String(port),
      CORS_ORIGIN: "",
      MOVER_DATA_DIR: extraEnv.MOVER_DATA_DIR,
      MOVER_CONSOLE_KEY: CONSOLE_KEY,
      RELAYN_BETA: "1",
      ...extraEnv
    },
    stdio: ["ignore", "pipe", "pipe"],
    detached: true
  });
  child.stderr.on("data", (d) => process.stderr.write(`[srv ${port}] ${d}`));
  return child;
}

function killTree(child) {
  try { process.kill(-child.pid, "SIGKILL"); } catch { try { child.kill("SIGKILL"); } catch {} }
}

async function waitHealth(port) {
  for (let i = 0; i < 60; i++) {
    try {
      const r = await fetch(`http://127.0.0.1:${port}/health`);
      if (r.ok) return true;
    } catch {}
    await new Promise((r) => setTimeout(r, 250));
  }
  return false;
}

const canon = (v) =>
  v === null || typeof v !== "object"
    ? JSON.stringify(v)
    : Array.isArray(v)
      ? `[${v.map(canon).join(",")}]`
      : `{${Object.keys(v).sort().map((k) => `${JSON.stringify(k)}:${canon(v[k])}`).join(",")}}`;

async function main() {
  const port = 18791;
  const dataDir = mkdtempSync(path.join(tmpdir(), "relayn-backstage-"));
  const child = boot(port, { MOVER_DATA_DIR: dataDir });
  const base = `http://127.0.0.1:${port}`;
  try {
    check("server health", await waitHealth(port));
    const health = await (await fetch(`${base}/health`)).json();
    check("beta health is labeled and not live", health.beta === true && health.service === "relayn-server-beta", JSON.stringify(health));
    const betaPage = await fetch(`${base}/beta`);
    const betaHtml = await betaPage.text();
    check("beta landing refuses live replacement copy", betaPage.status === 200 && betaHtml.includes("not live Relayn"));

    const enroll = await fetch(`${base}/api/headless/enroll`, {
      method: "POST",
      headers: { "content-type": "application/json", "x-account-id": ACC },
      body: JSON.stringify({
        machineId: MID,
        name: "KIJITECH",
        os: "windows",
        profiles: [],
        capabilities: { desktop: true }
      })
    });
    const enrolled = await enroll.json();
    check("enroll returns a machine secret", enroll.status === 200 && !!enrolled.machineSecret, JSON.stringify(enrolled));
    const SECRET = enrolled.machineSecret;
    const MAUTH = {
      "x-account-id": ACC,
      "x-machine-id": MID,
      "x-machine-secret": SECRET
    };
    const KH = { "content-type": "application/json", "x-console-key": CONSOLE_KEY };

    const page = await fetch(`${base}/mover/console/backstage/${MID}?key=${CONSOLE_KEY}&accountId=${ACC}`);
    const html = await page.text();
    check("console serves the backstage viewer page", page.status === 200 && html.includes("Backstage session"));
    check("viewer is labeled BETA", html.includes("BETA") && html.includes("does not replace live Relayn"));
    check("viewer maps touch to mouse", html.includes("touchstart") && html.includes("sendInput"));
    check("viewer never mentions view-input", !html.includes("view-input"));
    check("viewer stays off Default glass copy", html.includes("private desktop"));

    const denied = await fetch(`${base}/mover/console/backstage/${MID}`);
    check("viewer page 404s without the console key", denied.status === 404);

    const openRes = await fetch(`${base}/mover/console/api/machines/${MID}/backstage/open`, {
      method: "POST",
      headers: KH,
      body: JSON.stringify({ accountId: ACC, width: 1280, height: 800, launch: ["explorer.exe"] })
    });
    const opened = await openRes.json();
    check("backstage-open is queued and signed", openRes.status === 200 && /^[0-9a-f]{64}$/.test(opened.signature ?? ""), JSON.stringify(opened));

    const headlessPoll = await fetch(`${base}/api/headless/commands`, { headers: MAUTH });
    const headlessCmds = await headlessPoll.json();
    check(
      "existing Host poll does not receive backstage commands",
      Array.isArray(headlessCmds) && headlessCmds.every((c) => !String(c.type || "").startsWith("backstage-")),
      JSON.stringify(headlessCmds)
    );

    const poll = await fetch(`${base}/api/backstage/commands`, { headers: MAUTH });
    const cmds = await poll.json();
    const openCmd = (cmds ?? []).find((c) => c.id === opened.commandId);
    const expectOpen = createHmac("sha256", SECRET)
      .update(canon({
        id: opened.commandId,
        type: "backstage-open",
        payload: { width: 1280, height: 800, launch: ["explorer.exe"] }
      }))
      .digest("hex");
    check(
      "backstage-open signature verifies against canonical JSON + machine secret",
      !!openCmd && openCmd.signature === expectOpen && openCmd.signature === opened.signature,
      JSON.stringify(openCmd)
    );

    await fetch(`${base}/api/backstage/commands/${opened.commandId}/result`, {
      method: "POST",
      headers: { ...MAUTH, "content-type": "application/json" },
      body: JSON.stringify({
        result: { sessionId: "bs-1", state: "live", width: 1280, height: 800 }
      })
    });
    const sess = await fetch(
      `${base}/mover/console/api/machines/${MID}/backstage/session?accountId=${ACC}`,
      { headers: { "x-console-key": CONSOLE_KEY } }
    );
    const sessBody = await sess.json();
    check("session ledger goes live", sessBody.session?.state === "live", JSON.stringify(sessBody));

    const inputRes = await fetch(`${base}/mover/console/api/machines/${MID}/backstage/input`, {
      method: "POST",
      headers: KH,
      body: JSON.stringify({
        accountId: ACC,
        events: [{ kind: "down", x: 10, y: 20, button: "left" }]
      })
    });
    const inputQ = await inputRes.json();
    const inputPoll = await (await fetch(`${base}/api/backstage/commands`, { headers: MAUTH })).json();
    const inputCmd = inputPoll.find((c) => c.id === inputQ.commandId);
    const expectInput = createHmac("sha256", SECRET)
      .update(canon({
        id: inputQ.commandId,
        type: "backstage-input",
        payload: { events: [{ kind: "down", x: 10, y: 20, button: "left" }] }
      }))
      .digest("hex");
    check(
      "backstage-input is signed (harder than the watch lane)",
      !!inputCmd && inputCmd.signature === expectInput,
      JSON.stringify(inputCmd)
    );

    const viewPage = await fetch(`${base}/mover/console/view/${MID}?key=${CONSOLE_KEY}&accountId=${ACC}`);
    const viewHtml = await viewPage.text();
    check(
      "view page stays watch-only (no input wiring)",
      viewPage.status === 200 && !viewHtml.includes("view-input") && !viewHtml.includes("desk-input")
    );

    await fetch(`${base}/api/backstage/frame`, {
      method: "POST",
      headers: { ...MAUTH, "content-type": "application/json" },
      body: JSON.stringify({ seq: 1, width: 8, height: 8, data: "AAAA" })
    });
    const frame = await fetch(
      `${base}/mover/console/api/machines/${MID}/backstage/frame?accountId=${ACC}`,
      { headers: { "x-console-key": CONSOLE_KEY } }
    );
    const frameBody = await frame.json();
    check("HTTPS frame mailbox serves the latest private frame", frameBody.data === "AAAA" && frameBody.seq === 1);

    const endRes = await fetch(`${base}/mover/console/api/machines/${MID}/backstage/end`, {
      method: "POST",
      headers: KH,
      body: JSON.stringify({ accountId: ACC })
    });
    const endQ = await endRes.json();
    check("backstage-end is signed", /^[0-9a-f]{64}$/.test(endQ.signature ?? ""));

    const deskOpen = await fetch(`${base}/mover/console/api/machines/${MID}/desk-open`, {
      method: "POST",
      headers: KH,
      body: JSON.stringify({ accountId: ACC })
    });
    check("existing desk-open door still queues", deskOpen.status === 200);

    const viewOpen = await fetch(`${base}/mover/console/api/machines/${MID}/view-open`, {
      method: "POST",
      headers: KH,
      body: JSON.stringify({ accountId: ACC })
    });
    check("existing view-open door still queues", viewOpen.status === 200);
  } finally {
    killTree(child);
  }

  console.log(`\n${passed} passed, ${failed} failed`);
  process.exit(failed ? 1 : 0);
}

main().catch((err) => {
  console.error(err);
  process.exit(1);
});
