package config

import "testing"

func TestValidateTorConfigAcceptsDefaults(t *testing.T) {
	cfg := DefaultTorConfig()
	if !cfg.Enabled {
		t.Fatal("DefaultTorConfig().Enabled = false, want true")
	}
	if cfg.Expose {
		t.Fatal("DefaultTorConfig().Expose = true, want false")
	}
	if errors := ValidateTorConfig(cfg); len(errors) != 0 {
		t.Fatalf("default Tor configuration returned validation errors: %+v", errors)
	}
}

func TestValidateTorConfigReportsFieldErrors(t *testing.T) {
	cfg := DefaultTorConfig()
	cfg.MaxCircuits = 129
	cfg.CircuitTimeout = 9
	cfg.BandwidthRate = "3 MB"
	cfg.BandwidthBurst = "2 MB"
	cfg.MaxMonthlyBandwidth = "0 GB"
	errors := ValidateTorConfig(cfg)
	fields := map[string]bool{}
	for _, validationError := range errors {
		fields[validationError.Field] = true
	}
	for _, field := range []string{"max_circuits", "circuit_timeout", "bandwidth_burst", "max_monthly_bandwidth"} {
		if !fields[field] {
			t.Errorf("missing validation error for %s: %+v", field, errors)
		}
	}
}
