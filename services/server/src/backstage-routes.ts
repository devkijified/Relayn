// =========================================================================
// RELAYN BACKSTAGE — HTTP routes (Fastify plugin)
// -------------------------------------------------------------------------
// Machine channel (X-Account-Id + X-Machine-Id + X-Machine-Secret):
//   POST /api/backstage/heartbeat
//   GET  /api/backstage/commands
//   POST /api/backstage/commands/:id/result
//   POST /api/backstage/frame
//   POST /api/backstage/signal
//   GET  /api/backstage/signal
//
// Console operator channel (X-Console-Key), same gate shape as the
// existing desk/view console doors:
//   GET  /mover/console/backstage/:machineId
//   POST /mover/console/api/machines/:machineId/backstage/{open,input,launch,end,signal}
//   GET  /mover/console/api/machines/:machineId/backstage/{frame,signal,session,result/:id}
//
// Headless operator channel (X-Account-Id, plus X-Admin-Key when bound):
//   POST /api/backstage/operator/{open,input,launch,end}
//
// This plugin never queues desk-*, view-*, files-*, start, or
// browser-session commands. view-* stays watch-only.
// =========================================================================

import type { FastifyInstance, FastifyReply, FastifyRequest } from "fastify";

import { needAdminKey } from "./admin-key.js";
import type { LicenseStore } from "./license-store.js";
import { MACHINE_RETIRED_MESSAGE } from "./mover-headless.js";
import {
  isValidHeadlessMachineId,
  type MoverStore
} from "./mover-store.js";
import {
  BackstageStore,
  isBackstageCommandType,
  type BackstageCommandType
} from "./backstage-store.js";
import { BACKSTAGE_VIEWER_HTML } from "./backstage-viewer.js";

const ACCOUNT_ID_RE = /^[A-Za-z0-9_-]{8,64}$/;
const BODY_LIMIT = 16 * 1024 * 1024;

function accountOf(request: FastifyRequest): string {
  const id = request.headers["x-account-id"];
  if (typeof id !== "string" || !ACCOUNT_ID_RE.test(id)) return "";
  return id;
}

export async function backstageRoutes(
  app: FastifyInstance,
  options: {
    moverStore: MoverStore;
    backstageStore: BackstageStore;
    licenseStore?: LicenseStore;
  }
): Promise<void> {
  const { moverStore, backstageStore, licenseStore } = options;
  const consoleKey = process.env.MOVER_CONSOLE_KEY ?? "";

  function consoleGate(request: FastifyRequest, reply: FastifyReply): boolean {
    const provided =
      (request.headers["x-console-key"] as string | undefined) ??
      ((request.query as { key?: string } | undefined)?.key ?? "");
    if (!consoleKey || provided !== consoleKey) {
      reply.code(404).send({ error: "not found" });
      return false;
    }
    return true;
  }

  function needLiveMachine(
    request: FastifyRequest,
    reply: FastifyReply
  ): { acc: string; machineId: string } | undefined {
    const acc = accountOf(request);
    if (!acc) {
      reply.code(401).send({ error: "valid X-Account-Id required" });
      return undefined;
    }
    const machineId = request.headers["x-machine-id"];
    const secret = request.headers["x-machine-secret"];
    if (typeof machineId !== "string" || typeof secret !== "string") {
      reply.code(401).send({ error: "X-Machine-Id and X-Machine-Secret required" });
      return undefined;
    }
    let machine = moverStore.verifyHeadlessMachine(acc, machineId, secret);
    if (!machine && (process.env.RELAYN_BETA === "1" || process.env.RELAYN_BETA === "true")) {
      // BETA only: HostBeta reuses the live machine id/secret and
      // does not re-enroll. Adopt that identity on first contact
      // instead of requiring a fake preview machine.
      machine = moverStore.adoptHeadlessMachine(acc, machineId, secret);
    }
    if (!machine) {
      reply.code(401).send({ error: "machine auth failed" });
      return undefined;
    }
    if (machine.retiredAt) {
      reply.code(403).send({
        error: "MACHINE_RETIRED",
        message: MACHINE_RETIRED_MESSAGE
      });
      return undefined;
    }
    return { acc, machineId };
  }

  function consoleAccount(
    reply: FastifyReply,
    body: Record<string, unknown> | null,
    query: Record<string, unknown> | null
  ): string | undefined {
    const raw = String(body?.accountId ?? query?.accountId ?? "");
    if (!ACCOUNT_ID_RE.test(raw)) {
      reply.code(400).send({
        error: "INVALID_ACCOUNT",
        message: "accountId must be 8-64 URL-safe characters."
      });
      return undefined;
    }
    return raw;
  }

  function queueFor(
    reply: FastifyReply,
    acc: string,
    machineId: string,
    type: BackstageCommandType,
    payload: Record<string, unknown>
  ) {
    if (!isValidHeadlessMachineId(machineId)) {
      return reply.code(404).send({
        error: "MACHINE_NOT_FOUND",
        message: "No such machine for this account."
      });
    }
    const cmd = backstageStore.queueCommand(acc, machineId, type, payload);
    if (!cmd) {
      return reply.code(404).send({
        error: "MACHINE_NOT_FOUND",
        message: "No such machine for this account."
      });
    }
    return { commandId: cmd.id, signature: cmd.signature };
  }

  // ----- machine channel ------------------------------------------------

  app.post("/api/backstage/heartbeat", async (request, reply) => {
    const found = needLiveMachine(request, reply);
    if (!found) return;
    const body = (request.body ?? {}) as Record<string, unknown>;
    backstageStore.noteHelper(found.acc, found.machineId, {
      hostname: typeof body.hostname === "string" ? body.hostname : "",
      runMode: typeof body.runMode === "string" ? body.runMode : ""
    });
    return {
      ok: "true",
      session: backstageStore.sessionOf(found.acc, found.machineId)
    };
  });

  app.get("/api/backstage/commands", async (request, reply) => {
    const found = needLiveMachine(request, reply);
    if (!found) return;
    backstageStore.noteHelper(found.acc, found.machineId, {});
    return backstageStore.takeCommands(found.acc, found.machineId);
  });

  app.post(
    "/api/backstage/commands/:id/result",
    { bodyLimit: BODY_LIMIT },
    async (request, reply) => {
      const found = needLiveMachine(request, reply);
      if (!found) return;
      const params = request.params as { id: string };
      const body = request.body as Record<string, unknown> | null;
      const result =
        body && typeof body === "object" && "result" in body
          ? body.result
          : (body ?? null);
      const stored = backstageStore.storeResult(
        found.acc,
        found.machineId,
        String(params.id || ""),
        result
      );
      if (!stored) return reply.code(404).send({ error: "command not found" });
      return { ok: "true" };
    }
  );

  app.post(
    "/api/backstage/frame",
    { bodyLimit: BODY_LIMIT },
    async (request, reply) => {
      const found = needLiveMachine(request, reply);
      if (!found) return;
      const body = (request.body ?? {}) as Record<string, unknown>;
      if (typeof body.data !== "string" || body.data === "") {
        return reply.code(400).send({ error: "frame data required" });
      }
      backstageStore.putFrame(found.acc, found.machineId, {
        seq: typeof body.seq === "number" ? Math.floor(body.seq) : 0,
        width: typeof body.width === "number" ? body.width : 0,
        height: typeof body.height === "number" ? body.height : 0,
        mime: "image/jpeg",
        data: body.data,
        at: new Date().toISOString(),
        cursorX: typeof body.cursorX === "number" ? body.cursorX : undefined,
        cursorY: typeof body.cursorY === "number" ? body.cursorY : undefined
      });
      backstageStore.noteHelper(found.acc, found.machineId, {});
      return { ok: "true" };
    }
  );

  app.post("/api/backstage/signal", async (request, reply) => {
    const found = needLiveMachine(request, reply);
    if (!found) return;
    const body = (request.body ?? {}) as Record<string, unknown>;
    const kind = body.kind;
    if (kind !== "offer" && kind !== "answer" && kind !== "ice" && kind !== "bye") {
      return reply.code(400).send({ error: "signal kind required" });
    }
    backstageStore.pushSignal(found.acc, found.machineId, {
      from: "host",
      kind,
      payload: body.payload ?? null,
      at: new Date().toISOString()
    });
    return { ok: "true" };
  });

  app.get("/api/backstage/signal", async (request, reply) => {
    const found = needLiveMachine(request, reply);
    if (!found) return;
    return {
      signals: backstageStore.takeSignals(found.acc, found.machineId, "host")
    };
  });

  // ----- console Viewer + operator --------------------------------------

  app.get("/mover/console/backstage/:machineId", async (request, reply) => {
    if (!consoleGate(request, reply)) return;
    return reply.header("content-type", "text/html").send(BACKSTAGE_VIEWER_HTML);
  });

  app.get(
    "/mover/console/api/machines/:machineId/backstage/session",
    async (request, reply) => {
      if (!consoleGate(request, reply)) return;
      const acc = consoleAccount(
        reply,
        null,
        (request.query ?? {}) as Record<string, unknown>
      );
      if (!acc) return;
      const params = request.params as { machineId: string };
      const machine = moverStore.getHeadlessMachine(acc, params.machineId);
      if (!machine) {
        return reply.code(404).send({ error: "MACHINE_NOT_FOUND" });
      }
      return {
        session: backstageStore.sessionOf(acc, params.machineId),
        helper: backstageStore.helperView(acc, params.machineId)
      };
    }
  );

  app.get(
    "/mover/console/api/machines/:machineId/backstage/frame",
    async (request, reply) => {
      if (!consoleGate(request, reply)) return;
      const acc = consoleAccount(
        reply,
        null,
        (request.query ?? {}) as Record<string, unknown>
      );
      if (!acc) return;
      const params = request.params as { machineId: string };
      const frame = backstageStore.latestFrame(acc, params.machineId);
      if (!frame) return { data: null };
      return frame;
    }
  );

  app.get(
    "/mover/console/api/machines/:machineId/backstage/signal",
    async (request, reply) => {
      if (!consoleGate(request, reply)) return;
      const acc = consoleAccount(
        reply,
        null,
        (request.query ?? {}) as Record<string, unknown>
      );
      if (!acc) return;
      const params = request.params as { machineId: string };
      return {
        signals: backstageStore.takeSignals(acc, params.machineId, "viewer")
      };
    }
  );

  app.get(
    "/mover/console/api/machines/:machineId/backstage/result/:id",
    async (request, reply) => {
      if (!consoleGate(request, reply)) return;
      const acc = consoleAccount(
        reply,
        null,
        (request.query ?? {}) as Record<string, unknown>
      );
      if (!acc) return;
      const params = request.params as { machineId: string; id: string };
      const cmd = backstageStore.getCommand(acc, params.id);
      if (!cmd || cmd.machineId !== params.machineId) {
        return reply.code(404).send({ error: "command not found" });
      }
      return {
        commandId: cmd.id,
        type: cmd.type,
        status: cmd.status,
        result: cmd.result ?? null
      };
    }
  );

  function consoleQueue(
    type: BackstageCommandType,
    build: (body: Record<string, unknown>) => Record<string, unknown> | null
  ) {
    return async (request: FastifyRequest, reply: FastifyReply) => {
      if (!consoleGate(request, reply)) return;
      const body = (request.body ?? {}) as Record<string, unknown>;
      const acc = consoleAccount(reply, body, null);
      if (!acc) return;
      const payload = build(body);
      if (payload === null) {
        return reply.code(400).send({
          error: "BAD_BACKSTAGE_PAYLOAD",
          message: "The backstage command payload was not usable."
        });
      }
      const params = request.params as { machineId: string };
      return queueFor(reply, acc, params.machineId, type, payload);
    };
  }

  app.post(
    "/mover/console/api/machines/:machineId/backstage/open",
    consoleQueue("backstage-open", (body) => {
      const payload: Record<string, unknown> = {};
      if (typeof body.width === "number") payload.width = body.width;
      if (typeof body.height === "number") payload.height = body.height;
      if (Array.isArray(body.launch)) {
        payload.launch = body.launch.filter((p) => typeof p === "string");
      }
      return payload;
    })
  );

  app.post(
    "/mover/console/api/machines/:machineId/backstage/input",
    consoleQueue("backstage-input", (body) =>
      backstageStore.clampInputPayload(body)
    )
  );

  app.post(
    "/mover/console/api/machines/:machineId/backstage/launch",
    consoleQueue("backstage-launch", (body) => {
      if (typeof body.program !== "string" || body.program === "") return null;
      return {
        program: body.program,
        args: Array.isArray(body.args)
          ? body.args.filter((a) => typeof a === "string")
          : [],
        elevated: body.elevated === true
      };
    })
  );

  app.post(
    "/mover/console/api/machines/:machineId/backstage/end",
    consoleQueue("backstage-end", () => ({}))
  );

  app.post(
    "/mover/console/api/machines/:machineId/backstage/signal",
    async (request, reply) => {
      if (!consoleGate(request, reply)) return;
      const body = (request.body ?? {}) as Record<string, unknown>;
      const acc = consoleAccount(reply, body, null);
      if (!acc) return;
      const params = request.params as { machineId: string };
      const kind = body.kind;
      if (kind !== "offer" && kind !== "answer" && kind !== "ice" && kind !== "bye") {
        return reply.code(400).send({ error: "signal kind required" });
      }
      if (!moverStore.getHeadlessMachine(acc, params.machineId)) {
        return reply.code(404).send({ error: "MACHINE_NOT_FOUND" });
      }
      backstageStore.pushSignal(acc, params.machineId, {
        from: "viewer",
        kind,
        payload: body.payload ?? null,
        at: new Date().toISOString()
      });
      // Also queue a signed signal command so the Host helper sees
      // Viewer ICE/SDP on the same signed poll as every other
      // control message, even before the signaling GET loop runs.
      const cmd = backstageStore.queueCommand(
        acc,
        params.machineId,
        "backstage-signal",
        { kind, payload: body.payload ?? null, from: "viewer" }
      );
      return { ok: "true", commandId: cmd?.id, signature: cmd?.signature };
    }
  );

  // ----- headless operator channel (Admin Viewer credentials) -----------

  function operatorAccount(
    request: FastifyRequest,
    reply: FastifyReply
  ): string | undefined {
    const acc = accountOf(request);
    if (!acc) {
      reply.code(401).send({ error: "valid X-Account-Id required" });
      return undefined;
    }
    if (!needAdminKey(licenseStore, request, reply, acc)) return undefined;
    return acc;
  }

  app.post("/api/backstage/operator/:action", async (request, reply) => {
    const acc = operatorAccount(request, reply);
    if (!acc) return;
    const machineId = request.headers["x-machine-id"];
    if (typeof machineId !== "string" || !machineId) {
      return reply.code(400).send({ error: "X-Machine-Id header required" });
    }
    const action = (request.params as { action: string }).action;
    const type = `backstage-${action}`;
    if (!isBackstageCommandType(type) || type === "backstage-signal") {
      return reply.code(400).send({ error: "unknown backstage action" });
    }
    const body = (request.body ?? {}) as Record<string, unknown>;
    let payload: Record<string, unknown> | null = {};
    if (type === "backstage-input") payload = backstageStore.clampInputPayload(body);
    if (type === "backstage-launch") {
      payload =
        typeof body.program === "string" && body.program !== ""
          ? {
              program: body.program,
              args: Array.isArray(body.args)
                ? body.args.filter((a) => typeof a === "string")
                : [],
              elevated: body.elevated === true
            }
          : null;
    }
    if (type === "backstage-open") {
      payload = {};
      if (typeof body.width === "number") payload.width = body.width;
      if (typeof body.height === "number") payload.height = body.height;
    }
    if (payload === null) {
      return reply.code(400).send({ error: "BAD_BACKSTAGE_PAYLOAD" });
    }
    return queueFor(reply, acc, machineId, type, payload);
  });
}
