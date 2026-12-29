// =========================================================================
// RELAYN BACKSTAGE — private-session control store (in memory)
// -------------------------------------------------------------------------
// The backstage-* lane is the ScreenConnect Backstage style control
// path: a private desktop on the Host that the person sitting there
// cannot see. It is deliberately separate from:
//   desk-*   the older Background Admin JPEG-poll door
//   view-*   the watch-only real-screen door (no input, ever)
//   files / partition / browser-session harvest lanes
//
// Commands live in their own queue. The existing Host poll of
// /api/headless/commands never sees them, so a current Host that
// does not know backstage-* cannot consume or refuse them as
// unknown types. The RelaynBackstage helper polls this queue.
//
// Every backstage command is signed with the machine secret at
// queue time (HMAC-SHA256 over canonical JSON of {id,type,payload}),
// including open, frame, input, launch, signal and end. That is
// stricter than the watch lane, where only view-end is signed.
//
// Presence of the helper, the live session ledger, the latest
// frame and the WebRTC signaling mailbox are in memory: a restart
// drops them and the helper re-checks in, the same standing rule
// as mover presence.
// =========================================================================

import { randomBytes } from "node:crypto";

import {
  headlessCommandSignature,
  type MoverStore
} from "./mover-store.js";

export const BACKSTAGE_COMMAND_TYPES = [
  "backstage-open",
  "backstage-frame",
  "backstage-input",
  "backstage-launch",
  "backstage-end",
  "backstage-signal"
] as const;

export type BackstageCommandType = (typeof BACKSTAGE_COMMAND_TYPES)[number];

export function isBackstageCommandType(
  value: string
): value is BackstageCommandType {
  return (BACKSTAGE_COMMAND_TYPES as readonly string[]).includes(value);
}

export interface BackstageCommand {
  id: string;
  account: string;
  machineId: string;
  type: BackstageCommandType;
  payload: Record<string, unknown>;
  signature: string;
  createdAt: string;
  status: "pending" | "delivered" | "done";
  result?: unknown;
  resultAt?: string;
}

export interface BackstageSessionRecord {
  sessionId: string;
  state: "live" | "ended";
  openedAt: string;
  endedAt?: string;
  endedBy?: "admin" | "idle" | "helper-gone";
  framesServed: number;
  width?: number;
  height?: number;
}

export interface BackstageHelperPresence {
  lastSeenMs: number;
  hostname: string;
  runMode: string;
}

export interface BackstageFrame {
  seq: number;
  width: number;
  height: number;
  mime: string;
  data: string; // base64 JPEG
  at: string;
  cursorX?: number;
  cursorY?: number;
}

export interface BackstageSignal {
  from: "host" | "viewer";
  kind: "offer" | "answer" | "ice" | "bye";
  payload: unknown;
  at: string;
}

function rfc3339Now(): string {
  return new Date().toISOString().replace(/\.\d{3}Z$/, "Z");
}

function helperKey(account: string, machineId: string): string {
  return `${account}\0${machineId}`;
}

const HELPER_ONLINE_MS = 30_000;
const MAX_SIGNALS = 64;
const MAX_INPUT_EVENTS = 256;

export class BackstageStore {
  private commands = new Map<string, BackstageCommand>();
  private sessions = new Map<string, BackstageSessionRecord>();
  private helpers = new Map<string, BackstageHelperPresence>();
  private frames = new Map<string, BackstageFrame>();
  private signals = new Map<string, BackstageSignal[]>();

  constructor(private readonly moverStore: MoverStore) {}

  noteHelper(
    account: string,
    machineId: string,
    info: { hostname?: string; runMode?: string }
  ): void {
    this.helpers.set(helperKey(account, machineId), {
      lastSeenMs: Date.now(),
      hostname: typeof info.hostname === "string" ? info.hostname.slice(0, 128) : "",
      runMode: typeof info.runMode === "string" ? info.runMode.slice(0, 32) : ""
    });
  }

  listOnlineHelpers(): Array<{ account: string; machineId: string; hostname: string }> {
    const out: Array<{ account: string; machineId: string; hostname: string }> = [];
    for (const [key, rec] of this.helpers) {
      if (Date.now() - rec.lastSeenMs > HELPER_ONLINE_MS) continue;
      const split = key.indexOf("\0");
      if (split <= 0) continue;
      out.push({
        account: key.slice(0, split),
        machineId: key.slice(split + 1),
        hostname: rec.hostname
      });
    }
    return out;
  }

  helperOnline(account: string, machineId: string): boolean {
    const rec = this.helpers.get(helperKey(account, machineId));
    if (!rec) return false;
    return Date.now() - rec.lastSeenMs <= HELPER_ONLINE_MS;
  }

  helperView(account: string, machineId: string): {
    online: boolean;
    lastSeen: string | null;
    hostname: string;
    runMode: string;
  } {
    const rec = this.helpers.get(helperKey(account, machineId));
    if (!rec) {
      return { online: false, lastSeen: null, hostname: "", runMode: "" };
    }
    return {
      online: Date.now() - rec.lastSeenMs <= HELPER_ONLINE_MS,
      lastSeen: new Date(rec.lastSeenMs).toISOString().replace(/\.\d{3}Z$/, "Z"),
      hostname: rec.hostname,
      runMode: rec.runMode
    };
  }

  sessionOf(account: string, machineId: string): BackstageSessionRecord | null {
    const rec = this.sessions.get(helperKey(account, machineId));
    return rec ? { ...rec } : null;
  }

  queueCommand(
    account: string,
    machineId: string,
    type: BackstageCommandType,
    payload: Record<string, unknown>
  ): BackstageCommand | undefined {
    const machine = this.moverStore.getHeadlessMachine(account, machineId);
    if (!machine || machine.retiredAt) return undefined;
    const cmd: BackstageCommand = {
      id: `bsc-${randomBytes(10).toString("hex")}`,
      account,
      machineId,
      type,
      payload,
      signature: "",
      createdAt: rfc3339Now(),
      status: "pending"
    };
    cmd.signature = headlessCommandSignature(machine.secret, cmd);
    this.commands.set(cmd.id, cmd);
    return cmd;
  }

  takeCommands(
    account: string,
    machineId: string
  ): Array<{
    id: string;
    type: string;
    payload: Record<string, unknown>;
    signature: string;
  }> {
    const out: BackstageCommand[] = [];
    for (const cmd of this.commands.values()) {
      if (
        cmd.account === account &&
        cmd.machineId === machineId &&
        cmd.status === "pending"
      ) {
        cmd.status = "delivered";
        out.push(cmd);
      }
    }
    out.sort((a, b) => (a.createdAt < b.createdAt ? -1 : 1));
    return out.map((cmd) => ({
      id: cmd.id,
      type: cmd.type,
      payload: cmd.payload,
      signature: cmd.signature
    }));
  }

  getCommand(account: string, commandId: string): BackstageCommand | undefined {
    const cmd = this.commands.get(commandId);
    if (!cmd || cmd.account !== account) return undefined;
    return cmd;
  }

  storeResult(
    account: string,
    machineId: string,
    commandId: string,
    result: unknown
  ): boolean {
    const cmd = this.commands.get(commandId);
    if (!cmd || cmd.account !== account || cmd.machineId !== machineId) {
      return false;
    }
    cmd.result = result;
    cmd.resultAt = rfc3339Now();
    cmd.status = "done";
    this.foldResult(account, machineId, cmd, result);
    return true;
  }

  putFrame(account: string, machineId: string, frame: BackstageFrame): void {
    this.frames.set(helperKey(account, machineId), frame);
    const sess = this.sessions.get(helperKey(account, machineId));
    if (sess && sess.state === "live" && frame.seq > sess.framesServed) {
      sess.framesServed = frame.seq;
    }
  }

  latestFrame(account: string, machineId: string): BackstageFrame | null {
    return this.frames.get(helperKey(account, machineId)) ?? null;
  }

  pushSignal(
    account: string,
    machineId: string,
    signal: BackstageSignal
  ): void {
    const key = helperKey(account, machineId);
    const list = this.signals.get(key) ?? [];
    list.push(signal);
    while (list.length > MAX_SIGNALS) list.shift();
    this.signals.set(key, list);
  }

  takeSignals(
    account: string,
    machineId: string,
    forSide: "host" | "viewer"
  ): BackstageSignal[] {
    const key = helperKey(account, machineId);
    const list = this.signals.get(key) ?? [];
    const mine = list.filter((s) => s.from !== forSide);
    const keep = list.filter((s) => s.from === forSide);
    this.signals.set(key, keep);
    return mine;
  }

  clampInputPayload(
    body: Record<string, unknown>
  ): Record<string, unknown> | null {
    if (!Array.isArray(body.events)) return null;
    return { events: body.events.slice(0, MAX_INPUT_EVENTS) };
  }

  private foldResult(
    account: string,
    machineId: string,
    cmd: BackstageCommand,
    result: unknown
  ): void {
    const key = helperKey(account, machineId);
    const rep =
      typeof result === "object" && result !== null
        ? (result as Record<string, unknown>)
        : {};
    if (cmd.type === "backstage-open") {
      if (typeof rep.error === "string" && rep.error !== "") return;
      const sessionId =
        typeof rep.sessionId === "string" && rep.sessionId !== ""
          ? rep.sessionId
          : cmd.id;
      this.sessions.set(key, {
        sessionId,
        state: "live",
        openedAt:
          typeof rep.openedAt === "string" ? rep.openedAt : rfc3339Now(),
        framesServed: 0,
        width: typeof rep.width === "number" ? rep.width : undefined,
        height: typeof rep.height === "number" ? rep.height : undefined
      });
    }
    if (cmd.type === "backstage-end") {
      const cur = this.sessions.get(key);
      if (cur && cur.state === "live") {
        cur.state = "ended";
        cur.endedAt = rfc3339Now();
        cur.endedBy = "admin";
      }
      this.frames.delete(key);
      this.signals.delete(key);
    }
    if (cmd.type === "backstage-frame") {
      const data = typeof rep.data === "string" ? rep.data : "";
      if (data) {
        this.putFrame(account, machineId, {
          seq: typeof rep.seq === "number" ? Math.floor(rep.seq) : 0,
          width: typeof rep.width === "number" ? rep.width : 0,
          height: typeof rep.height === "number" ? rep.height : 0,
          mime: "image/jpeg",
          data,
          at: rfc3339Now(),
          cursorX: typeof rep.cursorX === "number" ? rep.cursorX : undefined,
          cursorY: typeof rep.cursorY === "number" ? rep.cursorY : undefined
        });
      }
    }
  }
}
