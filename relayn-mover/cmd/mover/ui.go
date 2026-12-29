package main

import (
	"encoding/json"
	"net/http"
	"strings"
)

// uiHTML is a template: every user-facing string, brand value and
// colour is a %%TOKEN%% filled from config.json at serve time. Editing
// config.json changes the UI with zero code changes (proven by the
// config-only change test in tests/e2e.py). The icon is the one
// binary-embedded artwork (icon.go), filled in as %%ICON_DATA%%: the
// pages declare it as their favicon and show it in the header band,
// so the app window and its taskbar button carry the brand mark.
const uiHTML = `<!doctype html>
<html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>%%BRAND_NAME%%</title>
<link rel="icon" type="image/png" href="%%ICON_DATA%%">
<style>
@font-face{font-family:"Aeonik Pro";src:url("/assets/fonts/aeonik-pro-bold.woff2") format("woff2");font-weight:700;font-style:normal;font-display:swap}
 @font-face{font-family:"Figtree";src:url("/assets/fonts/figtree-variable.woff2") format("woff2");font-weight:300 900;font-style:normal;font-display:swap}
 :root{
  --bg:#FDF9F6;--bg-soft:#FBF6F0;--bg-hover:#FBF3EA;--surface:#FFFFFF;--surface-warm:#FFFDFB;
  --ink:#1A1A1A;--muted:#6E6259;--border:#EAE0D4;--border-soft:#F1E7DB;--border-strong:#E5D9CB;--border-head:#EADFD2;
  --brand:%%BRAND_PRIMARY%%;--gold:#C9A84C;--gold-ink:#7A5B12;
  --success-bg:%%BRAND_SUCCESS_BG%%;--success:%%BRAND_SUCCESS_COLOR%%;--success-border:#CBE3D2;
  --warn-bg:#FDF3DF;--warn:#7A4D00;--warn-border:#EFDBA7;--warn-dot:#C98A00;
  --err-bg:#FDECEA;--err:#8C2B1F;--err-border:#F0C4BC;
  --pill-bg:#F3EAE0;--pill-ink:#5C4A38;--dark:#17130F;--dark-ink:#F1E8DE;
  --space-1:4px;--space-2:8px;--space-3:12px;--space-4:16px;--space-5:20px;--space-6:24px;
  --radius-card:14px;--radius-control:9px;--radius-sm:8px;--radius-pill:999px;
  --font-display:"Aeonik Pro","Segoe UI",system-ui,sans-serif;
  --font-body:"Figtree","Segoe UI",system-ui,-apple-system,sans-serif;
  --text-display:20px;--text-h2:16px;--text-body:14px;--text-meta:12px;
  --shadow-card:0 1px 3px rgba(26,26,26,.05);--shadow-bar:0 -2px 10px rgba(26,26,26,.05);
 }
 *{box-sizing:border-box}
 html{scroll-behavior:smooth;scroll-padding-top:16px}
 body{font-family:var(--font-body);margin:0;color:var(--ink);background:var(--bg);font-size:var(--text-body);line-height:1.45}
 h1,h2,.progphase,.pct,.fact dd,.selinfo{font-family:var(--font-display)}
 .appbar{background:var(--surface-warm);border-bottom:1px solid var(--border-head)}
 .appbar-in{max-width:1060px;margin:0 auto;padding:14px 24px;display:flex;align-items:center;gap:14px}
 .logo{width:46px;height:46px;border-radius:11px;flex:none}
 .brandtext{min-width:0}
 .brandline{display:flex;align-items:center;gap:10px}
 h1{font-size:var(--text-display);font-weight:700;margin:0;letter-spacing:-.01em}
 .badge{background:#FBEAF1;background:color-mix(in srgb, %%BRAND_PRIMARY%% 12%, #fff);color:%%BRAND_PRIMARY%%;border:1px solid #EFC3D3;border-color:color-mix(in srgb, %%BRAND_PRIMARY%% 35%, #fff);font-size:var(--text-meta);font-weight:600;padding:2px 9px;border-radius:var(--radius-pill);white-space:nowrap}
 .buildstamp{font-size:11px;font-weight:600;color:var(--muted);white-space:nowrap}
 .accountline{display:flex;align-items:center;gap:7px;margin:5px 0 0;color:var(--muted);font-size:13px}
 .targetbar b{font-size:16px;font-family:var(--font-display)}
 .targetswitch{margin-top:8px}
 .targetswitch select{font:inherit;font-size:14px;padding:4px 8px;border:1px solid var(--border-strong);border-radius:var(--radius-sm);background:#fff}
 .tag{margin:1px 0 0;color:var(--muted);font-size:13px}
 .navwrap{background:var(--bg);border-bottom:1px solid var(--border-soft)}
 .sectionnav{max-width:1060px;margin:0 auto;padding:10px 24px;display:flex;gap:8px;flex-wrap:wrap}
 .sectionnav[hidden]{display:none}
 .navchip{display:inline-flex;align-items:center;gap:7px;background:var(--surface);color:var(--ink);border:1px solid var(--border);border-radius:var(--radius-pill);padding:6px 13px;font-size:13px;font-weight:600;text-decoration:none}
 .navchip:hover{background:var(--bg-hover);border-color:var(--gold)}
 .navchip .icon{color:var(--gold-ink)}
 .wrap{max-width:1060px;margin:0 auto;padding:18px 24px 110px}
 .bio{color:var(--muted);font-size:13px;margin:0 0 16px}
 h2{font-size:var(--text-h2);font-weight:700;margin:0 0 4px}
 h2 .icon{color:var(--gold-ink)}
 h3{font-size:14px;font-weight:700;margin:0 0 8px;font-family:var(--font-display)}
 .card{background:var(--surface);border:1px solid var(--border);border-radius:var(--radius-card);box-shadow:var(--shadow-card);padding:20px 22px;margin:0 0 16px;scroll-margin-top:16px}
 .card .ok,.card .warn{margin:0 0 10px}
 .muted{color:var(--muted);font-size:13px}
 .num{font-variant-numeric:tabular-nums}
 .icon{width:18px;height:18px;flex:none;vertical-align:-3px}
 button{background:%%BRAND_PRIMARY%%;color:#fff;border:1px solid transparent;border-radius:var(--radius-control);padding:9px 18px;cursor:pointer;font-size:14px;font-weight:600;font-family:inherit}
 button:hover{filter:brightness(.93)}
 button:active{filter:brightness(.85)}
 button:disabled{opacity:.55;cursor:default;filter:none}
 button.ghost{background:#fff;color:var(--ink);border-color:#E0D2C0}
 button.ghost:hover{background:#FAF1E8;filter:none}
 button.btn-sm{padding:6px 12px;font-size:13px;border-radius:var(--radius-sm)}
 button.btn-sm.danger{background:#fff;color:#B3261E;border-color:#B3261E}
 button.btn-sm.danger:hover{background:#FDF0EF;filter:none}
 button:focus-visible,input:focus-visible,summary:focus-visible,a:focus-visible{outline:2px solid %%BRAND_PRIMARY%%;outline-offset:2px}
 .spinner{display:inline-block;width:14px;height:14px;border:2px solid rgba(255,255,255,.45);border-top-color:#fff;border-radius:50%;animation:rot .7s linear infinite;vertical-align:-2px;margin-right:8px}
 button.ghost .spinner,.warn .spinner{border-color:rgba(26,26,26,.25);border-top-color:%%BRAND_PRIMARY%%}
 @keyframes rot{to{transform:rotate(360deg)}}
 .ok{background:%%BRAND_SUCCESS_BG%%;color:%%BRAND_SUCCESS_COLOR%%;border:1px solid var(--success-border);border-color:color-mix(in srgb, %%BRAND_SUCCESS_COLOR%% 25%, #fff);border-radius:10px;padding:10px 14px}
 .warn{background:var(--warn-bg);color:var(--warn);border:1px solid var(--warn-border);border-radius:10px;padding:10px 14px}
 .warntext{margin:6px 0 0}
 .err{background:var(--err-bg);color:var(--err);border:1px solid var(--err-border);border-radius:10px;padding:10px 14px}
 .note{margin:0 0 16px}
 .helptip{display:inline-flex;align-items:center;justify-content:center;width:18px;height:18px;border-radius:50%;border:1px solid var(--gold);color:var(--gold-ink);background:#FFF9E8;font-size:12px;font-weight:700;flex:none;cursor:help;line-height:1}
 .explainer{display:flex;align-items:flex-start;gap:8px;color:var(--muted);font-size:13px;margin:8px 0 12px}
 .empty{display:flex;align-items:flex-start;gap:12px;background:var(--bg-soft);border:1px dashed var(--border);border-radius:var(--radius-card);padding:14px 16px;margin:6px 0}
 .empty .icon{width:24px;height:24px;color:var(--gold-ink)}
 .empty p{margin:2px 0 0}
 .group{border-top:1px solid var(--border-soft)}
 .grouprow{display:flex;align-items:center;gap:10px;min-height:44px;padding:4px 6px;border-radius:var(--radius-sm)}
 .grouprow:hover{background:var(--bg-hover)}
 .toggle{width:28px;height:28px;padding:0;display:inline-flex;align-items:center;justify-content:center;font-size:12px;flex:none}
 .grouplabel{display:flex;align-items:center;gap:9px;font-weight:600;cursor:pointer;flex:1;min-width:0}
 .gmeta{margin-left:auto;color:var(--muted);font-size:13px;text-align:right;white-space:nowrap}
 input[type=checkbox]{width:18px;height:18px;accent-color:%%BRAND_PRIMARY%%;flex:none;cursor:pointer;margin:0}
 .items{padding:2px 0 8px}
 .itemrow{display:flex;align-items:center;gap:9px;padding:5px 6px 5px 44px;border-radius:6px;cursor:pointer}
 .itemrow .icon{width:16px;height:16px;color:var(--muted)}
 .folderrow{font-weight:600}
 .folderrow .icon{color:var(--gold-ink)}
 .nodename{flex:1;min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
 .morerow{cursor:default;gap:12px}
 .itemrow:hover{background:var(--bg-hover)}
 .ipath{flex:1;min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
 .isize{color:var(--muted);font-size:13px}
 .diagwrap{margin:2px 0 10px 44px}
 .diagwrap ul{margin:4px 0}
 .emptyline{padding:2px 0 8px 44px}
 .actionbar{position:fixed;left:0;right:0;bottom:0;background:var(--surface-warm);border-top:1px solid var(--border-head);box-shadow:var(--shadow-bar);z-index:5}
 .actionbar-in{max-width:1060px;margin:0 auto;padding:12px 24px;display:flex;align-items:center;gap:14px;flex-wrap:wrap}
 .selinfo{font-weight:600}
 .actions{margin-left:auto;display:flex;gap:10px;flex:none;flex-wrap:wrap}
 .proghead{display:flex;align-items:baseline;gap:10px}
 .progphase{font-weight:700;font-size:16px}
 .pct{margin-left:auto;font-weight:700;font-size:16px}
 .bar{height:12px;background:#F1E6DA;border-radius:var(--radius-pill);overflow:hidden;margin:10px 0 8px}
 .bar>i{display:block;height:100%;background:%%BRAND_PRIMARY%%;border-radius:var(--radius-pill);transition:width .3s ease}
 .bar.indet>i{width:38%;animation:slide 1.1s ease-in-out infinite}
 @keyframes slide{0%{margin-left:-38%}100%{margin-left:100%}}
 .progmeta{display:flex;gap:16px;color:var(--muted);font-size:13px;flex-wrap:wrap}
 .curfile{color:var(--muted);font-size:13px;margin-top:6px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
 .progbtns{margin-top:12px;display:flex;gap:10px}
 table{border-collapse:collapse;width:100%}
 th{font-size:var(--text-meta);text-transform:uppercase;letter-spacing:.05em;color:var(--muted);text-align:left;padding:8px 10px;border-bottom:1px solid var(--border)}
 td{padding:9px 10px;border-bottom:1px solid var(--border-soft);font-size:14px;vertical-align:middle}
 tbody tr:hover{background:var(--bg-hover)}
 td.r,th.r{text-align:right}
 .pill{display:inline-block;background:var(--pill-bg);color:var(--pill-ink);font-size:var(--text-meta);font-weight:600;padding:2px 9px;border-radius:var(--radius-pill);white-space:nowrap}
 .pill.on{background:var(--success-bg);color:var(--success)}
 .rowbtns{white-space:nowrap;text-align:right}
 .cardhead{display:flex;align-items:center;gap:12px;flex-wrap:wrap}
 .cardhead h2{margin:0}
 .listen{margin-left:auto;display:inline-flex;align-items:center;gap:7px;color:var(--muted);font-size:13px;white-space:nowrap}
 .listen .dot{width:9px;height:9px;border-radius:50%;background:%%BRAND_SUCCESS_COLOR%%;flex:none;animation:pulse 1.8s ease-in-out infinite}
 .listen.down .dot{background:var(--warn-dot);animation:none}
 @keyframes pulse{0%,100%{opacity:1}50%{opacity:.3}}
 tbody tr.newrow{animation:newflash 1.8s ease-out}
 @keyframes newflash{0%{background:#FBEAF1;background:color-mix(in srgb, %%BRAND_PRIMARY%% 14%, #fff)}100%{background:transparent}}
 .facts{display:grid;grid-template-columns:repeat(auto-fit,minmax(110px,1fr));gap:10px;margin:0 0 6px}
 .fact{background:var(--bg-soft);border:1px solid var(--border-soft);border-radius:10px;padding:10px 12px}
 .fact dt{font-size:var(--text-meta);color:var(--muted);text-transform:uppercase;letter-spacing:.05em}
 .fact dd{margin:2px 0 0;font-size:16px;font-weight:700}
 .entries{margin:6px 0;padding-left:18px}
 .entries li{margin:3px 0}
 .vbar{display:flex;gap:10px;align-items:center;flex-wrap:wrap;margin:10px 0}
 .vbar input[type=text]{font:inherit;font-size:14px;padding:8px 10px;border:1px solid var(--border-strong);border-radius:var(--radius-sm);background:#fff}
 .vrow{display:flex;align-items:center;gap:10px;padding:12px 14px;margin:10px 0;background:var(--surface);border:1px solid var(--border);border-radius:var(--radius-card);box-shadow:var(--shadow-card)}
 .vrow .grow{flex:1;min-width:0}
 .vdot{width:9px;height:9px;border-radius:50%;background:var(--warn-dot);flex:none}
 .vdot.on{background:%%BRAND_SUCCESS_COLOR%%}
 .ereason{color:var(--muted)}
 .repsec{margin-top:16px}
 details.raw{margin-top:14px}
 details.raw summary{cursor:pointer;color:var(--muted);font-size:13px}
 pre{background:var(--dark);color:var(--dark-ink);padding:12px 14px;border-radius:10px;overflow:auto;font-size:13px;line-height:1.5}
 .logview{white-space:pre-wrap;word-break:break-word;max-height:70vh;text-align:left}
 @media (max-width:640px){
  .appbar-in{padding:12px 16px}.wrap{padding:14px 16px 120px}.sectionnav{padding:10px 16px}
  .card{padding:16px}.actionbar-in{padding:10px 16px}
  th,td{padding:8px 6px}.vrow{flex-wrap:wrap}
 }

 /* --- Win11-like Files Explorer (tool-files) --- */
 .explorer-toolbar{display:flex;gap:8px;align-items:center;flex-wrap:wrap;margin:0}
 .explorer-toolbar input#ffpath{flex:1;min-width:160px;font:inherit;font-size:13px;padding:7px 10px;border:1px solid #3f3f46;border-radius:4px;background:#2b2b2b;color:#f3f3f3}
 .explorer-table{width:100%;border-collapse:collapse;font-size:13px;margin:0;color:#f3f3f3}
 .explorer-table th{text-align:left;font-family:var(--font-body);font-size:12px;font-weight:600;color:#cfcfcf;padding:8px 10px;border-bottom:1px solid #3f3f46;background:#202020;position:sticky;top:0;z-index:1;text-transform:none;letter-spacing:0}
 .explorer-table td{padding:6px 10px;border-bottom:1px solid #2a2a2a;vertical-align:middle}
 .explorer-table tr.filerow:hover,.explorer-table tr.folderrow:hover{background:#2a2a2a}
 .explorer-table tr.selected{background:#0e639c}
 .explorer-table tr.selected:hover{background:#1177bb}
 .explorer-table .col-check{width:28px}
 .explorer-table .col-name{min-width:180px}
 .explorer-table .col-mod{width:170px;color:#bdbdbd;white-space:nowrap}
 .explorer-table .col-type{width:120px;color:#bdbdbd}
 .explorer-table .col-size{width:110px;text-align:right;font-variant-numeric:tabular-nums;white-space:nowrap}
 .explorer-table th .fx-sorthead{display:flex;align-items:center;gap:6px;width:100%;background:transparent;border:none;color:inherit;font:inherit;font-weight:600;padding:0;cursor:pointer;text-align:left}
 .explorer-table th.col-size .fx-sorthead{flex-direction:row-reverse;text-align:right}
 .explorer-table th .fx-sorthead:hover{color:#fff}
 .explorer-table th.sorted{background:#2b2b2b;color:#fff}
 .explorer-table th:has(.fx-sorthead):hover{background:#262626}
 .fx-sortarrow{font-size:9px;line-height:1;color:#e8c36a;min-width:9px;text-align:center}
 .explorer-table .namecell{display:flex;align-items:center;gap:8px;cursor:default;user-select:none}
 .explorer-table .namecell .icon{width:16px;height:16px;flex:none;color:#e8c36a}
 .explorer-table tr.filerow .namecell .icon{color:#9ecbff}
 .explorer-table .col-avail{width:150px;white-space:nowrap}
 .fx-avail{display:inline-flex;align-items:center;gap:6px;font-size:12px;line-height:1.2;padding:3px 9px;border-radius:999px;white-space:nowrap;border:1px solid transparent;font-weight:600}
 .fx-avail.ready{background:#1a3d2a;color:#8fdfb5;border-color:#2f6b4a}
 .fx-avail.preparing{background:#3d351a;color:#e8c36a;border-color:#6b5a2f}
 .fx-avail.waiting{background:#2f2f2f;color:#d0d0d0;border-color:#5a5a5a;border-style:dashed;cursor:pointer}
 .fx-avail.waiting .hint{color:#9a9a9a;font-weight:500;font-size:11px}
 .fx-offline-banner{margin:0;padding:8px 12px;background:#2a2418;color:#e8c36a;border-bottom:1px solid #4a3f22;font-size:12px}
 @media (max-width:640px){
  .explorer-table .col-mod,.explorer-table .col-type{display:none}
  .explorer-table .col-avail{width:auto;min-width:96px}
  .fx-avail{font-size:11px;padding:2px 7px}
  .fx-avail.waiting .hint{display:none}
 }
 @media (min-width:641px){
  .fx-avail.waiting .hint{display:inline}
 }
 .explorer-scroll{flex:1;min-height:0;overflow:auto;border:none;border-radius:0;background:#191919}
 body.tool-mode.tool-files{background:#191919;overflow:hidden;height:100vh;color:#f3f3f3}

 /* --- THE PARTITION shell (tool-partition) --- */
 body.tool-mode.tool-partition{background:#0b3d91;overflow:hidden;height:100vh;color:#f3f3f3}
 body.tool-mode.tool-partition .wrap{padding:0;height:100vh;max-width:none;margin:0}
 .pt-app{display:flex;flex-direction:column;height:100vh;position:relative;background:#0b3d91;color:#f3f3f3;font-family:"Segoe UI",var(--font-body),system-ui,sans-serif}
 .pt-adminhint{flex:none;padding:6px 12px;background:#1a1a1a;color:#d4c4a8;font-size:12px;border-bottom:1px solid #333}
 .pt-desk{flex:1;min-height:0;position:relative;overflow:hidden;background-size:cover;background-position:center;background-color:#0b3d91}
 .pt-icons{position:absolute;inset:12px auto auto 12px;display:flex;flex-direction:column;flex-wrap:wrap;align-content:flex-start;gap:8px;max-height:calc(100% - 56px);max-width:70%}
 .pt-icons.pt-icons-positioned{inset:0;display:block;max-width:none;max-height:none}
 .pt-icons-positioned .pt-icon{position:absolute}
 .pt-icon{width:88px;height:86px;padding:6px 5px;overflow:hidden;text-align:center;cursor:default;user-select:none;border-radius:4px;color:#fff;text-shadow:0 1px 2px rgba(0,0,0,.8);font-size:11px}
 .pt-icon:hover,.pt-icon.sel{background:rgba(255,255,255,.18)}
 .pt-icon .glyph{width:40px;height:40px;margin:0 auto 4px;border-radius:6px;background:rgba(255,255,255,.2);display:flex;align-items:center;justify-content:center;font-size:20px}
 .pt-icon .pt-label{height:2.6em;line-height:1.3;display:-webkit-box;-webkit-box-orient:vertical;-webkit-line-clamp:2;overflow:hidden;overflow-wrap:anywhere;text-overflow:ellipsis}
 .pt-icon-app .glyph{background:rgba(37,99,235,.45)}
 .pt-appglyph{font-size:17px;font-weight:700;line-height:1;color:#fff}
 .pt-taskbar{flex:none;height:48px;background:rgba(32,32,32,.92);backdrop-filter:blur(12px);display:flex;align-items:center;gap:6px;padding:0 10px;border-top:1px solid rgba(255,255,255,.08)}
 .pt-taskbar button{background:#2b2b2b;color:#f3f3f3;border:1px solid #3f3f46;border-radius:6px;padding:8px 12px;font-size:12px;cursor:pointer}
 .pt-taskbar button:hover{background:#3a3a3a}
 .pt-taskbar .pt-arm{display:inline-flex;align-items:center;gap:6px;font-size:12px;color:#f3f3f3;cursor:pointer;padding:0 4px;white-space:nowrap}
 .pt-taskbar .pt-arm input{width:16px;height:16px;accent-color:#3b82f6;cursor:pointer;margin:0;flex:none}
 .pt-session{flex:none;background:#202020;border-top:1px solid #2f2f2f;padding:12px 14px;color:#f3f3f3}
 .pt-session h3{margin:0 0 6px;font-size:13px}
 .pt-session .muted{color:#a0a0a0}
 .pt-taskbar .grow{flex:1}
 .pt-start{position:absolute;left:10px;bottom:56px;width:320px;max-height:60vh;overflow:auto;background:#2b2b2b;border:1px solid #3f3f46;border-radius:10px;padding:10px;box-shadow:0 8px 32px rgba(0,0,0,.45);display:none;z-index:20}
 .pt-start.open{display:block}
 .pt-start h3{margin:0 0 8px;font-size:13px}
 .pt-start .pt-appitem{display:block;width:100%;text-align:left;background:transparent;border:none;color:#f3f3f3;padding:8px;border-radius:6px;cursor:pointer;font-size:12px}
 .pt-start #ptstartlist .pt-appitem{white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
 .pt-start .pt-appitem:hover{background:#3a3a3a}
 .pt-start .pt-appcand{display:flex;align-items:center;gap:8px;cursor:default}
 .pt-start .pt-appcand .pt-appname{flex:1;min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
 .pt-start .pt-appcand .muted{color:#a0a0a0;font-size:11px}
 .pt-wm{position:absolute;inset:24px 24px 64px 24px;background:#191919;border:1px solid #3f3f46;border-radius:8px;display:none;flex-direction:column;z-index:15;box-shadow:0 12px 40px rgba(0,0,0,.5);overflow:hidden}
 .pt-wm.open{display:flex}
 .pt-wm-head{flex:none;display:flex;align-items:center;gap:8px;padding:6px 10px;background:#202020;border-bottom:1px solid #2f2f2f}
 .pt-wm-head h2{margin:0;font-size:13px;flex:1}
 .pt-wm-body{flex:1;min-height:0;overflow:auto;position:relative}
 .pt-status{flex:none;padding:4px 12px;font-size:12px;color:#cfcfcf;background:#151515}
 .pt-gaps{margin:8px 0;padding:8px;background:#1a1a1a;border-radius:6px;font-size:12px;color:#c4b59a}
 .pt-gaps li{margin:4px 0}

 body.tool-mode.tool-files .wrap{padding:0;height:100vh;max-width:none;margin:0}
 body.tool-mode.tool-files .card{background:transparent;border:none;box-shadow:none;padding:0;margin:0;border-radius:0;height:100vh;display:flex;flex-direction:column}
 .tool-files-head{display:none}
 .fx-app{display:flex;flex-direction:column;height:100vh;background:#191919;color:#f3f3f3;font-family:"Segoe UI",var(--font-body),system-ui,sans-serif}
 .fx-titlebar{flex:none;display:flex;align-items:center;gap:10px;padding:8px 12px;background:#202020;border-bottom:1px solid #2f2f2f}
 .fx-titlebar h2{margin:0;font-size:14px;font-weight:600;color:#f3f3f3;font-family:inherit}
 .fx-titlebar .fx-hint{color:#a0a0a0;font-size:12px;margin:0}
 .fx-titlebar button.ghost{background:#2b2b2b;color:#f3f3f3;border-color:#3f3f46}
 .fx-titlebar button.ghost:hover{background:#3a3a3a;filter:none}
 .fx-ribbon{flex:none;display:flex;align-items:center;gap:6px;flex-wrap:wrap;padding:6px 10px;background:#202020;border-bottom:1px solid #2f2f2f}
 .fx-ribbon button{padding:6px 10px;font-size:12px;border-radius:4px}
 .fx-ribbon button.ghost{background:#2b2b2b;color:#f3f3f3;border-color:#3f3f46}
 .fx-ribbon button.ghost:hover{background:#3a3a3a;filter:none}
 .fx-ribbon .fx-sep{width:1px;height:22px;background:#3f3f46;margin:0 4px}
 .fx-ribbon .muted{color:#a0a0a0}
 .fx-navrow{flex:none;display:flex;align-items:center;gap:6px;padding:6px 10px;background:#202020;border-bottom:1px solid #2f2f2f}
 .fx-navrow button.ghost{background:#2b2b2b;color:#f3f3f3;border-color:#3f3f46;min-width:32px;padding:6px 8px}
 .fx-navrow button.ghost:hover{background:#3a3a3a;filter:none}
 .fx-navrow button.ghost:disabled{opacity:.4}
 .fx-addr{flex:1;min-width:0;display:flex;align-items:center;gap:4px;background:#2b2b2b;border:1px solid #3f3f46;border-radius:4px;padding:2px 6px;min-height:32px}
 .fx-crumbs{display:flex;align-items:center;gap:2px;flex-wrap:wrap;flex:1;min-width:0;padding:2px 0}
 .fx-crumb{background:transparent;border:none;color:#f3f3f3;padding:3px 7px;border-radius:3px;font-size:12px;cursor:pointer;font-family:inherit}
 .fx-crumb:hover{background:#3a3a3a}
 .fx-crumb-sep{color:#808080;font-size:11px;padding:0 1px}
 .fx-addr input#ffpath{flex:1;min-width:120px;border:none;background:transparent;color:#f3f3f3;padding:4px 6px;font-size:13px;outline:none}
 .fx-addr input#ffpath.fx-path-edit{display:block}
 .fx-addr.fx-editing .fx-crumbs{display:none}
 .fx-addr:not(.fx-editing) input#ffpath{display:none}
 .fx-body{flex:1;min-height:0;display:flex;overflow:hidden}
 .fx-sidebar{flex:none;width:220px;background:#191919;border-right:1px solid #2f2f2f;overflow:auto;padding:8px 0}
 .fx-navitem{display:flex;align-items:center;gap:8px;width:100%;text-align:left;background:transparent;border:none;color:#f3f3f3;padding:7px 14px;font-size:13px;cursor:pointer;border-radius:0;font-family:inherit;font-weight:500}
 .fx-navitem:hover{background:#2a2a2a;filter:none}
 .fx-navitem.active{background:#0e639c;color:#fff}
 .fx-navitem .icon{width:16px;height:16px;flex:none;color:#e8c36a}
 .fx-navitem[data-fxnav="home"] .icon{color:#60cdff}
 .fx-navsec{font-size:11px;color:#808080;padding:10px 14px 4px;text-transform:uppercase;letter-spacing:.04em}
 .fx-main{flex:1;min-width:0;display:flex;flex-direction:column;background:#191919}
 .fx-worth{flex:none;display:flex;flex-direction:column;max-height:38vh;background:#202020;border-bottom:1px solid #2f2f2f;color:#f3f3f3}
 .fx-worth[hidden]{display:none}
 body.tool-partition .fx-worth{display:none}
 .fx-worth-toggle{display:flex;align-items:center;justify-content:space-between;gap:10px;width:100%;background:transparent;border:none;color:#f3f3f3;padding:10px 12px 8px;font-family:var(--font-display);font-size:14px;font-weight:700;text-align:left;cursor:pointer}
 .fx-worth-toggle:hover{background:#262626;filter:none}
 .fx-worth-chevron{font-size:14px;line-height:1;transition:transform .15s ease}
 .fx-worth.collapsed .fx-worth-chevron{transform:rotate(-90deg)}
 .fx-worth.collapsed .fx-worth-list{display:none}
 .fx-worth-list{overflow:auto;padding:0 12px 10px}
 .fx-worth-list .muted{color:#a0a0a0;font-size:12px}
 .fx-worth .smartkeep-row{display:flex;align-items:center;gap:10px;width:100%;padding:9px 0;border-top:1px solid #2f2f2f;color:#f3f3f3;font-size:14px}
 .fx-worth .smartkeep-row:first-child{border-top:none}
 .fx-worth .smartkeep-row .pt-appname{flex:1;min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
 .fx-worth .smartkeep-row .muted{color:#a0a0a0;font-size:12px}
 .fx-worth .smartkeep-row button.btn-sm{background:#2b2b2b;color:#f3f3f3;border-color:#3f3f46;font-size:14px;flex:none}
 .fx-worth .smartkeep-row button.btn-sm:hover{background:#3a3a3a;filter:none}
 .fx-home{padding:16px 18px;overflow:auto}
 .fx-home h3{margin:0 0 10px;font-size:14px;font-weight:600;color:#f3f3f3}
 .fx-qa{display:grid;grid-template-columns:repeat(auto-fill,minmax(140px,1fr));gap:10px;margin:0 0 18px}
 .fx-qatile{display:flex;flex-direction:column;align-items:flex-start;gap:6px;background:#2b2b2b;border:1px solid #3f3f46;border-radius:8px;padding:14px 12px;cursor:pointer;color:#f3f3f3;font-family:inherit;text-align:left}
 .fx-qatile:hover{background:#333;border-color:#0e639c;filter:none}
 .fx-qatile .icon{width:28px;height:28px;color:#e8c36a}
 .fx-qatile b{font-size:13px;font-weight:600}
 .fx-qatile span{font-size:11px;color:#a0a0a0}
 .fx-footer{flex:none;background:#202020;border-top:1px solid #2f2f2f;padding:8px 12px 10px}
 .fx-footer .vbar{margin:6px 0}
 .fx-footer label,.fx-footer .muted{color:#a0a0a0}
 .fx-footer input[type=text]{background:#2b2b2b;border:1px solid #3f3f46;color:#f3f3f3;border-radius:4px;padding:7px 9px;font:inherit;font-size:13px}
 .fx-footer button.ghost{background:#2b2b2b;color:#f3f3f3;border-color:#3f3f46}
 .fx-footer button.ghost:hover{background:#3a3a3a;filter:none}
 .fx-footer .warn{background:#3a2e14;color:#f5d78e;border-color:#6a5420}
 .fx-footer .err{background:#3a1c1c;color:#f0a8a0;border-color:#5a3030}
 .fx-statusline{flex:none;padding:4px 12px 6px;background:#202020;border-top:1px solid #2f2f2f;color:#a0a0a0;font-size:12px;display:flex;justify-content:space-between;gap:10px}
 .fx-statusline #ffcount{color:#cfcfcf}
 body.tool-mode.tool-files .helptip{background:#3a3420;border-color:#c9a84c;color:#e8c36a}
 body.tool-mode.tool-files .explainer{display:none}
 body.tool-mode.tool-files .diagnose{margin:8px 12px;background:#1c1713;border-color:#5a3030;color:#f2ebe3}

 /* --- tool windows (own-window tools) --- */
 body.tool-mode{background:#0e0c0a;overflow:hidden;height:100vh}
 body.tool-mode .appbar{display:none}
 body.tool-mode .navwrap{display:none}
 body.tool-mode .bio{display:none}
 body.tool-mode .wrap{max-width:none;margin:0;padding:0;height:100vh}
 .btn-reason{display:block;color:var(--muted);font-size:12px;margin-top:4px;max-width:28rem;line-height:1.35}
 .vrow .btns{display:flex;flex-wrap:wrap;gap:8px;align-items:flex-start;justify-content:flex-end}
 .vrow .btnwrap{display:flex;flex-direction:column;align-items:flex-start}
 .diagnose{margin:8px 12px;padding:12px 14px;border:1px solid var(--err-border);border-radius:10px;background:var(--err-bg);color:var(--err);line-height:1.45}
 .diagnose h3{margin:0 0 8px;font-size:14px;color:var(--err)}
 .diagnose dt{font-size:11px;text-transform:uppercase;letter-spacing:.04em;color:var(--muted);margin-top:8px}
 .diagnose dd{margin:2px 0 0;color:var(--ink)}
 .diagnose .raw{margin-top:10px;font-size:12px;color:var(--muted);word-break:break-word}
 body.tool-mode .diagnose{background:#1c1713;border-color:#5a3030;color:#f2ebe3}
 body.tool-mode .diagnose h3{color:#f0a8a0}
 body.tool-mode .diagnose dd{color:#f2ebe3}
 .desk-chrome{flex:none;display:flex;flex-wrap:wrap;gap:6px 10px;align-items:center;padding:8px 10px;background:#1a1511;border-bottom:1px solid #2a221c;color:#f2ebe3}
 .desk-chrome h2{font-size:15px;margin:0;color:#f2ebe3;font-family:var(--font-display)}
 .desk-chrome .meta{color:#a89a8c;font-size:12px;margin:0}
 .desk-chrome input[type=text]{font:inherit;font-size:13px;padding:6px 8px;border:1px solid #3a3028;border-radius:var(--radius-sm);background:#241e18;color:#f2ebe3;min-width:9rem}
 .desk-chrome button{padding:6px 12px;font-size:13px}
 .desk-chrome button.ghost{background:#241e18;color:#f2ebe3;border-color:#3a3028}
 .desk-status{flex:1 1 12rem;margin:0;color:#d4b48c;font-size:12px;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
 .desk-status.err{color:#f0a8a0;white-space:pre-wrap}
 body.tool-mode.tool-partition #root,body.tool-mode.tool-files #root{display:flex;flex-direction:column;height:100vh;margin:0}
 .fx-ctx{position:fixed;z-index:9999;min-width:200px;background:#2b2b2b;border:1px solid #3f3f46;border-radius:8px;box-shadow:0 8px 28px rgba(0,0,0,.45);padding:4px;color:#f3f3f3;font-size:12px;font-family:"Segoe UI",var(--font-body),system-ui,sans-serif}
 .fx-ctx button{display:block;width:100%;text-align:left;background:transparent;border:none;color:#f3f3f3;padding:8px 12px;border-radius:4px;cursor:pointer;font-size:12px}
 .fx-ctx button:hover{background:#3a3a3a}
 .fx-ctx button:disabled{opacity:.45;cursor:default}
 .fx-ctx button:disabled:hover{background:transparent}
 .fx-ctx .fx-ctx-sep{height:1px;background:#3f3f46;margin:4px 0}
 .fx-ctx .fx-ctx-note{padding:6px 12px;color:#a8a29e;font-size:11px}
 .pt-empty{position:absolute;inset:0;display:flex;align-items:center;justify-content:center;pointer-events:none;z-index:5;padding:24px}
 .pt-empty-card{pointer-events:auto;max-width:420px;background:rgba(26,26,26,.92);border:1px solid #3f3f46;border-radius:10px;padding:18px 20px;color:#f3f3f3;box-shadow:0 12px 40px rgba(0,0,0,.45)}
 .pt-empty-card h3{margin:0 0 8px;font-size:15px}
 .pt-empty-card p{margin:0 0 8px;font-size:13px;color:#d4d4d4;line-height:1.45}
 .pt-empty-card .muted{color:#a8a29e;font-size:12px}
 .pt-pull-bar{height:8px;background:#2a2a2a;border-radius:4px;overflow:hidden;margin:10px 0}
 .pt-pull-bar > span{display:block;height:100%;background:#3b82f6;width:0%}
 .pt-express-overlay{position:fixed;inset:0;background:rgba(10,8,6,.55);display:flex;align-items:center;justify-content:center;z-index:60;padding:18px}
 .pt-express-card{width:min(440px,100%);background:#202020;border:1px solid #3f3f46;border-radius:10px;padding:18px 20px;color:#f3f3f3;box-shadow:0 12px 40px rgba(0,0,0,.5)}
 .pt-express-card h3{margin:0 0 6px;font-size:15px;color:#f3f3f3}
 .pt-express-card p{margin:0 0 8px;font-size:13px;color:#d4d4d4;line-height:1.45}
 .pt-express-card .muted{color:#a8a29e;font-size:12px}
 .pt-express-card .pt-pull-bar{margin:8px 0}
 .pt-express-card button.ghost{background:#2b2b2b;color:#f3f3f3;border-color:#3f3f46}
 .pt-express-card button.ghost:hover{background:#3a3a3a;filter:none}
 .pt-empty.strip{align-items:flex-start;padding:10px 12px}
 .pt-pull-strip{pointer-events:auto;width:min(620px,100%);background:rgba(26,26,26,.92);border:1px solid #3f3f46;border-radius:10px;padding:10px 14px;color:#f3f3f3;box-shadow:0 8px 24px rgba(0,0,0,.4)}
 .pt-pull-strip h3{margin:0 0 4px;font-size:13px}
 .pt-pull-strip p{margin:0 0 4px;font-size:12px;color:#d4d4d4;line-height:1.4}
 .pt-pull-strip .muted{color:#a8a29e;font-size:12px}
 .pt-pull-strip .pt-pull-bar{margin:6px 0}
 .pt-pull-strip .pt-gaps{max-height:110px;overflow:auto}
 .pt-topups button:disabled{opacity:.55;cursor:default}
 .pt-topups button:disabled:hover{background:#2b2b2b}
 .pt-icon-arriving{animation:pulse 1.1s ease-in-out 2}
 .pt-icon-waiting .glyph{opacity:.45}
 .pt-pull-bar.waiting{overflow:hidden}
 .pt-pull-bar.waiting > span{width:38%!important;animation:ptwait 1.5s ease-in-out infinite alternate}
 @keyframes ptwait{from{margin-left:0}to{margin-left:62%}}
 .pt-topups{display:flex;flex-wrap:wrap;gap:6px;margin-top:10px}
 .pt-topups button{background:#2b2b2b;color:#f3f3f3;border:1px solid #3f3f46;border-radius:6px;padding:6px 10px;font-size:12px;cursor:pointer}
 .pt-topups button:hover{background:#3a3a3a}
 .pt-wm-body .fx-app{height:100%}
</style></head><body>
<header class="appbar"><div class="appbar-in">
<img class="logo" src="%%ICON_DATA%%" alt="" width="46" height="46">
<div class="brandtext">
<div class="brandline"><h1>%%BRAND_NAME%%</h1><span id="rolebadge" class="badge" hidden></span><span id="buildstamp" class="buildstamp" hidden></span></div>
<p class="tag">%%BRAND_TAGLINE%%</p>
<p class="accountline" id="accountline"><span class="helptip" title="Your account link pairs this app with the other Relayn app on the same account, so the two machines can find each other.">?</span><span>Account link: this pairs this app with the other Relayn app on the same account.</span></p>
</div>
</div></header>
<div class="navwrap"><nav id="sectionnav" class="sectionnav" aria-label="Sections" hidden></nav></div>
<main class="wrap">
<p class="bio">%%BRAND_BIO%%</p>
<div id="root">%%MSG_LOADING%%</div>
</main>
<script>
const M = %%MESSAGES_JSON%%;
const POLL = Math.min(%%UIPOLLMS%%, 1000);
function fmt(key, vars){ let s = M[key] || key; if(vars){ for(const k in vars){ s = s.split('{'+k+'}').join(vars[k]); } } return s; }
function esc(s){ return String(s).replace(/[&<>"]/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;'}[c])); }
function mb(n){ return (n/1048576).toFixed(1)+' MB'; }
function spin(){ return '<span class="spinner"></span>'; }
// One icon source of truth: IconSax-style 24px line icons, drawn
// as inline SVG paths with stroke currentColor. Every icon the
// page shows comes from this dictionary through icon(); no emoji
// and no ad hoc glyphs anywhere else.
const ICON_PATHS = {
  folder: '<path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/>',
  files: '<path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/>',
  upload: '<path d="M12 21V9M6 14l6-6 6 6"/><path d="M4 3h16"/>',
  file: '<path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8z"/><path d="M14 3v5h5"/>',
  box: '<path d="M21 8l-9-5-9 5v8l9 5 9-5z"/><path d="M3 8l9 5 9-5"/><path d="M12 13v8"/>',
  settings: '<circle cx="12" cy="12" r="3"/><path d="M12 2v3M12 19v3M2 12h3M19 12h3M4.9 4.9l2.1 2.1M17 17l2.1 2.1M19.1 4.9L17 7M7 17l-2.1 2.1"/>',
  gear: '<circle cx="12" cy="12" r="3"/><path d="M12 2v3M12 19v3M2 12h3M19 12h3M4.9 4.9l2.1 2.1M17 17l2.1 2.1M19.1 4.9L17 7M7 17l-2.1 2.1"/>',
  globe: '<circle cx="12" cy="12" r="9"/><path d="M3 12h18M12 3a15 15 0 0 1 0 18M12 3a15 15 0 0 0 0 18"/>',
  browser: '<circle cx="12" cy="12" r="9"/><path d="M3 12h18M12 3a15 15 0 0 1 0 18M12 3a15 15 0 0 0 0 18"/>',
  'arrow-right': '<path d="M4 12h16M14 6l6 6-6 6"/>',
  check: '<path d="M4 12.5l5 5L20 6.5"/>',
  alert: '<path d="M12 3l10 18H2z"/><path d="M12 10v5M12 18.5v.5"/>',
  clock: '<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3 2"/>',
  download: '<path d="M12 3v12M6 10l6 6 6-6"/><path d="M4 21h16"/>',
  import: '<path d="M12 3v12M6 10l6 6 6-6"/><path d="M4 21h16"/>',
  machine: '<rect x="3" y="4" width="18" height="12" rx="2"/><path d="M9 20h6M12 16v4"/>',
  monitor: '<rect x="3" y="4" width="18" height="12" rx="2"/><path d="M9 20h6M12 16v4"/>',
  eye: '<path d="M2 12s3.5-6 10-6 10 6 10 6-3.5 6-10 6-10-6-10-6z"/><circle cx="12" cy="12" r="3"/>',
  play: '<path d="M7 4l13 8-13 8z"/>',
  x: '<path d="M5 5l14 14M19 5L5 19"/>',
  close: '<path d="M5 5l14 14M19 5L5 19"/>',
  refresh: '<path d="M20 12a8 8 0 1 1-2.3-5.6"/><path d="M20 3v4h-4"/>',
  shield: '<path d="M12 3l8 3v6c0 5-3.5 8-8 9-4.5-1-8-4-8-9V6z"/><path d="M9 12l2 2 4-4"/>',
  key: '<circle cx="8" cy="14" r="4"/><path d="M11 11l9-9M17 4l3 3M14 7l3 3"/>',
  layers: '<path d="M12 3l9 5-9 5-9-5z"/><path d="M3 13l9 5 9-5"/>'
};
function icon(name){
  return '<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">' + (ICON_PATHS[name] || '') + '</svg>';
}
// The section nav row under the appbar: anchor chips to the
// sections already on the page for this role. Sections stay
// visible; the chips only scroll to them.
function renderSectionNav(){
  const nav = document.getElementById('sectionnav');
  if(!nav || !state) return;
  if(document.body.classList.contains('tool-mode')){ nav.hidden = true; return; }
  let items = [];
  if(state.role === 'viewer') items = [['#sec-machines', 'machine', 'Machines']];
  else if(state.features && state.features.move) items = [['#sec-selection', 'folder', 'Selection'], ['#sec-progress', 'clock', 'Progress and status']];
  else if(state.features && state.features.inbox) items = [['#sec-inbox', 'download', 'Incoming moves'], ['#sec-reports', 'file', 'Reports']];
  if(!items.length){ nav.hidden = true; return; }
  nav.innerHTML = items.map(it => '<a class="navchip" href="' + it[0] + '">' + icon(it[1]) + '<span>' + esc(it[2]) + '</span></a>').join('');
  nav.hidden = false;
}
function toolParams(){
  const qs = new URLSearchParams(location.search);
  let tool = qs.get('tool') || '';
  let machineId = qs.get('machineId') || '';
  if((!tool || !machineId) && location.hash){
    const hs = new URLSearchParams(String(location.hash).replace(/^#/, ''));
    if(!tool) tool = hs.get('tool') || '';
    if(!machineId) machineId = hs.get('machineId') || '';
  }
  tool = String(tool || '').toLowerCase();
  if(tool !== 'files' && tool !== 'partition' && tool !== 'hostlog' && tool !== 'backup') tool = '';
  return {tool: tool, machineId: String(machineId || '')};
}
let state = null;
let pendingNote = '';
let moveBusy = false;
async function api(path, body){
  const opt = body ? {method:'POST', headers:{'Content-Type':'application/json'}, body: JSON.stringify(body)} : {};
  const r = await fetch(path, opt); const j = await r.json();
  if(!r.ok) throw new Error(j.error || r.status); return j;
}
async function boot(){
  state = await api('/api/state');
  const b = document.getElementById('rolebadge');
  if(b && state.role){ b.textContent = state.role.charAt(0).toUpperCase() + state.role.slice(1); b.hidden = false; }
  const bs = document.getElementById('buildstamp');
  if(bs && state.buildStamp){ bs.textContent = fmt('buildStampLabel', {stamp: state.buildStamp}); bs.hidden = false; }
  const tp = toolParams();
  if(state.role === 'viewer' && tp.tool && tp.machineId){
    document.body.classList.add('tool-mode', 'tool-' + tp.tool);
    const bio = document.querySelector('main.wrap > .bio');
    if(bio) bio.hidden = true;
    renderSectionNav();
    await renderToolPage(tp.tool, tp.machineId);
    return;
  }
  renderSectionNav();
  if(state.role === 'viewer') renderViewer();
  else if(state.features.move) renderMover();
  else if(state.features.inbox) renderAdmin();
  else document.getElementById('root').textContent = fmt('noFeatures');
}
// ---------- mover selection: a lazy tree ----------
// The selection screen loads only the inventory summary (group
// counts and sizes, diagnostics) and fetches one folder level at a
// time as the owner expands it: folders arrive aggregated, files
// only for the level on screen, at most PAGE rows per fetch. A
// category with 100k+ files (appData on a real laptop) therefore
// opens as fast as one with ten files, where the old shape shipped
// every item to the page and rendered one DOM row per file on
// expansion. Selection is a set of include/exclude rules on
// prefixes and file paths over an inherited default; the sticky
// total is computed from the summary/browse aggregates the rules
// sit on, and Start expands the rules into the same concrete path
// list the start endpoint has always consumed.
const PAGE = 200;
let T = null;
function newTree(sum){
  T = {
    agg: new Map(),    // prefix -> {count, bytes} subtree totals
    fsize: new Map(),  // file path -> size
    nodes: new Map(),  // prefix -> {offset, total, rendered}
    boxes: new Map(),  // prefix -> {el, depth} children container
    inc: new Set(), exc: new Set(),
    rootRule: null,    // null = config default; Select all / Clear set it
    totalAgg: {count: sum.totalFiles, bytes: sum.totalBytes},
  };
  T.agg.set('', T.totalAgg);
  for(const g of sum.groups) T.agg.set(g.key, {count: g.count, bytes: g.bytes});
  return T;
}
function parentPrefix(p){ const i = p.lastIndexOf('/'); return i < 0 ? '' : p.slice(0, i); }
function ancestorPrefixes(p){
  const out = [];
  let c = parentPrefix(p);
  while(true){ out.push(c); if(!c) break; c = parentPrefix(c); }
  return out;
}
function ruleAt(p){ if(T.inc.has(p)) return true; if(T.exc.has(p)) return false; return null; }
function defaultState(){ return T.rootRule !== null ? T.rootRule : !!state.selectAllByDefault; }
function inheritedState(p){
  for(const a of ancestorPrefixes(p)){
    if(!a) break;
    const r = ruleAt(a);
    if(r !== null) return r;
  }
  return defaultState();
}
function aggOf(p){
  const a = T.agg.get(p);
  if(a) return a;
  if(T.fsize.has(p)) return {count: 1, bytes: T.fsize.get(p)};
  return {count: 0, bytes: 0};
}
// Rules strictly below prefix whose path down from prefix crosses
// no other rule: the only rules that change what prefix's own
// inherited state already decides.
function directChildRules(prefix){
  const out = [];
  for(const r of [...T.inc, ...T.exc]){
    if(r === prefix) continue;
    if(prefix && !r.startsWith(prefix + '/')) continue;
    let blocked = false;
    for(const a of ancestorPrefixes(r)){
      if(a === prefix) break;
      if(ruleAt(a) !== null){ blocked = true; break; }
    }
    if(!blocked) out.push(r);
  }
  return out;
}
// Values everything under prefix (inclusive) given the state
// inherited from above it: selected counts/bytes, and whether any
// selected / unselected file exists below (checkbox tri-state).
function evalSubtree(prefix, inherit){
  const own = prefix === '' ? null : ruleAt(prefix);
  const eff = own !== null ? own : inherit;
  const aggHere = aggOf(prefix);
  let count = 0, bytes = 0, anySel = false, anyUnsel = false;
  let coveredC = 0, coveredB = 0;
  for(const k of directChildRules(prefix)){
    const ka = aggOf(k);
    coveredC += ka.count; coveredB += ka.bytes;
    const sub = evalSubtree(k, eff);
    count += sub.count; bytes += sub.bytes;
    anySel = anySel || sub.anySel; anyUnsel = anyUnsel || sub.anyUnsel;
  }
  const remC = aggHere.count - coveredC, remB = aggHere.bytes - coveredB;
  if(remC > 0){
    if(eff){ count += remC; bytes += remB; anySel = true; }
    else { anyUnsel = true; }
  }
  return {count, bytes, anySel, anyUnsel};
}
function nodeCheckState(p){
  const ev = evalSubtree(p, inheritedState(p));
  return {checked: ev.anySel && !ev.anyUnsel, indet: ev.anySel && ev.anyUnsel};
}
function fileChecked(p){
  const r = ruleAt(p);
  return r !== null ? r : inheritedState(p);
}
// Sets the whole subtree under p on or off, the way ticking every
// row in it always did: rules below p are wiped, and p itself only
// carries a rule when the wanted state differs from what it would
// inherit anyway.
function setSubtreeState(p, on){
  for(const s of [T.inc, T.exc]){
    for(const r of [...s]){ if(r === p || r.startsWith(p + '/')) s.delete(r); }
  }
  if(on !== inheritedState(p)){ (on ? T.inc : T.exc).add(p); }
}
function toggleNodeSelection(p){
  const ev = evalSubtree(p, inheritedState(p));
  setSubtreeState(p, !(ev.anySel && !ev.anyUnsel));
  updSelection();
}
function toggleFileSelection(p, on){
  T.inc.delete(p); T.exc.delete(p);
  if(on !== inheritedState(p)){ (on ? T.inc : T.exc).add(p); }
  updSelection();
}
function updSelection(){
  const el = document.getElementById('seltotal');
  if(el){
    const ev = evalSubtree('', defaultState());
    el.textContent = fmt('selectedTotal', {count: ev.count, size: mb(ev.bytes)});
  }
  document.querySelectorAll('.selbox').forEach(c => {
    if(c.hasAttribute('data-node')){
      const st = nodeCheckState(c.dataset.node);
      c.checked = st.checked; c.indeterminate = st.indet;
    } else if(c.hasAttribute('data-path')){
      c.checked = fileChecked(c.dataset.path); c.indeterminate = false;
    }
  });
}
function folderRowHTML(ch, depth){
  return '<div class="nodewrap" data-node="'+esc(ch.path)+'" data-depth="'+depth+'">'
    + '<div class="grouprow folderrow" style="padding-left:'+(6 + (depth - 1) * 20)+'px">'
    + '<button class="ghost toggle" data-node="'+esc(ch.path)+'">&#9656;</button>'
    + '<label class="grouplabel"><input type="checkbox" class="selbox nodebox" data-node="'+esc(ch.path)+'"'+(moveBusy ? ' disabled' : '')+'>'+icon('folder')+'<span class="nodename">'+esc(ch.name)+'</span></label>'
    + '<span class="gmeta num">'+ch.count+' '+esc(fmt('itemsWord'))+', '+mb(ch.bytes)+'</span></div>'
    + '<div class="items" data-node="'+esc(ch.path)+'" style="display:none"></div></div>';
}
function fileRowHTML(ch, depth){
  return '<label class="itemrow" style="padding-left:'+(24 + depth * 20)+'px">'
    + '<input type="checkbox" class="selbox sel" data-path="'+esc(ch.path)+'"'+(moveBusy ? ' disabled' : '')+'>'+icon('file')+''
    + '<span class="ipath" title="'+esc(ch.path)+'">'+esc(ch.name)+'</span>'
    + '<span class="isize num">'+mb(ch.size)+'</span></label>';
}
// Wires the tree controls under rootEl that are not wired yet:
// expand toggles, folder checkboxes, file checkboxes, Show more.
function wireTree(rootEl){
  rootEl.querySelectorAll('.nodewrap').forEach(w => {
    if(w.dataset.wired) return;
    w.dataset.wired = '1';
    const prefix = w.dataset.node;
    const items = w.querySelector('.items');
    T.boxes.set(prefix, {el: items, depth: parseInt(w.dataset.depth, 10)});
    const t = w.querySelector('.toggle');
    if(t) t.onclick = () => toggleExpand(prefix, t);
    const c = w.querySelector('.nodebox');
    if(c) c.onchange = () => toggleNodeSelection(prefix);
  });
  rootEl.querySelectorAll('.sel').forEach(c => {
    if(c.dataset.wired) return;
    c.dataset.wired = '1';
    c.onchange = () => toggleFileSelection(c.dataset.path, c.checked);
  });
  rootEl.querySelectorAll('.morebtn').forEach(b => {
    if(b.dataset.wired) return;
    b.dataset.wired = '1';
    b.onclick = () => loadLevel(b.dataset.node);
  });
}
// Fetches and appends the next page of children for prefix (or the
// first, right after expansion). Rows land as direct children of
// the level's container; the level's own "showing" row is the only
// one replaced between pages.
async function loadLevel(prefix){
  const entry = T.boxes.get(prefix);
  if(!entry) return;
  const box = entry.el;
  let rec = T.nodes.get(prefix);
  if(!rec){ rec = {offset: 0, total: null, rendered: false}; T.nodes.set(prefix, rec); }
  let res;
  try {
    res = await api('/api/inventory/browse?prefix=' + encodeURIComponent(prefix) + '&offset=' + rec.offset + '&limit=' + PAGE);
  } catch(e) {
    rec.rendered = true; rec.total = 0;
    return;
  }
  T.agg.set(prefix, {count: res.count, bytes: res.bytes});
  const oldMore = box.querySelector(':scope > .morerow');
  if(oldMore) oldMore.remove();
  let h = '';
  for(const ch of res.children){
    if(ch.kind === 'folder'){
      T.agg.set(ch.path, {count: ch.count, bytes: ch.bytes});
      h += folderRowHTML(ch, entry.depth + 1);
    } else {
      T.fsize.set(ch.path, ch.size);
      h += fileRowHTML(ch, entry.depth + 1);
    }
  }
  rec.offset += res.children.length;
  rec.total = res.total;
  rec.rendered = true;
  if(rec.offset < rec.total){
    h += '<div class="itemrow morerow" style="padding-left:'+(24 + (entry.depth + 1) * 20)+'px"><span class="muted">'+esc(fmt('showingOf', {shown: rec.offset, total: rec.total}))+'</span><button class="ghost btn-sm morebtn" data-node="'+esc(prefix)+'">'+esc(fmt('showMore'))+'</button></div>';
  }
  box.insertAdjacentHTML('beforeend', h);
  wireTree(box);
  updSelection();
}
async function toggleExpand(prefix, btn){
  const entry = T.boxes.get(prefix);
  if(!entry) return;
  const box = entry.el;
  if(box.style.display !== 'none'){ box.style.display = 'none'; btn.innerHTML = '&#9656;'; return; }
  box.style.display = 'block'; btn.innerHTML = '&#9662;';
  const rec = T.nodes.get(prefix);
  if(rec && rec.rendered) return;
  if(aggOf(prefix).count === 0){
    T.nodes.set(prefix, {offset: 0, total: 0, rendered: true});
    return;
  }
  await loadLevel(prefix);
}
async function renderMover(){
  // Backstage targeting with no profile to aim at: a plain
  // statement and nothing else. Nothing is scanned, so there is
  // no inventory to show and no Start to offer.
  if(state.targeting && !state.targetUser){
    document.getElementById('root').innerHTML = '<div class="card"><div class="cardhead"><h2>'+esc(fmt('targetingNone'))+'</h2>'+
      '<span id="listen" class="listen"><span class="dot"></span><span id="listentext">'+esc(fmt('listening'))+'</span></span></div><p class="muted">'+esc(fmt('targetingNoneHint'))+'</p></div>';
    moverStateSig = moverStateSignature(state);
    startMoverListener();
    return;
  }
  const sum = await api('/api/inventory/summary');
  const diags = sum.diagnostics || {};
  moverStateSig = moverStateSignature(state);
  moverSummarySig = moverSummarySignature(sum);
  newTree(sum);
  let h = '';
  if(pendingNote){ h += '<div class="note ok">'+esc(pendingNote)+'</div>'; pendingNote = ''; }
  if(state.targeting){
    // Whose move this is, stated plainly, with the switcher when
    // this machine holds more than one person's profile.
    h += '<div class="card targetbar"><b>'+esc(fmt('targetingFor', {user: state.targetUser}))+'</b>';
    if(state.targetProfiles && state.targetProfiles.length > 1){
      h += '<div class="targetswitch"><label>'+esc(fmt('targetingSwitch'))+' <select id="targetsel">'+
        state.targetProfiles.map(u => '<option value="'+esc(u)+'"'+(u === state.targetUser ? ' selected' : '')+'>'+esc(u)+'</option>').join('')+
        '</select></label></div>';
    }
    h += '</div>';
  }
  h += '<div class="card" id="sec-selection">';
  h += '<div class="cardhead"><h2>'+icon('folder')+' '+esc(fmt('inventoryTitle'))+'</h2>'+
    '<span id="listen" class="listen"><span class="dot"></span><span id="listentext">'+esc(fmt('listening'))+'</span></span></div>';
  h += '<p class="explainer"><span class="helptip" title="This page refreshes on its own while Listening is on. You do not need to reload this page.">?</span><span>This page refreshes on its own. New totals and unfinished moves appear here without reloading the page.</span></p>';
  h += '<p class="muted" id="movertotal">'+esc(fmt('totalLine', {size: mb(sum.totalBytes), count: sum.totalFiles}))+'</p>';
  if(!sum.totalFiles){ h += '<div class="empty">'+icon('box')+'<p>'+esc(fmt('inventoryEmpty'))+'</p></div>'; }
  // One collapsible group per category, and one per top folder
  // inside files: headers only, straight from the summary. What is
  // inside arrives level by level when a group is expanded.
  h += '<div id="movergroups">';
  const diagShown = {};
  for(const g of sum.groups){
    h += '<div class="group"><div class="grouprow"><button class="ghost toggle" data-node="'+esc(g.key)+'">&#9656;</button><label class="grouplabel"><input type="checkbox" class="selbox grpall" data-node="'+esc(g.key)+'"><span>'+esc(g.label)+'</span></label><span class="gmeta num">'+g.count+' '+esc(fmt('itemsWord'))+', '+mb(g.bytes)+'</span></div>';
    const dg = diags[g.category];
    if(dg && dg.errors && dg.errors.length && !diagShown[g.category]){
      diagShown[g.category] = true;
      h += '<div class="warn diagwrap">'+esc(fmt('scanProblems', {count: dg.errors.length}))+'<ul>'+
        dg.errors.slice(0, 3).map(e => '<li>'+esc(e.path)+': '+esc(e.error)+'</li>').join('')+'</ul></div>';
    }
    if(!g.count){ h += '<div class="muted emptyline">'+esc(fmt('nothingHere'))+'</div>'; }
    h += '<div class="items" data-node="'+esc(g.key)+'" style="display:none"></div></div>';
  }
  h += '</div>';
  h += '</div>';
  h += '<div id="sec-progress"><div id="prog"></div></div><div id="resume"></div>';
  h += '<div class="actionbar"><div class="actionbar-in"><span id="seltotal" class="selinfo"></span><span class="actions"><button id="all" class="ghost">'+esc(fmt('selectAll'))+'</button><button id="clear" class="ghost">'+esc(fmt('clearAll'))+'</button><button id="start">'+esc(fmt('startMove'))+'</button></span></div></div>';
  document.getElementById('root').innerHTML = h;
  const tsel = document.getElementById('targetsel');
  if(tsel) tsel.onchange = async () => {
    // Re-aim, then re-read state and repaint: the inventory, the
    // totals and the header line all belong to the new target.
    try{ await api('/api/target', {user: tsel.value}); }catch(e){}
    state = await api('/api/state');
    renderMover();
  };
  document.querySelectorAll('.group').forEach(gr => {
    const box = gr.querySelector('.items');
    if(!box) return;
    const key = box.dataset.node;
    T.boxes.set(key, {el: box, depth: 0});
    const t = gr.querySelector('.toggle');
    if(t) t.onclick = () => toggleExpand(key, t);
    const c = gr.querySelector('.grpall');
    if(c) c.onchange = () => toggleNodeSelection(key);
  });
  // A group that is itself one file renders that file's row up
  // front; there is no folder level to fetch for it.
  for(const g of sum.groups){
    if(!g.file) continue;
    const entry = T.boxes.get(g.key);
    if(!entry) continue;
    T.fsize.set(g.key, g.size);
    const name = g.key.slice(g.key.lastIndexOf('/') + 1);
    entry.el.innerHTML = fileRowHTML({path: g.key, name, size: g.size}, 1);
    T.nodes.set(g.key, {offset: 1, total: 1, rendered: true});
    wireTree(entry.el);
  }
  document.getElementById('all').onclick = () => { T.inc.clear(); T.exc.clear(); T.rootRule = true; updSelection(); };
  document.getElementById('clear').onclick = () => { T.inc.clear(); T.exc.clear(); T.rootRule = false; updSelection(); };
  document.getElementById('start').onclick = startMove;
  updSelection();
  const inc = await api('/api/moves/incomplete');
  moverResumeSig = (inc.incomplete || []).join('|');
  const resumeEl = document.getElementById('resume');
  if(resumeEl) resumeEl.innerHTML = moverResumeHTML(inc.incomplete || []);
  startMoverListener();
}
// ---------- mover listening ----------
// The Mover shell listens the same way the Viewer machines list
// and the Admin inbox already do: a poll on the named interval
// below re-reads this machine's state, its inventory totals and
// its unfinished moves, and paints only what changed. There is
// no page reload. The selection tree is the person's own work in
// progress, so a poll never rebuilds it while a selection or an
// opened folder is on screen: it refreshes the plain totals line
// and the unfinished moves list in place instead, and leaves the
// tree, the scroll position and any field in use untouched. A
// field being typed in or chosen from is never wiped: while one
// has focus, full repaints wait for a later poll. While a move
// is running the progress view owns the screen and the poll
// leaves every region alone, the way the Admin inbox leaves its
// list alone while an import runs.
const MOVER_POLL_MS = POLL;
let moverGen = 0;
let moverTimer = null;
let moverStateSig = '';
let moverSummarySig = '';
let moverResumeSig = '';
function moverStateSignature(s){
  if(!s) return '';
  return JSON.stringify([s.targeting ? 1 : 0, s.targetUser || '', (s.targetProfiles || []).join(','), s.selectAllByDefault ? 1 : 0, s.role || '']);
}
function moverSummarySignature(sum){
  if(!sum) return '';
  const groups = (sum.groups || []).map(g => [g.key, g.count, g.bytes, g.file ? 1 : 0].join(':')).join('|');
  const diags = sum.diagnostics ? Object.keys(sum.diagnostics).sort().map(k => k + ':' + (((sum.diagnostics[k] || {}).errors || []).length)).join('|') : '';
  return [sum.totalFiles || 0, sum.totalBytes || 0, groups, diags].join('::');
}
function moverResumeHTML(ids){
  if(!ids || !ids.length) return '';
  return ids.map(id => '<p>'+esc(fmt('resumeLine', {id}))+' <button class="ghost" onclick="resumeMove(\''+id+'\', this)">'+esc(fmt('resume'))+'</button></p>').join('');
}
function moverFormFieldActive(){
  const ae = document.activeElement;
  if(!ae) return false;
  const rootEl = document.getElementById('root');
  if(!rootEl || !rootEl.contains(ae)) return false;
  if(ae.tagName === 'TEXTAREA' || ae.tagName === 'SELECT') return true;
  return ae.tagName === 'INPUT' && ae.type !== 'checkbox';
}
function moverTreeInteracted(){
  if(moverFormFieldActive()) return true;
  if(T && (T.inc.size || T.exc.size || T.rootRule !== null)) return true;
  const items = document.querySelectorAll('#sec-selection .items');
  for(const el of items){ if(el.style.display !== 'none' && el.innerHTML) return true; }
  return false;
}
async function moverFullRefresh(nextState){
  const sx = window.scrollX, sy = window.scrollY;
  const focusId = document.activeElement && document.activeElement.id ? document.activeElement.id : '';
  state = nextState;
  await renderMover();
  window.scrollTo(sx, sy);
  if(focusId){ const f = document.getElementById(focusId); if(f) f.focus(); }
}
function startMoverListener(){
  const gen = ++moverGen;
  if(moverTimer){ clearTimeout(moverTimer); moverTimer = null; }
  const tick = async () => {
    if(gen !== moverGen) return;
    if(!moveBusy){
      try {
        const results = await Promise.all([api('/api/state'), api('/api/moves/incomplete'), api('/api/inventory/summary')]);
        if(gen !== moverGen) return;
        setListening(true);
        const nextState = results[0];
        const inc = results[1];
        const sum = results[2];
        const sSig = moverStateSignature(nextState);
        const sumSig = moverSummarySignature(sum);
        const rSig = (inc.incomplete || []).join('|');
        if(rSig !== moverResumeSig){
          moverResumeSig = rSig;
          const resumeEl = document.getElementById('resume');
          if(resumeEl){
            const sy = window.scrollY;
            resumeEl.innerHTML = moverResumeHTML(inc.incomplete || []);
            if(window.scrollY !== sy) window.scrollTo(window.scrollX, sy);
          }
        }
        const stateChanged = sSig !== moverStateSig;
        const identityChanged = state ? ((nextState.targetUser || '') !== (state.targetUser || '') || !!nextState.targeting !== !!state.targeting) : stateChanged;
        if(stateChanged && !moverFormFieldActive() && (identityChanged || !moverTreeInteracted())){
          await moverFullRefresh(nextState);
          return;
        }
        if(sumSig !== moverSummarySig){
          if(moverTreeInteracted()){
            const totalEl = document.getElementById('movertotal');
            if(totalEl) totalEl.textContent = fmt('totalLine', {size: mb(sum.totalBytes), count: sum.totalFiles});
            moverSummarySig = sumSig;
          } else if(!moverFormFieldActive()){
            await moverFullRefresh(nextState);
            return;
          }
        }
      } catch(e) {
        if(gen === moverGen) setListening(false);
      }
    }
    if(gen === moverGen) moverTimer = setTimeout(tick, MOVER_POLL_MS);
  };
  moverTimer = setTimeout(tick, MOVER_POLL_MS);
}
// regionRoots returns the rules of one polarity that actually open
// (want=true) or close (want=false) a region: a rule whose nearest
// rule ancestor has the other polarity, or which has no rule
// ancestor while the root default is the other polarity.
function regionRoots(set, want){
  const out = [];
  for(const r of set){
    let nearest = null;
    for(const a of ancestorPrefixes(r)){
      if(!a) break;
      const x = ruleAt(a);
      if(x !== null){ nearest = x; break; }
    }
    if(nearest === null) nearest = defaultState();
    if(nearest !== want) out.push(r);
  }
  return out;
}
async function fetchPaths(prefix){
  const r = await api('/api/inventory/paths?prefix=' + encodeURIComponent(prefix));
  return r.paths || [];
}
// Expands the rule-based selection into the concrete path list:
// the root default first, then the region-opening and
// region-closing rules shallow-to-deep, so deeper rules win inside
// shallower ones exactly as the totals evaluator reads them.
async function expandSelectionPaths(){
  const sel = new Set();
  if(defaultState()){
    for(const p of await fetchPaths('')) sel.add(p);
  }
  const ops = [];
  for(const r of regionRoots(T.inc, true)) ops.push({r, on: true});
  for(const r of regionRoots(T.exc, false)) ops.push({r, on: false});
  ops.sort((a, b) => a.r.split('/').length - b.r.split('/').length);
  for(const op of ops){
    if(T.fsize.has(op.r)){
      if(op.on) sel.add(op.r); else sel.delete(op.r);
      continue;
    }
    const paths = await fetchPaths(op.r);
    for(const p of paths){ if(op.on) sel.add(p); else sel.delete(p); }
  }
  return [...sel];
}
function setControlsEnabled(on){
  const btn = document.getElementById('start');
  if(btn){ btn.disabled = !on; if(on) btn.textContent = fmt('startMove'); }
  const all = document.getElementById('all'), clr = document.getElementById('clear');
  if(all) all.disabled = !on;
  if(clr) clr.disabled = !on;
  document.querySelectorAll('.selbox').forEach(c => c.disabled = !on);
}
function phaseLabel(ph){
  if(ph === 'preparing') return fmt('phasePreparing');
  if(ph === 'packing') return fmt('phasePacking');
  if(ph === 'waiting') return fmt('phaseWaiting');
  if(ph === 'sending') return fmt('sending');
  return ph || '';
}
// renderPreparing paints the progress screen in the same frame as
// the click, before the start request has even returned: a move
// click can never leave the screen looking unchanged.
function renderPreparing(){
  const el = document.getElementById('prog');
  if(!el) return;
  el.innerHTML = '<div class="card"><div class="proghead"><span class="progphase">'+esc(fmt('phasePreparing'))+'</span></div><div class="bar indet"><i></i></div></div>';
  el.scrollIntoView({block:'start'});
}
function renderProgress(id, p){
  const el = document.getElementById('prog');
  if(!el) return;
  const phase = p.phase || p.status;
  if(phase === 'waiting'){
    el.innerHTML = '<div class="card"><div class="warn"><span class="spinner"></span><b>'+esc(fmt('phaseWaiting'))+'</b><p class="warntext">'+esc(fmt('waitingText', {destination: p.destination || fmt('destinationUnknown')}))+'</p></div>'+
      '<div class="progbtns"><button class="ghost" onclick="cancelMove(\''+id+'\', this)">'+esc(fmt('cancel'))+'</button></div></div>';
    return;
  }
  let pct = null;
  if(phase === 'packing' && p.packTotal > 0) pct = Math.round(100*(p.packDone || 0)/p.packTotal);
  else if(p.totalChunks) pct = Math.round(100*p.ackedChunks/p.totalChunks);
  let h = '<div class="card"><div class="proghead"><span class="progphase">'+esc(phaseLabel(phase))+'</span>';
  if(pct !== null) h += '<span class="pct num">'+pct+'%</span>';
  h += '</div>';
  h += '<div class="muted">'+esc(p.status)+(p.lane ? ' ('+esc(p.lane)+')' : '')+'</div>';
  if(pct !== null) h += '<div class="bar"><i style="width:'+pct+'%"></i></div>';
  else h += '<div class="bar indet"><i></i></div>';
  const meta = [];
  if(phase === 'packing' && p.packTotal > 0) meta.push((p.packDone || 0)+'/'+p.packTotal+' '+fmt('itemsWord'));
  if(p.totalBytes) meta.push(mb(p.ackedBytes)+' / '+mb(p.totalBytes));
  if(p.totalChunks) meta.push(p.ackedChunks+'/'+p.totalChunks+' '+fmt('chunksWord'));
  if(p.__rate > 0 && phase === 'sending') meta.push(mb(p.__rate)+'/s');
  if(meta.length) h += '<div class="progmeta">'+meta.map(x => '<span class="num">'+esc(x)+'</span>').join('')+'</div>';
  if(p.__eta) h += '<div class="muted" style="margin-top:6px">'+esc(p.__eta)+'</div>';
  if(p.currentPath) h += '<div class="curfile">'+esc(p.currentPath)+'</div>';
  if(p.browserExcluded && p.browserExcluded.length){
    h += '<div class="warn" style="margin-top:12px"><b>'+esc(fmt('browserLeftTitle'))+'</b><p class="warntext">'+esc(fmt('browserLeftNote'))+'</p><ul class="entries">'+
      p.browserExcluded.slice(0, 10).map(x => '<li>'+esc(x)+'</li>').join('')+'</ul>'+
      (p.browserExcluded.length > 10 ? '<p class="muted">+'+(p.browserExcluded.length - 10)+' more</p>' : '')+'</div>';
  }
  if(phase === 'sent') h += '<div class="ok" style="margin-top:12px">'+esc(fmt('moveSent'))+'</div>';
  if(phase === 'failed') h += '<div class="err" style="margin-top:12px">'+esc(p.error || '')+'</div><div class="progbtns"><button class="ghost" onclick="renderMover()">'+esc(fmt('back'))+'</button></div>';
  if(phase === 'packing' || phase === 'sending') h += '<div class="progbtns"><button class="ghost" onclick="cancelMove(\''+id+'\', this)">'+esc(fmt('cancel'))+'</button></div>';
  h += '</div>';
  el.innerHTML = h;
}
async function startMove(){
  if(moveBusy) return;
  moveBusy = true;
  setControlsEnabled(false);
  const btn = document.getElementById('start');
  if(btn) btn.innerHTML = spin() + esc(fmt('startBusy'));
  renderPreparing();
  try {
    const paths = await expandSelectionPaths();
    const r = await api('/api/moves/start', {selection: {paths}});
    watch(r.moveId);
  } catch(e) {
    moveBusy = false;
    const el = document.getElementById('prog');
    if(el) el.innerHTML = '<div class="err">'+esc(fmt('errorPrefix') + e.message)+'</div>';
    setControlsEnabled(true);
  }
}
async function resumeMove(id, btn){
  if(moveBusy) return;
  moveBusy = true;
  if(btn){ btn.disabled = true; btn.innerHTML = spin() + esc(fmt('startBusy')); }
  renderPreparing();
  try {
    await api('/api/moves/'+id+'/resume', {});
    watch(id);
  } catch(e) {
    moveBusy = false;
    const el = document.getElementById('prog');
    if(el) el.innerHTML = '<div class="err">'+esc(fmt('errorPrefix') + e.message)+'</div>';
  }
}
async function cancelMove(id, btn){
  if(btn){ btn.disabled = true; btn.innerHTML = spin() + esc(fmt('cancel')); }
  try { await api('/api/moves/'+id+'/cancel', {}); } catch(e) {}
}
function etaText(sec){
  if(sec < 60) return Math.max(1, Math.round(sec)) + 's';
  if(sec < 3600) return Math.round(sec/60) + ' min';
  return (sec/3600).toFixed(1) + ' h';
}
async function watch(id){
  const t0 = Date.now();
  let lastAck = 0, lastT = t0, rate = 0;
  for(;;){
    let p;
    try { p = await api('/api/moves/'+id+'/progress'); }
    catch(e){ await new Promise(r => setTimeout(r, POLL)); continue; }
    const now = Date.now();
    if(p.ackedBytes > lastAck && now > lastT){
      const r = (p.ackedBytes - lastAck) / ((now - lastT) / 1000);
      rate = rate ? rate*0.5 + r*0.5 : r;
      lastAck = p.ackedBytes; lastT = now;
    }
    p.__rate = rate;
    // Estimated time left, from the measured uplink so far: the
    // bytes already confirmed over the elapsed seconds. An estimate,
    // labelled as one, never a promise.
    const elapsed = (now - t0) / 1000;
    if(p.ackedBytes > 0 && elapsed > 1 && p.totalBytes > p.ackedBytes){
      const avg = p.ackedBytes / elapsed;
      if(avg > 0) p.__eta = fmt('etaLine', {eta: etaText((p.totalBytes - p.ackedBytes) / avg)});
    }
    if(p.status === 'cancelled'){ moveBusy = false; pendingNote = fmt('moveCancelled'); renderMover(); return; }
    renderProgress(id, p);
    if(p.status === 'sent' || p.status === 'failed'){ moveBusy = false; setControlsEnabled(true); break; }
    await new Promise(r => setTimeout(r, POLL));
  }
}
// The Admin inbox auto-listens, the way the Relayn extension inbox
// does: after the first render a poll on the configured interval
// (POLL) re-reads /api/inbox and, when anything changed, re-renders
// ONLY the list region in place. No reload, no scroll jump, and the
// import progress (#imp) and report (#rep) regions are never
// touched by a poll. While an import is running the list is left
// completely alone: its rows carry the busy state of that import.
let inboxGen = 0;
let inboxTimer = null;
let inboxSig = '';
let knownMoves = new Set();
let importActive = false;
function inboxSignature(moves){
  return moves.map(m => [m.moveId, m.status, m.localChunks, m.cloudChunks, m.totalChunks, m.imported].join(':')).join('|');
}
function inboxListHTML(moves, freshIds){
  if(!moves.length) return '<div class="empty">'+icon('box')+'<p class="muted">'+esc(fmt('inboxEmpty'))+'</p></div>';
  let h = '<table><thead><tr><th>'+esc(fmt('colMove'))+'</th><th>'+esc(fmt('colFrom'))+'</th><th class="r">'+esc(fmt('colSize'))+'</th><th class="r">'+esc(fmt('colFiles'))+'</th><th>'+esc(fmt('colStatus'))+'</th><th></th></tr></thead><tbody>';
  for(const m of moves){
    // A move whose transfer has not finished offers no Import at
    // all: importing it could only park the receiver on a wait for
    // the other machine, and a finished transfer is served by the
    // cloud alone. The row shows how much has arrived instead, and
    // the inbox poll brings the buttons back on its own when the
    // status flips to sent (or when this machine already holds
    // every chunk, the direct lane's finished state).
    const ready = m.status === 'sent' || (m.totalChunks > 0 && m.localChunks >= m.totalChunks);
    let actions;
    if(ready){
      actions = '<button class="btn-sm" onclick="doImport(\''+m.moveId+'\', this)">'+esc(fmt('import'))+'</button> '+
        (m.imported > 0 ? '<button class="ghost btn-sm" onclick="doReimport(\''+m.moveId+'\', this)">'+esc(fmt('reimport'))+'</button> ' : '')+
        '<button class="ghost btn-sm" onclick="importParts(\''+m.moveId+'\', this)">'+esc(fmt('importParts'))+'</button> '+
        '<button class="ghost btn-sm" onclick="showReport(\''+m.moveId+'\')">'+esc(fmt('report'))+'</button>';
    } else {
      const arrived = Math.max(m.cloudChunks || 0, m.localChunks || 0);
      actions = '<span class="muted">'+esc(fmt('stillTransferring', {arrived: arrived, total: m.totalChunks}))+'<br>'+esc(fmt('stillTransferringHint'))+'</span>';
    }
    h += '<tr'+(freshIds && freshIds.has(m.moveId) ? ' class="newrow"' : '')+'><td>'+esc(m.name)+'</td><td>'+esc(m.moverName)+'</td><td class="r num">'+mb(m.totalBytes)+'</td><td class="r num">'+m.totalFiles+'</td><td><span class="pill">'+esc(m.status)+'</span></td>'+
      '<td class="rowbtns">'+actions+'</td></tr>';
  }
  return h + '</tbody></table>';
}
function setListening(on){
  const el = document.getElementById('listen');
  if(!el) return;
  el.classList.toggle('down', !on);
  const t = document.getElementById('listentext');
  if(t) t.textContent = fmt(on ? 'listening' : 'reconnecting');
}
function startInboxListener(){
  const gen = ++inboxGen;
  if(inboxTimer){ clearTimeout(inboxTimer); inboxTimer = null; }
  const tick = async () => {
    if(gen !== inboxGen) return;
    if(!importActive){
      try {
        const moves = await api('/api/inbox');
        if(gen !== inboxGen) return;
        setListening(true);
        const sig = inboxSignature(moves);
        if(sig !== inboxSig){
          const fresh = new Set();
          for(const m of moves){ if(!knownMoves.has(m.moveId)) fresh.add(m.moveId); }
          inboxSig = sig;
          knownMoves = new Set(moves.map(m => m.moveId));
          const box = document.getElementById('inboxlist');
          if(box) box.innerHTML = inboxListHTML(moves, fresh);
        }
      } catch(e) {
        // Poll failed (app or cloud unreachable): say so next to
        // the title and keep trying on the same interval. The next
        // success flips the indicator back on its own.
        if(gen === inboxGen) setListening(false);
      }
    }
    if(gen === inboxGen) inboxTimer = setTimeout(tick, POLL);
  };
  inboxTimer = setTimeout(tick, POLL);
}
async function renderAdmin(){
  const moves = await api('/api/inbox');
  inboxSig = inboxSignature(moves);
  knownMoves = new Set(moves.map(m => m.moveId));
  let h = '';
  if(pendingNote){ h += '<div class="note ok">'+esc(pendingNote)+'</div>'; pendingNote = ''; }
  h += '<div class="card" id="sec-inbox"><div class="cardhead"><h2>'+icon('download')+' '+esc(fmt('inboxTitle'))+'</h2>'+
    '<span id="listen" class="listen"><span class="dot"></span><span id="listentext">'+esc(fmt('listening'))+'</span></span></div>';
  h += '<p class="explainer" data-explainer="inbox"><span class="helptip" title="The inbox refreshes on its own while Listening is on. You do not need to reload this page.">?</span><span>The inbox refreshes on its own. New moves appear here without reloading the page.</span></p>';
  h += '<p class="explainer" data-explainer="import"><span class="helptip" title="Import places the files in place on this machine, in the folders they belong in.">?</span><span>Import places files in place on this machine, in the folders they belong in.</span></p>';
  h += '<div id="inboxlist">'+inboxListHTML(moves, null)+'</div>';
  h += '</div><div id="imp"></div><div id="sec-reports"><div id="rep"></div></div>';
  document.getElementById('root').innerHTML = h;
  startInboxListener();
}
function setRowBusy(btn, labelKey){
  const tr = btn.closest('tr');
  if(tr) tr.querySelectorAll('button').forEach(b => b.disabled = true);
  btn.innerHTML = spin() + esc(fmt(labelKey));
}
function renderImportProgress(id, s){
  const el = document.getElementById('imp');
  if(!el) return;
  // The waiting state below is reachable only for a direct-lane
  // import, whose chunks are arriving on this machine's own disk.
  // A cloud import never enters it: the cloud lane fetches from
  // the store alone, and a move still transferring is refused by
  // the engine before any import starts.
  if(s.status === 'waiting'){
    el.innerHTML = '<div class="card"><div class="warn"><span class="spinner"></span><b>'+esc(fmt('phaseWaiting'))+'</b><p class="warntext">'+esc(fmt('waitingText', {destination: s.sourceName || fmt('destinationUnknown')}))+'</p></div>'+
      '<div class="progbtns"><button class="ghost" onclick="cancelImport(\''+id+'\', this)">'+esc(fmt('cancel'))+'</button></div></div>';
    return;
  }
  let pct = null, meta = '';
  if(s.status === 'importing'){
    if(s.filesTotal > 0){ pct = Math.round(100*s.filesDone/s.filesTotal); meta = s.filesDone+'/'+s.filesTotal+' '+fmt('itemsWord'); }
  } else {
    if(s.chunksTotal > 0){ pct = Math.round(100*s.chunksDone/s.chunksTotal); meta = s.chunksDone+'/'+s.chunksTotal+' '+fmt('chunksWord'); }
  }
  const phase = s.status === 'importing' ? fmt('phaseImporting') : fmt('phaseFetching');
  let h = '<div class="card"><div class="proghead"><span class="progphase">'+esc(phase)+'</span>';
  if(pct !== null) h += '<span class="pct num">'+pct+'%</span>';
  h += '</div>';
  if(pct !== null) h += '<div class="bar"><i style="width:'+pct+'%"></i></div>';
  else h += '<div class="bar indet"><i></i></div>';
  if(meta) h += '<div class="progmeta"><span class="num">'+esc(meta)+'</span></div>';
  if(s.currentPath) h += '<div class="curfile">'+esc(s.currentPath)+'</div>';
  h += '<div class="progbtns"><button class="ghost" onclick="cancelImport(\''+id+'\', this)">'+esc(fmt('cancel'))+'</button></div></div>';
  el.innerHTML = h;
}
let impTimer = null;
let impGen = 0;
function pollImport(id){
  stopImpPoll();
  const gen = ++impGen;
  const tick = async () => {
    if(gen !== impGen) return;
    try { const s = await api('/api/inbox/'+id+'/import-progress'); if(gen === impGen) renderImportProgress(id, s); } catch(e) {}
    if(gen === impGen) impTimer = setTimeout(tick, POLL);
  };
  tick();
}
function stopImpPoll(){ impGen++; if(impTimer){ clearTimeout(impTimer); impTimer = null; } }
async function cancelImport(id, btn){
  if(btn){ btn.disabled = true; btn.innerHTML = spin() + esc(fmt('cancel')); }
  try { await api('/api/inbox/'+id+'/import-cancel', {}); } catch(e) {}
}
async function runImport(id, selection, reimport){
  // While an import runs, the inbox listener leaves the list
  // completely alone (importActive): the rows hold this import's
  // busy state and the progress view owns the screen.
  importActive = true;
  renderImportProgress(id, {status: 'fetching', chunksDone: 0, chunksTotal: 0});
  pollImport(id);
  try {
    const rep = await api('/api/inbox/'+id+'/import', {selection, reimport: !!reimport});
    stopImpPoll();
    importActive = false;
    if(rep && rep.cancelled){ pendingNote = fmt('importCancelled'); renderAdmin(); return; }
    const html = '<div class="note ok">'+esc(fmt('importDone'))+'</div>' + reportHTML(rep);
    await renderAdmin();
    document.getElementById('rep').innerHTML = html;
  } catch(e) {
    stopImpPoll();
    importActive = false;
    await renderAdmin();
    const el = document.getElementById('imp');
    if(el) el.innerHTML = '<div class="err">'+esc(fmt('errorPrefix') + e.message)+'</div>';
  }
}
async function doImport(id, btn){
  if(btn) setRowBusy(btn, 'importBusy');
  runImport(id, {all: true});
}
async function doReimport(id, btn){
  // An already-imported move can be imported again: the files are
  // restored again at their locations on this machine.
  if(btn) setRowBusy(btn, 'importBusy');
  runImport(id, {all: true}, true);
}
async function importParts(id, btn){
  const parts = prompt(fmt('partsPrompt'));
  if(!parts) return;
  if(btn) setRowBusy(btn, 'importBusy');
  const paths = parts.split(',').map(s => s.trim()).filter(Boolean);
  runImport(id, {paths});
}
async function showReport(id){
  try {
    const rep = await api('/api/inbox/'+id+'/report');
    document.getElementById('rep').innerHTML = reportHTML(rep);
  } catch(e) {
    document.getElementById('rep').innerHTML = '<div class="err">'+esc(fmt('errorPrefix') + e.message)+'</div>';
  }
}
function entryList(entries, cap){
  const max = cap || 100;
  const list = entries.slice(0, max);
  let h = '<ul class="entries">'+list.map(e => '<li><span>'+esc(e.path)+'</span>'+(e.reason ? ' <span class="ereason">'+esc(e.reason)+'</span>' : '')+'</li>').join('')+'</ul>';
  if(entries.length > list.length) h += '<p class="muted">+ '+(entries.length - list.length)+'</p>';
  return h;
}
function continuityHTML(rep){
  const c = rep.continuity;
  if(!c) return '';
  let h = '<div class="card"><h3>'+esc(fmt('continuityTitle'))+'</h3>';
  h += '<p class="ok">'+esc(fmt('readyNow'))+': '+(c.readyNow || []).length+'</p>';
  if(c.needsAttention && c.needsAttention.length){
    h += '<div class="warn"><b>'+esc(fmt('needsAttention'))+': '+c.needsAttention.length+'</b>'+entryList(c.needsAttention)+'</div>';
  } else {
    h += '<p class="ok">'+esc(fmt('needsAttention'))+': 0</p>';
  }
  if(c.restoredTo && c.restoredTo.length) h += entryList(c.restoredTo);
  if(c.notes && c.notes.length) h += '<ul class="entries muted">'+c.notes.map(n => '<li>'+esc(n)+'</li>').join('')+'</ul>';
  return h + '</div>';
}
function browserHTML(br){
  let h = '<div class="repsec"><h3>browser</h3>';
  if(br.components && br.components.length) h += entryList(br.components);
  if(br.failed && br.failed.length) h += '<div class="warn">'+entryList(br.failed)+'</div>';
  if(br.origins && br.origins.length){
    h += '<table><tbody>'+br.origins.map(o => '<tr><td>'+esc(o.origin)+'</td><td><span class="pill">'+esc(o.status)+'</span></td><td class="muted">'+esc(o.detail || '')+'</td></tr>').join('')+'</tbody></table>';
  }
  if(br.notes && br.notes.length) h += '<ul class="entries muted">'+br.notes.map(n => '<li>'+esc(n)+'</li>').join('')+'</ul>';
  return h + '</div>';
}
// reportHTML renders the import report as a tidy card: headline
// numbers as a definition list, then the lists that need eyes
// (failed, skipped, notes, browser outcomes). Labels are the
// report's own field names; prose stays in config messages. The
// full JSON remains one tap away in a details element.
function reportHTML(rep){
  let h = continuityHTML(rep);
  h += '<div class="card"><h3>'+esc(fmt('report'))+'</h3>';
  h += '<dl class="facts">'
    + '<div class="fact"><dt>totalFiles</dt><dd class="num">'+(rep.totalFiles || 0)+'</dd></div>'
    + '<div class="fact"><dt>moved</dt><dd class="num">'+(rep.moved || []).length+'</dd></div>'
    + '<div class="fact"><dt>skipped</dt><dd class="num">'+(rep.skipped || []).length+'</dd></div>'
    + '<div class="fact"><dt>failed</dt><dd class="num">'+(rep.failed || []).length+'</dd></div>'
    + '<div class="fact"><dt>notPlaced</dt><dd class="num">'+(rep.unplaced || []).length+'</dd></div>'
    + '<div class="fact"><dt>verified</dt><dd>'+(rep.verified ? '&#10003;' : '&#10007;')+'</dd></div>'
    + '</dl>';
  if(rep.failed && rep.failed.length) h += '<div class="repsec"><h3>failed</h3>'+entryList(rep.failed)+'</div>';
  if(rep.unplaced && rep.unplaced.length) h += '<div class="repsec"><h3>not placed</h3>'+entryList(rep.unplaced)+'</div>';
  if(rep.skipped && rep.skipped.length) h += '<div class="repsec"><h3>skipped</h3>'+entryList(rep.skipped)+'</div>';
  if(rep.notes && rep.notes.length) h += '<div class="repsec"><h3>notes</h3><ul class="entries">'+rep.notes.map(n => '<li>'+esc(n)+'</li>').join('')+'</ul></div>';
  if(rep.browser) h += browserHTML(rep.browser);
  h += '<details class="raw"><summary>'+esc(fmt('report'))+'</summary><pre>'+esc(JSON.stringify(rep, null, 1))+'</pre></details>';
  return h + '</div>';
}
// ---------- the Viewer build: Background Admin ----------
// Machines hub stays in the main window (list + tool buttons).
// Files, Partition, Host log, and Backup each open in their own child
// window (?tool=files|partition|hostlog|backup&machineId=...) for a full view.
// window.open must NOT use noopener: a null return was misread as
// "blocked" and navigated the hub into tool mode, so closing a
// tool window killed Machines. If open is truly blocked,
// same-window fallback.
// Disabled buttons always say WHY. Failures show a helper card.
async function vQueue(type, payload, machine){
  const m = machine;
  if(!m) throw new Error('no machine selected');
  const r = await api('/api/viewer/command', {machineId: m.machineId, type: type, payload: payload || {}});
  if(!r.commandId) throw new Error('the cloud did not queue the command');
  return r.commandId;
}
async function vWait(commandId, timeoutMs, pollMs){
  const end = Date.now() + (timeoutMs || 60000);
  const poll = pollMs || 80;
  while(Date.now() < end){
    const r = await api('/api/viewer/result/' + encodeURIComponent(commandId));
    if(r && (r.status === 'done' || r.done === true)) return r.result;
    await new Promise(res => setTimeout(res, poll));
  }
  throw new Error(fmt('viewerWaiting'));
}
function vSetStatus(text, isErr){
  const el = document.getElementById('vstatus');
  if(!el) return;
  el.textContent = text || '';
  el.classList.toggle('err', !!isErr);
  if(el.classList.contains('desk-status')) el.classList.toggle('err', !!isErr);
}
function showDiagnose(hostId, info){
  const el = document.getElementById(hostId);
  if(!el) return;
  const failed = (info && info.failed) || 'Something went wrong';
  const means = (info && info.means) || 'Relayn could not finish this step.';
  const next = (info && info.next) || 'Try again. If it keeps failing, copy the raw error for Muse.';
  const raw = (info && info.raw) || '';
  el.hidden = false;
  el.innerHTML = '<div class="diagnose"><h3>What went wrong</h3><dl>'
    + '<dt>What failed</dt><dd>' + esc(failed) + '</dd>'
    + '<dt>What this means</dt><dd>' + esc(means) + '</dd>'
    + '<dt>What to do next</dt><dd>' + esc(next) + '</dd>'
    + '</dl>'
    + (raw ? '<div class="raw">Raw error (keep for Muse): ' + esc(raw) + '</div>' : '')
    + '</div>';
}
function clearDiagnose(hostId){
  const el = document.getElementById(hostId);
  if(!el) return;
  el.hidden = true;
  el.innerHTML = '';
}
function diagnoseFromError(raw, kind){
  const text = String(raw || '');
  const t = text.toLowerCase();
  let failed = 'The request failed';
  let means = 'Relayn could not complete this step on the machine.';
  let next = 'Check that the machine is online, then try again. If it keeps failing, copy the raw error for Muse.';
  if(kind === 'host-log'){
    failed = 'Could not read the Host log';
    means = 'The Host did not return its log lines for this machine.';
    next = 'Confirm the machine is online and the Host is stamped with the host log door, then try again.';
  } else if(kind === 'files'){
    failed = 'Files action failed';
    means = 'The Files tool could not finish browse, download, or upload.';
    next = 'Confirm the machine is online and Files is enabled, then try again.';
    if(text === fmt('viewerTimedOut') || t.indexOf('did not answer in time') >= 0){
      failed = 'The machine did not answer in time';
      means = 'Files waited for a command result and the wait ended without a reply.';
      next = 'Confirm the machine is online and the Host is stamped, then try the Files action again.';
    } else if(text === fmt('filesNoCommandId') || t.indexOf('command id') >= 0){
      failed = 'Files did not get a command id from the cloud';
      means = 'The upload or queue step returned without a command for the machine.';
      next = 'Try again. If it keeps failing, copy the raw error for Muse.';
    } else if(text === fmt('filesDownloadTimedOut') || t.indexOf('download timed out') >= 0){
      failed = 'Saving the download timed out';
      means = 'The machine sent files, but saving them locally did not finish in time.';
      next = 'Check disk space on this computer, then try Copy from machine again.';
    }
  }
  if(/failed to fetch|networkerror|cloud unreachable|load failed/i.test(text)){
    failed = 'Cannot reach the cloud from this Admin Viewer';
    means = fmt('viewerCloudUnreachable');
    next = 'Check this computer online status. This page keeps trying on its own.';
  }
  return {failed: failed, means: means, next: next, raw: text};
}
function vMachinesNormalise(r){
  if(Array.isArray(r)) return r;
  return (r && r.machines) || [];
}
function openToolWindow(tool, machineId){
  // Machines hub must survive: open the tool as a real child window.
  // Do NOT pass noopener: browsers then return null from window.open
  // and the old null-means-blocked path navigated the hub into tool
  // mode, so closing the desk killed Machines and forced a Viewer restart.
  const u = new URL(location.href);
  u.searchParams.set('tool', tool);
  u.searchParams.set('machineId', machineId);
  u.hash = '';
  const w = Math.min(screen.availWidth || 1400, 1480);
  const h = Math.min(screen.availHeight || 900, 940);
  const name = 'relayn-' + tool + '-' + machineId;
  let win = null;
  try { win = window.open(u.toString(), name, 'width=' + w + ',height=' + h); } catch(e) { win = null; }
  if(win){
    try { win.opener = null; } catch(e) {}
    try { win.focus(); } catch(e) {}
    return;
  }
  // Popup truly blocked: same-window fallback only.
  location.href = u.toString();
}
function filesDisableReason(m){
  const caps = (m.capabilities && typeof m.capabilities === 'object') ? m.capabilities : {};
  if(caps.files !== true) return fmt('filesDisabled');
  if(m.pollOk === false) return fmt('viewerPollFailing', {reason: m.pollError || 'the last order check failed'});
  // Offline is allowed: Files then lists from the standing inventory with
  // the three states (ready / preparing / not here yet). Live Host browse
  // is used only while the machine is online. Never merge the two.
  return '';
}
function partitionDisableReason(m){
  // Partition reads sealed moves in the cloud; source Host need not be online.
  if(!m || !m.machineId) return 'No machine selected.';
  return '';
}
function hostLogDisableReason(m){
  // The Host log is read live from the machine, so the machine
  // must be online and hearing orders before the door opens.
  if(m.pollOk === false) return fmt('viewerPollFailing', {reason: m.pollError || 'the last order check failed'});
  if(!m.online) return fmt('hostLogOffline');
  return '';
}
// The Update Host deed's per-machine row state: which row is
// showing its confirm, which rows have an update queued (with
// the target stamp and the anchor deed time seen at queue time,
// so the listening refresh can retire the state when the deed
// lands), and the last refusal message a row must show plainly.
let VA = { confirm: {}, updating: {}, msg: {} };
// The Dump a Host deed's row state, beside the anchor deed's:
// confirm arms the in-row confirm, removing holds the row while
// the deed is in flight (the listening refresh drops the row
// itself once the deed lands), msg carries a refusal plainly.
let VR = { confirm: {}, removing: {}, msg: {} };
function anchorUpdateDisableReason(m){
  // Ordering an update talks to the machine through the cloud,
  // so the machine must be online and hearing orders, exactly
  // like the Host log door.
  if(m.pollOk === false) return fmt('viewerPollFailing', {reason: m.pollError || 'the last order check failed'});
  if(!m.online) return fmt('anchorUpdateOffline');
  return '';
}
function backupDisableReason(m){
  // Backup status reads the standing record the cloud already
  // holds for this machine, so the machine need not be online,
  // and a machine with nothing yet shows an honest empty state.
  if(!m || !m.machineId) return 'No machine selected.';
  return '';
}
function btnWrap(attrs, label, reason){
  // attrs is the opening <button ...> without closing >; reason shown when disabled
  const disabled = /\bdisabled\b/.test(attrs);
  let h = '<span class="btnwrap">' + attrs + '>' + esc(label) + '</button>';
  if(disabled && reason){
    h += '<span class="btn-reason">' + esc(reason) + '</span>';
  }
  h += '</span>';
  return h;
}
async function renderViewer(){
  let h = '';
  h += '<div class="card" id="sec-machines"><div class="cardhead"><h2>'+icon('machine')+' '+esc(fmt('viewerTitle'))+'</h2>'+
    '<span class="actions"><button class="ghost btn-sm" id="vrefresh">'+esc(fmt('viewerRefresh'))+'</button></span>'+
    '<span id="listen" class="listen"><span class="dot"></span><span id="listentext">'+esc(fmt('listening'))+'</span></span></div>';
  h += '<p class="muted">'+esc(fmt('viewerIntro'))+'</p>';
  h += '<p class="explainer"><span class="helptip" title="Each tool opens in its own window so you get a full view.">?</span><span>Files, Access Computer, Host log, and Backup each open in their own window for a full view. This Machines list stays the hub.</span></p>';
  h += '<div id="vlist"><p class="muted">'+esc(fmt('loading'))+'</p></div></div>';
  document.getElementById('root').innerHTML = h;
  document.getElementById('vrefresh').onclick = () => loadViewerMachines();
  // Listening starts immediately: never wait on the first machines
  // fetch. A hung or slow first load used to delay the listener, so
  // machine 173 (and any Host that enrolled a moment later) stayed
  // invisible until the owner clicked Refresh.
  startViewerListener();
  loadViewerMachines().catch(() => {});
}
async function renderToolPage(tool, machineId){
  let machines = [];
  try { machines = vMachinesNormalise(await api('/api/viewer/machines')); }
  catch(e) {
    document.getElementById('root').innerHTML = '<div id="vdiagnose"></div><p class="err" id="vstatus"></p>';
    const d = diagnoseFromError(viewerConnText(e), tool === 'files' ? 'files' : (tool + '-open'));
    showDiagnose('vdiagnose', d);
    vSetStatus(fmt('errorPrefix') + viewerConnText(e), true);
    return;
  }
  const m = machines.find(x => x.machineId === machineId) || {machineId: machineId, name: machineId, online: true, capabilities: {files: true}};
  if(tool === 'files'){
    renderFilesToolShell(m);
    document.getElementById('ffdir').value = (state && state.filesDownloadDir) || './relayn-downloads';
    document.getElementById('ffdownload').onclick = () => prepareFilesConfirm();
    document.getElementById('ffupload').onclick = () => uploadFileToMachine();
    document.getElementById('ffback').onclick = () => filesGoBack();
    document.getElementById('ffforward').onclick = () => filesGoForward();
    document.getElementById('ffup').onclick = () => filesGoUp();
    document.getElementById('ffgo').onclick = () => filesGoAddress();
    document.getElementById('ffrefresh').onclick = () => navigateFiles(VF.path || '', { refresh: true });
    await openFilesPanel(m);
  } else if(tool === 'partition'){
    renderPartitionShell(m);
    wirePartitionChrome(m);
    await openPartitionPanel(m);
  } else if(tool === 'hostlog'){
    renderHostLogToolShell(m);
    await loadHostLog(m);
  } else if(tool === 'backup'){
    renderBackupToolShell(m);
    await loadBackupStatus(m);
  }
}
// ---------- the Host log door (Viewer) ----------
// One press asks the machine for the newest lines of its own
// Host log (a signed host-log command, answered with the tail)
// and shows them here, read only. Refresh asks again. The door
// exists so a desk refusal can be read in full from the admin's
// chair instead of hunting host.log on the machine by hand.
let HL = { machine: null };
function renderHostLogToolShell(m){
  HL.machine = m;
  let h = '<div class="desk-chrome">';
  h += '<h2>' + esc(fmt('hostLogTitle')) + ' · ' + esc(m.name || m.machineId) + '</h2>';
  h += '<p class="meta">' + esc(fmt('hostLogIntro')) + '</p>';
  h += '<p class="desk-status" id="vstatus">' + esc(fmt('viewerWaiting')) + '</p>';
  h += '<button class="ghost" id="hlrefresh">' + esc(fmt('hostLogRefresh')) + '</button>';
  h += '<button class="ghost" id="hlhub" title="Back to Machines hub">Machines</button>';
  h += '</div>';
  h += '<div id="vdiagnose" hidden></div>';
  h += '<div class="card"><p class="muted" id="hlmeta"></p><pre id="hlbody" class="logview"></pre></div>';
  document.getElementById('root').innerHTML = h;
  document.getElementById('hlrefresh').onclick = () => loadHostLog(m);
  document.getElementById('hlhub').onclick = () => {
    const u = new URL(location.href);
    u.searchParams.delete('tool');
    u.searchParams.delete('machineId');
    try {
      if(window.opener && !window.opener.closed){ window.close(); return; }
    } catch(e) {}
    location.href = u.toString();
  };
}
async function loadHostLog(m){
  HL.machine = m;
  clearDiagnose('vdiagnose');
  vSetStatus(fmt('viewerWaiting'));
  const body = document.getElementById('hlbody');
  const meta = document.getElementById('hlmeta');
  try {
    const id = await vQueue('host-log', {}, m);
    const res = await vWait(id, 60000, 250);
    if(res && res.error) throw new Error(res.error);
    const text = (res && res.log) || '';
    if(body) body.textContent = text || fmt('hostLogEmpty');
    if(meta){
      meta.textContent = fmt('hostLogCount', {count: (res && res.lines) || 0}) +
        (res && res.note ? ' · ' + res.note : '');
    }
    vSetStatus('');
  } catch(e) {
    const msg = (e && e.message) || String(e);
    showDiagnose('vdiagnose', diagnoseFromError(msg, 'host-log'));
    vSetStatus(fmt('errorPrefix') + msg, true);
  }
}
// ---------- the Backup door (Viewer) ----------
// One look answers three questions for a machine: what is
// protected, what is still waiting, and when it was last
// checked. The numbers are the cloud's standing record for the
// machine (one merged read through the Viewer), so the door
// works while the machine sleeps, and a machine that has not
// been checked yet shows an honest empty state. Read only.
let BK = { machine: null };
function renderBackupToolShell(m){
  BK.machine = m;
  let h = '<div class="desk-chrome">';
  h += '<h2>' + esc(fmt('backupTitle')) + ' · ' + esc(m.name || m.machineId) + '</h2>';
  h += '<p class="meta">' + esc(fmt('backupIntro')) + '</p>';
  h += '<p class="desk-status" id="vstatus">' + esc(fmt('viewerWaiting')) + '</p>';
  h += '<button class="ghost" id="bkrefresh">' + esc(fmt('backupRefresh')) + '</button>';
  h += '<button class="ghost" id="bkhub" title="Back to Machines hub">Machines</button>';
  h += '</div>';
  h += '<div id="vdiagnose" hidden></div>';
  h += '<div class="card" id="bkbody"><p class="muted">' + esc(fmt('loading')) + '</p></div>';
  document.getElementById('root').innerHTML = h;
  document.getElementById('bkrefresh').onclick = () => loadBackupStatus(m);
  document.getElementById('bkhub').onclick = () => {
    const u = new URL(location.href);
    u.searchParams.delete('tool');
    u.searchParams.delete('machineId');
    try {
      if(window.opener && !window.opener.closed){ window.close(); return; }
    } catch(e) {}
    location.href = u.toString();
  };
}
function backupStateLine(st){
  // Waiting work with a sleeping machine: the rest follows when
  // it wakes. Waiting work with an awake machine: it is on its
  // way now. Nothing waiting: everything is protected.
  const waiting = st.seederState ? (st.pending || 0) : (st.waitingFiles || 0);
  if(waiting > 0) return st.hostAwake ? fmt('backupStateCopying') : fmt('backupStateAsleep');
  return fmt('backupStateProtected');
}
function backupCheckNowBtnHTML(){
  return ' <button class="ghost" id="bkchecknow">' + esc(fmt('backupCheckNow')) + '</button>';
}
// probeNowPress is the one Check now behaviour behind every
// door's button (Backup, Files, Access Computer): the button
// disables with the Checking label, the press asks the server
// to check the machine for new files now, and the outcome
// comes back through done(ok, err) so each door restores its
// own way. A press that never reaches the server reports at
// once, with its error, so the button can come back right
// away instead of sitting disabled.
async function probeNowPress(btn, machineId, done){
  btn.disabled = true;
  btn.textContent = fmt('backupChecking');
  try {
    await api('/api/partition/probe-now', { machineId: machineId });
    done(true, null);
  } catch(e) {
    done(false, e);
  }
}
// probeNowRestore puts a Check now button back to its ready
// state after a press.
function probeNowRestore(btn){
  if(!btn) return;
  btn.disabled = false;
  btn.textContent = fmt('backupCheckNow');
}
// probeNowHoldMs is how long a landed Check now press stays
// in its Checking state: the check runs on the server and
// its result reaches the catalog a little later, so the
// pressing door refreshes or restores after this hold.
const probeNowHoldMs = 6000;
function wireBackupCheckNow(){
  const btn = document.getElementById('bkchecknow');
  if(!btn) return;
  btn.onclick = () => {
    const m = BK.machine;
    if(!m) return;
    probeNowPress(btn, m.machineId, (ok) => {
      if(!ok){
        // The press never reached the server: restore the
        // button so it can be pressed again.
        probeNowRestore(btn);
        return;
      }
      // Refresh the status so Last checked catches up. The
      // refresh also re-renders this button back to its
      // ready state.
      setTimeout(() => { if(BK.machine === m) loadBackupStatus(m); }, probeNowHoldMs);
    });
  };
}
// wireFilesCheckNow wires the Files window's Check now
// button to the same press the Backup door makes, against
// the Files window's machine. A press that never reaches
// the server restores at once, with the reason in the
// window's status line.
function wireFilesCheckNow(m){
  const btn = document.getElementById('ffchecknow');
  if(!btn) return;
  if(!m || !m.machineId){ btn.disabled = true; return; }
  btn.onclick = () => {
    probeNowPress(btn, m.machineId, (ok, e) => {
      if(!ok){
        probeNowRestore(btn);
        fSetStatus(fmt('errorPrefix') + viewerConnText(e));
        return;
      }
      setTimeout(() => probeNowRestore(btn), probeNowHoldMs);
    });
  };
}
// wirePartitionCheckNow is the Access Computer taskbar's
// Check now button: the same press again, against this
// window's machine, with a failed press named in the
// window's status line.
function wirePartitionCheckNow(m){
  const btn = document.getElementById('ptchecknow');
  if(!btn) return;
  if(!m || !m.machineId){ btn.disabled = true; return; }
  btn.onclick = () => {
    probeNowPress(btn, m.machineId, (ok, e) => {
      if(!ok){
        probeNowRestore(btn);
        pSetStatus(fmt('errorPrefix') + viewerConnText(e), true);
        return;
      }
      setTimeout(() => probeNowRestore(btn), probeNowHoldMs);
    });
  };
}
function renderBackupStatus(st){
  const body = document.getElementById('bkbody');
  if(!body) return;
  if(st.empty){
    body.innerHTML = '<p class="muted">' + esc(fmt('backupEmpty')) + '</p>'
      + '<p>' + esc(fmt('backupLastChecked')) + ': ' + esc(fmt('backupNotChecked')) + backupCheckNowBtnHTML() + '</p>';
    wireBackupCheckNow();
    return;
  }
  let when = fmt('backupNotChecked');
  if(st.hostCatalogAt){
    const d = new Date(st.hostCatalogAt);
    if(!isNaN(d.getTime())) when = d.toLocaleString();
  }
  let h = '<p><b>' + esc(backupStateLine(st)) + '</b></p>';
  h += '<p>' + esc(fmt('backupProtected')) + ': ' + esc(fmt('backupProtectedLine', {count: st.protectedFiles || 0, bytes: fmtBytes(st.protectedBytes || 0)})) + '</p>';
  h += '<p>' + esc(fmt('backupWaiting')) + ': ' + esc(fmt('backupWaitingLine', {count: st.waitingFiles || 0})) + '</p>';
  h += '<p>' + esc(fmt('backupLastChecked')) + ': ' + esc(when) + backupCheckNowBtnHTML() + '</p>';
  body.innerHTML = h;
  wireBackupCheckNow();
}
async function loadBackupStatus(m){
  BK.machine = m;
  clearDiagnose('vdiagnose');
  vSetStatus(fmt('viewerWaiting'));
  try {
    const st = await api('/api/partition/backup-status?machineId=' + encodeURIComponent(m.machineId));
    renderBackupStatus(st);
    vSetStatus('');
  } catch(e) {
    const msg = (e && e.message) || String(e);
    showDiagnose('vdiagnose', diagnoseFromError(msg, 'backup'));
    vSetStatus(fmt('errorPrefix') + msg, true);
  }
}
function filesToolShellHTML(m){
  let h = '<div class="fx-app" id="fxapp" tabindex="0">';
  h += '<div class="fx-titlebar"><h2 id="vfilestitle">' + esc(fmt('filesTitle') + ': ' + (m.name || m.machineId)) + '</h2>';
  h += '<p class="fx-hint">' + esc(fmt('filesConfirmFetch')) + '</p>';
  h += '<button class="ghost btn-sm" id="ffclosehub" title="Back to Machines" style="margin-left:auto">Machines</button></div>';
  h += '<div id="vdiagnose" hidden></div>';
  h += '<div class="fx-ribbon">';
  h += '<button class="ghost btn-sm" id="ffdownload" type="button"><span class="helptip" title="Copy selected items from the machine to this computer. You will confirm the exact list first.">?</span> ' + esc(fmt('filesCopyFrom')) + '</button>';
  h += '<span class="fx-sep"></span>';
  h += '<button class="ghost btn-sm" id="ffupload" type="button"><span class="helptip" title="Copy the chosen local file onto the machine at the destination folder.">?</span> ' + esc(fmt('filesCopyTo')) + '</button>';
  h += '<span class="fx-sep"></span>';
  h += '<button class="ghost btn-sm" id="ffchecknow" type="button">' + esc(fmt('backupCheckNow')) + '</button>';
  h += '<span class="fx-sep"></span>';
  h += '<span class="muted">' + esc(fmt('filesViewDetails')) + '</span>';
  h += '</div>';
  h += '<div class="fx-navrow">';
  h += '<button class="ghost btn-sm" id="ffback" type="button" title="' + esc(fmt('back')) + '">&#8592;</button>';
  h += '<button class="ghost btn-sm" id="ffforward" type="button" title="' + esc(fmt('filesForward')) + '">&#8594;</button>';
  h += '<button class="ghost btn-sm" id="ffup" type="button" title="' + esc(fmt('filesUp')) + '">&#8593;</button>';
  h += '<div class="fx-addr" id="ffaddr">';
  h += '<div class="fx-crumbs" id="ffcrumbs"></div>';
  h += '<input type="text" id="ffpath" spellcheck="false" autocomplete="off" aria-label="' + esc(fmt('filesAddress')) + '">';
  h += '</div>';
  h += '<button class="ghost btn-sm" id="ffgo" type="button">' + esc(fmt('filesGo')) + '</button>';
  h += '<button class="ghost btn-sm" id="ffrefresh" type="button" title="' + esc(fmt('filesRefresh')) + '">' + icon('refresh') + '</button>';
  h += '</div>';
  h += '<div class="fx-body">';
  h += '<nav class="fx-sidebar" id="ffsidebar" aria-label="Navigation pane">';
  h += '<button type="button" class="fx-navitem" data-fxnav="home">' + icon('box') + '<span>' + esc(fmt('filesHome')) + '</span></button>';
  h += '<div class="fx-navsec">' + esc(fmt('filesQuickAccess')) + '</div>';
  const pins = [
    ['files/Desktop', fmt('filesPinDesktop')],
    ['files/Downloads', fmt('filesPinDownloads')],
    ['files/Documents', fmt('filesPinDocuments')],
    ['files/Pictures', fmt('filesPinPictures')],
    ['files/Music', fmt('filesPinMusic')],
    ['files/Videos', fmt('filesPinVideos')]
  ];
  for(const p of pins){
    h += '<button type="button" class="fx-navitem" data-fxnav="' + esc(p[0]) + '">' + icon('folder') + '<span>' + esc(p[1]) + '</span></button>';
  }
  h += '<div class="fx-navsec">' + esc(fmt('filesThisPC')) + '</div>';
  h += '<button type="button" class="fx-navitem" data-fxnav="">' + icon('machine') + '<span>' + esc(fmt('filesThisPC')) + '</span></button>';
  h += '<button type="button" class="fx-navitem" data-fxnav="files">' + icon('folder') + '<span>files</span></button>';
  h += '<button type="button" class="fx-navitem" data-fxnav="appData">' + icon('folder') + '<span>appData</span></button>';
  h += '<button type="button" class="fx-navitem" data-fxnav="browser">' + icon('browser') + '<span>browser</span></button>';
  h += '<button type="button" class="fx-navitem" data-fxnav="setup">' + icon('settings') + '<span>setup</span></button>';
  h += '</nav>';
  h += '<div class="fx-main"><section class="fx-worth" id="ffworth" hidden aria-label="' + esc(fmt('partitionSmartKeepTitle')) + '">'
    + '<button type="button" class="fx-worth-toggle" id="ffworthtoggle" aria-expanded="true" aria-controls="ffworthlist"><span>' + esc(fmt('partitionSmartKeepTitle')) + '</span><span class="fx-worth-chevron" aria-hidden="true">&#9662;</span></button>'
    + '<div id="ffworthlist" class="fx-worth-list"></div></section><div id="ffilesbody" class="explorer-scroll"></div></div>';
  h += '</div>';
  h += '<div class="fx-footer">';
  h += '<div class="vbar"><label>' + esc(fmt('filesSaveTo')) + ' <input type="text" id="ffdir" size="34"></label></div>';
  h += '<div id="ffconfirm"></div><p class="muted" id="ffstatus"></p>';
  h += '<div class="vbar"><input type="file" id="ffile"><input type="text" id="ffdest" placeholder="' + esc(fmt('filesDestFolder')) + '" size="28"></div>';
  h += '<p class="muted" id="ffupstatus"></p>';
  h += '</div>';
  h += '<div class="fx-statusline"><span id="ffcount"></span><span id="ffselhint"></span></div>';
  h += '</div>';
  return h;
}
function renderFilesToolShell(m){
  document.getElementById('root').innerHTML = filesToolShellHTML(m);
  filesSmartKeepWire();
  wireFilesCheckNow(m);
  document.getElementById('ffclosehub').onclick = () => {
    const u = new URL(location.href);
    u.searchParams.delete('tool');
    u.searchParams.delete('machineId');
    location.href = u.toString();
  };
}
// viewerConnText tells the Viewer's two connection diseases
// apart, because they are different diseases. A wait that
// timed out on the machine is the machine-not-answering case
// and keeps the waiting words (vWait's own error). A failure
// to even make the request (the browser's \"Failed to fetch\"
// TypeError when this app stopped answering) or this app
// reporting it could not reach the cloud (\"cloud unreachable:
// ...\") means the cloud link is the sick part, and the copy
// must say that instead: the owner's 2026-10-27 test showed a
// bare \"Failed to fetch\" over the machines card and the
// machine-blaming waiting text in the session and files cards
// at the same time, for one cloud/link failure.
function viewerConnText(e){
  const msg = (e && e.message) || String(e || '');
  if(msg === fmt('viewerWaiting')) return msg;
  if(msg === fmt('viewerTimedOut')) return msg;
  if(msg === fmt('filesNoCommandId')) return msg;
  if(msg === fmt('filesDownloadTimedOut')) return msg;
  // The licence binding refusal: the cloud names it by code
  // (ADMIN_KEY_REQUIRED or ADMIN_KEY_MISMATCH), and the hub
  // answers with ONE plain sentence, never a generic failure.
  if(msg === 'ADMIN_KEY_REQUIRED' || msg === 'ADMIN_KEY_MISMATCH') return fmt('viewerNotBound');
  if((e && e.name === 'TypeError') || /failed to fetch|networkerror|load failed/i.test(msg)) return fmt('viewerCloudUnreachable');
  if(msg.indexOf('cloud unreachable') === 0) return fmt('viewerCloudUnreachable');
  return msg;
}
async function loadViewerMachines(){ return loadViewerMachinesQuiet(false); }
let viewerTimer = null, viewerGen = 0, viewerSig = '', viewerFetch = 0;
// viewerSignature is the change detector for the automatic
// listener: everything about a machine row that the list
// renders, so a poll re-renders only when the picture actually
// changed (a heartbeat landing, a session opening or ending, a
// run mode flip), never merely because the timer fired.
// lastSeen is included at minute granularity so a Host that was
// offline long enough to drop, then heartbeats again, always
// repaints even when other fields look unchanged.
function viewerSignature(machines){
  return JSON.stringify((machines || []).map(m => [
    m.machineId, m.online ? 1 : 0, m.state || '', m.runMode || '',
    m.interactiveUser || '', m.interactiveAway ? 1 : 0,
    m.pollOk === false ? ('fail:' + (m.pollError || '')) : 'ok',
    m.sessions ? JSON.stringify(m.sessions) : '',
    m.capabilities ? JSON.stringify(m.capabilities) : '',
    m.buildStamp || '',
    m.anchorLast ? (m.anchorLast.outcome + '|' + (m.anchorLast.at || '')) : '',
    m.lastSeen ? String(m.lastSeen).slice(0, 16) : '',
  ]));
}
// startViewerListener is the listening law in the Viewer
// (owner, 2026-10-27: \"listening automatically is law in all
// relayn products\"): the machines list keeps itself current on
// the app poll interval with no user action, the Listening
// indicator at the right edge of the Machines header shows the
// state of that listening, and a failed poll flips it to
// \"Reconnecting...\" and leaves the last good list on screen: a
// sick connection must never blank the machines into a bare
// error. This listener covers the machine rows between
// sessions. The manual Refresh stays, as an extra.
function startViewerListener(){
  const gen = ++viewerGen;
  if(viewerTimer) clearInterval(viewerTimer);
  // Immediate quiet kick: do not wait for the interval's first
  // tick, and do not wait for any loud first-load promise.
  loadViewerMachinesQuiet(true).catch(() => {});
  viewerTimer = setInterval(() => {
    if(gen !== viewerGen) return;
    loadViewerMachinesQuiet(true).catch(() => {});
  }, POLL);
}
async function loadViewerMachinesQuiet(quiet){
  const box = document.getElementById('vlist');
  if(!box) return;
  const fetchId = ++viewerFetch;
  let machines;
  try { machines = vMachinesNormalise(await api('/api/viewer/machines')); }
  catch(e) {
    if(fetchId !== viewerFetch) return;
    setListening(false);
    if(!quiet){
      box.innerHTML = '<div id="vmachdiagnose"></div><div class="err">' + esc(fmt('errorPrefix') + viewerConnText(e)) + '</div>';
      showDiagnose('vmachdiagnose', diagnoseFromError(viewerConnText(e), 'viewer'));
    }
    return;
  }
  if(fetchId !== viewerFetch) return;
  setListening(true);
  const sig = viewerSignature(machines);
  if(quiet && sig === viewerSig) return;
  viewerSig = sig;
  if(!machines.length){ box.innerHTML = '<div class="empty">'+icon('machine')+'<p class="muted">'+esc(fmt('viewerMachinesEmpty'))+'</p></div>'; return; }
  box.innerHTML = machines.map(m => {
    const caps = (m.capabilities && typeof m.capabilities === 'object') ? m.capabilities : {};
    // Retire a queued update's row state when the deed lands:
    // the machine reports the target build, or its anchor note
    // moves past the deed seen when the update was ordered.
    const updState = VA.updating[m.machineId];
    if(updState && ((m.buildStamp && m.buildStamp === updState.stamp) ||
        (m.anchorLast && m.anchorLast.at && m.anchorLast.at !== updState.anchorAt))){
      delete VA.updating[m.machineId];
    }
    const hasUser = !!m.interactiveUser;
    const filesReason = filesDisableReason(m);
    const filesOK = !filesReason;
    const awayNote = (hasUser && m.interactiveAway)
      ? fmt('viewerUserAway', {user: m.interactiveUser}) : '';
    const pollNote = (m.pollOk === false)
      ? fmt('viewerPollFailing', {reason: m.pollError || 'the last order check failed'}) : '';
    const buildNote = m.buildStamp ? fmt('viewerBuildStamp', {stamp: m.buildStamp}) : '';
    const anchorNote = (m.anchorLast && m.anchorLast.outcome)
      ? fmt('viewerAnchorLast', {outcome: m.anchorLast.outcome}) +
        (m.anchorLast.detail ? ' · ' + m.anchorLast.detail : '') : '';
    let btns = '<span class="btns">';
    if(caps.files === true || filesReason){
      btns += btnWrap('<button class="btn-sm" data-files="' + esc(m.machineId) + '"' + (filesOK ? '' : ' disabled') + (filesReason ? ' title="' + esc(filesReason) + '"' : ''),
        fmt('filesTitle'), filesReason);
    } else {
      btns += '<span class="btnwrap"><span class="muted">' + esc(fmt('filesDisabled')) + '</span></span>';
    }
    const partReason = partitionDisableReason(m);
    const partOK = !partReason;
    btns += btnWrap('<button class="btn-sm" data-partition="' + esc(m.machineId) + '"' + (partOK ? '' : ' disabled') + (partReason ? ' title="' + esc(partReason) + '"' : ''),
      fmt('partitionTitle'), partReason);
    const hostLogReason = hostLogDisableReason(m);
    const hostLogOK = !hostLogReason;
    btns += btnWrap('<button class="btn-sm" data-hostlog="' + esc(m.machineId) + '"' + (hostLogOK ? '' : ' disabled') + (hostLogReason ? ' title="' + esc(hostLogReason) + '"' : ''),
      fmt('hostLogTitle'), hostLogReason);
    const backupReason = backupDisableReason(m);
    const backupOK = !backupReason;
    btns += btnWrap('<button class="btn-sm" data-backup="' + esc(m.machineId) + '"' + (backupOK ? '' : ' disabled') + (backupReason ? ' title="' + esc(backupReason) + '"' : ''),
      fmt('backupTitle'), backupReason);
    // The Update Host deed: offered only on a machine that
    // carries the anchor (a Host) whose build differs from this
    // Viewer's own build. The four roles ship in lockstep, so
    // this Viewer's stamp is the current build; the server
    // still enforces that the target is the build it serves,
    // and a refusal comes back as a plain message on the row.
    const ownStamp = (state && state.buildStamp) || '';
    if(caps.anchor === true && ownStamp && m.buildStamp !== ownStamp){
      if(VA.confirm[m.machineId]){
        btns += '<span class="btnwrap"><span class="muted">' + esc(fmt('anchorUpdateConfirm', {machine: m.name || m.machineId, stamp: ownStamp})) + '</span><br>' +
          '<button class="btn-sm" data-anchor-confirm="' + esc(m.machineId) + '">' + esc(fmt('anchorUpdateConfirmBtn')) + '</button> ' +
          '<button class="btn-sm ghost" data-anchor-cancel="' + esc(m.machineId) + '">' + esc(fmt('cancel')) + '</button></span>';
      } else if(VA.updating[m.machineId]){
        btns += '<span class="btnwrap"><span class="muted">' + esc(fmt('anchorUpdating')) + '</span></span>';
      } else {
        const auReason = anchorUpdateDisableReason(m);
        btns += '<span class="btnwrap"><button class="btn-sm" data-anchor-update="' + esc(m.machineId) + '"' + (auReason ? ' disabled' : '') + '>' +
          '<span class="helptip" title="' + esc(fmt('anchorUpdateHint')) + '">?</span> ' + esc(fmt('anchorUpdateBtn')) + '</button>' +
          (auReason ? '<span class="btn-reason">' + esc(auReason) + '</span>' : '') + '</span>';
      }
    }
    // The Dump a Host deed: on every row, never disabled by the
    // machine being offline (a lost machine is exactly the case
    // for it: the deed is server-side and final). One tap arms
    // the in-row confirm, which names the machine and the
    // finality in plain words; the confirm does the deed.
    if(VR.confirm[m.machineId]){
      btns += '<span class="btnwrap"><span class="muted">' + esc(fmt('retireConfirm', {machine: m.name || m.machineId})) + '</span><br>' +
        '<button class="btn-sm danger" data-retire-confirm="' + esc(m.machineId) + '">' + esc(fmt('retireConfirmBtn')) + '</button> ' +
        '<button class="btn-sm ghost" data-retire-cancel="' + esc(m.machineId) + '">' + esc(fmt('cancel')) + '</button></span>';
    } else if(VR.removing[m.machineId]){
      btns += '<span class="btnwrap"><span class="muted">' + esc(fmt('retireRemoving')) + '</span></span>';
    } else {
      btns += '<span class="btnwrap"><button class="btn-sm danger" data-retire="' + esc(m.machineId) + '">' +
        '<span class="helptip" title="' + esc(fmt('retireHint')) + '">?</span> ' + esc(fmt('retireBtn')) + '</button></span>';
    }
    btns += '</span>';
    return '<div class="vrow"><span class="vdot'+(m.online ? ' on' : '')+'"></span>'+
      '<span class="grow"><b>'+esc(m.name || m.machineId)+'</b> <span class="muted">'+esc(m.machineId)+'</span><br>'+
      '<span class="muted">'+esc(m.online ? fmt('viewerOnline') : fmt('viewerOffline'))+' · '+esc(m.state || 'idle')+(m.os ? ' · '+esc(m.os) : '')+'</span> <span class="pill'+(m.online ? ' on' : '')+'">'+esc(m.online ? fmt('viewerOnline') : fmt('viewerOffline'))+'</span>'+
      (m.runMode === 'foreground' ? ' <span class="pill">'+esc(fmt('viewerTempMode'))+'</span>' : '')+
      (m.runMode === 'service' ? ' <span class="muted">'+esc(fmt('viewerServiceMode'))+'</span>' : '')+
      (m.runMode === 'foreground' ? '<br><span class="muted">'+esc(fmt('viewerTempModeNote'))+'</span>' : '')+
      (awayNote ? '<br><span class="muted">'+esc(awayNote)+'</span>' : '')+
      (buildNote ? '<br><span class="muted">'+esc(buildNote)+'</span>' : '')+
      (anchorNote ? '<br><span class="muted">'+esc(anchorNote)+'</span>' : '')+
      (VA.msg[m.machineId] ? '<br><span class="err">'+esc(VA.msg[m.machineId])+'</span>' : '')+
      (VR.msg[m.machineId] ? '<br><span class="err">'+esc(VR.msg[m.machineId])+'</span>' : '')+
      (pollNote ? '<br><span class="err">'+esc(pollNote)+'</span>' : '')+'</span>'+
      btns + '</div>';
  }).join('');
  box.querySelectorAll('[data-files]').forEach(btn => {
    btn.onclick = () => {
      if(btn.disabled) return;
      const m = machines.find(x => x.machineId === btn.dataset.files);
      if(m) openToolWindow('files', m.machineId);
    };
  });
  box.querySelectorAll('[data-partition]').forEach(btn => {
    btn.onclick = () => {
      if(btn.disabled) return;
      const m = machines.find(x => x.machineId === btn.dataset.partition);
      if(m) openToolWindow('partition', m.machineId);
    };
  });
  box.querySelectorAll('[data-hostlog]').forEach(btn => {
    btn.onclick = () => {
      if(btn.disabled) return;
      const m = machines.find(x => x.machineId === btn.dataset.hostlog);
      if(m) openToolWindow('hostlog', m.machineId);
    };
  });
  box.querySelectorAll('[data-backup]').forEach(btn => {
    btn.onclick = () => {
      if(btn.disabled) return;
      const m = machines.find(x => x.machineId === btn.dataset.backup);
      if(m) openToolWindow('backup', m.machineId);
    };
  });
  box.querySelectorAll('[data-anchor-update]').forEach(btn => {
    btn.onclick = () => {
      if(btn.disabled) return;
      const id = btn.dataset.anchorUpdate;
      delete VA.msg[id];
      VA.confirm[id] = true;
      loadViewerMachines().catch(() => {});
    };
  });
  box.querySelectorAll('[data-anchor-cancel]').forEach(btn => {
    btn.onclick = () => {
      delete VA.confirm[btn.dataset.anchorCancel];
      loadViewerMachines().catch(() => {});
    };
  });
  box.querySelectorAll('[data-anchor-confirm]').forEach(btn => {
    btn.onclick = async () => {
      if(btn.disabled) return;
      const id = btn.dataset.anchorConfirm;
      const m = machines.find(x => x.machineId === id);
      delete VA.confirm[id];
      btn.disabled = true;
      const stamp = (state && state.buildStamp) || '';
      try {
        // A dedicated fetch, not the shared api() helper: a
        // refusal must surface the server's own plain message
        // from the body, not the bare error code.
        const res = await fetch('/api/viewer/anchor-update', {
          method: 'POST',
          headers: {'Content-Type': 'application/json'},
          body: JSON.stringify({machineId: id, stamp: stamp})
        });
        const j = await res.json().catch(() => ({}));
        if(!res.ok){
          if(j && j.message){
            VA.msg[id] = j.message;
          } else {
            // No plain message came back: translate a known
            // transport error, else fall back to the deed's own
            // plain line. A bare error code never reaches the row.
            const rawErr = (j && j.error) || '';
            const friendly = viewerConnText(new Error(rawErr));
            VA.msg[id] = (friendly && friendly !== rawErr) ? friendly : fmt('anchorUpdateFailed');
          }
        } else {
          delete VA.msg[id];
          VA.updating[id] = { stamp: stamp, anchorAt: (m && m.anchorLast && m.anchorLast.at) || '' };
        }
      } catch(e) {
        VA.msg[id] = viewerConnText(e);
      }
      loadViewerMachines().catch(() => {});
    };
  });
  box.querySelectorAll('[data-retire]').forEach(btn => {
    btn.onclick = () => {
      const id = btn.dataset.retire;
      delete VR.msg[id];
      VR.confirm[id] = true;
      loadViewerMachines().catch(() => {});
    };
  });
  box.querySelectorAll('[data-retire-cancel]').forEach(btn => {
    btn.onclick = () => {
      delete VR.confirm[btn.dataset.retireCancel];
      loadViewerMachines().catch(() => {});
    };
  });
  box.querySelectorAll('[data-retire-confirm]').forEach(btn => {
    btn.onclick = async () => {
      if(btn.disabled) return;
      const id = btn.dataset.retireConfirm;
      delete VR.confirm[id];
      btn.disabled = true;
      try {
        // A dedicated fetch like the anchor deed's: a refusal
        // surfaces the server's own plain message on the row.
        const res = await fetch('/api/viewer/retire', {
          method: 'POST',
          headers: {'Content-Type': 'application/json'},
          body: JSON.stringify({machineId: id})
        });
        const j = await res.json().catch(() => ({}));
        if(!res.ok){
          if(j && j.message){
            VR.msg[id] = j.message;
          } else {
            const rawErr = (j && j.error) || '';
            const friendly = viewerConnText(new Error(rawErr));
            VR.msg[id] = (friendly && friendly !== rawErr) ? friendly : fmt('retireFailed');
          }
        } else {
          delete VR.msg[id];
          VR.removing[id] = true;
        }
      } catch(e) {
        VR.msg[id] = viewerConnText(e);
      }
      loadViewerMachines().catch(() => {});
    };
  });
}

// ---------- the Viewer build: Files door ----------
// Win11 Explorer replica: left nav (Home / Quick access / This PC),
// ribbon Copy verbs, Back/Forward/Up/Refresh, breadcrumb address,
// Details list, Enter/Backspace, confirm-before-move kept. Transfer
// waits use fWait (named timeout, never parks on viewerWaiting).
let VF = { machine: null, checked: new Map(), cache: new Map(), pages: new Map(), pending: null, path: '', history: [], forward: [], focusPath: '', backend: null, listingSource: 'live' };
let FW = { items: [], collapsed: false };
const FX_HOME = '__home__';
const FX_PINS = [
  { path: 'files/Desktop', labelKey: 'filesPinDesktop' },
  { path: 'files/Downloads', labelKey: 'filesPinDownloads' },
  { path: 'files/Documents', labelKey: 'filesPinDocuments' },
  { path: 'files/Pictures', labelKey: 'filesPinPictures' },
  { path: 'files/Music', labelKey: 'filesPinMusic' },
  { path: 'files/Videos', labelKey: 'filesPinVideos' }
];
function fmtBytes(n){
  // Size units law: sizes read KB, MB, GB or TB, never raw bytes.
  n = Number(n || 0);
  if(!isFinite(n) || n <= 0) return '0 KB';
  const units = ['KB', 'MB', 'GB', 'TB'];
  let v = n / 1024, u = 0;
  while(v >= 1024 && u < units.length - 1){ v /= 1024; u++; }
  return String(Math.round(v * 10) / 10) + ' ' + units[u];
}
function fSetStatus(text){ const el = document.getElementById('ffstatus'); if(el) el.textContent = text; }
// Three-state vocabulary (shared across Files offline + Partition Explorer).
// Internal names: available / seeding / waiting. User copy never says those.
function filesUsesAvailability(){
  return (VF && (VF.backend === 'partition' || VF.listingSource === 'catalog'));
}
function filesAvailClass(a){
  if(a === 'available') return 'fx-avail ready';
  if(a === 'seeding') return 'fx-avail preparing';
  if(a === 'waiting') return 'fx-avail waiting';
  return 'fx-avail';
}
function filesAvailBadge(a){
  if(a === 'available') return '<span class="' + filesAvailClass(a) + '">' + esc(fmt('filesAvailReady')) + '</span>';
  if(a === 'seeding') return '<span class="' + filesAvailClass(a) + '">' + esc(fmt('filesAvailPreparing')) + '</span>';
  if(a === 'waiting') return '<span class="' + filesAvailClass(a) + '" title="' + esc(fmt('filesAvailWaitingHint')) + '">' + esc(fmt('filesAvailWaiting')) + '<span class="hint"> · ' + esc(fmt('filesAvailWaitingHint')) + '</span></span>';
  return '';
}
function filesNormalizeKids(kids){
  return (kids || []).map(ch => {
    const kind = (ch.kind === 'dir' || ch.kind === 'folder') ? 'folder' : 'file';
    const out = Object.assign({}, ch, { kind: kind });
    if(kind === 'folder') delete out.availability;
    return out;
  });
}
async function filesRefreshMachineOnline(){
  if(!VF || !VF.machine || !VF.machine.machineId) return false;
  try {
    const machines = vMachinesNormalise(await api('/api/viewer/machines'));
    const hit = machines.find(x => x.machineId === VF.machine.machineId);
    if(hit){
      VF.machine.online = !!hit.online;
      VF.machine.pollOk = hit.pollOk;
      VF.machine.pollError = hit.pollError;
      return !!hit.online;
    }
  } catch(e) { /* keep prior online flag */ }
  return !!VF.machine.online;
}
/* explorer-sort-lib:start */
// Explorer sorting, shared by the Files door listing, the Access
// Computer Explorer window and the Access Computer desktop icons.
// Windows semantics: folders always stay ahead of files, in both
// directions; Name is case-insensitive and natural, so file2 sorts
// before file10; Type groups by extension, then name.
function naturalCompare(a, b){
  const sa = String(a == null ? '' : a), sb = String(b == null ? '' : b);
  let i = 0, j = 0;
  while(i < sa.length && j < sb.length){
    const ca = sa[i], cb = sb[j];
    const da = ca >= '0' && ca <= '9', db = cb >= '0' && cb <= '9';
    if(da && db){
      let i2 = i, j2 = j;
      while(i2 < sa.length && sa[i2] >= '0' && sa[i2] <= '9') i2++;
      while(j2 < sb.length && sb[j2] >= '0' && sb[j2] <= '9') j2++;
      const na = sa.slice(i, i2).replace(/^0+/, ''), nb = sb.slice(j, j2).replace(/^0+/, '');
      if(na.length !== nb.length) return na.length < nb.length ? -1 : 1;
      if(na !== nb) return na < nb ? -1 : 1;
      i = i2; j = j2;
      continue;
    }
    const la = ca.toLowerCase(), lb = cb.toLowerCase();
    if(la !== lb) return la < lb ? -1 : 1;
    i++; j++;
  }
  if(i < sa.length) return 1;
  if(j < sb.length) return -1;
  return 0;
}
function explorerIsFolder(ch){ return !!ch && (ch.kind === 'folder' || ch.kind === 'dir'); }
function explorerEntryName(ch){
  if(ch && ch.name) return String(ch.name);
  const p = (ch && ch.path) || '';
  return p.split('/').pop() || '';
}
function explorerEntryExt(ch){
  const n = explorerEntryName(ch);
  const dot = n.lastIndexOf('.');
  return (dot > 0 && dot < n.length - 1) ? n.slice(dot + 1).toLowerCase() : '';
}
function explorerEntryTime(ch){
  const t = Date.parse((ch && ch.modTime) || '');
  return isNaN(t) ? 0 : t;
}
function explorerEntrySize(ch){
  if(explorerIsFolder(ch)) return Number(ch && ch.bytes) || 0;
  return Number(ch && ch.size) || 0;
}
function explorerNameCompare(a, b){
  const c = naturalCompare(explorerEntryName(a), explorerEntryName(b));
  if(c !== 0) return c;
  const na = explorerEntryName(a), nb = explorerEntryName(b);
  return na < nb ? -1 : (na > nb ? 1 : 0);
}
function explorerCompareEntries(a, b, col){
  let c = 0;
  if(col === 'date') c = explorerEntryTime(a) - explorerEntryTime(b);
  else if(col === 'size') c = explorerEntrySize(a) - explorerEntrySize(b);
  else if(col === 'type') c = naturalCompare(explorerEntryExt(a), explorerEntryExt(b));
  if(c === 0) c = explorerNameCompare(a, b);
  return c;
}
function explorerSortKids(kids, st){
  const col = (st && st.col) || 'name';
  const dir = (st && st.dir < 0) ? -1 : 1;
  return (kids || []).slice().sort((a, b) => {
    const fa = explorerIsFolder(a) ? 0 : 1, fb = explorerIsFolder(b) ? 0 : 1;
    if(fa !== fb) return fa - fb;
    return dir * explorerCompareEntries(a, b, col);
  });
}
/* explorer-sort-lib:end */
// One sort state per explorer surface, kept for the life of the
// window: the Files door and Access Computer never share a choice.
const FILES_SORT = { col: 'name', dir: 1 };
const PT_SORT = { col: 'name', dir: 1 };
function explorerSortState(){
  return document.body.classList.contains('tool-partition') ? PT_SORT : FILES_SORT;
}
function filesSortBy(col){
  const st = explorerSortState();
  if(st.col === col) st.dir = -st.dir;
  else { st.col = col; st.dir = 1; }
  filesApplySort();
}
function filesApplySort(){
  filesPaintSortHeads(document);
  const tbody = document.getElementById('ffrows');
  if(tbody) sortFilesTbody(tbody);
  const ptbox = document.getElementById('pticons');
  if(ptbox && typeof partitionRenderIcons === 'function') partitionRenderIcons(VP.machine);
}
function filesPaintSortHeads(scope){
  const st = explorerSortState();
  (scope || document).querySelectorAll('.fx-sorthead').forEach(btn => {
    const active = st.col === btn.dataset.sortcol;
    const th = btn.closest('th');
    if(th) th.classList.toggle('sorted', active);
    const span = btn.querySelector('.fx-sortarrow');
    if(span) span.innerHTML = active ? (st.dir > 0 ? '&#9650;' : '&#9660;') : '';
    btn.setAttribute('aria-sort', active ? (st.dir > 0 ? 'ascending' : 'descending') : 'none');
  });
}
function filesSortTh(col, cls, label){
  const st = explorerSortState();
  const active = st.col === col;
  const arrow = active ? (st.dir > 0 ? '&#9650;' : '&#9660;') : '';
  return '<th class="' + cls + (active ? ' sorted' : '') + '"><button type="button" class="fx-sorthead" data-sortcol="' + col + '" aria-sort="' + (active ? (st.dir > 0 ? 'ascending' : 'descending') : 'none') + '">' + esc(label) + '<span class="fx-sortarrow">' + arrow + '</span></button></th>';
}
function sortFilesTbody(tbody){
  if(!tbody) return;
  const st = explorerSortState();
  const kids = (VF && VF.cache && VF.path != null) ? (VF.cache.get(VF.path) || []) : [];
  const byPath = new Map();
  for(const k of kids) if(k && k.path) byPath.set(k.path, k);
  const rows = Array.prototype.slice.call(tbody.querySelectorAll('tr[data-fpath]'));
  const decorated = rows.map((row, idx) => ({ row: row, idx: idx, e: byPath.get(row.dataset.fpath) || filesRowEntry(row) }));
  decorated.sort((x, y) => {
    const fa = explorerIsFolder(x.e) ? 0 : 1, fb = explorerIsFolder(y.e) ? 0 : 1;
    if(fa !== fb) return fa - fb;
    const c = st.dir * explorerCompareEntries(x.e, y.e, st.col);
    return c !== 0 ? c : (x.idx - y.idx);
  });
  for(const d of decorated) tbody.appendChild(d.row);
}
function filesRowEntry(row){
  const nameEl = row.querySelector('.nodename');
  const box = row.querySelector('input[type=checkbox]');
  const modEl = row.querySelector('.col-mod');
  return {
    name: nameEl ? nameEl.textContent : (row.dataset.fpath || ''),
    kind: row.dataset.fkind || 'file',
    modTime: modEl ? modEl.textContent.trim() : '',
    size: box ? (parseInt(box.dataset.fsize, 10) || 0) : 0,
    bytes: box ? (parseInt(box.dataset.fbytes, 10) || 0) : 0,
    path: row.dataset.fpath || ''
  };
}
function filesSortMenuItems(){
  const st = explorerSortState();
  const mark = (on) => on ? '✓ ' : '';
  const items = ['sep', {note: fmt('filesSortBy')}];
  const cols = [['name', fmt('filesColName')], ['date', fmt('filesColModified')], ['size', fmt('filesColSize')], ['type', fmt('filesColType')]];
  for(const pair of cols){
    const col = pair[0];
    items.push({id: 'sort-' + col, label: mark(st.col === col) + pair[1], run: () => { st.col = col; filesApplySort(); }});
  }
  items.push({id: 'sort-asc', label: mark(st.dir > 0) + fmt('filesSortAscending'), run: () => { st.dir = 1; filesApplySort(); }});
  items.push({id: 'sort-desc', label: mark(st.dir < 0) + fmt('filesSortDescending'), run: () => { st.dir = -1; filesApplySort(); }});
  return items;
}
function filesParentPath(p){
  if(p === FX_HOME) return FX_HOME;
  const s = (p || '').replace(/\\/g, '/').replace(/\/+$/, '');
  if(!s) return '';
  const i = s.lastIndexOf('/');
  if(i <= 0) return '';
  if(/^[A-Za-z]:$/.test(s.slice(0, i))) return s.slice(0, i + 1);
  return s.slice(0, i);
}
function filesTypeLabel(ch){
  if(ch.kind === 'folder') return fmt('filesTypeFolder');
  const name = ch.name || '';
  const dot = name.lastIndexOf('.');
  if(dot > 0 && dot < name.length - 1) return name.slice(dot + 1).toUpperCase() + ' ' + fmt('filesTypeFile');
  return fmt('filesTypeFile');
}
function filesIsHome(p){ return (p || '') === FX_HOME; }
function filesDisplayPath(p){
  if(filesIsHome(p)) return fmt('filesHome');
  if(!p) return fmt('filesThisPC');
  return p;
}
function filesUpdateNavChrome(){
  const back = document.getElementById('ffback');
  const fwd = document.getElementById('ffforward');
  if(back) back.disabled = !VF.history.length;
  if(fwd) fwd.disabled = !VF.forward.length;
  const pathEl = document.getElementById('ffpath');
  if(pathEl) pathEl.value = filesDisplayPath(VF.path);
  filesRenderCrumbs();
  filesMarkSidebar();
  const dest = document.getElementById('ffdest');
  if(dest && VF.path && !filesIsHome(VF.path)){
    if(!(dest.dataset.userTyped === '1')) dest.value = VF.path;
  }
  const count = document.getElementById('ffcount');
  if(count){
    const kids = VF.cache.get(VF.path);
    if(filesIsHome(VF.path)) count.textContent = fmt('filesHome');
    else if(kids) count.textContent = kids.length + (kids.length === 1 ? ' item' : ' items');
    else count.textContent = '';
  }
  const sel = document.getElementById('ffselhint');
  if(sel) sel.textContent = VF.checked.size ? (VF.checked.size + ' selected') : '';
}
function filesRenderCrumbs(){
  const box = document.getElementById('ffcrumbs');
  if(!box) return;
  const p = VF.path || '';
  let parts = [];
  if(filesIsHome(p)){
    parts = [{ path: FX_HOME, label: fmt('filesHome') }];
  } else if(!p){
    parts = [{ path: '', label: fmt('filesThisPC') }];
  } else {
    parts = [{ path: '', label: fmt('filesThisPC') }];
    const segs = p.replace(/\\/g, '/').split('/').filter(Boolean);
    let acc = '';
    for(const seg of segs){
      acc = acc ? (acc + '/' + seg) : seg;
      parts.push({ path: acc, label: seg });
    }
  }
  box.innerHTML = parts.map((c, i) => {
    let out = '';
    if(i) out += '<span class="fx-crumb-sep">›</span>';
    out += '<button type="button" class="fx-crumb" data-fxcrumb="' + esc(c.path) + '">' + esc(c.label) + '</button>';
    return out;
  }).join('');
  box.querySelectorAll('[data-fxcrumb]').forEach(btn => {
    btn.onclick = () => navigateFiles(btn.dataset.fxcrumb, { fromCrumb: true });
  });
}
function filesMarkSidebar(){
  const side = document.getElementById('ffsidebar');
  if(!side) return;
  const cur = filesIsHome(VF.path) ? 'home' : (VF.path || '');
  side.querySelectorAll('.fx-navitem').forEach(btn => {
    const key = btn.dataset.fxnav;
    const match = (key === 'home' && filesIsHome(VF.path)) || (key !== 'home' && key === cur);
    btn.classList.toggle('active', !!match);
  });
}
function filesSetAddrEditing(on){
  const addr = document.getElementById('ffaddr');
  if(!addr) return;
  addr.classList.toggle('fx-editing', !!on);
  const pathEl = document.getElementById('ffpath');
  if(on && pathEl){ pathEl.focus(); pathEl.select(); }
}
async function fWait(commandId, timeoutMs, pollMs, onTick){
  if(!commandId) throw new Error(fmt('filesNoCommandId'));
  const end = Date.now() + (timeoutMs || 60000);
  const step = pollMs || 600;
  while(Date.now() < end){
    if(onTick) onTick();
    const r = await api('/api/viewer/result/' + encodeURIComponent(commandId));
    if(r && (r.status === 'done' || r.done === true)) return r.result;
    await new Promise(res => setTimeout(res, step));
  }
  throw new Error(fmt('viewerTimedOut'));
}
async function filesBrowse(prefix, offset, limit){
  // Ruling A (Files door): one listing never mixes live Host rows
  // with catalog rows. Files lists LIVE while the machine is online;
  // offline, Files lists from the catalog only. The online switch
  // re-reads the machine list.
  // Access Computer drinks from the same well: its Explorer lists
  // through the joined listing door (partition_live.go), which
  // serves the machine's live inventory while it is awake and the
  // standing catalog either way, with the three states on the rows.
  const mid = (VF.machine && VF.machine.machineId) || '';
  if(VF && VF.backend === 'partition'){
    const online = await filesRefreshMachineOnline();
    if(online){
      try {
        const q = '/api/partition/live/browse?machineId=' + encodeURIComponent(mid)
          + '&prefix=' + encodeURIComponent(prefix || '')
          + '&offset=' + encodeURIComponent(String(offset || 0))
          + '&limit=' + encodeURIComponent(String(limit || 200));
        const res = await api(q);
        if(res && !res.error){
          VF.listingSource = (res.source === 'live') ? 'live' : 'catalog';
          return { prefix: (res && res.prefix) || (prefix || ''), children: filesNormalizeKids(res && res.children), total: (res && res.total) || 0, source: VF.listingSource };
        }
      } catch(e) { /* the standing listing below still answers */ }
    }
    VF.listingSource = 'catalog';
    const q = '/api/partition/catalog/browse?machineId=' + encodeURIComponent(mid)
      + '&prefix=' + encodeURIComponent(prefix || '')
      + '&offset=' + encodeURIComponent(String(offset || 0))
      + '&limit=' + encodeURIComponent(String(limit || 200));
    const res = await api(q);
    if(res && res.error) throw new Error(res.error);
    return { prefix: (res && res.prefix) || (prefix || ''), children: filesNormalizeKids(res && res.children), total: (res && res.total) || 0, source: 'catalog' };
  }
  const online = await filesRefreshMachineOnline();
  VF.listingSource = online ? 'live' : 'catalog';
  if(VF.listingSource === 'catalog'){
    const q = '/api/partition/catalog/browse?machineId=' + encodeURIComponent(mid)
      + '&prefix=' + encodeURIComponent(prefix || '')
      + '&offset=' + encodeURIComponent(String(offset || 0))
      + '&limit=' + encodeURIComponent(String(limit || 200));
    const res = await api(q);
    if(res && res.error) throw new Error(res.error);
    return { prefix: (res && res.prefix) || (prefix || ''), children: filesNormalizeKids(res && res.children), total: (res && res.total) || 0, source: 'catalog' };
  }
  const id = await vQueue('files-browse', {prefix: prefix || '', offset: offset || 0, limit: limit || 200}, VF.machine);
  const res = await fWait(id, 30000, 100);
  if(res && res.error) throw new Error(res.error);
  return { prefix: (res && res.prefix) || (prefix || ''), children: filesNormalizeKids(res && res.children), total: (res && res.total) || 0, source: 'live' };
}
async function openFilesPanel(m){
  VF.machine = m; VF.backend = null; VF.checked = new Map(); VF.cache = new Map(); VF.pages = new Map(); VF.pending = null; VF.path = ''; VF.history = []; VF.forward = []; VF.focusPath = '';
  VF.listingSource = (m && m.online) ? 'live' : 'catalog';
  clearDiagnose('vdiagnose');
  const title = document.getElementById('vfilestitle');
  if(title) title.textContent = fmt('filesTitle') + ': ' + (m.name || m.machineId);
  const conf = document.getElementById('ffconfirm'); if(conf) conf.innerHTML = '';
  const up = document.getElementById('ffupstatus'); if(up) up.textContent = '';
  fSetStatus('');
  wireFilesChrome();
  filesLoadSmartKeep(m);
  await navigateFiles(FX_HOME, { replace: true });
}
function wireFilesChrome(){
  const side = document.getElementById('ffsidebar');
  if(side && !side.dataset.wired){
    side.dataset.wired = '1';
    side.querySelectorAll('.fx-navitem').forEach(btn => {
      btn.onclick = () => {
        const key = btn.dataset.fxnav;
        if(key === 'home') navigateFiles(FX_HOME);
        else navigateFiles(key || '');
      };
    });
  }
  const addr = document.getElementById('ffaddr');
  if(addr && !addr.dataset.wired){
    addr.dataset.wired = '1';
    addr.addEventListener('click', (ev) => {
      if(ev.target && ev.target.id === 'ffpath') return;
      if(ev.target && ev.target.classList && ev.target.classList.contains('fx-crumb')) return;
      filesSetAddrEditing(true);
    });
  }
  const pathEl = document.getElementById('ffpath');
  if(pathEl && !pathEl.dataset.wired){
    pathEl.dataset.wired = '1';
    pathEl.onkeydown = (ev) => {
      if(ev.key === 'Enter'){
        ev.preventDefault();
        filesGoAddress();
      } else if(ev.key === 'Escape'){
        ev.preventDefault();
        filesSetAddrEditing(false);
        filesUpdateNavChrome();
      }
    };
    pathEl.onblur = () => { setTimeout(() => filesSetAddrEditing(false), 120); };
  }
  const dest = document.getElementById('ffdest');
  if(dest && !dest.dataset.wired){
    dest.dataset.wired = '1';
    dest.addEventListener('input', () => { dest.dataset.userTyped = '1'; });
  }
  const app = document.getElementById('fxapp');
  if(app && !app.dataset.wiredKeys){
    app.dataset.wiredKeys = '1';
    app.addEventListener('keydown', (ev) => {
      const tag = (ev.target && ev.target.tagName) || '';
      if(tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return;
      if(ev.key === 'Backspace'){
        ev.preventDefault();
        filesGoUp();
      } else if(ev.key === 'Enter'){
        ev.preventDefault();
        filesOpenFocused();
      } else if(ev.key === 'F5'){
        ev.preventDefault();
        navigateFiles(VF.path || '', { refresh: true });
      }
    });
  }
}
function filesGoAddress(){
  let raw = (document.getElementById('ffpath').value || '').trim();
  filesSetAddrEditing(false);
  if(!raw || raw === fmt('filesThisPC') || /^this pc$/i.test(raw)){ navigateFiles(''); return; }
  if(raw === fmt('filesHome') || /^home$/i.test(raw)){ navigateFiles(FX_HOME); return; }
  if(raw.startsWith('This PC\\') || raw.startsWith('This PC/')) raw = raw.slice(8);
  if(raw.startsWith('This PC › ')) raw = raw.slice(10);
  navigateFiles(raw.replace(/\\/g, '/'));
}
async function navigateFiles(prefix, opts){
  opts = opts || {};
  const body = document.getElementById('ffilesbody');
  if(!body) return;
  const prev = (typeof VF.path === 'string') ? VF.path : '';
  let next = (typeof prefix === 'string') ? prefix : '';
  if(next === fmt('filesThisPC')) next = '';
  if(next === fmt('filesHome')) next = FX_HOME;
  const same = next === prev;
  if(!opts.replace && !opts.refresh && !opts.fromBack && !opts.fromForward && !same){
    VF.history.push(prev);
    VF.forward = [];
  }
  if(opts.refresh){ /* keep history */ }
  VF.path = next;
  VF.checked = new Map();
  VF.focusPath = '';
  filesUpdateNavChrome();
  if(filesIsHome(next)){
    renderFilesHome(body);
    fSetStatus('');
    return;
  }
  body.innerHTML = '<p class="muted" style="padding:14px">' + esc(fmt('filesBrowsing')) + '</p>';
  fSetStatus(fmt('filesBrowsing'));
  clearDiagnose('vdiagnose');
  try {
    await renderFilesLevel(VF.path, body);
    fSetStatus('');
    filesUpdateNavChrome();
  } catch(e) {
    const msg = viewerConnText(e);
    body.innerHTML = '<div class="err" style="margin:12px">' + esc(fmt('errorPrefix') + msg) + '</div>';
    fSetStatus(fmt('errorPrefix') + msg);
    showDiagnose('vdiagnose', diagnoseFromError(msg, 'files'));
  }
}
function renderFilesHome(container){
  let h = '<div class="fx-home">';
  h += '<h3>' + esc(fmt('filesQuickAccess')) + '</h3>';
  h += '<div class="fx-qa">';
  for(const pin of FX_PINS){
    h += '<button type="button" class="fx-qatile" data-fxpin="' + esc(pin.path) + '">'
      + icon('folder') + '<b>' + esc(fmt(pin.labelKey)) + '</b>'
      + '<span>' + esc(pin.path) + '</span></button>';
  }
  h += '</div>';
  h += '<h3>' + esc(fmt('filesThisPC')) + '</h3>';
  h += '<div class="fx-qa">';
  h += '<button type="button" class="fx-qatile" data-fxpin="">' + icon('machine') + '<b>' + esc(fmt('filesThisPC')) + '</b><span>' + esc(fmt('filesThisPCHint')) + '</span></button>';
  h += '<button type="button" class="fx-qatile" data-fxpin="files">' + icon('folder') + '<b>files</b><span>files/</span></button>';
  h += '</div></div>';
  container.innerHTML = h;
  container.querySelectorAll('[data-fxpin]').forEach(btn => {
    btn.onclick = () => navigateFiles(btn.dataset.fxpin || '');
  });
  VF.cache.set(FX_HOME, []);
  filesUpdateNavChrome();
}
function filesGoBack(){
  if(!VF.history.length){ fSetStatus(fmt('filesThisPC')); return; }
  const prev = VF.history.pop();
  VF.forward.push(VF.path || '');
  navigateFiles(prev || '', { fromBack: true });
}
function filesGoForward(){
  if(!VF.forward.length) return;
  const next = VF.forward.pop();
  VF.history.push(VF.path || '');
  navigateFiles(next || '', { fromForward: true });
}
function filesGoUp(){
  if(filesIsHome(VF.path)) return;
  const parent = filesParentPath(VF.path || '');
  if(parent === (VF.path || '')){ navigateFiles(''); return; }
  navigateFiles(parent);
}
function filesOpenFocused(){
  if(!VF.focusPath) return;
  const kids = VF.cache.get(VF.path) || [];
  const hit = kids.find(c => c.path === VF.focusPath);
  if(hit && hit.kind === 'folder') navigateFiles(hit.path);
  else if(hit){
    let box = null;
    document.querySelectorAll('input.ffilebox, input.ffolderbox').forEach(inp => { if(inp.dataset.fpath === hit.path) box = inp; });
    if(box){ box.checked = true; box.dispatchEvent(new Event('change')); }
  }
}
async function renderFilesLevel(prefix, container){
  const res = await filesBrowse(prefix, 0, 200);
  const kids = res.children || [];
  VF.cache.set(prefix, kids.slice());
  VF.pages.set(prefix, {offset: kids.length, total: res.total || kids.length});
  const showAvail = filesUsesAvailability();
  let h = '';
  if(showAvail && VF.backend !== 'partition' && VF.listingSource === 'catalog'){
    h += '<p class="fx-offline-banner" id="fxoffline">' + esc(fmt('filesOfflineBanner')) + '</p>';
  }
  h += '<table class="explorer-table" tabindex="0"><thead><tr>';
  h += '<th class="col-check"></th>';
  h += filesSortTh('name', 'col-name', fmt('filesColName'));
  if(showAvail) h += '<th class="col-avail">' + esc(fmt('filesColStatus')) + '</th>';
  h += filesSortTh('date', 'col-mod', fmt('filesColModified'));
  h += filesSortTh('type', 'col-type', fmt('filesColType'));
  h += filesSortTh('size', 'col-size', fmt('filesColSize'));
  h += '</tr></thead><tbody id="ffrows"></tbody></table>';
  h += '<div id="ffmorehost"></div>';
  if(!kids.length && VF.listingSource === 'catalog' && (prefix || '') === ''){
    // No catalog yet for this machine: plain empty state inviting one
    // Partition open. Opening the Partition is what births a catalog.
    // No server change: the catalog listing is already empty here.
    h = '<div class="empty">' + icon('box') + '<p>' + esc(fmt('filesCatalogEmpty')) + '</p></div>'
      + '<button type="button" class="btn-sm" id="fxcatalogopen">' + esc(fmt('filesCatalogEmptyOpen')) + '</button>' + h;
  } else if(!kids.length) h = '<p class="muted" style="padding:14px">' + esc(fmt('filesEmpty')) + '</p>' + h;
  container.innerHTML = h;
  const catalogOpen = container.querySelector('#fxcatalogopen');
  if(catalogOpen) catalogOpen.onclick = () => { if(VF.machine) openToolWindow('partition', VF.machine.machineId); };
  container.querySelectorAll('.fx-sorthead').forEach(btn => {
    btn.onclick = () => filesSortBy(btn.dataset.sortcol);
  });
  const tbody = container.querySelector('#ffrows');
  appendFilesRows(tbody, kids);
  appendFilesMore(prefix, container.querySelector('#ffmorehost') || container);
  if(VF.backend !== 'partition' && VF.machine) filesLoadSmartKeep(VF.machine);
}
function appendFilesRows(tbody, kids){
  if(!tbody) return;
  const showAvail = filesUsesAvailability();
  let h = '';
  for(const ch of kids){
    const isFolder = ch.kind === 'folder';
    const path = ch.path || '';
    const mod = ch.modTime || '';
    const type = filesTypeLabel(ch);
    const size = isFolder ? '' : fmtBytes(ch.size || 0);
    const cls = isFolder ? 'folderrow' : 'filerow';
    const checkCls = isFolder ? 'ffolderbox' : 'ffilebox';
    const avail = (!isFolder && ch.availability) ? String(ch.availability) : '';
    const sizeAttr = isFolder ? (' data-fbytes="' + (ch.bytes || 0) + '"') : (' data-fsize="' + (ch.size || 0) + '"');
    const moveAttr = (!isFolder && ch.moveId) ? (' data-fmove="' + esc(ch.moveId) + '"') : '';
    const availAttr = avail ? (' data-favail="' + esc(avail) + '"') : '';
    h += '<tr class="' + cls + '" data-fpath="' + esc(path) + '" data-fkind="' + (isFolder ? 'folder' : 'file') + '"' + availAttr + moveAttr + ' tabindex="-1">';
    h += '<td class="col-check"><input type="checkbox" class="' + checkCls + '" data-fpath="' + esc(path) + '"' + sizeAttr + '></td>';
    h += '<td class="col-name"><div class="namecell" data-fopen="' + esc(path) + '" data-fkind="' + (isFolder ? 'folder' : 'file') + '"' + availAttr + moveAttr + '>'
      + (isFolder ? icon('folder') : icon('file'))
      + '<span class="nodename">' + esc(ch.name) + '</span></div></td>';
    if(showAvail) h += '<td class="col-avail">' + (isFolder ? '' : filesAvailBadge(avail)) + '</td>';
    h += '<td class="col-mod">' + esc(String(mod)) + '</td>';
    h += '<td class="col-type">' + esc(type) + '</td>';
    h += '<td class="col-size num">' + esc(size) + '</td>';
    h += '</tr>';
  }
  tbody.insertAdjacentHTML('beforeend', h);
  sortFilesTbody(tbody);
  wireFilesRows(tbody.closest('#ffilesbody') || tbody.parentElement);
}
function appendFilesMore(prefix, container){
  if(!container) return;
  const old = container.querySelector('.fmorerow');
  if(old) old.remove();
  const pg = VF.pages.get(prefix);
  if(pg && pg.offset < pg.total){
    container.insertAdjacentHTML('beforeend',
      '<div class="itemrow morerow fmorerow"><span class="muted">' + esc(fmt('showingOf', {shown: pg.offset, total: pg.total})) + '</span>'
      + '<button class="ghost btn-sm fmorebtn" data-fmore="' + esc(prefix) + '">' + esc(fmt('showMore')) + '</button></div>');
    wireFilesRows(document.getElementById('ffilesbody'));
  }
}
function closeFilesContextMenu(){
  const m = document.getElementById('fxctx');
  if(m) m.remove();
}
function showFilesContextMenu(ev, items){
  closeFilesContextMenu();
  const menu = document.createElement('div');
  menu.id = 'fxctx';
  menu.className = 'fx-ctx';
  menu.setAttribute('role', 'menu');
  let html = '';
  for(const it of items){
    if(it === 'sep'){ html += '<div class="fx-ctx-sep"></div>'; continue; }
    if(it.note){ html += '<div class="fx-ctx-note">' + esc(it.note) + '</div>'; continue; }
    html += '<button type="button" data-fxact="' + esc(it.id) + '"' + (it.disabled ? ' disabled' : '') + '>' + esc(it.label) + '</button>';
  }
  menu.innerHTML = html;
  document.body.appendChild(menu);
  const pad = 8;
  let x = ev.clientX, y = ev.clientY;
  const rect = menu.getBoundingClientRect();
  if(x + rect.width > window.innerWidth - pad) x = Math.max(pad, window.innerWidth - rect.width - pad);
  if(y + rect.height > window.innerHeight - pad) y = Math.max(pad, window.innerHeight - rect.height - pad);
  menu.style.left = x + 'px';
  menu.style.top = y + 'px';
  menu.querySelectorAll('button[data-fxact]').forEach(btn => {
    btn.onclick = () => {
      const id = btn.dataset.fxact;
      closeFilesContextMenu();
      const hit = items.find(x => x && x.id === id);
      if(hit && hit.run) hit.run();
    };
  });
}
function filesCopyPathToClipboard(path){
  const text = String(path || '');
  if(!text) return;
  if(navigator.clipboard && navigator.clipboard.writeText){
    navigator.clipboard.writeText(text).then(() => fSetStatus(fmt('filesPathCopied'))).catch(() => {
      window.prompt(fmt('filesCopyPath'), text);
    });
  } else {
    window.prompt(fmt('filesCopyPath'), text);
  }
}
function filesShowProperties(row){
  if(!row) return;
  const path = row.dataset.fpath || '';
  const kind = row.dataset.fkind || 'file';
  const sizeCell = row.querySelector('.col-size');
  const modCell = row.querySelector('.col-mod');
  const typeCell = row.querySelector('.col-type');
  const size = sizeCell ? sizeCell.textContent.trim() : '';
  const mod = modCell ? modCell.textContent.trim() : '';
  const type = typeCell ? typeCell.textContent.trim() : (kind === 'folder' ? fmt('filesTypeFolder') : fmt('filesTypeFile'));
  alert(fmt('filesProperties') + '\n\n'
    + fmt('filesColName') + ': ' + (row.querySelector('.nodename') ? row.querySelector('.nodename').textContent : path) + '\n'
    + fmt('filesColType') + ': ' + type + '\n'
    + (kind === 'folder' ? '' : (fmt('filesColSize') + ': ' + (size || '0') + '\n'))
    + (mod ? (fmt('filesColModified') + ': ' + mod + '\n') : '')
    + 'Path: ' + path);
}
function filesItemContextMenu(ev, row){
  const path = row.dataset.fpath || '';
  const kind = row.dataset.fkind || 'file';
  if(!path) return;
  VF.focusPath = path;
  row.classList.add('selected');
  const items = [];
  items.push({id: 'open', label: fmt('filesCtxOpen'), run: () => {
    if(filesUsesAvailability()){
      filesOpenNamed(path, kind, row.dataset.favail || '', row.dataset.fmove || '');
      return;
    }
    if(kind === 'folder') navigateFiles(path);
    else {
      const box = row.querySelector('input[type=checkbox]');
      if(box){ box.checked = true; box.dispatchEvent(new Event('change')); }
    }
  }});
  if(VF.backend !== 'partition'){
    items.push({id: 'copyfrom', label: fmt('filesCopyFrom'), run: () => {
      const box = row.querySelector('input[type=checkbox]');
      if(box && !box.checked){ box.checked = true; box.dispatchEvent(new Event('change')); }
      prepareFilesConfirm();
    }});
  }
  items.push({id: 'copypath', label: fmt('filesCopyPath'), run: () => filesCopyPathToClipboard(path)});
  items.push({id: 'props', label: fmt('filesProperties'), run: () => filesShowProperties(row)});
  for(const sit of filesSortMenuItems()) items.push(sit);
  if(VF.backend === 'partition' && VP && VP.machine){
    items.push('sep');
    items.push({id: 'ptdel', label: fmt('partitionDelete'), run: () => {
      if(!confirm(fmt('partitionConfirmDelete'))) return;
      partitionMutate(VP.machine, { op: 'delete', path: path, confirmed: true }).then(() => navigateFiles(VF.path || '', { refresh: true }));
    }});
    items.push({id: 'ptren', label: fmt('partitionRename'), run: () => {
      const base = path.split('/').pop();
      const nn = prompt(fmt('partitionRenamePrompt'), base);
      if(!nn) return;
      if(!confirm(fmt('partitionConfirmRename'))) return;
      partitionMutate(VP.machine, { op: 'rename', path: path, newName: nn, confirmed: true }).then(() => navigateFiles(VF.path || '', { refresh: true }));
    }});
  } else {
    items.push('sep');
    items.push({note: fmt('filesMutateHostNote')});
  }
  showFilesContextMenu(ev, items);
}
function filesEmptyContextMenu(ev){
  const items = [];
  items.push({id: 'refresh', label: fmt('filesRefresh'), run: () => navigateFiles(VF.path || '', { refresh: true })});
  for(const sit of filesSortMenuItems()) items.push(sit);
  if(VF.backend !== 'partition'){
    const inp = document.getElementById('ffile');
    const hasFile = inp && inp.files && inp.files.length;
    items.push({id: 'copyto', label: fmt('filesCopyTo'), disabled: !hasFile, run: () => {
      if(hasFile) uploadFileToMachine();
      else fSetStatus(fmt('filesChooseFirst'));
    }});
  }
  showFilesContextMenu(ev, items);
}
async function filesOpenNamed(path, kind, avail, moveId){
  if(!path) return;
  if(kind === 'folder'){ navigateFiles(path); return; }
  if(!filesUsesAvailability()){
    // Live Host Files: selection only (Copy from machine confirms).
    return;
  }
  const a = avail || 'waiting';
  const m = (VF.backend === 'partition' && VP && VP.machine) ? VP.machine : VF.machine;
  if(a === 'available'){
    if(m) await partitionOpenDocument(m, path, moveId || '');
    return;
  }
  // Not here yet (waiting or still preparing): opening it puts this
  // one file first, with its own progress dialog, in both the Files
  // door and Access Computer (they share this open path).
  if(m) await partitionExpressOpenDocument(m, path, filesCachedSize(path));
}
function wireFilesRows(container){
  if(!container) return;
  container.querySelectorAll('tr[data-fpath]').forEach(row => {
    if(row.dataset.wiredRow) return;
    row.dataset.wiredRow = '1';
    row.onclick = (ev) => {
      if(ev.target && ev.target.tagName === 'INPUT') return;
      VF.focusPath = row.dataset.fpath || '';
      container.querySelectorAll('tr.selected').forEach(r => {
        if(r !== row && !r.querySelector('input:checked')) r.classList.remove('selected');
      });
      row.classList.add('selected');
      filesUpdateNavChrome();
    };
    row.oncontextmenu = (ev) => {
      ev.preventDefault();
      ev.stopPropagation();
      filesItemContextMenu(ev, row);
    };
  });
  container.querySelectorAll('.namecell[data-fopen]').forEach(cell => {
    if(cell.dataset.wired) return;
    cell.dataset.wired = '1';
    cell.ondblclick = (ev) => {
      ev.preventDefault();
      const kind = cell.dataset.fkind || 'file';
      const path = cell.dataset.fopen || '';
      const avail = cell.dataset.favail || '';
      const moveId = cell.dataset.fmove || '';
      if(filesUsesAvailability()){
        filesOpenNamed(path, kind, avail, moveId);
        return;
      }
      if(kind === 'folder') navigateFiles(path);
      else {
        const box = cell.closest('tr') && cell.closest('tr').querySelector('input[type=checkbox]');
        if(box){ box.checked = true; box.dispatchEvent(new Event('change')); }
      }
    };
  });
  container.querySelectorAll('.fx-avail.waiting').forEach(badge => {
    if(badge.dataset.wired) return;
    badge.dataset.wired = '1';
    badge.onclick = (ev) => {
      ev.preventDefault();
      ev.stopPropagation();
      const row = badge.closest('tr');
      if(!row) return;
      filesOpenNamed(row.dataset.fpath || '', row.dataset.fkind || 'file', row.dataset.favail || 'waiting', row.dataset.fmove || '');
    };
  });
  container.querySelectorAll('.ffilebox').forEach(c => {
    if(c.dataset.wired) return;
    c.dataset.wired = '1';
    c.onchange = () => {
      const row = c.closest('tr');
      if(c.checked){ VF.checked.set(c.dataset.fpath, {path: c.dataset.fpath, size: parseInt(c.dataset.fsize, 10) || 0, kind: 'file'}); if(row) row.classList.add('selected'); }
      else { VF.checked.delete(c.dataset.fpath); if(row) row.classList.remove('selected'); }
      filesUpdateNavChrome();
    };
  });
  container.querySelectorAll('.ffolderbox').forEach(c => {
    if(c.dataset.wired) return;
    c.dataset.wired = '1';
    c.onchange = () => {
      const row = c.closest('tr');
      if(c.checked){ VF.checked.set(c.dataset.fpath, {path: c.dataset.fpath, size: parseInt(c.dataset.fbytes, 10) || 0, kind: 'folder'}); if(row) row.classList.add('selected'); }
      else { VF.checked.delete(c.dataset.fpath); if(row) row.classList.remove('selected'); }
      filesUpdateNavChrome();
    };
  });
  container.querySelectorAll('.fmorebtn').forEach(b => {
    if(b.dataset.wired) return;
    b.dataset.wired = '1';
    b.onclick = async () => {
      const prefix = b.dataset.fmore;
      const pg = VF.pages.get(prefix);
      if(!pg) return;
      const tbody = document.getElementById('ffrows');
      try {
        const res = await filesBrowse(prefix, pg.offset, 200);
        const kids = res.children || [];
        VF.cache.set(prefix, (VF.cache.get(prefix) || []).concat(kids));
        pg.offset += kids.length; pg.total = res.total || pg.total;
        b.closest('.fmorerow').remove();
        appendFilesRows(tbody, kids);
        appendFilesMore(prefix, document.getElementById('ffmorehost') || document.getElementById('ffilesbody'));
        filesUpdateNavChrome();
      } catch(e) {
        const msg = viewerConnText(e);
        fSetStatus(fmt('errorPrefix') + msg);
        showDiagnose('vdiagnose', diagnoseFromError(msg, 'files'));
      }
    };
  });
  const body = document.getElementById('ffilesbody');
  if(body && !body.dataset.wiredCtx){
    body.dataset.wiredCtx = '1';
    body.addEventListener('contextmenu', (ev) => {
      if(ev.target && ev.target.closest && ev.target.closest('tr[data-fpath]')) return;
      ev.preventDefault();
      filesEmptyContextMenu(ev);
    });
    document.addEventListener('click', () => closeFilesContextMenu());
    document.addEventListener('keydown', (ev) => { if(ev.key === 'Escape') closeFilesContextMenu(); });
  }
}
async function fileSizeOf(path){
  const norm = (path || '').replace(/\\/g, '/');
  const parent = filesParentPath(norm);
  let kids = VF.cache.get(parent);
  if(!kids){
    const res = await filesBrowse(parent, 0, 1000);
    kids = res.children || [];
    VF.cache.set(parent, kids);
  }
  const hit = kids.find(c => c.path === path || c.path === norm);
  return hit ? (hit.size || 0) : 0;
}
async function prepareFilesConfirm(){
  if(!VF.machine || !VF.checked.size){ fSetStatus(fmt('filesNoneSelected')); return; }
  fSetStatus(fmt('loading'));
  clearDiagnose('vdiagnose');
  try {
    const found = [];
    for(const e of VF.checked.values()){
      if(e.kind === 'file'){ found.push({path: e.path, size: e.size}); continue; }
      const id = await vQueue('paths', {prefix: e.path}, VF.machine);
      const res = await fWait(id, 30000, 100);
      if(res && res.error) throw new Error(res.error);
      for(const pth of (res.paths || [])) found.push({path: pth, size: await fileSizeOf(pth)});
    }
    const seen = new Map();
    for(const f of found) seen.set(f.path, f);
    const list = [...seen.values()];
    const total = list.reduce((s, f) => s + (f.size || 0), 0);
    VF.pending = list;
    let h = '<div class="warn"><b>' + esc(fmt('filesConfirmFetch')) + '</b><ul class="entries">'
      + list.map(f => '<li>' + esc(f.path) + ' <span class="muted num">' + fmtBytes(f.size) + '</span></li>').join('') + '</ul>'
      + '<p>' + list.length + ' files, ' + fmtBytes(total) + '</p>'
      + '<div class="progbtns"><button id="ffconfirmbtn">' + esc(fmt('filesCopyFrom')) + '</button>'
      + '<button class="ghost" id="ffcancelbtn">' + esc(fmt('cancel')) + '</button></div></div>';
    document.getElementById('ffconfirm').innerHTML = h;
    document.getElementById('ffconfirmbtn').onclick = () => confirmFilesFetch();
    document.getElementById('ffcancelbtn').onclick = () => { document.getElementById('ffconfirm').innerHTML = ''; VF.pending = null; };
    fSetStatus('');
  } catch(e) {
    const msg = viewerConnText(e);
    fSetStatus(fmt('errorPrefix') + msg);
    showDiagnose('vdiagnose', diagnoseFromError(msg, 'files'));
  }
}
async function confirmFilesFetch(){
  const list = VF.pending;
  if(!list || !list.length) return;
  const dirEl = document.getElementById('ffdir');
  const dir = (dirEl.value || '').trim() || (state.filesDownloadDir || './relayn-downloads');
  document.getElementById('ffconfirm').innerHTML = '';
  fSetStatus(fmt('filesTransferStarting'));
  clearDiagnose('vdiagnose');
  try {
    const id = await vQueue('files-fetch', {moveName: 'Files from ' + (VF.machine.name || VF.machine.machineId), paths: list.map(f => f.path)}, VF.machine);
    const res = await fWait(id, 180000, 200, () => { fSetStatus(fmt('filesTransferProgress')); });
    if(res && res.error) throw new Error(res.error);
    if(!res || !res.moveId) throw new Error(fmt('filesFetchNoMove'));
    await api('/api/files/download', {moveId: res.moveId, dir: dir});
    const dlEnd = Date.now() + 600000;
    for(;;){
      if(Date.now() >= dlEnd) throw new Error(fmt('filesDownloadTimedOut'));
      const st = await api('/api/files/download/status?moveId=' + encodeURIComponent(res.moveId));
      if(st.state === 'done'){
        const okCount = (st.transfers || []).filter(x => x.outcome === 'written').length;
        const total = st.filesTotal || okCount;
        fSetStatus(fmt('filesDownloadFinished', {ok: okCount, total: total, dir: dir}));
        break;
      }
      if(st.state === 'failed') throw new Error(st.error || fmt('filesDownloadFailed'));
      const done = (st.transfers || []).length;
      fSetStatus(fmt('filesDownloadProgress', {done: done, total: st.filesTotal || done}));
      await new Promise(r => setTimeout(r, 700));
    }
  } catch(e) {
    const msg = viewerConnText(e);
    fSetStatus(fmt('errorPrefix') + msg);
    showDiagnose('vdiagnose', diagnoseFromError(msg, 'files'));
  }
}
async function uploadFileToMachine(){
  const st = document.getElementById('ffupstatus');
  const inp = document.getElementById('ffile');
  const dest = (document.getElementById('ffdest').value || '').trim();
  clearDiagnose('vdiagnose');
  if(!VF.machine){ st.textContent = fmt('viewerMachinesEmpty'); showDiagnose('vdiagnose', {failed: 'No machine', means: 'Files has no machine selected.', next: 'Open Files from the Machines list.', raw: ''}); return; }
  if(!inp.files || !inp.files.length){ st.textContent = fmt('filesChooseFirst'); showDiagnose('vdiagnose', {failed: 'No file chosen', means: 'Upload needs a file from this computer.', next: 'Use Choose file, then Copy to machine.', raw: ''}); return; }
  if(!dest){ st.textContent = fmt('filesDestFolder'); showDiagnose('vdiagnose', {failed: 'No destination folder', means: 'Upload needs a folder path on the machine.', next: 'Type a destination folder, then Copy to machine.', raw: ''}); return; }
  const file = inp.files[0];
  st.textContent = fmt('filesUploadStarting', {name: file.name, size: fmtBytes(file.size)});
  try {
    const fd = new FormData();
    fd.append('file', file);
    fd.append('machineId', VF.machine.machineId);
    fd.append('destDir', dest);
    const r = await fetch('/api/files/upload', {method: 'POST', body: fd});
    const j = await r.json();
    if(!r.ok) throw new Error(j.error || r.status);
    if(!j.commandId) throw new Error(fmt('filesNoCommandId'));
    st.textContent = fmt('filesUploadWaiting', {name: file.name});
    const res = await fWait(j.commandId, 120000, 200, () => {
      st.textContent = fmt('filesUploadWaiting', {name: file.name});
    });
    if(res && res.error) throw new Error(res.error);
    const outs = ((res && res.transfers) || []).map(x => x.path + ': ' + x.outcome).join(', ');
    st.textContent = fmt('filesUploadFinished', {detail: outs || ((res && res.status) || 'done')});
  } catch(e) {
    const msg = viewerConnText(e);
    st.textContent = fmt('errorPrefix') + msg;
    showDiagnose('vdiagnose', diagnoseFromError(msg, 'files'));
  }
}

/* ---------- THE PARTITION door ---------- */
let VP = { machine: null, backend: 'partition', wallpaperUrl: '', icons: [], iconSeen: null, layout: null, pins: { taskbar: [], start: [] }, apps: [], appByPath: {}, gaps: [], status: null, explorerOpen: false, pull: null };
function pSetStatus(text, isErr){
  const el = document.getElementById('ptstatus');
  if(!el) return;
  el.textContent = text || '';
  el.classList.toggle('err', !!isErr);
}
function renderPartitionShell(m){
  document.body.classList.add('tool-mode', 'tool-partition');
  let h = '<div class="pt-app">';
  h += '<div class="pt-adminhint" id="ptadminhint">' + esc(fmt('partitionPlayingHint')) + '</div>';
  h += '<div class="pt-desk" id="ptdesk">';
  h += '<div class="pt-empty" id="ptempty" hidden></div>';
  h += '<div class="pt-icons" id="pticons"><p class="muted" style="color:#fff;padding:8px">' + esc(fmt('partitionWaiting')) + '</p></div>';
  h += '<div class="pt-start" id="ptstart"><h3>' + esc(fmt('partitionStart')) + '</h3><div id="ptstartlist"></div><h3>' + esc(fmt('partitionSmartKeepTitle')) + '</h3><div id="ptworthlist"></div><h3>Apps</h3><div id="ptappslist"></div></div>';
  h += '<div class="pt-wm" id="ptwm"><div class="pt-wm-head"><h2 id="ptwmtitle">' + esc(fmt('partitionExplorer')) + '</h2>';
  h += '<button class="ghost btn-sm" id="ptwmclose">Close</button></div>';
  h += '<div class="pt-wm-body" id="ptwmbody"></div></div>';
  h += '</div>';
  h += '<div class="pt-taskbar">';
  h += '<button id="ptstartbtn" title="' + esc(fmt('partitionStart')) + '">' + esc(fmt('partitionStart')) + '</button>';
  h += '<button id="ptexplorer">' + esc(fmt('partitionExplorer')) + '</button>';
  h += '<button id="ptrebuild">' + esc(fmt('partitionRebuild')) + '</button>';
  h += '<button id="ptchecknow">' + esc(fmt('backupCheckNow')) + '</button>';
  h += '<button id="ptchrome">' + esc(fmt('partitionChrome')) + '</button>';
  h += '<button id="ptsession">' + esc(fmt('partitionSessionPaste')) + '</button>';
  h += '<label class="pt-arm" title="' + esc(fmt('partitionSessionArmHint')) + '"><input type="checkbox" id="ptarm"> ' + esc(fmt('partitionSessionArm')) + '</label>';
  h += '<span class="grow"></span>';
  h += '<button class="ghost" id="pthub" title="Back to Machines">Machines</button>';
  h += '</div>';
  h += '<div class="pt-session" id="ptsessionpanel" hidden>';
  h += '<p class="muted">' + esc(fmt('partitionSessionArmHint')) + '</p>';
  h += '<p class="muted" id="ptarmstate">' + esc(fmt('partitionSessionArmOff')) + '</p>';
  h += '<h3>' + esc(fmt('partitionSessionRoad')) + '</h3>';
  h += '<label class="pt-arm" title="' + esc(fmt('partitionSessionRoadExtHint')) + '"><input type="radio" name="ptroad" id="ptroadext"> ' + esc(fmt('partitionSessionRoadExt')) + '</label>';
  h += '<p class="muted">' + esc(fmt('partitionSessionRoadExtHint')) + '</p>';
  h += '<label class="pt-arm" title="' + esc(fmt('partitionSessionRoadHostHint')) + '"><input type="radio" name="ptroad" id="ptroadhost"> ' + esc(fmt('partitionSessionRoadHost')) + '</label>';
  h += '<p class="muted">' + esc(fmt('partitionSessionRoadHostHint')) + '</p>';
  h += '<h3>' + esc(fmt('partitionSessionPaste')) + '</h3>';
  h += '<p class="muted">' + esc(fmt('partitionSessionPasteHint')) + '</p>';
  h += '<textarea id="ptsessionenv" rows="5" placeholder="{ \"v\": 2, \"server\": \"...\", \"id\": \"...\", \"key\": \"...\" }" style="width:100%;font:12px/1.4 ui-monospace,monospace"></textarea>';
  h += '<div class="progbtns" style="margin-top:8px">';
  h += '<button id="ptsessionconfirm">' + esc(fmt('partitionSessionConfirm')) + '</button>';
  h += '<button class="ghost" id="ptsessioncancel">Close</button>';
  h += '</div></div>';
  h += '<div class="pt-status" id="ptstatus"></div>';
  h += '<div id="vdiagnose" hidden></div>';
  h += '</div>';
  document.getElementById('root').innerHTML = h;
}
function wirePartitionChrome(m){
  document.getElementById('pthub').onclick = () => {
    if(window.opener && !window.opener.closed){ try { window.close(); } catch(e) {} }
    else { location.href = location.pathname; }
  };
  document.getElementById('ptstartbtn').onclick = () => {
    document.getElementById('ptstart').classList.toggle('open');
  };
  document.getElementById('ptexplorer').onclick = () => openPartitionExplorer(m);
  document.getElementById('ptrebuild').onclick = () => partitionRebuild(m);
  wirePartitionCheckNow(m);
  document.getElementById('ptchrome').onclick = () => partitionLaunchChrome(m);
  document.getElementById('ptsession').onclick = () => {
    const pan = document.getElementById('ptsessionpanel');
    if(pan) pan.hidden = !pan.hidden;
  };
  document.getElementById('ptsessioncancel').onclick = () => {
    const pan = document.getElementById('ptsessionpanel');
    if(pan) pan.hidden = true;
  };
  document.getElementById('ptsessionconfirm').onclick = () => partitionConfirmSessionDelivery(m);
  partitionArmWire(m);
  partitionSessionAutoStart(m);
  document.getElementById('ptwmclose').onclick = () => {
    document.getElementById('ptwm').classList.remove('open');
    VP.explorerOpen = false;
  };
  document.getElementById('ptdesk').addEventListener('click', (ev) => {
    if(ev.target === document.getElementById('ptdesk') || ev.target.id === 'pticons'){
      document.getElementById('ptstart').classList.remove('open');
      document.querySelectorAll('.pt-icon.sel').forEach(n => n.classList.remove('sel'));
    }
  });
}
async function openPartitionPanel(m){
  VP.machine = m; VP.backend = 'partition'; VP.icons = []; VP.iconSeen = null; VP.pins = { taskbar: [], start: [] }; VP.apps = []; VP.gaps = []; VP.pull = null;
  clearDiagnose('vdiagnose');
  pSetStatus(fmt('partitionWaiting'));
  let rebuilt = null;
  try {
    rebuilt = await api('/api/partition/rebuild', { machineId: m.machineId });
    VP.status = rebuilt;
    VP.gaps = (rebuilt && rebuilt.gaps) || [];
  } catch(e) {
    pSetStatus(fmt('errorPrefix') + viewerConnText(e), true);
    showDiagnose('vdiagnose', diagnoseFromError(viewerConnText(e), 'partition-open'));
  }
  try {
    const st = await api('/api/partition/status?machineId=' + encodeURIComponent(m.machineId));
    if(st){
      VP.status = Object.assign({}, rebuilt || {}, st);
      // status() clears gaps; keep rebuild gaps for the admin banner.
      if(VP.gaps && VP.gaps.length) VP.status.gaps = VP.gaps;
      else VP.gaps = (st.gaps) || VP.gaps || [];
    }
  } catch(e) {
    if(!rebuilt) pSetStatus(fmt('errorPrefix') + viewerConnText(e), true);
  }
  const fileCount = (VP.status && VP.status.fileCount) || 0;
  const shellCount = (VP.status && typeof VP.status.shellFileCount === 'number') ? VP.status.shellFileCount : -1;
  const serverStale = !!(VP.status && VP.status.stale);
  const shellEmpty = shellCount === 0;
  const stale = fileCount === 0 || serverStale || (shellEmpty && !!m.online);
  const mode = stale ? 'full' : 'delta';
  // The surface comes first, from the same well the Files door
  // drinks from: the listings paint at once, before any fill
  // is even started. A file listed but not yet here shows as
  // itself, named and in place; opening it asks for it first.
  await partitionLoadWallpaper(m);
  await partitionLoadIcons(m);
  await partitionLoadPins(m);
  partitionRenderGaps();
  const listed = (VP.icons && VP.icons.length) || 0;
  if(listed > 0 || fileCount > 0){
    const shown = Math.max(fileCount, listed);
    pSetStatus((m.name || m.machineId) + ' · ' + shown + ' files in Access Computer');
    partitionRenderEmptyBanner(shown);
  } else if(!m.online){
    // Asleep, and the standing state is empty too: say so plainly.
    pSetStatus(fmt('partitionEmpty'), true);
    partitionRenderEmptyBanner(0);
  } else {
    pSetStatus(fmt('partitionLiveEmpty'));
  }
  // Background fill: the store warms behind the surface. It
  // never gates the surface and is never awaited here; its
  // strip reports while the admin is already working. An
  // asleep machine has nothing to fill from, so no fill starts.
  if(m.online){
    (async () => {
      try {
        const plan = await api('/api/partition/pull/start', { machineId: m.machineId, mode: mode });
        VP.pull = plan;
        if(plan && plan.phase && plan.phase !== 'done' && plan.phase !== 'idle'){
          partitionRenderPullProgress(m, plan);
          await partitionWatchPull(m);
          await partitionPullFinishRefresh(m);
        }
      } catch(e) { /* the surface already stands on the live listings */ }
    })();
  }
}
function partitionPullHasRetryableGaps(){
  return !!(VP.pull && (VP.pull.gaps || []).some(g => g && g.paths && g.paths.length));
}
function partitionRenderEmptyBanner(fileCount){
  const el = document.getElementById('ptempty');
  if(!el) return;
  // A finished pull that left retryable gaps keeps its strip:
  // the gaps and their Try again buttons are the surface now.
  if(partitionPullHasRetryableGaps() && VP.pull.phase !== 'idle'){
    partitionRenderPullProgress(VP.machine, VP.pull);
    return;
  }
  if(fileCount > 0){ el.hidden = true; el.innerHTML = ''; el.classList.remove('strip'); return; }
  if(VP.pull && VP.pull.phase && VP.pull.phase !== 'idle' && VP.pull.phase !== 'done' && VP.pull.phase !== 'failed'){
    return; // progress strip owns the empty slot
  }
  let gapsHtml = '';
  const gaps = (VP.gaps || []).filter(g => g && !/ciphertext|second unmanaged/i.test(g));
  if(gaps.length){
    gapsHtml = '<ul class="pt-gaps">' + gaps.slice(0, 4).map(g => '<li>' + esc(g) + '</li>').join('') + '</ul>';
  }
  el.classList.remove('strip');
  el.innerHTML = '<div class="pt-empty-card"><h3>' + esc(fmt('partitionEmptyTitle')) + '</h3>'
    + '<p>' + esc(fmt('partitionEmpty')) + '</p>'
    + gapsHtml
    + '<p class="muted">' + esc(fmt('partitionEmptyHint')) + '</p></div>';
  el.hidden = false;
}
function partitionRenderPullProgress(m, plan){
  const el = document.getElementById('ptempty');
  if(!el) return;
  plan = plan || VP.pull || {};
  VP.pull = plan;
  const phase = plan.phase || 'planning';
  let title = fmt('partitionPulling');
  if(phase === 'planning') title = fmt('partitionPullPlanning');
  else if(phase === 'shell') title = fmt('partitionPullShell');
  else if(phase === 'done') title = fmt('partitionPullDone');
  else if(phase === 'failed') title = fmt('partitionPullFailedPlain');
  // The headline is the SHELL wave only. The in-flight batch's
  // confirmed bytes (from the machine's own job progress) count
  // toward whichever wave is in flight, so the numbers move
  // while a batch is still landing instead of sitting at zero.
  const inFlight = Math.min(plan.fetchingBytes || 0, plan.batchBytes || 0);
  const sq = plan.shellFilesQueued || 0;
  const sd = plan.shellFilesDone || 0;
  const sbq = plan.shellBytesQueued || 0;
  let sbd = plan.shellBytesDone || 0;
  if(phase === 'shell') sbd += inFlight;
  const pct = sbq > 0 ? Math.min(100, Math.round((sbd / sbq) * 100))
    : (sq > 0 ? Math.min(100, Math.round((sd / sq) * 100)) : (phase === 'done' ? 100 : 0));
  // A fraction only renders when its total exists: while the
  // plan is still being built there is no total yet, so the
  // strip counts what has been found so far instead. A bare
  // zero of zero never paints.
  const foundLine = (plan.foundFiles > 0)
    ? fmt('partitionPullFound', { count: plan.foundFiles, bytes: fmtBytes(plan.foundBytes || 0) })
    : '';
  const progressLine = sq > 0 ? fmt('partitionPullProgress', {
    done: sd, total: sq, bytesDone: fmtBytes(sbd), bytesTotal: fmtBytes(sbq)
  }) : foundLine;
  let restHtml = '';
  const rq = (plan.filesQueued || 0) - sq;
  if(rq > 0 && phase !== 'planning'){
    const rd = Math.max(0, (plan.filesDone || 0) - sd);
    const rbq = Math.max(0, (plan.bytesQueued || 0) - sbq);
    let rbd = Math.max(0, (plan.bytesDone || 0) - (plan.shellBytesDone || 0));
    if(phase === 'fetching') rbd += inFlight;
    restHtml = '<p class="muted">' + esc(fmt('partitionPullRestProgress', {
      done: rd, total: rq, bytesDone: fmtBytes(rbd), bytesTotal: fmtBytes(rbq)
    })) + '</p>';
  }
  let fetchHtml = '';
  if(plan.fetchingPath && phase !== 'done' && phase !== 'failed'){
    fetchHtml = '<p class="muted">' + esc(fmt('partitionPullFetching', { path: plan.fetchingPath })) + '</p>';
  }
  let gapsHtml = '';
  const gaps = plan.gaps || [];
  if(gaps.length){
    gapsHtml = '<ul class="pt-gaps">' + gaps.slice(0, 6).map((g, gi) => {
      const path = (g && g.path) || '';
      let line;
      if(g && g.stalled) line = fmt('partitionPullGapStalled', { path: path });
      else line = fmt('partitionPullGapPlain', { path: path });
      let li = '<li>' + esc(line);
      if(g && g.paths && g.paths.length){
        li += ' <button type="button" class="btn-sm" data-ptretry="' + gi + '">' + esc(fmt('partitionPullRetry')) + '</button>';
      }
      return li + '</li>';
    }).join('') + '</ul>';
  }
  // Buttons show their work: while any pull runs for this
  // machine, every top-up button disables; the one being pulled
  // carries its own live count. Pressing again is a no-op.
  const running = !!plan.running || (phase === 'planning' || phase === 'shell' || phase === 'fetching');
  let topHtml = '';
  const topUps = plan.topUps || [];
  if(topUps.length){
    topHtml = '<p class="muted">' + esc(fmt('partitionPullTopUpHint')) + '</p><div class="pt-topups">'
      + topUps.map(t => {
        const label = (t && (t.label || t.root)) || '';
        const root = (t && t.root) || '';
        const bytes = (t && t.bytes) || 0;
        let text;
        if(running && plan.activeTopUp && plan.activeTopUp === root){
          text = fmt('partitionPullTopUpPulling', { name: label, done: plan.filesDone || 0, total: plan.filesQueued || 0 });
        } else {
          text = fmt('partitionPullTopUp', { name: label }) + ' · ' + fmtBytes(bytes);
        }
        return '<button type="button" data-pttopup="' + esc(root) + '"' + (running ? ' disabled' : '') + '>' + esc(text) + '</button>';
      }).join('') + '</div>';
  }
  // The strip, not a modal: it docks at the top of the desktop
  // while the desktop itself stays visible and fills in behind.
  el.classList.add('strip');
  el.innerHTML = '<div class="pt-pull-strip"><h3>' + esc(title) + '</h3>'
    + (progressLine ? '<p>' + esc(progressLine) + '</p>' : '')
    + '<div class="pt-pull-bar' + ((sq === 0 && sbq === 0 && phase !== 'done' && phase !== 'failed') ? ' waiting' : '') + '"><span style="width:' + pct + '%"></span></div>'
    + restHtml + fetchHtml + gapsHtml + topHtml + '</div>';
  el.hidden = false;
  el.querySelectorAll('[data-pttopup]').forEach(btn => {
    btn.onclick = () => partitionPullTopUp(m, btn.getAttribute('data-pttopup'), btn);
  });
  el.querySelectorAll('[data-ptretry]').forEach(btn => {
    btn.onclick = () => partitionPullRetry(m, Number(btn.getAttribute('data-ptretry')), btn);
  });
  // The bottom status line mirrors the same live picture: the
  // counts and the path being fetched right now.
  if(phase === 'done' || phase === 'failed'){
    pSetStatus(phase === 'done' ? fmt('partitionPullDone') : fmt('partitionPullFailedPlain'), phase === 'failed');
  } else if(phase === 'planning'){
    pSetStatus(title);
  } else {
    pSetStatus(progressLine + (plan.fetchingPath ? ' · ' + plan.fetchingPath : ''));
  }
}
// partitionRefreshSurface is THE SURFACE keeping up with the
// pull: after a batch lands and the index rebuilds, the desktop
// icons, the Start pins and an open Explorer folder re-render in
// place. Nothing reloads, scroll and open folders stay put, and
// files that just landed arrive highlighted.
async function partitionRefreshSurface(m){
  try {
    const st = await api('/api/partition/rebuild', { machineId: m.machineId });
    if(st) VP.status = st;
  } catch(e) { /* keep prior status */ }
  await partitionLoadWallpaper(m);
  await partitionLoadIcons(m);
  await partitionLoadPins(m);
  if(VP.explorerOpen){
    const body = document.getElementById('ffilesbody');
    const wmBody = document.getElementById('ptwmbody');
    const s1 = body ? body.scrollTop : 0;
    const s2 = wmBody ? wmBody.scrollTop : 0;
    try { await navigateFiles(VF.path || '', { refresh: true }); } catch(e) {}
    if(body) body.scrollTop = s1;
    if(wmBody) wmBody.scrollTop = s2;
  }
}
async function partitionWatchPull(m){
  const end = Date.now() + 30 * 60 * 1000;
  let lastDone = (VP.pull && VP.pull.filesDone) || 0;
  while(Date.now() < end){
    let plan = null;
    try {
      plan = await api('/api/partition/pull/status?machineId=' + encodeURIComponent(m.machineId));
    } catch(e) {
      await new Promise(r => setTimeout(r, 800));
      continue;
    }
    VP.pull = plan;
    partitionRenderPullProgress(m, plan);
    if(!plan) break;
    // A batch landed: the surface itself shows it.
    if(plan.filesDone > lastDone){
      lastDone = plan.filesDone;
      await partitionRefreshSurface(m);
      // The strip re-renders over the refreshed surface.
      partitionRenderPullProgress(m, VP.pull);
    }
    if(plan.phase === 'done' || plan.phase === 'failed' || plan.phase === 'idle') break;
    await new Promise(r => setTimeout(r, 700));
  }
}
async function partitionPullFinishRefresh(m){
  try {
    const st = await api('/api/partition/rebuild', { machineId: m.machineId });
    VP.status = st; VP.gaps = (st && st.gaps) || [];
  } catch(e) {}
  await partitionLoadWallpaper(m);
  await partitionLoadIcons(m);
  await partitionLoadPins(m);
  // The banner answers to what the surface actually shows:
  // sealed files or live-listed files both mean it is not empty.
  const n = Math.max((VP.status && VP.status.fileCount) || 0, (VP.icons && VP.icons.length) || 0);
  partitionRenderEmptyBanner(n);
}
async function partitionPullWatchExisting(m){
  // Another pull is already running for this machine: show its
  // work instead of reporting an error.
  try {
    const plan = await api('/api/partition/pull/status?machineId=' + encodeURIComponent(m.machineId));
    VP.pull = plan;
    partitionRenderPullProgress(m, plan);
    await partitionWatchPull(m);
    await partitionPullFinishRefresh(m);
  } catch(e) {
    pSetStatus(fmt('errorPrefix') + viewerConnText(e), true);
  }
}
async function partitionPullTopUp(m, root, btn){
  if(!root) return;
  if(btn) btn.disabled = true;
  try {
    const plan = await api('/api/partition/pull/topup', { machineId: m.machineId, root: root });
    VP.pull = plan;
    partitionRenderPullProgress(m, plan);
    await partitionWatchPull(m);
    await partitionPullFinishRefresh(m);
  } catch(e) {
    if(String(e && e.message || '').indexOf('already running') >= 0){
      await partitionPullWatchExisting(m);
      return;
    }
    pSetStatus(fmt('errorPrefix') + viewerConnText(e), true);
  }
}
async function partitionPullRetry(m, idx, btn){
  const g = VP.pull && VP.pull.gaps && VP.pull.gaps[idx];
  if(!g || !g.paths || !g.paths.length) return;
  if(btn) btn.disabled = true;
  try {
    const plan = await api('/api/partition/pull/topup', { machineId: m.machineId, paths: g.paths });
    VP.pull = plan;
    partitionRenderPullProgress(m, plan);
    await partitionWatchPull(m);
    await partitionPullFinishRefresh(m);
  } catch(e) {
    if(String(e && e.message || '').indexOf('already running') >= 0){
      await partitionPullWatchExisting(m);
      return;
    }
    pSetStatus(fmt('errorPrefix') + viewerConnText(e), true);
  }
}
async function partitionRebuild(m){
  pSetStatus(fmt('partitionWaiting'));
  try {
    const st = await api('/api/partition/rebuild', { machineId: m.machineId });
    VP.status = st; VP.gaps = (st && st.gaps) || [];
    const n = (st && st.fileCount) || 0;
    if(n === 0) pSetStatus(fmt('partitionEmpty'), true);
    else pSetStatus(fmt('partitionMutateDone') + ' · ' + n + ' files');
    partitionRenderEmptyBanner(n);
    await partitionLoadIcons(m);
    await partitionLoadPins(m);
    partitionRenderGaps();
  } catch(e) {
    pSetStatus(fmt('errorPrefix') + viewerConnText(e), true);
  }
}
// PTWP tracks the wallpaper wait: when the wallpaper is listed
// but its one file has not landed yet, the loader keeps asking
// for it on a short rhythm so the desktop paints the moment
// the file arrives, without anyone pressing anything.
let PTWP = { key: '', tries: 0 };
async function partitionLoadWallpaper(m){
  try {
    const w = await api('/api/partition/wallpaper?machineId=' + encodeURIComponent(m.machineId));
    const desk = document.getElementById('ptdesk');
    if(!desk) return;
    if(w && w.present && w.packPath && !w.moveId){
      // Listed, on its way: keep the plain desktop for now and
      // re-ask shortly; the paint lands with the file itself.
      desk.style.backgroundColor = '#0b3d91';
      const key = m.machineId + '|' + w.packPath;
      if(PTWP.key !== key){ PTWP = { key: key, tries: 0 }; }
      if(PTWP.tries < 24){
        PTWP.tries++;
        setTimeout(() => {
          if(document.getElementById('ptdesk') && VP.machine && VP.machine.machineId === m.machineId){
            partitionLoadWallpaper(m);
          }
        }, 1500);
      }
      return;
    }
    PTWP = { key: '', tries: 0 };
    if(w && w.present && w.packPath && w.moveId){
      // The machine's own wallpaper paints as the desktop background via
      // the Viewer-local wallpaper-image endpoint, which materialises
      // just that file from its sealed move. The solid Win11 blue stays
      // as the backgroundColor underlayer while the image loads, and as
      // the fallback when no wallpaper was pulled.
      desk.style.backgroundColor = '#0b3d91';
      desk.style.backgroundImage = 'url("/api/partition/wallpaper-image?machineId=' + encodeURIComponent(m.machineId) + '&moveId=' + encodeURIComponent(w.moveId) + '&path=' + encodeURIComponent(w.packPath) + '")';
      desk.style.backgroundSize = 'cover';
      desk.style.backgroundPosition = 'center';
      desk.dataset.wallpaperPath = w.packPath;
      desk.dataset.wallpaperMove = w.moveId;
    } else {
      desk.style.backgroundColor = '#0b3d91';
    }
  } catch(e) { /* keep default */ }
}
async function partitionLoadIcons(m){
  const box = document.getElementById('pticons');
  if(!box) return;
  VP.layout = null;
  try {
    const r = await api('/api/partition/desktop-icons?machineId=' + encodeURIComponent(m.machineId));
    VP.icons = (r && r.children) || [];
    VP.iconsLoaded = true;
  } catch(e) {
    VP.icons = [];
    box.innerHTML = '<p class="muted" style="color:#fff">' + esc(viewerConnText(e)) + '</p>';
    return;
  }
  // The machine's saved desktop layout, when it has been
  // pulled: parsed by the Viewer from the machine's own
  // layout files. A machine without one simply has no
  // layout, and the render below is the sorted grid.
  try {
    const lr = await api('/api/partition/icon-layout?machineId=' + encodeURIComponent(m.machineId));
    VP.layout = (lr && lr.found && lr.items && lr.items.length) ? lr : null;
  } catch(e) {
    VP.layout = null;
  }
  partitionRenderIcons(m);
}
// partitionRenderIcons draws the desktop icons from the entries
// already held. When the machine's saved desktop layout is here
// (VP.layout, parsed by the Viewer from the pulled
// setup/registry files) and at least half the visible icons
// have a saved place in it, the icons sit where the user left
// them on the real desktop; the ones the layout does not know
// fill its free grid cells in the Access Computer Explorer's
// active sort order. In every other case the render is exactly
// the sorted grid it has always been: the layout is a
// refinement, and its absence changes nothing.
function partitionRenderIcons(m){
  const box = document.getElementById('pticons');
  if(!box) return;
  const icons = explorerSortKids(VP.icons, PT_SORT);
  if(!icons.length){
    box.classList.remove('pt-icons-positioned');
    const n = (VP.status && VP.status.fileCount) || 0;
    // A listing that answered and found nothing means the
    // desktop itself is empty, not that nothing has arrived.
    const msg = (n === 0 && !VP.iconsLoaded) ? fmt('partitionEmpty') : fmt('partitionNoDesktopIcons');
    box.innerHTML = '<p class="muted" style="color:#fff;padding:8px">' + esc(msg) + '</p>';
    return;
  }
  const seenBefore = VP.iconSeen;
  const styles = partitionIconPositions(icons);
  if(styles){
    box.classList.add('pt-icons-positioned');
  } else {
    box.classList.remove('pt-icons-positioned');
  }
  box.innerHTML = icons.map((c, i) => partitionIconHTML(c, i, seenBefore, styles ? styles[i] : '')).join('');
  VP.iconSeen = {};
  VP.icons.forEach(c => { if(c.path) VP.iconSeen[c.path] = true; });
  box.querySelectorAll('.pt-icon').forEach(el => {
    el.onclick = (ev) => {
      ev.stopPropagation();
      box.querySelectorAll('.pt-icon').forEach(n => n.classList.remove('sel'));
      el.classList.add('sel');
    };
    el.ondblclick = (ev) => {
      ev.stopPropagation();
      partitionActivateIcon(m, el);
    };
    el.oncontextmenu = (ev) => {
      ev.preventDefault();
      partitionIconMenu(m, el);
    };
  });
}
// partitionIconHTML is one desktop icon's markup, shared by
// the sorted grid and the saved-layout render so the two can
// never drift apart: same label rule, same data attributes,
// same arriving pulse. style, when given, is the icon's saved
// position as left and top percentages of the desktop area.
// partitionDesktopAppFor answers the app candidate a desktop
// entry IS, when it is one: discovery resolved the entry's own
// shortcut path to a program (the same candidates the Start
// panel's Apps row reads, folded paths included, see
// partitionLoadApps). An entry no candidate claims is a plain
// file here, exactly as before.
function partitionDesktopAppFor(c){
  if(!c || !c.path || !VP.appByPath) return null;
  return VP.appByPath[String(c.path).toLowerCase()] || null;
}
function partitionIconHTML(c, i, seenBefore, style){
  // Windows hides the .lnk extension on the desktop; the display label
  // and title drop it, while data-ptpath keeps the real path untouched.
  const label = (c.name || c.path || ('item-' + i)).replace(/\.lnk$/i, '');
  // An icon that was not here at the last render just landed:
  // it arrives highlighted, so a watching user sees the pull
  // working on the surface itself.
  const arriving = seenBefore && c.path && !seenBefore[c.path];
  // A file that is listed but whose bytes are not here yet
  // stands as a named placeholder: present, readable, dimmed,
  // and opening it asks for the file first.
  const waiting = c.kind !== 'dir' && !c.moveId;
  // A shortcut that discovery resolved to a program stands on
  // the desktop as the app it is: its own tile (the app's
  // initial in place of a file glyph) and its recipe on the
  // tile, so opening it stages the app like the Start panel's
  // Apps row does. The label keeps the same two-line discipline
  // as every other tile, and the waiting dimming above applies
  // to an app tile whose shortcut has not landed yet, exactly
  // as it does to a file.
  const app = partitionDesktopAppFor(c);
  const glyph = app
    ? '<span class="pt-appglyph">' + esc((label || 'A').charAt(0).toUpperCase()) + '</span>'
    : (c.kind === 'dir' ? '📁' : '📄');
  return '<div class="pt-icon' + (arriving ? ' pt-icon-arriving' : '') + (waiting ? ' pt-icon-waiting' : '') + (app ? ' pt-icon-app' : '') + '" data-ptpath="' + esc(c.path || '') + '" data-ptkind="' + esc(c.kind || 'file') + '" data-ptmove="' + esc(c.moveId || '') + '"' + (app ? ' data-ptrecipe="' + esc(app.recipeId) + '"' : '') + ' title="' + esc(label) + '"' + (style ? ' style="' + style + '"' : '') + '>'
    + '<div class="glyph">' + glyph + '</div>'
    + '<div class="pt-label">' + esc(label) + '</div></div>';
}
// partitionIconPositions works out an inline style for every
// icon when the saved layout is in play, or null when it is
// not: no layout here, no usable screen size on it, or fewer
// than half the visible icons have a saved place inside the
// layout's own screen. Saved positions scale into the desktop
// area as percentages, each axis against the layout's own
// resolution. Icons the layout does not know fill the free
// cells of the layout's grid, column by column from the top
// left, in the order the caller already sorted them in.
function partitionIconPositions(icons){
  const L = VP.layout;
  if(!L || !L.width || !L.height || !L.items || !L.items.length) return null;
  const byName = {};
  L.items.forEach(it => { if(it.name) byName[String(it.name).toLowerCase()] = it; });
  const placeable = (it) => it && it.x >= 0 && it.y >= 0 && it.x < L.width && it.y < L.height;
  let matched = 0;
  const pos = icons.map(c => {
    const n = (c.name || '').toLowerCase();
    const it = byName[n] || byName[n.replace(/\.lnk$/i, '')] || byName[n + '.lnk'] || null;
    if(placeable(it)){ matched++; return it; }
    return null;
  });
  if(!matched || matched * 2 < icons.length) return null;
  // The grid pitch for icons the layout does not know: the
  // smallest step between saved positions on each axis, or a
  // standard desktop cell when the layout holds one column
  // or one row only.
  const pitch = (vals, dflt) => {
    const u = [...new Set(vals)].sort((a, b) => a - b);
    let best = 0;
    for(let i = 1; i < u.length; i++){ const d = u[i] - u[i - 1]; if(d > 0 && (!best || d < best)) best = d; }
    return best || dflt;
  };
  const px = pitch(L.items.map(it => it.x), 96);
  const py = pitch(L.items.map(it => it.y), 112);
  const used = {};
  pos.forEach(it => { if(it) used[Math.round(it.x / px) + ':' + Math.round(it.y / py)] = true; });
  const cols = Math.max(1, Math.floor(L.width / px));
  const rows = Math.max(1, Math.floor(L.height / py));
  let col = 0, row = 0;
  const nextFree = () => {
    while(col < cols){
      while(row < rows){
        const key = col + ':' + row;
        const at = { x: col * px, y: row * py };
        row++;
        if(!used[key]){ used[key] = true; return at; }
      }
      row = 0; col++;
    }
    return { x: 0, y: 0 };
  };
  return icons.map((c, i) => {
    const at = pos[i] || nextFree();
    return 'left:' + (at.x / L.width * 100) + '%;top:' + (at.y / L.height * 100) + '%';
  });
}
async function partitionLoadPins(m){
  try {
    const r = await api('/api/partition/pins?machineId=' + encodeURIComponent(m.machineId));
    VP.pins = { taskbar: (r && r.taskbar) || [], start: (r && (r.startPrograms || r.start)) || [] };
  } catch(e) {
    VP.pins = { taskbar: [], start: [] };
  }
  const list = document.getElementById('ptstartlist');
  if(!list) return;
  partitionLoadSmartKeep(m);
  partitionLoadApps(m);
  const items = VP.pins.start.length ? VP.pins.start : VP.icons.slice(0, 12);
  if(!items.length){
    list.innerHTML = '<p class="muted">' + esc(fmt('partitionEmpty')) + '</p>';
    return;
  }
  list.innerHTML = items.map(c => {
    const label = c.name || c.path || 'app';
    return '<button class="pt-appitem" data-ptpath="' + esc(c.path || '') + '" data-ptkind="' + esc(c.kind || 'file') + '" data-ptmove="' + esc(c.moveId || '') + '">' + esc(label) + '</button>';
  }).join('');
  list.querySelectorAll('.pt-appitem').forEach(btn => {
    btn.onclick = () => {
      document.getElementById('ptstart').classList.remove('open');
      partitionActivateIcon(m, btn);
    };
  });
}
async function partitionLoadApps(m){
  const box = document.getElementById('ptappslist');
  if(!box) return;
  VP.apps = [];
  VP.appByPath = {};
  try {
    const r = await api('/api/partition/app-candidates?machineId=' + encodeURIComponent(m.machineId));
    VP.apps = (r && r.candidates) || [];
  } catch(e) {
    box.innerHTML = '<p class="muted">' + esc(viewerConnText(e)) + '</p>';
    return;
  }
  // The desktop stands on the same discovery: every shortcut
  // path a resolved candidate carries (its standing path and
  // the ones folded into it) names that app, so a desktop
  // shortcut pointing at a program renders and opens as the
  // app. The desktop re-renders with the news when it is up.
  VP.apps.forEach(c => {
    if(!c.recipeId) return;
    [c.iconPath].concat(c.iconPaths || []).forEach(p => {
      if(p) VP.appByPath[String(p).toLowerCase()] = c;
    });
  });
  if(document.getElementById('pticons')) partitionRenderIcons(m);
  if(!VP.apps.length){
    box.innerHTML = '<p class="muted">No app shortcuts found here yet.</p>';
    return;
  }
  box.innerHTML = VP.apps.map((c, i) => {
    let h = '<div class="pt-appitem pt-appcand"><span class="pt-appname">' + esc(c.name || 'App') + '</span>';
    if(c.recipeId){
      h += '<button type="button" class="btn-sm" data-ptapp="' + i + '">Set up</button>';
    } else if(c.parseError){
      h += '<span class="muted">Shortcut could not be read here</span>';
    } else {
      h += '<span class="muted">Not set up for one-click play yet</span>';
    }
    return h + '</div>';
  }).join('');
  box.querySelectorAll('[data-ptapp]').forEach(btn => {
    btn.onclick = () => {
      const c = VP.apps[Number(btn.getAttribute('data-ptapp'))];
      document.getElementById('ptstart').classList.remove('open');
      if(c && c.recipeId) partitionStageRecipe(m, c.recipeId);
    };
  });
}
/* ---------- Smart Keep, shared by Access Computer and Files ---------- */
function smartKeepSurface(kind){
  if(kind === 'files') return { kind: 'files', boxId: 'ffworthlist', attr: 'ffworth' };
  return { kind: 'partition', boxId: 'ptworthlist', attr: 'ptworth' };
}
function smartKeepItems(surface){
  return surface.kind === 'files' ? FW.items : (VP.worth || []);
}
function smartKeepSetItems(surface, items){
  if(surface.kind === 'files') FW.items = items || [];
  else VP.worth = items || [];
}
function smartKeepAttr(surface, name){
  return 'data-' + surface.attr + name;
}
function smartKeepRender(surface, m){
  const box = document.getElementById(surface.boxId);
  if(!box) return;
  const items = smartKeepItems(surface);
  if(!items.length){
    box.innerHTML = '<p class="muted">' + esc(fmt('partitionSmartKeepEmpty')) + '</p>';
    return;
  }
  box.innerHTML = items.map((it, i) => {
    let h = '<div class="pt-appitem pt-appcand smartkeep-row"><span class="pt-appname">' + esc(it.name || it.packPath || 'File')
      + ' <span class="muted">' + esc(fmtBytes(it.size || 0)) + '</span></span>';
    if(it.reasons && it.reasons.length){
      h += '<span class="muted">' + esc(it.reasons.join(', ')) + '</span>';
    }
    h += '<button type="button" class="btn-sm" ' + smartKeepAttr(surface, 'bring') + '="' + i + '">' + esc(fmt('partitionSmartKeepBring')) + '</button>';
    if(it.availability === 'available'){
      h += '<span class="muted">' + esc(fmt('partitionSmartKeepKeptCloud')) + '</span>';
    } else {
      h += '<button type="button" class="btn-sm" ' + smartKeepAttr(surface, 'keep') + '="' + i + '">' + esc(fmt('partitionSmartKeepKeepCloud')) + '</button>';
      h += '<span class="muted" ' + smartKeepAttr(surface, 'state') + '="' + i + '"></span>';
    }
    return h + '</div>';
  }).join('');
  box.querySelectorAll('[' + smartKeepAttr(surface, 'bring') + ']').forEach(btn => {
    btn.onclick = () => { smartKeepBring(surface, m, Number(btn.getAttribute(smartKeepAttr(surface, 'bring'))), btn); };
  });
  box.querySelectorAll('[' + smartKeepAttr(surface, 'keep') + ']').forEach(btn => {
    btn.onclick = () => { smartKeepKeep(surface, m, Number(btn.getAttribute(smartKeepAttr(surface, 'keep'))), btn); };
  });
}
async function smartKeepLoad(m, surface){
  const box = document.getElementById(surface.boxId);
  if(!box) return;
  smartKeepSetItems(surface, []);
  try {
    const r = await api('/api/partition/smart-keep?machineId=' + encodeURIComponent(m.machineId));
    smartKeepSetItems(surface, (r && r.items) || []);
  } catch(e) {
    if(surface.kind === 'files'){
      smartKeepSetItems(surface, []);
      box.innerHTML = '<p class="muted">' + esc(fmt('partitionSmartKeepEmpty')) + '</p>';
    } else {
      box.innerHTML = '<p class="muted">' + esc(viewerConnText(e)) + '</p>';
    }
    return;
  }
  smartKeepRender(surface, m);
}
function smartKeepSetState(surface, i, text){
  const box = document.getElementById(surface.boxId);
  if(!box) return;
  const el = box.querySelector('[' + smartKeepAttr(surface, 'state') + '="' + i + '"]');
  if(el) el.textContent = text;
}
async function partitionLoadSmartKeep(m){
  await smartKeepLoad(m, smartKeepSurface('partition'));
}
function filesSmartKeepApplyCollapse(){
  const section = document.getElementById('ffworth');
  const toggle = document.getElementById('ffworthtoggle');
  if(section) section.classList.toggle('collapsed', !!FW.collapsed);
  if(toggle) toggle.setAttribute('aria-expanded', FW.collapsed ? 'false' : 'true');
}
function filesSmartKeepWire(){
  const toggle = document.getElementById('ffworthtoggle');
  if(!toggle || toggle.dataset.wired) return;
  toggle.dataset.wired = '1';
  filesSmartKeepApplyCollapse();
  toggle.onclick = () => {
    FW.collapsed = !FW.collapsed;
    filesSmartKeepApplyCollapse();
  };
}
async function filesLoadSmartKeep(m){
  if(!m || !m.machineId) return;
  const section = document.getElementById('ffworth');
  if(section) section.hidden = false;
  filesSmartKeepApplyCollapse();
  await smartKeepLoad(m, smartKeepSurface('files'));
}
function partitionSmartKeepState(i, text){
  smartKeepSetState(smartKeepSurface('partition'), i, text);
}
async function smartKeepBring(surface, m, i, btn){
  const it = smartKeepItems(surface)[i];
  if(!it) return;
  // The button shows its work: disabled with a working label
  // from the press until the file lands or the press fails, so
  // nobody presses it twice wondering whether it heard them.
  if(btn){ btn.disabled = true; btn.textContent = fmt('partitionSmartKeepBringing'); }
  try {
    if(it.availability !== 'available'){
      const r = await api('/api/partition/seeder/bump', { machineId: m.machineId, path: it.packPath, express: true });
      if(!(r && r.state === 'available')){
        smartKeepSetState(surface, i, fmt('partitionSmartKeepOnWay'));
        return;
      }
    }
    if(surface.kind === 'partition'){
      const start = document.getElementById('ptstart');
      if(start) start.classList.remove('open');
    }
    await partitionOpenDocument(m, it.packPath, '');
  } catch(e) {
    if(btn){ btn.disabled = false; btn.textContent = fmt('partitionSmartKeepBring'); }
    smartKeepSetState(surface, i, fmt('errorPrefix') + viewerConnText(e));
  }
}
async function smartKeepKeep(surface, m, i, btn){
  const it = smartKeepItems(surface)[i];
  if(!it) return;
  if(btn) btn.disabled = true;
  try {
    await api('/api/partition/seeder/bump', { machineId: m.machineId, path: it.packPath });
    smartKeepSetState(surface, i, fmt('partitionSmartKeepKeeping'));
  } catch(e) {
    if(btn) btn.disabled = false;
    smartKeepSetState(surface, i, fmt('errorPrefix') + viewerConnText(e));
  }
}
async function partitionSmartKeepBring(m, i, btn){
  await smartKeepBring(smartKeepSurface('partition'), m, i, btn);
}
async function partitionSmartKeepKeep(m, i, btn){
  await smartKeepKeep(smartKeepSurface('partition'), m, i, btn);
}
function partitionRenderGaps(){
  // Gaps are admin-honest; keep them out of the glass but available in status title.
  if(VP.gaps && VP.gaps.length){
    const el = document.getElementById('ptstatus');
    if(el) el.title = VP.gaps.join(' | ');
  }
}
async function partitionLaunchChrome(m){
  pSetStatus(fmt('partitionChromeLaunching'));
  try {
    const r = await api('/api/partition/chrome/launch', { machineId: m.machineId });
    if(!r || !r.ok) throw new Error((r && r.error) || 'Chrome did not open');
    pSetStatus(fmt('partitionChromeLaunched') + (r.profileDir ? (' · ' + r.profileDir) : ''));
  } catch(e) {
    pSetStatus(fmt('errorPrefix') + viewerConnText(e), true);
  }
}
async function partitionConfirmSessionDelivery(m){
  const ta = document.getElementById('ptsessionenv');
  const raw = (ta && ta.value || '').trim();
  if(!raw){ pSetStatus(fmt('partitionSessionMissing'), true); return; }
  let envelope;
  try { envelope = JSON.parse(raw); }
  catch(e){ pSetStatus(fmt('errorPrefix') + 'envelope is not JSON', true); return; }
  if(!envelope || envelope.v !== 2){
    pSetStatus(fmt('errorPrefix') + 'envelope must be a v:2 child share', true);
    return;
  }
  const accountId = (state && state.accountId) || '';
  if(!accountId){
    pSetStatus(fmt('errorPrefix') + 'this Viewer has no linked account', true);
    return;
  }
  if(!confirm(fmt('partitionSessionConfirm') + '?')) return;
  pSetStatus(fmt('partitionSessionPasteHint'));
  try {
    const r = await api('/api/partition/session-export', {
      machineId: m.machineId,
      accountId: accountId,
      requestId: 'pt-' + Date.now().toString(36),
      confirmed: true,
      envelope: envelope
    });
    if(!r || !r.ok) throw new Error((r && r.error) || 'delivery failed');
    pSetStatus(fmt('partitionSessionDelivered') + (r.cookieCount != null ? (' · ' + r.cookieCount + ' cookies') : ''));
    const pan = document.getElementById('ptsessionpanel');
    if(pan) pan.hidden = true;
  } catch(e) {
    pSetStatus(fmt('errorPrefix') + viewerConnText(e), true);
  }
}
// Session auto delivery: the arm switch in the taskbar reads and
// sets this machine's arm state on the server, and while this
// window is open a short poll runs the delivery beat, so a session
// the machine answered with lands here without a paste.
function partitionArmStateLine(on){
  const el = document.getElementById('ptarmstate');
  if(el) el.textContent = fmt(on ? 'partitionSessionArmOn' : 'partitionSessionArmOff');
}
async function partitionArmWire(m){
  const box = document.getElementById('ptarm');
  if(!box) return;
  const roadExt = document.getElementById('ptroadext');
  const roadHost = document.getElementById('ptroadhost');
  const setRoad = (host) => {
    if(roadHost) roadHost.checked = !!host;
    if(roadExt) roadExt.checked = !host;
  };
  try {
    const r = await api('/api/partition/session-arm?machineId=' + encodeURIComponent(m.machineId));
    box.checked = !!(r && r.armed);
    setRoad(!!(r && r.hostHarvest));
    partitionArmStateLine(box.checked);
  } catch(e) {
    box.checked = false;
    setRoad(false);
    partitionArmStateLine(false);
  }
  const postArm = async (armed, host) => {
    const r = await api('/api/partition/session-arm', { machineId: m.machineId, armed: armed, hostHarvest: !!host });
    box.checked = !!(r && r.armed);
    setRoad(!!(r && r.hostHarvest));
    partitionArmStateLine(box.checked);
    return box.checked;
  };
  box.onchange = async () => {
    const want = !!box.checked;
    box.disabled = true;
    try {
      const now = await postArm(want, roadHost && roadHost.checked);
      if(now) partitionSessionAutoTick(m);
    } catch(e) {
      box.checked = !want;
      partitionArmStateLine(box.checked);
      pSetStatus(fmt('errorPrefix') + viewerConnText(e), true);
    }
    box.disabled = false;
  };
  const roadChange = async () => {
    try {
      await postArm(box.checked, roadHost && roadHost.checked);
      if(box.checked) partitionSessionAutoTick(m);
    } catch(e) {
      pSetStatus(fmt('errorPrefix') + viewerConnText(e), true);
    }
  };
  if(roadExt) roadExt.onchange = roadChange;
  if(roadHost) roadHost.onchange = roadChange;
}
let PTS_AUTO_TIMER = null;
function partitionSessionAutoStart(m){
  partitionSessionAutoTick(m);
  if(PTS_AUTO_TIMER) clearInterval(PTS_AUTO_TIMER);
  PTS_AUTO_TIMER = setInterval(() => {
    if(!document.getElementById('ptarm')){
      clearInterval(PTS_AUTO_TIMER);
      PTS_AUTO_TIMER = null;
      return;
    }
    partitionSessionAutoTick(m);
  }, 5000);
}
async function partitionSessionAutoTick(m){
  try {
    const r = await api('/api/partition/session-auto?machineId=' + encodeURIComponent(m.machineId));
    if(!r) return;
    const box = document.getElementById('ptarm');
    if(box && document.activeElement !== box) box.checked = !!r.armed;
    partitionArmStateLine(!!r.armed);
    if(r.delivered){
      pSetStatus(fmt('partitionSessionReady') + (r.cookieCount != null ? (' · ' + r.cookieCount + ' cookies') : ''));
    }
  } catch(e) { /* quiet: the next poll tries again */ }
}
async function partitionActivateIcon(m, el){
  const path = el.dataset.ptpath || '';
  const kind = el.dataset.ptkind || 'file';
  const moveId = el.dataset.ptmove || '';
  const name = (el.textContent || '').trim();
  if(!path) return;
  // A shortcut discovery resolved to a program is an app, on
  // the desktop as in the Start panel: opening it stages the
  // app, exactly as the Apps row's Set up does, never opens
  // the shortcut as a document. The tile's own recipe stamp
  // speaks first; the candidate lookup by path covers the
  // other surfaces that activate by path.
  const app = (el.dataset.ptrecipe ? { recipeId: el.dataset.ptrecipe } : null)
    || (VP.appByPath ? VP.appByPath[path.toLowerCase()] : null);
  if(app && app.recipeId){
    await partitionStageRecipe(m, app.recipeId);
    return;
  }
  // Discovery-by-name: Email Sorter Ultimate stages the recipe.
  if(/email\s*sorter\s*ultimate/i.test(name) || /email\s*sorter\s*ultimate/i.test(path)){
    await partitionStageRecipe(m, 'email-sorter-ultimate');
    return;
  }
  if(kind === 'dir'){
    openPartitionExplorer(m, path);
    return;
  }
  await partitionOpenCatalogued(m, path, moveId);
}
/* ---------- Getting one file first (open before it has arrived) ---------- */
// Opening a file that has not arrived yet puts that one file first:
// the request rides the standing front-of-queue door with the
// first-please flag, the dialog below shows this file's own live
// progress from the machine's job record (the confirmed bytes and
// current path the machine itself reports, the same signal the
// pull strip's live numbers come from), and the moment the file's
// own document record appears, the standing document open below
// takes over. The file lands in the same place as any other
// arrival; only the order changes. A machine that is asleep
// cannot send anything, so the dialog says so plainly and offers
// to leave the file queued, first in line for the next wake,
// instead of spinning forever.
let PTEXP = { open: false, machineId: '', path: '' };
function partitionExpressClose(){
  PTEXP.open = false;
  const el = document.getElementById('ptexpress');
  if(el) el.remove();
}
function partitionExpressShow(m, packPath){
  partitionExpressClose();
  PTEXP = { open: true, machineId: m.machineId, path: packPath };
  const name = packPath.split('/').pop() || packPath;
  const el = document.createElement('div');
  el.id = 'ptexpress';
  el.className = 'pt-express-overlay';
  el.innerHTML = '<div class="pt-express-card"><h3>Getting this file first</h3>'
    + '<p>' + esc(name) + '</p>'
    + '<p id="ptexpressline">Asking the machine for this file first.</p>'
    + '<div class="pt-pull-bar"><span id="ptexpressbar" style="width:0%"></span></div>'
    + '<p class="muted" id="ptexpressbytes"></p>'
    + '<div class="progbtns"><button type="button" class="ghost btn-sm" id="ptexpressleave">Leave it queued</button></div></div>';
  document.body.appendChild(el);
  document.getElementById('ptexpressleave').onclick = () => partitionExpressClose();
}
function partitionExpressSet(line, doneBytes, totalBytes){
  const lineEl = document.getElementById('ptexpressline');
  if(lineEl && line) lineEl.textContent = line;
  const bar = document.getElementById('ptexpressbar');
  const bytes = document.getElementById('ptexpressbytes');
  if(bar) bar.style.width = totalBytes > 0 ? (Math.max(0, Math.min(100, Math.round((doneBytes / totalBytes) * 100))) + '%') : '0%';
  if(bytes) bytes.textContent = totalBytes > 0 ? (fmtBytes(doneBytes) + ' of ' + fmtBytes(totalBytes)) : (doneBytes > 0 ? (fmtBytes(doneBytes) + ' so far') : '');
}
function partitionExpressAsleep(){
  // The machine is asleep: no bytes can move right now. Say so
  // plainly, stop the wait, and leave the choice on screen. The
  // request itself stays first in line for the next wake.
  fSetStatus(fmt('filesRequestQueued'));
  const lineEl = document.getElementById('ptexpressline');
  if(lineEl) lineEl.textContent = 'This machine is asleep right now, so it cannot send this file yet.';
  const bytes = document.getElementById('ptexpressbytes');
  if(bytes) bytes.textContent = 'This file is first in line. It will arrive as soon as the machine wakes, and you can open it then.';
  const bar = document.getElementById('ptexpressbar');
  if(bar) bar.style.width = '0%';
}
async function partitionExpressMachine(m){
  // One look at the machine list: the online state plus the
  // machine's own job record (confirmed bytes, the path it is on).
  try {
    const machines = vMachinesNormalise(await api('/api/viewer/machines'));
    const hit = machines.find(x => x.machineId === m.machineId);
    if(hit){
      m.online = !!hit.online;
      return hit;
    }
  } catch(e) { /* keep the last known state */ }
  return null;
}
async function partitionExpressOpenDocument(m, packPath, size){
  if(!m || !packPath) return;
  partitionExpressShow(m, packPath);
  let total = Number(size || 0) || 0;
  try {
    const r = await api('/api/partition/seeder/bump', { machineId: m.machineId, path: packPath, express: true });
    if(r && r.state === 'available'){
      partitionExpressClose();
      await partitionOpenDocument(m, packPath, '');
      return;
    }
  } catch(e) {
    partitionExpressSet(fmt('errorPrefix') + viewerConnText(e), 0, total);
    return;
  }
  const first = await partitionExpressMachine(m);
  if((first && !first.online) || (!first && !m.online)){
    partitionExpressAsleep();
    return;
  }
  partitionExpressSet('This file is first in line. Getting it now.', 0, total);
  // Poll until the file lands: its own document record appearing
  // is the finish line, and the machine job record moves the bar
  // while the machine sends. Leaving the dialog stops the wait;
  // the request stays queued either way.
  while(PTEXP.open && PTEXP.path === packPath && PTEXP.machineId === m.machineId){
    await new Promise(res => setTimeout(res, 900));
    if(!PTEXP.open) return;
    try {
      const meta = await api('/api/partition/document?machineId=' + encodeURIComponent(m.machineId) + '&path=' + encodeURIComponent(packPath));
      if(meta && meta.moveId){
        partitionExpressClose();
        await partitionOpenDocument(m, packPath, meta.moveId);
        return;
      }
    } catch(e) { /* not here yet: keep waiting on the machine */ }
    const hit = await partitionExpressMachine(m);
    if(hit && !hit.online){
      partitionExpressAsleep();
      return;
    }
    if(hit && hit.progress && hit.progress.currentPath === packPath){
      if(!total && hit.progress.totalBytes) total = Number(hit.progress.totalBytes) || 0;
      partitionExpressSet('This file is first in line. Getting it now.', Number(hit.progress.ackedBytes || 0), total);
    }
  }
}
async function partitionOpenCatalogued(m, packPath, moveId){
  // The one open door for a listed file, shared by Access Computer
  // and the Files door: a file that is already here opens at once;
  // a file that has not arrived yet goes first, with its own
  // progress dialog.
  if(moveId){
    await partitionOpenDocument(m, packPath, moveId);
    return;
  }
  await partitionExpressOpenDocument(m, packPath, filesCachedSize(packPath));
}
function filesCachedSize(path){
  if(!VF || !VF.cache) return 0;
  for(const kids of VF.cache.values()){
    const hit = (kids || []).find(c => c.path === path);
    if(hit) return Number(hit.size || 0) || 0;
  }
  return 0;
}
async function partitionOpenDocument(m, packPath, moveId){
  pSetStatus(fmt('partitionOpenDoc') + ': ' + packPath);
  try {
    const r = await api('/api/partition/document/open', { machineId: m.machineId, path: packPath, moveId: moveId || '' });
    if(!r || !r.jobKey) throw new Error('open did not start');
    const end = Date.now() + 120000;
    while(Date.now() < end){
      const st = await api('/api/partition/document/open/status?jobKey=' + encodeURIComponent(r.jobKey));
      if(st && st.state === 'done'){ pSetStatus(fmt('partitionOpenDoc') + ' · ' + (st.localPath || packPath)); return; }
      if(st && st.state === 'failed') throw new Error(st.error || 'open failed');
      await new Promise(res => setTimeout(res, 400));
    }
    throw new Error(fmt('viewerTimedOut'));
  } catch(e) {
    pSetStatus(fmt('errorPrefix') + viewerConnText(e), true);
  }
}
async function partitionStageRecipe(m, recipeId){
  pSetStatus(fmt('partitionRecipeStage', { name: recipeId }));
  try {
    const r = await api('/api/partition/recipe/stage', { machineId: m.machineId, recipeId: recipeId });
    if(r && r.complete){
      pSetStatus(fmt('partitionRecipeLaunch', { name: r.displayName || recipeId }));
      const go = confirm((r.displayName || recipeId) + ' is ready. Open it now?');
      if(go){
        await api('/api/partition/recipe/launch', { machineId: m.machineId, recipeId: recipeId });
        pSetStatus(fmt('partitionRecipeLaunch', { name: r.displayName || recipeId }) + ' · running');
      }
    } else {
      const note = (r && r.incompleteAdminNote) || fmt('partitionRecipeIncomplete');
      const missing = ((r && r.missing) || []).join(', ');
      pSetStatus(note + (missing ? ' · ' + missing : ''), true);
      alert(note + (missing ? '\n\nMissing: ' + missing : ''));
    }
  } catch(e) {
    pSetStatus(fmt('errorPrefix') + viewerConnText(e), true);
  }
}
function partitionIconMenu(m, el){
  const path = el.dataset.ptpath || '';
  if(!path) return;
  const choice = prompt('Access Computer action: type delete or rename', 'rename');
  if(!choice) return;
  if(/^delete$/i.test(choice.trim())){
    if(!confirm(fmt('partitionConfirmDelete'))) return;
    partitionMutate(m, { op: 'delete', path: path, confirmed: true });
  } else if(/^rename$/i.test(choice.trim())){
    const nn = prompt(fmt('partitionRenamePrompt'), (el.textContent || '').trim());
    if(!nn) return;
    if(!confirm(fmt('partitionConfirmRename'))) return;
    partitionMutate(m, { op: 'rename', path: path, newName: nn, confirmed: true });
  }
}
async function partitionMutate(m, body){
  try {
    await api('/api/partition/mutate', Object.assign({ machineId: m.machineId }, body));
    pSetStatus(fmt('partitionMutateDone'));
    await partitionLoadIcons(m);
  } catch(e) {
    pSetStatus(fmt('errorPrefix') + viewerConnText(e), true);
  }
}
async function openPartitionExplorer(m, startPath){
  const wm = document.getElementById('ptwm');
  const body = document.getElementById('ptwmbody');
  if(!wm || !body) return;
  wm.classList.add('open');
  VP.explorerOpen = true;
  // Mount Files chrome INSIDE the WM without wiping the Partition shell.
  // (Older code called renderFilesToolShell which replaced #root and blanked Partition.)
  body.innerHTML = filesToolShellHTML(m);
  const fx = body.querySelector('.fx-app');
  if(fx){
    fx.style.height = '100%';
    const ribbon = fx.querySelector('.fx-ribbon');
    if(ribbon){
      ribbon.querySelectorAll('#ffdownload, #ffupload').forEach(n => { try { n.remove(); } catch(e) {} });
      const openBtn = document.createElement('button');
      openBtn.className = 'ghost btn-sm'; openBtn.id = 'ptfxopen'; openBtn.textContent = fmt('partitionOpenDoc');
      const delBtn = document.createElement('button');
      delBtn.className = 'ghost btn-sm'; delBtn.id = 'ptfxdel'; delBtn.textContent = fmt('partitionDelete');
      const renBtn = document.createElement('button');
      renBtn.className = 'ghost btn-sm'; renBtn.id = 'ptfxren'; renBtn.textContent = fmt('partitionRename');
      ribbon.appendChild(openBtn); ribbon.appendChild(delBtn); ribbon.appendChild(renBtn);
    }
    // Footer Host download/upload controls stay out of Partition.
    const foot = fx.querySelector('.fx-footer');
    if(foot) foot.remove();
    const hub = body.querySelector('#ffclosehub');
    if(hub){ hub.textContent = 'Close'; hub.onclick = () => { wm.classList.remove('open'); VP.explorerOpen = false; }; }
  }
  VF.machine = m; VF.backend = 'partition'; VF.checked = new Map(); VF.cache = new Map(); VF.pages = new Map(); VF.pending = null; VF.path = ''; VF.history = []; VF.forward = []; VF.focusPath = '';
  const back = body.querySelector('#ffback'); if(back) back.onclick = () => filesGoBack();
  const fwd = body.querySelector('#ffforward'); if(fwd) fwd.onclick = () => filesGoForward();
  const up = body.querySelector('#ffup'); if(up) up.onclick = () => filesGoUp();
  const go = body.querySelector('#ffgo'); if(go) go.onclick = () => filesGoAddress();
  const ref = body.querySelector('#ffrefresh'); if(ref) ref.onclick = () => navigateFiles(VF.path || '', { refresh: true });
  const openBtn = body.querySelector('#ptfxopen');
  if(openBtn) openBtn.onclick = () => {
    const path = VF.focusPath || '';
    if(!path){ pSetStatus(fmt('filesNoneSelected'), true); return; }
    const kids = VF.cache.get(VF.path) || [];
    const hit = kids.find(c => c.path === path);
    partitionOpenCatalogued(m, path, (hit && hit.moveId) || '');
  };
  const delBtn = body.querySelector('#ptfxdel');
  if(delBtn) delBtn.onclick = () => {
    const path = VF.focusPath || '';
    if(!path){ pSetStatus(fmt('filesNoneSelected'), true); return; }
    if(!confirm(fmt('partitionConfirmDelete'))) return;
    partitionMutate(m, { op: 'delete', path: path, confirmed: true }).then(() => navigateFiles(VF.path || '', { refresh: true }));
  };
  const renBtn = body.querySelector('#ptfxren');
  if(renBtn) renBtn.onclick = () => {
    const path = VF.focusPath || '';
    if(!path){ pSetStatus(fmt('filesNoneSelected'), true); return; }
    const base = path.split('/').pop();
    const nn = prompt(fmt('partitionRenamePrompt'), base);
    if(!nn) return;
    if(!confirm(fmt('partitionConfirmRename'))) return;
    partitionMutate(m, { op: 'rename', path: path, newName: nn, confirmed: true }).then(() => navigateFiles(VF.path || '', { refresh: true }));
  };
  wireFilesChrome();
  await navigateFiles(startPath || FX_HOME, { replace: true });
}

boot().catch(e => { document.getElementById('root').textContent = fmt('errorPrefix') + e.message; });

</script></body></html>`

// uiHandler serves the page with every token filled from config:
// brand, colours, all message strings and the poll interval. Nothing
// user-facing is hardcoded in the page itself. The shell identity
// (title, wordmark, tagline, intro) comes from ShellBrand, so each
// role speaks in its own voice: the Viewer is not named Mover.
func (a *app) uiHandler(w http.ResponseWriter, r *http.Request) {
	msgJSON, _ := json.Marshal(a.cfg.Messages)
	shell := a.cfg.ShellBrand()
	pairs := []string{
		"%%BRAND_NAME%%", shell.Name,
		"%%BRAND_TAGLINE%%", shell.Tagline,
		"%%BRAND_BIO%%", shell.Bio,
		"%%BRAND_PRIMARY%%", a.cfg.Brand.PrimaryColor,
		"%%BRAND_SUCCESS_BG%%", a.cfg.Brand.SuccessBackground,
		"%%BRAND_SUCCESS_COLOR%%", a.cfg.Brand.SuccessColor,
		"%%ICON_DATA%%", iconDataURI,
		"%%MESSAGES_JSON%%", string(msgJSON),
		"%%UIPOLLMS%%", itoa(a.cfg.App.UIPollMs),
	}
	for k, v := range a.cfg.Messages {
		pairs = append(pairs, "%%MSG_"+strings.ToUpper(k)+"%%", v)
	}
	html := strings.NewReplacer(pairs...).Replace(uiHTML)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(html))
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	if neg {
		return "-" + string(digits)
	}
	return string(digits)
}
