package config

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var torBandwidthPattern = regexp.MustCompile(`^(\d+)\s*(KB|MB)$`)
var torMonthlyBandwidthPattern = regexp.MustCompile(`^(\d+)\s*(GB|TB)$`)

func ValidateTorConfig(value TorConfig) []ValidationError {
	errors := []ValidationError{}
	checkRange := func(field string, current, min, max int, message string) {
		if current < min || current > max {
			errors = append(errors, ValidationError{Field: field, Message: message})
		}
	}
	checkRange("max_circuits", value.MaxCircuits, 1, 128, "Must be between 1 and 128")
	checkRange("startup_timeout", value.StartupTimeout, 10, 300, "Must be between 10 and 300 seconds")
	checkRange("circuit_timeout", value.CircuitTimeout, 10, 300, "Must be between 10 and 300 seconds")
	checkRange("bootstrap_timeout", value.BootstrapTimeout, 30, 600, "Must be between 30 and 600 seconds")
	checkRange("max_streams_per_circuit", value.MaxStreamsPerCircuit, 10, 500, "Must be between 10 and 500")
	checkRange("num_intro_points", value.NumIntroPoints, 3, 10, "Must be between 3 and 10")
	checkRange("virtual_port", value.VirtualPort, 1, 65535, "Must be a valid port (1-65535)")
	rate, rateErr := parseTorBandwidth(value.BandwidthRate)
	if rateErr != nil {
		errors = append(errors, ValidationError{Field: "bandwidth_rate", Message: "Format: number + KB or MB (e.g., '1 MB')"})
	}
	burst, burstErr := parseTorBandwidth(value.BandwidthBurst)
	if burstErr != nil {
		errors = append(errors, ValidationError{Field: "bandwidth_burst", Message: "Format: number + KB or MB (e.g., '2 MB')"})
	} else if rateErr == nil && burst < rate {
		errors = append(errors, ValidationError{Field: "bandwidth_burst", Message: "Must be greater than or equal to bandwidth_rate"})
	}
	monthly := strings.TrimSpace(value.MaxMonthlyBandwidth)
	if monthly != "unlimited" {
		if matches := torMonthlyBandwidthPattern.FindStringSubmatch(monthly); matches == nil {
			errors = append(errors, ValidationError{Field: "max_monthly_bandwidth", Message: "Format: number + GB/TB or 'unlimited'"})
		} else if amount, err := strconv.ParseUint(matches[1], 10, 64); err != nil || amount == 0 {
			errors = append(errors, ValidationError{Field: "max_monthly_bandwidth", Message: "Monthly bandwidth must be greater than zero"})
		}
	}
	return errors
}

func parseTorBandwidth(value string) (uint64, error) {
	matches := torBandwidthPattern.FindStringSubmatch(strings.TrimSpace(value))
	if matches == nil {
		return 0, fmt.Errorf("invalid bandwidth format")
	}
	amount, err := strconv.ParseUint(matches[1], 10, 64)
	if err != nil || amount == 0 {
		return 0, fmt.Errorf("bandwidth must be greater than zero")
	}
	if matches[2] == "MB" {
		if amount > ^uint64(0)/(1024*1024) {
			return 0, fmt.Errorf("bandwidth value is too large")
		}
		amount *= 1024 * 1024
	} else {
		if amount > ^uint64(0)/1024 {
			return 0, fmt.Errorf("bandwidth value is too large")
		}
		amount *= 1024
	}
	return amount, nil
}

func UpdateTorConfig(next TorConfig) []ValidationError {
	if errors := ValidateTorConfig(next); len(errors) > 0 {
		return errors
	}
	cfg := GetGlobalConfig()
	if cfg == nil {
		return []ValidationError{{Field: "tor", Message: "global config not initialized"}}
	}
	updated := *cfg
	updated.Server.Tor = next
	if err := SaveConfig(&updated); err != nil {
		return []ValidationError{{Field: "tor", Message: err.Error()}}
	}
	SetGlobalConfig(&updated)
	return nil
}
