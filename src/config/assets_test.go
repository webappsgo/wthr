package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/webappsgo/wthr/src/paths"
)

func TestBrandingAssetsValidatePersistReadAndDelete(t *testing.T) {
	dataDir := t.TempDir()
	previous := GetGlobalConfig()
	SetGlobalConfig(&AppConfig{Runtime: RuntimeConfig{Paths: &paths.AppDirectories{Data: dataDir}}})
	t.Cleanup(func() { SetGlobalConfig(previous) })

	validPNG := []byte("\x89PNG\r\n\x1a\nasset")
	for name, data := range map[string][]byte{
		"logo.png": validPNG,
		"mark.svg": []byte("<svg xmlns=\"http://www.w3.org/2000/svg\"/>"),
	} {
		if err := SaveBrandingAsset(name, data); err != nil {
			t.Fatalf("SaveBrandingAsset(%q): %v", name, err)
		}
	}
	for _, test := range []struct {
		name string
		data []byte
	}{
		{name: "../escape.png", data: validPNG},
		{name: ".hidden.png", data: validPNG},
		{name: "not-an-image.png", data: []byte("<svg/>")},
		{name: "empty.png", data: nil},
		{name: "large.png", data: make([]byte, maxBrandingAssetSize+1)},
	} {
		if err := SaveBrandingAsset(test.name, test.data); err == nil {
			t.Errorf("SaveBrandingAsset(%q) accepted invalid content", test.name)
		}
	}
	if got := BrandingAssetMaxSize(); got != maxBrandingAssetSize {
		t.Fatalf("BrandingAssetMaxSize() = %d, want %d", got, maxBrandingAssetSize)
	}

	assets, err := ReadBrandingAssets()
	if err != nil || len(assets) != 2 || string(assets["logo.png"]) != string(validPNG) {
		t.Fatalf("ReadBrandingAssets() = %v, err=%v", assets, err)
	}
	info, err := os.Stat(filepath.Join(AssetsDir(), "logo.png"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("branding asset permissions = %v, err=%v; want 0600", info, err)
	}
	if err := DeleteBrandingAsset("../logo.png"); err == nil {
		t.Fatal("DeleteBrandingAsset accepted a path traversal")
	}
	if err := DeleteBrandingAsset("logo.txt"); err == nil {
		t.Fatal("DeleteBrandingAsset accepted an unsupported extension")
	}
	if err := DeleteBrandingAsset("logo.png"); err != nil {
		t.Fatalf("DeleteBrandingAsset: %v", err)
	}
	if err := DeleteBrandingAsset("logo.png"); err != nil {
		t.Fatalf("DeleteBrandingAsset should be idempotent: %v", err)
	}
}

func TestBrandingPrivateFileUsesPrivateMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tls", "private.pem")
	if err := WritePrivateFile(path, []byte("private material")); err != nil {
		t.Fatalf("WritePrivateFile: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("private file permissions = %v, err=%v; want 0600", info, err)
	}
	if err := WritePrivateFile(path, nil); err == nil {
		t.Fatal("WritePrivateFile accepted empty data")
	}
}
