# RelaynBackstage

Private-session remote control helper for Relayn. This is the Host half of the `backstage-*` lane.

The person at the laptop keeps the Default glass. This helper creates `WinSta0\RelaynBackstage`, captures it with PrintWindow, and posts mouse and key messages onto that desktop only. It does not call SwitchDesktop, SendInput, or SetCursorPos.

## Build

```bash
cd host/backstage
go test ./...
GOOS=windows GOARCH=amd64 go build -o RelaynBackstage.exe ./cmd/relayn-backstage
```

## Plant (Windows, once, elevated)

The existing Host must already be enrolled. This helper reuses `%ProgramData%\Relayn\Host\headless\machine.json` and the Host `config.json`.

```bat
RelaynBackstage.exe plant-silent
```

That copies the binary to `%ProgramData%\Relayn\Backstage\RelaynBackstage.exe` and installs the LocalSystem service `RelaynBackstage` with automatic start. No UAC, Defender, secure-desktop, or signature changes.

## On-Host proof (after the owner stamps a deploy)

1. Host online (KIJITECH or KING-MUYI), helper service running.
2. Viewer on another network, or a phone on cellular, opens `/mover/console/backstage/<machineId>`.
3. Click, drag, and type inside the private session.
4. Press Admin task: `cmd.exe /c whoami` launches elevated in the private session with no UAC prompt.
5. On the Host, log `GetCursorPos` before and after. The Default glass cursor must not move, and nothing from the session may show on the real screen.
6. Repeat while the laptop is on a phone hotspot. Record latency from click to frame change.

UAC exception: a secure-desktop prompt raised by the local user still appears on the real dimmed screen. This helper cannot answer that prompt invisibly.
