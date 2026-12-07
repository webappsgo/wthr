package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/common/display"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/paths"
	"github.com/webappsgo/wthr/src/updater"
)

// BuildEpoch is the Unix build timestamp injected at link time. The devel
// channel is a single rolling tag that never matches the running version, so
// publish time is compared against this instead.
var BuildEpoch = ""

// GitHubRelease represents a GitHub release
type GitHubRelease struct {
	TagName     string    `json:"tag_name"`
	Name        string    `json:"name"`
	Body        string    `json:"body"`
	PublishedAt time.Time `json:"published_at"`
	Prerelease  bool      `json:"prerelease"`
	Assets      []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
		Size               int64  `json:"size"`
	} `json:"assets"`
}

const (
	githubAPI          = "https://api.github.com/repos/webappsgo/wthr/releases"
	githubReleasesList = githubAPI + "?per_page=100"
	checksumAssetName  = "sha256.txt"
)

// UpdateCommand handles update operations
func UpdateCommand(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("no update command specified. Use: check, yes, or branch {stable|beta|devel}")
	}

	cmd := args[0]

	switch cmd {
	case "--help", "help":
		printUpdateHelp()
		return nil

	case "check":
		branch, err := configuredUpdateBranch()
		if err != nil {
			return err
		}
		return checkForUpdates(branch)

	case "yes":
		branch, err := configuredUpdateBranch()
		if err != nil {
			return err
		}
		return performUpdate(branch)

	case "branch":
		if len(args) < 2 {
			return fmt.Errorf("branch requires a value: stable, beta, or devel")
		}
		if !isValidBranch(args[1]) {
			return fmt.Errorf("invalid branch: %s (use stable, beta, or devel)", args[1])
		}
		if err := config.WriteSetting("server.update.branch", normalizeUpdateBranch(args[1])); err != nil {
			return fmt.Errorf("failed to save update branch: %w", err)
		}
		return nil

	default:
		return fmt.Errorf("unknown update command: %s", cmd)
	}
}

func printUpdateHelp() {
	binaryName := filepath.Base(os.Args[0])
	branch, err := configuredUpdateBranch()
	if err != nil {
		branch = "stable"
	}
	var latest string
	if releases, err := listReleases(); err == nil {
		if release := SelectRelease(releases, branch, Version); release != nil {
			latest = release.TagName
		}
	}
	fmt.Print(updateHelpText(binaryName, Version, branch, latest))
}

func updateHelpText(binaryName, version, branch, latest string) string {
	help := fmt.Sprintf(`Update management:
check                                 - Check for available updates
                                        Compares current version with latest release
yes                                   - Download and install update
                                        Downloads latest release, replaces binary, restarts
branch <name>                         - Switch update branch
                                        stable - Stable releases (default)
                                        beta   - Beta/preview releases
                                        devel  - Devel builds (development)

Examples:
  %s --update check
  %s --update yes
  %s --update branch beta

Current:
  Version:  %s
  Branch:   %s
`, binaryName, binaryName, binaryName, version, branch)
	if latest != "" {
		help += fmt.Sprintf("  Latest:   %s\n", latest)
	}
	return help
}

func configuredUpdateBranch() (string, error) {
	cfg, err := config.CurrentConfig()
	if err != nil {
		return "", fmt.Errorf("failed to load configuration: %w", err)
	}
	branch := normalizeUpdateBranch(cfg.Server.Update.Branch)
	if !isValidBranch(branch) {
		return "stable", nil
	}
	return branch, nil
}

func isValidBranch(branch string) bool {
	switch branch {
	case "stable", "beta", "devel", "daily", "rolling", "dev", "development":
		return true
	}
	return false
}

// normalizeUpdateBranch maps legacy channel names to their canonical values.
func normalizeUpdateBranch(branch string) string {
	switch branch {
	case "daily", "rolling", "dev", "development":
		return "devel"
	default:
		return branch
	}
}

// checkForUpdates checks for available updates
func checkForUpdates(branch string) error {
	fmt.Println(T("cli.update.checking"))

	releases, err := listReleases()
	if err != nil {
		return fmt.Errorf("failed to check releases: %w", err)
	}

	release := SelectRelease(releases, branch, Version)

	fmt.Printf("\n"+T("cli.update.current_version")+"\n", Version)
	fmt.Println()

	if release == nil {
		fmt.Printf(T("cli.update.already_up_to_date")+"\n", display.Emoji("✓", "[OK]"))
		return nil
	}
	line := "cli.update.stable_line"
	switch branch {
	case "beta":
		line = "cli.update.beta_line"
	case "devel":
		line = "cli.update.devel_line"
	}
	fmt.Printf(T(line)+"\n", release.TagName, release.PublishedAt.Format("2006-01-02"))
	fmt.Printf(T("cli.update.update_available")+"\n", display.Emoji("✨", "*"))

	fmt.Println()
	fmt.Println(T("cli.update.to_update_heading"))
	fmt.Println(T("cli.update.hint_yes"))
	fmt.Println(T("cli.update.hint_branch_stable"))
	fmt.Println(T("cli.update.hint_branch_beta"))
	fmt.Println(T("cli.update.hint_branch_devel"))

	return nil
}

// performUpdate performs the actual update
func performUpdate(branch string) error {
	if runtime.GOOS == "windows" && updater.IsWindowsElevated() {
		handled, err := updater.ApplyPendingWindows(paths.GetDataDir(), Version, BuildEpoch)
		if err != nil || handled {
			return err
		}
		handled, err = updater.ApplyStagedWindows(paths.GetDataDir(), Version, BuildEpoch)
		if err != nil || handled {
			return err
		}
	}
	branch = normalizeUpdateBranch(branch)
	if !isValidBranch(branch) {
		return fmt.Errorf("invalid branch: %s (use stable, beta, or devel)", branch)
	}

	fmt.Printf(T("cli.update.updating_to_branch")+"\n", branch)

	releases, err := listReleases()
	if err != nil {
		return fmt.Errorf("failed to fetch releases: %w", err)
	}

	release := SelectRelease(releases, branch, Version)
	if release == nil {
		fmt.Printf(T("cli.update.already_up_to_date")+"\n", display.Emoji("✓", "[OK]"))
		return nil
	}
	return performReleaseUpdate(release)
}

// PerformReleaseUpdate installs a release selected by the caller.
func PerformReleaseUpdate(release *GitHubRelease) error {
	if release == nil {
		return fmt.Errorf("no release selected")
	}
	return performReleaseUpdate(release)
}

func performReleaseUpdate(release *GitHubRelease) error {
	if runtime.GOOS == "windows" {
		if !updater.IsWindowsElevated() {
			return errors.New("windows service updates require an elevated prompt; no update was installed")
		}
		dataDir := paths.GetDataDir()
		if err := StageReleaseUpdate(release, filepath.Join(dataDir, "update")); err != nil {
			return fmt.Errorf("stage Windows update: %w", err)
		}
		if err := updater.PrepareWindowsStage(dataDir); err != nil {
			return fmt.Errorf("prepare Windows staged binary: %w", err)
		}
		return updater.Startup(dataDir, Version, BuildEpoch, true)
	}
	fmt.Printf(T("cli.update.found_version")+"\n", release.TagName)

	assetName := getBinaryName()
	var downloadURL, checksumURL string
	var assetSize int64
	for _, asset := range release.Assets {
		switch asset.Name {
		case assetName:
			downloadURL = asset.BrowserDownloadURL
			assetSize = asset.Size
		case checksumAssetName:
			checksumURL = asset.BrowserDownloadURL
		}
	}

	if downloadURL == "" {
		return fmt.Errorf("no binary found for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	// Checksum verification is mandatory; an unverifiable download is refused
	// rather than installed
	if checksumURL == "" {
		return fmt.Errorf("no %s asset found in release - refusing unverified update", checksumAssetName)
	}

	fmt.Printf(T("cli.update.downloading")+"\n", assetName, float64(assetSize)/(1024*1024))

	tempBase := filepath.Join(os.TempDir(), "webappsgo")
	if err := os.MkdirAll(tempBase, 0755); err != nil {
		return fmt.Errorf("failed to create update temp directory: %w", err)
	}
	tempDir, err := os.MkdirTemp(tempBase, "wthr-")
	if err != nil {
		return fmt.Errorf("failed to create update temp directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(tempDir) }()
	tmpPath := filepath.Join(tempDir, "cli.update.tmp")
	tmpFile, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("failed to create update temp file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("failed to close update temp file: %w", err)
	}

	if err := downloadFile(tmpPath, downloadURL); err != nil {
		return fmt.Errorf("failed to download: %w", err)
	}

	fmt.Println(T("cli.update.verifying_checksum"))
	expectedHash, err := fetchChecksum(checksumURL, assetName)
	if err != nil {
		return fmt.Errorf("checksum verification failed: %w", err)
	}
	if err := verifyChecksum(tmpPath, expectedHash); err != nil {
		return fmt.Errorf("checksum verification failed: %w", err)
	}
	fmt.Printf(T("cli.update.checksum_verified")+"\n", display.Emoji("✓", "[OK]"))

	if runtime.GOOS != "windows" {
		if err := os.Chmod(tmpPath, 0755); err != nil {
			return fmt.Errorf("failed to make executable: %w", err)
		}
	}

	currentPath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("failed to get current binary path: %w", err)
	}
	currentPath, err = filepath.EvalSymlinks(currentPath)
	if err != nil {
		return fmt.Errorf("failed to resolve symlinks: %w", err)
	}

	if err := replaceBinary(currentPath, tmpPath); err != nil {
		if errors.Is(err, os.ErrPermission) {
			return fmt.Errorf("you do not have permission to update %s; ask your admin or move the binary to a writable path", currentPath)
		}
		return fmt.Errorf("failed to replace binary: %w", err)
	}

	fmt.Printf("\n"+T("cli.update.update_successful")+"\n", display.Emoji("✓", "[OK]"))
	fmt.Printf(T("cli.update.new_version")+"\n", release.TagName)
	return restartSelf()
}

// listReleases returns every published release. A 404 from the GitHub API means
// the repository has no releases, which is reported as "no updates available"
// rather than an error.
func listReleases() ([]GitHubRelease, error) {
	return fetchReleases(githubReleasesList)
}

// ScheduledRelease returns the newest release that is both newer than the
// running build and old enough for the configured scheduled deferral window.
func ScheduledRelease(branch, currentVersion string, deferDays int, now time.Time) (*GitHubRelease, error) {
	releases, err := listReleases()
	if err != nil {
		return nil, err
	}
	var currentPublished time.Time
	for i := range releases {
		if sameVersion(releases[i].TagName, currentVersion) {
			currentPublished = releases[i].PublishedAt
		}
	}
	return selectScheduledRelease(releases, branch, deferDays, now, currentPublished), nil
}

func selectScheduledRelease(releases []GitHubRelease, branch string, deferDays int, now, currentPublished time.Time) *GitHubRelease {
	var selected *GitHubRelease
	for i := range releases {
		release := &releases[i]
		if !MatchesBranch(*release, branch) {
			continue
		}
		if release.TagName == "devel" {
			if release.PublishedAt.Unix() <= buildEpoch() {
				continue
			}
		} else if !release.PublishedAt.After(currentPublished) || !IsReleaseEligible(release.PublishedAt, deferDays, now) {
			continue
		}
		if selected == nil || release.PublishedAt.After(selected.PublishedAt) {
			selected = release
		}
	}
	return selected
}

func fetchReleases(url string) ([]GitHubRelease, error) {
	client := &http.Client{Timeout: 30 * time.Second}
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github.v3+json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub API returned status %d", resp.StatusCode)
	}
	if resp.ContentLength > 8<<20 {
		return nil, fmt.Errorf("GitHub API response exceeds 8 MiB")
	}

	var releases []GitHubRelease
	body, err := io.ReadAll(io.LimitReader(resp.Body, (8<<20)+1))
	if err != nil {
		return nil, fmt.Errorf("read GitHub API response: %w", err)
	}
	if len(body) > 8<<20 {
		return nil, fmt.Errorf("GitHub API response exceeds 8 MiB")
	}
	if err := json.Unmarshal(body, &releases); err != nil {
		return nil, err
	}
	return releases, nil
}

// SelectRelease picks the newest release eligible for the given channel, or nil
// when the running version is already current for that channel.
func SelectRelease(releases []GitHubRelease, branch, currentVersion string) *GitHubRelease {
	var newest *GitHubRelease
	var currentPublished time.Time

	for i := range releases {
		r := &releases[i]
		if sameVersion(r.TagName, currentVersion) {
			currentPublished = r.PublishedAt
		}
		if MatchesBranch(*r, branch) && (newest == nil || r.PublishedAt.After(newest.PublishedAt)) {
			newest = r
		}
	}

	if newest == nil {
		return nil
	}
	if newest.TagName == "devel" {
		if newest.PublishedAt.Unix() <= buildEpoch() {
			return nil
		}
		return newest
	}
	if sameVersion(newest.TagName, currentVersion) || !newest.PublishedAt.After(currentPublished) {
		return nil
	}
	return newest
}

// MatchesBranch implements cumulative channels: beta = beta + stable,
// devel = devel + beta + stable. A less-stable channel never leaves the
// installation older than a more-stable one.
func MatchesBranch(r GitHubRelease, branch string) bool {
	branch = normalizeUpdateBranch(branch)
	isDevel := r.TagName == "devel"
	isBeta := strings.HasSuffix(r.TagName, "-beta")
	isStable := !r.Prerelease && !isDevel && !isBeta

	switch branch {
	case "beta":
		return isBeta || isStable
	case "devel":
		return isDevel || isBeta || isStable
	default:
		return isStable
	}
}

// IsReleaseEligible reports whether a release has aged past the defer window.
// It gates the scheduled update_check task only; a manual update always sees
// the true latest release.
func IsReleaseEligible(publishedAt time.Time, deferDays int, now time.Time) bool {
	if deferDays <= 0 {
		return true
	}
	return now.Sub(publishedAt) >= time.Duration(deferDays)*24*time.Hour
}

// buildEpoch returns the link-time build timestamp, or 0 when it was not set.
func buildEpoch() int64 {
	if BuildEpoch == "" {
		return 0
	}
	epoch, err := strconv.ParseInt(BuildEpoch, 10, 64)
	if err != nil {
		return 0
	}
	return epoch
}

func sameVersion(a, b string) bool {
	return strings.TrimPrefix(a, "v") == strings.TrimPrefix(b, "v")
}

// getBinaryName returns the release asset name for the running platform
func getBinaryName() string {
	name := "wthr-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return name
}

// downloadFile downloads a file from URL to local path
func downloadFile(filepath string, url string) error {
	client := &http.Client{Timeout: 5 * time.Minute}
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download failed with status %d", resp.StatusCode)
	}

	out, err := os.Create(filepath)
	if err != nil {
		return err
	}
	defer func() { _ = out.Close() }()

	size := resp.ContentLength
	downloaded := int64(0)
	buf := make([]byte, 32*1024)

	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			_, writeErr := out.Write(buf[:n])
			if writeErr != nil {
				return writeErr
			}
			downloaded += int64(n)

			if size > 0 {
				percent := float64(downloaded) / float64(size) * 100
				fmt.Printf("\r"+T("cli.update.progress"), percent)
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}

	fmt.Println()
	return nil
}

// fetchChecksum reads the release's sha256.txt asset and returns the hash
// recorded for assetName.
func fetchChecksum(checksumURL, assetName string) (string, error) {
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Get(checksumURL)
	if err != nil {
		return "", fmt.Errorf("failed to download checksum: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("checksum file not found (status %d)", resp.StatusCode)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if err != nil {
		return "", fmt.Errorf("failed to read checksum: %w", err)
	}
	if len(data) > 1<<20 {
		return "", fmt.Errorf("checksum file exceeds 1048576 bytes")
	}

	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == assetName {
			return fields[0], nil
		}
	}

	return "", fmt.Errorf("no checksum entry for %s in %s", assetName, checksumAssetName)
}

// verifyChecksum compares the SHA256 of a file against the expected hash
func verifyChecksum(path, expectedHash string) error {
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("failed to open file for checksum: %w", err)
	}
	defer func() { _ = file.Close() }()

	hasher := sha256.New()
	if _, err := io.Copy(hasher, file); err != nil {
		return fmt.Errorf("failed to calculate checksum: %w", err)
	}

	actualChecksum := hex.EncodeToString(hasher.Sum(nil))
	if !strings.EqualFold(actualChecksum, expectedHash) {
		return fmt.Errorf("checksum mismatch: expected %s, got %s", expectedHash, actualChecksum)
	}

	return nil
}

// StageReleaseUpdate downloads and verifies a release into the untrusted update staging area.
func StageReleaseUpdate(release *GitHubRelease, directory string) error {
	if release == nil {
		return errors.New("no release selected")
	}
	if release.PublishedAt.IsZero() {
		return errors.New("release publication time is unavailable")
	}
	if strings.TrimSpace(directory) == "" {
		return errors.New("update staging directory is required")
	}
	failedVersion, err := updater.FailedVersion()
	if err != nil {
		return fmt.Errorf("read failed update version: %w", err)
	}
	if failedVersion == release.TagName {
		return errors.New("this release previously failed and will not be staged again")
	}
	current, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve current executable: %w", err)
	}
	current, err = filepath.EvalSymlinks(current)
	if err != nil {
		return fmt.Errorf("resolve current executable path: %w", err)
	}
	if _, err := os.Lstat(current + ".update-pending.json"); err == nil {
		return errors.New("a prior update is still pending readiness")
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("inspect pending update record: %w", err)
	}
	var downloadURL, checksumURL string
	for _, asset := range release.Assets {
		switch asset.Name {
		case getBinaryName():
			downloadURL = asset.BrowserDownloadURL
		case checksumAssetName:
			checksumURL = asset.BrowserDownloadURL
		}
	}
	if downloadURL == "" || checksumURL == "" {
		return errors.New("release binary or checksum asset is missing")
	}
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return fmt.Errorf("create update staging directory: %w", err)
	}
	info, err := os.Lstat(directory)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("update staging directory is not a real directory")
	}
	if err := os.Chmod(directory, 0o700); err != nil {
		return fmt.Errorf("secure update staging directory: %w", err)
	}
	temp, err := os.CreateTemp(directory, ".wthr-new-*")
	if err != nil {
		return fmt.Errorf("create staged update: %w", err)
	}
	tempPath := temp.Name()
	if err := temp.Close(); err != nil {
		_ = os.Remove(tempPath)
		return err
	}
	defer func() { _ = os.Remove(tempPath) }()
	if err := downloadFile(tempPath, downloadURL); err != nil {
		return fmt.Errorf("download update: %w", err)
	}
	expected, err := fetchChecksum(checksumURL, getBinaryName())
	if err != nil {
		return fmt.Errorf("fetch update checksum: %w", err)
	}
	if err := verifyChecksum(tempPath, expected); err != nil {
		return fmt.Errorf("verify update checksum: %w", err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(tempPath, 0o755); err != nil {
			return fmt.Errorf("set staged update mode: %w", err)
		}
	}
	staged := filepath.Join(directory, "wthr.new")
	if existing, statErr := os.Lstat(staged); statErr == nil {
		if !existing.Mode().IsRegular() || existing.Mode()&os.ModeSymlink != 0 {
			return errors.New("existing staged update is not a regular file")
		}
		if err := os.Remove(staged); err != nil {
			return fmt.Errorf("replace staged update: %w", err)
		}
	} else if !os.IsNotExist(statErr) {
		return fmt.Errorf("inspect staged update: %w", statErr)
	}
	if err := os.Rename(tempPath, staged); err != nil {
		return fmt.Errorf("publish staged update: %w", err)
	}
	if err := writeStagedMetadata(directory, "wthr.new.sha256", []byte(expected+"\n")); err != nil {
		return fmt.Errorf("write staged checksum: %w", err)
	}
	if err := writeStagedMetadata(directory, "wthr.new.version", []byte(release.TagName+"\n")); err != nil {
		return fmt.Errorf("write staged version: %w", err)
	}
	if err := writeStagedMetadata(directory, "wthr.new.published_at", []byte(release.PublishedAt.UTC().Format(time.RFC3339Nano)+"\n")); err != nil {
		return fmt.Errorf("write staged publication time: %w", err)
	}
	return nil
}

// UserInstallAllowed reports whether the running user owns a regular binary
// in a directory where that user can create and replace files.
func UserInstallAllowed() bool {
	executable, err := os.Executable()
	if err != nil {
		return false
	}
	info, err := os.Lstat(executable)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	current, err := user.Current()
	if err != nil {
		return false
	}
	system := reflect.ValueOf(info.Sys())
	if system.Kind() == reflect.Pointer {
		system = system.Elem()
	}
	if !system.IsValid() {
		return false
	}
	owner := system.FieldByName("Uid")
	if !owner.IsValid() || fmt.Sprint(owner.Interface()) != current.Uid {
		return false
	}
	directory, err := os.Stat(filepath.Dir(executable))
	return err == nil && directory.IsDir() && directory.Mode().Perm()&0300 == 0300
}

func writeStagedMetadata(directory, name string, data []byte) error {
	path := filepath.Join(directory, name)
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("existing %s is not a regular file", name)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	temp, err := os.CreateTemp(directory, ".metadata-*")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	defer func() { _ = os.Remove(tempPath) }()
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		return err
	}
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return os.Rename(tempPath, path)
}
