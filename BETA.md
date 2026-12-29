# Relayn Backstage BETA

This beta tests PR #1 only. It does **not** replace live Relayn at
`relayn.evanceo.online`, does **not** overwrite live Host downloads, and
does **not** change stamp `202611291612`.

## What already exists

- Cloud `backstage-*` lane, signed with the machine secret
- Browser Viewer (desktop and phone)
- Separate `RelaynBackstage` helper sketch
- Live `RelaynHost.exe` is unchanged and does **not** poll `backstage-*`

## Start the beta cloud (owner machine, not OVH live)

```bash
pnpm install
bash scripts/beta-backstage-preview.sh
```

Defaults:

- port `8788` (refuses `4000`)
- data dir `./beta-data` (not production data)
- console key `beta-console-key`
- a fake Linux helper so the Viewer can show frames without a Windows Host

Open the printed Viewer URL. On a phone, replace `127.0.0.1` with the
LAN address of the machine running the script. Do not open the live site.

## What you can prove without a Host rebuild

| Check | Without helper | With fake Linux helper | With Windows RelaynBackstage on KIJITECH / KING-MUYI |
| --- | --- | --- | --- |
| Viewer UI, BETA label, phone layout | yes | yes | yes |
| Signed open/input/end mailbox | yes | yes | yes |
| Frames in the Viewer | no | yes (synthetic desktop) | yes, if the helper can create the private desktop |
| Click / drag / type on a real private desktop | no | fake only | needs Windows helper + signed-in session |
| Default glass cursor unchanged | no | fake cursor stays put | proof step on the real laptop |
| Elevated task, no UAC | no | fake only | needs Windows helper running as SYSTEM |
| Live Host `desk-*` / `view-*` / Files | untouched | untouched | leave live Host planted as today |

## KIJITECH and KING-MUYI (no live overwrite)

1. Leave the live Host service and live downloads alone.
2. Run `scripts/beta-backstage-preview.sh` on a machine the phone can reach. Do not point it at OVH.
3. Optional Windows helper, only against the beta URL:

```bat
set RELAYN_BETA=1
set RELAYN_SERVER_URL=http://<beta-host>:8788
RelaynBackstage.exe
```

   The helper reuses the existing Host `machine.json`. `RELAYN_BETA=1` refuses `relayn.evanceo.online`.
4. Open `/mover/console/backstage/<machineId>?key=...&accountId=...` from desktop or phone.
5. Confirm the live site still serves the old console and stamp.

Do not run `plant-silent` against a helper whose server URL is the live cloud.
Do not copy any beta binary over `%ProgramData%\Relayn\Host\RelaynHost.exe`.
