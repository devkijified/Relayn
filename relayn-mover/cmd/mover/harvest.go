package main

// The Host-side browser harvest (Door 1, owner-approved
// 2026-10-31: "i want host doing it... since it will be
// encrypted, it shouldn't be a biggie").
//
// The road, end to end: a machine is ARMED for this road in its
// session-auto arm state (hostHarvest, default OFF). When a
// sign-in request is pending for such a machine, the Viewer
// queues the signed "browser-session" command. The Host service
// (SYSTEM) cannot open a user's DPAPI seal in its own context,
// so it births a short-lived worker ("session-harvest-worker")
// inside the signed-in user's session: the worker runs as that
// user, unprotects Chrome's Local State key with
// CryptUnprotectData in the user context, reads a COPY of each
// profile's Cookies store (copy-first, a running Chrome is
// never locked) and decrypts the v10 AES-256-GCM values, then
// seals the jar into the SAME v3 envelope the Relayn extension
// produces ({v:2, server, id, key}, the ciphertext uploaded to
// /api/share) and leaves it in a one-shot hand-back file in the
// Host home. The service deletes the hand-back after posting
// the envelope to the standing session-envelope route, success
// or failure, and logs every harvest to the Host log: time,
// profile, cookie count, and the cookie classes it could not
// read (app-bound v20 values are named counts, never silently
// skipped, never pretended read).
//
// History and Bookmarks are not read by the worker at all: it
// only names their pack paths, and they ride the standing
// fetch lane like any other file.

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// harvestCookie is one cookie in the sealed jar, in the exact
// shape the extension's importer consumes.
type harvestCookie struct {
	Name           string `json:"name"`
	Value          string `json:"value"`
	Domain         string `json:"domain"`
	HostOnly       bool   `json:"hostOnly"`
	Path           string `json:"path"`
	Secure         bool   `json:"secure"`
	HTTPOnly       bool   `json:"httpOnly"`
	ExpirationDate int64  `json:"expirationDate,omitempty"`
	SameSite       string `json:"sameSite,omitempty"`
}

// harvestProfileReport is one profile's harvest outcome, for
// the hand-back, the command result and the Host log alike.
type harvestProfileReport struct {
	Profile    string `json:"profile"`
	Cookies    int    `json:"cookies"`
	Unreadable int    `json:"unreadable"`
	AppBound   int    `json:"appBound"`
	Error      string `json:"error,omitempty"`
}

// harvestJob is the worker's work order, written by the service
// into the Host home.
type harvestJob struct {
	Server       string `json:"server"`
	ProfileDir   string `json:"profileDir"`
	HandbackPath string `json:"handbackPath"`
}

// harvestHandback is what the worker leaves behind: the sealed
// envelope (nil when nothing could be sealed), the counts, the
// History and Bookmarks pack paths, and any whole-harvest error.
type harvestHandback struct {
	Envelope   map[string]any         `json:"envelope"`
	Cookies    int                    `json:"cookies"`
	Unreadable int                    `json:"unreadable"`
	AppBound   int                    `json:"appBound"`
	Profiles   []harvestProfileReport `json:"profiles"`
	Files      []string               `json:"files"`
	Error      string                 `json:"error,omitempty"`
}

// chromeEpochOffsetMicros converts Chrome's expires_utc
// (microseconds since 1601-01-01) to a Unix second count.
// Zero or past values yield 0 (a session cookie to the
// importer, which omits the field).
func chromeExpiryUnix(expiresUTCMicros int64) int64 {
	const epochDeltaMicros = int64(11644473600000000)
	if expiresUTCMicros <= epochDeltaMicros {
		return 0
	}
	return (expiresUTCMicros - epochDeltaMicros) / 1000000
}

// decryptV10Cookie opens one Chrome v10 cookie value with the
// unprotected os_crypt key: "v10" || 12-byte nonce ||
// AES-256-GCM ciphertext and tag.
func decryptV10Cookie(key, blob []byte) (string, error) {
	if len(blob) < 3+12+16 {
		return "", fmt.Errorf("v10 value too short")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	plain, err := gcm.Open(nil, blob[3:15], blob[15:], nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// encryptV10Cookie seals a plaintext value the same way Chrome
// does; the tests build synthetic stores with it.
func encryptV10Cookie(key []byte, plaintext string) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, 12)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	out := []byte("v10")
	out = append(out, nonce...)
	out = gcm.Seal(out, nonce, []byte(plaintext), nil)
	return out, nil
}

// sealSessionEnvelope packs the jar payload and uploads the
// ciphertext to the share lane, returning the {v:2, server,
// id, key} envelope in the exact shape the extension's
// importer (and so the Viewer take and the EXT take) parses.
func sealSessionEnvelope(server string, payload map[string]any, cookieCount, siteCount int) (map[string]any, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	nonce := make([]byte, 12)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	plain, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	sealed := gcm.Seal(nil, nonce, plain, nil)
	blob := map[string]string{
		"iv":   base64.StdEncoding.EncodeToString(nonce),
		"data": base64.StdEncoding.EncodeToString(sealed),
	}
	upBody, err := json.Marshal(map[string]any{
		"blob": blob, "cookieCount": cookieCount, "siteCount": siteCount,
	})
	if err != nil {
		return nil, err
	}
	server = strings.TrimRight(server, "/")
	resp, err := http.Post(server+"/api/share", "application/json", bytes.NewReader(upBody))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 200))
		return nil, fmt.Errorf("the share upload answered %d: %s", resp.StatusCode, strings.TrimSpace(string(snippet)))
	}
	var up struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&up); err != nil || up.ID == "" {
		return nil, fmt.Errorf("the share upload answer could not be read")
	}
	return map[string]any{
		"v":      2,
		"server": server,
		"id":     up.ID,
		"key":    base64.StdEncoding.EncodeToString(key),
	}, nil
}

// buildSessionPayload makes the v3 payload the importer opens:
// the cookie jar, and the empty companions of the shape.
func buildSessionPayload(cookies []harvestCookie) map[string]any {
	if cookies == nil {
		cookies = []harvestCookie{}
	}
	return map[string]any{
		"v":            3,
		"cookies":      cookies,
		"localStorage": map[string]any{},
		"history":      []any{},
		"indexedDB":    map[string]any{},
		"exportedAt":   time.Now().UTC().Format(time.RFC3339),
	}
}

// countCookieSites counts distinct registrable-ish domains for
// the share upload's site count (the importer does not gate on
// it; it is the shape the extension sends).
func countCookieSites(cookies []harvestCookie) int {
	seen := map[string]bool{}
	for _, c := range cookies {
		seen[strings.TrimPrefix(c.Domain, ".")] = true
	}
	return len(seen)
}

// runHarvestWorker is the session-harvest-worker subcommand: it
// reads its job, does the in-session harvest, seals what it
// read, and writes the hand-back. It holds nothing afterwards.
func runHarvestWorker(jobPath string) int {
	raw, err := os.ReadFile(jobPath)
	if err != nil {
		return 1
	}
	var job harvestJob
	if err := json.Unmarshal(raw, &job); err != nil || job.HandbackPath == "" {
		return 1
	}
	hb := harvestInSession(job)
	out, err := json.Marshal(hb)
	if err != nil {
		return 1
	}
	if err := os.WriteFile(job.HandbackPath, out, 0o600); err != nil {
		return 1
	}
	return 0
}

// harvestInSession is the worker's whole job, written against
// the platform seams (harvest_windows.go / harvest_other.go):
// find the profile's User Data, unprotect the os_crypt key in
// this user's context, read every profile's cookies, and seal.
func harvestInSession(job harvestJob) harvestHandback {
	hb := harvestHandback{Profiles: []harvestProfileReport{}, Files: []string{}}
	userData := filepath.Join(job.ProfileDir, "AppData", "Local", "Google", "Chrome", "User Data")
	key, err := chromeOscryptKey(userData)
	if err != nil {
		hb.Error = "Chrome's sign-in key could not be opened on this machine: " + err.Error()
		return hb
	}
	profiles := chromeProfileDirs(userData)
	if len(profiles) == 0 {
		hb.Error = "no Chrome profile was found on this machine"
		return hb
	}
	var jar []harvestCookie
	for _, name := range profiles {
		rep := harvestProfileReport{Profile: name}
		cookies, unreadable, appBound, perr := readProfileCookies(userData, name, key)
		if perr != nil {
			rep.Error = perr.Error()
		}
		rep.Cookies = len(cookies)
		rep.Unreadable = unreadable
		rep.AppBound = appBound
		jar = append(jar, cookies...)
		hb.Cookies += len(cookies)
		hb.Unreadable += unreadable
		hb.AppBound += appBound
		hb.Profiles = append(hb.Profiles, rep)
		for _, f := range []string{"History", "Bookmarks"} {
			hb.Files = append(hb.Files, "appData/Local/Google/Chrome/User Data/"+name+"/"+f)
		}
	}
	if len(jar) == 0 && hb.Error == "" {
		hb.Error = "no readable cookies were found in any Chrome profile"
		return hb
	}
	env, err := sealSessionEnvelope(job.Server, buildSessionPayload(jar), len(jar), countCookieSites(jar))
	if err != nil {
		hb.Error = "the sealed sign-ins could not be sent: " + err.Error()
		return hb
	}
	hb.Envelope = env
	return hb
}

// chromeProfileDirs lists the User Data profile folders the
// harvest reads: Default, the numbered profiles, Guest.
func chromeProfileDirs(userData string) []string {
	entries, err := os.ReadDir(userData)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		n := e.Name()
		if n == "Default" || n == "Guest Profile" || strings.HasPrefix(n, "Profile ") {
			names = append(names, n)
		}
	}
	return names
}

// chromeOscryptKey reads the Local State file and unprotects
// its os_crypt key in the CALLER's context (the worker runs as
// the profile's user, which is the whole point of the birth).
// dpapiUnprotect is the platform seam and a test substitute
// point.
var dpapiUnprotect = platformDPAPIUnprotect

func chromeOscryptKey(userData string) ([]byte, error) {
	raw, err := os.ReadFile(filepath.Join(userData, "Local State"))
	if err != nil {
		return nil, err
	}
	var ls struct {
		Oscrypt struct {
			EncryptedKey string `json:"encrypted_key"`
		} `json:"os_crypt"`
	}
	if err := json.Unmarshal(raw, &ls); err != nil {
		return nil, err
	}
	blob, err := base64.StdEncoding.DecodeString(ls.Oscrypt.EncryptedKey)
	if err != nil {
		return nil, err
	}
	if len(blob) <= 5 || string(blob[:5]) != "DPAPI" {
		return nil, fmt.Errorf("the Local State key is not DPAPI-sealed")
	}
	key, err := dpapiUnprotect(blob[5:])
	if err != nil {
		return nil, err
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("the unprotected key has the wrong length")
	}
	return key, nil
}

// readProfileCookies reads one profile's Cookies store from a
// COPY (the original is never opened, so a running Chrome is
// never locked or disturbed) and decrypts its values.
func readProfileCookies(userData, profile string, key []byte) (cookies []harvestCookie, unreadable, appBound int, err error) {
	dir := filepath.Join(userData, profile)
	src := filepath.Join(dir, "Network", "Cookies")
	if _, serr := os.Stat(src); serr != nil {
		src = filepath.Join(dir, "Cookies")
	}
	tmp, err := os.CreateTemp("", "relayn-cookies-*.db")
	if err != nil {
		return nil, 0, 0, err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	raw, err := os.ReadFile(src)
	if err != nil {
		tmp.Close()
		return nil, 0, 0, fmt.Errorf("the profile's cookie store could not be copied: %w", err)
	}
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return nil, 0, 0, err
	}
	tmp.Close()
	db, err := openSQLite(tmpPath)
	if err != nil {
		return nil, 0, 0, err
	}
	rootPage, columns, err := db.tableInfo("cookies")
	if err != nil {
		return nil, 0, 0, err
	}
	col := func(name string) int {
		for i, c := range columns {
			if strings.EqualFold(c, name) {
				return i
			}
		}
		return -1
	}
	iHost, iName, iValue, iEnc, iPath, iExp, iSecure, iHTTP, iSame := col("host_key"), col("name"), col("value"), col("encrypted_value"), col("path"), col("expires_utc"), col("is_secure"), col("is_httponly"), col("samesite")
	if iHost < 0 || iName < 0 || iEnc < 0 {
		return nil, 0, 0, fmt.Errorf("the cookie store does not carry the columns the harvest reads")
	}
	text := func(vals []sqliteValue, i int) string {
		if i < 0 || i >= len(vals) {
			return ""
		}
		switch v := vals[i].(type) {
		case string:
			return v
		case []byte:
			return string(v)
		}
		return ""
	}
	num := func(vals []sqliteValue, i int) int64 {
		if i < 0 || i >= len(vals) {
			return 0
		}
		if v, ok := vals[i].(int64); ok {
			return v
		}
		return 0
	}
	blob := func(vals []sqliteValue, i int) []byte {
		if i < 0 || i >= len(vals) {
			return nil
		}
		if v, ok := vals[i].([]byte); ok {
			return v
		}
		if v, ok := vals[i].(string); ok {
			return []byte(v)
		}
		return nil
	}
	err = db.walkTable(rootPage, func(_ int64, vals []sqliteValue) error {
		host := text(vals, iHost)
		name := text(vals, iName)
		if name == "" {
			return nil
		}
		value := text(vals, iValue)
		if value == "" {
			enc := blob(vals, iEnc)
			switch {
			case len(enc) == 0:
				value = ""
			case string(enc[:minInt(3, len(enc))]) == "v10":
				v, derr := decryptV10Cookie(key, enc)
				if derr != nil {
					unreadable++
					return nil
				}
				value = v
			case string(enc[:minInt(3, len(enc))]) == "v20":
				// App-bound encryption: this road cannot open
				// these, and the count says so, by name.
				appBound++
				unreadable++
				return nil
			default:
				plain, derr := dpapiUnprotect(enc)
				if derr != nil {
					unreadable++
					return nil
				}
				value = string(plain)
			}
		}
		c := harvestCookie{
			Name:     name,
			Value:    value,
			Domain:   host,
			HostOnly: !strings.HasPrefix(host, "."),
			Path:     text(vals, iPath),
			Secure:   num(vals, iSecure) != 0,
			HTTPOnly: num(vals, iHTTP) != 0,
		}
		if c.Path == "" {
			c.Path = "/"
		}
		if exp := chromeExpiryUnix(num(vals, iExp)); exp > 0 {
			c.ExpirationDate = exp
		}
		switch num(vals, iSame) {
		case 0:
			c.SameSite = "no_restriction"
		case 1:
			c.SameSite = "lax"
		case 2:
			c.SameSite = "strict"
		}
		cookies = append(cookies, c)
		return nil
	})
	if err != nil {
		return nil, 0, 0, err
	}
	return cookies, unreadable, appBound, nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// ---------- the engine side ----------

// apiPartitionSessionArmState reads this machine's session arm
// state (armed, hostHarvest) from the cloud, through the
// machine channel (the account and any bound admin key ride
// along; the partition door's guard accepts them).
func (r *hlRunner) cloudArmState() (armed bool, hostHarvest bool, err error) {
	var out struct {
		Armed       bool `json:"armed"`
		HostHarvest bool `json:"hostHarvest"`
	}
	_, err = r.client.do("GET", "/api/partition/"+r.client.machineID+"/session-arm", nil, &out)
	if err != nil {
		return false, false, err
	}
	return out.Armed, out.HostHarvest, nil
}

// execBrowserSession runs one browser-session order: the arm
// gate first (an unarmed machine refuses and NOTHING runs),
// then the in-session worker, then the staged delivery. The
// hand-back file is deleted after the post attempt, success or
// failure, and the harvest is written to the Host log with its
// counts, including the classes that could not be read.
func (r *hlRunner) execBrowserSession(cmd hlCommand, obj map[string]any) {
	if !verifyCommandSignature(r.client.secret, cmd) {
		log.Printf("headless: browser-session command %s: signature check failed, refused", cmd.ID)
		r.postResult(cmd.ID, map[string]any{"error": "the sign-in harvest order was not properly signed and was refused"})
		return
	}
	requestID := payloadString(obj, "requestId")
	if requestID == "" {
		r.postResult(cmd.ID, map[string]any{"error": "the sign-in harvest order named no session request"})
		return
	}
	armed, hostHarvest, aerr := r.cloudArmState()
	if aerr != nil || !armed || !hostHarvest {
		log.Printf("headless: browser harvest refused for request %s: this machine is not armed for the Host sign-in road (armed=%v hostHarvest=%v err=%v); nothing was read", requestID, armed, hostHarvest, aerr)
		r.postResult(cmd.ID, map[string]any{"error": "this machine is not armed for the Host sign-in road, so nothing was read"})
		return
	}
	_, pick, _, _ := platformSessionTable(r.a.cfg)
	if !pick.Found {
		r.postResult(cmd.ID, map[string]any{"error": "no one is signed in on this machine, so there is no Chrome session to read"})
		return
	}
	home := ""
	for _, p := range headlessProfiles(r.a.cfg) {
		if strings.EqualFold(p.User, pick.Session.User) {
			home = p.Dir
			break
		}
	}
	if home == "" {
		if profs := headlessProfiles(r.a.cfg); len(profs) == 1 {
			home = profs[0].Dir
		}
	}
	if home == "" {
		r.postResult(cmd.ID, map[string]any{"error": "the signed-in profile could not be found on this machine"})
		return
	}
	stateDir := r.stateDir()
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		r.postResult(cmd.ID, map[string]any{"error": "the harvest order could not be prepared"})
		return
	}
	job := harvestJob{
		Server:       strings.TrimRight(r.a.cfg.Server.URL, "/"),
		ProfileDir:   home,
		HandbackPath: filepath.Join(stateDir, "harvest-out.json"),
	}
	jobPath := filepath.Join(stateDir, "harvest-job.json")
	raw, err := json.Marshal(job)
	if err != nil {
		r.postResult(cmd.ID, map[string]any{"error": "the harvest order could not be prepared"})
		return
	}
	if err := os.WriteFile(jobPath, raw, 0o600); err != nil {
		r.postResult(cmd.ID, map[string]any{"error": "the harvest order could not be prepared"})
		return
	}
	defer os.Remove(jobPath)
	spawn := r.spawnHarvest
	if spawn == nil {
		spawn = platformSpawnHarvestWorker
	}
	if err := spawn(jobPath); err != nil {
		log.Printf("headless: browser harvest for request %s: the in-session worker could not run: %v", requestID, err)
		r.postResult(cmd.ID, map[string]any{"error": "the sign-in reader could not be started in the signed-in session"})
		return
	}
	hbRaw, rerr := os.ReadFile(job.HandbackPath)
	// The hand-back is deleted after the posting attempt,
	// success or failure: it holds a live share key.
	defer os.Remove(job.HandbackPath)
	var hb harvestHandback
	if rerr != nil || json.Unmarshal(hbRaw, &hb) != nil {
		log.Printf("headless: browser harvest for request %s: the worker left no readable hand-back", requestID)
		r.postResult(cmd.ID, map[string]any{"error": "the sign-in reader left nothing behind"})
		return
	}
	for _, p := range hb.Profiles {
		line := fmt.Sprintf("headless: browser harvest %s: profile %s: %d cookies read, %d unreadable (app-bound v20: %d)",
			time.Now().UTC().Format(time.RFC3339), p.Profile, p.Cookies, p.Unreadable, p.AppBound)
		if p.Error != "" {
			line += ": " + p.Error
		}
		log.Print(line)
	}
	log.Printf("headless: browser harvest: %d cookies sealed from %d profiles, %d unreadable (app-bound v20: %d)",
		hb.Cookies, len(hb.Profiles), hb.Unreadable, hb.AppBound)
	if hb.Error != "" || hb.Envelope == nil {
		msg := hb.Error
		if msg == "" {
			msg = "the harvest sealed nothing"
		}
		r.postResult(cmd.ID, map[string]any{"error": msg})
		return
	}
	_, perr := r.client.do("POST", "/api/partition/"+r.client.machineID+"/session-envelope",
		map[string]any{"requestId": requestID, "envelope": hb.Envelope}, nil)
	if perr != nil {
		log.Printf("headless: browser harvest for request %s: staging the sealed sign-ins failed: %v", requestID, perr)
		r.postResult(cmd.ID, map[string]any{"error": "the sealed sign-ins could not be delivered"})
		return
	}
	r.postResult(cmd.ID, map[string]any{
		"requestId":  requestID,
		"cookies":    hb.Cookies,
		"unreadable": hb.Unreadable,
		"appBound":   hb.AppBound,
		"profiles":   hb.Profiles,
		"files":      hb.Files,
	})
}
