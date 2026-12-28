package main

// dcloud upgrade [version]: replaces this dcloud with the latest release (or the version given) from GitHub releases, checked against the
// release's checksums.txt, the same files the install script uses. A Homebrew install is upgraded by Homebrew (brew upgrade dcloud), so
// upgrade says so instead of replacing a file brew owns.
//
// The upgrade reminder: once an hour at most, dcloud looks up the latest release beside a command (a 3 s budget) and remembers it in
// <config dir>/dcloud/update-check.json. While that release is newer than this dcloud, one quiet line on stderr says so after every 5th to
// 7th command (a new random count each time). Only for a person at a terminal: never with --json, in a pipe, in agent mode, in CI or with
// DCLOUD_NO_UPDATE_CHECK=1.

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/DispraLabs/dispra-cli/internal/out"
)

const releasesURL = "https://github.com/DispraLabs/dispra-cli/releases"

// releaseBase is where release files are fetched; tests point it at a local server.
var releaseBase = releasesURL

var httpClient = &http.Client{Timeout: 60 * time.Second}

func upgradeFlags(fs *flag.FlagSet) func(Env, []string) int {
	check := fs.Bool("check", false, "only say whether a newer version exists")
	return func(env Env, args []string) int { return cmdUpgrade(env, args, *check) }
}

func cmdUpgrade(env Env, args []string, checkOnly bool) int {
	if len(args) > 1 {
		return env.P.Refuse(out.Refusal{Status: "refused", Code: "usage", Message: "usage: dcloud upgrade [version] [--check]"})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	want := ""
	if len(args) == 1 {
		want = strings.TrimPrefix(strings.TrimSpace(args[0]), "v")
		if _, ok := parseSemver(want); !ok {
			return env.P.Refuse(out.Refusal{Status: "refused", Code: "invalid_version", Message: "not a version: " + args[0] + " (like 1.0.0)"})
		}
	}
	latest, err := latestRelease(ctx)
	if err != nil {
		return env.P.Refuse(out.Refusal{Status: "refused", Code: "release_lookup_failed", Message: "could not look up the latest release: " + err.Error(),
			Action: "Try again, or download it from " + releasesURL + "/latest"})
	}
	saveUpdateCheck(updateCheck{CheckedAt: time.Now().UTC(), Latest: latest})
	target := want
	if target == "" {
		target = latest
	}
	if checkOnly {
		newer := newerThan(latest, version)
		if env.JSON {
			env.P.Result(map[string]any{"current": version, "latest": latest, "update_available": newer})
		} else if newer {
			env.P.Note("dcloud %s is available (you have %s).\n> Install it: dcloud upgrade", latest, version)
		} else {
			env.P.Done("dcloud %s is the latest.", version)
		}
		return 0
	}
	if target == version {
		if env.JSON {
			env.P.Result(map[string]any{"status": "unchanged", "version": version})
		} else {
			env.P.Done("dcloud %s is already installed.", version)
		}
		return 0
	}
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		return env.P.Refuse(out.Refusal{Status: "refused", Code: "upgrade_failed", Message: "could not find this dcloud's file: " + err.Error()})
	}
	if isHomebrew(exe) {
		action := "Run: brew upgrade dcloud"
		if want != "" && want != latest {
			action = "Homebrew installs the latest version only. For " + want + ", install with the script instead: curl -fsSL https://dispralabs.com/downloads/dcloud-cli.sh | DCLOUD_VERSION=" + want + " sh"
		}
		return env.P.Refuse(out.Refusal{Status: "action_required", Code: "homebrew_install", Message: "this dcloud was installed with Homebrew (" + exe + "), so Homebrew upgrades it", Action: action,
			Extra: map[string]any{"current": version, "target": target}})
	}
	sp := env.P.Spin("Downloading dcloud " + target)
	bin, err := fetchRelease(ctx, target)
	sp.Stop()
	if err != nil {
		return env.P.Refuse(out.Refusal{Status: "refused", Code: "upgrade_failed", Message: "could not download dcloud " + target + ": " + err.Error()})
	}
	if err := replaceExecutable(exe, bin); err != nil {
		r := out.Refusal{Status: "refused", Code: "upgrade_failed", Message: "could not replace " + exe + ": " + err.Error()}
		if errors.Is(err, os.ErrPermission) {
			r.Status, r.Code = "action_required", "permission_denied"
			r.Action = "Run it with sudo (sudo dcloud upgrade), or reinstall with the script: curl -fsSL https://dispralabs.com/downloads/dcloud-cli.sh | sh"
		}
		return env.P.Refuse(r)
	}
	if env.JSON {
		env.P.Result(map[string]any{"status": "upgraded", "from": version, "to": target, "path": exe})
	} else {
		env.P.Done("Upgraded dcloud from %s to %s (%s).", version, target, exe)
	}
	return 0
}

// latestRelease follows releases/latest to its tag (no API call, so no rate limit).
func latestRelease(ctx context.Context) (string, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodHead, releaseBase+"/latest", nil)
	cl := *httpClient
	cl.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := cl.Do(req)
	if err != nil {
		return "", err
	}
	resp.Body.Close()
	loc := resp.Header.Get("Location")
	i := strings.LastIndex(loc, "/tag/")
	if resp.StatusCode/100 != 3 || i < 0 {
		return "", fmt.Errorf("unexpected answer %d", resp.StatusCode)
	}
	v := strings.TrimPrefix(loc[i+len("/tag/"):], "v")
	if _, ok := parseSemver(v); !ok {
		return "", fmt.Errorf("unexpected tag %q", v)
	}
	return v, nil
}

func archiveName() string {
	if runtime.GOOS == "windows" {
		return fmt.Sprintf("dcloud_%s_%s.zip", runtime.GOOS, runtime.GOARCH)
	}
	return fmt.Sprintf("dcloud_%s_%s.tar.gz", runtime.GOOS, runtime.GOARCH)
}

func get(ctx context.Context, url string) ([]byte, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 {
		return nil, errors.New("no such release file (is the version right?)")
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("%s answered %d", url, resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 200<<20))
}

// fetchRelease downloads the archive for this system, checks its sha256 against checksums.txt and returns the dcloud binary inside.
func fetchRelease(ctx context.Context, v string) ([]byte, error) {
	base := releaseBase + "/download/v" + v + "/"
	name := archiveName()
	sums, err := get(ctx, base+"checksums.txt")
	if err != nil {
		return nil, err
	}
	want := ""
	sc := bufio.NewScanner(bytes.NewReader(sums))
	for sc.Scan() {
		if f := strings.Fields(sc.Text()); len(f) == 2 && f[1] == name {
			want = f[0]
		}
	}
	if want == "" {
		return nil, fmt.Errorf("%s is not in the release's checksums.txt", name)
	}
	arc, err := get(ctx, base+name)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(arc)
	if hex.EncodeToString(sum[:]) != want {
		return nil, errors.New("the download does not match checksums.txt")
	}
	return extractBinary(arc, runtime.GOOS == "windows")
}

func extractBinary(arc []byte, isZip bool) ([]byte, error) {
	if isZip {
		zr, err := zip.NewReader(bytes.NewReader(arc), int64(len(arc)))
		if err != nil {
			return nil, err
		}
		for _, f := range zr.File {
			if filepath.Base(f.Name) == "dcloud.exe" {
				rc, err := f.Open()
				if err != nil {
					return nil, err
				}
				defer rc.Close()
				return io.ReadAll(io.LimitReader(rc, 200<<20))
			}
		}
		return nil, errors.New("dcloud.exe is not in the archive")
	}
	gz, err := gzip.NewReader(bytes.NewReader(arc))
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil, errors.New("dcloud is not in the archive")
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag == tar.TypeReg && filepath.Base(h.Name) == "dcloud" {
			return io.ReadAll(io.LimitReader(tr, 200<<20))
		}
	}
}

// replaceExecutable writes the new binary next to the old one and renames it over it, so a failure leaves the old one in place. On
// Windows a running .exe can't be overwritten but can be renamed, so the old one moves aside first.
func replaceExecutable(exe string, bin []byte) error {
	dir := filepath.Dir(exe)
	tmp, err := os.CreateTemp(dir, ".dcloud-upgrade-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(bin); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0o755); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		old := exe + ".old"
		_ = os.Remove(old)
		if err := os.Rename(exe, old); err != nil {
			return err
		}
	}
	return os.Rename(tmpName, exe)
}

func isHomebrew(exe string) bool {
	return strings.Contains(exe, "/Cellar/") || strings.Contains(exe, "/homebrew/") || strings.Contains(exe, "/linuxbrew/")
}

// parseSemver reads "1.2.3" (a "-rc1" style suffix sorts before the release).
func parseSemver(v string) ([4]int, bool) {
	var r [4]int
	core, pre, hasPre := strings.Cut(v, "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return r, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return r, false
		}
		r[i] = n
	}
	r[3] = 1
	if hasPre && pre != "" {
		r[3] = 0
	}
	return r, true
}

// newerThan: is a a higher version than b? A dev build is never told to upgrade.
func newerThan(a, b string) bool {
	x, ok1 := parseSemver(a)
	y, ok2 := parseSemver(b)
	if !ok1 || !ok2 {
		return false
	}
	for i := range x {
		if x[i] != y[i] {
			return x[i] > y[i]
		}
	}
	return false
}

// ---- the upgrade reminder

const (
	updateCheckEvery = time.Hour
	updateRetryAfter = 10 * time.Minute // after a lookup that failed: offline, a command must not wait for it every time
)

type updateCheck struct {
	CheckedAt time.Time `json:"checked_at"` // the last lookup; one that failed counts as older, so the next comes after updateRetryAfter
	Latest    string    `json:"latest"`
	RemindIn  int       `json:"remind_in,omitempty"` // commands left until the reminder; 0 when no count has started
}

// updateCheckPath is a variable so tests use a temporary folder.
var updateCheckPath = func() string {
	d, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(d, "dcloud", "update-check.json")
}

func loadUpdateCheck() updateCheck {
	var u updateCheck
	if p := updateCheckPath(); p != "" {
		if b, err := os.ReadFile(p); err == nil {
			_ = json.Unmarshal(b, &u)
		}
	}
	return u
}

func saveUpdateCheck(u updateCheck) {
	p := updateCheckPath()
	if p == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(p), 0o700)
	b, _ := json.Marshal(u)
	_ = os.WriteFile(p, b, 0o600)
}

// remindAfter is how many commands pass until the next reminder: 5, 6 or 7.
func remindAfter() int { return 5 + rand.IntN(3) }

// upgradeReminder runs beside a person's command and looks up the latest release when the last lookup is old. The returned function is
// called after the command: it waits (up to 3 s) for that lookup, counts the command, and prints the reminder when its turn has come, so
// that it is always below the command's own output.
func upgradeReminder(env Env, cmdName string, w io.Writer) func() {
	if env.JSON || env.AgentMode || !env.P.ErrLook.Fancy || cmdName == "upgrade" || version == "dev" ||
		env.Getenv("DCLOUD_NO_UPDATE_CHECK") != "" || env.Getenv("CI") != "" {
		return func() {}
	}
	var found chan string
	if time.Since(loadUpdateCheck().CheckedAt) >= updateCheckEvery {
		found = make(chan string, 1)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			v, _ := latestRelease(ctx)
			found <- v
		}()
	}
	return func() {
		before := loadUpdateCheck() // read now: another dcloud may have counted while this command ran
		u := before
		if found != nil {
			u.CheckedAt = time.Now().UTC().Add(updateRetryAfter - updateCheckEvery)
			select {
			case v := <-found:
				if v != "" {
					u.Latest, u.CheckedAt = v, time.Now().UTC()
				}
			case <-time.After(3 * time.Second):
			}
		}
		remind := false
		if !newerThan(u.Latest, version) {
			u.RemindIn = 0
		} else {
			if u.RemindIn < 1 {
				u.RemindIn = remindAfter()
			}
			if u.RemindIn--; u.RemindIn == 0 {
				remind = true
				u.RemindIn = remindAfter()
			}
		}
		if u != before {
			saveUpdateCheck(u)
		}
		if remind {
			l := env.P.ErrLook
			fmt.Fprintf(w, "\n%s %s %s\n", l.Dim(fmt.Sprintf("✦ A new dcloud is out: %s (you're on %s). Run", u.Latest, version)),
				l.Cyan(upgradeCommand()), l.Dim("to get the latest features and fixes."))
		}
	}
}

// upgradeCommand is what upgrades this dcloud: Homebrew upgrades the one it installed.
func upgradeCommand() string {
	if exe, err := os.Executable(); err == nil {
		if exe, err = filepath.EvalSymlinks(exe); err == nil && isHomebrew(exe) {
			return "brew upgrade dcloud"
		}
	}
	return "dcloud upgrade"
}
