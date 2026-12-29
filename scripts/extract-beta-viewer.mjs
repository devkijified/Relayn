import { readFileSync, writeFileSync } from "node:fs";

const src = readFileSync(new URL("../services/server/src/backstage-viewer.ts", import.meta.url), "utf8");
const start = src.indexOf("export const BACKSTAGE_VIEWER_HTML = `");
const end = src.lastIndexOf("`;");
if (start < 0 || end < 0) {
  throw new Error("viewer html not found");
}
const html = src.slice(start + "export const BACKSTAGE_VIEWER_HTML = `".length, end);
writeFileSync(new URL("../beta-cloud/viewer.html", import.meta.url), html);
console.log("wrote beta-cloud/viewer.html", html.length);
