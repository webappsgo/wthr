package config

import (
	"fmt"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// This file holds the server.scheduler settings tree defined by AI.md requirements.

// DefaultSchedulerTimezone is the AI.md requirements default timezone for scheduled tasks.
const DefaultSchedulerTimezone = "America/New_York"

// DefaultSchedulerCatchUpWindow is the AI.md requirements default catch_up_window.
const DefaultSchedulerCatchUpWindow = "1h"

// SchedulerConfig represents the server.scheduler settings per AI.md requirements.
// The scheduler itself is always running, so there is deliberately no
// enabled switch for it; only individual tasks can be disabled.
type SchedulerConfig struct {
	// IANA timezone that cron schedules are evaluated in
	Timezone string `yaml:"timezone"`
	// Missed runs inside this window are executed at startup
	CatchUpWindow string                   `yaml:"catch_up_window"`
	Tasks         map[string]SchedulerTask `yaml:"-"`
}

// UnmarshalYAML reads scheduler tasks directly under scheduler, matching the
// canonical configuration shape in AI.md. The former tasks: wrapper is read
// for compatibility with existing operator files.
func (c *SchedulerConfig) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("scheduler must be a mapping")
	}
	c.Tasks = make(map[string]SchedulerTask)
	for index := 0; index+1 < len(node.Content); index += 2 {
		key, value := node.Content[index].Value, node.Content[index+1]
		switch key {
		case "timezone":
			if err := value.Decode(&c.Timezone); err != nil {
				return fmt.Errorf("decode scheduler.timezone: %w", err)
			}
		case "catch_up_window":
			if err := value.Decode(&c.CatchUpWindow); err != nil {
				return fmt.Errorf("decode scheduler.catch_up_window: %w", err)
			}
		case "tasks":
			var legacy map[string]SchedulerTask
			if err := value.Decode(&legacy); err != nil {
				return fmt.Errorf("decode legacy scheduler.tasks: %w", err)
			}
			for name, task := range legacy {
				c.Tasks[name] = task
			}
		default:
			warnUnknownSchedulerTaskFields(key, value)
			var task SchedulerTask
			if err := value.Decode(&task); err != nil {
				return fmt.Errorf("decode scheduler.%s: %w", key, err)
			}
			c.Tasks[key] = task
		}
	}
	return nil
}

func warnUnknownSchedulerTaskFields(taskName string, node *yaml.Node) {
	if node == nil || node.Kind != yaml.MappingNode {
		return
	}
	known := map[string]struct{}{
		"enabled": {}, "schedule": {}, "retry_on_fail": {}, "retry_delay": {}, "timeout": {},
	}
	for index := 0; index+1 < len(node.Content); index += 2 {
		key := node.Content[index].Value
		if _, ok := known[key]; !ok {
			warnConfig("unknown scheduler.%s.%s ignored", taskName, key)
		}
	}
}

// MarshalYAML writes scheduler tasks directly under scheduler as specified by
// the canonical configuration shape.
func (c SchedulerConfig) MarshalYAML() (interface{}, error) {
	values := make(map[string]interface{}, len(c.Tasks)+2)
	values["timezone"] = c.Timezone
	values["catch_up_window"] = c.CatchUpWindow
	for name, task := range c.Tasks {
		values[name] = task
	}
	return values, nil
}

// SchedulerTask represents one scheduled task per AI.md requirements.
type SchedulerTask struct {
	Enabled bool `yaml:"enabled"`
	// Cron expression, @hourly/@daily/@weekly/@monthly, or @every {duration}
	Schedule    string `yaml:"schedule"`
	RetryOnFail bool   `yaml:"retry_on_fail"`
	// Delay before the first retry, for example 1h
	RetryDelay string `yaml:"retry_delay"`
	// Maximum duration of one task execution; the distributed lock lease is at least ten minutes and otherwise twice this duration.
	Timeout string `yaml:"timeout"`
}

// SchedulerTaskDef describes one built-in scheduled task: its stable id, the
// default settings it ships with and how it behaves in a cluster.
type SchedulerTaskDef struct {
	Name string
	// Critical tasks can never be disabled (AI.md requirements "Skippable: No")
	Critical bool
	// Global tasks run on one node in cluster mode; local tasks run on every node
	Global   bool
	Defaults SchedulerTask
}

// SchedulerTaskDefs lists every built-in task with its AI.md requirements defaults,
// followed by the project's own weather and notification tasks.
func SchedulerTaskDefs() []SchedulerTaskDef {
	return []SchedulerTaskDef{
		{Name: "ssl_renewal", Critical: true, Global: true, Defaults: SchedulerTask{Enabled: true, Schedule: "0 3 * * *"}},
		{Name: "saml_cert_rotation", Critical: true, Global: true, Defaults: SchedulerTask{Enabled: true, Schedule: "30 3 * * *"}},
		{Name: "geoip_update", Global: true, Defaults: SchedulerTask{Enabled: true, Schedule: "0 3 * * 0"}},
		{Name: "blocklist_update", Global: true, Defaults: SchedulerTask{Enabled: true, Schedule: "0 4 * * *", RetryOnFail: true, RetryDelay: "1h"}},
		{Name: "cve_update", Global: true, Defaults: SchedulerTask{Enabled: true, Schedule: "0 5 * * *", RetryOnFail: true, RetryDelay: "1h"}},
		{Name: "update_check", Global: true, Defaults: SchedulerTask{Enabled: true, Schedule: "0 6 * * *"}},
		{Name: "session_cleanup", Critical: true, Defaults: SchedulerTask{Enabled: true, Schedule: "@every 15m"}},
		{Name: "privacy_request_worker", Critical: true, Global: true, Defaults: SchedulerTask{Enabled: true, Schedule: "@every 1m"}},
		{Name: "breach_notification_worker", Critical: true, Global: true, Defaults: SchedulerTask{Enabled: true, Schedule: "@every 1m"}},
		{Name: "compliance_report_worker", Critical: true, Global: true, Defaults: SchedulerTask{Enabled: true, Schedule: "@every 1m"}},
		{Name: "privacy_request_cleanup", Critical: true, Defaults: SchedulerTask{Enabled: true, Schedule: "45 3 * * *"}},
		{Name: "moderation_user_purge", Critical: true, Defaults: SchedulerTask{Enabled: true, Schedule: "45 3 * * *"}},
		{Name: "token_cleanup", Critical: true, Defaults: SchedulerTask{Enabled: true, Schedule: "@every 15m"}},
		{Name: "cookie_key_rotation", Global: true, Defaults: SchedulerTask{Enabled: true, Schedule: "20 3 * * *"}},
		{Name: "ip_block_cleanup", Critical: true, Defaults: SchedulerTask{Enabled: true, Schedule: "@every 1m"}},
		{Name: "log_rotation", Critical: true, Defaults: SchedulerTask{Enabled: true, Schedule: "0 0 * * *"}},
		{Name: "backup_daily", Global: true, Defaults: SchedulerTask{Enabled: true, Schedule: "0 2 * * *"}},
		{Name: "backup_hourly", Global: true, Defaults: SchedulerTask{Enabled: false, Schedule: "@hourly"}},
		{Name: "healthcheck_self", Critical: true, Defaults: SchedulerTask{Enabled: true, Schedule: "@every 5m"}},
		{Name: "public_ip_refresh", Defaults: SchedulerTask{Enabled: true, Schedule: "@every 12h"}},
		{Name: "database_check", Defaults: SchedulerTask{Enabled: true, Schedule: "@every 1m"}},
		{Name: "database_integrity_check", Critical: true, Global: true, Defaults: SchedulerTask{Enabled: true, Schedule: "@every 1m"}},
		{Name: "disk_check", Defaults: SchedulerTask{Enabled: true, Schedule: "@every 5m"}},
		{Name: "database_vacuum", Defaults: SchedulerTask{Enabled: false, Schedule: "@yearly"}},
		{Name: "tor_health", Critical: true, Defaults: SchedulerTask{Enabled: true, Schedule: "@every 10m"}},
		{Name: "i2p_health", Critical: true, Defaults: SchedulerTask{Enabled: true, Schedule: "@every 10m"}},
		{Name: "cluster_heartbeat", Critical: true, Defaults: SchedulerTask{Enabled: true, Schedule: "@every 30s"}},
		{Name: "cluster_prune", Critical: true, Global: true, Defaults: SchedulerTask{Enabled: true, Schedule: "@every 1m"}},
		{Name: "rate_limit_cleanup", Defaults: SchedulerTask{Enabled: true, Schedule: "@hourly"}},
		{Name: "audit_log_cleanup", Defaults: SchedulerTask{Enabled: true, Schedule: "@daily"}},
		{Name: "security_cleanup", Critical: true, Global: true, Defaults: SchedulerTask{Enabled: true, Schedule: "30 3 * * *"}},
		{Name: "keyserver_retry", Global: true, Defaults: SchedulerTask{Enabled: true, Schedule: "@every 1m"}},
		{Name: "weather_alert_check", Defaults: SchedulerTask{Enabled: true, Schedule: "@every 5m"}},
		{Name: "weather_alert_expire", Defaults: SchedulerTask{Enabled: true, Schedule: "@every 5m"}},
		{Name: "weather_daily_forecast", Defaults: SchedulerTask{Enabled: true, Schedule: "0 7 * * *"}},
		{Name: "weather_cache_refresh", Defaults: SchedulerTask{Enabled: true, Schedule: "@every 15m"}},
		{Name: "earthquake_poll", Defaults: SchedulerTask{Enabled: true, Schedule: "@every 1m"}},
		{Name: "hurricane_poll", Defaults: SchedulerTask{Enabled: true, Schedule: "@every 15m"}},
		{Name: "notification_queue", Defaults: SchedulerTask{Enabled: true, Schedule: "@every 2m"}},
		{Name: "contact_webhook_retry", Critical: true, Global: true, Defaults: SchedulerTask{Enabled: true, Schedule: "@every 1m"}},
		{Name: "notification_delivery_cleanup", Defaults: SchedulerTask{Enabled: true, Schedule: "@daily"}},
		{Name: "notification_cleanup", Defaults: SchedulerTask{Enabled: true, Schedule: "0 2 * * *"}},
		{Name: "notification_limit_enforcement", Defaults: SchedulerTask{Enabled: true, Schedule: "0 3 * * *"}},
	}
}

// SchedulerTaskDefFor returns the built-in definition for a task id.
func SchedulerTaskDefFor(name string) (SchedulerTaskDef, bool) {
	for _, def := range SchedulerTaskDefs() {
		if def.Name == name {
			return def, true
		}
	}
	return SchedulerTaskDef{}, false
}

// IsGlobalSchedulerTask reports whether a task runs on one node only in cluster mode.
func IsGlobalSchedulerTask(name string) bool {
	def, ok := SchedulerTaskDefFor(name)
	return ok && def.Global
}

// DefaultSchedulerConfig returns the AI.md requirements scheduler defaults.
func DefaultSchedulerConfig() SchedulerConfig {
	tasks := make(map[string]SchedulerTask)
	for _, def := range SchedulerTaskDefs() {
		tasks[def.Name] = def.Defaults
	}
	return SchedulerConfig{
		Timezone:      DefaultSchedulerTimezone,
		CatchUpWindow: DefaultSchedulerCatchUpWindow,
		Tasks:         tasks,
	}
}

// SchedulerTaskSettings returns the effective settings of one task: the
// configured values when present, otherwise the built-in defaults.
func (c *SchedulerConfig) SchedulerTaskSettings(name string) SchedulerTask {
	def, known := SchedulerTaskDefFor(name)
	task, configured := c.Tasks[name]
	if !configured {
		task = def.Defaults
	}
	if strings.TrimSpace(task.Schedule) == "" {
		task.Schedule = def.Defaults.Schedule
	}
	if strings.TrimSpace(task.Timeout) == "" {
		task.Timeout = "1h"
	}
	if known && def.Critical {
		task.Enabled = true
	}
	return task
}

// SchedulerLocation resolves the configured timezone, falling back to the default.
func (c *SchedulerConfig) SchedulerLocation() *time.Location {
	if loc, err := time.LoadLocation(strings.TrimSpace(c.Timezone)); err == nil {
		return loc
	}
	if loc, err := time.LoadLocation(DefaultSchedulerTimezone); err == nil {
		return loc
	}
	return time.UTC
}

// SchedulerCatchUp resolves the configured catch-up window, falling back to the default.
func (c *SchedulerConfig) SchedulerCatchUp() time.Duration {
	if d, err := ParseDuration(c.CatchUpWindow); err == nil && d >= 0 {
		return d
	}
	d, _ := ParseDuration(DefaultSchedulerCatchUpWindow)
	return d
}

// validateServerScheduler replaces an invalid scheduler value with its default
// per AI.md requirements and adds every built-in task that the file omits. A
// critical task is always enabled.
func validateServerScheduler(cfg *AppConfig) {
	sched := &cfg.Server.Scheduler

	if strings.TrimSpace(sched.Timezone) == "" {
		sched.Timezone = DefaultSchedulerTimezone
	} else if _, err := time.LoadLocation(strings.TrimSpace(sched.Timezone)); err != nil {
		warnConfig("invalid scheduler.timezone %q, using default %q", sched.Timezone, DefaultSchedulerTimezone)
		sched.Timezone = DefaultSchedulerTimezone
	}

	if strings.TrimSpace(sched.CatchUpWindow) == "" {
		sched.CatchUpWindow = DefaultSchedulerCatchUpWindow
	} else if d, err := ParseDuration(sched.CatchUpWindow); err != nil || d < 0 {
		warnConfig("invalid scheduler.catch_up_window %q, using default %q", sched.CatchUpWindow, DefaultSchedulerCatchUpWindow)
		sched.CatchUpWindow = DefaultSchedulerCatchUpWindow
	}

	if sched.Tasks == nil {
		sched.Tasks = make(map[string]SchedulerTask)
	}
	for _, def := range SchedulerTaskDefs() {
		task, present := sched.Tasks[def.Name]
		if !present {
			sched.Tasks[def.Name] = def.Defaults
			continue
		}
		if strings.TrimSpace(task.Schedule) == "" {
			task.Schedule = def.Defaults.Schedule
		}
		if def.Critical && !task.Enabled {
			warnConfig("scheduler.%s cannot be disabled, enabling it", def.Name)
			task.Enabled = true
		}
		for _, field := range []struct {
			name  string
			value *string
			def   string
		}{
			{"retry_delay", &task.RetryDelay, def.Defaults.RetryDelay},
			{"timeout", &task.Timeout, "1h"},
		} {
			if strings.TrimSpace(*field.value) == "" {
				*field.value = field.def
			} else if duration, err := ParseDuration(*field.value); err != nil || duration <= 0 {
				warnConfig("invalid scheduler.%s.%s %q, using default %q", def.Name, field.name, *field.value, field.def)
				*field.value = field.def
			}
		}
		sched.Tasks[def.Name] = task
	}
}

// ParseDuration parses a duration that may use the d (day) and w (week)
// suffixes in addition to the units time.ParseDuration accepts, so values
// such as 30d or 2h30m are valid in server.yml.
func ParseDuration(value string) (time.Duration, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, &time.ParseError{Layout: "duration", Value: value, Message: ": empty duration"}
	}
	var total time.Duration
	rest := value
	for rest != "" {
		end := 0
		for end < len(rest) && (rest[end] >= '0' && rest[end] <= '9' || rest[end] == '.') {
			end++
		}
		unitEnd := end
		for unitEnd < len(rest) && ((rest[unitEnd] < '0' || rest[unitEnd] > '9') && rest[unitEnd] != '.') {
			unitEnd++
		}
		if end == 0 || unitEnd == end {
			return 0, &time.ParseError{Layout: "duration", Value: value, Message: ": invalid duration"}
		}
		number, unit := rest[:end], rest[end:unitEnd]
		switch unit {
		case "d":
			n, err := time.ParseDuration(number + "h")
			if err != nil {
				return 0, err
			}
			total += n * 24
		case "w":
			n, err := time.ParseDuration(number + "h")
			if err != nil {
				return 0, err
			}
			total += n * 24 * 7
		default:
			n, err := time.ParseDuration(number + unit)
			if err != nil {
				return 0, err
			}
			total += n
		}
		rest = rest[unitEnd:]
	}
	return total, nil
}

// UpdateSchedulerSettings validates and persists the scheduler timezone and
// catch-up window (AI.md requirements). An invalid value is rejected with a
// ValidationError and nothing is written.
func UpdateSchedulerSettings(timezone, catchUpWindow string) []ValidationError {
	cfg := GetGlobalConfig()
	if cfg == nil {
		return []ValidationError{{Field: "scheduler", Message: "errors.scheduler.config_unavailable"}}
	}

	timezone = strings.TrimSpace(timezone)
	catchUpWindow = strings.TrimSpace(catchUpWindow)
	var errs []ValidationError
	if _, err := time.LoadLocation(timezone); err != nil || timezone == "" {
		errs = append(errs, ValidationError{Field: "timezone", Message: "errors.scheduler.invalid_timezone"})
	}
	if d, err := ParseDuration(catchUpWindow); err != nil || d < 0 {
		errs = append(errs, ValidationError{Field: "catch_up_window", Message: "errors.scheduler.invalid_catch_up_window"})
	}
	if len(errs) > 0 {
		return errs
	}

	updated := *cfg
	updated.Server.Scheduler = cloneSchedulerConfig(cfg.Server.Scheduler)
	updated.Server.Scheduler.Timezone = timezone
	updated.Server.Scheduler.CatchUpWindow = catchUpWindow
	if err := SaveConfig(&updated); err != nil {
		return []ValidationError{{Field: "scheduler", Message: err.Error()}}
	}
	SetGlobalConfig(&updated)
	return nil
}

// UpdateSchedulerTask validates and persists one task's settings (AI.md requirements).
// validSchedule reports whether a schedule expression can run; a critical task
// can never be disabled. Nothing is written when any field is invalid.
func UpdateSchedulerTask(name string, next SchedulerTask, validSchedule func(string) bool) []ValidationError {
	cfg := GetGlobalConfig()
	if cfg == nil {
		return []ValidationError{{Field: "scheduler", Message: "errors.scheduler.config_unavailable"}}
	}
	def, known := SchedulerTaskDefFor(name)
	if !known {
		return []ValidationError{{Field: "task", Message: "errors.scheduler.unknown_task"}}
	}

	next.Schedule = strings.TrimSpace(next.Schedule)
	next.RetryDelay = strings.TrimSpace(next.RetryDelay)
	next.Timeout = strings.TrimSpace(next.Timeout)
	if next.Timeout == "" {
		next.Timeout = "1h"
	}

	var errs []ValidationError
	if next.Schedule == "" || (validSchedule != nil && !validSchedule(next.Schedule)) {
		errs = append(errs, ValidationError{Field: "schedule", Message: "errors.scheduler.invalid_schedule"})
	}
	if def.Critical {
		next.Enabled = true
	}
	for _, field := range []struct {
		name  string
		value string
		used  bool
	}{
		{"retry_delay", next.RetryDelay, def.Defaults.RetryDelay != ""},
		{"timeout", next.Timeout, true},
	} {
		if !field.used {
			continue
		}
		if d, err := ParseDuration(field.value); err != nil || d <= 0 {
			errs = append(errs, ValidationError{Field: field.name, Message: "errors.scheduler.invalid_duration"})
		}
	}
	if len(errs) > 0 {
		return errs
	}

	updated := *cfg
	updated.Server.Scheduler = cloneSchedulerConfig(cfg.Server.Scheduler)
	updated.Server.Scheduler.Tasks[name] = next
	if err := SaveConfig(&updated); err != nil {
		return []ValidationError{{Field: "scheduler", Message: err.Error()}}
	}
	SetGlobalConfig(&updated)
	return nil
}

// cloneSchedulerConfig copies the task map so an update never mutates the live config.
func cloneSchedulerConfig(in SchedulerConfig) SchedulerConfig {
	out := in
	out.Tasks = make(map[string]SchedulerTask, len(in.Tasks))
	for name, task := range in.Tasks {
		out.Tasks[name] = task
	}
	return out
}
