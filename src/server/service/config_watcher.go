package service

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/mode"
)

// ConfigWatcher watches server.yml for changes and triggers reload
type ConfigWatcher struct {
	watcher    *fsnotify.Watcher
	configPath string
	assetsDir  string
	reloadFunc func(*config.AppConfig) error
	stopChan   chan struct{}
	doneChan   chan struct{}
	stopOnce   sync.Once
	mu         sync.Mutex
	started    bool
	stopErr    error
}

// NewConfigWatcher creates a new config file watcher
func NewConfigWatcher(configPath string, reloadFunc func(*config.AppConfig) error) (*ConfigWatcher, error) {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}

	return &ConfigWatcher{
		watcher:    watcher,
		configPath: configPath,
		assetsDir:  config.AssetsDir(),
		reloadFunc: reloadFunc,
		stopChan:   make(chan struct{}),
		doneChan:   make(chan struct{}),
	}, nil
}

// StartConfigWatcher begins watching the config file for changes
func (cw *ConfigWatcher) StartConfigWatcher() error {
	cw.mu.Lock()
	if cw.started {
		cw.mu.Unlock()
		return fmt.Errorf("configuration watcher already started")
	}
	cw.started = true
	cw.mu.Unlock()

	// Add config file to watcher
	configDir := filepath.Dir(cw.configPath)
	if err := cw.watcher.Add(configDir); err != nil {
		cw.mu.Lock()
		cw.started = false
		cw.mu.Unlock()
		return err
	}

	// AI.md requirements: the server.d drop-in directory is watched as well; when it
	// does not exist yet, the Create event on the config directory adds it
	dropinDir := config.DropinDir(cw.configPath)
	if info, err := os.Stat(dropinDir); err == nil && info.IsDir() {
		if err := cw.watcher.Add(dropinDir); err != nil {
			log.Printf("WARNING: cannot watch %s: %v", dropinDir, err)
		}
	}
	assetsWatchPath := cw.assetsDir
	if info, err := os.Stat(cw.assetsDir); err != nil || !info.IsDir() {
		assetsWatchPath = filepath.Dir(cw.assetsDir)
	}
	if err := cw.watcher.Add(assetsWatchPath); err != nil {
		log.Printf("WARNING: cannot watch %s: %v", assetsWatchPath, err)
	}

	// Capture the settings the process actually bound so a later reload can
	// tell live-applicable changes from restart-required ones
	RecordBootSettings(config.GetGlobalConfig())

	log.Printf("INFO: Watching for config file changes: %s", cw.configPath)

	// Start watching in goroutine
	go func() {
		defer close(cw.doneChan)
		// Debounce timer to avoid multiple reloads for rapid changes
		var debounceTimer *time.Timer
		var debounce <-chan time.Time
		const debounceDuration = 500 * time.Millisecond

		for {
			select {
			case event, ok := <-cw.watcher.Events:
				if !ok {
					return
				}

				eventPath := filepath.Clean(event.Name)
				isServerYML := eventPath == filepath.Clean(cw.configPath)
				secretsPath := filepath.Join(filepath.Dir(cw.configPath), "secrets.yml")
				isSecretsYML := eventPath == filepath.Clean(secretsPath)
				isDropinDir := eventPath == filepath.Clean(dropinDir)
				isDropinEntry := filepath.Dir(eventPath) == filepath.Clean(dropinDir)
				isAssetsDir := eventPath == filepath.Clean(cw.assetsDir)
				isAssetEntry := filepath.Dir(eventPath) == filepath.Clean(cw.assetsDir)
				if !isServerYML && !isSecretsYML && !isDropinDir && !isDropinEntry && !isAssetsDir && !isAssetEntry {
					continue
				}

				if isDropinDir && event.Op&fsnotify.Create == fsnotify.Create {
					if err := cw.watcher.Add(dropinDir); err != nil {
						log.Printf("WARNING: cannot watch %s: %v", dropinDir, err)
					}
				}
				if isAssetsDir && event.Op&fsnotify.Create == fsnotify.Create {
					if err := cw.watcher.Add(cw.assetsDir); err != nil {
						log.Printf("WARNING: cannot watch %s: %v", cw.assetsDir, err)
					}
				}

				// Handle write and create events (editors often write temp files);
				// a drop-in that is added, changed, renamed or removed re-merges everything
				changed := event.Op&fsnotify.Write == fsnotify.Write || event.Op&fsnotify.Create == fsnotify.Create
				if !isServerYML {
					changed = changed || event.Op&fsnotify.Remove == fsnotify.Remove || event.Op&fsnotify.Rename == fsnotify.Rename
				}
				if changed {
					// Reset or start debounce timer
					if debounceTimer != nil {
						if !debounceTimer.Stop() {
							select {
							case <-debounceTimer.C:
							default:
							}
						}
					}
					debounceTimer = time.NewTimer(debounceDuration)
					debounce = debounceTimer.C
				}

			case <-debounce:
				debounceTimer = nil
				debounce = nil
				log.Println("INFO: Config file changed, reloading...")

				newCfg, err := config.LoadConfigStrict()
				if err != nil {
					if auditErr := RecordConfigReloadRejected(cw.configPath, err); auditErr != nil {
						log.Printf("ERROR: Config reload rejected; audit event could not be recorded")
					}
					log.Printf("ERROR: Config reload rejected, keeping the last good configuration (%s)", configReloadRejectReason(err))
					continue
				}
				LogConfigLayers()
				if cw.reloadFunc == nil {
					continue
				}

				if err := cw.reloadFunc(newCfg); err != nil {
					log.Printf("ERROR: Failed to apply new config: %v", err)
					continue
				}

				EvaluateRestartRequired(newCfg)
				if pending, reasons := GetRestartRequired(); pending {
					log.Printf("WARNING: Configuration reloaded, but a restart is required to apply: %v", reasons)
					continue
				}

				log.Println("OK: Configuration reloaded successfully (live reload - no restart needed)")

			case err, ok := <-cw.watcher.Errors:
				if !ok {
					return
				}
				log.Printf("WARNING: Config watcher error: %v", err)

			case <-cw.stopChan:
				if debounceTimer != nil {
					debounceTimer.Stop()
				}
				log.Println("INFO: Stopping config file watcher")
				return
			}
		}
	}()

	return nil
}

func configReloadRejectReason(err error) string {
	if err == nil {
		return "invalid_config"
	}
	message := strings.ToLower(err.Error())
	if strings.Contains(message, "private configuration") || strings.Contains(message, "not private") {
		return "unsafe_permissions"
	}
	if strings.Contains(message, "yaml") || strings.Contains(message, "line ") || strings.Contains(message, "cannot unmarshal") {
		return "parse_error"
	}
	return "invalid_config"
}

var configReloadLocationPattern = regexp.MustCompile(`line ([0-9]+)(?:, column ([0-9]+))?`)

func configReloadFailureLocation(err error) (int, int) {
	if err == nil {
		return 0, 0
	}
	match := configReloadLocationPattern.FindStringSubmatch(err.Error())
	if len(match) < 2 {
		return 0, 0
	}
	line, _ := strconv.Atoi(match[1])
	column := 0
	if len(match) > 2 && match[2] != "" {
		column, _ = strconv.Atoi(match[2])
	}
	return line, column
}

// StopConfigWatcher stops the config file watcher
func (cw *ConfigWatcher) StopConfigWatcher() error {
	cw.stopOnce.Do(func() {
		cw.mu.Lock()
		started := cw.started
		cw.mu.Unlock()
		close(cw.stopChan)
		cw.stopErr = cw.watcher.Close()
		if started {
			<-cw.doneChan
		}
	})
	return cw.stopErr
}

// LogConfigLayers logs the loaded server.d drop-ins in merge order at info level
// and the file that won for every overridden key at debug level. Secret values
// are never logged: only key names and file names appear.
func LogConfigLayers() {
	report := config.GetLayerReport()
	for _, file := range report.Files {
		log.Printf("INFO: Loaded config drop-in: %s", file)
	}
	for _, warning := range report.Warnings {
		log.Printf("WARNING: Config drop-in: %s", warning)
	}
	if mode.IsDebugEnabled() {
		for _, override := range report.Overrides {
			log.Printf("DEBUG: Config key %s is set by %s", override.Key, override.File)
		}
	}
}
