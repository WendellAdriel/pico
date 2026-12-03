// Package selfupdate replaces Pico's own binary with a release from GitHub, keeps backups to roll back
// to, and remembers the update channel. It never touches Composer's PHAR or Composer's files.
package selfupdate

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/release"
	"github.com/WendellAdriel/pico/internal/transport"
)

// API is GitHub's API for Pico's repository.
const API = "https://api.github.com/repos/" + release.Repository

// The channels: stable takes full releases only, preview also takes GitHub pre-releases.
const (
	Stable  = "stable"
	Preview = "preview"
)

const checksumsFile = "checksums.txt"

// ErrNoBackup is a rollback without a backup to restore.
var ErrNoBackup = errors.New("no backup to roll back to")

// HTTP is the part of transport.Downloader the updater uses.
type HTTP interface {
	Get(ctx context.Context, url string, opts transport.Options) (*transport.Response, error)
	Copy(ctx context.Context, url, to string, opts transport.Options) (*transport.Response, error)
}

// Updater finds, downloads and installs Pico's releases.
type Updater struct {
	HTTP HTTP
	// API is the repository's GitHub API, API outside tests.
	API string
	// Dir is Pico's folder in data-dir: the channel file and the backups.
	Dir string
	// Asset is this platform's binary in a release, such as pico_linux_amd64.
	Asset string
}

// Release is a published release with its files by name.
type Release struct {
	Tag        string
	Prerelease bool
	Files      map[string]File
}

type File struct {
	URL  string
	Size int64
}

// Binary is the release's file for this platform.
func (u *Updater) Binary(r Release) (File, bool) {
	f, ok := r.Files[u.Asset]
	return f, ok
}

// Releases lists the published releases with a Pico tag, newest first. Drafts are left out.
func (u *Updater) Releases(ctx context.Context) ([]Release, error) {
	response, err := u.HTTP.Get(ctx, u.API+"/releases?per_page=100", transport.Options{NoAuthRetry: true})
	if err != nil {
		return nil, err
	}
	var listed []struct {
		Tag        string `json:"tag_name"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
		Assets     []struct {
			Name string `json:"name"`
			Size int64  `json:"size"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(response.Body, &listed); err != nil {
		return nil, fmt.Errorf("could not read Pico's releases from GitHub: %w", err)
	}
	var releases []Release
	for _, r := range listed {
		if r.Draft || !release.ValidVersion(r.Tag) {
			continue
		}
		files := map[string]File{}
		for _, a := range r.Assets {
			files[a.Name] = File{URL: a.URL, Size: a.Size}
		}
		releases = append(releases, Release{Tag: r.Tag, Prerelease: r.Prerelease || release.Prerelease(r.Tag), Files: files})
	}
	slices.SortFunc(releases, func(a, b Release) int { return release.Compare(b.Tag, a.Tag) })
	return releases, nil
}

// Latest is the newest release of a channel.
func Latest(releases []Release, channel string) (Release, bool) {
	for _, r := range releases {
		if channel == Preview || !r.Prerelease {
			return r, true
		}
	}
	return Release{}, false
}

// Find is the release with a tag.
func Find(releases []Release, tag string) (Release, bool) {
	for _, r := range releases {
		if r.Tag == tag {
			return r, true
		}
	}
	return Release{}, false
}

// ChecksumError is a file whose SHA-256 differs from its release's checksums.txt.
type ChecksumError struct {
	File, Want, Got string
}

func (e *ChecksumError) Error() string {
	return fmt.Sprintf("%s does not match checksums.txt: expected %s, got %s", e.File, e.Want, e.Got)
}

// Download copies the release's binary next to target, where it can be renamed over it, and checks it
// against checksums.txt. A file that fails is removed. progress, when set, gets the path being written.
func (u *Updater) Download(ctx context.Context, r Release, target string, progress func(partial string)) (string, error) {
	binary, ok := u.Binary(r)
	if !ok {
		return "", fmt.Errorf("release %s has no %s", r.Tag, u.Asset)
	}
	temp, err := os.CreateTemp(filepath.Dir(target), ".pico-update-*")
	if err != nil {
		return "", err
	}
	file := temp.Name()
	_ = temp.Close()
	if progress != nil {
		progress(transport.PartialPath(file))
	}
	if _, err := u.HTTP.Copy(ctx, binary.URL, file, transport.Options{NoAuthRetry: true}); err != nil {
		_ = os.Remove(file)
		return "", err
	}
	if err := u.Verify(ctx, r, file); err != nil {
		_ = os.Remove(file)
		return "", err
	}
	return file, nil
}

// Verify checks file against the line for this platform's binary in the release's checksums.txt.
func (u *Updater) Verify(ctx context.Context, r Release, file string) error {
	list, ok := r.Files[checksumsFile]
	if !ok {
		return fmt.Errorf("release %s has no %s", r.Tag, checksumsFile)
	}
	response, err := u.HTTP.Get(ctx, list.URL, transport.Options{NoAuthRetry: true, MaxFileSize: 1 << 16})
	if err != nil {
		return err
	}
	want := ""
	scanner := bufio.NewScanner(bytes.NewReader(response.Body))
	for scanner.Scan() {
		if fields := strings.Fields(scanner.Text()); len(fields) == 2 && fields[1] == u.Asset {
			if want != "" {
				return fmt.Errorf("%s of %s lists %s twice", checksumsFile, r.Tag, u.Asset)
			}
			want = strings.ToLower(fields[0])
		}
	}
	if want == "" {
		return fmt.Errorf("%s of %s has no line for %s", checksumsFile, r.Tag, u.Asset)
	}
	got, err := sha256File(file)
	if err != nil {
		return err
	}
	if got != want {
		return &ChecksumError{File: filepath.Base(file), Want: want, Got: got}
	}
	return nil
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path) // #nosec G304 -- a download or backup of Pico's binary.
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	hash := sha256.New()
	if _, err := io.Copy(hash, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// Backup is where the binary of version goes before an update replaces target.
func (u *Updater) Backup(version, target string) string {
	return filepath.Join(u.Dir, version+"-old"+exeSuffix(target))
}

func exeSuffix(target string) string {
	if strings.EqualFold(filepath.Ext(target), ".exe") {
		return ".exe"
	}
	return ""
}

// Backups lists the versions with a backup, oldest first.
func (u *Updater) Backups() []string {
	entries, _ := os.ReadDir(u.Dir)
	var versions []string
	for _, entry := range entries {
		name := strings.TrimSuffix(entry.Name(), ".exe")
		if version, ok := strings.CutSuffix(name, "-old"); ok && entry.Type().IsRegular() && release.ValidVersion(version) {
			versions = append(versions, version)
		}
	}
	slices.SortFunc(versions, release.Compare)
	return versions
}

func (u *Updater) backupFile(version string) string {
	for _, suffix := range []string{"", ".exe"} {
		if path := filepath.Join(u.Dir, version+"-old"+suffix); isFile(path) {
			return path
		}
	}
	return ""
}

// CleanBackups removes every backup but except's and returns the files removed.
func (u *Updater) CleanBackups(except string) ([]string, error) {
	var removed []string
	for _, version := range u.Backups() {
		if version == except {
			continue
		}
		path := u.backupFile(version)
		if err := os.Remove(path); err != nil {
			return removed, err
		}
		removed = append(removed, path)
	}
	return removed, nil
}

// Rollback puts the newest backup in place of target, once its release's checksums.txt confirms it.
// The backup is used up, as Composer's rollback uses its PHAR backup.
func (u *Updater) Rollback(ctx context.Context, target string) (version, backup string, err error) {
	backups := u.Backups()
	if len(backups) == 0 {
		return "", "", ErrNoBackup
	}
	version = backups[len(backups)-1]
	backup = u.backupFile(version)
	releases, err := u.Releases(ctx)
	if err != nil {
		return version, backup, err
	}
	r, ok := Find(releases, version)
	if !ok {
		return version, backup, fmt.Errorf("release %s is not on GitHub, so its backup can't be checked", version)
	}
	if err := u.Verify(ctx, r, backup); err != nil {
		return version, backup, err
	}
	return version, backup, Install(backup, target, "", isWindows(target))
}

func isWindows(target string) bool { return exeSuffix(target) != "" }

// Install puts file in place of target with target's mode, after copying target to backup when backup is
// set. file is removed. On Windows the running target can only be renamed, so it moves to target.old first.
func Install(file, target, backup string, windows bool) error {
	mode := os.FileMode(0o755)
	if info, err := os.Stat(target); err == nil {
		mode = info.Mode().Perm()
	}
	if backup != "" {
		if err := copyFile(target, backup, mode); err != nil {
			return &BackupError{Path: backup, Err: err}
		}
	}
	staged := file
	if filepath.Dir(file) != filepath.Dir(target) {
		temp, err := os.CreateTemp(filepath.Dir(target), ".pico-update-*")
		if err != nil {
			return err
		}
		staged = temp.Name()
		_ = temp.Close()
		if err := copyFile(file, staged, mode); err != nil {
			_ = os.Remove(staged)
			return err
		}
	}
	if err := os.Chmod(staged, mode); err != nil {
		return err
	}
	if windows {
		aside := target + ".old"
		_ = os.Remove(aside)
		if err := os.Rename(target, aside); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := os.Rename(staged, target); err != nil {
		return err
	}
	if staged != file {
		return os.Remove(file)
	}
	return nil
}

// BackupError is a backup that could not be written: the update goes on without a way back.
type BackupError struct {
	Path string
	Err  error
}

func (e *BackupError) Error() string {
	return "could not write the backup " + e.Path + ": " + e.Err.Error()
}
func (e *BackupError) Unwrap() error { return e.Err }

func copyFile(from, to string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	data, err := os.ReadFile(from) // #nosec G304 -- Pico's own binary or its backup.
	if err != nil {
		return err
	}
	return os.WriteFile(to, data, mode) // #nosec G306 G703 -- an executable copy of Pico.
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// Channel is the channel stored by the last --stable or --preview, stable when none was.
func (u *Updater) Channel() string {
	data, _ := os.ReadFile(filepath.Join(u.Dir, "update-channel")) // #nosec G304 -- Pico's own data folder.
	if strings.TrimSpace(string(data)) == Preview {
		return Preview
	}
	return Stable
}

// SetChannel stores the channel for later runs and reports whether it changed.
func (u *Updater) SetChannel(channel string) (bool, error) {
	if u.Channel() == channel && isFile(filepath.Join(u.Dir, "update-channel")) {
		return false, nil
	}
	if err := os.MkdirAll(u.Dir, 0o755); err != nil {
		return false, err
	}
	return true, os.WriteFile(filepath.Join(u.Dir, "update-channel"), []byte(channel+"\n"), 0o644) // #nosec G306 -- a setting, not a secret.
}

// Target is the binary self-update replaces: PICO_SELF_UPDATE_TARGET, or the running executable with
// its links resolved. COMPOSER_SELF_UPDATE_TARGET names Composer's PHAR, so Pico never reads it.
func Target(getenv func(string) (string, bool), executable string) (string, error) {
	if target, ok := getenv("PICO_SELF_UPDATE_TARGET"); ok && target != "" {
		return target, nil
	}
	return filepath.EvalSymlinks(executable)
}

// UnwritableError is a target Pico must not or cannot replace.
type UnwritableError struct {
	Path string
	// Homebrew is set for a binary in Homebrew's Cellar, which brew upgrades.
	Homebrew bool
	Err      error
}

func (e *UnwritableError) Error() string {
	if e.Homebrew {
		return "Pico update failed: " + e.Path + " is managed by Homebrew, run brew upgrade pico"
	}
	return "Pico update failed: the \"" + filepath.Dir(e.Path) + "\" directory used to download the temp file could not be written"
}

// CheckWritable fails before any download when the target's folder can't take the new binary, or when
// a package manager owns the target.
func CheckWritable(target string) error {
	if strings.Contains(filepath.ToSlash(target), "/Cellar/") {
		return &UnwritableError{Path: target, Homebrew: true}
	}
	probe, err := os.CreateTemp(filepath.Dir(target), ".pico-write-*")
	if err != nil {
		return &UnwritableError{Path: target, Err: err}
	}
	_ = probe.Close()
	return os.Remove(probe.Name())
}
