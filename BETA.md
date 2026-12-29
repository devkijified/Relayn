# Relayn Host BETA

## Laptop proof (do this first)

The beta Host binary is `dist-beta/RelaynHostBeta.exe`, role `host`, stamp `202612291930`, label BETA. It is not live stamp `202611291612`.

Double-click only. If you see Relayn Mover UI, or you are asked to run plant commands, you have the wrong build — discard it.

On KIJITECH or KING-MUYI, double-click `RelaynHostBeta.exe`. If Windows asks, click Allow once. The binary plants itself as service `RelaynHostBeta` at `%ProgramData%\Relayn\HostBeta\RelaynHostBeta.exe` and exits. It does not open Mover UI. It does not replace `%ProgramData%\Relayn\Host\RelaynHost.exe`. `--plant-silent` is refused on this BETA binary.

The beta Host reuses the live Host `machine.json` and does not re-enroll, so the live secret stays valid. It refuses `relayn.evanceo.online`.

The planted Host talks to `http://127.0.0.1:8788`, so the BETA cloud must run on that same laptop.

Download and double-click:
`dist-beta/RelaynBetaCloud-windows.zip`

Unzip, then double-click `RelaynBetaCloud.exe` or `start-beta-cloud.bat`. It listens on `127.0.0.1:8788`, writes `beta-data` beside the exe, refuses port 4000, and opens `http://127.0.0.1:8788/beta`. When HostBeta connects, that page opens the Viewer for the real machine id. No fake preview machine is required.

Viewer URL pattern:
`http://127.0.0.1:8788/mover/console/backstage/<machineId>?key=beta-console-key&accountId=<accountId>`

Start a beta cloud on a machine the laptop can reach:

```bash
bash scripts/beta-backstage-preview.sh
```

Then from a desktop browser open the printed Viewer URL and:

1. Open the private session.
2. Click and type inside it.
3. On the laptop, confirm the Default glass cursor did not move and the private desktop is not visible.

Phone Viewer polish is not part of this laptop proof.

Rebuild on Windows or Linux:

```bash
bash scripts/build-beta-host.sh
```

# Relayn Backstage BETA cloud preview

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
