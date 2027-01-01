package backup

import "testing"

func TestManifestRequiresSupportedSourceDriver(t *testing.T) {
	for _, test := range []struct {
		name    string
		driver  string
		wantErr bool
	}{
		{name: "missing legacy field", wantErr: true},
		{name: "SQLite", driver: "sqlite"},
		{name: "PostgreSQL", driver: "postgres"},
		{name: "unsupported", driver: "mongodb", wantErr: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := validateManifestSourceDriver(&Manifest{SourceDriver: test.driver})
			if (err != nil) != test.wantErr {
				t.Fatalf("validateManifestSourceDriver(%q) error = %v, wantErr %v", test.driver, err, test.wantErr)
			}
		})
	}
}
